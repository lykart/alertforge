package routing

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/replay"
	"github.com/lykart/alertforge/internal/storage"
)

func instant(s int) time.Time { return time.Date(2026, 1, 1, 0, 0, s, 0, time.UTC) }

func change(id string, seq int64, second int, status alert.Status) history.Change {
	return history.Change{ObservedAt: instant(second), Sequence: seq, Kind: "opened", Alert: history.Alert{ID: id, SourceID: "west", Status: status, Labels: map[string]string{"alertname": "Lag", "severity": "warning", "environment": "prod", "instance": "node", "cluster": "east"}}}
}

func fixture(t *testing.T, document string, rec replay.Result, incidents ...storage.Decision) []Decision {
	t.Helper()
	p, err := Parse([]byte(document))
	if err != nil {
		t.Fatal(err)
	}
	run := func() Trace {
		got, err := simulate(t.Context(), p, rec, incidents)
		if err != nil {
			t.Fatal(err)
		}
		last := rec.From
		for _, d := range got.Decisions {
			if d.At.Before(last) || !d.At.Before(rec.To) || d.Reason == "" || d.Receiver == "" || len(d.Subjects) == 0 {
				t.Fatalf("invalid decision: %+v", d)
			}
			last = d.At
		}
		return got
	}
	a, b := run(), run()
	if !reflect.DeepEqual(a, b) {
		t.Fatal("trace not reproducible")
	}
	return a.Decisions
}

func TestAnnotationOnlyTrace(t *testing.T) {
	first := change("a", 1, 0, alert.Firing)
	first.Alert.Annotations = map[string]string{"summary": "10"}
	updated := change("a", 2, 1, alert.Firing)
	updated.Kind = "updated"
	updated.Alert.Annotations = map[string]string{"summary": "11"}
	rec := replay.Result{From: instant(0), To: instant(14), Changes: []history.Change{
		first, updated, change("b", 3, 11, alert.Firing),
	}}
	var got []string
	for _, d := range fixture(t, annotationRoute, rec) {
		if d.Action != "selected" {
			got = append(got, fmt.Sprintf("%d %s %d", d.At.Second(), d.Action, len(d.Subjects)))
		}
	}
	if !slices.Equal(got, []string{"0 open 1", "10 repeat 1", "12 update 2"}) {
		t.Fatalf("delivery: %v", got)
	}
}

func TestIncidentRecoveryDelivery(t *testing.T) {
	const doc = routingHeader + `- {name: outages, target: incident, receiver: team, match: 'true', group_wait: 0s, group_interval: 1s, repeat_interval: 10s}
`
	var decisions []storage.Decision
	add := func(at int, state, severity, member string) {
		i := incident.Incident{ID: "i", State: state, UpdatedAt: instant(at), Severity: severity,
			Group: incident.Group{Rule: "load", Members: []incident.Member{{OccurrenceID: member, SourceID: "west"}}}}
		decisions = append(decisions, storage.Decision{Sequence: int64(len(decisions) + 1), Incident: i})
	}
	add(0, "active", "warning", "a")
	add(3, "recovering", "warning", "a")
	add(6, "active", "warning", "a")
	add(12, "active", "critical", "a")
	add(14, "recovering", "critical", "a")
	add(16, "active", "critical", "b")
	add(18, "recovering", "critical", "b")
	add(20, "resolved", "critical", "b")
	var got []string
	for _, d := range fixture(t, doc, replay.Result{From: instant(0), To: instant(22)}, decisions...) {
		if d.Action != "selected" && d.Action != "suppressed" {
			got = append(got, fmt.Sprintf("%d %s", d.At.Second(), d.Action))
		}
	}
	if !slices.Equal(got, []string{"0 open", "10 repeat", "12 update", "16 update", "20 resolved"}) {
		t.Fatalf("delivery: %v", got)
	}
}

