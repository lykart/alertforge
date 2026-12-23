package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/lykart/alertforge/internal/alert"
)

func TestWindow(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		checkWindow(t, recordingSQLite(t))
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		dsn := os.Getenv("ALERTFORGE_TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("requires test database")
		}
		cfg, err := pgx.ParseConfig(dsn)
		if err != nil {
			t.Fatal("invalid test DSN")
		}
		admin := stdlib.OpenDB(*cfg)
		defer func() { _ = admin.Close() }()
		schema := "window_" + strings.ToLower(rand.Text())
		if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
				t.Error(err)
			}
		}()
		cfg = cfg.Copy()
		cfg.RuntimeParams["search_path"] = schema
		pool := stdlib.OpenDB(*cfg)
		defer func() { _ = pool.Close() }()
		if err := migrateStorage(t.Context(), pool); err != nil {
			t.Fatal(err)
		}
		checkWindow(t, &Store{state: pool, history: pool})
	})
}

func checkWindow(t *testing.T, s *Store) {
	ctx := t.Context()
	in := splitInput()
	from := in.Observation.ObservedAt.Add(1)
	to := from.Add(2)
	apply := func(input Input, at time.Time) {
		t.Helper()
		input.Observation.ObservedAt = at
		if err := s.Apply(ctx, []Input{input}); err != nil {
			t.Fatal(err)
		}
	}
	apply(in, from.Add(-1))
	in.Observation.Status, in.Observation.EndsAt = alert.Resolved, to.Add(-1)
	apply(in, to.Add(-1))
	first, second := splitInput(), splitInput()
	apply(first, from)
	apply(second, from)
	apply(splitInput(), to)
	active, err := s.FiringIDs(ctx, to)
	if err != nil || len(active) != 3 {
		t.Fatalf("expected three firing leases: %v %v", active, err)
	}

	zone := time.FixedZone("test", 3600)
	got, err := s.Window(ctx, from.In(zone), to.In(zone))
	if err != nil || len(got) != 3 {
		t.Fatalf("window: %d entries, %v", len(got), err)
	}
	if got[0].ObservedAt != from || got[1].ObservedAt != from || got[2].ObservedAt != to.Add(-1) ||
		got[0].Record.SourceID != first.SourceID || got[1].Record.SourceID != second.SourceID ||
		got[0].Sequence >= got[1].Sequence || got[2].Record.SourceID != in.SourceID ||
		got[2].Record.Occurrence.Status != alert.Resolved {
		t.Fatalf("unexpected changes: %+v", got)
	}
	if _, err := s.history.ExecContext(ctx, "UPDATE alert_changes SET schema_version = 2 WHERE observed_ns < $1", from.UnixNano()); err != nil {
		t.Fatal(err)
	}
	if entries, err := s.Window(ctx, from, to); err != nil || len(entries) != 3 {
		t.Fatalf("prior snapshot affected window: %d entries, %v", len(entries), err)
	}
	if entries, err := s.Window(ctx, to.Add(1), to.Add(2)); err != nil || len(entries) != 0 {
		t.Fatalf("empty window: %d entries, %v", len(entries), err)
	}
}

func TestWindowLimits(t *testing.T) {
	ctx := t.Context()
	s := recordingSQLite(t)
	in := splitInput()
	from := in.Observation.ObservedAt
	for _, to := range []time.Time{{}, from, from.Add(-1), from.AddDate(400, 0, 0)} {
		if _, err := s.Window(ctx, from, to); err == nil {
			t.Errorf("accepted invalid end %v", to)
		}
	}
	if err := s.Apply(ctx, []Input{in}); err != nil {
		t.Fatal(err)
	}
	_, err := s.history.ExecContext(ctx, `WITH RECURSIVE n(i) AS (
		SELECT 2 UNION ALL SELECT i+1 FROM n WHERE i < 10001
	) INSERT INTO alert_changes (seq, occurrence_id, revision, kind, observed_ns, schema_version, snapshot)
	SELECT i, occurrence_id, i, kind, observed_ns+1, 1, snapshot FROM alert_changes CROSS JOIN n WHERE seq=1`)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Window(ctx, from.Add(1), from.Add(2)); err != nil || len(got) != 10000 {
		t.Fatalf("at limit: %d entries, %v", len(got), err)
	}
	if got, err := s.Window(ctx, from, from.Add(2)); !errors.Is(err, ErrRecordingLimit) || got != nil {
		t.Fatalf("expected limit without partial results: %d entries, %v", len(got), err)
	}
}
