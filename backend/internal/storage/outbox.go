package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"golang.org/x/sys/unix"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage/db"
)

func (s *Store) journal(ctx context.Context, q *db.Queries, e Entry) error {
	if s.state == s.history {
		return writeHistory(ctx, q, e)
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return s.enqueueHistory(ctx, q, payload, e.Kind == string(alert.Updated), e.ObservedAt)
}

func (s *Store) enqueueHistory(ctx context.Context, q *db.Queries, payload []byte, lowPriority bool, observed time.Time) error {
	stats, err := q.Buffer(ctx)
	if err != nil {
		return err
	}
	limit := s.maxBufferBytes
	if lowPriority {
		limit -= limit / 4
	}
	size := int64(len(payload))
	if size > limit-stats.PendingBytes || !hasBufferSpace(s.stateDir, size) {
		if observed.IsZero() {
			return ErrEventBackpressure
		}
		return q.RecordGap(ctx, sql.NullInt64{Int64: observed.UnixNano(), Valid: true})
	}
	seq, err := q.NextSequence(ctx)
	if err != nil {
		return err
	}
	if err := q.Enqueue(ctx, db.EnqueueParams{Seq: seq, Payload: string(payload), SizeBytes: size}); err != nil {
		return err
	}
	return q.AddBytes(ctx, size)
}

// Leave space for operational writes. This is a soft floor, not a filesystem quota.
func hasBufferSpace(dir string, size int64) bool {
	const reserve = 16 << 20
	var stat unix.Statfs_t
	if err := unix.Statfs(dir, &stat); err != nil {
		return false
	}
	return uint64(stat.Bavail)*uint64(stat.Bsize) >= uint64(size)+reserve
}

// Export commits history before acknowledging local rows. No local transaction
// is held during network I/O; retries are guarded by the occurrence revision.
func (s *Store) Export(ctx context.Context, limit int) (int, error) {
	if limit < 1 || limit > maxBatch {
		return 0, errors.New("invalid export batch limit")
	}
	if s.state == s.history {
		return 0, nil
	}
	rows, err := db.New(s.state).Pending(ctx, int32(limit))
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	if err := checkSchema(ctx, s.history); err != nil {
		return 0, err
	}
	err = transaction(ctx, s.history, func(q *db.Queries) error {
		for _, row := range rows {
			var e struct {
				Entry
				Event *pendingEvent
			}
			if err := json.Unmarshal([]byte(row.Payload), &e); err != nil {
				return err
			}
			if e.Event != nil {
				if err := writeEvent(ctx, q, *e.Event); err != nil {
					return err
				}
				continue
			}
			if err := writeHistory(ctx, q, e.Entry); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	count := 0
	err = transaction(ctx, s.state, func(q *db.Queries) error {
		var removed int64
		for _, row := range rows {
			n, err := q.Acknowledge(ctx, row.Seq)
			if err != nil {
				return err
			}
			removed += n * row.SizeBytes
			count += int(n)
		}
		return q.AddBytes(ctx, -removed)
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}
