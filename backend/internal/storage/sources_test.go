package storage

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
)

func TestSources(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		testSources(t, Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")})
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		dsn := os.Getenv("ALERTFORGE_TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("ALERTFORGE_TEST_POSTGRES_DSN is unset")
		}
		cfg := Config{PostgresDSN: dsn}
		if err := Migrate(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		testSources(t, cfg)
	})
}

func testSources(t *testing.T, cfg Config) {
	ctx := t.Context()
	s, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	status, err := s.HistoryStatus(ctx)
	if err != nil || status != (HistoryStatus{Available: true}) {
		t.Fatalf("local history: %+v, %v", status, err)
	}

	prefix := "sources-" + rand.Text() + "-"
	start := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	firing := func(source, instance string, offset time.Duration) Input {
		return Input{
			SourceID:    prefix + source,
			Labels:      map[string]string{"alertname": "HighLoad", "instance": instance},
			Observation: alert.Observation{Status: alert.Firing, StartsAt: start, ObservedAt: start.Add(offset)},
		}
	}
	closed := firing("Z", "one", 0)
	closed.Observation.Status = alert.Resolved
	closed.Observation.EndsAt = start
	latest := 100*time.Millisecond + time.Nanosecond
	if err := s.Apply(ctx, []Input{
		firing("a", "one", 0), closed, firing("Z", "two", 100*time.Millisecond),
		firing("Z", "three", 0), firing("Z", "three", latest), firing("é", "one", time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	want := []SourceStatus{
		{ID: prefix + "Z", LastSeenAt: start.Add(latest), Active: 2, Total: 3},
		{ID: prefix + "a", LastSeenAt: start, Active: 1, Total: 1},
		{ID: prefix + "é", LastSeenAt: start.Add(time.Second), Active: 1, Total: 1},
	}
	got, err := s.Sources(ctx, prefix, 1)
	if err != nil || !slices.Equal(got, want[:1]) {
		t.Fatalf("first page: %+v, %v", got, err)
	}
	got, err = s.Sources(ctx, want[0].ID, 129)
	if err != nil || len(got) < 2 || !slices.Equal(got[:2], want[1:]) {
		t.Fatalf("next page: %+v, %v", got, err)
	}
	for _, limit := range []int{0, 130} {
		if _, err := s.Sources(ctx, "", limit); err == nil {
			t.Fatalf("accepted limit %d", limit)
		}
	}
}

func TestSourcesOfflineHistory(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, splitConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	in := splitInput()
	if err := s.Apply(ctx, []Input{in}); err != nil {
		t.Fatal(err)
	}
	status, err := s.HistoryStatus(ctx)
	if err != nil || status.Available || status.PendingBytes <= 0 || status.Dropped != 0 {
		t.Fatalf("pending history: %+v, %v", status, err)
	}
	s.maxBufferBytes = 1
	first := in.Observation.ObservedAt.Add(time.Second)
	last := first.Add(time.Nanosecond)
	for _, at := range []time.Time{last, first} {
		dropped := splitInput()
		dropped.Observation.ObservedAt = at
		if err := s.Apply(ctx, []Input{dropped}); err != nil {
			t.Fatal(err)
		}
	}
	want := HistoryStatus{PendingBytes: status.PendingBytes, Dropped: 2, FirstGapAt: first, LastGapAt: last}
	if got, err := s.HistoryStatus(ctx); err != nil || got != want {
		t.Fatalf("offline history: %+v, %v", got, err)
	}
	if got, err := s.Sources(ctx, "", 129); err != nil || len(got) != 3 {
		t.Fatalf("local sources: %+v, %v", got, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.HistoryStatus(ctx); err == nil {
		t.Fatal("missing local storage error")
	}
}
