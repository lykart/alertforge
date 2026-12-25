package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lykart/alertforge/internal/auth"
)

func TestPublicRootRedirect(t *testing.T) {
	for _, prefix := range []string{"", "/monitor"} {
		for _, tc := range []struct {
			ui       *auth.Policy
			path     string
			status   int
			location string
		}{
			{&auth.Policy{}, "/", http.StatusFound, prefix + "/ui/"},
			{nil, "/", http.StatusNotFound, ""},
			{&auth.Policy{}, "/missing", http.StatusNotFound, ""},
		} {
			h := Adapters{RoutePrefix: prefix}.webHandler(publicHandler(nil, auth.Policies{UI: tc.ui}, "test"))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, prefix+tc.path, nil))
			if w.Code != tc.status || w.Header().Get("Location") != tc.location {
				t.Errorf("GET %s: %d %q", prefix+tc.path, w.Code, w.Header().Get("Location"))
			}
		}
	}
}

func TestUILoginRedirect(t *testing.T) {
	policies := auth.Policies{UI: &auth.Policy{}, OIDC: &auth.OIDC{}}
	h := Adapters{RoutePrefix: "/team/alerts"}.webHandler(publicHandler(nil, policies, "test"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/team/alerts/ui?window=1h", nil))
	if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/team/alerts/ui/?window=1h" {
		t.Fatalf("UI redirect: %d %q", w.Code, w.Header().Get("Location"))
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/team/alerts/ui/overview", nil))
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/team/alerts/auth/login" {
		t.Fatalf("login redirect: %d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestUIDeepLink(t *testing.T) {
	if _, err := web.ReadFile("web/dist/index.html"); err != nil {
		t.Skip("run task frontend:build to stage the UI")
	}
	for _, prefix := range []string{"", "/team/ui/demo"} {
		h := Adapters{RoutePrefix: prefix}.webHandler(http.HandlerFunc(serveUI))
		base := prefix + "/ui/"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, base+"alerts/example?tab=history", nil))
		for _, attr := range []string{`data-ui-base="` + base + `"`, `href="` + base + `mark.svg"`, `src="` + base + `assets/`, `href="` + base + `assets/`} {
			if !strings.Contains(w.Body.String(), attr) {
				t.Errorf("missing %s in %s", attr, w.Body)
			}
		}
		for path, want := range map[string]int{"mark.svg": 200, "assets/missing.js": 404} {
			w = httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, base+path, nil))
			if w.Code != want || strings.Contains(w.Header().Get("Content-Type"), "text/html") {
				t.Errorf("%s: %d %s", base+path, w.Code, w.Header().Get("Content-Type"))
			}
		}
	}
}
