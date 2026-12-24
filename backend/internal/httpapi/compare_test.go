package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/correlation"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/routing"
	"github.com/lykart/alertforge/internal/storage"
)

type comparisonReader struct {
	reader
	recordings, decisions, windows int
}

func (s *comparisonReader) Recording(ctx context.Context, f storage.Filter) ([]storage.Entry, []storage.Entry, error) {
	s.recordings++
	return s.reader.Recording(ctx, f)
}

func (s *comparisonReader) RoutingDecisions(ctx context.Context, from, to time.Time) ([]storage.Decision, []storage.Decision, error) {
	s.decisions++
	return s.reader.RoutingDecisions(ctx, from, to)
}

func (s *comparisonReader) Window(ctx context.Context, from, to time.Time) ([]storage.Entry, error) {
	s.windows++
	return s.reader.Window(ctx, from, to)
}

func TestComparePolicies(t *testing.T) {
	store, _ := openReader(t, storage.Config{})
	s := &comparisonReader{reader: store}
	policies, err := auth.LoadPolicies(config.Config{Auth: config.Auth{API: &config.Policy{Type: "none"}}})
	if err != nil {
		t.Fatal(err)
	}
	h := readHandler(s, policies.API, "test")
	post := func(path, baseline, candidate string, want int) []byte {
		t.Helper()
		body, err := json.Marshal(map[string]string{"baseline": baseline, "candidate": candidate})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/api/v1/"+path, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	const routes = "routing/compare?from=2026-01-01T10:00:00Z&to=2026-01-01T10:02:00Z"
	const groups = "correlation/compare?at=2026-01-01T10:02:00Z"
	const route = `apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
  - {name: demo, target: alert, match: 'true', receiver: test}`
	const group = `apiVersion: alertforge.io/v1alpha1
kind: CorrelationPolicy
rules:
  - {name: test, match: 'true', group_by: [alertname], window: 1m}`
	post("correlation/compare", group, group, 400)
	post(routes+"&source=a", route, route, 400)
	if !bytes.Contains(post(groups, group, route, 422), []byte("Candidate:")) ||
		!bytes.Contains(post(routes, group, route, 422), []byte("Baseline:")) {
		t.Fatal("expected side-specific validation errors")
	}
	at := time.Date(2026, 1, 1, 9, 59, 0, 0, time.UTC)
	input := storage.Input{SourceID: "demo", Labels: map[string]string{"alertname": "Lag"},
		Observation: alert.Observation{Status: alert.Firing, ObservedAt: at, StartsAt: at, ValidUntil: at.Add(time.Hour)}}
	if err := store.Apply(t.Context(), []storage.Input{input}); err != nil {
		t.Fatal(err)
	}
	var c correlation.Comparison
	if err := json.Unmarshal(post(groups, group, strings.Replace(group, "1m", "5m", 1), 200), &c); err != nil {
		t.Fatal(err)
	}
	if s.windows != 1 || len(c.Baseline.Groups) != 0 || len(c.Candidate.Groups) != 1 || !c.Baseline.AsOf.Equal(c.Candidate.AsOf) {
		t.Fatalf("unexpected correlation comparison: %+v", c)
	}
	var r routing.Comparison
	if err := json.Unmarshal(post(routes, route, strings.Replace(route, "true", "false", 1), 200), &r); err != nil {
		t.Fatal(err)
	}
	if s.recordings != 1 || s.decisions != 1 || len(r.BaselineUnrouted) != 0 || len(r.CandidateUnrouted) != 1 ||
		r.CandidateUnrouted[0].Name != "Lag" || len(r.Baseline.Decisions) != 2 || r.Baseline.Decisions[1].Action != "open" {
		t.Fatalf("unexpected routing comparison: %+v", r)
	}
	member := incident.Member{OccurrenceID: r.CandidateUnrouted[0].ID, SourceID: "demo", AlertName: "Lag"}
	i := incident.Incident{ID: "demo", State: "active", CreatedAt: at, UpdatedAt: at.Add(75 * time.Second),
		Group: incident.Group{Rule: "test", GroupID: "demo", Members: []incident.Member{member}}}
	if err := store.SaveDecisions(t.Context(), []storage.Decision{{Incident: i}}); err != nil {
		t.Fatal(err)
	}
	incidentOnly := strings.Replace(route, "target: alert", "target: incident", 1)
	if err := json.Unmarshal(post(routes, incidentOnly, route, 200), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.BaselineUnrouted) != 0 || len(r.CandidateUnrouted) != 0 {
		t.Fatal("an alert covered by a routed incident must not appear as unrouted")
	}
}
