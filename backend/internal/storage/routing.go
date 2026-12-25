package storage

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

const routingDecisionsQuery = `WITH prior AS (
    SELECT seq, state, ROW_NUMBER() OVER (
        PARTITION BY incident_id ORDER BY updated_ns DESC, seq DESC
    ) AS position
    FROM incident_decisions WHERE updated_ns < $1
), selected AS (
    SELECT seq FROM prior WHERE position = 1 AND state <> 'resolved'
    UNION ALL
    SELECT seq FROM incident_decisions WHERE updated_ns >= $1 AND updated_ns < $2
)
SELECT d.seq, d.updated_ns, d.reason, d.snapshot
FROM selected s JOIN incident_decisions d ON d.seq = s.seq
ORDER BY d.updated_ns, d.seq LIMIT $3`

// RoutingDecisions returns open decisions just before from and all decisions in [from, to).
func (s *Store) RoutingDecisions(ctx context.Context, from, to time.Time) (initial, changes []Decision, err error) {
	if !validRecordingInterval(from, to) {
		return nil, nil, errors.New("invalid recording interval")
	}
	start := from.UnixNano()
	rows, err := s.state.QueryContext(ctx, routingDecisionsQuery, start, to.UnixNano(), maxRecordingEntries+1)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	remaining := maxRecordingBytes
	for rows.Next() {
		var d Decision
		var updated int64
		var data []byte
		if err := rows.Scan(&d.Sequence, &updated, &d.Reason, &data); err != nil {
			return nil, nil, err
		}
		remaining -= len(data) + len(d.Reason)
		if len(initial)+len(changes) >= maxRecordingEntries || remaining < 0 {
			return nil, nil, ErrRecordingLimit
		}
		if err := json.Unmarshal(data, &d.Incident); err != nil {
			return nil, nil, err
		}
		if updated < start {
			initial = append(initial, d)
		} else {
			changes = append(changes, d)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return initial, changes, nil
}
