package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/replay"
	"github.com/lykart/alertforge/internal/storage"
)

var (
	readHandler   = Adapters{}.readHandler
	publicHandler = Adapters{}.publicHandler
)

func readRequest(t *testing.T, h http.Handler, path string, want int) []byte {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/"+path, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s: got %d want %d: %s", path, w.Code, want, w.Body)
	}
	return w.Body.Bytes()
}

func openReader(t *testing.T, c storage.Config) (*storage.Store, http.Handler) {
	t.Helper()
	c.SQLitePath = filepath.Join(t.TempDir(), "state.db")
	s, err := storage.Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	p, err := auth.LoadPolicies(config.Config{Auth: config.Auth{API: &config.Policy{Type: "none"}}})
	if err != nil {
		t.Fatal(err)
	}
	return s, readHandler(s, p.API, "test")
}

func TestDisabledPolicies(t *testing.T) {
	_, h := openReader(t, storage.Config{})
	var docs map[string]string
	if err := json.Unmarshal(readRequest(t, h, "policies", 200), &docs); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"correlation", "routing"} {
		if value, ok := docs[name]; !ok || value != "" {
			t.Fatalf("unexpected disabled policy: %v", docs)
		}
	}
	readRequest(t, h, "policies?file=other", 400)
	readRequest(t, readHandler(nil, nil, "test"), "policies", 404)
}

