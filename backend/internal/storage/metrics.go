package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/lykart/alertforge/internal/storage/db"
)

func (m *storageMetrics) collectRouting(ctx context.Context, ch chan<- prometheus.Metric) {
	planner := m.store.currentPlanner()
	selected, muted, available := 0, 0, planner == nil
	if p, ok := planner.(interface{ RoutingCounts() (int, int, bool) }); ok {
		selected, muted, available = p.RoutingCounts()
	}
	if available {
		ch <- prometheus.MustNewConstMetric(m.selected, prometheus.GaugeValue, float64(selected))
		ch <- prometheus.MustNewConstMetric(m.muted, prometheus.GaugeValue, float64(muted))
	}
	var failed int
	if err := m.store.state.QueryRowContext(ctx, `SELECT CASE WHEN EXISTS (SELECT 1 FROM notifications WHERE status = 'failed') THEN 1 ELSE 0 END`).Scan(&failed); err == nil {
		ch <- prometheus.MustNewConstMetric(m.failed, prometheus.GaugeValue, float64(failed))
	}
}

func (m *storageMetrics) collectDatabaseSize(ctx context.Context, ch chan<- prometheus.Metric, pool *sql.DB, role string) {
	if size := databaseSize(ctx, pool); size != nil {
		ch <- prometheus.MustNewConstMetric(m.size, prometheus.GaugeValue, float64(*size), role)
	}
}

func databaseSize(ctx context.Context, pool *sql.DB) *int64 {
	query := `SELECT page_count * page_size FROM pragma_page_count('main'), pragma_page_size('main')`
	if _, postgres := pool.Driver().(*stdlib.Driver); postgres {
		query = `SELECT pg_database_size(current_database())`
	}
	var size int64
	if err := pool.QueryRowContext(ctx, query).Scan(&size); err == nil {
		return &size
	}
	return nil
}

type SystemStatus struct {
	StateDriver, HistoryDriver string
	StateBytes, HistoryBytes   *int64
	Split, Ready               bool
	Retention                  Retention
	ExportLagSeconds           float64
}

func (s *Store) SystemStatus(ctx context.Context, now time.Time, historyAvailable bool) (SystemStatus, error) {
	driver := func(pool *sql.DB) string {
		if _, ok := pool.Driver().(*stdlib.Driver); ok {
			return "postgres"
		}
		return "sqlite"
	}
	lag, ok := outboxLag(ctx, s.state, now)
	if !ok {
		return SystemStatus{}, errors.New("export lag unavailable")
	}
	status := SystemStatus{
		StateDriver: driver(s.state), HistoryDriver: driver(s.history), Split: s.state != s.history,
		Ready: s.Ready(ctx) == nil, Retention: s.retention, ExportLagSeconds: lag, StateBytes: databaseSize(ctx, s.state),
	}
	if status.Split && historyAvailable {
		status.HistoryBytes = databaseSize(ctx, s.history)
	}
	return status, nil
}

func outboxLag(ctx context.Context, pool *sql.DB, now time.Time) (float64, bool) {
	rows, err := db.New(pool).Pending(ctx, 1)
	if err != nil {
		return 0, false
	}
	if len(rows) == 0 {
		return 0, true
	}
	var head struct {
		ObservedAt time.Time
	}
	if err := json.Unmarshal([]byte(rows[0].Payload), &head); err != nil || head.ObservedAt.IsZero() {
		return 0, false
	}
	return max(0, now.Sub(head.ObservedAt).Seconds()), true
}
