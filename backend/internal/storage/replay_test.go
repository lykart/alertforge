package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/lykart/alertforge/internal/alert"
)

func recordingSQLite(t *testing.T) *Store {
	t.Helper()
	cfg := Config{SQLitePath: filepath.Join(t.TempDir(), "history.db")}
	if err := Migrate(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestRecording(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		checkRecording(t, recordingSQLite(t))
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
		schema := "recording_" + strings.ToLower(rand.Text())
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
		checkRecording(t, &Store{state: pool, history: pool})
	})
}

func checkRecording(t *testing.T, s *Store) {
	ctx := t.Context()
	in := splitInput()
	start := in.Observation.StartsAt
	from, to := start.Add(time.Minute), start.Add(2*time.Minute)
	const value = "x%_'\x00"
	in.Labels = map[string]string{"team": value, "empty": "", "instance": "a"}
	apply := func(input Input, at time.Time, summary string) {
		t.Helper()
		input.Observation.ObservedAt = at
		input.Observation.Annotations = map[string]string{"summary": summary}
		if err := s.Apply(ctx, []Input{input}); err != nil {
			t.Fatal(err)
		}
	}
	apply(in, start, "opening")
	apply(in, from.Add(-1), "baseline")
	closed := in
	closed.Labels = map[string]string{"team": value, "empty": "", "instance": "b"}
	apply(closed, start, "opening")
	closed.Observation.Status, closed.Observation.EndsAt = alert.Resolved, from.Add(-1)
	apply(closed, from.Add(-1), "closed")
	other := in
	other.SourceID += "-other"
	apply(other, start, "other")
	apply(other, from, "other change")
	missing := in
	missing.Labels = map[string]string{"team": value}
	apply(missing, start, "missing")
	apply(missing, from, "missing change")
	apply(in, from, "at from")
	second := in
	second.Labels = map[string]string{"team": value, "empty": "", "instance": "c"}
	apply(second, from, "tied")
	apply(in, to.Add(-1), "last")
	in.Observation.Status, in.Observation.EndsAt = alert.Resolved, to
	apply(in, to, "at to")

	fp, _ := alert.NewFingerprint(in.SourceID, in.Labels)
	before, err := s.Latest(ctx, fp)
	if err != nil {
		t.Fatal(err)
	}
	history, err := s.Timeline(ctx, before.ID, 0, 10)
	if err != nil || len(history) != 5 {
		t.Fatalf("timeline: %d entries, %v", len(history), err)
	}
	f := Filter{From: from, To: to, SourceID: in.SourceID, Labels: map[string]string{"team": value, "empty": ""}}
	initial, changes, err := s.Recording(ctx, f)
	if err != nil || !reflect.DeepEqual(initial, history[1:2]) || len(changes) != 3 ||
		!reflect.DeepEqual(changes[0], history[2]) || !reflect.DeepEqual(changes[2], history[3]) ||
		changes[1].Record.Labels["instance"] != "c" || changes[1].Sequence <= changes[0].Sequence {
		t.Fatalf("initial %+v, changes %+v, error %v", initial, changes, err)
	}
	after, err := s.Latest(ctx, fp)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("state changed: %v", err)
	}
	got, err := s.Timeline(ctx, before.ID, 0, 10)
	if err != nil || !reflect.DeepEqual(history, got) {
		t.Fatalf("history changed: %v", err)
	}
	f.Labels = map[string]string{"team": "x%_'"}
	if a, b, err := s.Recording(ctx, f); err != nil || len(a)+len(b) != 0 {
		t.Fatalf("inexact label match: %d, %d, %v", len(a), len(b), err)
	}
	f.Labels = map[string]string{"instance": "a"}
	f.SourceID = ""
	if a, b, err := s.Recording(ctx, f); err != nil || len(a) != 2 || len(b) != 3 || b[0].Record.SourceID != other.SourceID {
		t.Fatalf("all sources: %d, %d, %v", len(a), len(b), err)
	}
	f.SourceID = in.SourceID
	f.From, f.To = to, to.Add(1)
	if _, b, err := s.Recording(ctx, f); err != nil || !reflect.DeepEqual(b, history[4:]) {
		t.Fatalf("resolution: %+v, %v", b, err)
	}
	// Simulate out-of-order observations and a tie at the baseline.
	if _, err := s.history.ExecContext(ctx, `UPDATE alert_changes SET observed_ns = $1 WHERE seq IN ($2, $3)`,
		to.Add(-2).UnixNano(), history[0].Sequence, history[1].Sequence); err != nil {
		t.Fatal(err)
	}
	f.From = to.Add(-1)
	a, b, err := s.Recording(ctx, f)
	if err != nil || len(a) != 1 || a[0].Sequence != history[1].Sequence || !reflect.DeepEqual(b, history[3:]) {
		t.Fatalf("baseline ordering: %+v, %+v, %v", a, b, err)
	}
	f.From = from
	a, b, err = s.Recording(ctx, f)
	if err != nil || len(a) != 0 || len(b) != 5 || b[0].Sequence != history[2].Sequence ||
		b[1].Sequence != history[0].Sequence || b[2].Sequence != history[1].Sequence {
		t.Fatalf("change ordering: %+v, %+v, %v", a, b, err)
	}
	if _, err := s.history.ExecContext(ctx, "UPDATE alert_changes SET schema_version = 2 WHERE seq = $1", history[4].Sequence); err != nil {
		t.Fatal(err)
	}
	if a, b, err := s.Recording(ctx, f); err == nil || a != nil || b != nil {
		t.Fatal("expected unsupported version without partial results")
	}
}

