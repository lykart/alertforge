package routing

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/replay"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

const treeHeader = "apiVersion: alertforge.io/v1alpha1\nkind: RoutingPolicy\nalertmanager_route:\n"

func TestTreeTraversal(t *testing.T) {
	const doc = treeHeader + `  receiver: fallback
  group_by: [absent]
  group_wait: 2s
  group_interval: 3s
  repeat_interval: 5s
  routes:
    - receiver: prod
      match: {environment: prod}
      continue: true
      routes:
        - matchers: ['severity="warning"']
          continue: true
        - match_re: {alertname: 'L.g'}
          receiver: lag
          group_by: ['...']
    - matchers: ['environment!="test"']
      receiver: audit
      group_by: []
    - receiver: never
      matchers: ['severity="warning"', 'environment="prod"']
`
	rec := replay.Result{From: instant(0), To: instant(9)}
	for i, id := range []string{"a", "b", "c", "d"} {
		c := change(id, int64(i+1), 0, alert.Firing)
		c.Alert.Labels["instance"] = id
		if id == "c" {
			c.Alert.Labels["severity"], c.Alert.Labels["alertname"] = "info", "Other"
		}
		if id == "d" {
			c.Alert.Labels["environment"] = "test"
		}
		rec.Changes = append(rec.Changes, c)
	}
	got := map[string][]string{}
	for _, d := range fixture(t, doc, rec) {
		switch d.Action {
		case "selected":
			got[d.Subjects[0].ID] = append(got[d.Subjects[0].ID], d.Receiver)
		case "open", "repeat":
			at := 2
			if d.Action == "repeat" {
				at = 8
			}
			if !d.At.Equal(instant(at)) || len(d.Subjects) != map[string]int{"am.1": 3, "am.0": 1, "am.0.0": 2, "am.0.1": 1, "am": 1}[d.Route] {
				t.Fatalf("unexpected group: %+v", d)
			}
			got[d.Action] = append(got[d.Action], d.Receiver)
		}
	}
	for id, want := range map[string]string{"a": "prod,lag,audit", "b": "prod,lag,audit", "c": "prod,audit", "d": "fallback"} {
		if strings.Join(got[id], ",") != want {
			t.Errorf("%s matched %v", id, got[id])
		}
	}
	for _, action := range []string{"open", "repeat"} {
		slices.Sort(got[action])
		if strings.Join(got[action], ",") != "audit,fallback,lag,lag,prod,prod" {
			t.Errorf("%s: %v", action, got[action])
		}
	}
}

func TestTreeConcurrent(t *testing.T) {
	const doc = treeHeader + `  receiver: default
  routes:
    - receiver: 'Équipe 云'
      matchers: ['severity="warning"']
`
	p, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			other, err := Parse([]byte(doc))
			if err != nil || other.Version != p.Version {
				t.Errorf("inconsistent parse: %v", err)
			}
			nodes := p.treeMatches(map[string]string{"severity": "warning"})
			if len(nodes) != 1 || nodes[0] != p.Routes[1].node || p.Routes[1].Receiver != "Équipe 云" {
				t.Error("inconsistent receiver")
			}
		})
	}
	wg.Wait()
}

func TestInvalidTree(t *testing.T) {
	for _, body := range []string{
		"  {}", "  []", "  receiver: sink\nroutes: []", "  receiver: sink\n  receiver: sink",
		"  receiver: sink\n  routes: [null]", "  receiver: sink\n  continue: true",
		"  receiver: sink\n  matchers: ['x=y']", "  receiver: sink\n  active_time_intervals: [daily]",
		"  receiver: sink\n  routes: [{matchers: ['bad=~\"[\"']}]",
		"  receiver: sink\n  group_by: ['...', a]", "  receiver: sink\n  group_interval: 0s",
		"  receiver: sink\n  routes: [&r {receiver: sink}, *r]",
		"  receiver: https://example.invalid/private", "  receiver: sink\n  receivers: [{password: private}]",
		"  receiver: sink\ngroup_by_source: 'false'",
	} {
		if _, err := Parse([]byte(treeHeader + body)); err == nil || strings.Contains(err.Error(), "private") {
			t.Errorf("unexpected result for %q: %v", body, err)
		}
	}
}

