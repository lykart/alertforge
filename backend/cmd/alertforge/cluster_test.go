package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

func TestClockSkewSnapshot(t *testing.T) {
	ctx := t.Context()
	s, err := storage.Open(ctx, storage.Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	c := clusterState{store: s, deliveries: notification.NewGossip("node", time.Second, nil)}
	now := time.Now().UTC()
	v := suppression.Silence{
		ID: "2d794ee7-799f-5104-8560-734718079f5a", Actor: "operator", UpdatedAt: now,
		StartsAt: now, EndsAt: now.Add(time.Hour), Comment: "Maintenance",
		Matchers: []suppression.Matcher{{Name: "service", Op: "=", Value: "api"}},
	}
	future := v
	future.ID, future.UpdatedAt = "2d794ee7-799f-5104-8560-734718079f5b", now.Add(5*time.Minute)
	key := strings.Repeat("a", 64)
	data, err := json.Marshal(clusterSnapshot{Version: 1, Silences: []suppression.Silence{future, v},
		Receipts: map[string]time.Time{key: now, strings.Repeat("b", 64): future.UpdatedAt}})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Merge(ctx, data); err != nil {
		t.Fatal(err)
	}
	if got := c.deliveries.Snapshot(); len(got) != 1 || !got[key].Equal(now) || c.skewed.Load() == 0 {
		t.Fatalf("unexpected receipts or missing skew metric: %v", got)
	}
	if rows, err := s.GossipSilences(ctx); err != nil || len(rows) != 1 || rows[0].ID != v.ID {
		t.Fatalf("unexpected silences: %+v %v", rows, err)
	}
}
