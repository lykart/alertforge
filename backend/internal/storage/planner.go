package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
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
	if s.companionSource != "" {
		c, err := readCompanion(ctx, db.New(s.state))
		if err != nil {
			return view, err
		}
		for _, a := range c.Active {
			if a.State == "suppressed" {
				view.Muted[a.ID] = []string{"alertmanager:suppressed"}
			}
		}
	}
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
	maps.Copy(view.Muted, snapshot.Muted)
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
	var inputs RoutingInputs
	if err := s.routingInputs(ctx, q, now, &inputs); err != nil {
		return err
	}
	return s.reconcile(ctx, q, now, checkpoint, inputs)
}

type RoutingInputs struct {
	Alerts    []Entry
	Incidents []Decision
	next      time.Time
}

func (s *Store) routingInputs(ctx context.Context, q *db.Queries, now time.Time, inputs *RoutingInputs) error {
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
	entries := make([]Entry, 0, len(alerts))
	for _, raw := range alerts {
		remaining -= len(raw)
		if remaining < 0 {
			return ErrRecordingLimit
		}
		var r Record
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			return err
		}
		if s.companionSource != "" && r.SourceID == s.companionSource {
			continue
		}
		if r.ChangeKind == "" {
			r.ChangeKind, r.ChangeAt, r.ChangeRevision = "opened", r.Occurrence.FirstSeenAt, 1
		}
		entries = append(entries, Entry{Sequence: int64(r.ChangeRevision), Kind: r.ChangeKind, ObservedAt: r.ChangeAt, Record: r})
		if inputs.next.IsZero() || r.Occurrence.ValidUntil.Before(inputs.next) {
			inputs.next = r.Occurrence.ValidUntil
		}
	}
	decisions := make([]Decision, 0, len(incidents))
	for _, row := range incidents {
		remaining -= len(row.Snapshot)
		if remaining < 0 {
			return ErrRecordingLimit
		}
		d := Decision{Sequence: row.Seq}
		if err := json.Unmarshal([]byte(row.Snapshot), &d.Incident); err != nil {
			return err
		}
		passive := false
		for _, m := range d.Incident.Members {
			if s.companionSource != "" && m.SourceID == s.companionSource {
				passive = true
				break
			}
		}
		if !passive {
			decisions = append(decisions, d)
		}
	}
	inputs.Alerts, inputs.Incidents = entries, decisions
	return nil
}

func (s *Store) reconcile(ctx context.Context, q *db.Queries, now time.Time, checkpoint db.RoutingCheckpointRow, inputs RoutingInputs) error {
	next := inputs.next
	silences, err := plannedSilences(ctx, q, now)
	if err != nil {
		return err
	}
	snapshot, due, batch, err := s.planner.Plan(ctx, checkpoint.Snapshot, now, inputs.Alerts, inputs.Incidents, silences)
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
