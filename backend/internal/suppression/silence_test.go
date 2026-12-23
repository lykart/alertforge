package suppression

import (
	"testing"
	"time"
)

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
