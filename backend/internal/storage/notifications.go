package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/storage/db"
)

const (
	maxPendingNotifications = 10_000
	maxNotificationBytes    = 64 << 20
	// Reserve both history events per attempt so a full queue can still drain.
	notificationReserve = 256*notification.MaxAttempts + 128
)

var ErrNotificationLimit = errors.New("pending notification limit exceeded")

func saveNotifications(ctx context.Context, q *db.Queries, b notification.Batch) error {
	if (b.Reset || len(b.Invalidate) > 0) && (b.At.IsZero() || !validTime(b.At)) {
		return errors.New("invalid notification invalidation time")
	}
	if b.Reset {
		if err := q.ResetNotifications(ctx, b.At.UnixNano()); err != nil {
			return err
		}
	} else {
		for group, stale := range b.Prune {
			rows, err := q.ActiveGroupNotifications(ctx, group)
			if err != nil {
				return err
			}
			for _, raw := range rows {
				var j notification.Job
				if err := json.Unmarshal([]byte(raw), &j); err != nil {
					return err
				}
				changed, err := j.Prune(stale, b.At)
				if err != nil {
					return err
				}
				if changed {
					if err := updateNotification(ctx, q, j); err != nil {
						return err
					}
				}
			}
		}
		for _, group := range b.Invalidate {
			if err := q.InvalidateNotifications(ctx, db.InvalidateNotificationsParams{
				UpdatedNs: b.At.UnixNano(), GroupID: group,
			}); err != nil {
				return err
			}
		}
	}
	pending := false
	for _, j := range b.Jobs {
		if j.ID == "" || j.GroupID == "" || (j.Status != "pending" && j.Status != "shadow") ||
			j.Attempts != 0 || len(j.History) != 0 {
			return errors.New("invalid new notification")
		}
		if j.CreatedAt.IsZero() {
			j.CreatedAt = b.At
		}
		if j.UpdatedAt.IsZero() {
			j.UpdatedAt = j.CreatedAt
		}
		if j.Status == "pending" {
			pending = true
			if j.DueAt.IsZero() {
				j.DueAt = j.CreatedAt
			}
		}
		if j.CreatedAt.IsZero() || !validTime(j.CreatedAt) || !validTime(j.UpdatedAt) || !validTime(j.DueAt) {
			return errors.New("invalid notification time")
		}
		seq, err := q.NextNotification(ctx)
		if err != nil {
			return err
		}
		j.Sequence = seq
		data, err := json.Marshal(j)
		if err != nil {
			return err
		}
		if err := q.InsertNotification(ctx, db.InsertNotificationParams{
			Seq: seq, ID: j.ID, GroupID: j.GroupID, Status: j.Status, UpdatedNs: j.UpdatedAt.UnixNano(),
			DueNs: j.DueAt.UnixNano(), Snapshot: string(data), SizeBytes: int64(len(data)) + notificationReserve,
		}); err != nil {
			return err
		}
	}
	if !pending {
		return nil
	}
	usage, err := q.NotificationUsage(ctx)
	if err != nil {
		return err
	}
	if usage.Jobs > maxPendingNotifications || usage.Bytes > maxNotificationBytes {
		return ErrNotificationLimit
	}
	return nil
}

func recordAttempt(j *notification.Job, at time.Time, outcome string) {
	j.History = append(j.History, notification.Attempt{Number: j.Attempts, At: at.UTC(), Outcome: outcome})
}

func updateNotification(ctx context.Context, q *db.Queries, j notification.Job) error {
	if !validTime(j.DueAt) {
		return errors.New("invalid notification deadline")
	}
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return q.UpdateNotification(ctx, db.UpdateNotificationParams{
		Seq: j.Sequence, Status: j.Status, Attempts: int32(j.Attempts), UpdatedNs: j.UpdatedAt.UnixNano(),
		DueNs: j.DueAt.UnixNano(), Snapshot: string(data),
	})
}

