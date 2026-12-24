package storage

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/storage/db"
)

type Decision struct {
	Sequence int64             `json:"sequence"`
	Reason   string            `json:"reason"`
	Incident incident.Incident `json:"incident"`
}

const maxDecisionBytes = 32 << 20

var ErrDecisionLimit = errors.New("incident decisions exceed size limit")

func (s *Store) GossipIncidentsEnabled() bool { return s.gossipIncidents }

func (s *Store) SaveDecisions(ctx context.Context, changes []Decision) error {
	if len(changes) == 0 {
		return nil
	}
	return transaction(ctx, s.state, func(q *db.Queries) error {
		var at time.Time
		for _, change := range changes {
			i := change.Incident
			if i.ID == "" || i.State == "" || i.UpdatedAt.IsZero() || !validTime(i.UpdatedAt) {
				return errors.New("invalid incident ID, state or update time")
			}
			if s.gossipIncidents {
				changed, err := reconcileIncident(ctx, q, i, change.Reason, true)
				if err != nil {
					return err
				}
				if !changed {
					continue
				}
			} else if err := appendDecision(ctx, q, i, change.Reason); err != nil {
				return err
			}
			if i.UpdatedAt.After(at) {
				at = i.UpdatedAt
			}
		}
		if at.IsZero() {
			return nil
		}
		if err := checkIncidentBytes(ctx, q); err != nil {
			return err
		}
		return s.planNotifications(ctx, q, at, true)
	})
}

func appendDecision(ctx context.Context, q *db.Queries, i incident.Incident, reason string) error {
	data, err := json.Marshal(i)
	if err != nil {
		return err
	}
	size := len(data) + len(reason)
	if size > maxDecisionBytes {
		return ErrDecisionLimit
	}
	seq, err := q.NextDecision(ctx)
	if err != nil {
		return err
	}
	if err := q.SupersedeDecision(ctx, i.ID); err != nil {
		return err
	}
	return q.AppendDecision(ctx, db.AppendDecisionParams{
		Seq: seq, IncidentID: i.ID, State: i.State, UpdatedNs: i.UpdatedAt.UnixNano(),
		Reason: reason, Snapshot: string(data), SizeBytes: int64(size),
	})
}

// Never commit a projection the worker cannot reload after restart.
func checkIncidentBytes(ctx context.Context, q *db.Queries) error {
	size, err := q.OpenIncidentBytes(ctx)
	if err != nil {
		return err
	}
	if size > maxDecisionBytes {
		return ErrDecisionLimit
	}
	return nil
}

const decisionSelect = `SELECT seq, reason, snapshot FROM incident_decisions WHERE `

func (s *Store) OpenIncidents(ctx context.Context) ([]incident.Incident, error) {
	rows, err := s.decisions(ctx, decisionSelect+"is_latest AND state <> 'resolved' ORDER BY seq")
	if err != nil {
		return nil, err
	}
	open := make([]incident.Incident, len(rows))
	for n := range rows {
		open[n] = rows[n].Incident
	}
	return open, nil
}

func (s *Store) Incidents(ctx context.Context, state string, after int64, limit int) ([]Decision, error) {
	return s.decisionPage(ctx, "is_latest AND ($3 = '' OR state = $3)", state, after, limit)
}

func (s *Store) IncidentDecisions(ctx context.Context, id string, after int64, limit int) ([]Decision, error) {
	return s.decisionPage(ctx, "incident_id = $3", id, after, limit)
}

func (s *Store) decisionPage(ctx context.Context, predicate, filter string, after int64, limit int) ([]Decision, error) {
	if after < 0 || limit < 1 || limit > maxBatch {
		return nil, errors.New("invalid incident cursor or limit")
	}
	last := int64(math.MaxInt64)
	if after > 0 {
		last = after - 1
	}
	query := decisionSelect + "seq <= $1 AND " + predicate + " ORDER BY seq DESC LIMIT $2"
	return s.decisions(ctx, query, last, limit, filter)
}

func (s *Store) decisions(ctx context.Context, query string, args ...any) ([]Decision, error) {
	rows, err := s.state.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []Decision
	remaining := maxDecisionBytes
	for rows.Next() {
		var d Decision
		var data []byte
		if err := rows.Scan(&d.Sequence, &d.Reason, &data); err != nil {
			return nil, err
		}
		remaining -= len(data) + len(d.Reason)
		if remaining < 0 {
			return nil, ErrDecisionLimit
		}
		if err := json.Unmarshal(data, &d.Incident); err != nil {
			return nil, err
		}
		result = append(result, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}
