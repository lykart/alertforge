package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"math"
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

func (s *Store) currentPlanner() NotificationPlanner {
	s.plannerMu.RLock()
	defer s.plannerMu.RUnlock()
	return s.planner
}

func (s *Store) Suppression(ctx context.Context) (SuppressionView, error) {
	planner := s.currentPlanner()
	view := SuppressionView{Enabled: planner != nil, Muted: map[string][]string{}}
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
	if p, ok := planner.(interface{ SuppressionPolicy() *suppression.Policy }); ok {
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

func (s *Store) ConfigureNotifications(ctx context.Context, p NotificationPlanner, now time.Time) error {
	return s.configureNotifications(ctx, p, now, "")
}

func (s *Store) ReloadNotifications(ctx context.Context, p NotificationPlanner, now time.Time, actor string) error {
	if actor == "" {
		return errors.New("missing reload actor")
	}
	return s.configureNotifications(ctx, p, now, actor)
}

func (s *Store) configureNotifications(ctx context.Context, p NotificationPlanner, now time.Time, actor string) error {
	var locked bool
	err := transaction(ctx, s.state, func(q *db.Queries) error {
		if actor != "" {
			err := insertAudit(ctx, q, AuditRecord{At: now, Actor: actor, Action: "config.reload", Resource: "notifications"})
			if err != nil || p == nil {
				return err
			}
		}
		// Take the writer lock first; keep readers on the old planner until commit.
		s.plannerMu.Lock()
		locked = true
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
		return s.fullPlan(ctx, q, now.UTC(), p)
	})
	if locked {
		if err == nil {
			s.planner = p
		}
		s.plannerMu.Unlock()
	}
	return err
}

func (s *Store) planNotifications(ctx context.Context, q *db.Queries, now time.Time, force bool) error {
	p := s.currentPlanner()
	if p == nil {
		return nil
	}
	now = now.UTC()
	if !force {
		due, err := q.RoutingDue(ctx, now.UnixNano())
		if err != nil || !due {
			return err
		}
		return s.planAdditions(ctx, q, now, nil)
	}
	return s.fullPlan(ctx, q, now, p)
}

func (s *Store) fullPlan(ctx context.Context, q *db.Queries, now time.Time, p NotificationPlanner) error {
	checkpoint, err := q.RoutingCheckpoint(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var inputs RoutingInputs
	if err := s.routingInputs(ctx, q, now, &inputs); err != nil {
		return err
	}
	return reconcile(ctx, q, now, checkpoint, inputs, p)
}

type RoutingInputs struct {
	Alerts    []Entry
	Incidents []Decision
	next      time.Time
}

type incrementalPlanner interface {
	PlanAdditions(context.Context, string, time.Time, []Entry, int) (string, time.Time, notification.Batch, error)
}

// Only new identities can be appended without removing existing memberships.
func (s *Store) planAdditions(ctx context.Context, q *db.Queries, at time.Time, added []Entry) error {
	full := func() error { return s.planNotifications(ctx, q, at, true) }
	p, ok := s.currentPlanner().(incrementalPlanner)
	if !ok || s.companionSource != "" {
		return full()
	}
	cp, err := q.RoutingCheckpoint(ctx)
	if err != nil {
		return err
	}
	if cp.SuppressionNs != 0 {
		return full()
	}
	for _, entry := range added {
		deadline := entry.Record.Occurrence.ValidUntil
		if !deadline.After(at) || deadline.UnixNano() == math.MaxInt64 {
			return full()
		}
	}
	count, size, deadline, incidents, err := q.ActiveSize(ctx, at.UnixNano(), maxActiveEntries+1)
	if err != nil {
		return err
	}
	if count > maxActiveEntries || size > maxActiveBytes {
		return ErrRecordingLimit
	}
	if incidents || count == 0 {
		return full()
	}
	snapshot, due, batch, err := p.PlanAdditions(ctx, cp.Snapshot, at.UTC(), added, count)
	if err != nil {
		return err
	}
	if snapshot == "" {
		return full()
	}
	return savePlan(ctx, q, cp, snapshot, time.Unix(0, deadline).UTC(), due, batch)
}

func (s *Store) routingInputs(ctx context.Context, q *db.Queries, now time.Time, inputs *RoutingInputs) error {
	const page = 512
	left, remaining := maxActiveEntries, maxActiveBytes
	alerts := db.RoutingAlertsParams{AfterNs: min(now.UnixNano(), math.MaxInt64-1) + 1, PageSize: page}
	for {
		rows, err := q.RoutingAlerts(ctx, alerts)
		if err != nil {
			return err
		}
		left -= len(rows)
		if left < 0 {
			return ErrRecordingLimit
		}
		for _, row := range rows {
			remaining -= len(row.Snapshot)
			if remaining < 0 {
				return ErrRecordingLimit
			}
			var r Record
			if err := json.Unmarshal([]byte(row.Snapshot), &r); err != nil {
				return err
			}
			if s.companionSource != "" && r.SourceID == s.companionSource {
				continue
			}
			if r.ChangeKind == "" {
				r.ChangeKind, r.ChangeAt, r.ChangeRevision = "opened", r.Occurrence.FirstSeenAt, 1
			}
			inputs.Alerts = append(inputs.Alerts, Entry{Sequence: int64(r.ChangeRevision), Kind: r.ChangeKind, ObservedAt: r.ChangeAt, Record: r})
			if inputs.next.IsZero() || r.Occurrence.ValidUntil.Before(inputs.next) {
				inputs.next = r.Occurrence.ValidUntil
			}
		}
		if len(rows) < page {
			break
		}
		last := rows[len(rows)-1]
		alerts.AfterNs, alerts.AfterKey = last.DeadlineNs.Int64, last.Fingerprint
	}
	incidents := db.RoutingIncidentsParams{Limit: page}
	for {
		rows, err := q.RoutingIncidents(ctx, incidents)
		if err != nil {
			return err
		}
		left -= len(rows)
		if left < 0 {
			return ErrRecordingLimit
		}
		for _, row := range rows {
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
				inputs.Incidents = append(inputs.Incidents, d)
			}
		}
		if len(rows) < page {
			return nil
		}
		incidents.Seq = rows[len(rows)-1].Seq
	}
}

func reconcile(ctx context.Context, q *db.Queries, now time.Time, checkpoint db.RoutingCheckpointRow, inputs RoutingInputs, p NotificationPlanner) error {
	next := inputs.next
	silences, err := plannedSilences(ctx, q, now)
	if err != nil {
		return err
	}
	snapshot, due, batch, err := p.Plan(ctx, checkpoint.Snapshot, now, inputs.Alerts, inputs.Incidents, silences)
	if err != nil {
		return err
	}
	return savePlan(ctx, q, checkpoint, snapshot, next, due, batch)
}

func savePlan(ctx context.Context, q *db.Queries, checkpoint db.RoutingCheckpointRow, snapshot string, next, due time.Time, batch notification.Batch) error {
	if len(snapshot) > maxActiveBytes {
		return ErrRecordingLimit
	}
	if !due.IsZero() && (next.IsZero() || due.Before(next)) {
		next = due
	}
	var ns int64
	if !next.IsZero() {
		ns = next.UnixNano()
	}
	if batch.Reset || len(batch.Invalidate) > 0 || len(batch.Prune) > 0 || len(batch.Jobs) > 0 {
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
