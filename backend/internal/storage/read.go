package storage

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lykart/alertforge/internal/alert"
)

type Filter struct {
	SourceID string
	Status   alert.Status
	Muted    *bool
	Labels   map[string]string
	From, To time.Time
	Before   time.Time
	BeforeID string
	Limit    int
}

const historySelect = `SELECT o.id, o.start_ns, i.source_id, i.labels, o.snapshot
FROM alert_occurrences o JOIN alert_identities i ON i.fingerprint = o.fingerprint`

func (s *Store) Find(ctx context.Context, id string) (Record, error) {
	row := s.history.QueryRowContext(ctx, historySelect+" WHERE o.id = $1", id)
	r, _, _, err := scanHistory(row, nil)
	return r, err
}

const maxPage = 101

func (s *Store) List(ctx context.Context, f Filter) ([]Record, error) {
	if f.Limit < 1 || f.Limit > maxPage || f.Before.IsZero() != (f.BeforeID == "") ||
		!validTime(f.From) || !validTime(f.To) || !validTime(f.Before) {
		return nil, errors.New("invalid history limit, cursor or time")
	}

	records := make([]Record, 0, f.Limit)
	var muted map[string][]string
	var ids []string
	if f.Muted != nil {
		view, err := s.Suppression(ctx)
		if err != nil {
			return nil, err
		}
		muted = view.Muted
		if *f.Muted {
			if len(muted) == 0 || f.Status != "" && f.Status != alert.Firing {
				return records, nil
			}
			ids = slices.Sorted(maps.Keys(muted))
		}
	}
	for len(records) < f.Limit {
		query, args := historyQuery(f, ids)
		rows, err := s.history.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		count := 0
		for rows.Next() {
			r, start, match, err := scanHistory(rows, f.Labels)
			if err != nil {
				_ = rows.Close()
				return nil, err
			}
			count++
			f.Before, f.BeforeID = time.Unix(0, start), r.ID
			if f.Muted != nil && *f.Muted != (r.Occurrence.Status == alert.Firing && len(muted[r.ID]) > 0) {
				continue
			}
			if match && (f.Status == "" || r.Occurrence.Status == f.Status) {
				records = append(records, r)
				if len(records) == f.Limit {
					break
				}
			}
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if count < maxPage {
			break
		}
	}
	return records, nil
}

func historyQuery(f Filter, ids []string) (string, []any) {
	var args []any
	bind := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	q := historySelect + " WHERE 1=1"
	if len(ids) > 0 {
		params := make([]string, len(ids))
		for i, id := range ids {
			params[i] = bind(id)
		}
		q += " AND o.id IN (" + strings.Join(params, ",") + ")"
	}
	if f.SourceID != "" {
		q += " AND i.source_id = " + bind(f.SourceID)
	}
	if !f.From.IsZero() {
		q += " AND o.start_ns >= " + bind(f.From.UnixNano())
	}
	if !f.To.IsZero() {
		q += " AND o.start_ns < " + bind(f.To.UnixNano())
	}
	if !f.Before.IsZero() {
		q += " AND (o.start_ns, o.id) < (" + bind(f.Before.UnixNano()) + ", " + bind(f.BeforeID) + ")"
	}
	limit := f.Limit
	// Decode both JSON fields in Go: labels and annotations can contain escaped NULs.
	if len(f.Labels) != 0 || f.Status != "" || f.Muted != nil {
		limit = maxPage
	}
	return q + " ORDER BY o.start_ns DESC, o.id DESC LIMIT " + bind(limit), args
}

func scanHistory(row interface{ Scan(...any) error }, labels map[string]string) (Record, int64, bool, error) {
	var r Record
	var start int64
	var raw, snapshot []byte
	if err := row.Scan(&r.ID, &start, &r.SourceID, &raw, &snapshot); err != nil {
		return Record{}, 0, false, err
	}
	if err := json.Unmarshal(raw, &r.Labels); err != nil {
		return Record{}, 0, false, err
	}
	for k, want := range labels {
		if got, ok := r.Labels[k]; !ok || got != want {
			return r, start, false, nil
		}
	}
	if err := json.Unmarshal(snapshot, &r.Occurrence); err != nil {
		return Record{}, 0, false, err
	}
	return r, start, true, nil
}
