package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

// FiringIDs includes heartbeat renewals that do not appear in the journal.
func (s *Store) FiringIDs(ctx context.Context, at time.Time) (map[string]bool, error) {
	query := `SELECT json_extract(snapshot, '$.ID') FROM alert_state WHERE deadline_ns > $1 LIMIT 10001`
	if _, pg := s.state.Driver().(*stdlib.Driver); pg {
		query = `SELECT snapshot::json ->> 'ID' FROM alert_state WHERE deadline_ns > $1 LIMIT 10001`
	}
	rows, err := s.state.QueryContext(ctx, query, at.UnixNano())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	ids := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
		if len(ids) > maxRecordingEntries {
			return nil, ErrRecordingLimit
		}
	}
	return ids, rows.Err()
}
