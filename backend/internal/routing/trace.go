package routing

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/replay"
	"github.com/lykart/alertforge/internal/storage"
)

type Reader interface {
	replay.Reader
	RoutingDecisions(context.Context, time.Time, time.Time) ([]storage.Decision, []storage.Decision, error)
}

var ErrRead = errors.New("routing recording unavailable")

func Run(ctx context.Context, s Reader, p *Policy, filter storage.Filter, now time.Time) (Trace, error) {
	recording, err := replay.Run(ctx, s, filter, now)
	if err != nil {
		return Trace{}, readError(err)
	}
	initial, changes, err := s.RoutingDecisions(ctx, filter.From, filter.To)
	if err != nil {
		return Trace{}, readError(err)
	}
	return simulate(ctx, p, recording, append(initial, changes...))
}

func readError(err error) error {
	if errors.Is(err, storage.ErrRecordingLimit) {
		return ErrLimit
	}
	return ErrRead
}

type binding struct{ route, id string }
type engine struct {
	schedule
	policy   *Policy
	bindings map[binding]*group
	alerts   map[string]history.Change
	coverage map[string]int
	members  map[string][]string
}

func newEngine(p *Policy, from, to time.Time, warnings []string) *engine {
	return &engine{
		schedule: schedule{trace: Trace{From: from, To: to, Version: p.Version, Warnings: append([]string{}, warnings...), Decisions: []Decision{}}, groups: map[string]*group{}},
		policy:   p, bindings: map[binding]*group{}, alerts: map[string]history.Change{}, coverage: map[string]int{}, members: map[string][]string{},
	}
}

func simulate(ctx context.Context, p *Policy, recording replay.Result, incidents []storage.Decision) (Trace, error) {
	from, to := recording.From, recording.To
	e := newEngine(p, from, to, recording.Warnings)
	alerts := append(slices.Clip(recording.Initial), recording.Changes...)
	// At a shared instant, apply incident coverage and alert changes before deadlines.
	for len(alerts) > 0 || len(incidents) > 0 || len(e.queue) > 0 {
		if err := ctx.Err(); err != nil {
			return Trace{}, err
		}
		at := to
		if len(alerts) > 0 && alerts[0].ObservedAt.Before(at) {
			at = alerts[0].ObservedAt
		}
		if len(incidents) > 0 && incidents[0].Incident.UpdatedAt.Before(at) {
			at = incidents[0].Incident.UpdatedAt
		}
		if at.Before(from) {
			at = from
		}
		if len(e.queue) > 0 && e.queue[0].due.Before(at) {
			if err := e.fire(heap.Pop(&e.queue).(*group)); err != nil {
				return Trace{}, err
			}
			continue
		}
		if !at.Before(to) {
			break
		}
		affected := map[string]bool{}
		for len(incidents) > 0 && !incidents[0].Incident.UpdatedAt.After(at) {
			if err := e.applyIncident(ctx, at, incidents[0], affected); err != nil {
				return Trace{}, err
			}
			incidents = incidents[1:]
		}
		for len(alerts) > 0 && !alerts[0].ObservedAt.After(at) {
			c := alerts[0]
			alerts = alerts[1:]
			delete(affected, c.Alert.ID)
			if c.Alert.Status == alert.Firing {
				e.alerts[c.Alert.ID] = c
			} else {
				delete(e.alerts, c.Alert.ID)
			}
			if err := e.applyAlert(ctx, at, c); err != nil {
				return Trace{}, err
			}
		}
		for _, id := range slices.Sorted(maps.Keys(affected)) {
			if c, ok := e.alerts[id]; ok && affected[id] != (e.coverage[id] > 0) {
				if err := e.applyAlert(ctx, at, c); err != nil {
					return Trace{}, err
				}
			}
		}
	}
	return e.trace, nil
}

func (e *engine) applyAlert(ctx context.Context, at time.Time, c history.Change) error {
	a := c.Alert
	sub := Subject{ID: a.ID, Name: a.Labels["alertname"], SourceID: a.SourceID, Sequence: c.Sequence}
	_, err := e.route(ctx, at, "alert", sub, c, a.Status == alert.Firing)
	return err
}

