package rules

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/history"
)

const header = "apiVersion: alertforge.io/v1alpha1\nkind: RuleSet\nrules:\n"

func TestEvaluate(t *testing.T) {
	set, err := Parse([]byte(header + `
- name: z-1
  match: >-
    source == "west" && status == "firing" && kind == "open" &&
    labels["severity"] == "critical" && annotations.summary.matches("^Disk") &&
    observedAt == timestamp("2026-01-02T03:04:05Z") && observedAt.getHours() == 3
  receiver: team-2
- name: skip
  match: 'has(labels.owner)'
- name: 3-a
  match: '["warning", "critical"].exists(s, labels.severity == s)'
`))
	if err != nil {
		t.Fatal(err)
	}
	change := history.Change{
		Kind: "open", ObservedAt: time.Date(2026, 1, 2, 4, 4, 5, 0, time.FixedZone("east", 3600)),
		Alert: history.Alert{
			SourceID: "west", Status: "firing",
			Labels: map[string]string{"severity": "critical"}, Annotations: map[string]string{"summary": "Disk full"},
		},
	}
	want := []Decision{{Name: "z-1", Receiver: "team-2"}, {Name: "3-a"}}
	for range 2 {
		got, err := set.Evaluate(t.Context(), change)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("got %v, %v; want %v", got, err, want)
		}
	}
	change.Alert.Labels["severity"] = "info"
	if got, err := set.Evaluate(t.Context(), change); err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want no matches", got, err)
	}
}

func TestStrictYAML(t *testing.T) {
	const valid = header + "- name: first\n  match: 'true'\n"
	for _, tc := range []struct{ data, path string }{
		{"", "document"},
		{"---\n", "document"},
		{valid + "---\n", "document"},
		{valid + "---\n" + valid, "document"},
		{strings.Repeat(" ", maxDocumentBytes+1), "document"},
		{"extra: value\n" + valid, "extra"},
		{"kind: RuleSet\n" + valid, "kind"},
		{header + "  []", "rules"},
		{header + "- null", "rules[0]"},
		{header + "- name: 12\n  match: 'true'", "rules[0].name"},
		{header + "- name: one\n  match: true", "rules[0].match"},
		{valid + "  name: second", "rules[0].name"},
		{valid + "  typo: value", "rules[0].typo"},
		{valid + "  receiver: ''", "rules[0].receiver"},
		{valid + "  receiver: null", "rules[0].receiver"},
		{header + "- name: &id test\n  match: *id", "rules[0].match"},
	} {
		if _, err := Parse([]byte(tc.data)); err == nil || !strings.Contains(err.Error(), tc.path) {
			t.Errorf("expected error containing %q, got %v", tc.path, err)
		}
	}
}

func document(rules ...Rule) Document {
	return Document{APIVersion: "alertforge.io/v1alpha1", Kind: "RuleSet", Rules: rules}
}

func TestCompileValidation(t *testing.T) {
	valid := Rule{Name: "ok", Match: "true"}
	for _, tc := range []struct {
		doc  Document
		path string
	}{
		{Document{}, "apiVersion"},
		{Document{APIVersion: "alertforge.io/v1alpha1"}, "kind"},
		{document(), "rules"},
		{document(make([]Rule, maxRules+1)...), "rules"},
		{document(valid, valid), "rules[1].name"},
		{document(Rule{}), "rules[0].name"},
		{document(Rule{Name: "bad id"}), "rules[0].name"},
		{document(Rule{Name: "ok", Receiver: "bad/id"}), "rules[0].receiver"},
	} {
		if _, err := Compile(tc.doc); err == nil || !strings.Contains(err.Error(), tc.path) {
			t.Errorf("expected error containing %q, got %v", tc.path, err)
		}
	}
	for _, match := range []string{
		" ", "labels[", "unknown == 0", "source", "dyn(true)", "labels[1] == 'x'",
		`source.matches("[")`, `source.matches(labels.pattern)`, `labels.exists(k, k == "x")`,
		`observedAt.getHours("Local") == 3`,
		`[1,2].map(x, x+x).size() > 0`, strings.Repeat(" ", maxMatchBytes) + "true",
		"0 in [" + strings.Repeat("1,", maxNodes) + "2]", strings.Repeat("1+", maxDepth+1) + "1 == 0",
	} {
		if _, err := Compile(document(valid, Rule{Name: "bad", Match: match})); err == nil || !strings.Contains(err.Error(), "rules[1].match") {
			t.Errorf("match %.40q: got %v", match, err)
		}
	}
}

func TestEvaluationLimits(t *testing.T) {
	list := "[1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16]"
	expensive := fmt.Sprintf("%s.all(x, %s.all(y, %s.all(z, x+y+z > 0)))", list, list, list)
	set, err := Compile(document(Rule{Name: "first", Match: "true"}, Rule{Name: "cost", Match: expensive}))
	if err != nil {
		t.Fatal(err)
	}
	got, err := set.Evaluate(t.Context(), history.Change{})
	if got != nil || err == nil || !strings.Contains(err.Error(), "cost limit") {
		t.Fatalf("expected cost error without partial decisions, got %v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := set.Evaluate(ctx, history.Change{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want cancellation", err)
	}
	labels := map[string]string{"large": strings.Repeat("x", maxInputBytes)}
	if _, err := set.Evaluate(t.Context(), history.Change{Alert: history.Alert{Labels: labels}}); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("expected input limit, got %v", err)
	}
}

func TestWideAnnotations(t *testing.T) {
	set, err := Compile(document(Rule{Name: "wide", Match: `annotations["999"] == "present"`}))
	if err != nil {
		t.Fatal(err)
	}
	annotations := make(map[string]string)
	for i := range 1000 {
		annotations[fmt.Sprint(i)] = "present"
	}
	if got, err := set.Evaluate(t.Context(), history.Change{Alert: history.Alert{Annotations: annotations}}); err != nil || len(got) != 1 {
		t.Fatalf("wide annotation map: %v, %v", got, err)
	}
}

func TestMissingKey(t *testing.T) {
	set, err := Compile(document(Rule{Name: "missing", Match: `labels.team == "ops"`}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.Evaluate(t.Context(), history.Change{}); err == nil || !strings.Contains(err.Error(), "rules[0].match") {
		t.Fatalf("expected field error, got %v", err)
	}
}
