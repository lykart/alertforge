package routing

import (
	"container/heap"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

func (p Planner) SuppressionPolicy() *suppression.Policy { return p.Suppression }

func onlyInhibited(effect suppression.Effect) bool {
	for _, reason := range effect.Reasons {
		if !strings.HasPrefix(reason, "inhibit:") {
			return false
		}
	}
	return len(effect.Reasons) > 0
}

func (p Planner) effects(ctx context.Context, at time.Time, inputs map[string]deliveryPayload, incidents []storage.Decision, silences []suppression.Silence, old checkpoint) (map[string]suppression.Effect, time.Time, error) {
	var next time.Time
	effects := map[string]suppression.Effect{}
	if p.Suppression == nil && len(silences) == 0 {
		return effects, next, nil
	}
	ineligible := map[string]bool{}
	for _, d := range incidents {
		i := d.Incident
		if i.State != "active" && i.State != "recovering" {
			ineligible[i.ID] = true
		}
	}
	subjects := make([]suppression.Subject, 0, len(inputs))
	for _, id := range slices.Sorted(maps.Keys(inputs)) {
		if ineligible[id] {
			continue
		}
		labels := inputs[id].Labels
		source := inputs[id].source
		if labels["alertforge_source"] != source {
			labels = maps.Clone(labels)
			labels["alertforge_source"] = source
		}
		subjects = append(subjects, suppression.Subject{ID: id, SourceID: source, Labels: labels})
	}
	var resolved []suppression.Subject
	seen := map[string]bool{}
	for _, pending := range old.Inhibited {
		for id, sub := range pending {
			if _, active := inputs[id]; active || seen[id] {
				continue
			}
			seen[id] = true
			resolved = append(resolved, suppression.Subject{ID: id, SourceID: sub.SourceID, Labels: old.Inputs[id].Labels})
		}
	}
	effects, next = p.Suppression.EvaluateWithResolved(at, subjects, resolved)
	subjects = append(subjects, resolved...)
	remaining := 128 << 20
	for _, s := range silences {
		if err := ctx.Err(); err != nil {
			return nil, time.Time{}, err
		}
		edge := s.EndsAt
		switch s.State(at) {
		case "expired":
			continue
		case "pending":
			edge = s.StartsAt
		case "active":
			match, err := s.Compile()
			if err != nil {
				return nil, time.Time{}, err
			}
			reason := "silence:" + s.ID
			for _, sub := range subjects {
				if match.Matches(sub.Labels) {
					remaining -= len(reason) + 3
					if remaining < 0 {
						return nil, time.Time{}, storage.ErrRecordingLimit
					}
					e := effects[sub.ID]
					e.Reasons = append(e.Reasons, reason)
					effects[sub.ID] = e
				}
			}
		}
		if next.IsZero() || edge.Before(next) {
			next = edge
		}
	}
	return effects, next, nil
}

// Filter after route selection so muting an incident cannot expose its members.
func (e *engine) filterGroups(at time.Time, effects map[string]suppression.Effect) {
	for id, g := range e.groups {
		var repeat time.Duration
		for key := range g.current {
			effect := effects[key]
			if len(effect.Reasons) > 0 {
				delete(g.current, key)
				continue
			}
			if effect.Repeat > 0 && (repeat == 0 || effect.Repeat < repeat) {
				repeat = effect.Repeat
			}
		}
		if len(g.current) == 0 {
			heap.Remove(&e.queue, g.index)
			delete(e.groups, id)
		} else if repeat > 0 {
			r := *g.route
			r.RepeatInterval = max(repeat, r.GroupInterval)
			g.route = &r
			e.plan(g, at)
		}
	}
}
