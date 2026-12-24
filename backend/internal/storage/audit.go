package storage

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/lykart/alertforge/internal/storage/db"
)

type AuditRecord struct {
	Sequence int64     `json:"sequence"`
	At       time.Time `json:"at"`
	Actor    string    `json:"actor"`
	Action   string    `json:"action"`
	Resource string    `json:"resource"`
	Revision int64     `json:"revision"`
}

func (s *Store) Audit(ctx context.Context, before int64, limit int) ([]AuditRecord, error) {
	if before < 0 || limit < 1 || limit > 101 {
		return nil, errors.New("invalid audit cursor or limit")
	}
	last := before - 1
	if before == 0 {
		last = math.MaxInt64
	}
	rows, err := db.New(s.state).ListAdminAudit(ctx, db.ListAdminAuditParams{Seq: last, Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]AuditRecord, len(rows))
	for i, r := range rows {
		out[i] = AuditRecord{
			Sequence: r.Seq, At: time.Unix(0, r.AtNs).UTC(), Actor: r.Actor,
			Action: r.Action, Resource: r.Resource, Revision: r.Revision,
		}
	}
	return out, nil
}

func silenceAction(revision int64, expired bool) string {
	if expired {
		return "silence.expire"
	}
	if revision == 1 {
		return "silence.create"
	}
	return "silence.update"
}

func insertAudit(ctx context.Context, q *db.Queries, r AuditRecord) error {
	seq, err := q.NextSequence(ctx)
	if err != nil {
		return err
	}
	return q.InsertAdminAudit(ctx, db.InsertAdminAuditParams{
		Seq: seq, AtNs: r.At.UnixNano(), Actor: r.Actor,
		Action: r.Action, Resource: r.Resource, Revision: r.Revision,
	})
}

func migrateAudit(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, revision, expired, snapshot FROM silence_revisions`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var records []AuditRecord
	for rows.Next() {
		var r AuditRecord
		var expired bool
		var data []byte
		if err := rows.Scan(&r.Resource, &r.Revision, &expired, &data); err != nil {
			return err
		}
		var snapshot struct {
			Actor     string    `json:"actor"`
			UpdatedAt time.Time `json:"updatedAt"`
		}
		if err := json.Unmarshal(data, &snapshot); err != nil {
			return err
		}
		r.At, r.Actor = snapshot.UpdatedAt, snapshot.Actor
		r.Action = silenceAction(r.Revision, expired)
		records = append(records, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	slices.SortFunc(records, func(a, b AuditRecord) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.Resource, b.Resource), cmp.Compare(a.Revision, b.Revision))
	})
	q := db.New(tx)
	for _, r := range records {
		if err := insertAudit(ctx, q, r); err != nil {
			return err
		}
	}
	return nil
}
