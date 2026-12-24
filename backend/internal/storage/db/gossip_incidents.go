package db

import (
	"context"
	"database/sql"
)

// SQLite only. A retired duplicate closes its own ID, not the group.
func (q *Queries) GossipIncidentHeads(ctx context.Context, id, group, version string) (*sql.Rows, error) {
	return q.db.QueryContext(ctx, `
		SELECT snapshot FROM incident_decisions
		WHERE is_latest AND incident_id = ?1
		UNION ALL
		SELECT snapshot FROM incident_decisions
		WHERE is_latest AND state <> 'resolved' AND incident_id <> ?1
		  AND json_extract(snapshot, '$.groupId') = ?2 AND json_extract(snapshot, '$.version') = ?3
		UNION ALL
		SELECT snapshot FROM (
			SELECT snapshot FROM incident_decisions
			WHERE is_latest AND state = 'resolved' AND incident_id <> ?1
			  AND json_extract(snapshot, '$.groupId') = ?2 AND json_extract(snapshot, '$.version') = ?3
			  AND json_extract(snapshot, '$.superseded') IS NOT TRUE
			ORDER BY updated_ns DESC LIMIT 1
		)`, id, group, version)
}
