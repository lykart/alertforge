package db

import "context"

func (q *Queries) DeleteUnopened(ctx context.Context, group string) error {
	if group == "" {
		_, err := q.db.ExecContext(ctx, `DELETE FROM adapter_checkpoints WHERE adapter LIKE 'unopened:%'`)
		return err
	}
	_, err := q.db.ExecContext(ctx, `DELETE FROM adapter_checkpoints WHERE adapter = $1`, "unopened:"+group)
	return err
}

// Keep retries ahead of later updates for the same endpoint, without
// blocking the group's other integrations. SQLite accepts JSON as text.
func (q *Queries) DueNotification(ctx context.Context, now int64, sqlite bool) (string, error) {
	same := `prior.snapshot::json->>'receiver' = n.snapshot::json->>'receiver'
		AND coalesce(prior.snapshot::json->>'integration','') = coalesce(n.snapshot::json->>'integration','')`
	if sqlite {
		same = `prior.snapshot->>'receiver' = n.snapshot->>'receiver'
			AND coalesce(prior.snapshot->>'integration','') = coalesce(n.snapshot->>'integration','')`
	}
	var snapshot string
	err := q.db.QueryRowContext(ctx, `
		SELECT n.snapshot FROM notifications n
		WHERE n.due_ns <= $1 AND n.status IN ('pending','retry','sending')
		AND NOT EXISTS (
			SELECT 1 FROM notifications prior WHERE prior.group_id = n.group_id
			AND prior.status IN ('pending','retry','sending') AND prior.seq < n.seq
			AND `+same+`)
		ORDER BY n.due_ns, n.seq LIMIT 1`, now).Scan(&snapshot)
	return snapshot, err
}
