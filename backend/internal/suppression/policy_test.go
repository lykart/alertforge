package suppression

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

const policyHeader = `apiVersion: alertforge.io/v1alpha1
kind: SuppressionPolicy
`

func parsePolicy(t *testing.T, body string) *Policy {
	t.Helper()
	p, err := Parse([]byte(policyHeader + body))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInhibition(t *testing.T) {
	p := parsePolicy(t, `inhibit_rules:
  - name: parent
    source_matchers: [{name: parent, op: '=', value: yes}]
    target_matchers: [{name: child, op: '=', value: yes}]
    equal: [cluster, region]
`)
	both := map[string]string{"parent": "yes", "child": "yes"}
	subjects := []Subject{
		{"one", "a", both},
		{"two", "a", both},
		{"target", "a", map[string]string{"child": "yes", "cluster": ""}},
		{"other", "b", map[string]string{"child": "yes"}},
		{"different", "a", map[string]string{"child": "yes", "cluster": "east"}},
		{"source", "a", map[string]string{"parent": "yes", "cluster": "ab", "region": "c"}},
		{"collision", "a", map[string]string{"child": "yes", "cluster": "a", "region": "bc"}},
	}
	got, next := p.Evaluate(time.Time{}, subjects)
	if !next.IsZero() || len(got) != len(subjects) {
		t.Fatalf("effects=%v next=%v", got, next)
	}
	for id, e := range got {
		var want []string
		if id == "target" {
			want = []string{"inhibit:parent"}
		}
		if !slices.Equal(e.Reasons, want) {
			t.Errorf("%s: %v", id, e)
		}
	}
	subjects = append(subjects, Subject{"exclusive", "a", map[string]string{"parent": "yes"}})
	got, _ = p.Evaluate(time.Time{}, subjects)
	for _, id := range []string{"one", "two", "target"} {
		if !slices.Equal(got[id].Reasons, []string{"inhibit:parent"}) {
			t.Errorf("%s: %v", id, got[id])
		}
	}
}

const scheduleBody = `schedules:
  - name: work
    matchers: [{name: team, op: '=', value: ops}]
    location: Europe/Berlin
    weekdays: [sunday]
    start: '02:00'
    end: '03:00'
    mode: mute
`

func TestCalendarDST(t *testing.T) {
	p := parsePolicy(t, scheduleBody)
	for _, tc := range []struct {
		utc   string
		muted bool
	}{
		{"2026-03-29T00:59:59Z", false},
		{"2026-03-29T01:00:00Z", false},
		{"2026-10-25T00:00:00Z", true},
		{"2026-10-25T01:59:59Z", true},
		{"2026-10-25T02:00:00Z", false},
		{"2026-10-26T01:00:00Z", false},
	} {
		at, err := time.Parse(time.RFC3339, tc.utc)
		if err != nil {
			t.Fatal(err)
		}
		got, next := p.Evaluate(at, []Subject{{ID: "a", Labels: map[string]string{"team": "ops"}}})
		if (len(got["a"].Reasons) > 0) != tc.muted || next != at.Truncate(time.Minute).Add(time.Minute) {
			t.Errorf("%s: %v next=%v", tc.utc, got, next)
		}
	}
}

func TestScheduleUnionAndRepeat(t *testing.T) {
	const scope = `matchers: [{name: team, op: '=', value: ops}], location: UTC, `
	p := parsePolicy(t, `schedules:
  - {name: early, `+scope+`mode: active, start: '00:00', end: '09:00'}
  - {name: late, `+scope+`mode: active, start: '17:00', end: '24:00', weekdays: []}
  - {name: pause, `+scope+`mode: mute, start: '17:00', end: '18:00'}
  - {name: fast, `+scope+`mode: repeat, repeat_interval: 5m, start: '17:00', end: '19:00'}
  - {name: slow, `+scope+`mode: repeat, repeat_interval: 30m, start: '17:00', end: '24:00'}
`)
	for _, tc := range []struct {
		hour    int
		reasons []string
		repeat  time.Duration
	}{
		{0, nil, 0},
		{9, []string{"inactive:early", "inactive:late"}, 0},
		{17, []string{"mute:pause"}, 5 * time.Minute},
		{18, nil, 5 * time.Minute},
		{23, nil, 30 * time.Minute},
	} {
		got, _ := p.Evaluate(time.Date(2026, 1, 1, tc.hour, 0, 0, 0, time.UTC), []Subject{
			{ID: "ops", Labels: map[string]string{"team": "ops"}}, {ID: "other"},
		})
		if e := got["ops"]; !slices.Equal(e.Reasons, tc.reasons) || e.Repeat != tc.repeat {
			t.Errorf("%d: %v", tc.hour, e)
		}
		if e := got["other"]; len(e.Reasons) != 0 || e.Repeat != 0 {
			t.Errorf("unmatched: %v", e)
		}
	}
	data, err := json.Marshal(p)
	if err != nil || !strings.Contains(string(data), `"repeatInterval":"30m"`) {
		t.Fatalf("policy JSON: %s %v", data, err)
	}
}

func TestStrictPolicy(t *testing.T) {
	for _, change := range [][2]string{
		{"v1alpha1", "v2"}, {"SuppressionPolicy", "Other"},
		{"mode: mute", "mode: mute\n---\n{}"}, {"mode: mute", "mode: mute\n    mode: mute"},
		{"mode: mute", "mode: mute\n    extra: x"}, {"value: ops", "value: ops, extra: x"},
		{"value: ops", "value: true"}, {", value: ops", ""}, {"op: '='", "op: '>'"},
		{"Europe/Berlin", "Local"}, {"Europe/Berlin", "Invalid/Zone"}, {"Europe/Berlin", "''"},
		{"sunday", "sun"}, {"sunday", "sunday, sunday"}, {"02:00", "2:00"},
		{"02:00", "24:00"}, {"03:00", "24:01"}, {"03:00", "02:00"}, {"03:00", "01:00"},
		{"mute", "other"}, {"mute", "repeat"}, {"mute", "repeat\n    repeat_interval: 0s"},
		{"mute", "active\n    repeat_interval: 1h"}, {"mute", "mute\n    repeat_interval: ''"},
	} {
		input := strings.Replace(policyHeader+scheduleBody, change[0], change[1], 1)
		if _, err := Parse([]byte(input)); err == nil {
			t.Errorf("accepted %q", change)
		}
	}
}
