package storage

import (
	"database/sql"
	"encoding/json"
	"maps"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/lykart/alertforge/internal/storage/db"
)

func TestDatabaseSizeMetric(t *testing.T) {
	ctx := t.Context()
	state, err := Open(ctx, Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = state.Close() })
	history, err := Open(ctx, Config{SQLitePath: filepath.Join(t.TempDir(), "history.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = history.Close() })

	if _, err := history.state.ExecContext(ctx, `CREATE TABLE metric_test (payload BLOB)`); err != nil {
		t.Fatal(err)
	}
	if _, err := history.state.ExecContext(ctx, `INSERT INTO metric_test VALUES (zeroblob(65536))`); err != nil {
		t.Fatal(err)
	}
	allocatedSize := func(pool *sql.DB) float64 {
		t.Helper()
		var pages, pageSize int64
		if err := pool.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&pageSize); err != nil {
			t.Fatal(err)
		}
		return float64(pages * pageSize)
	}
	stateSize, historySize := allocatedSize(state.state), allocatedSize(history.state)
	for _, tt := range []struct {
		name  string
		store *Store
		want  map[string]float64
	}{
		{"shared", state, map[string]float64{"state": stateSize}},
		{"split", &Store{state: state.state, history: history.state}, map[string]float64{"state": stateSize, "history": historySize}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			registry := prometheus.NewPedanticRegistry()
			registry.MustRegister(tt.store.Collector())
			families, err := registry.Gather()
			if err != nil {
				t.Fatal(err)
			}
			got := make(map[string]float64)
			for _, family := range families {
				if family.GetName() != "alertforge_storage_database_size_bytes" {
					continue
				}
				for _, metric := range family.GetMetric() {
					labels := metric.GetLabel()
					if len(labels) != 1 || labels[0].GetName() != "role" {
						t.Fatalf("unexpected size labels: %v", labels)
					}
					got[labels[0].GetValue()] = metric.GetGauge().GetValue()
				}
			}
			if !maps.Equal(got, tt.want) {
				t.Fatalf("size samples = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOutboxLagUsesQueueHead(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := time.Unix(100, 0)
	if lag, ok := outboxLag(ctx, store.state, now); !ok || lag != 0 {
		t.Fatalf("empty queue: lag=%g, ok=%t", lag, ok)
	}
	q := db.New(store.state)
	for i, at := range []time.Time{now.Add(-3 * time.Second), now.Add(-time.Hour)} {
		payload, err := json.Marshal(Entry{ObservedAt: at})
		if err != nil {
			t.Fatal(err)
		}
		if err := q.Enqueue(ctx, db.EnqueueParams{
			Seq: int64(i + 1), Payload: string(payload), SizeBytes: int64(len(payload)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if lag, ok := outboxLag(ctx, store.state, now); !ok || lag != 3 {
		t.Fatalf("queued out of timestamp order: lag=%g, ok=%t", lag, ok)
	}
	if lag, ok := outboxLag(ctx, store.state, now.Add(-4*time.Second)); !ok || lag != 0 {
		t.Fatalf("head in the future: lag=%g, ok=%t", lag, ok)
	}
}
