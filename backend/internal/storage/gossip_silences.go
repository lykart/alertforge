package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/lykart/alertforge/internal/storage/db"
	"github.com/lykart/alertforge/internal/suppression"
)

var errGossipSQLite = errors.New("silence gossip requires SQLite state")

func (s *Store) GossipSilences(ctx context.Context) ([]suppression.Silence, error) {
	if s.stateDir == "" {
		return nil, errGossipSQLite
	}
	rows, err := s.state.QueryContext(ctx, `SELECT snapshot FROM silence_revisions WHERE is_latest ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []suppression.Silence{}
	remaining := 8 << 20
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		remaining -= len(data)
		if remaining < 0 {
			return nil, ErrSilenceLimit
		}
		var v suppression.Silence
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		out = append(out, gossipHead(v))
	}
	return out, rows.Err()
}

// Keep the display author, but never replicate local CAS, principal or derived status.
func gossipHead(v suppression.Silence) suppression.Silence {
	if v.CreatedBy == nil {
		author := v.Actor
		v.CreatedBy = &author
	}
	v.Revision, v.Actor, v.Status = 0, "", ""
	v.StartsAt, v.EndsAt = v.StartsAt.UTC(), v.EndsAt.UTC()
	v.UpdatedAt, v.ExpiredAt = v.UpdatedAt.UTC(), v.ExpiredAt.UTC()
	return v
}

func validateGossipHead(v suppression.Silence) error {
	id, err := uuid.Parse(v.ID)
	if err != nil || id == uuid.Nil || id.String() != v.ID || v.Revision < 0 || v.Revision > 500 ||
		v.UpdatedAt.IsZero() || !validTime(v.UpdatedAt) || !v.UpdatedAt.Before(v.EndsAt) ||
		(!v.ExpiredAt.IsZero() && !v.ExpiredAt.Equal(v.UpdatedAt)) || suppression.Validate(v) != nil {
		return ErrSilenceInvalid
	}
	if v.CreatedBy != nil && !utf8.ValidString(*v.CreatedBy) || v.CreatedBy == nil && !utf8.ValidString(v.Actor) {
		return ErrSilenceInvalid
	}
	for k, value := range v.Annotations {
		if !utf8.ValidString(k) || !utf8.ValidString(value) {
			return ErrSilenceInvalid
		}
	}
	return nil
}

// Explicit expiration is irreversible. Equal timestamps use canonical JSON
// (UTC times, sorted map keys) so arrival order cannot break a tie.
func gossipWins(a, b suppression.Silence) bool {
	if a.ExpiredAt.IsZero() != b.ExpiredAt.IsZero() {
		return !a.ExpiredAt.IsZero()
	}
	if !a.UpdatedAt.Equal(b.UpdatedAt) {
		return a.UpdatedAt.After(b.UpdatedAt)
	}
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return bytes.Compare(left, right) > 0
}

func (s *Store) MergeGossipSilences(ctx context.Context, rows []suppression.Silence, at time.Time) error {
	if s.stateDir == "" {
		return errGossipSQLite
	}
	if at.IsZero() || !validTime(at) {
		return ErrSilenceInvalid
	}
	at = at.UTC()
	heads := make(map[string]suppression.Silence, len(rows))
	for _, v := range rows {
		if err := validateGossipHead(v); err != nil {
			return err
		}
		v = gossipHead(v)
		if prev, ok := heads[v.ID]; !ok || gossipWins(v, prev) {
			heads[v.ID] = v
		}
	}
	ids := slices.Sorted(maps.Keys(heads))
	return transaction(ctx, s.state, func(q *db.Queries) error {
		changed := false
		for _, id := range ids {
			v := heads[id]
			var local suppression.Silence
			row, err := q.SilenceHead(ctx, id)
			if err == nil {
				if err := json.Unmarshal([]byte(row), &local); err != nil {
					return err
				}
				if !gossipWins(v, gossipHead(local)) {
					continue
				}
				if local.Revision >= 500 || local.Revision >= 499 && v.ExpiredAt.IsZero() {
					return ErrSilenceLimit
				}
				if err := retireSilenceHead(ctx, q, id, local.Revision); err != nil {
					return err
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			v.Revision, v.Actor = local.Revision+1, "gossip"
			if err := insertSilenceRevision(ctx, q, &v, at); err != nil {
				return err
			}
			changed = true
		}
		if !changed {
			return nil
		}
		count, err := q.CountPlannedSilences(ctx, at.UnixNano())
		if err != nil {
			return err
		}
		if count > 200 {
			return ErrSilenceLimit
		}
		return s.planNotifications(ctx, q, at, true)
	})
}
