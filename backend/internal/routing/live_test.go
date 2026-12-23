package routing

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

func TestDurableRouting(t *testing.T) {
	ctx := t.Context()
	cfg := storage.Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p, err := Parse([]byte(routingHeader + westRoute + `  group_wait: 3s
  group_interval: 1s
- {name: outages, target: incident, receiver: team, match: 'true', group_wait: 0s, group_interval: 1s}
`))
	must(err)
	open := func(at int) *storage.Store {
		s, err := storage.Open(ctx, cfg)
		must(err)
		must(s.ConfigureNotifications(ctx, Planner{Policy: p, Mode: "test"}, instant(at)))
		return s
	}
	s := open(0)
	defer func() { must(s.Close()) }()
	a := storage.Input{SourceID: "west", Labels: map[string]string{"alertname": "Lag"}, Observation: alert.Observation{Status: alert.Firing, ObservedAt: instant(0), StartsAt: instant(0), ValidUntil: instant(6)}}
	must(s.Apply(ctx, []storage.Input{a}))
	must(s.Close())
	s = open(2)
	must(s.AdvanceNotifications(ctx, instant(3)))
	first, ok, err := s.Claim(ctx, instant(3), time.Second)
	must(err)
	if !ok || first.Action != "open" || first.Target != "alert" {
		t.Fatalf("opening: %+v", first)
	}
	must(s.Close())
	s = open(4)
	recovered, ok, err := s.Claim(ctx, instant(4), time.Second)
	must(err)
	if !ok || recovered.ID != first.ID || recovered.Attempts != 2 {
		t.Fatalf("recovery: %+v", recovered)
	}
	must(s.Finish(ctx, recovered, instant(4), "retry"))
	a.Observation.ObservedAt = instant(5)
	a.Observation.ValidUntil = instant(7)
	must(s.Apply(ctx, []storage.Input{a}))
	jobs, err := s.Notifications(ctx, "", 0, 10)
	must(err)
	if len(jobs) != 1 || jobs[0].Status != "retry" {
		t.Fatalf("heartbeat changed jobs: %+v", jobs)
	}
	if _, ok, err := s.Claim(ctx, instant(7), time.Second); ok || err != nil {
		t.Fatalf("claimed before expiry: %v %v", ok, err)
	}
	_, err = s.Expire(ctx, instant(7), 10)
	must(err)
	closed, ok, err := s.Claim(ctx, instant(7), time.Second)
	must(err)
	if !ok || closed.Action != "resolved" {
		t.Fatalf("stale alert retry: %+v", closed)
	}
	must(s.Finish(ctx, closed, instant(7), "delivered"))
	i := incident.Incident{ID: "i", State: "active", UpdatedAt: instant(8), Group: incident.Group{Rule: "load"}}
	must(s.SaveDecisions(ctx, []storage.Decision{{Incident: i}}))
	start, ok, err := s.Claim(ctx, instant(8), time.Second)
	must(err)
	if !ok || start.Target != "incident" || start.Action != "open" {
		t.Fatalf("incident: %+v", start)
	}
	must(s.Finish(ctx, start, instant(8), "retry"))
	i.State, i.UpdatedAt = "resolved", instant(9)
	must(s.SaveDecisions(ctx, []storage.Decision{{Incident: i}}))
	must(s.Close())
	s = open(10)
	end, ok, err := s.Claim(ctx, instant(10), time.Second)
	must(err)
	if !ok || end.Target != "incident" || end.Action != "resolved" {
		t.Fatalf("stale incident retry: %+v", end)
	}
	obsolete, err := s.Notifications(ctx, "obsolete", 0, 10)
	must(err)
	if len(obsolete) != 2 || obsolete[0].ID != start.ID || obsolete[1].ID != first.ID {
		t.Fatalf("obsolete jobs: %+v", obsolete)
	}
}

func TestSuppressionBoundaries(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p, err := Parse([]byte(routingHeader + westRoute + `  group_wait: 0s
  group_interval: 1s
  repeat_interval: 1h
`))
	must(err)
	policy, err := suppression.Parse([]byte(`apiVersion: alertforge.io/v1alpha1
kind: SuppressionPolicy
schedules:
  - name: early
    matchers: [{name: alertname, op: '=', value: Lag}]
    location: UTC
    start: '00:00'
    end: '00:01'
    mode: repeat
    repeat_interval: 5s
`))
	must(err)
	cfg := storage.Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")}
	open := func(at int) *storage.Store {
		s, err := storage.Open(ctx, cfg)
		must(err)
		must(s.ConfigureNotifications(ctx, Planner{Policy: p, Mode: "test", Suppression: policy}, instant(at)))
		return s
	}
	s := open(0)
	defer func() { must(s.Close()) }()
	var inputs []storage.Input
	for _, name := range []string{"Lag", "Load"} {
		inputs = append(inputs, storage.Input{SourceID: "west", Labels: map[string]string{"alertname": name}, Observation: alert.Observation{Status: alert.Firing, ObservedAt: instant(0), StartsAt: instant(0), ValidUntil: instant(300)}})
	}
	must(s.Apply(ctx, inputs))
	j, ok, err := s.Claim(ctx, instant(0), 30*time.Second)
	must(err)
	if !ok || len(j.Subjects) != 2 {
		t.Fatalf("expected grouped opening: %+v", j)
	}
	mute := func(name string, start, end int) {
		_, err := s.SaveSilence(ctx, suppression.Silence{Matchers: []suppression.Matcher{{Name: "alertname", Op: "=", Value: name}}, StartsAt: instant(start), EndsAt: instant(end), Comment: "maintenance"}, "operator", instant(1))
		must(err)
	}
	mute("Load", 2, 12)
	mute("Lag", 3, 6)
	mute("Lag", 4, 9)
	if current, err := s.Current(ctx, j, instant(2)); err != nil || current {
		t.Fatalf("stale lease at boundary: %v %v", current, err)
	}
	check := func(at int, action string, count int) {
		t.Helper()
		must(s.AdvanceNotifications(ctx, instant(at)))
		job, ok, err := s.Claim(ctx, instant(at), time.Second)
		must(err)
		if ok != (count > 0) || job.Action != action || len(job.Subjects) != count || count == 1 && job.Subjects[0].Name != "Lag" {
			t.Fatalf("at %d: %+v", at, job)
		}
		if ok {
			must(s.Finish(ctx, job, instant(at), "delivered"))
		}
	}
	check(2, "update", 1)
	check(3, "", 0)
	must(s.Close())
	s = open(4)
	view, err := s.Suppression(ctx)
	must(err)
	if len(view.Muted) != 2 || len(view.Muted[j.Subjects[0].ID])+len(view.Muted[j.Subjects[1].ID]) != 3 {
		t.Fatalf("overlap: %+v", view)
	}
	check(6, "", 0)
	check(9, "open", 1)
	check(12, "update", 2)
	check(17, "repeat", 2)
	check(60, "", 0)
}
