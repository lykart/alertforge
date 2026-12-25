package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/storage"
)

type testStore struct {
	reader
	denialStore
	ready  func(context.Context) error
	metric prometheus.Collector
	apply  func(context.Context, []storage.Input) error
}

func (s testStore) Ready(ctx context.Context) error { return s.ready(ctx) }
func (s testStore) Collector() prometheus.Collector { return s.metric }
func (s testStore) Apply(ctx context.Context, batch []storage.Input) error {
	return s.apply(ctx, batch)
}

func TestOperationalEndpoints(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	storageMetric := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "test_storage_metric",
		Help: "Test metric from storage.",
	})
	storageMetric.Set(2)
	var readyErr error
	h := handler(ctx, "test", testStore{metric: storageMetric, ready: func(ctx context.Context) error {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > readinessTimeout {
			t.Error("readiness probe did not get a bounded context")
		}
		return readyErr
	}}, auth.Policies{}, Adapters{})
	check := func(method, path string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != status {
			t.Errorf("%s %s: got %d, want %d", method, path, w.Code, status)
		}
		return w.Body.String()
	}
	check(http.MethodGet, "/readyz", http.StatusOK)
	for _, path := range []string{"/-/healthy", "/-/ready"} {
		check(http.MethodGet, path, http.StatusOK)
		check(http.MethodHead, path, http.StatusOK)
		check(http.MethodPost, path, http.StatusMethodNotAllowed)
	}
	check(http.MethodPost, "/healthz", http.StatusMethodNotAllowed)
	check(http.MethodPost, "/api/v2/alerts", http.StatusNotFound)
	metrics := check(http.MethodGet, "/metrics", http.StatusOK)
	if !strings.Contains(metrics, `alertforge_build_info{version="test"} 1`) {
		t.Error("missing build information")
	}
	if !strings.Contains(metrics, "test_storage_metric 2") {
		t.Error("missing storage metric")
	}
	readyErr = errors.New("private database error")
	check(http.MethodHead, "/-/ready", http.StatusServiceUnavailable)
	check(http.MethodGet, "/-/healthy", http.StatusOK)
	if body := check(http.MethodGet, "/readyz", http.StatusServiceUnavailable); strings.Contains(body, readyErr.Error()) {
		t.Error("readiness leaked details about the database error")
	}
	check(http.MethodGet, "/healthz", http.StatusOK)
	readyErr = nil
	cancel()
	check(http.MethodGet, "/readyz", http.StatusServiceUnavailable)
	check(http.MethodGet, "/healthz", http.StatusOK)
}