func (e *engine) applyIncident(ctx context.Context, at time.Time, d storage.Decision, affected map[string]bool) error {
	i := d.Incident
	labels := maps.Clone(i.Labels)
	if labels == nil {
		labels = map[string]string{}
	}
	labels["severity"], labels["rule"] = i.Severity, i.Rule
	source := ""
	for n, m := range i.Members {
		if n == 0 {
			source = m.SourceID
		} else if source != m.SourceID {
			source = ""
			break
		}
	}
	sub := Subject{ID: i.ID, Name: i.Rule, SourceID: source, Sequence: d.Sequence}
	c := history.Change{Kind: "incident", Sequence: d.Sequence, ObservedAt: i.UpdatedAt, Alert: history.Alert{ID: i.ID, SourceID: source, Labels: labels, Annotations: map[string]string{}, Status: alert.Status(i.State)}}
	selected, err := e.route(ctx, at, "incident", sub, c, i.State == "active" || i.State == "recovering")
	if err != nil {
		return err
	}
	mark := func(id string, delta int) {
		if _, ok := affected[id]; affected != nil && !ok {
			affected[id] = e.coverage[id] > 0
		}
		e.coverage[id] += delta
	}
	for _, id := range e.members[i.ID] {
		mark(id, -1)
	}
	delete(e.members, i.ID)
	if selected {
		for _, m := range i.Members {
			mark(m.OccurrenceID, 1)
			e.members[i.ID] = append(e.members[i.ID], m.OccurrenceID)
		}
	}
	return nil
}

func (e *engine) route(ctx context.Context, at time.Time, target string, sub Subject, c history.Change, eligible bool) (bool, error) {
	stopped, selected := false, false
	for i := range e.policy.Routes {
		r := &e.policy.Routes[i]
		if r.Target != target {
			continue
		}
		key := binding{r.Name, sub.ID}
		old := e.bindings[key]
		d := Decision{At: at, Route: r.Name, Target: target, Receiver: r.Receiver, Action: "suppressed"}
		covered := target == "alert" && e.coverage[sub.ID] > 0
		switch {
		case !eligible:
			d.Reason = "State is " + string(c.Alert.Status)
		case stopped:
			d.Reason = "Earlier match stopped traversal"
		case covered && !r.Bypass:
			d.Reason = "Covered by a routed incident"
		default:
			match, err := r.matches(ctx, c)
			if err != nil {
				return false, fmt.Errorf("route %s at sequence %d: %w", r.Name, c.Sequence, err)
			}
			if !match {
				d.Reason = "Predicate did not match"
				break
			}
			d.Action, d.Reason = "selected", "Predicate matched"
			if covered {
				d.Reason = "Matched with incident bypass"
			}
			selected, stopped = true, !r.Continue
			d.GroupID = groupKey(e.policy.Version, r, sub, c.Alert.Labels)
		}
		if old != nil && old.id != d.GroupID {
			delete(e.bindings, key)
			delete(old.current, sub.ID)
			old.changed = true
			if d.GroupID == "" {
				d.GroupID = old.id
			}
			if len(old.current) == 0 && old.opened.IsZero() {
				heap.Remove(&e.queue, old.index)
				delete(e.groups, old.id)
				d.Reason += "; group cancelled before opening"
			} else {
				e.plan(old, at)
				d.DueAt = old.due
			}
		}
		if d.Action == "selected" {
			g := e.groups[d.GroupID]
			if g == nil {
				g = &group{id: d.GroupID, route: r, index: -1, current: map[string]Subject{}}
				e.groups[g.id] = g
			}
			if e.planning {
				e.memberships++
				e.membershipBytes += len(sub.Name) + len(sub.SourceID) + len(sub.ID)
				if e.memberships > maxPlanMemberships || e.membershipBytes > 64<<20 {
					return false, ErrLimit
				}
				g.current[sub.ID] = sub
				if g.index < 0 {
					g.changed = true
					e.plan(g, at)
				}
				continue
			}
			e.bindings[key] = g
			if g.current[sub.ID] != sub {
				g.changed = true
			}
			g.current[sub.ID] = sub
			e.plan(g, at)
			d.DueAt = g.due
		}
		if e.planning {
			continue
		}
		d.Subjects = []Subject{sub}
		if err := e.emit(d); err != nil {
			return false, err
		}
	}
	return selected, nil
}