func TestDeadlines(t *testing.T) {
	const doc = routingHeader + westRoute + `  group_wait: 5s
  group_interval: 10s
  repeat_interval: 20s
  escalations: [{after: 8s, receiver: lead}]
`
	rec := replay.Result{From: instant(0), To: instant(50), Changes: []history.Change{
		change("a", 1, 0, alert.Firing), change("b", 2, 3, alert.Firing), change("b", 3, 6, alert.Resolved), change("a", 4, 36, alert.Resolved),
	}}
	ds := fixture(t, doc, rec)
	var got []string
	for _, d := range ds {
		if d.Action == "selected" || d.Action == "suppressed" {
			continue
		}
		got = append(got, fmt.Sprintf("%d %s %s %d", d.At.Second(), d.Action, d.Receiver, len(d.Subjects)))
	}
	want := []string{"5 open primary 2", "13 escalate lead 1", "15 update primary 1", "35 repeat primary 1", "45 resolved primary 1", "45 resolved lead 1"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	rec.To = instant(5)
	rec.Changes = rec.Changes[:2]
	if ds := fixture(t, doc, rec); len(ds) != 2 || ds[1].DueAt != instant(5) {
		t.Fatalf("exclusive cutoff: %+v", ds)
	}
	rec.To = instant(20)
	rec.Changes = []history.Change{change("a", 1, 0, alert.Firing), change("a", 2, 5, alert.Expired)}
	if ds := fixture(t, doc, rec); len(ds) != 2 || !strings.Contains(ds[1].Reason, "cancelled") {
		t.Fatalf("terminal at deadline: %+v", ds)
	}
}

func TestIncidentBypass(t *testing.T) {
	data, err := os.ReadFile("../../../frontend/src/routing-example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	a, b := change("critical", 1, -10, alert.Firing), change("warning", 2, -8, alert.Firing)
	a.Alert.Labels["severity"] = "critical"
	rec := replay.Result{From: instant(0), To: instant(1000), Initial: []history.Change{a, b}}
	active := incident.Incident{ID: "i", State: "active", UpdatedAt: instant(-1), Group: incident.Group{Rule: "load", Labels: a.Alert.Labels, Members: []incident.Member{{OccurrenceID: "critical", SourceID: "west"}, {OccurrenceID: "warning", SourceID: "west"}}}}
	end := active
	end.State, end.UpdatedAt = "resolved", instant(930)
	ds := fixture(t, string(data), rec, storage.Decision{Sequence: 1, Incident: active}, storage.Decision{Sequence: 2, Incident: end})
	var got []string
	for _, d := range ds {
		if d.At.Equal(rec.From) && d.Target == "alert" && (d.Action == "selected" || d.Action == "suppressed") {
			got = append(got, d.Subjects[0].ID+" "+d.Route+" "+d.Reason)
		}
		if d.Action == "open" || d.Action == "escalate" || d.Action == "resolved" {
			got = append(got, fmt.Sprintf("%d %s %s", int(d.At.Sub(rec.From).Seconds()), d.Action, d.Receiver))
		}
	}
	want := []string{
		"critical critical Matched with incident bypass",
		"critical remaining Earlier match stopped traversal",
		"warning critical Predicate did not match",
		"warning remaining Covered by a routed incident",
		"0 open oncall", "10 open operations", "310 escalate duty-lead",
		"930 resolved operations", "930 resolved duty-lead", "960 open triage",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestRouteIsolationAndContinuation(t *testing.T) {
	const doc = routingHeader + `- {name: audit, target: alert, receiver: log, match: 'true', group_wait: 0s, continue: true}
- {name: team, target: alert, receiver: ops, match: 'true', group_wait: 0s, group_by: [tenant], send_resolved: false, group_interval: 1s}
- {name: skipped, target: alert, receiver: skipped, match: 'labels["missing"] == "never"'}
`
	a, b, c := change("a", 1, 0, alert.Firing), change("b", 2, 0, alert.Firing), change("c", 3, 0, alert.Firing)
	c.Alert.SourceID = "east"
	rec := replay.Result{From: instant(0), To: instant(10), Changes: []history.Change{a, b, c, change("a", 4, 1, alert.Resolved)}}
	ds := fixture(t, doc, rec)
	opens := map[string]int{}
	disabled := false
	for _, d := range ds {
		if d.Action == "open" {
			opens[d.Route]++
		}
		if d.Action == "suppressed" && d.Reason == "Resolved notifications disabled" {
			disabled = true
		}
	}
	if !disabled || opens["audit"] != 2 || opens["team"] != 3 || opens["skipped"] != 0 {
		t.Fatalf("unexpected routes: %+v", ds)
	}
}

func TestTraceBudget(t *testing.T) {
	p, err := Parse([]byte(routingHeader + westRoute + "  group_interval: 1s\n  repeat_interval: 1s\n"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := simulate(t.Context(), p, replay.Result{From: instant(0), To: instant(30000), Changes: []history.Change{change("a", 1, 0, alert.Firing)}}, nil)
	if !errors.Is(err, ErrLimit) || len(r.Decisions) != 0 {
		t.Fatal("unbounded or partial trace")
	}
}
