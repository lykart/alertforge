package db

import (
	"context"
	"database/sql"
	"strings"
)

// Use only inside one SQLite writer transaction. The transaction closes
// its statements on commit or rollback. pgx already caches statements.
func (q *Queries) PrepareAlertBatch(ctx context.Context, history bool) error {
	b := &alertBatch{DBTX: q.db, statements: make(map[string]*sql.Stmt)}
	queries := []string{state, saveState}
	if history {
		queries = append(queries, saveIdentity, saveOccurrence, nextSequence, appendChange)
	}
	for _, query := range queries {
		stmt, err := q.db.PrepareContext(ctx, strings.TrimSpace(query))
		if err != nil {
			return err
		}
		b.statements[query] = stmt
	}
	q.db = b
	return nil
}

type alertBatch struct {
	DBTX
	statements map[string]*sql.Stmt
}

func (b *alertBatch) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if stmt := b.statements[query]; stmt != nil {
		return stmt.QueryRowContext(ctx, args...)
	}
	return b.DBTX.QueryRowContext(ctx, query, args...)
}

func (b *alertBatch) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if stmt := b.statements[query]; stmt != nil {
		return stmt.ExecContext(ctx, args...)
	}
	return b.DBTX.ExecContext(ctx, query, args...)
}
