package correlation

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/history"
)

var ErrLimit = errors.New("correlation membership limit exceeded")

type Result struct {
	AsOf     time.Time `json:"asOf"`
	Version  string    `json:"version"`
	Warnings []string  `json:"warnings"`
	Skipped  int       `json:"skipped"`
	Groups   []Group   `json:"groups"`
}

type Group struct {
	ID         string             `json:"id"`
	Rule       string             `json:"rule"`
	SourceID   string             `json:"sourceId,omitempty"`
	Labels     map[string]string  `json:"labels"`
	Isolated   bool               `json:"isolated"`
	Window     string             `json:"window"`
	Count      int                `json:"count"`
	Aggregates map[string]float64 `json:"aggregates"`
	Members    []Member           `json:"members"`
}

type Member struct {
	OccurrenceID string    `json:"occurrenceId"`
	Sequence     int64     `json:"sequence"`
	SourceID     string    `json:"sourceId"`
	AlertName    string    `json:"alertName,omitempty"`
	Instance     string    `json:"instance,omitempty"`
	ObservedAt   time.Time `json:"observedAt"`
}

func groupFor(version string, rule Rule, a history.Alert) (Group, bool) {
	g := Group{Rule: rule.Name, Window: rule.Window.String(), Labels: make(map[string]string, len(rule.GroupBy))}
	if !rule.CrossSource {
		g.SourceID = a.SourceID
	}
	var isolated string
	for _, name := range rule.GroupBy {
		value := a.Labels[name]
		if value == "" {
			if rule.Missing == "skip" {
				return Group{}, false
			}
			isolated = a.ID
			g.Isolated = true
			continue
		}
		g.Labels[name] = value
	}
	// JSON preserves key boundaries and sorts map keys, including unusual labels.
	key, _ := json.Marshal([]any{version, rule.Name, g.SourceID, g.Labels, isolated})
	g.ID = fmt.Sprintf("%x", sha256.Sum256(key))
	return g, true
}

type accumulator struct {
	Group
	distinct map[string]map[string]struct{}
}

func (g *accumulator) add(rule Rule, change history.Change) error {
	a := change.Alert
	for _, agg := range rule.Aggregates {
		raw := a.Labels[agg.Label]
		if agg.Function == "count_distinct" {
			if g.distinct[agg.Name] == nil {
				g.distinct[agg.Name] = map[string]struct{}{}
			}
			if raw != "" {
				g.distinct[agg.Name][raw] = struct{}{}
			}
			g.Aggregates[agg.Name] = float64(len(g.distinct[agg.Name]))
			continue
		}
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("%s.%s: expected finite numeric label %q at sequence %d", rule.Name, agg.Name, agg.Label, change.Sequence)
		}
		prev := g.Aggregates[agg.Name]
		if agg.Function == "sum" {
			value += prev
			if math.IsInf(value, 0) {
				return fmt.Errorf("%s.%s: sum overflow", rule.Name, agg.Name)
			}
		} else if g.Count > 0 {
			value = max(prev, value)
		}
		g.Aggregates[agg.Name] = value
	}
	g.Count++
	g.Members = append(g.Members, Member{OccurrenceID: a.ID, Sequence: change.Sequence, SourceID: a.SourceID, AlertName: a.Labels["alertname"], Instance: a.Labels["instance"], ObservedAt: change.ObservedAt.UTC()})
	return nil
}

// Evaluate reduces a bounded journal window to one snapshot per occurrence.
func (p *Policy) Evaluate(ctx context.Context, changes []history.Change, at time.Time) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if len(changes) > 10_000 {
		return Result{}, ErrLimit
	}
	latest := make(map[string]history.Change)
	from := at.Add(-p.MaxWindow)
	for _, c := range changes {
		if c.ObservedAt.Before(from) || !c.ObservedAt.Before(at) {
			continue
		}
		if c.Alert.ID == "" || c.Alert.SourceID == "" || c.Sequence <= 0 {
			return Result{}, errors.New("incomplete correlation identity")
		}
		old, ok := latest[c.Alert.ID]
		if !ok || c.ObservedAt.After(old.ObservedAt) || c.ObservedAt.Equal(old.ObservedAt) && c.Sequence > old.Sequence {
			latest[c.Alert.ID] = c
		}
	}
	var ids []string
	for id, c := range latest {
		switch c.Alert.Status {
		case alert.Firing:
			ids = append(ids, id)
		case alert.Resolved, alert.Expired, alert.Superseded:
		default:
			return Result{}, errors.New("unknown correlation status")
		}
	}
	slices.Sort(ids)
	index := map[string]Rule{}
	for _, r := range p.Rules {
		index[r.Name] = r
	}
	out := Result{AsOf: at.UTC(), Version: p.Version, Warnings: []string{}, Groups: []Group{}}
	groups := map[string]*accumulator{}
	remaining, bytesLeft := 20_000, 16<<20
	for _, id := range ids {
		c := latest[id]
		decisions, err := p.matcher.EvaluateWhere(ctx, c, func(i int) bool {
			return !c.ObservedAt.Before(at.Add(-p.Rules[i].Window))
		})
		if err != nil {
			return Result{}, fmt.Errorf("sequence %d: %w", c.Sequence, err)
		}
		for _, d := range decisions {
			r := index[d.Name]
			group, ok := groupFor(p.Version, r, c.Alert)
			if !ok {
				out.Skipped++
				continue
			}
			g := groups[group.ID]
			if g == nil {
				group.Aggregates = map[string]float64{}
				g = &accumulator{Group: group, distinct: map[string]map[string]struct{}{}}
				groups[group.ID] = g
				for k, v := range group.Labels {
					bytesLeft -= len(k) + len(v)
				}
			}
			remaining--
			bytesLeft -= len(c.Alert.Labels["alertname"]) + len(c.Alert.Labels["instance"])
			if remaining < 0 || bytesLeft < 0 {
				return Result{}, ErrLimit
			}
			if err := g.add(r, c); err != nil {
				return Result{}, err
			}
			if p.Overlap == "first" {
				break
			}
		}
	}
	for _, g := range groups {
		out.Groups = append(out.Groups, g.Group)
	}
	slices.SortFunc(out.Groups, func(a, b Group) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out, nil
}
