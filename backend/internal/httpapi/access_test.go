package httpapi

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/crypto/bcrypt"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/storage"
)

func TestAdministrativeAccess(t *testing.T) {
	store, err := storage.Open(t.Context(), storage.Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	cfg := config.Config{Auth: config.Auth{Default: &config.Policy{Type: "none"}}}
	check := func(path string, want int) string {
		t.Helper()
		policies, err := auth.LoadPolicies(cfg)
		if err != nil {
			t.Fatal(err)
		}
		h := publicHandler(store, policies, "test")
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer sample-audit")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d expected %d", path, w.Code, want)
		}
		return w.Body.String()
	}
	check("/api/v1/audit", http.StatusNotFound)
	check("/api/v1/audit/events", http.StatusNotFound)
	path := filepath.Join(t.TempDir(), "audit")
	if err := os.WriteFile(path, []byte("sample-audit"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg.Roles = []config.Role{{Name: "review", Subjects: []string{"bearer:other"}}}
	cfg.Auth.Audit = &config.Policy{Type: "bearer", Sources: []config.Source{{ID: "reviewer", TokenFile: path}}, Roles: []string{"review"}}
	check("/api/v1/audit", http.StatusForbidden)
	check("/api/v1/audit/events", http.StatusForbidden)
	cfg.Roles[0].Subjects = []string{"bearer:reviewer"}
	if strings.TrimSpace(check("/api/v1/audit?limit=1", http.StatusOK)) != `{"data":[]}` {
		t.Fatal("legacy audit exposed access events")
	}
	page := check("/api/v1/audit/events?limit=1", http.StatusOK)
	if !strings.Contains(page, `"next":2`) || !strings.Contains(page, `"action":"access.denied"`) || strings.Contains(page, "sample-audit") {
		t.Fatal("unexpected access event page")
	}
	if !strings.Contains(check("/api/v1/audit/events?before=2", http.StatusOK), `"sequence":1`) {
		t.Fatal("missing earlier denial")
	}
	check("/api/v1/audit?before=1&before=2", http.StatusBadRequest)
	check("/api/v1/audit?limit=101", http.StatusBadRequest)
}

func TestPrivilegedDenials(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	s, err := storage.Open(ctx, storage.Config{SQLitePath: filepath.Join(dir, "state.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	spec := &config.Policy{Type: "bearer", Roles: []string{"admin"}}
	for _, id := range []string{"reader", "operator"} {
		path := filepath.Join(dir, id)
		if err := os.WriteFile(path, []byte("sample-"+id), 0600); err != nil {
			t.Fatal(err)
		}
		spec.Sources = append(spec.Sources, config.Source{ID: id, TokenFile: path})
	}
	p, err := auth.LoadPolicies(config.Config{
		Auth:  config.Auth{Silences: spec, Audit: spec, Reload: spec, API: spec},
		Roles: []config.Role{{Name: "admin", Subjects: []string{"bearer:operator"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerV2Silences(mux, s, p)
	mux.Handle("/api/v1/", publicHandler(s, p, "test"))
	mux.Handle("/", handler(ctx, "test", s, p, Adapters{Reload: func(ctx context.Context, actor string) error {
		return s.ReloadNotifications(ctx, nil, time.Now(), actor)
	}}))
	request := func(method, path, id string, browser bool, want int) {
		t.Helper()
		r := httptest.NewRequest(method, path+"?private-query", strings.NewReader(`{"createdBy":"spoofed"}`))
		r.Header.Set("X-AlertForge-Write", "1")
		r.Header.Set("Authorization", "Bearer sample-"+id)
		r.Header.Set("Cookie", "session=private-cookie")
		if browser {
			r.Header.Set("Origin", "https://other.example.test")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want || (want == 401 && w.Header().Get("WWW-Authenticate") == "") {
			t.Fatalf("%s %s: got %d want %d", method, path, w.Code, want)
		}
	}
	for _, tc := range []struct{ method, path, resource string }{
		{"POST", "/api/v1/silences", "silence.write"},
		{"POST", "/api/v1/silences/private-id/expire", "silence.write"},
		{"POST", "/api/v2/silences", "silence.write"},
		{"DELETE", "/api/v2/silence/private-id", "silence.write"},
		{"GET", "/api/v1/audit", "audit.read"},
		{"GET", "/api/v1/audit/events", "audit.read"},
		{"POST", "/-/reload", "config.reload"},
	} {
		request(tc.method, tc.path, "invalid", false, 401)
		request(tc.method, tc.path, "reader", false, 403)
		rows, err := s.Audit(ctx, 0, 1)
		if err != nil || len(rows) != 1 || rows[0].Actor != "bearer:reader" || rows[0].Action != "access.denied" || rows[0].Resource != tc.resource || rows[0].Revision != 0 {
			t.Fatalf("%s: invalid denial: %v", tc.path, err)
		}
	}
	request("GET", "/api/v1/silences", "reader", false, 403)
	request("GET", "/api/v2/silences", "reader", false, 403)
	request("GET", "/api/v1/audit", "operator", false, 400)
	request("POST", "/api/v1/silences", "invalid", true, 403)
	request("POST", "/-/reload", "invalid", true, 401)
	request("POST", "/api/v2/silences", "operator", true, 403)
	request("POST", "/-/reload", "operator", true, 403)
	request("POST", "/-/reload", "operator", false, 200)
	rows, err := s.Audit(ctx, 0, 100)
	if err != nil || len(rows) != 10 || rows[0].Action != "config.reload" || rows[0].Actor != "bearer:operator" ||
		rows[1].Action != "access.denied" || rows[1].Actor != "bearer:operator" || rows[2].Resource != "silence.write" {
		t.Fatalf("unexpected administrative history: count=%d, err=%v", len(rows), err)
	}
}

func TestAnonymousAndDisconnectedDenials(t *testing.T) {
	ctx := t.Context()
	s, err := storage.Open(ctx, storage.Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	p, err := auth.LoadPolicies(config.Config{Auth: config.Auth{Silences: &config.Policy{Type: "none"}}})
	if err != nil {
		t.Fatal(err)
	}
	h := publicHandler(s, p, "test")
	r := httptest.NewRequest("POST", "/api/v1/silences", nil)
	r.SetBasicAuth("spoofed", "sample")
	for range 10 {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatal("expected browser write protection")
		}
	}
	disconnected, cancel := context.WithCancel(ctx)
	cancel()
	recordDenial(r.WithContext(disconnected), s, "basic:reader", "audit.read")
	if rows, err := s.Audit(ctx, 0, 100); err != nil || len(rows) != 1 || rows[0].Actor != "basic:reader" {
		t.Fatal("expected only the verified denial after disconnect")
	}
}

func TestAccessPolicies(t *testing.T) {
	dir := t.TempDir()
	users, token := filepath.Join(dir, "users"), filepath.Join(dir, "token")
	hash, err := bcrypt.GenerateFromPassword([]byte("example"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(users, []byte("ops: "+string(hash)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte("sample-token"), 0600); err != nil {
		t.Fatal(err)
	}
	var source string
	store := testStore{
		metric: prometheus.NewGauge(prometheus.GaugeOpts{Name: "test_metric", Help: "Test metric."}),
		ready:  func(context.Context) error { return nil },
		apply:  func(_ context.Context, b []storage.Input) error { source = b[0].SourceID; return nil },
	}
	cfg := config.Config{Auth: config.Auth{Default: &config.Policy{Type: "basic", UsersFile: users}}}
	build := func() http.Handler {
		p, err := auth.LoadPolicies(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return handler(t.Context(), "test", store, p, Adapters{})
	}
	h := build()
	check := func(path, method string, want int) {
		t.Helper()
		verb := "GET"
		if path == "/api/v2/alerts" {
			verb = "POST"
		}
		r := httptest.NewRequest(verb, path, strings.NewReader(`[{"labels":{"alertname":"Load","source":"spoof"}}]`))
		r.Header.Set("X-Source-ID", "spoof")
		switch method {
		case "basic":
			r.SetBasicAuth("ops", "example")
		case "bearer":
			r.Header.Set("Authorization", "Bearer sample-token")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d", path, method, w.Code, want)
		}
		if want == 401 && w.Header().Get("WWW-Authenticate") == "" {
			t.Fatal("missing challenge")
		}
	}
	for _, path := range []string{"/healthz", "/readyz", "/-/healthy", "/-/ready", "/metrics", "/api/v2/alerts"} {
		check(path, "", 401)
	}
	check("/api/v2/alerts", "basic", 204)
	if source != "ops" {
		t.Fatalf("basic source %q", source)
	}
	cfg.Auth.Metrics = &config.Policy{Type: "bearer", Sources: []config.Source{{ID: "scraper", TokenFile: token}}}
	cfg.Auth.Ingest = &config.Policy{Type: "none", SourceID: "cluster"}
	checkMethods := func(want string) {
		t.Helper()
		policies, err := auth.LoadPolicies(cfg)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		publicHandler(store, policies, "test").ServeHTTP(w, httptest.NewRequest("GET", "/auth/session", nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"readerMethods":`+want) {
			t.Fatalf("unexpected session: %s", w.Body.String())
		}
	}
	checkMethods(`["Basic"]`)
	cfg.Auth.API = &config.Policy{Type: "none"}
	checkMethods(`[]`)
	cfg.Auth.Silences, cfg.Auth.Audit = cfg.Auth.Metrics, cfg.Auth.Metrics
	checkMethods(`["Bearer"]`)
	cfg.Auth.API = nil
	checkMethods(`["Basic","Bearer"]`)
	cfg.Auth.Silences, cfg.Auth.Audit = nil, nil
	h = build()
	check("/metrics", "basic", 401)
	check("/metrics", "bearer", 200)
	check("/readyz", "bearer", 401)
	check("/readyz", "basic", 200)
	check("/api/v2/alerts", "", 204)
	if source != "cluster" {
		t.Fatalf("anonymous source %q", source)
	}
	cfg.Auth.Ingest = nil
	cfg.Sources = cfg.Auth.Metrics.Sources
	h = build()
	check("/api/v2/alerts", "basic", 401)
	check("/api/v2/alerts", "bearer", 204)
	if source != "scraper" {
		t.Fatalf("legacy source %q", source)
	}
}

func TestInternalListener(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var listeners []net.Listener
	for range 2 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners = append(listeners, l)
	}
	p, err := auth.LoadPolicies(config.Config{Auth: config.Auth{Default: &config.Policy{Type: "none"}}})
	if err != nil {
		t.Fatal(err)
	}
	h := handler(ctx, "test", testStore{
		metric: prometheus.NewGauge(prometheus.GaugeOpts{Name: "test_metric", Help: "Test metric."}),
		ready:  func(context.Context) error { return nil },
		apply:  func(context.Context, []storage.Input) error { return nil },
	}, p, Adapters{})
	done := make(chan error, 1)
	public := publicHandler(testStore{}, auth.Policies{API: testSources(t), UI: testSources(t)}, "test")
	go func() { done <- serveListeners(ctx, "test", h, public, listeners, Adapters{}, nil) }()
	client := http.Client{Timeout: 2 * time.Second}
	for i, l := range listeners {
		for path, want := range map[string]int{"/healthz": 200, "/readyz": 200, "/metrics": 200, "/api/v2/alerts": 204, "/api/v1/alerts": 404, "/ui/alerts": 404} {
			url := "http://" + l.Addr().String() + path
			var resp *http.Response
			if path == "/api/v2/alerts" {
				resp, err = client.Post(url, "application/json", strings.NewReader(`[{"labels":{"alertname":"demo"}}]`))
			} else {
				resp, err = client.Get(url)
			}
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if i == 0 {
				want = 404
				if path == "/api/v1/alerts" || path == "/ui/alerts" {
					want = 401
				}
			}
			if resp.StatusCode != want {
				t.Errorf("%s: got %d want %d", url, resp.StatusCode, want)
			}
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
