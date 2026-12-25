package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/rules"
)

type ruleTests struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string
	Cases      []struct {
		Name, Source, Kind  string
		Status              alert.Status
		ObservedAt          time.Time `yaml:"observedAt"`
		Labels, Annotations map[string]string
		Matches, Receivers  []string
	}
}

func verify(ctx context.Context, set *rules.Set, data []byte) (int, error) {
	var tests ruleTests
	if err := yaml.Load(data, &tests, yaml.WithKnownFields(), yaml.WithUniqueKeys()); err != nil {
		return 0, fmt.Errorf("invalid fixtures: %w", err)
	}
	if tests.APIVersion != "alertforge.io/v1alpha1" || tests.Kind != "RuleTests" || len(tests.Cases) < 1 || len(tests.Cases) > 1000 {
		return 0, errors.New("expected alertforge.io/v1alpha1 RuleTests with 1 to 1000 cases")
	}
	seen := map[string]bool{}
	for i, c := range tests.Cases {
		if c.Name == "" || seen[c.Name] {
			return 0, fmt.Errorf("cases[%d].name: expected a unique case name", i)
		}
		seen[c.Name] = true
		if c.Source == "" || c.Kind == "" || c.ObservedAt.IsZero() || len(c.Labels) == 0 {
			return 0, fmt.Errorf("cases[%d]: source, kind, observedAt and labels required", i)
		}
		switch c.Status {
		case alert.Firing, alert.Resolved, alert.Expired, alert.Superseded:
		default:
			return 0, fmt.Errorf("cases[%d].status: unknown status", i)
		}
		if c.Matches == nil && c.Receivers == nil {
			return 0, fmt.Errorf("cases[%d]: specify matches or receivers, including [] for none", i)
		}
		if c.Annotations == nil {
			c.Annotations = map[string]string{}
		}
		decisions, err := set.Evaluate(ctx, history.Change{
			ObservedAt: c.ObservedAt.UTC(), Kind: c.Kind,
			Alert: history.Alert{SourceID: c.Source, Labels: c.Labels, Annotations: c.Annotations, Status: c.Status},
		})
		if err != nil {
			return 0, fmt.Errorf("cases[%d]: %w", i, err)
		}
		var matches, receivers []string
		for _, d := range decisions {
			matches = append(matches, d.Name)
			if d.Receiver != "" {
				receivers = append(receivers, d.Receiver)
			}
		}
		if c.Matches != nil && !slices.Equal(c.Matches, matches) {
			return 0, fmt.Errorf("cases[%d].matches: got %q, want %q", i, matches, c.Matches)
		}
		if c.Receivers != nil && !slices.Equal(c.Receivers, receivers) {
			return 0, fmt.Errorf("cases[%d].receivers: got %q, want %q", i, receivers, c.Receivers)
		}
	}
	return len(tests.Cases), nil
}
