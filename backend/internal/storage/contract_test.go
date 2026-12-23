package storage_test

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage"
)

func TestStorageContract(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		runContract(t, storage.Config{SQLitePath: filepath.Join(t.TempDir(), "alerts.db")})
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		dsn := os.Getenv("ALERTFORGE_TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("ALERTFORGE_TEST_POSTGRES_DSN is unset")
		}
		runContract(t, storage.Config{PostgresDSN: dsn})
	})
}

func requireSuccess(t *testing.T, operation string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s failed (%T)", operation, err)
	}
}

func runContract(t *testing.T, cfg storage.Config) {
	ctx := t.Context()
	requireSuccess(t, "migrate", storage.Migrate(ctx, cfg))
	open := func(t *testing.T) *storage.Store {
		t.Helper()
		s, err := storage.Open(ctx, cfg)
		requireSuccess(t, "open", err)
		requireSuccess(t, "ready", s.Ready(ctx))
		return s
	}
	store := open(t)
	t.Cleanup(func() { requireSuccess(t, "close", store.Close()) })

	start := time.Date(2026, 1, 1, 0, 0, 0, 123456789, time.UTC)
	firing := func(t *testing.T, at time.Time) (storage.Input, alert.Fingerprint) {
		t.Helper()
		in := storage.Input{
			SourceID: "contract-" + rand.Text(),
			Labels:   map[string]string{"alertname": "HighLoad", "instance": "node-a"},
			Observation: alert.Observation{
				Status:      alert.Firing,
				StartsAt:    at,
				ObservedAt:  at.Add(time.Second),
				Annotations: map[string]string{"summary": "High load"},
			},
		}
		fp, err := alert.NewFingerprint(in.SourceID, in.Labels)
		requireSuccess(t, "fingerprint", err)
		return in, fp
	}
	latest := func(t *testing.T, fp alert.Fingerprint) storage.Record {
		t.Helper()
		r, err := store.Latest(ctx, fp)
		requireSuccess(t, "latest", err)
		if r.ID == "" || r.Occurrence.Fingerprint != fp {
			t.Fatal("missing ID or mismatched fingerprint")
		}
		return r
	}
	timeline := func(t *testing.T, id string, kinds ...string) []storage.Entry {
		t.Helper()
		entries, err := store.Timeline(ctx, id, 0, len(kinds)+1)
		requireSuccess(t, "timeline", err)
		if len(entries) != len(kinds) {
			t.Fatalf("got %d entries, want %v", len(entries), kinds)
		}
		var after int64
		for i, e := range entries {
			if e.Sequence <= after || e.Record.ID != id || e.Kind != kinds[i] {
				t.Fatalf("entry %d: unexpected sequence, ID or kind: %+v", i, e)
			}
			after = e.Sequence
		}
		return entries
	}

	t.Run("RestartAndExpiry", func(t *testing.T) {
		in, fp := firing(t, start)
		requireSuccess(t, "open period", store.Apply(ctx, []storage.Input{in}))
		first := latest(t, fp)
		beat := in
		beat.Observation.ObservedAt = start.Add(time.Minute)
		deadline := start.Add(9*time.Minute + 17*time.Nanosecond)
		beat.Observation.ValidUntil = deadline
		requireSuccess(t, "renew", store.Apply(ctx, []storage.Input{beat}))
		requireSuccess(t, "close", store.Close())
		store = open(t)

		r := latest(t, fp)
		o := r.Occurrence
		if r.ID != first.ID || r.SourceID != in.SourceID || !maps.Equal(r.Labels, in.Labels) ||
			o.Status != alert.Firing || o.Revision != 2 || !maps.Equal(o.Annotations, in.Observation.Annotations) ||
			o.StartsAt != start || o.FirstSeenAt != in.Observation.ObservedAt ||
			o.LastSeenAt != beat.Observation.ObservedAt || o.ValidUntil != deadline {
			t.Fatalf("unexpected state after restart: %+v", r)
		}
		event := timeline(t, r.ID, "opened")[0]
		if event.ObservedAt != in.Observation.ObservedAt || !reflect.DeepEqual(event.Record, first) ||
			first.Occurrence.ValidUntil != in.Observation.ObservedAt.Add(alert.DefaultResolveTimeout) {
			t.Fatalf("unexpected opening snapshot: %+v", event)
		}
		expire := func(at time.Time, want int) {
			t.Helper()
			n, err := store.Expire(ctx, at, 10)
			requireSuccess(t, "expire", err)
			if n != want {
				t.Fatalf("expired %d at %v, want %d", n, at, want)
			}
		}
		expire(deadline.Add(-time.Nanosecond), 0)
		expire(deadline, 1)
		expire(deadline.Add(time.Minute), 0)
		closed := latest(t, fp)
		if closed.ID != r.ID || closed.Occurrence.Status != alert.Expired || closed.Occurrence.EndsAt != deadline {
			t.Fatalf("unexpected expired period: %+v", closed)
		}
		timeline(t, r.ID, "opened", "expired")
	})

	t.Run("LateResolution", func(t *testing.T) {
		in, fp := firing(t, start.Add(time.Hour))
		requireSuccess(t, "open period", store.Apply(ctx, []storage.Input{in}))
		old := latest(t, fp)
		next := in
		next.Observation.StartsAt = in.Observation.StartsAt.Add(time.Minute)
		next.Observation.ObservedAt = next.Observation.StartsAt.Add(time.Minute)
		requireSuccess(t, "roll over", store.Apply(ctx, []storage.Input{next}))
		current := latest(t, fp)
		if current.ID == old.ID || current.Occurrence.StartsAt != next.Observation.StartsAt || current.Occurrence.Status != alert.Firing {
			t.Fatalf("unexpected new period: %+v", current)
		}
		in.Observation.Status = alert.Resolved
		in.Observation.EndsAt = next.Observation.StartsAt.Add(-time.Nanosecond)
		in.Observation.ObservedAt = next.Observation.ObservedAt.Add(-time.Second)
		requireSuccess(t, "correct", store.Apply(ctx, []storage.Input{in, in}))
		if !reflect.DeepEqual(latest(t, fp), current) {
			t.Fatal("late resolution changed the current period")
		}
		timeline(t, current.ID, "opened")
		events := timeline(t, old.ID, "opened", "superseded", "corrected")
		before, after := events[1].Record.Occurrence, events[2].Record.Occurrence
		if before.Status != alert.Superseded || before.EndsAt != next.Observation.StartsAt ||
			after.Status != alert.Resolved || after.EndsAt != in.Observation.EndsAt ||
			events[2].ObservedAt != in.Observation.ObservedAt {
			t.Fatalf("unexpected correction: %+v", events)
		}
		page, err := store.Timeline(ctx, old.ID, events[0].Sequence, 1)
		requireSuccess(t, "resume timeline", err)
		if !reflect.DeepEqual(page, events[1:2]) {
			t.Fatalf("unexpected replay page: %+v", page)
		}
	})

	t.Run("BatchRollback", func(t *testing.T) {
		in, fp := firing(t, start.Add(time.Hour))
		invalid := in
		invalid.Observation.StartsAt = time.Time{}
		if store.Apply(ctx, []storage.Input{in, invalid}) == nil {
			t.Fatal("accepted invalid observation")
		}
		if _, err := store.Latest(ctx, fp); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("expected no rows after rollback, got %T", err)
		}
		invalid = in
		invalid.SourceID += "\x00"
		if err := store.Apply(ctx, []storage.Input{invalid}); err == nil {
			t.Fatal("accepted a source ID that cannot be exported to PostgreSQL")
		}
	})

	t.Run("MissingStart", func(t *testing.T) {
		in, fp := firing(t, start.Add(2*time.Hour))
		in.InferStart = true
		in.Observation.StartsAt = time.Time{}
		requireSuccess(t, "open", store.Apply(ctx, []storage.Input{in}))
		first := latest(t, fp)
		stale := in
		stale.Observation.ObservedAt = first.Occurrence.StartsAt.Add(-time.Millisecond)
		requireSuccess(t, "out-of-order retry", store.Apply(ctx, []storage.Input{stale}))
		in.Observation.ObservedAt = in.Observation.ObservedAt.Add(time.Minute)
		requireSuccess(t, "renew", store.Apply(ctx, []storage.Input{in}))
		if renewed := latest(t, fp); renewed.ID != first.ID || renewed.Occurrence.Revision != 2 {
			t.Fatal("missing start caused a new period")
		}
		in.Observation.Status = alert.Resolved
		in.Observation.EndsAt = first.Occurrence.StartsAt.Add(-time.Minute)
		requireSuccess(t, "stale resolution", store.Apply(ctx, []storage.Input{in}))
		if latest(t, fp).Occurrence.Status != alert.Firing {
			t.Fatal("stale resolution closed a newer occurrence")
		}
		in.Observation.EndsAt = in.Observation.ObservedAt
		requireSuccess(t, "resolve", store.Apply(ctx, []storage.Input{in, in}))
		timeline(t, first.ID, "opened", "closed")
	})

	t.Run("ConcurrentDuplicates", func(t *testing.T) {
		in, fp := firing(t, start.Add(time.Hour))
		gate := make(chan struct{})
		results := make(chan error, 8)
		for range cap(results) {
			go func() {
				<-gate
				results <- store.Apply(ctx, []storage.Input{in})
			}()
		}
		close(gate)
		for range cap(results) {
			if err := <-results; err != nil {
				t.Errorf("concurrent apply failed (%T)", err)
			}
		}
		r := latest(t, fp)
		if r.Occurrence.Revision != 1 {
			t.Fatalf("revision = %d, want 1", r.Occurrence.Revision)
		}
		timeline(t, r.ID, "opened")
	})
}
