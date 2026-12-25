package correlation

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/loaderlimits"

	"github.com/lykart/alertforge/internal/rules"
)

const (
	maxDocumentBytes = 256 << 10
	maxRules         = 32
	maxGroupBy       = 8
	maxAggregates    = 8
)

type Policy struct {
	Rules     []Rule
	Overlap   string
	Version   string
	MaxWindow time.Duration
	matcher   *rules.Set
}

type Rule struct {
	Name        string
	Match       string
	GroupBy     []string
	Window      time.Duration
	Missing     string
	CrossSource bool
	Aggregates  []Aggregate
}

type Aggregate struct {
	Name     string
	Function string
	Label    string
}

func Parse(data []byte) (*Policy, error) {
	if len(data) > maxDocumentBytes {
		return nil, fmt.Errorf("document exceeds %d bytes", maxDocumentBytes)
	}
	var root yaml.Node
	if err := yaml.Load(data, &root, yaml.WithPlugin(loaderlimits.New(loaderlimits.DepthValue(8)))); err != nil {
		return nil, fmt.Errorf("invalid policy document: %w", err)
	}
	if len(root.Content) != 1 {
		return nil, errors.New("expected one policy document")
	}
	fields, err := mapping(root.Content[0], "document", "apiVersion", "kind", "overlap", "rules")
	if err != nil {
		return nil, err
	}
	if fields["apiVersion"].Value != "alertforge.io/v1alpha1" {
		return nil, errors.New("apiVersion must be alertforge.io/v1alpha1")
	}
	if fields["kind"].Value != "CorrelationPolicy" {
		return nil, errors.New("kind must be CorrelationPolicy")
	}
	p := &Policy{Overlap: "all"}
	if overlap := fields["overlap"].Value; overlap != "" {
		if overlap != "all" && overlap != "first" {
			return nil, errors.New("overlap must be all or first")
		}
		p.Overlap = overlap
	}
	nodes := fields["rules"].Content
	if len(nodes) == 0 || len(nodes) > maxRules {
		return nil, fmt.Errorf("rules must contain 1 to %d entries", maxRules)
	}
	doc := rules.Document{APIVersion: fields["apiVersion"].Value, Kind: "RuleSet"}
	for i, node := range nodes {
		r, err := parseRule(node, fmt.Sprintf("rules[%d]", i))
		if err != nil {
			return nil, err
		}
		p.Rules = append(p.Rules, r)
		p.MaxWindow = max(p.MaxWindow, r.Window)
		doc.Rules = append(doc.Rules, rules.Rule{Name: r.Name, Match: r.Match})
	}
	p.matcher, err = rules.Compile(doc)
	if err != nil {
		return nil, err
	}
	effective, err := json.Marshal(struct {
		APIVersion string
		Overlap    string
		Rules      []Rule
	}{doc.APIVersion, p.Overlap, p.Rules})
	if err != nil {
		return nil, err
	}
	p.Version = fmt.Sprintf("%x", sha256.Sum256(effective))
	return p, nil
}

func parseRule(node *yaml.Node, path string) (Rule, error) {
	f, err := mapping(node, path, "name", "match", "group_by", "window", "missing", "cross_source", "aggregates")
	if err != nil {
		return Rule{}, err
	}
	r := Rule{Name: f["name"].Value, Match: f["match"].Value, Missing: "isolate"}
	r.Window, err = time.ParseDuration(f["window"].Value)
	if err != nil || r.Window < time.Second || r.Window > 24*time.Hour {
		return Rule{}, fmt.Errorf("%s.window must be a duration from 1s to 24h", path)
	}
	if missing := f["missing"].Value; missing != "" {
		if missing != "isolate" && missing != "skip" {
			return Rule{}, fmt.Errorf("%s.missing must be isolate or skip", path)
		}
		r.Missing = missing
	}
	r.CrossSource = strings.EqualFold(f["cross_source"].Value, "true")
	labels := f["group_by"].Content
	if len(labels) == 0 || len(labels) > maxGroupBy {
		return Rule{}, fmt.Errorf("%s.group_by must contain 1 to %d labels", path, maxGroupBy)
	}
	for i, label := range labels {
		if !plainNode(label, yaml.ScalarNode, "!!str") || strings.TrimSpace(label.Value) == "" || len(label.Value) > 256 || slices.Contains(r.GroupBy, label.Value) {
			return Rule{}, fmt.Errorf("%s.group_by[%d]: expected a unique non-empty string", path, i)
		}
		r.GroupBy = append(r.GroupBy, label.Value)
	}
	aggregates := f["aggregates"].Content
	if len(aggregates) > maxAggregates {
		return Rule{}, fmt.Errorf("%s.aggregates must contain at most %d entries", path, maxAggregates)
	}
	seen := map[string]bool{"count": true}
	for i, item := range aggregates {
		at := fmt.Sprintf("%s.aggregates[%d]", path, i)
		fields, err := mapping(item, at, "name", "function", "label")
		if err != nil {
			return Rule{}, err
		}
		a := Aggregate{Name: fields["name"].Value, Function: fields["function"].Value, Label: fields["label"].Value}
		if len(a.Name) > 64 || len(a.Label) > 256 {
			return Rule{}, fmt.Errorf("%s: aggregate names and labels are limited to 64 and 256 bytes respectively", at)
		}
		if a.Name == "" || seen[a.Name] {
			return Rule{}, fmt.Errorf("%s.name must be unique and non-empty; count is reserved", at)
		}
		seen[a.Name] = true
		if a.Function != "count_distinct" && a.Function != "sum" && a.Function != "max" {
			return Rule{}, fmt.Errorf("%s.function must be count_distinct, sum or max", at)
		}
		if a.Label == "" {
			return Rule{}, fmt.Errorf("%s.label is required", at)
		}
		r.Aggregates = append(r.Aggregates, a)
	}
	return r, nil
}

func plainNode(n *yaml.Node, kind yaml.Kind, tag string) bool {
	return n.Kind == kind && n.Anchor == "" && n.Style&yaml.TaggedStyle == 0 && n.ShortTag() == tag
}

// Inspect nodes before conversion so YAML cannot coerce strings, booleans or nulls.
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
		case "rules", "group_by", "aggregates":
			if !plainNode(value, yaml.SequenceNode, "!!seq") {
				return nil, fmt.Errorf("%s must be a sequence", at)
			}
		case "cross_source":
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
