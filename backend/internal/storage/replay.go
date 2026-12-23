package storage

import (
	"context"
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

// Recording returns firing snapshots just before From and changes observed in [From, To).
func (s *Store) Recording(ctx context.Context, f Filter) (initial, changes []Entry, err error) {
	if f.From.IsZero() || f.To.IsZero() || !validTime(f.From) || !validTime(f.To) || f.From.UnixNano() >= f.To.UnixNano() {
		return nil, nil, errors.New("invalid recording interval")
	}
	from := f.From.UnixNano()
	rows, err := s.history.QueryContext(ctx, recordingQuery, from, f.To.UnixNano(), f.SourceID)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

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
		for k, want := range f.Labels {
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
