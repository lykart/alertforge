package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage"
)

func TestRoutingTrace(t *testing.T) {
	s, h := openReader(t, storage.Config{})
	const window = "?from=2026-01-01T10:00:00Z&to=2026-01-01T10:02:00Z"
	const policy = `apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
  - {name: demo, target: alert, match: 'true', receiver: test}`
	post := func(handler http.Handler, query, doc string, want int) []byte {
		t.Helper()
		body, err := json.Marshal(map[string]string{"document": doc})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/api/v1/routing/trace"+query, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want || want == 200 && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("response: %d %s", w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	post(readHandler(s, nil, "test"), window, policy, 404)
	post(readHandler(s, testSources(t), "test"), window, policy, 401)
	for _, query := range []string{"", window + "&source=demo", window + "&to=x", "?from=bad&to=bad"} {
		post(h, query, policy, 400)
	}
	post(h, window, "{}", 422)
	at := time.Date(2026, 1, 1, 9, 59, 0, 0, time.UTC)
	if err := s.Apply(t.Context(), []storage.Input{{SourceID: "demo", Labels: map[string]string{"alertname": "Synthetic"}, Observation: alert.Observation{Status: alert.Firing, ObservedAt: at, StartsAt: at, Annotations: map[string]string{"summary": "private-marker"}}}}); err != nil {
		t.Fatal(err)
	}
	before := readRequest(t, h, "alerts", 200)
	raw := post(h, window, policy, 200)
	if !bytes.Contains(raw, []byte(`"at":"2026-01-01T10:00:30Z","action":"open"`)) || bytes.Contains(raw, []byte("private-marker")) || !bytes.Equal(raw, post(h, window, policy, 200)) || !bytes.Equal(before, readRequest(t, h, "alerts", 200)) {
		t.Fatalf("unexpected trace: %s", raw)
	}
}
