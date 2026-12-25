package routing

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

func TestIncrementalGroupMembership(t *testing.T) {
	p, err := Parse([]byte(routingHeader + `- {name: load, target: alert, receiver: sink, match: 'true', group_by: [alertname], group_wait: 3s, group_interval: 2s}
`))
	if err != nil {
		t.Fatal(err)
	}
	planner := Planner{Policy: p, Mode: "shadow"}
	var alerts []storage.Entry
	for i, name := range []string{"Load", "Load", "Lag", "Load"} {
		alerts = append(alerts, storage.Entry{Sequence: 1, Kind: "opened", ObservedAt: instant(i), Record: storage.Record{
			ID: fmt.Sprint(i), SourceID: "west", Labels: map[string]string{"alertname": name}, Occurrence: alert.Occurrence{Status: alert.Firing, ValidUntil: instant(300)},
		}})
	}
	ctx := t.Context()
	cp, _, _, err := planner.Plan(ctx, "", instant(0), alerts[:1], nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	check := func(at, from, to int) {
		t.Helper()
		expected, due, batch, err := planner.Plan(ctx, cp, instant(at), alerts[:to], nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, next, jobs, err := planner.PlanAdditions(ctx, cp, instant(at), alerts[from:to], to)
		if err != nil || expected != got || !next.Equal(due) || !reflect.DeepEqual(jobs, batch) {
			t.Fatalf("incremental plan differs at %d: %v", at, err)
		}
		cp = got
	}
	check(2, 1, 3)
	cp, _, _, err = planner.Plan(ctx, cp, instant(3), alerts[:3], nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	check(4, 3, 4)
	if stale, _, _, err := planner.PlanAdditions(ctx, cp, instant(4), alerts[:1], 4); err != nil || stale != "" {
		t.Fatalf("stale membership reused: %v", err)
	}
	planner = Planner{Policy: p, Mode: "live", Receivers: splitTargets{}}.WithCache()
	cp, _, _, err = planner.Plan(ctx, "", instant(0), alerts[:1], nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	check(2, 1, 3)
	check(3, 3, 3)
	check(4, 3, 4)
	check(5, 4, 4)
	planner.Suppression, err = suppression.Parse([]byte(`apiVersion: alertforge.io/v1alpha1
kind: SuppressionPolicy
inhibit_rules:
  - name: critical-over-warning
    source_matchers: [{name: severity, op: '=', value: critical}]
    target_matchers: [{name: severity, op: '=', value: warning}]
    equal: [alertname]
`))
	if err != nil {
		t.Fatal(err)
	}
	alerts[0].Record.Labels["severity"] = "warning"
	alerts[3].Record.Labels["severity"] = "critical"
	cp, _, _, err = planner.Plan(ctx, "", instant(0), alerts[:1], nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	check(2, 1, 3)
	if stale, _, _, err := planner.PlanAdditions(ctx, cp, instant(3), alerts[3:], 4); err != nil || stale != "" {
		t.Fatalf("new inhibition source did not force reevaluation: %v", err)
	}
	cp, _, jobs, err := planner.Plan(ctx, cp, instant(3), alerts, nil, nil)
	if err != nil || len(jobs.Jobs) == 0 {
		t.Fatalf("source evaluation: %v", err)
	}
	for _, job := range jobs.Jobs {
		for _, sub := range job.Subjects {
			if sub.ID == "0" {
				t.Fatal("inhibited member was delivered")
			}
		}
	}
	if stale, _, _, err := planner.PlanAdditions(ctx, cp, instant(4), nil, 4); err != nil || stale != "" {
		t.Fatalf("reused groups with active inhibition source: %v", err)
	}
}

func TestLargeShadowGroup(t *testing.T) {
	p, err := Parse([]byte(routingHeader + `- {name: load, target: alert, receiver: sink, match: 'true', group_by: [alertname], group_wait: 30s}
`))
	if err != nil {
		t.Fatal(err)
	}
	const count = 100_000
	alerts := make([]storage.Entry, count)
	for i := range alerts {
		alerts[i] = storage.Entry{Sequence: 1, Kind: "opened", ObservedAt: instant(0), Record: storage.Record{
			ID: fmt.Sprintf("00000000-0000-0000-0000-%012d", count-i), SourceID: "west",
			Labels:     map[string]string{"alertname": "HighLoad", "instance": fmt.Sprintf("node-%d", i)},
			Occurrence: alert.Occurrence{Status: alert.Firing, ValidUntil: instant(300)},
		}}
	}
	planner := Planner{Policy: p, Mode: "shadow"}
	cp, due, batch, err := planner.Plan(t.Context(), "", instant(0), alerts, nil, nil)
	if err != nil || len(batch.Jobs) != 0 || !due.Equal(instant(30)) {
		t.Fatalf("group wait: %v %d %v", due, len(batch.Jobs), err)
	}
	cp, _, batch, err = planner.Plan(t.Context(), cp, due, alerts, nil, nil)
	if err != nil || len(batch.Jobs) != 1 || len(cp) > 128<<20 {
		t.Fatalf("opening: %d bytes, %d jobs, %v", len(cp), len(batch.Jobs), err)
	}
	job := batch.Jobs[0]
	if job.Action != "open" || job.Status != "shadow" || len(job.Subjects) != count {
		t.Fatalf("opening: %s %s %d", job.Action, job.Status, len(job.Subjects))
	}
	for i, sub := range job.Subjects {
		if sub.ID != alerts[count-1-i].Record.ID {
			t.Fatalf("unexpected subject at %d", i)
		}
	}
	_, _, batch, err = planner.Plan(t.Context(), cp, instant(31), alerts, nil, nil)
	if err != nil || len(batch.Jobs) != 0 || len(batch.Invalidate) != 0 {
		t.Fatalf("restart: %d jobs, %d invalidations, %v", len(batch.Jobs), len(batch.Invalidate), err)
	}
	planner.Mode = "test"
	if _, _, _, err := planner.Plan(t.Context(), "", instant(0), alerts, nil, nil); !errors.Is(err, ErrLimit) {
		t.Fatalf("oversized pending group before group_wait: %v", err)
	}
}

func TestDeliveryEvidenceLimit(t *testing.T) {
	s := schedule{planning: true}
	if err := s.emit(Decision{Action: "open", Subjects: make([]Subject, 50_001)}); !errors.Is(err, ErrLimit) {
		t.Fatalf("oversized delivery: %v", err)
	}
}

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
	var planner Planner
	open := func(at int) *storage.Store {
		s, err := storage.Open(ctx, cfg)
		must(err)
		planner = Planner{Policy: p, Mode: "test", Suppression: policy}.WithCache()
		must(s.ConfigureNotifications(ctx, planner, instant(at)))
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
	rows, err := s.ActiveAlerts(ctx, instant(4))
	must(err)
	if len(rows) != 2 {
		t.Fatalf("active alerts: %+v", rows)
	}
	for _, row := range rows {
		if len(row.SilencedBy) == 0 || len(row.Groups) != 1 || row.Groups[0].ID != j.GroupID || row.Groups[0].Receiver != "primary" {
			t.Fatalf("lost suppressed group after restart: %+v", row)
		}
	}
	view, err := s.Suppression(ctx)
	must(err)
	if len(view.Muted) != 2 || len(view.Muted[j.Subjects[0].ID])+len(view.Muted[j.Subjects[1].ID]) != 3 {
		t.Fatalf("overlap: %+v", view)
	}
	if selected, muted, ok := planner.RoutingCounts(); !ok || selected != 2 || muted != 2 {
		t.Fatalf("overlapping suppression counts: %d %d %v", selected, muted, ok)
	}
	check(6, "", 0)
	check(9, "open", 1)
	check(12, "update", 2)
	if selected, muted, ok := planner.RoutingCounts(); !ok || selected != 2 || muted != 0 {
		t.Fatalf("after unmute: %d %d %v", selected, muted, ok)
	}
	check(17, "repeat", 2)
	check(60, "", 0)
}
