package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/gossip"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

type clusterSnapshot struct {
	Version  int                   `json:"version"`
	Silences []suppression.Silence `json:"silences"`
	Receipts map[string]time.Time  `json:"receipts"`
}

type clusterState struct {
	incidentVersion string
	pages           atomic.Uint64
	name            string
	store           *storage.Store
	deliveries      *notification.Gossip
	peer            *gossip.Peer
	mu              sync.Mutex
	saved           map[string]time.Time
	lastMerge       atomic.Int64
	failures        atomic.Uint64
	skewed          atomic.Uint64
}

func startCluster(ctx context.Context, cfg *config.Cluster, store *storage.Store, incidentVersion string) (*clusterState, error) {
	raw, err := readInput(cfg.KeyFile, 256)
	if err != nil {
		return nil, errors.New("cannot read cluster.key_file")
	}
	key, err := base64.StdEncoding.Strict().DecodeString(string(bytes.TrimSpace(raw)))
	if err != nil || len(key) != 32 {
		return nil, errors.New("cluster.key_file must contain 32 base64-encoded bytes")
	}
	previous, err := store.GossipReceipts(ctx, cfg.Name)
	if err != nil {
		return nil, err
	}
	store.ConfigureGossipIncidents(incidentVersion != "")
	c := &clusterState{name: cfg.Name, store: store, saved: previous, incidentVersion: incidentVersion}
	c.deliveries = notification.NewGossip(cfg.Node, cfg.PeerTimeout, func() []string { return c.peer.Members() })
	if len(previous) > 0 {
		if err := c.mergeReceipts(maps.Clone(previous), time.Now().UTC()); err != nil {
			return nil, err
		}
	}
	c.peer, err = gossip.Start(ctx, gossip.Config{
		Name: cfg.Node, Cluster: cfg.Name, Bind: cfg.Bind, Advertise: cfg.Advertise, Peers: cfg.Peers, Key: key,
	}, c)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (c *clusterState) checkpoint(ctx context.Context) (map[string]time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	receipts := c.deliveries.Snapshot()
	if !maps.Equal(receipts, c.saved) {
		if err := c.store.SaveGossipReceipts(ctx, c.name, receipts); err != nil {
			return nil, err
		}
		c.saved = receipts
	}
	return receipts, nil
}

func (c *clusterState) Snapshot(ctx context.Context) (data []byte, err error) {
	defer func() {
		if err != nil {
			c.failures.Add(1)
		}
	}()
	receipts, err := c.checkpoint(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := c.store.GossipSilences(ctx)
	if errors.Is(err, storage.ErrSilenceLimit) {
		c.failures.Add(1)
		rows, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	data, err = json.Marshal(clusterSnapshot{Version: 1, Silences: rows, Receipts: receipts})
	if len(data) > 8<<20 {
		c.failures.Add(1)
		return json.Marshal(clusterSnapshot{Version: 1, Receipts: receipts})
	}
	return data, err
}

func (c *clusterState) mergeReceipts(receipts map[string]time.Time, now time.Time) error {
	cutoff := now.Add(time.Minute)
	count := len(receipts)
	maps.DeleteFunc(receipts, func(_ string, at time.Time) bool { return at.After(cutoff) })
	if len(receipts) != count {
		c.skewed.Add(1)
	}
	return c.deliveries.Merge(receipts, now)
}

func (c *clusterState) Merge(ctx context.Context, data []byte) (err error) {
	defer func() {
		if err != nil {
			c.failures.Add(1)
		}
	}()
	var snapshot clusterSnapshot
	if len(data) > 8<<20 || json.Unmarshal(data, &snapshot) != nil || snapshot.Version != 1 {
		return errors.New("invalid gossip snapshot")
	}
	now := time.Now().UTC()
	if err := c.mergeReceipts(snapshot.Receipts, now); err != nil {
		return err
	}
	cutoff := now.Add(time.Minute)
	count := len(snapshot.Silences)
	snapshot.Silences = slices.DeleteFunc(snapshot.Silences, func(s suppression.Silence) bool {
		return s.UpdatedAt.After(cutoff)
	})
	if count != len(snapshot.Silences) {
		c.skewed.Add(1)
	}
	if len(snapshot.Silences) > 0 {
		if err := c.store.MergeGossipSilences(ctx, snapshot.Silences, now); err != nil {
			return err
		}
	}
	c.lastMerge.Store(now.Unix())
	return nil
}

func (c *clusterState) ReadCompactDelta(ctx context.Context, after int64) ([]byte, int64, error) {
	data, next, err := c.store.ReadCompactGossipPage(ctx, after)
	if err != nil {
		c.failures.Add(1)
	}
	return data, next, err
}

func (c *clusterState) ReadDelta(ctx context.Context, after int64) ([]byte, int64, error) {
	data, next, err := c.store.ReadGossipPage(ctx, after)
	if err != nil {
		c.failures.Add(1)
	}
	return data, next, err
}

func (c *clusterState) ApplyDelta(ctx context.Context, data []byte) error {
	err := c.store.ApplyGossipPage(ctx, data, c.incidentVersion, time.Now().UTC())
	if errors.Is(err, storage.ErrGossipClockSkew) {
		c.skewed.Add(1)
		return gossip.ErrDeferred
	}
	if err != nil {
		c.failures.Add(1)
	} else {
		c.pages.Add(1)
	}
	return err
}

func (c *clusterState) Close() error {
	err := c.peer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, saveErr := c.checkpoint(ctx)
	return errors.Join(err, saveErr)
}
