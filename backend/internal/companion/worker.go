package companion

import (
	"context"
	"log/slog"
	"time"
)

type Store interface {
	ObserveCompanion(context.Context, Settings, Batch, bool, time.Time) error
	CompanionFailure(context.Context, time.Time) error
	CompanionStatus(context.Context) (Status, error)
}

type Worker struct {
	Store    Store
	Client   *Client
	Settings Settings
	Interval time.Duration
	Webhook  bool
}

func (w *Worker) Run(ctx context.Context) {
	for ctx.Err() == nil {
		at := time.Now().UTC()
		batch, err := w.Client.Snapshot(ctx, at)
		if err == nil {
			err = w.Store.ObserveCompanion(ctx, w.Settings, batch, true, at)
		}
		if err != nil && ctx.Err() == nil {
			if w.Store.CompanionFailure(ctx, time.Now().UTC()) != nil {
				slog.Warn("cannot record Alertmanager synchronization failure")
			}
			slog.Warn("Alertmanager synchronization failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(w.Interval):
		}
	}
}
