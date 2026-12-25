package correlation

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/storage"
)

const byService = `- name: service
  match: 'status == "firing"'
  group_by: [service]
  window: 10m
`

func policy(t *testing.T, data string) *Policy {
	t.Helper()
	p, err := Parse([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMembershipAndAggregates(t *testing.T) {
	at := time.Date(2026, 1, 1, 10, 0, 0, 1, time.UTC)
	p := policy(t, policyHeader+byService+`  aggregates:
    - {name: hosts, function: count_distinct, label: instance}
    - {name: total, function: sum, label: load}
    - {name: peak, function: max, label: load}
`)
	event := func(seq int64, id, source, load string) history.Change {
		return history.Change{ObservedAt: at.Add(-10 * time.Minute), Sequence: seq, Kind: "opened", Alert: history.Alert{
			ID: id, SourceID: source, Status: alert.Firing, Labels: map[string]string{"service": "api", "load": load, "instance": "node"},
		}}
	}
	a := event(1, "a", "west", "-2")
	b := event(2, "b", "west", "-3")
	east := event(3, "c", "east", "5")
	old := event(4, "old", "west", "8")
	old.ObservedAt = old.ObservedAt.Add(-time.Nanosecond)
	future := event(5, "next", "west", "9")
	future.ObservedAt = at
	retired := event(6, "retired", "west", "2")
	closed := retired
	closed.Sequence, closed.Alert.Status = 7, alert.Resolved
	rows := []history.Change{a, b, east, old, future, retired, closed, a}
	run := func() Result {
		r, err := p.Evaluate(t.Context(), rows, at)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := run()
	if len(r.Groups) != 2 || r.Groups[0].SourceID != "west" || r.Groups[0].Count != 2 || r.Groups[1].Count != 1 ||
		!reflect.DeepEqual(r.Groups[0].Aggregates, map[string]float64{"hosts": 1, "total": -5, "peak": -2}) {
		t.Fatalf("unexpected membership: %+v", r)
	}
	slices.Reverse(rows)
	if !reflect.DeepEqual(run(), r) {
		t.Fatal("order or retry affected output")
	}
	rows = append(rows, event(8, "a", "west", "-2"))
	updated := run().Groups[0]
	if updated.ID != r.Groups[0].ID || updated.Members[0].Sequence != 8 || updated.Count != 2 || updated.Aggregates["total"] != -5 {
		t.Fatal("revision inflated or split group")
	}
	for _, bad := range []string{"", "NaN", "+Inf", "bad"} {
		got, err := p.Evaluate(t.Context(), []history.Change{a, event(10, "x", "west", bad)}, at)
		if err == nil || len(got.Groups) != 0 {
			t.Fatal("invalid number returned a partial group")
		}
	}
}

func TestGroupingPolicies(t *testing.T) {
	at := time.Now().UTC()
	var changes []history.Change
	for i, source := range []string{"west", "west", "west", "east"} {
		change := history.Change{Sequence: int64(i + 1), ObservedAt: at.Add(-time.Minute), Alert: history.Alert{
			ID: string(rune('a' + i)), SourceID: source, Status: alert.Firing, Labels: map[string]string{"team": "ops"},
		}}
		if i >= 2 {
			change.Alert.Labels["service"] = "api"
		}
		if i == 1 {
			change.Alert.Labels["service"] = ""
		}
		changes = append(changes, change)
	}
	run := func(data string) Result {
		r, err := policy(t, data).Evaluate(t.Context(), changes, at)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := run(policyHeader + byService)
	if len(r.Groups) != 4 {
		t.Fatal("missing keys or sources merged")
	}
	shared := run(policyHeader + byService + "  cross_source: true\n")
	if len(shared.Groups) != 3 || shared.Groups[0].Count != 2 || shared.Groups[0].SourceID != "" || !shared.Groups[1].Isolated || !shared.Groups[2].Isolated {
		t.Fatal("explicit cross-source policy failed")
	}
	second := `- {name: team, group_by: [team], window: 1m, match: 'true'}
`
	two := policyHeader + byService + "  missing: skip\n" + second
	all := run(two)
	first := run("overlap: first\n" + two)
	if all.Skipped != 2 || len(all.Groups) != 4 || all.Groups[0].Count != 3 || first.Skipped != 2 || len(first.Groups) != 3 || first.Groups[0].Count != 2 {
		t.Fatalf("overlap: %+v %+v", all, first)
	}
	revised := run(strings.Replace(two, "1m", "59s", 1))
	if len(revised.Groups) != 2 || revised.Version == all.Version {
		t.Fatal("window scope or version lost")
	}
	for _, g := range revised.Groups {
		for _, old := range all.Groups {
			if g.ID == old.ID {
				t.Fatal("policy update reused prior group")
			}
		}
	}
}

type partialHistory struct{ status storage.HistoryStatus }

func (s partialHistory) JournalDays() int { return 1 }
func (s partialHistory) HistoryStatus(context.Context) (storage.HistoryStatus, error) {
	return s.status, nil
}
func (s partialHistory) Window(context.Context, time.Time, time.Time) ([]storage.Entry, error) {
	return nil, nil
}

func TestCoverage(t *testing.T) {
	p := policy(t, policyHeader+byService)
	at := time.Now().UTC()
	s := partialHistory{storage.HistoryStatus{Available: true, Dropped: 1, PendingBytes: 10, FirstGapAt: at.Add(-time.Minute), LastGapAt: at.Add(-time.Minute)}}
	r, err := Run(t.Context(), s, p, at, at.Add(25*time.Hour))
	if err != nil || len(r.Warnings) != 3 {
		t.Fatalf("missing warnings: %+v %v", r, err)
	}
	s.status.Available = false
	if _, err := Run(t.Context(), s, p, at, at); !errors.Is(err, ErrHistory) {
		t.Fatalf("unexpected outage result: %v", err)
	}
}
