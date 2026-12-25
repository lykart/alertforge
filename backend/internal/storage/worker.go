package storage

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/lykart/alertforge/internal/storage/db"
)

func (s *Store) Run(ctx context.Context) {
	var workers sync.WaitGroup
	if s.currentPlanner() != nil {
		workers.Go(func() { s.runNotificationTimers(ctx) })
	}
	workers.Go(func() { s.runRetention(ctx) })
	workers.Go(func() {
		runBatches(ctx, "expiry", func(ctx context.Context, limit int) (int, error) {
			return s.Expire(ctx, time.Now(), limit)
		})
	})
	if s.state != s.history {
		workers.Go(func() {
			initialized := !s.migrateHistory
			runBatches(ctx, "history export", func(ctx context.Context, limit int) (int, error) {
				if !initialized {
					err := checkSchema(ctx, s.history)
					if errors.Is(err, errMigrationRequired) {
						err = migrateStorage(ctx, s.history)
					}
					if err != nil {
						return 0, err
					}
					initialized = true
				}
				return s.Export(ctx, limit)
			})
		})
	}
	workers.Wait()
}

func runBatches(ctx context.Context, name string, work func(context.Context, int) (int, error)) {
	const maxWork = 100
	batch := maxWork
	delay := time.Second
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
		n, err := work(attempt, batch)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Warn("storage worker failed", "worker", name, "batch", batch, "retry_in", delay)
			batch = max(1, batch/2)
		} else {
			delay = time.Second
			if n == batch {
				continue
			}
			batch = maxWork
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if err != nil {
			delay = min(2*delay, time.Minute)
		}
	}
}

func (s *Store) Collector() prometheus.Collector {
	return &storageMetrics{
		leader:   prometheus.NewDesc("alertforge_worker_leader", "Whether this instance runs background workers.", nil, nil),
		store:    s,
		selected: prometheus.NewDesc("alertforge_routing_selected_subjects", "Subjects with at least one receiver in the last local plan before suppression.", nil, nil),
		muted:    prometheus.NewDesc("alertforge_routing_muted_subjects", "Subjects with suppression reasons in the last local plan.", nil, nil),
		failed:   prometheus.NewDesc("alertforge_notification_failures_present", "Whether State contains any retained failed notification jobs.", nil, nil),
		jobs:     prometheus.NewDesc("alertforge_notification_outbox_jobs", "Active notification jobs in State.", nil, nil),
		reserved: prometheus.NewDesc("alertforge_notification_outbox_bytes", "Reserved bytes for active notification jobs.", nil, nil),
		up:       prometheus.NewDesc("alertforge_history_up", "Whether the history schema is accessible.", nil, nil),
		pending:  prometheus.NewDesc("alertforge_history_pending_bytes", "Queued history payload bytes.", nil, nil),
		dropped:  prometheus.NewDesc("alertforge_history_dropped_total", "History records dropped due to buffer limits.", nil, nil),
		size:     prometheus.NewDesc("alertforge_storage_database_size_bytes", "Allocated database size in bytes.", []string{"role"}, nil),
		lag:      prometheus.NewDesc("alertforge_history_export_lag_seconds", "Age of the head of the history outbox, or zero when empty.", nil, nil),
	}
}

type storageMetrics struct {
	selected, muted, failed         *prometheus.Desc
	leader                          *prometheus.Desc
	jobs, reserved                  *prometheus.Desc
	store                           *Store
	up, pending, dropped, size, lag *prometheus.Desc
}

func (m *storageMetrics) Describe(ch chan<- *prometheus.Desc) {
	ch <- m.selected
	ch <- m.muted
	ch <- m.failed
	ch <- m.leader
	ch <- m.jobs
	ch <- m.reserved
	ch <- m.up
	ch <- m.pending
	ch <- m.dropped
	ch <- m.size
	ch <- m.lag
}

func (m *storageMetrics) Collect(ch chan<- prometheus.Metric) {
	var leader float64
	if m.store.leading.Load() {
		leader = 1
	}
	ch <- prometheus.MustNewConstMetric(m.leader, prometheus.GaugeValue, leader)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	m.collectRouting(ctx, ch)
	if usage, err := db.New(m.store.state).NotificationUsage(ctx); err == nil {
		ch <- prometheus.MustNewConstMetric(m.jobs, prometheus.GaugeValue, float64(usage.Jobs))
		ch <- prometheus.MustNewConstMetric(m.reserved, prometheus.GaugeValue, float64(usage.Bytes))
	}
	if stats, err := db.New(m.store.state).Buffer(ctx); err == nil {
		ch <- prometheus.MustNewConstMetric(m.pending, prometheus.GaugeValue, float64(stats.PendingBytes))
		ch <- prometheus.MustNewConstMetric(m.dropped, prometheus.CounterValue, float64(stats.Dropped))
	}
	if lag, ok := outboxLag(ctx, m.store.state, time.Now()); ok {
		ch <- prometheus.MustNewConstMetric(m.lag, prometheus.GaugeValue, lag)
	}
	m.collectDatabaseSize(ctx, ch, m.store.state, "state")
	var up float64
	if checkSchema(ctx, m.store.history) == nil {
		up = 1
	}
	ch <- prometheus.MustNewConstMetric(m.up, prometheus.GaugeValue, up)
	if m.store.history != m.store.state {
		m.collectDatabaseSize(ctx, ch, m.store.history, "history")
	}
}
