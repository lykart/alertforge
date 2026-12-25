package storage

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/stdlib"

	"github.com/lykart/alertforge/internal/storage/db"
)

type SourceStatus struct {
	ID         string
	LastSeenAt time.Time
	Active     int64
	Total      int64
}

const sqliteSourceFields = `
	SELECT json_extract(snapshot, '$.SourceID') COLLATE BINARY AS source_id,
	       json_extract(snapshot, '$.Occurrence.LastSeenAt') AS seen,
	       json_extract(snapshot, '$.Occurrence.Status') AS status
	FROM alert_state`

const postgresSourceFields = `
	SELECT (snapshot::json ->> 'SourceID') COLLATE "C" AS source_id,
	       (snapshot::json #>> '{Occurrence,LastSeenAt}') COLLATE "C" AS seen,
	       snapshot::json #>> '{Occurrence,Status}' AS status
	FROM alert_state`

// Strip the UTC suffix before comparing: a shorter fractional prefix sorts first.
const aggregateSources = `
	SELECT source_id, max(rtrim(seen, 'Z')), count(*) FILTER (WHERE status = 'firing'), count(*)
	FROM snapshots
	WHERE source_id > $1
	GROUP BY source_id
	ORDER BY source_id
	LIMIT $2`

func (s *Store) Sources(ctx context.Context, after string, limit int) ([]SourceStatus, error) {
	if limit < 1 || limit > 129 {
		return nil, errors.New("invalid source limit")
	}
	fields := sqliteSourceFields
	if _, postgres := s.state.Driver().(*stdlib.Driver); postgres {
		fields = postgresSourceFields
	}
	rows, err := s.state.QueryContext(ctx, "WITH snapshots AS ("+fields+")"+aggregateSources, after, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	sources := make([]SourceStatus, 0, limit)
	for rows.Next() {
		var source SourceStatus
		var seen string
		if err := rows.Scan(&source.ID, &seen, &source.Active, &source.Total); err != nil {
			return nil, err
		}
		source.LastSeenAt, err = time.Parse(time.RFC3339Nano, seen+"Z")
		if err != nil {
			return nil, err
		}
		sources = append(sources, source)
	}
	return sources, rows.Err()
}

type HistoryStatus struct {
	Available    bool
	PendingBytes int64
	Dropped      int64
	FirstGapAt   time.Time
	LastGapAt    time.Time
}

func (s *Store) HistoryStatus(ctx context.Context) (HistoryStatus, error) {
	buffer, err := db.New(s.state).Buffer(ctx)
	if err != nil {
		return HistoryStatus{}, err
	}
	status := HistoryStatus{Available: true, PendingBytes: buffer.PendingBytes, Dropped: buffer.Dropped}
	if buffer.FirstGapNs.Valid {
		status.FirstGapAt = time.Unix(0, buffer.FirstGapNs.Int64).UTC()
	}
	if buffer.LastGapNs.Valid {
		status.LastGapAt = time.Unix(0, buffer.LastGapNs.Int64).UTC()
	}
	if s.history != s.state {
		probe, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		status.Available = checkSchema(probe, s.history) == nil
	}
	return status, nil
}
