package routing

import (
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/history"
)

const routingHeader = "apiVersion: alertforge.io/v1alpha1\nkind: RoutingPolicy\nroutes:\n"

const westRoute = `- name: west
  target: alert
  match: 'source == "west"'
  receiver: primary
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
	const second = `- name: fallback
  target: incident
  match: 'labels["service"] == "api"'
  receiver: team.2
  group_by: [service, zone]
  group_wait: 0s
  group_interval: 1s
  repeat_interval: 1s
  send_resolved: false
  continue: true
  escalations:
  - {after: 10m, receiver: secondary}
`
	const data = routingHeader + westRoute + second
	p := parse(data)
	if digest, err := hex.DecodeString(p.Version); err != nil || len(digest) != 32 {
		t.Fatalf("invalid version %q", p.Version)
	}
	first, next := p.Routes[0], p.Routes[1]
	if first.GroupWait != 30*time.Second || first.GroupInterval != 5*time.Minute || first.RepeatInterval != 4*time.Hour ||
		!first.SendResolved || first.Continue || first.Bypass || len(first.GroupBy)+len(first.Escalations) != 0 {
		t.Fatalf("unexpected defaults: %+v", first)
	}
	if next.Target != "incident" || next.Receiver != "team.2" || next.GroupWait != 0 || next.GroupInterval != time.Second ||
		next.RepeatInterval != time.Second || next.SendResolved || !next.Continue || strings.Join(next.GroupBy, ",") != "service,zone" ||
		len(next.Escalations) != 1 || next.Escalations[0] != (Escalation{10 * time.Minute, "secondary"}) {
		t.Fatalf("unexpected route: %+v", next)
	}
	change := history.Change{Alert: history.Alert{SourceID: "west"}}
	if ok, err := first.matches(t.Context(), change); !ok || err != nil {
		t.Fatalf("first match: %v, %v", ok, err)
	}
	if ok, err := next.matches(t.Context(), change); ok || err == nil {
		t.Fatalf("missing label: %v, %v", ok, err)
	}
	if ok, err := first.matches(t.Context(), history.Change{}); ok || err != nil {
		t.Fatalf("unexpected match: %v, %v", ok, err)
	}
	const defaults = `  group_by: []
  group_wait: 30000ms
  group_interval: 300s
  repeat_interval: 240m
  send_resolved: true
  continue: false
  bypass: false
  escalations: []
