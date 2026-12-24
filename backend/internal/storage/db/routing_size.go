package db

import "context"

// Keep input limits independent of which records the planner reuses.
func (q *Queries) ActiveSize(ctx context.Context, at int64, limit int) (count, size int, deadline int64, incidents bool, err error) {
	err = q.db.QueryRowContext(ctx, `
		SELECT count(*), coalesce(sum(octet_length(snapshot)), 0), coalesce(min(deadline_ns), 0),
		       EXISTS(SELECT 1 FROM incident_decisions WHERE is_latest AND state <> 'resolved')
		FROM (SELECT snapshot, deadline_ns FROM alert_state
		      WHERE deadline_ns > $1 AND deadline_ns < 9223372036854775807 LIMIT $2) AS active`,
		at, limit).Scan(&count, &size, &deadline, &incidents)
	return
}
