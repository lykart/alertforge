package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/lykart/alertforge/internal/storage/db"
	"github.com/lykart/alertforge/internal/suppression"
)

var (
	ErrSilenceConflict = errors.New("silence revision conflict or already expired")
	ErrSilenceNotFound = errors.New("silence not found")
	ErrSilenceInvalid  = errors.New("invalid silence")
	ErrSilenceLimit    = errors.New("silence limit reached")
)

func (s *Store) Silences(ctx context.Context, id string, at time.Time) ([]suppression.Silence, error) {
	if at.IsZero() || !validTime(at) {
		return nil, ErrSilenceInvalid
	}
	q := db.New(s.state)
	if id == "" {
		rows, err := q.SilenceHeads(ctx, at.UnixNano())
		if err != nil {
			return nil, err
		}
		return decodeSilences(rows, at)
	}
	rows, err := q.SilenceAudit(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrSilenceNotFound
	}
	return decodeSilences(rows, at)
}

func plannedSilences(ctx context.Context, q *db.Queries, at time.Time) ([]suppression.Silence, error) {
	rows, err := q.PlannedSilences(ctx, at.UnixNano())
	if err != nil {
		return nil, err
	}
	return decodeSilences(rows, at)
}

func decodeSilences(rows []string, at time.Time) ([]suppression.Silence, error) {
	out := make([]suppression.Silence, len(rows))
	for i, row := range rows {
		if err := json.Unmarshal([]byte(row), &out[i]); err != nil {
			return nil, err
		}
		out[i].Status = out[i].State(at)
	}
	return out, nil
}

func (s *Store) SaveSilence(ctx context.Context, v suppression.Silence, actor string, at time.Time) (suppression.Silence, error) {
	v.StartsAt, v.EndsAt = v.StartsAt.UTC(), v.EndsAt.UTC()
	v.ExpiredAt = time.Time{}
	v.Status = ""
	if err := suppression.Validate(v); err != nil {
		return suppression.Silence{}, fmt.Errorf("%w: %w", ErrSilenceInvalid, err)
	}
	return s.writeSilence(ctx, v, actor, at.UTC(), false)
}

func (s *Store) ExpireSilence(ctx context.Context, id string, revision int64, actor string, at time.Time) (suppression.Silence, error) {
	return s.writeSilence(ctx, suppression.Silence{ID: id, Revision: revision}, actor, at.UTC(), true)
}

// ReplaceSilence expires the previous head and creates its successor atomically.
func (s *Store) ReplaceSilence(ctx context.Context, v suppression.Silence, actor string, at time.Time) (suppression.Silence, error) {
	if v.ID == "" || v.Revision < 1 || suppression.Validate(v) != nil {
		return suppression.Silence{}, ErrSilenceInvalid
	}
	at = at.UTC()
	err := transaction(ctx, s.state, func(q *db.Queries) error {
		old := suppression.Silence{ID: v.ID, Revision: v.Revision}
		if err := writeSilenceRevision(ctx, q, &old, actor, at, true); err != nil {
			return err
		}
		v.ID, v.Revision, v.ExpiredAt = "", 0, time.Time{}
		if err := writeSilenceRevision(ctx, q, &v, actor, at, false); err != nil {
			return err
		}
		return s.planNotifications(ctx, q, at, true)
	})
	if err != nil {
		return suppression.Silence{}, err
	}
	return v, nil
}

func (s *Store) writeSilence(ctx context.Context, v suppression.Silence, actor string, at time.Time, expire bool) (suppression.Silence, error) {
	err := transaction(ctx, s.state, func(q *db.Queries) error {
		if err := writeSilenceRevision(ctx, q, &v, actor, at, expire); err != nil {
			return err
		}
		return s.planNotifications(ctx, q, at, true)
	})
	if err != nil {
		return suppression.Silence{}, err
	}
	return v, nil
}

func writeSilenceRevision(ctx context.Context, q *db.Queries, v *suppression.Silence, actor string, at time.Time, expire bool) error {
	if at.IsZero() || !validTime(at) || strings.TrimSpace(actor) == "" || !utf8.ValidString(actor) ||
		(v.ID == "" && (expire || v.Revision != 0)) || (v.ID != "" && v.Revision < 1) {
		return ErrSilenceInvalid
	}
	if v.ID == "" {
		count, err := q.CountPlannedSilences(ctx, at.UnixNano())
		if err != nil {
			return err
		}
		if count >= 200 {
			return ErrSilenceLimit
		}
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		v.ID = id.String()
	} else {
		head, err := supersedeSilence(ctx, q, v.ID, v.Revision, at)
		if err != nil {
			return err
		}
		if v.CreatedBy == nil {
			v.CreatedBy, v.Annotations = head.CreatedBy, head.Annotations
		}
		if expire {
			*v = head
			if v.CreatedBy == nil {
				v.CreatedBy = &head.Actor
			}
			v.ExpiredAt = at
		} else if v.StartsAt.Before(at) && !v.StartsAt.Equal(head.StartsAt) {
			return ErrSilenceInvalid
		} else if v.Revision >= 499 {
			// Reserve the last revision for manual expiration.
			return ErrSilenceLimit
		}
	}
	if !expire && !v.EndsAt.After(at) {
		return ErrSilenceInvalid
	}
	v.Revision++
	v.Actor, v.UpdatedAt = actor, at
	return insertSilenceRevision(ctx, q, v, at)
}

func insertSilenceRevision(ctx context.Context, q *db.Queries, v *suppression.Silence, at time.Time) error {
	v.Status = v.State(at)
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	end := v.EndsAt
	expire := !v.ExpiredAt.IsZero()
	if expire {
		end = v.ExpiredAt
	}
	if err := q.InsertSilence(ctx, db.InsertSilenceParams{
		ID: v.ID, Revision: v.Revision, Expired: expire, EndNs: end.UnixNano(), Snapshot: string(data),
	}); err != nil {
		return err
	}
	return insertAudit(ctx, q, AuditRecord{
		At: at, Actor: v.Actor, Action: silenceAction(v.Revision, expire), Resource: v.ID, Revision: v.Revision,
	})
}

func supersedeSilence(ctx context.Context, q *db.Queries, id string, revision int64, at time.Time) (suppression.Silence, error) {
	var head suppression.Silence
	row, err := q.SilenceHead(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return head, ErrSilenceNotFound
	}
	if err != nil {
		return head, err
	}
	if err := json.Unmarshal([]byte(row), &head); err != nil {
		return head, err
	}
	if head.Revision != revision || !head.ExpiredAt.IsZero() || head.State(at) == "expired" {
		return head, ErrSilenceConflict
	}
	return head, retireSilenceHead(ctx, q, id, revision)
}

func retireSilenceHead(ctx context.Context, q *db.Queries, id string, revision int64) error {
	n, err := q.SupersedeSilence(ctx, db.SupersedeSilenceParams{ID: id, Revision: revision})
	if err == nil && n != 1 {
		return ErrSilenceConflict
	}
	return err
}