func TestTreeSourceGrouping(t *testing.T) {
	const base = treeHeader + `  receiver: sink
  group_wait: 0s
  group_interval: 1s
  group_by: ['...']
  routes:
    - receiver: sink
      continue: true
    - receiver: sink
      group_by: [alertname]
`
	first := change("a", 1, 0, alert.Firing)
	second := change("b", 2, 0, alert.Firing)
	second.Alert.SourceID = "east"
	rec := replay.Result{From: instant(0), To: instant(4), Changes: []history.Change{first, second}}
	var versions []string
	for i, setting := range []string{"", "group_by_source: true\n", "group_by_source: false\n"} {
		p, err := Parse([]byte(base + setting))
		if err != nil {
			t.Fatal(err)
		}
		versions = append(versions, p.Version)
		want := 4
		if i == 2 {
			want = 2
		}
		opens := 0
		for _, d := range fixture(t, base+setting, rec) {
			if d.Action == "open" {
				opens++
			}
		}
		if opens != want {
			t.Fatalf("trace %q got %d groups, want %d", setting, opens, want)
		}
		pl := Planner{Policy: p, Mode: "live", Receivers: treeTargets{}}
		var rows []storage.Entry
		for _, ch := range rec.Changes {
			rows = append(rows, storage.Entry{Record: storage.Record{ID: ch.Alert.ID, SourceID: ch.Alert.SourceID, Labels: ch.Alert.Labels, Occurrence: alert.Occurrence{Status: alert.Firing}}})
		}
		cp, _, batch, err := pl.Plan(t.Context(), "", instant(0), rows, nil, nil)
		if err != nil || len(batch.Jobs) != want {
			t.Fatalf("live %q: %d groups, %v", setting, len(batch.Jobs), err)
		}
		if i != 2 {
			continue
		}
		_, _, batch, err = pl.Plan(t.Context(), cp, instant(1), rows[1:], nil, nil)
		if err != nil || len(batch.Jobs) != 2 {
			t.Fatalf("partial resolution: %v %v", batch, err)
		}
		for _, j := range batch.Jobs {
			if j.Action != "update" || len(j.Subjects) != 2 || j.Subjects[0].SourceID == j.Subjects[1].SourceID {
				t.Fatal("lost individual source membership on partial resolution")
			}
		}
	}
	if versions[0] != versions[1] || versions[0] == versions[2] {
		t.Fatal("source scope must participate in the effective version")
	}
}

type treeTargets struct{ splitTargets }

func (treeTargets) Targets() map[string][]string {
	return map[string][]string{"sink": {"both"}, "drop": nil}
}

func TestLiveTree(t *testing.T) {
	const body = `  receiver: drop
  group_by: ['...']
  labels: {region: west, owner: ops, target: '{{ .Receiver }}'}
  group_wait: 0s
  group_interval: 1s
  routes:
    - receiver: sink
      labels: {owner: db}
      matchers: ['alertname="Lag"']
`
	p, err := Parse([]byte(treeHeader + body))
	if err != nil {
		t.Fatal(err)
	}
	pl := Planner{Policy: p, Mode: "live", Receivers: splitTargets{}}
	if pl.Validate() == nil {
		t.Fatal("missing root receiver accepted")
	}
	pl.Receivers = treeTargets{}
	rows := []storage.Entry{
		{Record: storage.Record{ID: "a", SourceID: "west", Labels: map[string]string{"alertname": "Lag", "zone": "a"}, Occurrence: alert.Occurrence{Status: alert.Firing}}},
		{Record: storage.Record{ID: "b", SourceID: "west", Labels: map[string]string{"alertname": "Other"}, Occurrence: alert.Occurrence{Status: alert.Firing}}},
	}
	var cp string
	for at, action := range []string{"open", "resolved"} {
		next, _, batch, err := pl.Plan(t.Context(), cp, instant(at), rows[at:], nil, nil)
		if err != nil || len(batch.Jobs) != 1 || batch.Jobs[0].Action != action || batch.Jobs[0].Receiver != "sink" {
			t.Fatalf("%s: %+v %v", action, batch, err)
		}
		var data struct{ GroupLabels, RouteLabels map[string]string }
		want := map[string]string{"region": "west", "owner": "db", "target": "{{ .Receiver }}"}
		if json.Unmarshal(batch.Jobs[0].Payload, &data) != nil || !maps.Equal(data.GroupLabels, rows[0].Record.Labels) || !maps.Equal(data.RouteLabels, want) {
			t.Fatalf("labels: %+v", data)
		}
		cp = next
	}
}

