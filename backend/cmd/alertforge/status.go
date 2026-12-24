package main

import (
	"errors"
	"time"

	"github.com/prometheus/alertmanager/pkg/labels"
	"github.com/prometheus/common/model"
	"go.yaml.in/yaml/v2"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/suppression"
)

// Only accept public metadata here, never a receiver file or sender configuration.
func statusConfig(route string, timeout time.Duration, names []string, receivers map[string]map[string]string, policy *suppression.Policy) (string, error) {
	if timeout == 0 {
		timeout = alert.DefaultResolveTimeout
	}
	var targets []map[string]any
	for _, name := range names {
		target := map[string]any{"name": name}
		if len(receivers[name]) > 0 {
			target["labels"] = receivers[name]
		}
		targets = append(targets, target)
	}
	doc := map[string]any{
		"global":    map[string]any{"resolve_timeout": model.Duration(timeout)},
		"receivers": targets,
	}
	if policy != nil {
		if len(policy.TimeIntervals) > 0 {
			doc["time_intervals"] = policy.TimeIntervals
		}
		var rules []map[string]any
		for _, rule := range policy.InhibitRules {
			rules = append(rules, map[string]any{
				"name": rule.Name, "equal": rule.Equal,
				"source_matchers": statusMatchers(rule.SourceMatchers),
				"target_matchers": statusMatchers(rule.TargetMatchers),
			})
		}
		if len(rules) > 0 {
			doc["inhibit_rules"] = rules
		}
	}
	data, err := yaml.Marshal(doc)
	if err != nil {
		return "", errors.New("cannot serialize public routing configuration")
	}
	return route + string(data), nil
}

func statusMatchers(ms []suppression.Matcher) []string {
	ops := map[string]labels.MatchType{"=": labels.MatchEqual, "!=": labels.MatchNotEqual, "=~": labels.MatchRegexp, "!~": labels.MatchNotRegexp}
	out := make([]string, len(ms))
	for i, m := range ms {
		matcher := labels.Matcher{Name: m.Name, Value: m.Value, Type: ops[m.Op]}
		out[i] = matcher.String()
	}
	return out
}
