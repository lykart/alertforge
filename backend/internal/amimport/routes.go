package amimport

import (
	"encoding/json"
	"fmt"
	"regexp"
	"regexp/syntax"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/lykart/alertforge/internal/rules"
)

var matcher = regexp.MustCompile(`^\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*(=~|!~|!=|=)\s*("(?:[^"\\\r\n]|\\["\\n])*")\s*$`)

// Check the original pattern before adding the whole-value wrapper.
func validPattern(value string) bool {
	if len(value) > 2048 {
		return false
	}
	_, err := syntax.Parse(value, syntax.Perl)
	return err == nil
}

func literal(v string) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func condition(label, op, value string) string {
	k := literal(label)
	left := `(` + k + ` in labels ? labels[` + k + `] : "")`
	switch op {
	case "=":
		return left + " == " + literal(value)
	case "!=":
		return left + " != " + literal(value)
	default:
		re := left + ".matches(" + literal("^(?:"+value+")$") + ")"
		if op == "!~" {
			return "!" + re
		}
		return re
	}
}

func predicate(n *yaml.Node) (string, bool) {
	var parts []string
	if m := field(n, "matchers"); m != nil {
		if m.Kind != yaml.SequenceNode {
			return "", false
		}
		for _, c := range m.Content {
			p := matcher.FindStringSubmatch(c.Value)
			if p == nil {
				return "", false
			}
			v, err := strconv.Unquote(p[3])
			if err != nil || strings.HasSuffix(p[2], "~") && !validPattern(v) {
				return "", false
			}
			parts = append(parts, condition(p[1], p[2], v))
		}
	}
	for _, key := range []string{"match", "match_re"} {
		m := field(n, key)
		if m == nil {
			continue
		}
		if m.Kind != yaml.MappingNode {
			return "", false
		}
		op := "="
		if key == "match_re" {
			op = "=~"
		}
		for i := 0; i < len(m.Content); i += 2 {
			if !isString(m.Content[i+1]) || op == "=~" && !validPattern(m.Content[i+1].Value) {
				return "", false
			}
			parts = append(parts, condition(m.Content[i].Value, op, m.Content[i+1].Value))
		}
	}
	if len(parts) == 0 {
		return "true", true
	}
	return strings.Join(parts, " && "), true
}

type translator struct {
	report *Report
	doc    rules.Document
	names  map[string]bool
}

func (r *Report) translate(root, receivers *yaml.Node) (Report, error) {
	if root == nil || receivers == nil || receivers.Kind != yaml.SequenceNode {
		return r.fail("route", "route and receivers required")
	}
	t := translator{r, rules.Document{APIVersion: "alertforge.io/v1alpha1", Kind: "RuleSet"}, map[string]bool{}}
	for i, receiver := range receivers.Content {
		name := field(receiver, "name")
		if name == nil || name.Value == "" || t.names[name.Value] {
			return r.fail(fmt.Sprintf("receivers[%d].name", i), "missing or duplicate receiver")
		}
		t.names[name.Value] = true
	}
	if !t.visit(root, "route", "", "true") {
		return r.fail("route", "selection cannot be translated safely; candidate withheld")
	}
	if _, err := rules.Compile(t.doc); err != nil {
		return r.fail("candidate", "generated rules exceed compiler limits or use invalid identifiers or expressions")
	}
	r.Candidate = &t.doc
	return *r, nil
}

func and(a, b string) string {
	if a == "true" {
		return b
	}
	if b == "true" {
		return a
	}
	return a + " && " + b
}

func (t *translator) visit(n *yaml.Node, path, receiver, guard string) bool {
	if n.Kind != yaml.MappingNode || len(guard) > 2048 || len(t.doc.Rules) >= 100 {
		return false
	}
	if v := field(n, "receiver"); v != nil && v.Value != "" {
		receiver = v.Value
	}
	if !t.names[receiver] {
		t.report.add(path+".receiver", "invalid", "unresolved effective receiver")
		return false
	}
	start := len(t.doc.Rules)
	var children []*yaml.Node
	if v := field(n, "routes"); v != nil {
		if v.Kind != yaml.SequenceNode {
			return false
		}
		children = v.Content
	}
	// A continuing child still prevents parent fallback, but does not
	// exclude later siblings. A stopping child excludes both.
	next, fallback := guard, guard
	for i, child := range children {
		p := fmt.Sprintf("%s.routes[%d]", path, i)
		match, ok := predicate(child)
		if !ok {
			t.report.add(p+".matchers", "unsupported", "use simple quoted matchers or legacy string maps")
			return false
		}
		if !t.visit(child, p, receiver, and(next, match)) {
			return false
		}
		exclude := "!(" + match + ")"
		fallback = and(fallback, exclude)
		c := field(child, "continue")
		if c != nil && c.ShortTag() != "!!bool" {
			return false
		}
		if c == nil || !strings.EqualFold(c.Value, "true") {
			next = and(next, exclude)
		}
		if len(fallback) > 2048 {
			return false
		}
	}
	idx := len(t.doc.Rules)
	t.doc.Rules = append(t.doc.Rules, rules.Rule{Name: fmt.Sprintf("route-%d", idx+1), Match: fallback, Receiver: receiver})
	target := fmt.Sprintf("candidate.rules[%d]", idx)
	t.report.Diagnostics = append(t.report.Diagnostics, Diagnostic{path + ".receiver", target + ".receiver", "translated", "effective receiver including inheritance; identifier only"})
	span := fmt.Sprintf("candidate.rules[%d:%d].match", start, idx+1)
	for i := 0; i < len(n.Content); i += 2 {
		key := n.Content[i].Value
		switch key {
		case "receiver", "group_by", "group_wait", "group_interval", "repeat_interval":
		case "routes", "matchers", "match", "match_re", "continue":
			if path == "route" && key != "routes" && (key != "continue" || !strings.EqualFold(n.Content[i+1].Value, "false")) {
				return false
			}
			t.report.Diagnostics = append(t.report.Diagnostics, Diagnostic{path + "." + key, span, "translated", "ordered selection, sibling exclusion and parent fallback"})
		case "active_time_intervals", "mute_time_intervals", "labels":
			t.report.add(path+"."+key, "unsupported", "route labels and suppression windows are not applied")
		default:
			t.report.add(fmt.Sprintf("%s.field[%d]", path, i/2), "invalid", "unknown route field")
			return false
		}
	}
	for _, setting := range []struct{ key, initial string }{{"group_by", "no labels"}, {"group_wait", "30s"}, {"group_interval", "5m"}, {"repeat_interval", "4h"}} {
		mode := "explicit"
		if field(n, setting.key) == nil {
			mode = "inherited"
			if path == "route" {
				mode = "default (" + setting.initial + ")"
			}
		}
		t.report.add(path+"."+setting.key, "unsupported", mode+" grouping or timing setting is not simulated")
	}
	return true
}
