package routing

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/alertmanager/dispatch"
	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/loaderlimits"

	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/rules"
	"github.com/lykart/alertforge/internal/suppression"
)

const (
	maxDocumentBytes = 256 << 10
	maxCELRoutes     = 32
	maxYAMLDepth     = 80
	maxEscalations   = 5
	maxInterval      = 30 * 24 * time.Hour
	apiVersion       = "alertforge.io/v1alpha1"
)

var (
	identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	labelName  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,255}$`)
)

type Policy struct {
	Version      string
	Routes       []Route
	tree         *dispatch.Route
	routeYAML    string
	treeIndex    []int
	mergeSources bool
	calendar     *suppression.Policy
	hasIntervals bool
}

type Route struct {
	Name                string
	Depth               int `json:"-"`
	Target              string
	Match               string
	Receiver            string
	GroupBy             []string
	GroupWait           time.Duration
	GroupInterval       time.Duration
	RepeatInterval      time.Duration
	SendResolved        bool
	Continue            bool
	Bypass              bool
	Escalations         []Escalation
	GroupByAll          bool              `json:",omitempty"`
	Labels              map[string]string `json:",omitempty"`
	MuteTimeIntervals   []string          `json:",omitempty"`
	ActiveTimeIntervals []string          `json:",omitempty"`
	node                *dispatch.Route
	matcher             *rules.Set
}

func (p *Policy) GroupBySource() bool { return !p.mergeSources }

type Escalation struct {
	After    time.Duration
	Receiver string
}

func (r Route) matches(ctx context.Context, change history.Change) (bool, error) {
	decisions, err := r.matcher.Evaluate(ctx, change)
	return len(decisions) != 0, err
}

func Parse(data []byte) (*Policy, error) {
	if len(data) > maxDocumentBytes {
		return nil, fmt.Errorf("document exceeds %d bytes", maxDocumentBytes)
	}
	var root yaml.Node
	if err := yaml.Load(data, &root, yaml.WithPlugin(loaderlimits.New(loaderlimits.DepthValue(maxYAMLDepth)))); err != nil {
		return nil, errors.New("invalid policy document")
	}
	if len(root.Content) != 1 {
		return nil, errors.New("expected one policy document")
	}
	fields, err := mapping(root.Content[0], "document", "apiVersion", "kind", "routes", "alertmanager_route", "group_by_source")
	if err != nil {
		return nil, err
	}
	if fields["apiVersion"].Value != apiVersion {
		return nil, fmt.Errorf("document.apiVersion must be %s", apiVersion)
	}
	if fields["kind"].Value != "RoutingPolicy" {
		return nil, errors.New("kind must be RoutingPolicy")
	}
	p := &Policy{mergeSources: strings.EqualFold(fields["group_by_source"].Value, "false")}
	if node, ok := fields["alertmanager_route"]; ok {
		if _, both := fields["routes"]; both {
			return nil, errors.New("specify only one of routes or alertmanager_route")
		}
		return p.parseTree(&node)
	}
	nodes := fields["routes"].Content
	if len(nodes) == 0 || len(nodes) > maxCELRoutes {
		return nil, fmt.Errorf("routes must contain 1 to %d entries", maxCELRoutes)
	}
	seen := make(map[string]bool)
	for i, node := range nodes {
		r, err := parseRoute(node, fmt.Sprintf("routes[%d]", i))
		if err != nil {
			return nil, err
		}
		if seen[r.Name] {
			return nil, fmt.Errorf("routes[%d].name: duplicate route name", i)
		}
		seen[r.Name] = true
		p.Routes = append(p.Routes, r)
	}
	return p.versioned()
}

func (p *Policy) versioned() (*Policy, error) {
	effective, err := json.Marshal(struct {
		APIVersion   string
		Routes       []Route
		MergeSources bool `json:",omitempty"`
	}{apiVersion, p.Routes, p.mergeSources})
	if err != nil {
		return nil, err
	}
	p.Version = fmt.Sprintf("%x", sha256.Sum256(effective))
	return p, nil
}

func parseRoute(node *yaml.Node, path string) (Route, error) {
	f, err := mapping(node, path, "name", "target", "match", "receiver", "group_by", "group_wait",
		"group_interval", "repeat_interval", "send_resolved", "continue", "bypass", "escalations")
	if err != nil {
		return Route{}, err
	}
	r := Route{
		Name: f["name"].Value, Target: f["target"].Value, Match: f["match"].Value, Receiver: f["receiver"].Value,
		GroupWait: 30 * time.Second, GroupInterval: 5 * time.Minute, RepeatInterval: 4 * time.Hour,
		SendResolved: !strings.EqualFold(f["send_resolved"].Value, "false"),
		Continue:     strings.EqualFold(f["continue"].Value, "true"),
		Bypass:       strings.EqualFold(f["bypass"].Value, "true"),
	}
	if !identifier.MatchString(r.Name) {
		return Route{}, fmt.Errorf("%s.name must match %s", path, identifier)
	}
	if !identifier.MatchString(r.Receiver) {
		return Route{}, fmt.Errorf("%s.receiver must match %s", path, identifier)
	}
	if r.Target != "alert" && r.Target != "incident" {
		return Route{}, fmt.Errorf("%s.target must be alert or incident", path)
	}
	if r.Bypass && r.Target != "alert" {
		return Route{}, fmt.Errorf("%s.bypass can only be enabled for alerts", path)
	}
	seenLabels := make(map[string]bool, len(f["group_by"].Content))
	for i, label := range f["group_by"].Content {
		if !plainNode(label, yaml.ScalarNode, "!!str") || !labelName.MatchString(label.Value) || seenLabels[label.Value] {
			return Route{}, fmt.Errorf("%s.group_by[%d]: expected a unique label name", path, i)
		}
		seenLabels[label.Value] = true
		r.GroupBy = append(r.GroupBy, label.Value)
	}
	for _, field := range []struct {
		name     string
		value    *time.Duration
		min, max time.Duration
	}{
		{"group_wait", &r.GroupWait, 0, 24 * time.Hour},
		{"group_interval", &r.GroupInterval, time.Second, 24 * time.Hour},
		{"repeat_interval", &r.RepeatInterval, time.Second, maxInterval},
	} {
		if n, ok := f[field.name]; ok {
			d, err := time.ParseDuration(n.Value)
			if err != nil || d < field.min || d > field.max {
				return Route{}, fmt.Errorf("%s.%s must be a duration from %s to %s", path, field.name, field.min, field.max)
			}
			*field.value = d
		}
	}
	if r.RepeatInterval < r.GroupInterval {
		return Route{}, fmt.Errorf("%s.repeat_interval must be at least group_interval", path)
	}
	if len(f["escalations"].Content) > maxEscalations {
		return Route{}, fmt.Errorf("%s.escalations must contain at most %d entries", path, maxEscalations)
	}
	var previous time.Duration
	for i, item := range f["escalations"].Content {
		at := fmt.Sprintf("%s.escalations[%d]", path, i)
		fields, err := mapping(item, at, "after", "receiver")
		if err != nil {
			return Route{}, err
		}
		after, err := time.ParseDuration(fields["after"].Value)
		if err != nil || after <= previous || after > maxInterval {
			return Route{}, fmt.Errorf("%s.after must be greater than %s and at most %s", at, previous, maxInterval)
		}
		receiver := fields["receiver"].Value
		if !identifier.MatchString(receiver) {
			return Route{}, fmt.Errorf("%s.receiver must match %s", at, identifier)
		}
		r.Escalations = append(r.Escalations, Escalation{After: after, Receiver: receiver})
		previous = after
	}
	r.matcher, err = rules.Compile(rules.Document{
		APIVersion: apiVersion, Kind: "RuleSet",
		Rules: []rules.Rule{{Name: r.Name, Match: r.Match, Receiver: r.Receiver}},
	})
	if err != nil {
		return Route{}, fmt.Errorf("%s.match: %w", path, err)
	}
	return r, nil
}

func plainNode(n *yaml.Node, kind yaml.Kind, tag string) bool {
	return n.Kind == kind && n.Anchor == "" && n.Style&yaml.TaggedStyle == 0 && n.ShortTag() == tag
}

func mapping(node *yaml.Node, path string, allowed ...string) (map[string]yaml.Node, error) {
	if !plainNode(node, yaml.MappingNode, "!!map") {
		return nil, fmt.Errorf("%s must be an untagged mapping without anchors or aliases", path)
	}
	fields := make(map[string]yaml.Node)
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		at := path + "." + key.Value
		if !plainNode(key, yaml.ScalarNode, "!!str") {
			return nil, fmt.Errorf("%s: expected a plain string key", at)
		}
		if !slices.Contains(allowed, key.Value) {
			return nil, fmt.Errorf("%s: unknown field", at)
		}
		if _, ok := fields[key.Value]; ok {
			return nil, fmt.Errorf("%s: duplicate field", at)
		}
		switch key.Value {
		case "alertmanager_route":
			if !plainNode(value, yaml.MappingNode, "!!map") {
				return nil, fmt.Errorf("%s must be a mapping", at)
			}
		case "routes", "group_by", "escalations":
			if !plainNode(value, yaml.SequenceNode, "!!seq") {
				return nil, fmt.Errorf("%s must be a sequence", at)
			}
		case "send_resolved", "continue", "bypass", "group_by_source":
			if !plainNode(value, yaml.ScalarNode, "!!bool") {
				return nil, fmt.Errorf("%s must be a boolean", at)
			}
		default:
			if !plainNode(value, yaml.ScalarNode, "!!str") || strings.TrimSpace(value.Value) == "" {
				return nil, fmt.Errorf("%s must be a non-empty string", at)
			}
		}
		fields[key.Value] = *value
	}
	return fields, nil
}
