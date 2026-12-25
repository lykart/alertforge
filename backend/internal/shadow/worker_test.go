package shadow

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/correlation"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/storage"
)

type pendingExport struct{ *storage.Store }

func (pendingExport) HistoryStatus(context.Context) (storage.HistoryStatus, error) {
	return storage.HistoryStatus{Available: true, PendingBytes: 1}, nil
}

func TestDurableLifecycle(t *testing.T) {
	ctx := t.Context()
	cfg := storage.Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")}
	p, err := correlation.Parse([]byte(`apiVersion: alertforge.io/v1alpha1
kind: CorrelationPolicy
rules:
  - {name: service, group_by: [service], match: 'true', window: 10s}`))
	if err != nil {
		t.Fatal(err)
	}
	settings := incident.Settings{Wait: 15 * time.Second, StableFor: 20 * time.Second, FlapWindow: time.Minute, FlapTransitions: 2}
	w := New(p, settings, 2)
	var s *storage.Store
	restart := func() {
		t.Helper()
		if s != nil {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}
		s, err = storage.Open(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		w = New(p, settings, 2)
	}
	restart()
	t.Cleanup(func() { _ = s.Close() })
	at := func(sec int) time.Time { return time.Date(2026, 1, 1, 12, 0, sec, 0, time.UTC) }
	input := func(name, level string, sec int) storage.Input {
		return storage.Input{SourceID: "demo", Labels: map[string]string{"alertname": name, "service": "checkout", "severity": level}, Observation: alert.Observation{Status: alert.Firing, StartsAt: at(sec), ObservedAt: at(sec), ValidUntil: at(300)}}
	}
	apply := func(in storage.Input) {
		t.Helper()
		if err := s.Apply(ctx, []storage.Input{in}); err != nil {
			t.Fatal(err)
		}
	}
	resolve := func(in storage.Input, sec int) {
		in.Observation.Status = alert.Resolved
		in.Observation.ObservedAt, in.Observation.EndsAt, in.Observation.ValidUntil = at(sec), at(sec), time.Time{}
		apply(in)
	}
	var id string
	tick := func(sec int, state string, seq int64) incident.Incident {
		t.Helper()
		if err := w.Tick(ctx, s, at(sec)); err != nil {
			t.Fatal(err)
		}
		ds, err := s.Incidents(ctx, "", 0, 10)
		if err != nil || len(ds) != 1 || ds[0].Sequence != seq || ds[0].Incident.State != state || ds[0].Reason == "" {
			t.Fatalf("tick %d: %+v %v", sec, ds, err)
		}
		i := ds[0].Incident
		if id != "" && id != i.ID {
			t.Fatal("incident identity changed")
		}
		id = i.ID
		return i
	}
	a, b := input("Latency", "warning", 0), input("Errors", "critical", 0)
	apply(a)
	apply(b)
	first := tick(1, "pending", 1)
	restart()
	if first.Deadline != at(16) || tick(15, "pending", 1).Deadline != first.Deadline {
		t.Fatal("wait timer lost")
	}
	if err := w.Tick(ctx, pendingExport{s}, at(16)); err == nil {
		t.Fatal("evaluated an incomplete journal")
	}
	if i := tick(17, "active", 2); len(i.Members) != 2 || i.Severity != "critical" {
		t.Fatal("window expiry lost active members")
	}
	c := input("Backlog", "info", 18)
	apply(c)
	tick(19, "active", 3)
	resolve(b, 20)
	if i := tick(21, "active", 4); i.Severity != "warning" || len(i.Members) != 2 {
		t.Fatal("severity did not fall")
	}
	resolve(c, 22)
	tick(23, "recovering", 5)
	d := input("Retries", "warning", 24)
	apply(d)
	if !tick(25, "active", 6).Flapping {
		t.Fatal("missing flapping flag")
	}
	resolve(d, 26)
	tick(27, "recovering", 7)
	restart()
	tick(46, "recovering", 7)
	tick(47, "resolved", 8)
	tick(48, "resolved", 8)
	decisions, err := s.IncidentDecisions(ctx, id, 0, 20)
	if err != nil || len(decisions) != 8 || decisions[7].Incident.Members[0].Sequence == 0 || decisions[0].Incident.Version != first.Version {
		t.Fatal("lost decision evidence")
	}
}
