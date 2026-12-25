package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/lykart/alertforge/internal/storage/db"
)

type Publication struct {
	RoutingInputs
	Muted    map[string][]string
	Selected map[string]bool
}

func (s *Store) GatewaySnapshot(ctx context.Context, at time.Time) (Publication, error) {
	var out Publication
	if s.currentPlanner() == nil {
		return out, errors.New("gateway requires notification planning")
	}
	err := transaction(ctx, s.state, func(q *db.Queries) error {
		if err := s.planNotifications(ctx, q, at, false); err != nil {
			return err
		}
		cp, err := q.RoutingCheckpoint(ctx)
		if err != nil {
			return err
		}
		var plan struct {
			Muted  map[string][]string
			Groups map[string]struct{ Current, Sent map[string]json.RawMessage }
		}
		if err := json.Unmarshal([]byte(cp.Snapshot), &plan); err != nil {
			return err
		}
		if plan.Groups == nil {
			return errors.New("missing gateway routing checkpoint")
		}
		out.Muted = plan.Muted
		out.Selected = map[string]bool{}
		for _, g := range plan.Groups {
			for id := range g.Current {
				if _, ok := g.Sent[id]; ok {
					out.Selected[id] = true
				}
			}
		}
		return s.routingInputs(ctx, q, at, &out.RoutingInputs)
	})
	return out, err
}

func (s *Store) GatewayCheckpoint(ctx context.Context) ([]byte, error) {
	raw, err := db.New(s.state).AdapterCheckpoint(ctx, "gateway")
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return []byte(raw), err
}

func (s *Store) SaveGatewayCheckpoint(ctx context.Context, data []byte) error {
	return transaction(ctx, s.state, func(q *db.Queries) error {
		return q.SaveAdapterCheckpoint(ctx, db.SaveAdapterCheckpointParams{Adapter: "gateway", Snapshot: string(data)})
	})
}