func (s *Store) Claim(ctx context.Context, now time.Time, lease time.Duration) (notification.Job, bool, error) {
	if now.IsZero() || !validTime(now) || lease <= 0 {
		return notification.Job{}, false, errors.New("invalid notification claim time or lease")
	}
	var claimed notification.Job
	err := transaction(ctx, s.state, func(q *db.Queries) error {
		// Let expiry commit invalidations first. Claims must drain even when
		// producing the next batch of timer jobs would exceed capacity.
		if s.planner != nil {
			due, err := q.SuppressionDue(ctx, now.UnixNano())
			if err != nil || due {
				return err
			}
			expired, err := q.Due(ctx, db.DueParams{DeadlineNs: sql.NullInt64{Int64: now.UnixNano(), Valid: true}, Limit: 1})
			if err != nil || len(expired) > 0 {
				return err
			}
		}
		for {
			snapshot, err := q.DueNotification(ctx, now.UnixNano(), s.stateDir != "")
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			var j notification.Job
			if err := json.Unmarshal([]byte(snapshot), &j); err != nil {
				return err
			}
			j.UpdatedAt = now.UTC()
			if j.Status == "sending" {
				recordAttempt(&j, j.DueAt, "lease_expired")
			}
			if j.Attempts >= notification.MaxAttempts {
				j.Status, j.DueAt = "failed", time.Time{}
				if err := updateNotification(ctx, q, j); err != nil {
					return err
				}
				continue
			}
			j.Attempts++
			j.Status, j.DueAt = "sending", now.UTC().Add(lease)
			recordAttempt(&j, now, j.Status)
			claimed = j
			return updateNotification(ctx, q, j)
		}
	})
	if err != nil {
		return notification.Job{}, false, err
	}
	return claimed, claimed.ID != "", nil
}

// Recheck after rate limiting: resolution may have invalidated the lease.
func (s *Store) Current(ctx context.Context, j notification.Job, now time.Time) (bool, error) {
	if err := checkLeader(ctx, s.state); err != nil {
		return false, err
	}
	if !j.DueAt.After(now) || j.Attempts < 1 || j.Attempts > notification.MaxAttempts {
		return false, nil
	}
	q := db.New(s.state)
	due, err := q.SuppressionDue(ctx, now.UnixNano())
	if err != nil || due {
		return false, err
	}
	expired, err := q.Due(ctx, db.DueParams{DeadlineNs: sql.NullInt64{Int64: now.UnixNano(), Valid: true}, Limit: 1})
	if err != nil || len(expired) > 0 {
		return false, err
	}
	_, err = q.SendingNotification(ctx, db.SendingNotificationParams{ID: j.ID, Attempts: int32(j.Attempts)})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) Finish(ctx context.Context, token notification.Job, now time.Time, outcome string) error {
	if now.IsZero() || !validTime(now) || (outcome != "delivered" && outcome != "retry" && outcome != "failed") {
		return errors.New("invalid notification completion")
	}
	if token.Attempts < 1 || token.Attempts > notification.MaxAttempts {
		return nil
	}
	return transaction(ctx, s.state, func(q *db.Queries) error {
		// The state writer lock holds the comparison through the update.
		row, err := q.SendingNotification(ctx, db.SendingNotificationParams{
			ID: token.ID, Attempts: int32(token.Attempts),
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var j notification.Job
		if err := json.Unmarshal([]byte(row.Snapshot), &j); err != nil {
			return err
		}
		j.DueAt = time.Time{}
		if outcome == "retry" {
			if j.Attempts >= notification.MaxAttempts {
				outcome = "failed"
			} else {
				j.DueAt = now.UTC().Add(max(notification.Backoff(j.Attempts), min(token.RetryAfter, 24*time.Hour)))
			}
		}
		j.Status, j.UpdatedAt = outcome, now.UTC()
		recordAttempt(&j, now, outcome)
		return updateNotification(ctx, q, j)
	})
}

func (s *Store) Notifications(ctx context.Context, status string, after int64, limit int) ([]notification.Job, error) {
	if after < 0 || limit < 1 || limit > maxBatch {
		return nil, errors.New("invalid notification cursor or limit")
	}
	last := int64(math.MaxInt64)
	if after > 0 {
		last = after - 1
	}
	rows, err := db.New(s.state).Notifications(ctx, db.NotificationsParams{Seq: last, Status: status, Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	jobs := make([]notification.Job, len(rows))
	for i, row := range rows {
		j := &jobs[i]
		if err := json.Unmarshal([]byte(row.Snapshot), j); err != nil {
			return nil, err
		}
		j.Payload, j.Destination = nil, ""
		// Bulk invalidation stores the terminal event without rewriting payloads.
		if row.Status == "obsolete" {
			j.UpdatedAt = time.Unix(0, row.UpdatedNs).UTC()
			if j.Status == "sending" {
				recordAttempt(j, j.UpdatedAt, "obsolete")
			}
			j.Status, j.DueAt = row.Status, time.Time{}
		}
	}
	return jobs, nil
}

func (s *Store) PruneNotifications(ctx context.Context, before time.Time, limit int) (int, error) {
	if before.IsZero() || !validTime(before) || limit < 1 || limit > maxBatch {
		return 0, errors.New("invalid notification cutoff or limit")
	}
	var count int64
	err := transaction(ctx, s.state, func(q *db.Queries) error {
		var err error
		count, err = q.PruneNotifications(ctx, db.PruneNotificationsParams{UpdatedNs: before.UnixNano(), Limit: int32(limit)})
		return err
	})
	if err != nil {
		return 0, err
	}
	return int(count), nil
}
