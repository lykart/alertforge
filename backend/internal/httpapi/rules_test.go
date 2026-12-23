package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/comparison"
	"github.com/lykart/alertforge/internal/correlation"
	"github.com/lykart/alertforge/internal/storage"
)

func TestRulePreview(t *testing.T) {
	s, h := openReader(t, storage.Config{})
	request := func(handler http.Handler, path, body, media string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/rules/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", media)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want || want == 200 && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: got %d want %d: %s", path, w.Code, want, w.Body)
		}
		return w.Body.Bytes()
	}
	const media = "application/json"
	const window = "compare?from=2026-01-01T10:00:00Z&to=2026-01-01T11:00:00Z&source=demo&label=team=ops"
	for _, path := range []string{"validate", "import", window} {
		request(readHandler(s, nil, "test"), path, "{}", media, 404)
		request(readHandler(s, testSources(t), "test"), path, "{}", media, 401)
		request(h, path, "{}", "text/plain", 415)
		request(h, path, "{}", media, 400)
	}
	request(h, "validate", strings.Repeat("x", 2<<20+1), media, 413)
	request(h, "validate", `{"document":"x","document":"y"}`, media, 400)
	request(h, "import", `{"document":"x","amtool":"other"}`, media, 400)
	request(h, "compare", `{"baseline":"a","candidate":"b"}`, media, 400)
	post := func(path string, data map[string]string, want int) []byte {
		t.Helper()
		body, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		return request(h, path, string(body), media, want)
	}
	const base = `apiVersion: alertforge.io/v1alpha1
kind: RuleSet
rules: [{name: normal, match: 'status == "resolved"'}]`
	bad := post("validate", map[string]string{"document": strings.Replace(base, `status == "resolved"`, "42", 1)}, 422)
	if !bytes.Contains(bad, []byte("rules[0].match")) {
		t.Fatal(string(bad))
	}
	raw := post("import", map[string]string{"document": `route: {receiver: operations}
receivers:
  - name: operations
    webhook_configs: [{url: "https://sink.invalid/synthetic-private"}]`}, 200)
	var assessment struct {
		YAML       string
		Deployable bool
	}
	if json.Unmarshal(raw, &assessment) != nil || assessment.Deployable || assessment.YAML == "" || bytes.Contains(raw, []byte("synthetic-private")) {
		t.Fatal("unsafe or missing preview")
	}
	post("validate", map[string]string{"document": assessment.YAML}, 200)
	start := time.Date(2026, 1, 1, 9, 59, 0, 0, time.UTC)
	input := storage.Input{SourceID: "demo", Labels: map[string]string{"team": "ops", "alertname": "Test"}, Observation: alert.Observation{Status: alert.Firing, StartsAt: start, ObservedAt: start}}
	other := input
	other.SourceID = "other"
	if err := s.Apply(t.Context(), []storage.Input{input, other}); err != nil {
		t.Fatal(err)
	}
	before := readRequest(t, h, "alerts", 200)
	pair := map[string]string{"baseline": base, "candidate": assessment.YAML}
	body := post(window, pair, 200)
	var report comparison.Report
	if err := json.Unmarshal(body, &report); err != nil || len(report.Rows) != 1 || !report.Rows[0].Initial || report.ChangedRows != 1 || report.Rows[0].SourceID != "demo" || len(report.Rows[0].Simulation.Added) != 1 {
		t.Fatalf("unexpected report: %s", body)
	}
	if !bytes.Equal(before, readRequest(t, h, "alerts", 200)) || !bytes.Equal(body, post(window, pair, 200)) {
		t.Fatal("comparison changed state or output")
	}
}

func TestCorrelationLiveAndReplay(t *testing.T) {
	s, h := openReader(t, storage.Config{})
	now := time.Now().UTC().Add(-time.Minute)
	in := storage.Input{SourceID: "demo", Labels: map[string]string{"alertname": "Timeout", "instance": "a"}, Observation: alert.Observation{Status: alert.Firing, StartsAt: now, ObservedAt: now}}
	if err := s.Apply(t.Context(), []storage.Input{in, in}); err != nil {
		t.Fatal(err)
	}
	request := func(handler http.Handler, query, doc string, code int) []byte {
		t.Helper()
		body, err := json.Marshal(map[string]string{"document": doc})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/api/v1/correlation"+query, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	const doc = `apiVersion: alertforge.io/v1alpha1
kind: CorrelationPolicy
rules:
  - {name: test, match: 'true', group_by: [alertname], window: 10m}`
	request(readHandler(s, nil, "test"), "", doc, 404)
	request(readHandler(s, testSources(t), "test"), "", doc, 401)
	for _, bad := range []string{"?at=", "?at=bad", "?at=1&at=2", "?from=2026-01-01T10:00:00Z"} {
		request(h, bad, doc, 400)
	}
	request(h, "", "{}", 422)
	raw := request(h, "", doc, 200)
	var r correlation.Result
	if err := json.Unmarshal(raw, &r); err != nil || len(r.Groups) != 1 || r.Groups[0].Count != 1 {
		t.Fatalf("live: %s", raw)
	}
	in.Observation.Status = alert.Resolved
	in.Observation.ObservedAt = r.AsOf
	in.Observation.EndsAt = r.AsOf
	if err := s.Apply(t.Context(), []storage.Input{in}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, request(h, "?at="+r.AsOf.Format(time.RFC3339Nano), doc, 200)) {
		t.Fatal("frozen boundary changed after resolution")
	}
	if !bytes.Contains(request(h, "", doc, 200), []byte(`"groups":[]`)) {
		t.Fatal("live membership did not close")
	}
}
