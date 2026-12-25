package correlation

import (
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/history"
)

const policyHeader = "apiVersion: alertforge.io/v1alpha1\nkind: CorrelationPolicy\nrules:\n"

const policyRule = `- name: west
  match: 'source == "west"'
  group_by: [service, zone]
  window: 1m
`

func TestPolicyEffectiveVersion(t *testing.T) {
	parse := func(data string) *Policy {
		t.Helper()
		p, err := Parse([]byte(data))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	const second = `- name: any
  match: 'true'
  group_by: [service]
  window: 24h
  missing: skip
  cross_source: true
  aggregates:
  - {name: hosts, function: count_distinct, label: host}
  - {name: total, function: sum, label: size}
  - {name: peak, function: max, label: size}
`
	const data = policyHeader + policyRule + second
	p := parse(data)
	if digest, err := hex.DecodeString(p.Version); err != nil || len(digest) != 32 {
		t.Fatalf("invalid version %q", p.Version)
	}
	if p.Overlap != "all" || p.MaxWindow != 24*time.Hour || p.Rules[0].Missing != "isolate" || p.Rules[0].CrossSource ||
		p.Rules[1].Missing != "skip" || !p.Rules[1].CrossSource || p.Rules[1].Aggregates[1] != (Aggregate{"total", "sum", "size"}) {
		t.Fatalf("unexpected policy: %+v", p)
	}
	got, err := p.matcher.Evaluate(t.Context(), history.Change{Alert: history.Alert{SourceID: "west"}})
	if err != nil || len(got) != 2 || got[0].Name != "west" || got[1].Name != "any" {
		t.Fatalf("matches: %v, %v", got, err)
	}
	explicit := "overlap: all\n" + strings.Replace(data, "1m", "60s # equivalent\n  missing: isolate\n  cross_source: false\n  aggregates: []", 1)
	if parse(explicit).Version != p.Version {
		t.Fatal("equivalent policies have different versions")
	}
	for _, changed := range []string{
		"overlap: first\n" + data,
		policyHeader + second + policyRule,
		strings.Replace(data, "service, zone", "zone, service", 1),
		strings.Replace(data, "1m", "1s", 1),
		strings.Replace(data, "label: host", "label: node", 1),
		strings.Replace(data, "source: true", "source: false", 1),
	} {
		if parse(changed).Version == p.Version {
			t.Errorf("unchanged version for %s", changed)
		}
	}
}

func TestPolicyStrictYAML(t *testing.T) {
	const valid = policyHeader + policyRule
	const agg = valid + "  aggregates:\n  - "
	replace := func(from, to string) string { return strings.Replace(valid, from, to, 1) }
	for _, tc := range []struct{ data, path string }{
		{"", "document"},
		{"---\n", "document"},
		{valid + "---\n", "document"},
		{valid + "---\n" + valid, "document"},
		{valid + strings.Repeat(" ", maxDocumentBytes), "document"},
		{"rules: " + strings.Repeat("[", 30) + strings.Repeat("]", 30), "document"},
		{replace("v1alpha1", "v2"), "apiVersion"},
		{replace("CorrelationPolicy", "RuleSet"), "kind"},
		{"overlap: both\n" + valid, "overlap"},
		{"unknown: true\n" + valid, "unknown"},
		{"kind: CorrelationPolicy\n" + valid, "kind"},
		{policyHeader + " []", "rules"},
		{policyHeader + "- null", "rules[0]"},
		{policyHeader + "- !!map {}", "rules[0]"},
		{valid + policyRule, "rules[1].name"},
		{valid + "  name: again", "rules[0].name"},
		{valid + "  typo: []", "rules[0].typo"},
		{valid + "  <<: {missing: skip}", "rules[0].<<"},
		{replace("name: west", "name: &id west") + "  missing: *id", "rules[0]"},
		{replace("name: west", "name: !!str west"), "rules[0].name"},
		{replace("name: west", "name: 42"), "rules[0].name"},
		{replace(`'source == "west"'`, "true"), "rules[0].match"},
		{replace(`'source == "west"'`, "source"), "rules[0].match"},
		{replace(`'source == "west"'`, "'labels[1] == 2'"), "rules[0].match"},
		{replace("  group_by: [service, zone]\n", ""), "rules[0].group_by"},
		{replace("[service, zone]", "[]"), "rules[0].group_by"},
		{replace("zone", "service"), "rules[0].group_by[1]"},
		{replace("zone", "' '"), "rules[0].group_by[1]"},
		{replace("zone", "null"), "rules[0].group_by[1]"},
		{replace("zone", "!custom zone"), "rules[0].group_by[1]"},
		{replace("zone", "a,b,c,d,e,f,g,h"), "rules[0].group_by"},
		{replace("window: 1m", ""), "rules[0].window"},
		{replace("1m", "999ms"), "rules[0].window"},
		{replace("1m", "24h1ns"), "rules[0].window"},
		{valid + "  missing: null", "rules[0].missing"},
		{valid + "  missing: ignore", "rules[0].missing"},
		{valid + "  cross_source: 'true'", "rules[0].cross_source"},
		{valid + "  cross_source: yes", "rules[0].cross_source"},
		{valid + "  aggregates: {}", "rules[0].aggregates"},
		{agg + "{name: count, function: sum, label: x}", "aggregates[0].name"},
		{agg + "{name: a, function: min, label: x}", "aggregates[0].function"},
		{agg + "{name: a, function: sum}", "aggregates[0].label"},
		{agg + "{name: a, function: max, label: 1}", "aggregates[0].label"},
		{agg + "{name: a, function: max, label: x, extra: y}", "aggregates[0].extra"},
		{agg + "{name: a, function: max, label: x}\n  - {name: a, function: sum, label: y}", "aggregates[1].name"},
	} {
		if p, err := Parse([]byte(tc.data)); p != nil || err == nil || !strings.Contains(err.Error(), tc.path) {
			t.Errorf("wanted %s for %.180q, got %v", tc.path, tc.data, err)
		}
	}
}

func TestPolicyLimits(t *testing.T) {
	var data strings.Builder
	data.WriteString(policyHeader)
	for i := range 32 {
		fmt.Fprintf(&data, "- name: r%d\n  match: 'true'\n  group_by: [a,b,c,d,e,f,g,h]\n  window: 1s\n  aggregates:\n", i)
		for j := range 8 {
			fmt.Fprintf(&data, "  - {name: a%d, function: sum, label: size}\n", j)
		}
	}
	if _, err := Parse([]byte(data.String())); err != nil {
		t.Fatal(err)
	}
	for suffix, path := range map[string]string{
		policyRule: "rules must contain",
		"  - {name: extra, function: sum, label: size}\n": "rules[31].aggregates",
	} {
		if _, err := Parse([]byte(data.String() + suffix)); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("wanted %s, got %v", path, err)
		}
	}
}