func TestTreeInhibitionAtClosingFlush(t *testing.T) {
	p, err := Parse([]byte(treeHeader + `  receiver: sink
  group_by: [alertname]
  group_wait: 0s
  group_interval: 5s
  routes:
    - receiver: drop
      matchers: ['alertname="Down"']
`))
	if err != nil {
		t.Fatal(err)
	}
	s, err := suppression.Parse([]byte(`apiVersion: alertforge.io/v1alpha1
kind: SuppressionPolicy
inhibit_rules:
  - name: down
    source_matchers: [{name: alertname, op: '=', value: Down}]
    target_matchers: [{name: alertname, op: '=', value: Lag}]
    equal: [cluster]
`))
	if err != nil {
		t.Fatal(err)
	}
	pl := Planner{Policy: p, Mode: "live", Receivers: treeTargets{}, Suppression: s}
	row := func(id, name, cluster string) storage.Entry {
		return storage.Entry{Record: storage.Record{ID: id, SourceID: "demo", Labels: map[string]string{"alertname": name, "cluster": cluster}, Occurrence: alert.Occurrence{Status: alert.Firing}}}
	}
	rows := []storage.Entry{row("down", "Down", "east"), row("blocked", "Lag", "east"), row("allowed", "Lag", "west")}
	cp, _, batch, err := pl.Plan(t.Context(), "", instant(0), rows, nil, nil)
	if err != nil || len(batch.Jobs) != 1 || len(batch.Jobs[0].Subjects) != 1 || batch.Jobs[0].Subjects[0].ID != "allowed" {
		t.Fatalf("open: %+v %v", batch, err)
	}
	cp, _, _, err = pl.Plan(t.Context(), cp, instant(1), rows[:1], nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for remaining, want := range []int{2, 1} {
		_, _, closed, err := pl.Plan(t.Context(), cp, instant(5), rows[:remaining], nil, nil)
		if err != nil || len(closed.Jobs) != 1 || closed.Jobs[0].Action != "resolved" || len(closed.Jobs[0].Subjects) != want {
			t.Fatalf("remaining %d: %+v %v", remaining, closed, err)
		}
	}
}

func TestTreeIntervals(t *testing.T) {
	calendar, err := suppression.Parse([]byte(`apiVersion: alertforge.io/v1alpha1
kind: SuppressionPolicy
time_intervals:
  - name: first
    time_intervals:
      - times: [{start_time: '00:00', end_time: '00:01'}]
  - name: second
    time_intervals:
      - times: [{start_time: '00:01', end_time: '00:02'}]
`))
	if err != nil {
		t.Fatal(err)
	}
	t.Run("live non-continuing route", func(t *testing.T) {
		p, err := Parse([]byte(treeHeader + `  receiver: sink
  group_wait: 0s
  group_interval: 1m
  repeat_interval: 1m
  routes:
    - receiver: sink
      mute_time_intervals: [second]
    - receiver: sink
`))
		if err != nil {
			t.Fatal(err)
		}
		pl := Planner{Mode: "live", Policy: p, Suppression: calendar, Receivers: treeTargets{}}
		rows := []storage.Entry{{Record: storage.Record{ID: "a", SourceID: "west", Occurrence: alert.Occurrence{Status: alert.Firing}}}}
		cp, _, batch, err := pl.Plan(t.Context(), "", instant(0), rows, nil, nil)
		if err != nil || len(batch.Jobs) != 1 || batch.Jobs[0].Route != "am.0" {
			t.Fatalf("opening: %+v %v", batch, err)
		}
		id := batch.Jobs[0].GroupID
		cp, due, batch, err := pl.Plan(t.Context(), cp, instant(60), rows, nil, nil)
		if err != nil || len(batch.Jobs) != 0 || !slices.Equal(batch.Invalidate, []string{id}) || !due.Equal(instant(120)) {
			t.Fatalf("mute: %+v %v", batch, err)
		}
		_, _, batch, err = pl.Plan(t.Context(), cp, instant(120), rows, nil, nil)
		if err != nil || len(batch.Jobs) != 1 || batch.Jobs[0].GroupID != id || batch.Jobs[0].Action != "repeat" {
			t.Fatalf("repeat: %+v %v", batch, err)
		}
	})
	for _, interval := range []string{"mute_time_intervals: [first]", "active_time_intervals: [second]"} {
		p, err := Parse([]byte(treeHeader + `  receiver: fallback
  group_wait: 0s
  routes:
    - receiver: blocked
      continue: true
      ` + interval + `
    - receiver: audit
`))
		if err != nil {
			t.Fatal(err)
		}
		pl := Planner{Mode: "shadow", Policy: p}
		if pl.Validate() == nil {
			t.Fatal("missing calendar accepted")
		}
		pl.Suppression = calendar
		rows := []storage.Entry{{Record: storage.Record{ID: "a", SourceID: "west", Occurrence: alert.Occurrence{Status: alert.Firing}}}}
		cp, due, batch, err := pl.Plan(t.Context(), "", instant(0), rows, nil, nil)
		var state checkpoint
		if err != nil || !due.Equal(instant(60)) || !batch.SuppressionDue.Equal(due) || len(batch.Jobs) != 1 || batch.Jobs[0].Receiver != "audit" ||
			json.Unmarshal([]byte(cp), &state) != nil || !slices.Equal(state.Receivers["a"], []string{"audit", "blocked"}) {
			t.Fatalf("muted: %+v %v", batch, err)
		}
		var route string
		for _, g := range state.SelectedGroups {
			if g.Receiver == "blocked" {
				route = g.Route
			}
		}
		if route == "" || len(pl.ActiveRouteLabels(state.Version, instant(0))[route].MutedBy) != 1 ||
			len(pl.ActiveRouteLabels(state.Version, instant(60))[route].MutedBy) != 0 {
			t.Fatalf("expected calendar change without replanning: %s", interval)
		}
		_, _, batch, err = pl.Plan(t.Context(), cp, instant(60), rows, nil, nil)
		if err != nil || len(batch.Jobs) != 1 || batch.Jobs[0].Receiver != "blocked" {
			t.Fatalf("unmute: %+v %v", batch, err)
		}
		bound, err := p.WithTimeIntervals(calendar)
		if err != nil {
			t.Fatal(err)
		}
		trace, err := simulate(t.Context(), bound, replay.Result{From: instant(0), To: instant(61), Changes: []history.Change{change("a", 1, 0, alert.Firing)}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		var opened []string
		for _, d := range trace.Decisions {
			if d.Action == "open" {
				opened = append(opened, d.Receiver+":"+d.At.Format(time.TimeOnly))
			}
		}
		if !slices.Equal(opened, []string{"audit:00:00:00", "blocked:00:01:00"}) {
			t.Fatal(opened)
		}
	}
}
