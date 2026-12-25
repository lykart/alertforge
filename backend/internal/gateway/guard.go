package gateway

import (
	"errors"
	"maps"
	"time"

	"github.com/prometheus/alertmanager/pkg/labels"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/companion"
)

// A synthetic incident may lack the label that silenced its member.
type guard struct {
	silences []labels.Matchers
	blocked  map[alert.Fingerprint]bool
}

func buildGuard(batch companion.Batch, at time.Time) (guard, error) {
	g := guard{blocked: map[alert.Fingerprint]bool{}}
	if batch.Truncated != 0 {
		return g, errors.New("incomplete upstream suppression state")
	}
	for _, item := range batch.Items {
		if item.State == "active" {
			continue
		}
		fp, err := alert.NewFingerprint("upstream", item.Labels)
		if err != nil {
			return g, err
		}
		g.blocked[fp] = true
	}
	for _, s := range batch.Silences {
		if s.Status != "active" && (at.Before(s.StartsAt) || !at.Before(s.EndsAt)) {
			continue
		}
		var ms labels.Matchers
		for _, m := range s.Matchers {
			op := labels.MatchEqual
			switch {
			case m.IsRegex && !m.IsEqual:
				op = labels.MatchNotRegexp
			case m.IsRegex:
				op = labels.MatchRegexp
			case !m.IsEqual:
				op = labels.MatchNotEqual
			}
			matcher, err := labels.NewMatcher(op, m.Name, m.Value)
			if err != nil {
				return g, errors.New("invalid upstream silence")
			}
			ms = append(ms, matcher)
		}
		g.silences = append(g.silences, ms)
	}
	return g, nil
}

func (g guard) blocks(raw map[string]string, source string) bool {
	if len(g.blocked) == 0 && len(g.silences) == 0 {
		return false
	}
	original := maps.Clone(raw)
	maps.DeleteFunc(original, func(_, v string) bool { return v == "" })
	if fp, err := alert.NewFingerprint("upstream", original); err != nil || g.blocked[fp] {
		return true
	}
	for range 2 {
		for _, ms := range g.silences {
			match := true
			for _, m := range ms {
				if !m.Matches(original[m.Name]) {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
		original["alertforge_source"], original["alertforge_origin"] = source, "alertforge"
	}
	return false
}
