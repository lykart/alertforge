package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/storage/db"
	"github.com/lykart/alertforge/internal/suppression"
)

type NotificationPlanner interface {
	Plan(context.Context, string, time.Time, []Entry, []Decision, []suppression.Silence) (string, time.Time, notification.Batch, error)
}

type SuppressionView struct {
	Enabled bool                `json:"enabled"`
	Policy  *suppression.Policy `json:"policy,omitempty"`
	Muted   map[string][]string `json:"muted"`
}

func (s *Store) Suppression(ctx context.Context) (SuppressionView, error) {
	view := SuppressionView{Enabled: s.planner != nil, Muted: map[string][]string{}}
	if !view.Enabled {
		return view, nil
	}
	if p, ok := s.planner.(interface{ SuppressionPolicy() *suppression.Policy }); ok {
		view.Policy = p.SuppressionPolicy()
	}
	row, err := db.New(s.state).RoutingCheckpoint(ctx)
	if err != nil {
		return view, err
	}
	var snapshot struct{ Muted map[string][]string }
	if err := json.Unmarshal([]byte(row.Snapshot), &snapshot); err != nil {
		return view, err
	}
	if snapshot.Muted != nil {
		view.Muted = snapshot.Muted
	}
	return view, nil
}

// ConfigureNotifications runs before accepting writes or starting workers.
func (s *Store) ConfigureNotifications(ctx context.Context, p NotificationPlanner, now time.Time) error {
	s.planner = p
	return transaction(ctx, s.state, func(q *db.Queries) error {
		if p == nil {
			_, err := q.RoutingCheckpoint(ctx)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := saveNotifications(ctx, q, notification.Batch{At: now.UTC(), Reset: true}); err != nil {
				return err
			}
			return q.SaveRoutingCheckpoint(ctx, db.SaveRoutingCheckpointParams{Snapshot: "{}"})
		}
		return s.planNotifications(ctx, q, now, true)
	})
}

func (s *Store) planNotifications(ctx context.Context, q *db.Queries, now time.Time, force bool) error {
	if s.planner == nil {
		return nil
	}
	now = now.UTC()
	if !force {
		due, err := q.RoutingDue(ctx, now.UnixNano())
		if err != nil || !due {
			return err
		}
	}
	checkpoint, err := q.RoutingCheckpoint(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	alerts, err := q.RoutingAlerts(ctx, sql.NullInt64{Int64: now.UnixNano(), Valid: true})
	if err != nil {
		return err
	}
	incidents, err := q.RoutingIncidents(ctx)
	if err != nil {
		return err
	}
	if len(alerts)+len(incidents) > maxRecordingEntries {
		return ErrRecordingLimit
	}
	remaining := maxRecordingBytes
	var next time.Time
	entries := make([]Entry, len(alerts))
	for i, raw := range alerts {
		remaining -= len(raw)
		if remaining < 0 {
			return ErrRecordingLimit
		}
		var r Record
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			return err
		}
		if r.ChangeKind == "" {
			r.ChangeKind, r.ChangeAt, r.ChangeRevision = "opened", r.Occurrence.FirstSeenAt, 1
		}
		entries[i] = Entry{Sequence: int64(r.ChangeRevision), Kind: r.ChangeKind, ObservedAt: r.ChangeAt, Record: r}
		if next.IsZero() || r.Occurrence.ValidUntil.Before(next) {
			next = r.Occurrence.ValidUntil
		}
	}
	decisions := make([]Decision, len(incidents))
	for i, row := range incidents {
		remaining -= len(row.Snapshot)
		if remaining < 0 {
			return ErrRecordingLimit
		}
		if err := json.Unmarshal([]byte(row.Snapshot), &decisions[i].Incident); err != nil {
			return err
		}
		decisions[i].Sequence = row.Seq
	}
	silences, err := plannedSilences(ctx, q, now)
	if err != nil {
		return err
	}
	snapshot, due, batch, err := s.planner.Plan(ctx, checkpoint.Snapshot, now, entries, decisions, silences)
	if err != nil {
		return err
	}
	if len(snapshot) > maxRecordingBytes {
		return ErrRecordingLimit
	}
	if !due.IsZero() && (next.IsZero() || due.Before(next)) {
		next = due
	}
	var ns int64
	if !next.IsZero() {
		ns = next.UnixNano()
	}
	if batch.Reset || len(batch.Invalidate) > 0 || len(batch.Jobs) > 0 {
		if err := saveNotifications(ctx, q, batch); err != nil {
			return err
		}
	}
	var edge int64
	if !batch.SuppressionDue.IsZero() {
		edge = batch.SuppressionDue.UnixNano()
	}
	if snapshot == checkpoint.Snapshot && ns == checkpoint.NextNs && edge == checkpoint.SuppressionNs {
		return nil
	}
	return q.SaveRoutingCheckpoint(ctx, db.SaveRoutingCheckpointParams{Snapshot: snapshot, NextNs: ns, SuppressionNs: edge})
}

func (s *Store) AdvanceNotifications(ctx context.Context, now time.Time) error {
	return transaction(ctx, s.state, func(q *db.Queries) error { return s.planNotifications(ctx, q, now, false) })
}

func (s *Store) runNotificationTimers(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := s.AdvanceNotifications(ctx, now); err != nil && ctx.Err() == nil {
				slog.Warn("notification timer evaluation failed")
			}
		}
	}
}
