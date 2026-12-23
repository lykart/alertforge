package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOperationalEndpoints(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := handler(ctx, "test")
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
	check(http.MethodPost, "/healthz", http.StatusMethodNotAllowed)
	metrics := check(http.MethodGet, "/metrics", http.StatusOK)
	if !strings.Contains(metrics, `alertforge_build_info{version="test"} 1`) {
		t.Error("missing build information")
	}
	cancel()
	check(http.MethodGet, "/readyz", http.StatusServiceUnavailable)
	check(http.MethodGet, "/healthz", http.StatusOK)
}
