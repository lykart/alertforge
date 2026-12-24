package suppression

import (
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"time"

	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/loaderlimits"
)

type Policy struct {
	APIVersion   string        `yaml:"apiVersion" json:"apiVersion"`
	Kind         string        `yaml:"kind" json:"kind"`
	InhibitRules []InhibitRule `yaml:"inhibit_rules" json:"inhibitRules"`
	Schedules    []Schedule    `yaml:"schedules" json:"schedules"`
}

type InhibitRule struct {
	Name           string    `yaml:"name" json:"name"`
	SourceMatchers []Matcher `yaml:"source_matchers" json:"sourceMatchers"`
	TargetMatchers []Matcher `yaml:"target_matchers" json:"targetMatchers"`
	Equal          []string  `yaml:"equal" json:"equal"`
	source, target Matchers
}

type Subject struct {
	ID, SourceID string
	Labels       map[string]string
}

type Effect struct {
	Reasons []string
	Repeat  time.Duration
}

var policyName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
var equalLabel = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,255}$`)

func Parse(data []byte) (*Policy, error) {
	if len(data) > 256<<10 {
		return nil, errors.New("suppression policy exceeds 256 KiB")
	}
	var root yaml.Node
	if err := yaml.Load(data, &root, yaml.WithPlugin(loaderlimits.New(loaderlimits.DepthValue(8)))); err != nil {
		return nil, fmt.Errorf("invalid suppression policy: %w", err)
	}
	if err := checkNode(root.Content[0], "document"); err != nil {
		return nil, err
	}
	p := &Policy{InhibitRules: []InhibitRule{}, Schedules: []Schedule{}}
	if err := root.Load(p, yaml.WithKnownFields(), yaml.WithUniqueKeys()); err != nil {
		return nil, fmt.Errorf("invalid suppression policy: %w", err)
	}
	if p.APIVersion != "alertforge.io/v1alpha1" || p.Kind != "SuppressionPolicy" {
		return nil, errors.New("expected alertforge.io/v1alpha1 SuppressionPolicy")
	}
	seen := make(map[string]bool)
	for i := range p.InhibitRules {
		r := &p.InhibitRules[i]
		if !policyName.MatchString(r.Name) || seen[r.Name] {
			return nil, fmt.Errorf("inhibit_rules[%d]: invalid or duplicate name", i)
		}
		seen[r.Name] = true
		if err := r.compile(); err != nil {
			return nil, fmt.Errorf("inhibit_rules[%d]: %w", i, err)
		}
	}
	clear(seen)
	for i := range p.Schedules {
		s := &p.Schedules[i]
		if !policyName.MatchString(s.Name) || seen[s.Name] {
			return nil, fmt.Errorf("schedules[%d]: invalid or duplicate name", i)
		}
		seen[s.Name] = true
		if err := s.compile(); err != nil {
			return nil, fmt.Errorf("schedules[%d]: %w", i, err)
		}
	}
	return p, nil
}

// Reject implicit scalar conversions and distinguish omitted fields from empty strings.
func checkNode(n *yaml.Node, field string) error {
	switch n.Kind {
	case yaml.MappingNode:
		if n.ShortTag() != "!!map" {
			return fmt.Errorf("line %d: expected mapping", n.Line)
		}
		hasValue := false
		for i := 0; i < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" {
				return fmt.Errorf("line %d: expected string key", k.Line)
			}
			hasValue = hasValue || k.Value == "value"
			if err := checkNode(v, k.Value); err != nil {
				return err
			}
		}
		if (field == "matchers" || field == "source_matchers" || field == "target_matchers") && !hasValue {
			return fmt.Errorf("line %d: matcher requires value", n.Line)
		}
	case yaml.SequenceNode:
		if n.ShortTag() != "!!seq" {
			return fmt.Errorf("line %d: expected sequence", n.Line)
		}
		for _, child := range n.Content {
			if err := checkNode(child, field); err != nil {
				return err
			}
		}
	case yaml.ScalarNode:
		if n.ShortTag() == "!!str" && (field != "repeat_interval" || n.Value != "") {
			return nil
		}
		fallthrough
	default:
		return fmt.Errorf("line %d: invalid %s, expected string", n.Line, field)
	}
	return nil
}

func (r *InhibitRule) compile() error {
	var err error
	if r.source, err = Compile(r.SourceMatchers); err != nil {
		return fmt.Errorf("source_matchers: %w", err)
	}
	if r.target, err = Compile(r.TargetMatchers); err != nil {
		return fmt.Errorf("target_matchers: %w", err)
	}
	seen := make(map[string]bool)
	for _, name := range r.Equal {
		if !equalLabel.MatchString(name) || seen[name] {
			return errors.New("invalid or duplicate equal label")
		}
		seen[name] = true
	}
	return nil
}

func (p *Policy) CanInhibit(labels map[string]string) bool {
	for i := range p.InhibitRules {
		if p.InhibitRules[i].source.Matches(labels) {
			return true
		}
	}
	return false
}

func (p *Policy) Evaluate(at time.Time, subjects []Subject) (map[string]Effect, time.Time) {
	effects := make(map[string]Effect, len(subjects))
	var next time.Time
	if p == nil {
		return effects, next
	}
	for i := range p.InhibitRules {
		p.InhibitRules[i].apply(subjects, effects)
	}
	if len(p.Schedules) > 0 {
		next = at.UTC().Truncate(time.Minute).Add(time.Minute)
	}
	open := make([]bool, len(p.Schedules))
	for i := range p.Schedules {
		open[i] = p.Schedules[i].contains(at)
	}
	for _, subject := range subjects {
		e := effects[subject.ID]
		p.applySchedules(subject.Labels, open, &e)
		effects[subject.ID] = e
	}
	return effects, next
}

type inhibitionKey struct {
	source, values string
}

func (r *InhibitRule) key(s Subject) inhibitionKey {
	var values []byte
	for _, label := range r.Equal {
		v := s.Labels[label]
		values = binary.AppendUvarint(values, uint64(len(v)))
		values = append(values, v...)
	}
	return inhibitionKey{s.SourceID, string(values)}
}

func (r *InhibitRule) apply(subjects []Subject, effects map[string]Effect) {
	// A dual match can only be inhibited by a source that is not itself a target.
	sourceOnly := make(map[inhibitionKey]bool)
	for _, s := range subjects {
		if r.source.Matches(s.Labels) {
			key := r.key(s)
			sourceOnly[key] = sourceOnly[key] || !r.target.Matches(s.Labels)
		}
	}
	for _, s := range subjects {
		if !r.target.Matches(s.Labels) {
			continue
		}
		if exclusive, found := sourceOnly[r.key(s)]; found && (exclusive || !r.source.Matches(s.Labels)) {
			e := effects[s.ID]
			e.Reasons = append(e.Reasons, "inhibit:"+r.Name)
			effects[s.ID] = e
		}
	}
}
