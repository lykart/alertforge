package shadow

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/correlation"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/storage"
)

func TestGossipIncidentReconnect(t *testing.T) {
	ctx := t.Context()
	p, err := correlation.Parse([]byte(`apiVersion: alertforge.io/v1alpha1
kind: CorrelationPolicy
rules:
  - {name: service, group_by: [service], match: 'true', window: 10s}`))
	if err != nil {
		t.Fatal(err)
	}
	w := New(p, incident.Settings{Wait: 15 * time.Second, StableFor: 10 * time.Second}, 2)
	at := func(sec int) time.Time { return time.Date(2026, 1, 1, 0, 0, sec, 0, time.UTC) }
	input := func(name string) storage.Input {
		return storage.Input{SourceID: "demo", Labels: map[string]string{"alertname": name, "service": "checkout", "severity": "warning"}, Observation: alert.Observation{Status: alert.Firing, StartsAt: at(0), ObservedAt: at(0), ValidUntil: at(300)}}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	node := func(a, b string, sec int) *storage.Store {
		s, err := storage.OpenGossip(ctx, storage.Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")})
		must(err)
		t.Cleanup(func() { _ = s.Close() })
		s.ConfigureGossipIncidents(true)
		must(s.Apply(ctx, []storage.Input{input(a), input(b)}))
		must(w.Tick(ctx, s, at(sec)))
		return s
	}
	a, b := node("Latency", "Errors", 1), node("Errors", "Latency", 3)
	head := func(s *storage.Store) incident.Incident {
		t.Helper()
		rows, err := s.OpenIncidents(ctx)
		if err != nil || len(rows) != 1 {
			t.Fatalf("open: %+v %v", rows, err)
		}
		return rows[0]
	}
	first, second := head(a), head(b)
	if first.ID == second.ID {
		t.Fatal("expected independent creation")
	}
	page := func(s *storage.Store) []byte {
		data, _, err := s.ReadGossipPage(ctx, 0)
		must(err)
		return data
	}
	left, right := page(a), page(b)
	must(a.ApplyGossipPage(ctx, right, w.Version(), at(4)))
	must(b.ApplyGossipPage(ctx, left, w.Version(), at(4)))
	stale, _ := incident.Advance(&first, nil, at(5), incident.Settings{})
	must(a.SaveDecisions(ctx, []storage.Decision{{Incident: first}, {Incident: stale}}))
	must(b.ApplyGossipPage(ctx, page(a), w.Version(), at(5)))
	for _, s := range []*storage.Store{a, b} {
		must(w.Tick(ctx, s, at(6)))
		if !reflect.DeepEqual(head(s), second) {
			t.Fatalf("changed pending: %+v", head(s))
		}
		must(w.Tick(ctx, s, at(18)))
		if i := head(s); i.State != "active" || i.ID != second.ID {
			t.Fatalf("lost deadline: %+v", i)
		}
	}
	r := input("Errors")
	r.Observation = alert.Observation{Status: alert.Resolved, StartsAt: at(0), EndsAt: at(19), ObservedAt: at(19)}
	must(a.Apply(ctx, []storage.Input{r}))
	must(w.Tick(ctx, a, at(20)))
	must(b.ApplyGossipPage(ctx, page(a), w.Version(), at(21)))
	must(w.Tick(ctx, b, at(23)))
	if i := head(b); i.State != "recovering" || i.Deadline != at(30) {
		t.Fatalf("lost recovery: %+v", i)
	}
	must(w.Tick(ctx, b, at(30)))
	must(a.ApplyGossipPage(ctx, page(b), w.Version(), at(31)))
	must(a.ApplyGossipPage(ctx, right, w.Version(), at(32)))
	if rows, err := a.OpenIncidents(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("reopened: %+v %v", rows, err)
	}
}
