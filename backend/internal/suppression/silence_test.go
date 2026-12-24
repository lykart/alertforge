package suppression

import (
	"slices"
	"testing"
	"time"
)

func TestSilenceMatcherBudget(t *testing.T) {
	s := Silence{StartsAt: time.Unix(1, 0), EndsAt: time.Unix(2, 0), Comment: "maintenance"}
	literal := Matcher{"job", "=", "api"}
	s.Matchers = slices.Repeat([]Matcher{literal}, 17)
	if Validate(s) == nil {
		t.Fatal("native silence accepted 17 matchers")
	}
	if _, err := Compile(s.Matchers); err == nil {
		t.Fatal("native policy accepted 17 matchers")
	}
	s.CreatedBy = new("ops")
	for _, spec := range [][]Matcher{
		slices.Repeat([]Matcher{literal}, 256),
		slices.Repeat([]Matcher{{"job", "=~", "api.*"}}, 32),
	} {
		s.Matchers = spec
		if err := Validate(s); err != nil {
			t.Fatal(err)
		}
		s.Matchers = append(spec, literal)
		if Validate(s) == nil {
			t.Fatal("accepted over-budget silence")
		}
	}
}

func TestMatcherSemantics(t *testing.T) {
	s := Silence{StartsAt: time.Unix(1, 0), EndsAt: time.Unix(2, 0), Comment: "maintenance"}
	for _, m := range []Matcher{{"a", "=", ""}, {"a", "!=", "x"}, {"a", "=~", ".*"}, {"a", "!~", "x"}, {"a", "=~", "("}, {"a", "?", "x"}} {
		s.Matchers = []Matcher{m}
		if Validate(s) == nil {
			t.Fatalf("accepted unsafe matcher: %+v", m)
		}
	}
	ms, err := Compile([]Matcher{{"a", "=~", "one|two"}, {"b", "!=", "bad"}, {"c", "!~", "abc.*"}, {"d", "=", ""}})
	if err != nil || !ms.Matches(map[string]string{"a": "one"}) || ms.Matches(map[string]string{"a": "one-more"}) || ms.Matches(map[string]string{"a": "two", "c": "abc"}) {
		t.Fatalf("anchoring or empty label mismatch: %v", err)
	}
}

func TestV2NegativeMatchers(t *testing.T) {
	s := Silence{StartsAt: time.Unix(1, 0), EndsAt: time.Unix(2, 0), CreatedBy: new("display")}
	for _, op := range []string{"!=", "!~"} {
		s.Matchers = []Matcher{{"service", op, "demo"}}
		if err := Validate(s); err != nil {
			t.Fatal(err)
		}
		ms, err := Compile(s.Matchers)
		if err != nil || !ms.Matches(nil) || ms.Matches(map[string]string{"service": "demo"}) {
			t.Fatalf("unexpected negative matcher behavior: %s", op)
		}
	}
}
