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
	"testing/synctest"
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
	h := handler(ctx, "test", s, auth.Policies{Ingest: testSources(t)}, Adapters{ResolveTimeout: 7 * time.Minute})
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
			if status == alert.Firing && r.Occurrence.ValidUntil.Sub(r.Occurrence.LastSeenAt) != 7*time.Minute {
				t.Fatal("configured resolve timeout not applied")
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

func TestAlertmanagerIngest(t *testing.T) {
	var accepted []storage.Input
	store := testStore{apply: func(_ context.Context, batch []storage.Input) error {
		accepted = append(accepted, batch...)
		return nil
	}}
	h := newIngest(store, testSources(t), prometheus.NewRegistry(), Adapters{AlertmanagerIngest: true})
	const valid = `{"labels":{"job":"api","empty":""}}`
	for _, tc := range []struct {
		body          string
		status, count int
	}{
		{`[]`, 200, 0},
		{`null`, 200, 0},
		{``, 422, 0},
		{`[` + valid + `,{}]`, 422, 0},
		{`[` + valid + `,null]`, 400, 0},
		{`[` + valid + `,{"labels":null}]`, 422, 0},
		{`[` + valid + `,{"labels":{}},{"labels":123}]`, 400, 0},
		{`[` + valid + `,{"labels":{"":"bad"}}]`, 400, 1},
		{`[` + valid + `,{"labels":{"job":"api"},"generatorURL":"bad url"}]`, 422, 0},
		{`[` + valid + `,`, 400, 0},
		{`[` + valid + `,{"labels":123}]`, 400, 0},
		{`[` + valid + `,{"labels":{}}]`, 400, 1},
		{`[{"labels":{"empty":""}}]`, 400, 0},
		{`[` + valid + `]`, 200, 1},
	} {
		accepted = nil
		w := post(h, "east", tc.body)
		if w.Code != tc.status || len(accepted) != tc.count || len(accepted) > 0 && len(accepted[0].Labels) != 1 {
			t.Fatalf("body %s: %d %v", tc.body, w.Code, accepted)
		}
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
	h := newIngest(store, testSources(t), prometheus.NewRegistry(), Adapters{})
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
	policy := testSources(t)
	synctest.Test(t, func(t *testing.T) {
		const body = `[{"labels":{"alertname":"Load"}}]`
		entered := make(chan struct{}, 101)
		release := make(chan struct{})
		store := testStore{apply: func(context.Context, []storage.Input) error {
			entered <- struct{}{}
			<-release
			return nil
		}}
		h := newIngest(store, policy, prometheus.NewRegistry(), Adapters{})
		results := make(chan int, 100)
		send := func() { results <- post(h, "east", body).Code }
		for range maxInFlight {
			go send()
		}
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		unread := strings.NewReader(body)
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v2/alerts", unread)
		r.Header.Set("Authorization", "Bearer east"+strings.Repeat("x", 32))
		w := httptest.NewRecorder()
		go h.ServeHTTP(w, r)
		for range 100 - maxInFlight - 1 {
			go send()
		}
		synctest.Wait()
		if len(entered) != maxInFlight || len(results) != 0 || unread.Len() != len(body) {
			t.Errorf("active=%d responses=%d unread=%d", len(entered), len(results), unread.Len())
		}
		start := time.Now()
		if code := post(h, "east", body).Code; code != 503 || time.Since(start) != 0 {
			t.Errorf("overflow: %d after %v", code, time.Since(start))
		}
		cancel()
		synctest.Wait()
		if w.Code != 503 || unread.Len() != len(body) {
			t.Errorf("canceled: %d unread=%d", w.Code, unread.Len())
		}
		go send()
		synctest.Wait()
		if len(results) != 0 {
			t.Error("response before commit")
		}
		close(release)
		for range 100 {
			if code := <-results; code != http.StatusNoContent {
				t.Errorf("accepted: %d", code)
			}
		}
		if len(entered) != 100 {
			t.Errorf("storage calls: %d", len(entered))
		}
	})
}

func TestIngestQueueTimeout(t *testing.T) {
	policy := testSources(t)
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		store := testStore{apply: func(context.Context, []storage.Input) error {
			<-release
			return nil
		}}
		h := newIngest(store, policy, prometheus.NewRegistry(), Adapters{})
		for range maxInFlight {
			go post(h, "east", `[{"labels":{"alertname":"Load"}}]`)
		}
		synctest.Wait()
		start := time.Now()
		w := post(h, "east", `[]`)
		close(release)
		if w.Code != 503 || time.Since(start) != queueTimeout {
			t.Errorf("queue timeout: %d after %v", w.Code, time.Since(start))
		}
	})
}
