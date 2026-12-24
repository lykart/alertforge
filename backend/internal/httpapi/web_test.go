package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWebScope(t *testing.T) {
	const origin = "https://console.example.test"
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if routePrefix(r) != "/ops/alerts" || r.URL.Path != "/api/v2/silences" {
			http.NotFound(w, r)
			return
		}
		if !validV2SilenceOrigin(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	for _, tc := range []struct {
		path, origin string
		cookie, cors bool
		status       int
	}{
		{"/ops/alerts/api/v2/silences", origin, false, true, 401},
		{"/ops/alerts/api/v2/silences", origin, true, true, 403},
		{"/ops/alerts/api/v2/silences", origin + ".invalid", false, false, 403},
		{"/ops/alerts/api/v1/audit", origin, false, false, 404},
		{"/ops/alerts/-/reload", origin, false, false, 404},
		{"/api/v2/silences", origin, false, false, 404},
		{"/ops/alerts2/api/v2/silences", origin, false, false, 404},
	} {
		a := Adapters{RoutePrefix: "/ops/alerts", CORSOrigin: `https://console\.example\.test`}
		r := httptest.NewRequest(http.MethodPost, tc.path, nil)
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		if tc.cookie {
			r.Header.Set("Cookie", "session=example")
		}
		w := httptest.NewRecorder()
		a.webHandler(next).ServeHTTP(w, r)
		if w.Code != tc.status || (w.Header().Get("Access-Control-Allow-Origin") == origin) != tc.cors || w.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("%+v: status %d, headers %v", tc, w.Code, w.Header())
		}
	}
}
