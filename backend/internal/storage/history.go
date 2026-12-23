package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage/db"
)

func (s *Store) Timeline(ctx context.Context, id string, after int64, limit int) ([]Entry, error) {
	if after < 0 || limit < 1 || limit > maxBatch {
		return nil, errors.New("invalid timeline cursor or limit")
	}
	rows, err := db.New(s.history).Timeline(ctx, db.TimelineParams{
		OccurrenceID: id, Seq: after, Limit: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(rows))
	for _, row := range rows {
		if row.SchemaVersion != 1 {
			return nil, errors.New("unsupported journal version")
		}
		r := Record{ID: id, SourceID: row.SourceID}
		if err := json.Unmarshal([]byte(row.Labels), &r.Labels); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(row.Snapshot), &r.Occurrence); err != nil {
			return nil, err
		}
		entries = append(entries, Entry{
			Sequence: row.Seq, Kind: row.Kind, ObservedAt: time.Unix(0, row.ObservedNs).UTC(), Record: r,
		})
	}
	return entries, nil
}

func writeHistory(ctx context.Context, q *db.Queries, e Entry) error {
	if e.Kind == "late_resolution" {
		if err := correctPeriod(ctx, q, &e); err != nil || e.Kind == string(alert.Unchanged) {
			return err
		}
	}
	r := e.Record
	o := r.Occurrence
	fp := key(o.Fingerprint)
	labels, err := json.Marshal(r.Labels)
	if err != nil {
		return err
	}
	if err := q.SaveIdentity(ctx, db.SaveIdentityParams{
		Fingerprint: fp, SourceID: r.SourceID, Labels: string(labels),
	}); err != nil {
		return err
	}
	snapshot, err := json.Marshal(o)
	if err != nil {
		return err
	}
	changed, err := q.SaveOccurrence(ctx, db.SaveOccurrenceParams{
		ID: r.ID, Fingerprint: fp, StartNs: o.StartsAt.UnixNano(),
		Revision: int64(o.Revision), Snapshot: string(snapshot),
	})
	if err != nil || changed == 0 {
		return err
	}
	seq, err := q.NextSequence(ctx)
	if err != nil {
		return err
	}
	return q.AppendChange(ctx, db.AppendChangeParams{
		Seq: seq, OccurrenceID: r.ID, Revision: int64(o.Revision),
		Kind: e.Kind, ObservedNs: e.ObservedAt.UnixNano(), Snapshot: string(snapshot),
	})
}

func correctPeriod(ctx context.Context, q *db.Queries, e *Entry) error {
	o := e.Record.Occurrence
	row, err := q.Historical(ctx, db.HistoricalParams{Fingerprint: key(o.Fingerprint), StartNs: o.StartsAt.UnixNano()})
	if errors.Is(err, sql.ErrNoRows) {
		e.Kind = string(alert.Closed)
		return nil
	}
	if err != nil {
		return err
	}
	var old alert.Occurrence
	if err := json.Unmarshal([]byte(row.Snapshot), &old); err != nil {
		return err
	}
	result, err := alert.Apply(&old, alert.Observation{
		Fingerprint: o.Fingerprint, StartsAt: o.StartsAt, ObservedAt: e.ObservedAt,
		Status: alert.Resolved, EndsAt: o.EndsAt, Annotations: o.Annotations,
	}, alert.DefaultResolveTimeout)
	if err != nil {
		return err
	}
	e.Record.ID = row.ID
	e.Record.Occurrence = result.Current
	e.Kind = string(result.Change)
	return nil
}
