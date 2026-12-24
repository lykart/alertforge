package storage

import (
	"context"
	"sync"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage/db"
)

const maxGroupRequests = 16

type ingestGroup struct {
	once    sync.Once
	writer  chan struct{}
	waiting chan ingestRequest
}

type ingestRequest struct {
	ctx   context.Context
	batch []Input
	done  chan error
}

// ApplyConcurrent lets validated HTTP requests share a SQLite commit.
func (s *Store) ApplyConcurrent(ctx context.Context, batch []Input) error {
	if s.stateDir == "" || s.state != s.history || len(batch) == 0 || len(batch) > maxBatch {
		return s.Apply(ctx, batch)
	}
	for i := range batch {
		if batch[i].Observation.Status != alert.Firing {
			return s.Apply(ctx, batch)
		}
	}
	g := &s.ingest
	g.once.Do(func() {
		g.writer = make(chan struct{}, 1)
		g.waiting = make(chan ingestRequest)
	})
	req := ingestRequest{ctx, batch, make(chan error, 1)}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case g.waiting <- req:
		return <-req.done
	case g.writer <- struct{}{}:
		defer func() { <-g.writer }()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	group := []ingestRequest{req}
collect:
	for len(group) < maxGroupRequests {
		select {
		case next := <-g.waiting:
			if err := next.ctx.Err(); err != nil {
				next.done <- err
				continue
			}
			group = append(group, next)
		default:
			break collect
		}
	}
	if len(group) == 1 {
		return s.Apply(ctx, batch)
	}
	s.commitGroup(group)
	return <-req.done
}

func (s *Store) commitGroup(group []ingestRequest) {
	// A disconnect must not cancel other requests. Keep the earliest storage deadline.
	var deadline time.Time
	for _, r := range group {
		if d, ok := r.ctx.Deadline(); ok && (deadline.IsZero() || d.Before(deadline)) {
			deadline = d
		}
	}
	ctx := context.WithoutCancel(group[0].ctx)
	if !deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	tx, err := s.state.BeginTx(ctx, nil)
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		active := group[:0]
		var size int
		for _, r := range group {
			if err := r.ctx.Err(); err != nil {
				r.done <- err
				continue
			}
			active = append(active, r)
			size += len(r.batch)
		}
		group = active
		if size == 0 {
			return
		}
		batch := make([]Input, 0, size)
		for _, r := range group {
			batch = append(batch, r.batch...)
		}
		err = s.applyBatch(ctx, batch)(db.New(tx))
		if err == nil {
			err = tx.Commit()
		} else if tx.Rollback() == nil {
			for _, r := range group {
				r.done <- s.Apply(r.ctx, r.batch)
			}
			return
		}
	}
	for _, r := range group {
		r.done <- err
	}
}
