package suppression

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

const namedCalendars = `time_intervals:
  - name: close
    time_intervals:
      - years: ['2024:2026']
        months: [february, 'april:june']
        days_of_month: [-1]
        weekdays: ['thursday:monday']
        times:
          - {start_time: '10:00', end_time: '10:30'}
          - {start_time: '23:30', end_time: '24:00'}
        location: Asia/Kathmandu
      - {months: [1], days_of_month: [1], years: [2027]}
  - name: transition
    time_intervals:
      - location: Europe/Berlin
        times: [{start_time: '02:15', end_time: '02:45'}]
`

func TestNamedCalendars(t *testing.T) {
	p := parsePolicy(t, namedCalendars)
	if !p.HasTimeInterval("close") || p.HasTimeInterval("missing") {
		t.Fatal("incorrect interval lookup")
	}
	for _, tc := range []struct {
		name, instant string
		want          bool
	}{
		{"close", "2024-02-29T04:14:59Z", false},
		{"close", "2024-02-29T04:15:00Z", true},
		{"close", "2024-02-29T04:45:00Z", false},
		{"close", "2024-02-29T18:14:59Z", true},
		{"close", "2024-02-29T18:15:00Z", false},
		{"close", "2025-02-28T04:15:00Z", true},
		{"close", "2025-03-31T04:15:00Z", false},
		{"close", "2025-04-30T04:15:00Z", false},
		{"close", "2025-05-31T04:15:00Z", true},
		{"close", "2026-02-27T04:15:00Z", false},
		{"close", "2027-02-28T04:15:00Z", false},
		{"close", "2026-12-31T19:00:00-05:00", true},
		{"close", "2027-01-01T00:00:00+05:00", false},
		{"transition", "2026-03-29T00:30:00Z", false},
		{"transition", "2026-03-29T01:30:00Z", false},
		{"transition", "2026-10-25T00:15:00Z", true},
		{"transition", "2026-10-25T00:45:00Z", false},
		{"transition", "2026-10-25T01:15:00Z", true},
		{"transition", "2026-10-25T01:45:00Z", false},
		{"missing", "2026-10-25T01:15:00Z", false},
	} {
		at, err := time.Parse(time.RFC3339, tc.instant)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.InTimeInterval(tc.name, at); got != tc.want {
			t.Errorf("%s at %s: %v", tc.name, tc.instant, got)
		}
		_, next := p.Evaluate(at, nil)
		if next != at.UTC().Truncate(time.Minute).Add(time.Minute) {
			t.Errorf("at %s: next=%v", tc.instant, next)
		}
	}
	data, err := json.Marshal(p)
	if err != nil || !strings.Contains(string(data), `"location":"Asia/Kathmandu"`) {
		t.Fatalf("policy JSON: %s %v", data, err)
	}
	var restored Policy
	if err := json.Unmarshal(data, &restored); err != nil || !restored.InTimeInterval("close", time.Date(2024, 2, 29, 4, 15, 0, 0, time.UTC)) {
		t.Fatalf("calendar JSON round trip: %v", err)
	}
	var empty *Policy
	if empty.HasTimeInterval("close") || empty.InTimeInterval("close", time.Time{}) || !empty.NextChange(time.Time{}).IsZero() {
		t.Fatal("unexpected calendar on nil policy")
	}
}

func TestLegacyCalendarNames(t *testing.T) {
	const legacy = `mute_time_intervals:
  - {name: always, time_intervals: [{}]}
  - {name: never, time_intervals: []}
`
	p := parsePolicy(t, namedCalendars+legacy)
	if !p.InTimeInterval("always", time.Time{}) || !p.HasTimeInterval("never") || p.InTimeInterval("never", time.Time{}) {
		t.Fatal("unexpected legacy calendar match")
	}
	if _, err := Parse([]byte(policyHeader + namedCalendars + strings.Replace(legacy, "always", "close", 1))); err == nil {
		t.Fatal("accepted duplicate across calendar sections")
	}
}

func TestNamedCalendarSchedule(t *testing.T) {
	const scope = `matchers: [{name: team, op: '=', value: ops}]`
	p := parsePolicy(t, namedCalendars+`schedules:
  - {name: holiday, mode: mute, time_intervals: [transition, close], `+scope+`}
  - {name: duty, mode: active, time_intervals: [transition], `+scope+`}
  - {name: fast, mode: repeat, repeat_interval: 5m, time_intervals: [close], `+scope+`}
`)
	got, _ := p.Evaluate(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), []Subject{
		{ID: "ops", Labels: map[string]string{"team": "ops"}}, {ID: "other"},
	})
	if e := got["ops"]; !slices.Equal(e.Reasons, []string{"mute:holiday", "inactive:duty"}) || e.Repeat != 5*time.Minute {
		t.Fatalf("ops: %v", e)
	}
	if e := got["other"]; len(e.Reasons) != 0 || e.Repeat != 0 {
		t.Fatalf("other: %v", e)
	}
}

func TestInvalidNamedCalendars(t *testing.T) {
	for _, change := range [][2]string{
		{"name: transition", "name: close"}, {"name: close", "name: ''"},
		{"-1", "0"}, {"-1", "true"}, {"2024:2026", "2026:2024"},
		{"april:june", "december:june"}, {"thursday:monday", "invalid"},
		{"Asia/Kathmandu", "Unknown/Zone"}, {"10:30", "09:00"},
		{"start_time:", "unknown: x, start_time:"}, {"years:", "extra: x\n        years:"},
	} {
		if _, err := Parse([]byte(policyHeader + strings.Replace(namedCalendars, change[0], change[1], 1))); err == nil {
			t.Errorf("accepted %q", change)
		}
	}
	for _, field := range []string{"[]", "[missing]", "[close], location: UTC"} {
		body := namedCalendars + `schedules:
  - {name: test, matchers: [{name: team, op: '=', value: ops}], mode: mute, time_intervals: ` + field + `}`
		if _, err := Parse([]byte(policyHeader + body)); err == nil {
			t.Errorf("accepted %s", field)
		}
	}
}
