package storage_test

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage"
)

func TestHistoryRead(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		runHistoryRead(t, storage.Config{SQLitePath: filepath.Join(t.TempDir(), "history.db")})
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		dsn := os.Getenv("ALERTFORGE_TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("ALERTFORGE_TEST_POSTGRES_DSN is unset")
		}
		runHistoryRead(t, storage.Config{PostgresDSN: dsn})
	})
}

func runHistoryRead(t *testing.T, cfg storage.Config) {
	ctx := t.Context()
	requireSuccess(t, "migrate", storage.Migrate(ctx, cfg))
	s, err := storage.Open(ctx, cfg)
	requireSuccess(t, "open", err)
	t.Cleanup(func() { requireSuccess(t, "close", s.Close()) })

	source := "read-" + rand.Text()
	start := time.Unix(1_800_000_000, 123).UTC()
	const key, value = "a.\"['$\\\x00", "x%_\x00\n☃"
	in := storage.Input{
		SourceID: source,
		Labels:   map[string]string{key: value, "empty": "", "extra": "yes"},
		Observation: alert.Observation{
			StartsAt: start, ObservedAt: start, Status: alert.Firing,
			Annotations: map[string]string{"summary": "a\x00b"},
		},
	}
	requireSuccess(t, "open period", s.Apply(ctx, []storage.Input{in}))
	fp, err := alert.NewFingerprint(source, in.Labels)
	requireSuccess(t, "fingerprint", err)
	first, err := s.Latest(ctx, fp)
	requireSuccess(t, "latest", err)
	in.Observation.ObservedAt = start.Add(time.Minute)
	requireSuccess(t, "heartbeat", s.Apply(ctx, []storage.Input{in}))
	found, err := s.Find(ctx, first.ID)
	requireSuccess(t, "find", err)
	if !reflect.DeepEqual(found, first) {
		t.Fatal("find did not return the opening snapshot")
	}
	if _, err := s.Find(ctx, "' OR 1=1 --"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("missing ID should return sql.ErrNoRows")
	}

	newer := start.Add(time.Nanosecond)
	var batch []storage.Input
	for range 102 {
		in.Labels = map[string]string{key: value, "instance": rand.Text()}
		in.Observation.StartsAt = newer
		in.Observation.Status = alert.Resolved
		in.Observation.EndsAt = newer
		batch = append(batch, in)
	}
	in.SourceID = source + "-other"
	requireSuccess(t, "seed history", s.Apply(ctx, append(batch, in)))
	list := func(f storage.Filter, want int) []storage.Record {
		t.Helper()
		f.SourceID = source
		got, err := s.List(ctx, f)
		requireSuccess(t, "list", err)
		if len(got) != want {
			t.Fatalf("got %d records, want %d", len(got), want)
		}
		for _, r := range got {
			if r.SourceID != source {
				t.Fatal("unexpected source")
			}
		}
		return got
	}
	page := list(storage.Filter{Limit: 101, From: newer, Status: alert.Resolved}, 101)
	last := page[100]
	tail := list(storage.Filter{Limit: 2, Before: newer, BeforeID: last.ID}, 2)
	all := append(page, tail...)
	for i := 1; i < 102; i++ {
		if all[i].ID >= all[i-1].ID || !all[i].Occurrence.StartsAt.Equal(newer) {
			t.Fatal("invalid keyset order across tied starts")
		}
	}
	if !reflect.DeepEqual(tail[1], first) {
		t.Fatal("unexpected last record")
	}
	list(storage.Filter{Limit: 2, From: start, To: newer}, 1)
	list(storage.Filter{Limit: 2, Status: alert.Firing}, 1)
	list(storage.Filter{Limit: 2, Labels: map[string]string{key: "x%_"}}, 0)
	list(storage.Filter{Limit: 2, Labels: map[string]string{key: "wrong", "empty": ""}}, 0)
	matches := list(storage.Filter{Limit: 1, Labels: map[string]string{key: value, "empty": ""}}, 1)
	if !reflect.DeepEqual(matches[0], first) {
		t.Fatal("expected exact label match beyond the first chunk")
	}
	for _, f := range []storage.Filter{{}, {Limit: 102}, {Limit: 1, Before: newer}, {Limit: 1, BeforeID: first.ID}} {
		if _, err := s.List(ctx, f); err == nil {
			t.Fatal("accepted invalid limit or cursor")
		}
	}
}
