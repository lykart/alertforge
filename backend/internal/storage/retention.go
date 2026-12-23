package storage

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/lykart/alertforge/internal/storage/db"
)

type Retention struct {
	OccurrenceDays int
	JournalDays    int
}

func (s *Store) JournalDays() int { return s.retention.JournalDays }

func (r *Retention) defaults() error {
	if r.OccurrenceDays == 0 {
		r.OccurrenceDays = 90
	}
	if r.JournalDays == 0 {
		r.JournalDays = 30
	}
	if r.JournalDays < 1 || r.OccurrenceDays > 3650 || r.JournalDays > r.OccurrenceDays {
		return errors.New("invalid history retention periods")
	}
	return nil
}

// Prune uses one row budget across State and History.
func (s *Store) Prune(ctx context.Context, now time.Time, limit int) (int, error) {
	journal := now.UTC().AddDate(0, 0, -s.retention.JournalDays)
	period := now.UTC().AddDate(0, 0, -s.retention.OccurrenceDays)
	if limit < 1 || limit > maxBatch || now.IsZero() || !validTime(now) || !validTime(journal) || !validTime(period) {
		return 0, errors.New("invalid retention limit or time")
	}
	var count int
	pruneDecisions := func(q *db.Queries) error {
		n, err := q.PruneDecisions(ctx, db.PruneDecisionsParams{UpdatedNs: period.UnixNano(), Limit: int32(limit)})
		count = int(n)
		return err
	}
	if s.history != s.state {
		if err := transaction(ctx, s.state, pruneDecisions); err != nil {
			return 0, err
		}
		if count == limit {
			return count, nil
		}
		buffer, err := db.New(s.state).Buffer(ctx)
		if err != nil || buffer.PendingBytes > 0 {
			return count, err
		}
		if err := checkSchema(ctx, s.history); err != nil {
			return count, err
		}
	}
	committed := count
	err := transaction(ctx, s.history, func(q *db.Queries) error {
		if s.history == s.state {
			if err := pruneDecisions(q); err != nil || count == limit {
				return err
			}
		}
		n, err := q.PruneChanges(ctx, db.PruneChangesParams{ObservedNs: journal.UnixNano(), Limit: int32(limit - count)})
		if err != nil {
			return err
		}
		count += int(n)
		if count == limit {
			return nil
		}
		ids, err := q.PruneTerminals(ctx, db.PruneTerminalsParams{ObservedNs: period.UnixNano(), Limit: int32(limit - count)})
		if err != nil {
			return err
		}
		for _, id := range ids {
			fp, err := q.PruneOccurrence(ctx, id)
			if err != nil {
				return err
			}
			if err := q.PruneIdentity(ctx, fp); err != nil {
				return err
			}
		}
		count += len(ids)
		if count == limit {
			return nil
		}
		cutoff := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -729)
		n, err = q.PruneEvents(ctx, db.PruneEventsParams{OccurredNs: cutoff.UnixNano(), Limit: int32(limit - count)})
		if err != nil {
			return err
		}
		count += int(n)
		if count == limit {
			return nil
		}
		n, err = q.PruneEventDays(ctx, db.PruneEventDaysParams{DayUtc: cutoff.Format(time.DateOnly), Limit: int32(limit - count)})
		count += int(n)
		return err
	})
	if err != nil {
		return committed, err
	}
	if count < limit {
		committed = count
		err = transaction(ctx, s.state, func(q *db.Queries) error {
			cutoff := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -729)
			n, err := q.PruneEventReceipts(ctx, db.PruneEventReceiptsParams{OccurredNs: cutoff.UnixNano(), Limit: int32(limit - count)})
			count += int(n)
			return err
		})
		if err != nil {
			return committed, err
		}
	}
	return count, nil
}

func (s *Store) runRetention(ctx context.Context) {
	const maxBatchSize = 100
	batch := maxBatchSize
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
		now := time.Now()
		n, err := s.PruneNotifications(attempt, now.Add(-7*24*time.Hour), batch)
		if err == nil && n < batch {
			var more int
			more, err = s.Prune(attempt, now, batch-n)
			n += more
		}
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("history cleanup failed")
			batch = max(1, batch/2)
		} else if n < batch {
			batch = maxBatchSize
		}
		delay := time.Minute
		if n == batch {
			delay = time.Second
		}
		timer.Reset(delay)
	}
}
