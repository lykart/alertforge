package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"log/slog"
	"sync"
	"time"
)

type leaderKey struct{}

// Scope the two-key lock to this installation's metadata table.
const electSQL = `SELECT pg_backend_pid(), pg_try_advisory_lock(1095127623, 'storage_meta'::regclass::oid::int)
	WHERE NOT pg_is_in_recovery() AND current_setting('transaction_read_only') = 'off'`

const ownsSQL = `SELECT EXISTS (SELECT FROM pg_locks WHERE locktype = 'advisory'
	AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
	AND classid = 1095127623 AND objid = 'storage_meta'::regclass::oid
	AND objsubid = 2 AND granted AND pid = $1)`

func checkLeader(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) error {
	pid, ok := ctx.Value(leaderKey{}).(int)
	if !ok {
		return nil
	}
	var held bool
	if err := db.QueryRowContext(ctx, ownsSQL, pid).Scan(&held); err != nil || !held {
		return errors.New("worker leadership lost")
	}
	return nil
}

func (s *Store) RunCoordinated(ctx context.Context, run func(context.Context)) {
	if s.stateDir != "" {
		s.leading.Store(true)
		defer s.leading.Store(false)
		run(ctx)
		return
	}
	for ctx.Err() == nil {
		s.contend(ctx, run)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (s *Store) contend(ctx context.Context, run func(context.Context)) {
	attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := s.state.Conn(attempt)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	var pid int
	var elected bool
	err = conn.QueryRowContext(attempt, electSQL).Scan(&pid, &elected)
	if err == nil && !elected {
		return
	}
	// Never return a possibly locked session to the application pool.
	defer func() { _ = conn.Raw(func(any) error { return driver.ErrBadConn }) }()
	if err != nil {
		return
	}
	if _, err := conn.ExecContext(attempt, `SET idle_session_timeout = '10s'`); err != nil {
		return
	}
	term, stop := context.WithCancel(context.WithValue(ctx, leaderKey{}, pid))
	var workers sync.WaitGroup
	s.leading.Store(true)
	slog.Info("acquired PostgreSQL worker leadership")
	workers.Go(func() { run(term) })
	defer func() {
		s.leading.Store(false)
		stop()
		workers.Wait()
		slog.Info("released PostgreSQL worker leadership")
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			probe, done := context.WithTimeout(term, 2*time.Second)
			err := checkLeader(probe, conn)
			done()
			if err != nil {
				return
			}
		}
	}
}