func TestRecordingInterval(t *testing.T) {
	s := recordingSQLite(t)
	at := time.Unix(0, 0)
	for _, f := range []Filter{
		{To: at}, {From: at}, {From: at, To: at}, {From: at, To: at.Add(-1)},
		{From: at.AddDate(-400, 0, 0), To: at}, {From: at, To: at.AddDate(400, 0, 0)},
	} {
		if _, _, err := s.Recording(t.Context(), f); err == nil {
			t.Errorf("accepted interval %v to %v", f.From, f.To)
		}
	}
}

func TestRecordingLimits(t *testing.T) {
	ctx := t.Context()
	s := recordingSQLite(t)
	in := splitInput()
	if err := s.Apply(ctx, []Input{in}); err != nil {
		t.Fatal(err)
	}
	f := Filter{From: in.Observation.ObservedAt.Add(1), To: in.Observation.ObservedAt.Add(2)}
	_, err := s.history.ExecContext(ctx, `WITH RECURSIVE n(i) AS (
		SELECT 2 UNION ALL SELECT i+1 FROM n WHERE i < 10001
	) INSERT INTO alert_changes (seq, occurrence_id, revision, kind, observed_ns, schema_version, snapshot)
	SELECT i, occurrence_id, i, kind, observed_ns+1, 1, snapshot FROM alert_changes CROSS JOIN n WHERE seq=1`)
	if err != nil {
		t.Fatal(err)
	}
	checkLimit := func() {
		t.Helper()
		if a, b, err := s.Recording(ctx, f); !errors.Is(err, ErrRecordingLimit) || a != nil || b != nil {
			t.Fatalf("expected limit without partial results: %d, %d, %v", len(a), len(b), err)
		}
	}
	checkLimit()
	if _, err := s.history.ExecContext(ctx, "DELETE FROM alert_changes WHERE seq = 10001"); err != nil {
		t.Fatal(err)
	}
	if a, b, err := s.Recording(ctx, f); err != nil || len(a) != 1 || len(b) != 9999 {
		t.Fatalf("at limit: %d, %d, %v", len(a), len(b), err)
	}
	if _, err := s.history.ExecContext(ctx, "UPDATE alert_changes SET snapshot = snapshot || $1 WHERE seq <= 32", strings.Repeat(" ", 1<<20)); err != nil {
		t.Fatal(err)
	}
	checkLimit()
}