`
	if parse(routingHeader+westRoute+defaults+second).Version != p.Version {
		t.Fatal("explicit defaults changed version")
	}
	for _, changed := range []string{
		routingHeader + second + westRoute,
		routingHeader + westRoute + "  bypass: true\n" + second,
		strings.Replace(data, "secondary", "backup", 1),
		strings.Replace(data, "10m", "11m", 1),
		strings.Replace(data, "service, zone", "zone, service", 1),
	} {
		if parse(changed).Version == p.Version {
			t.Errorf("unchanged version for %s", changed)
		}
	}
}

func TestPolicyStrictYAML(t *testing.T) {
	const valid = routingHeader + westRoute
	const extra = valid + "  "
	const escalation = extra + "escalations:\n  - "
	replace := func(from, to string) string { return strings.Replace(valid, from, to, 1) }
	for _, tc := range []struct{ data, path string }{
		{"", "document"},
		{valid + "---\n", "document"},
		{valid + "---\n" + valid, "document"},
		{valid + strings.Repeat(" ", maxDocumentBytes), "document"},
		{"routes: " + strings.Repeat("[", 30) + strings.Repeat("]", 30), "document"},
		{replace("v1alpha1", "v2"), "apiVersion"},
		{replace("RoutingPolicy", "RuleSet"), "kind"},
		{"kind: RoutingPolicy\n" + valid, "kind"},
		{"unknown: true\n" + valid, "unknown"},
		{routingHeader + " []", "routes"},
		{routingHeader + "- !!map {}", "routes[0]"},
		{valid + westRoute, "routes[1].name"},
		{extra + "typo: false", "routes[0].typo"},
		{extra + "<<: {continue: true}", "routes[0].<<"},
		{extra + "name: duplicate", "routes[0].name"},
		{replace("name: west", "name: &id west") + "  group_by: [*id]", "routes[0].name"},
		{replace("name: west", "name: !!str west"), "routes[0].name"},
		{replace("name: west", "name: bad/id"), "routes[0].name"},
		{replace("- name: west\n  ", "- "), "routes[0].name"},
		{replace("target: alert", ""), "routes[0].target"},
		{replace("target: alert", "target: all"), "routes[0].target"},
		{replace("alert\n", "incident\n") + "  bypass: true", "routes[0].bypass"},
		{replace(`match: 'source == "west"'`, ""), "routes[0].match"},
		{replace(`'source == "west"'`, "true"), "routes[0].match"},
		{replace(`'source == "west"'`, "source"), "routes[0].match"},
		{replace("receiver: primary", ""), "routes[0].receiver"},
		{replace("primary", "https://example.invalid"), "routes[0].receiver"},
		{replace("primary", strings.Repeat("x", 65)), "routes[0].receiver"},
		{extra + "group_by: [a,b,c,d,e,f,g,h,i]", "group_by"},
		{extra + "group_by: [a,a]", "group_by[1]"},
		{extra + "group_by: [null]", "group_by[0]"},
		{extra + "group_by: [!custom zone]", "group_by[0]"},
		{extra + "group_by: [bad key]", "group_by[0]"},
		{extra + "group_wait: 0", "group_wait"},
		{extra + "group_wait: -1ns", "group_wait"},
		{extra + "group_wait: 24h1ns", "group_wait"},
		{extra + "group_interval: 999ms", "group_interval"},
		{extra + "group_interval: 24h1ns", "group_interval"},
		{extra + "group_interval: 5h", "repeat_interval"},
		{extra + "repeat_interval: 299s", "repeat_interval"},
		{extra + "repeat_interval: 720h1ns", "repeat_interval"},
		{extra + "repeat_interval: 30d", "repeat_interval"},
		{extra + "send_resolved: 'true'", "send_resolved"},
		{extra + "continue: yes", "continue"},
		{extra + "bypass: !!bool false", "bypass"},
		{extra + "escalations: {}", "escalations"},
		{escalation + "{receiver: backup}", "escalations[0].after"},
		{escalation + "{after: 0s, receiver: backup}", "escalations[0].after"},
		{escalation + "{after: 720h1ns, receiver: backup}", "escalations[0].after"},
		{escalation + "{after: 1m}", "escalations[0].receiver"},
		{escalation + "{after: 1m, receiver: bad/id}", "escalations[0].receiver"},
		{escalation + "{after: 1m, receiver: a, receiver: b}", "escalations[0].receiver"},
		{escalation + "{after: 1m, receiver: a, extra: b}", "escalations[0].extra"},
		{escalation + "{after: 1m, receiver: a}\n  - {after: 60s, receiver: b}", "escalations[1].after"},
		{escalation + "{after: 1m, receiver: a}\n  - {after: 59s, receiver: b}", "escalations[1].after"},
	} {
		if p, err := Parse([]byte(tc.data)); p != nil || err == nil || !strings.Contains(err.Error(), tc.path) {
			t.Errorf("wanted %s for %.180q, got %v", tc.path, tc.data, err)
		}
	}
}

func TestPolicyLimits(t *testing.T) {
	var data strings.Builder
	data.WriteString(routingHeader)
	for i := range 32 {
		fmt.Fprintf(&data, "- {name: r%d, target: alert, match: 'true', receiver: primary}\n", i)
	}
	if _, err := Parse([]byte(data.String())); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse([]byte(data.String() + westRoute)); err == nil {
		t.Fatal("accepted 33 routes")
	}
	const limits = routingHeader + westRoute + `  group_by: [a,b,c,d,e,f,g,h]
  group_wait: 24h
  group_interval: 24h
  repeat_interval: 720h
  bypass: true
  escalations:
  - {after: 1ns, receiver: a}
  - {after: 1s, receiver: b}
  - {after: 1m, receiver: c}
  - {after: 1h, receiver: d}
  - {after: 720h, receiver: e}
`
	p, err := Parse([]byte(limits + strings.Repeat(" ", maxDocumentBytes-len(limits))))
	if err != nil || !p.Routes[0].Bypass || len(p.Routes[0].Escalations) != 5 {
		t.Fatalf("unexpected policy: %+v, %v", p, err)
	}
	six := strings.Replace(limits, "  - {after: 720h", "  - {after: 2h, receiver: f}\n  - {after: 720h", 1)
	if _, err := Parse([]byte(six)); err == nil {
		t.Fatal("accepted six escalations")
	}
}
