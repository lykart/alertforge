package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/lykart/alertforge/internal/storage/db"
)

func (s *Store) GossipReceipts(ctx context.Context, cluster string) (map[string]time.Time, error) {
	raw, err := db.New(s.state).AdapterCheckpoint(ctx, "gossip:"+cluster)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var receipts map[string]time.Time
	err = json.Unmarshal([]byte(raw), &receipts)
	return receipts, err
}

func (s *Store) SaveGossipReceipts(ctx context.Context, cluster string, receipts map[string]time.Time) error {
	data, err := json.Marshal(receipts)
	if err != nil {
		return err
	}
	return transaction(ctx, s.state, func(q *db.Queries) error {
		return q.SaveAdapterCheckpoint(ctx, db.SaveAdapterCheckpointParams{Adapter: "gossip:" + cluster, Snapshot: string(data)})
	})
}
