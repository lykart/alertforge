package main

import (
	"strings"
	"testing"

	"github.com/lykart/alertforge/internal/rules"
)

func TestRuleFixtures(t *testing.T) {
	set, err := rules.Compile(rules.Document{
		APIVersion: "alertforge.io/v1alpha1", Kind: "RuleSet",
		Rules: []rules.Rule{{Name: "utc", Receiver: "ops", Match: `observedAt.getHours() == 8 && source == "demo"`}},
	})
	if err != nil {
		t.Fatal(err)
	}
	const input = `apiVersion: alertforge.io/v1alpha1
kind: RuleTests
cases:
  - name: timezone
    observedAt: 2026-01-01T10:00:00+02:00
    source: demo
    status: firing
    kind: opened
    labels: {alertname: Example}
`
	if _, err := verify(t.Context(), set, []byte(input+"    matches: [utc]\n    receivers: [ops]")); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", "matches: []", "receivers: [elsewhere]", "matches: [utc]\n    typo: true", "matches: [utc]\n---\n{}"} {
		if _, err := verify(t.Context(), set, []byte(input+"    "+invalid)); err == nil {
			t.Errorf("unexpected pass: %s", invalid)
		}
	}
	if _, err := verify(t.Context(), set, []byte(strings.Replace(input, "demo", "other", 1)+"    matches: []")); err != nil {
		t.Fatal(err)
	}
}
