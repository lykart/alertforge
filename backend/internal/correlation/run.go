package correlation

import (
	"context"
	"errors"
	"time"

	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/storage"
)

type Reader interface {
	Window(context.Context, time.Time, time.Time) ([]storage.Entry, error)
	HistoryStatus(context.Context) (storage.HistoryStatus, error)
	JournalDays() int
}

var ErrHistory = errors.New("correlation history unavailable")

func ParseAt(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	at, err := time.Parse(time.RFC3339Nano, value)
	if err != nil || !time.Unix(0, at.UnixNano()).Equal(at) {
		return time.Time{}, errors.New("at must be an RFC3339 timestamp in the supported range")
	}
	return at.UTC(), nil
}

func Run(ctx context.Context, store Reader, p *Policy, at, now time.Time) (Result, error) {
	if at.IsZero() {
		at = now.UTC()
	}
	from := at.Add(-p.MaxWindow)
	if !time.Unix(0, from.UnixNano()).Equal(from) {
		return Result{}, errors.New("correlation window starts outside the supported time range")
	}
	status, err := store.HistoryStatus(ctx)
	if err != nil || !status.Available {
		return Result{}, ErrHistory
	}
	rows, err := store.Window(ctx, from, at)
	if errors.Is(err, storage.ErrRecordingLimit) {
		return Result{}, ErrLimit
	}
	if err != nil {
		return Result{}, ErrHistory
	}
	result, err := p.Evaluate(ctx, history.Changes(rows), at)
	if err != nil {
		return Result{}, err
	}
	if from.Before(now.UTC().AddDate(0, 0, -store.JournalDays())) {
		result.Warnings = append(result.Warnings, "The window exceeds journal retention. Some changes may be missing.")
	}
	if status.Dropped > 0 && (status.FirstGapAt.IsZero() || status.FirstGapAt.Before(at)) && (status.LastGapAt.IsZero() || !status.LastGapAt.Before(from)) {
		result.Warnings = append(result.Warnings, "Recorded history loss overlaps this window. Membership may be incomplete.")
	}
	if status.PendingBytes > 0 {
		result.Warnings = append(result.Warnings, "History export is pending. Recheck membership after export.")
	}
	if at.After(now) {
		result.Warnings = append(result.Warnings, "The selected time is in the future. Only recorded changes are included.")
	}
	return result, nil
}
