package storage

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/event"
	"github.com/lykart/alertforge/internal/storage/db"
)

func splitConfig(t *testing.T) Config {
	dir := t.TempDir()
	return Config{
		SQLitePath:  filepath.Join(dir, "state.db"),
		PostgresDSN: "host='" + filepath.Join(dir, "offline") + "' user=alertforge sslmode=disable",
	}
}

func splitInput() Input {
	start := time.Unix(1000, 123).UTC()
	return Input{
		SourceID: "split-" + rand.Text(), Labels: map[string]string{"alertname": "HighLoad"},
		Observation: alert.Observation{Status: alert.Firing, StartsAt: start, ObservedAt: start},
	}
}

func TestBoundedHistory(t *testing.T) {
	ctx := t.Context()
	cfg := splitConfig(t)
	cfg.MaxBufferBytes = 1
	s, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	in := splitInput()
	if err := s.Apply(ctx, []Input{in}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Expire(ctx, in.Observation.ObservedAt.Add(time.Hour), 1); err != nil || n != 1 {
		t.Fatalf("expiry while full: %d, %v", n, err)
	}
	older := splitInput()
	older.Observation.StartsAt = time.Unix(1, 0)
	older.Observation.ObservedAt = older.Observation.StartsAt
	if err := s.Apply(ctx, []Input{older}); err != nil {
		t.Fatal(err)
	}
	stats, err := db.New(s.state).Buffer(ctx)
	if err != nil || stats.PendingBytes != 0 || stats.Dropped != 3 ||
		stats.FirstGapNs.Int64 != older.Observation.ObservedAt.UnixNano() ||
		stats.LastGapNs.Int64 != in.Observation.ObservedAt.Add(time.Hour).UnixNano() {
		t.Fatalf("buffer after overflow: %+v, %v", stats, err)
	}
}

func TestLateResolutionAfterBufferLoss(t *testing.T) {
	ctx := t.Context()
	cfg := splitConfig(t)
	cfg.PostgresDSN = os.Getenv("ALERTFORGE_TEST_POSTGRES_DSN")
	if cfg.PostgresDSN == "" {
		t.Skip("requires ALERTFORGE_TEST_POSTGRES_DSN")
	}
	if err := Migrate(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.MaxBufferBytes = 1
	s, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	first := splitInput()
	if err := s.Apply(ctx, []Input{first}); err != nil {
		t.Fatal(err)
	}
	fp, _ := alert.NewFingerprint(first.SourceID, first.Labels)
	before, err := s.Latest(ctx, fp)
	if err != nil {
		t.Fatal(err)
	}
	next := first
	next.Observation.StartsAt = first.Observation.StartsAt.Add(time.Minute)
	next.Observation.ObservedAt = next.Observation.StartsAt
	if err := s.Apply(ctx, []Input{next}); err != nil {
		t.Fatal(err)
	}
	s.maxBufferBytes = defaultMaxBufferBytes
	first.Observation.Status = alert.Resolved
	first.Observation.EndsAt = next.Observation.StartsAt
	first.Observation.ObservedAt = next.Observation.StartsAt.Add(time.Minute)
	if err := s.Apply(ctx, []Input{first}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Export(ctx, 10); n != 1 || err != nil {
		t.Fatalf("export: %d, %T", n, err)
	}
	entries, err := s.Timeline(ctx, before.ID, 0, 10)
	if err != nil || len(entries) != 1 || entries[0].Kind != "closed" {
		t.Fatalf("missing late resolution for original ID: %+v, %T", entries, err)
	}
}

func TestHistoryRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := splitConfig(t)
	s, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	first := splitInput()
	at := first.Observation.ObservedAt
	batch := event.Batch{Events: []event.Input{{ID: "a", Type: "reject", OccurredAt: at, Weight: 570, DistinctKey: "node"}}}
	if _, err := s.ApplyEvents(ctx, first.SourceID, batch, at); err != nil {
		t.Fatal(err)
	}
	filter := event.Filter{SourceID: first.SourceID, From: at.Truncate(24 * time.Hour), To: at.Truncate(24 * time.Hour).Add(24 * time.Hour), Limit: 10}
	view, err := s.Events(ctx, filter, at.Add(time.Minute), time.Minute)
	if err != nil || view.History.Available || view.History.PendingBytes == 0 || len(view.Sources) != 1 || view.Sources[0].Status != "stale" {
		t.Fatal(view, err)
	}
	second := first
	second.Observation.StartsAt = first.Observation.StartsAt.Add(time.Minute)
	second.Observation.ObservedAt = second.Observation.StartsAt
	late := first
	late.Observation.Status = alert.Resolved
	late.Observation.EndsAt = first.Observation.StartsAt.Add(time.Second)
	late.Observation.ObservedAt = second.Observation.StartsAt.Add(time.Minute)
	if err := s.Apply(ctx, []Input{first}); err != nil {
		t.Fatal(err)
	}
	fp, _ := alert.NewFingerprint(first.SourceID, first.Labels)
	old, err := s.Latest(ctx, fp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Export(ctx, 10); err == nil {
		t.Fatal("expected unavailable destination")
	}
	if err := s.Apply(ctx, []Input{second, late}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.PostgresDSN = os.Getenv("ALERTFORGE_TEST_POSTGRES_DSN")
	if cfg.PostgresDSN == "" {
		t.Skip("recovery requires ALERTFORGE_TEST_POSTGRES_DSN")
	}
	if err := Migrate(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	recovered, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = recovered.Close() })
	// Simulate a crash after the remote commit but before the local acknowledgement.
	if _, err := recovered.state.ExecContext(ctx, `CREATE TRIGGER fail_ack BEFORE DELETE ON history_outbox
		BEGIN SELECT RAISE(ABORT, 'ack interrupted'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := recovered.Export(ctx, 10); err == nil {
		t.Fatal("expected interrupted acknowledgement")
	}
	if _, err := recovered.state.ExecContext(ctx, "DROP TRIGGER fail_ack"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{5, 0} {
		if n, err := recovered.Export(ctx, 10); err != nil || n != want {
			t.Fatalf("export: got %d, want %d, error %T", n, want, err)
		}
	}
	entries, err := recovered.Timeline(ctx, old.ID, 0, 10)
	view, readErr := recovered.Events(ctx, filter, at, time.Minute)
	if readErr != nil || len(view.Data) != 1 || len(view.Daily) != 1 || view.Daily[0].Weight != 570 || view.Daily[0].Distinct != 1 {
		t.Fatal(view, readErr)
	}
	if err != nil || len(entries) != 3 || entries[2].Kind != "corrected" || entries[2].Record.Occurrence.EndsAt != late.Observation.EndsAt {
		t.Fatalf("unexpected timeline after retry: %+v, error %T", entries, err)
	}
	stats, err := db.New(recovered.state).Buffer(ctx)
	if err != nil || stats.PendingBytes != 0 || stats.Dropped != 0 {
		t.Fatalf("unexpected buffer after recovery: %+v, %v", stats, err)
	}
}
