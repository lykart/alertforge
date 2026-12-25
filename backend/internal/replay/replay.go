package replay

import (
	"context"
	"errors"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/storage"
)

type Reader interface {
	Recording(context.Context, storage.Filter) ([]storage.Entry, []storage.Entry, error)
	HistoryStatus(context.Context) (storage.HistoryStatus, error)
	JournalDays() int
}

type Result struct {
	FormatVersion int              `json:"formatVersion"`
	From          time.Time        `json:"from"`
	To            time.Time        `json:"to"`
	Initial       []history.Change `json:"initial"`
	Changes       []history.Change `json:"changes"`
	ActiveAtEnd   int              `json:"activeAtEnd"`
	Warnings      []string         `json:"warnings"`
}

func Parse(from, to, source string, labels []string) (storage.Filter, error) {
	if from == "" || to == "" {
		return storage.Filter{}, errors.New("replay requires both from and to")
	}
	return history.Filter(from, to, source, labels)
}

func Run(ctx context.Context, store Reader, f storage.Filter, now time.Time) (Result, error) {
	if f.From.IsZero() || f.To.IsZero() || !f.From.Before(f.To) {
		return Result{}, errors.New("invalid replay interval")
	}
	status, err := store.HistoryStatus(ctx)
	if err != nil {
		return Result{}, err
	}
	if !status.Available {
		return Result{}, errors.New("history unavailable")
	}
	initial, changes, err := store.Recording(ctx, f)
	if err != nil {
		return Result{}, err
	}
	r := Result{
		FormatVersion: 1, From: f.From.UTC(), To: f.To.UTC(),
		Initial: history.Changes(initial), Changes: history.Changes(changes),
		Warnings: []string{},
	}
	if f.From.Before(now.UTC().AddDate(0, 0, -store.JournalDays())) {
		r.Warnings = append(r.Warnings, "The interval starts before the journal retention window; earlier changes may be missing.")
	}
	if status.Dropped > 0 && (status.FirstGapAt.IsZero() || status.FirstGapAt.Before(f.To)) {
		r.Warnings = append(r.Warnings, "History loss may affect the initial state or transitions. Check the global gap interval in system status.")
	}
	if status.PendingBytes > 0 {
		r.Warnings = append(r.Warnings, "History export is pending; some changes may be missing.")
	}
	if f.To.After(now) {
		r.Warnings = append(r.Warnings, "The interval extends into the future; only recorded observations are replayed.")
	}
	if err := r.play(); err != nil {
		return Result{}, err
	}
	return r, nil
}

func (r *Result) play() error {
	active := make(map[string]bool)
	for _, e := range r.Initial {
		if !e.ObservedAt.Before(r.From) || e.Alert.Status != alert.Firing || active[e.Alert.ID] {
			return errors.New("invalid initial replay snapshot")
		}
		active[e.Alert.ID] = true
	}
	clock := r.From
	var sequence int64
	for _, e := range r.Changes {
		if e.ObservedAt.Before(clock) || !e.ObservedAt.Before(r.To) ||
			(e.ObservedAt.Equal(clock) && e.Sequence <= sequence) {
			return errors.New("invalid replay order")
		}
		clock, sequence = e.ObservedAt, e.Sequence
		switch e.Alert.Status {
		case alert.Firing:
			active[e.Alert.ID] = true
		case alert.Resolved, alert.Expired, alert.Superseded:
			delete(active, e.Alert.ID)
		default:
			return errors.New("unknown replay status")
		}
	}
	r.ActiveAtEnd = len(active)
	return nil
}
