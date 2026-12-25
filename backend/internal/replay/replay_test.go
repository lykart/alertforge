package replay

import (
	"context"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage"
)

type recording struct {
	status  storage.HistoryStatus
	changes []storage.Entry
}

func (s recording) JournalDays() int { return 30 }
func (s recording) HistoryStatus(context.Context) (storage.HistoryStatus, error) {
	return s.status, nil
}
func (s recording) Recording(context.Context, storage.Filter) ([]storage.Entry, []storage.Entry, error) {
	return nil, s.changes, nil
}

func TestPlaybackWarningsAndOrder(t *testing.T) {
	f, err := Parse("2026-01-01T00:00:00Z", "2026-02-02T00:00:00Z", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := recording{status: storage.HistoryStatus{Available: true, PendingBytes: 1, Dropped: 1, FirstGapAt: f.From.Add(-time.Hour)}}
	e := storage.Entry{Sequence: 1, ObservedAt: f.From, Kind: "opened", Record: storage.Record{ID: "first", Occurrence: alert.Occurrence{Status: alert.Firing, ValidUntil: f.From.Add(time.Minute)}}}
	s.changes = []storage.Entry{e}
	result, err := Run(t.Context(), s, f, f.To)
	if err != nil || len(result.Warnings) != 3 || result.ActiveAtEnd != 1 {
		t.Fatalf("a stale lease must not cause synthetic expiry: %+v, %v", result, err)
	}
	f.To = f.From.Add(time.Hour)
	s.status = storage.HistoryStatus{Available: true, Dropped: 1, FirstGapAt: f.To}
	result, err = Run(t.Context(), s, f, f.To)
	if err != nil || len(result.Warnings) != 0 {
		t.Fatalf("unrelated gap: %+v, %v", result, err)
	}
	s.changes = append(s.changes, e)
	if _, err := Run(t.Context(), s, f, f.To); err == nil {
		t.Fatal("duplicate sequence at the same virtual instant accepted")
	}
}
