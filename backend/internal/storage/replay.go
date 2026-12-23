package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/lykart/alertforge/internal/alert"
)

var ErrRecordingLimit = errors.New("recording exceeds entry or JSON size limit")

const (
	maxRecordingEntries = 10_000
	maxRecordingBytes   = 32 << 20
)

const recordingQuery = `WITH prior AS (
    SELECT seq, ROW_NUMBER() OVER (
        PARTITION BY occurrence_id ORDER BY observed_ns DESC, seq DESC
    ) AS position
    FROM alert_changes WHERE observed_ns < $1
), selected AS (
    SELECT seq FROM prior WHERE position = 1
    UNION ALL
    SELECT seq FROM alert_changes WHERE observed_ns >= $1 AND observed_ns < $2
)
SELECT c.seq, c.kind, c.observed_ns, c.schema_version, c.occurrence_id, i.source_id, i.labels, c.snapshot
FROM selected s JOIN alert_changes c ON c.seq = s.seq
JOIN alert_occurrences o ON o.id = c.occurrence_id
JOIN alert_identities i ON i.fingerprint = o.fingerprint
WHERE ($3 = '' OR i.source_id = $3)
ORDER BY c.observed_ns, c.seq`

const windowQuery = `SELECT c.seq, c.kind, c.observed_ns, c.schema_version, c.occurrence_id, i.source_id, i.labels, c.snapshot
FROM alert_changes c
JOIN alert_occurrences o ON o.id = c.occurrence_id
JOIN alert_identities i ON i.fingerprint = o.fingerprint
WHERE c.observed_ns >= $1 AND c.observed_ns < $2
ORDER BY c.observed_ns, c.seq`

func validRecordingInterval(from, to time.Time) bool {
	return !from.IsZero() && !to.IsZero() && validTime(from) && validTime(to) && from.UnixNano() < to.UnixNano()
}

// Window returns all changes observed in [from, to), ordered by observation time and sequence.
func (s *Store) Window(ctx context.Context, from, to time.Time) ([]Entry, error) {
	if !validRecordingInterval(from, to) {
		return nil, errors.New("invalid recording interval")
	}
	rows, err := s.history.QueryContext(ctx, windowQuery, from.UnixNano(), to.UnixNano())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	_, changes, err := scanRecording(rows, from.UnixNano(), nil)
	return changes, err
}

// Recording returns firing snapshots just before From and changes observed in [From, To).
func (s *Store) Recording(ctx context.Context, f Filter) (initial, changes []Entry, err error) {
	if !validRecordingInterval(f.From, f.To) {
		return nil, nil, errors.New("invalid recording interval")
	}
	from := f.From.UnixNano()
	rows, err := s.history.QueryContext(ctx, recordingQuery, from, f.To.UnixNano(), f.SourceID)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanRecording(rows, from, f.Labels)
}

func scanRecording(rows *sql.Rows, from int64, match map[string]string) (initial, changes []Entry, err error) {
	remaining := maxRecordingBytes
next:
	for rows.Next() {
		var e Entry
		var observed, version int64
		var labels, snapshot []byte
		r := &e.Record
		if err := rows.Scan(&e.Sequence, &e.Kind, &observed, &version, &r.ID, &r.SourceID, &labels, &snapshot); err != nil {
			return nil, nil, err
		}
		if err := json.Unmarshal(labels, &r.Labels); err != nil {
			return nil, nil, err
		}
		for k, want := range match {
			if got, ok := r.Labels[k]; !ok || got != want {
				continue next
			}
		}
		if version != 1 {
			return nil, nil, errors.New("unsupported journal version")
		}
		if err := json.Unmarshal(snapshot, &r.Occurrence); err != nil {
			return nil, nil, err
		}
		if observed < from && r.Occurrence.Status != alert.Firing {
			continue
		}
		remaining -= len(labels) + len(snapshot)
		if len(initial)+len(changes) >= maxRecordingEntries || remaining < 0 {
			return nil, nil, ErrRecordingLimit
		}
		e.ObservedAt = time.Unix(0, observed).UTC()
		if observed < from {
			initial = append(initial, e)
		} else {
			changes = append(changes, e)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return initial, changes, nil
}
