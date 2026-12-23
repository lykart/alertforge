package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/storage"
)

func testSources(t *testing.T) *auth.Policy {
	t.Helper()
	var sources []config.Source
	for _, id := range []string{"east", "west"} {
		path := filepath.Join(t.TempDir(), "token")
		if err := os.WriteFile(path, []byte(id+strings.Repeat("x", 32)), 0600); err != nil {
			t.Fatal(err)
		}
		sources = append(sources, config.Source{ID: id, TokenFile: path})
	}
	a, err := auth.LoadPolicies(config.Config{Sources: sources})
	if err != nil {
		t.Fatal(err)
	}
	return a.Ingest
}

func post(h http.Handler, id, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/v2/alerts", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+id+strings.Repeat("x", 32))
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestIngestSQLite(t *testing.T) {
	ctx := t.Context()
	s, err := storage.Open(ctx, storage.Config{SQLitePath: filepath.Join(t.TempDir(), "alerts.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	h := handler(ctx, "test", s, auth.Policies{Ingest: testSources(t)})
	const body = `[{"labels":{"alertname":"HighLoad","source":"west"}},
		{"labels":{"alertname":"Recovered"},"startsAt":"2020-01-01T10:00:00Z","endsAt":"2020-01-01T10:01:00Z"}]`
	for _, source := range []string{"east", "east", "west"} {
		if w := post(h, source, body); w.Code != http.StatusNoContent {
			t.Fatalf("ingest: %d %s", w.Code, w.Body)
		}
	}
	for _, source := range []string{"east", "west"} {
		for name, status := range map[string]alert.Status{"HighLoad": alert.Firing, "Recovered": alert.Resolved} {
			labels := map[string]string{"alertname": name}
			if name == "HighLoad" {
				labels["source"] = "west"
			}
			fp, err := alert.NewFingerprint(source, labels)
			if err != nil {
				t.Fatal(err)
			}
			r, err := s.Latest(ctx, fp)
			if err != nil || r.SourceID != source || r.Occurrence.Status != status {
				t.Fatalf("wrong state: %+v %v", r, err)
			}
			events, err := s.Timeline(ctx, r.ID, 0, 10)
			if err != nil || len(events) != 1 || events[0].Record.Occurrence.StartsAt != r.Occurrence.StartsAt {
				t.Fatalf("unexpected timeline: %+v %v", events, err)
			}
		}
	}
	metrics := httptest.NewRecorder()
	h.ServeHTTP(metrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(metrics.Body.String(), `alertforge_ingest_observations_total{source="east"} 4`) {
		t.Fatal("expected four accepted observations from east")
	}
}

func TestIngestFailures(t *testing.T) {
	calls := 0
	store := testStore{apply: func(ctx context.Context, batch []storage.Input) error {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Error("unbounded database operation")
		}
		return errors.New("private database details")
	}}
	h := newIngest(store, testSources(t), prometheus.NewRegistry())
	const valid = `[{"labels":{"alertname":"HighLoad"}}]`
	for _, tt := range []struct {
		source, body string
		code         int
	}{
		{"unknown", valid, 401},
		{"east", `[{"labels":{"alertname":"HighLoad"}},{}]`, 400},
		{"east", `{"alerts":[]}`, 400},
		{"east", strings.Repeat(" ", maxBodyBytes+1), 413},
		{"east", valid, 503},
	} {
		w := post(h, tt.source, tt.body)
		if w.Code != tt.code || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("expected %d, got %d: %s", tt.code, w.Code, w.Body)
		}
	}
	if calls != 1 {
		t.Fatalf("invalid requests reached storage: %d calls", calls)
	}
}

func TestIngestBackpressure(t *testing.T) {
	entered := make(chan struct{}, maxInFlight)
	release := make(chan struct{})
	store := testStore{apply: func(ctx context.Context, batch []storage.Input) error {
		entered <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	h := newIngest(store, testSources(t), prometheus.NewRegistry())
	send := func() int { return post(h, "east", `[{"labels":{"alertname":"Load"}}]`).Code }
	results := make(chan int, maxInFlight)
	for range maxInFlight {
		go func() { results <- send() }()
	}
	for range maxInFlight {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatal("requests did not reach the store")
		}
	}
	if code := send(); code != http.StatusServiceUnavailable {
		t.Errorf("overloaded: %d", code)
	}
	close(release)
	for range maxInFlight {
		if code := <-results; code != http.StatusNoContent {
			t.Errorf("accepted: %d", code)
		}
	}
}
