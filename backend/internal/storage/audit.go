package storage

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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

func (s *Store) RecordDenial(ctx context.Context, actor, resource string, at time.Time) error {
	return transaction(ctx, s.state, func(q *db.Queries) error {
		return insertAudit(ctx, q, AuditRecord{At: at, Actor: actor, Action: "access.denied", Resource: resource})
	})
}

func (s *Store) Audit(ctx context.Context, before int64, limit int) ([]AuditRecord, error) {
	return s.listAudit(ctx, before, limit, true)
}

func (s *Store) SilenceAudit(ctx context.Context, before int64, limit int) ([]AuditRecord, error) {
	return s.listAudit(ctx, before, limit, false)
}

func (s *Store) listAudit(ctx context.Context, before int64, limit int, allEvents bool) ([]AuditRecord, error) {
	if before < 0 || limit < 1 || limit > 101 {
		return nil, errors.New("invalid audit cursor or limit")
	}
	last := before - 1
	if before == 0 {
		last = math.MaxInt64
	}
	rows, err := db.New(s.state).ListAdminAudit(ctx, db.ListAdminAuditParams{Seq: last, AllEvents: allEvents, PageSize: int32(limit)})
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
	if len(r.Actor) > 512 || !utf8.ValidString(r.Actor) || strings.IndexFunc(r.Actor, unicode.IsControl) >= 0 {
		r.Actor = "redacted"
	}
	seq, err := q.NextSequence(ctx)
	if err != nil {
		return err
	}
	return q.InsertAdminAudit(ctx, db.InsertAdminAuditParams{
		Seq: seq, AtNs: r.At.UnixNano(), Actor: r.Actor,
		Action: r.Action, Resource: r.Resource, Revision: r.Revision,
	})
}