func TestReadPages(t *testing.T) {
	s, h := openReader(t, storage.Config{})
	ctx := t.Context()
	start := time.Date(2026, 1, 1, 0, 0, 0, 123, time.UTC)
	in := storage.Input{SourceID: "east", Labels: map[string]string{"alertname": "Demo", "env": "test"}, Observation: alert.Observation{Status: alert.Firing, StartsAt: start, ObservedAt: start}}
	next := in
	next.Observation.StartsAt = start.Add(time.Minute)
	next.Observation.ObservedAt = next.Observation.StartsAt
	west := in
	west.SourceID = "west"
	if err := s.Apply(ctx, []storage.Input{in, next, west}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Expire(ctx, start.Add(time.Hour), 10); n != 2 || err != nil {
		t.Fatalf("expire: %d %v", n, err)
	}
	const filtered = "alerts?source=east&label=env=test&label=alertname=Demo&from=2026-01-01T00:00:00.000000123Z&limit=1"
	var first, second struct {
		Data       []history.Alert
		NextCursor string
		History    historyView
	}
	decode := func(path string, dst any) {
		t.Helper()
		if err := json.Unmarshal(readRequest(t, h, path, 200), dst); err != nil {
			t.Fatal(err)
		}
	}
	decode(filtered, &first)
	if !first.History.Available || len(first.Data) != 1 || first.Data[0].Status != alert.Expired || first.NextCursor == "" {
		t.Fatalf("first: %+v", first)
	}
	decode(filtered+"&cursor="+first.NextCursor, &second)
	if len(second.Data) != 1 || second.Data[0].Status != alert.Superseded || second.NextCursor != "" || second.Data[0].SourceID != "east" {
		t.Fatalf("second: %+v", second)
	}
	detail := "alerts/" + second.Data[0].ID
	var single struct{ Data history.Alert }
	decode(detail, &single)
	if single.Data.ID != second.Data[0].ID || !single.Data.EndsAt.Equal(next.Observation.StartsAt) || len(single.Data.Fingerprint) != 64 {
		t.Fatalf("detail: %+v", single)
	}
	var changes struct {
		Data       []history.Change
		NextCursor string
	}
	decode(detail+"/timeline?limit=1", &changes)
	if len(changes.Data) != 1 || changes.Data[0].Kind != "opened" || changes.NextCursor == "" {
		t.Fatalf("timeline: %+v", changes)
	}
	decode(detail+"/timeline?cursor="+changes.NextCursor, &changes)
	if len(changes.Data) != 1 || changes.Data[0].Kind != "superseded" {
		t.Fatalf("timeline continuation: %+v", changes)
	}
	var sources struct {
		Data       []sourceView
		NextCursor string
	}
	decode("sources?limit=1", &sources)
	if len(sources.Data) != 1 || sources.Data[0].ID != "east" || sources.NextCursor == "" {
		t.Fatalf("sources: %+v", sources)
	}
	decode("sources?cursor="+sources.NextCursor, &sources)
	if len(sources.Data) != 1 || sources.Data[0].ID != "west" {
		t.Fatalf("sources continuation: %+v", sources)
	}
	for _, bad := range []string{"alerts?cursor=" + first.NextCursor, "sources?cursor=" + first.NextCursor, "alerts?limit=21", "alerts?status=open", "alerts?label=a=b&label=a=c", "alerts?from=bad", "alerts?limit=1&limit=2", "alerts/not-id", detail + "?limit=1", "sources?unknown=1", detail + "/timeline?cursor=!"} {
		readRequest(t, h, bad, 400)
	}
	for _, suffix := range []string{"", "/timeline"} {
		readRequest(t, h, "alerts/00000000-0000-0000-0000-000000000000"+suffix, 404)
	}
	readRequest(t, readHandler(s, nil, "test"), "alerts", 404)
	readRequest(t, readHandler(s, testSources(t), "test"), "alerts", 401)
	readRequest(t, readHandler(s, testSources(t), "test"), "system", 401)
	const window = "replay?from=2026-01-01T00:01:00Z&to=2026-01-01T00:02:00Z&source=east&label=env=test&label=alertname=Demo"
	readRequest(t, readHandler(s, testSources(t), "test"), window, 401)
	readRequest(t, readHandler(s, nil, "test"), window, 404)
	for _, path := range []string{"replay", "replay?from=2026-01-01T00:00:00Z", window + "&cursor=x", window + "&label=env=test", window + "&status=firing"} {
		readRequest(t, h, path, 400)
	}
	firstRun := readRequest(t, h, window, 200)
	if !bytes.Equal(firstRun, readRequest(t, h, window, 200)) {
		t.Fatal("fixed history returned different results")
	}
	var result replay.Result
	if err := json.Unmarshal(firstRun, &result); err != nil {
		t.Fatal(err)
	}
	if result.FormatVersion != 1 || len(result.Initial) != 1 || result.Initial[0].Alert.ID != second.Data[0].ID ||
		len(result.Changes) != 2 || result.Changes[0].Kind != "superseded" || result.Changes[1].Kind != "opened" ||
		result.ActiveAtEnd != 1 {
		t.Fatalf("unexpected replay: %+v", result)
	}
	var system systemView
	decode("system", &system)
	if !system.Ready || system.StateDriver != "sqlite" || system.Split || system.StateBytes == nil || *system.StateBytes <= 0 || system.Retention["journalDays"] != 30 {
		t.Fatalf("system: %+v", system)
	}
}

func TestReadDuringHistoryOutage(t *testing.T) {
	s, h := openReader(t, storage.Config{PostgresDSN: "host='" + filepath.Join(t.TempDir(), "missing") + "' user=test sslmode=disable", MaxBufferBytes: 1})
	start := time.Now().UTC()
	in := storage.Input{SourceID: "demo", Labels: map[string]string{"a": "b"}, Observation: alert.Observation{Status: alert.Firing, StartsAt: start, ObservedAt: start}}
	if err := s.Apply(t.Context(), []storage.Input{in}); err != nil {
		t.Fatal(err)
	}
	readRequest(t, h, "replay?from=2026-01-01T00:00:00Z&to=2026-01-02T00:00:00Z", 503)
	var overview overviewView
	if err := json.Unmarshal(readRequest(t, h, "overview", 200), &overview); err != nil ||
		overview.Recording != nil || overview.History.Available || overview.Active != 1 || overview.Sources != 1 {
		t.Fatalf("degraded overview: %+v, %v", overview, err)
	}
	for path, code := range map[string]int{"alerts": 503, "sources": 200} {
		var page struct {
			Data    []sourceView
			History historyView
		}
		if err := json.Unmarshal(readRequest(t, h, path, code), &page); err != nil {
			t.Fatal(err)
		}
		if page.History.Available || page.History.Dropped != 1 || !page.History.FirstGapAt.Equal(start) {
			t.Fatalf("history: %+v", page.History)
		}
		if path == "sources" && (len(page.Data) != 1 || page.Data[0].Active != 1) {
			t.Fatalf("sources: %+v", page.Data)
		}
	}
}

func TestOverview(t *testing.T) {
	s, h := openReader(t, storage.Config{Retention: storage.Retention{JournalDays: 1, OccurrenceDays: 7}})
	readRequest(t, readHandler(s, testSources(t), "test"), "overview", 401)
	readRequest(t, readHandler(s, nil, "test"), "overview", 404)
	for _, bad := range []string{"overview?window=2d", "overview?window=", "overview?window=1h&window=6h", "overview?source=a"} {
		readRequest(t, h, bad, 400)
	}
	now := time.Now().UTC().Add(-time.Minute)
	var batch []storage.Input
	for i := range 25 {
		at := now.Add(-time.Duration(i) * time.Hour)
		batch = append(batch, storage.Input{SourceID: "demo", Labels: map[string]string{"alertname": "Timeout", "severity": "critical", "instance": strconv.Itoa(i)}, Observation: alert.Observation{Status: alert.Firing, StartsAt: at, ObservedAt: at, ValidUntil: now.Add(time.Hour)}})
	}
	if err := s.Apply(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int64{"overview": 24, "overview?window=1h": 1, "overview?window=6h": 6, "overview?window=7d": 25} {
		var got overviewView
		if err := json.Unmarshal(readRequest(t, h, path, 200), &got); err != nil {
			t.Fatal(err)
		}
		r := got.Recording
		if got.Active != 25 || got.Critical != 25 || got.Sources != 1 || len(got.Severity) != 1 || got.Severity[0].Count != 25 ||
			r == nil || len(r.Activity) != 24 || len(r.Top) != 1 || r.Top[0].Count != want || len(r.Recent) != min(8, int(want)) || r.OutsideRetention != (want == 25) {
			t.Fatalf("%s: %+v, %+v", path, got, r)
		}
		var total int64
		for _, b := range r.Activity {
			total += b.Count
		}
		if total != want {
			t.Fatalf("%s: %d openings, want %d", path, total, want)
		}
	}
}
