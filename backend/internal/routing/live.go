package routing

import (
	"container/heap"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

type Planner struct {
	Suppression *suppression.Policy
	Policy      *Policy
	Mode        string
	Receivers   interface {
		Version() string
		Targets() map[string][]string
		SendResolved(string, string) bool
	}
}

func (p Planner) Validate() error {
	if p.Mode != "live" {
		return nil
	}
	if p.Receivers == nil {
		return errors.New("missing live integrations")
	}
	targets := p.Receivers.Targets()
	for _, r := range p.Policy.Routes {
		if len(targets[r.Receiver]) == 0 {
			return fmt.Errorf("route %s has no configured integration", r.Name)
		}
		for _, step := range r.Escalations {
			if len(targets[step.Receiver]) == 0 {
				return fmt.Errorf("route %s has an escalation without an integration", r.Name)
			}
		}
	}
	return nil
}

type checkpoint struct {
	Muted         map[string][]string `json:",omitempty"`
	Version, Mode string
	Destination   string                     `json:",omitempty"`
	Inputs        map[string]deliveryPayload `json:",omitempty"`
	Groups        map[string]groupState
}

type groupState struct {
	Route             string
	Current, Sent     map[string]Subject
	Due, Opened, Last time.Time
	Escalated         int
	Refresh           bool `json:",omitempty"`
}

func (p Planner) Plan(ctx context.Context, previous string, at time.Time, alerts []storage.Entry, incidents []storage.Decision, silences []suppression.Silence) (string, time.Time, notification.Batch, error) {
	batch := notification.Batch{At: at}
	var old checkpoint
	if previous != "" {
		if err := json.Unmarshal([]byte(previous), &old); err != nil {
			return "", time.Time{}, batch, err
		}
	}
	var destination string
	var inputs map[string]deliveryPayload
	if p.Mode == "live" || p.Suppression != nil || len(silences) > 0 {
		inputs = deliveryInputs(alerts, incidents)
	}
	if p.Mode == "live" {
		if err := p.Validate(); err != nil {
			return "", time.Time{}, batch, err
		}
		destination = p.Receivers.Version()
	}
	if old.Version != p.Policy.Version || old.Mode != p.Mode || old.Destination != destination {
		batch.Reset = true
		old = checkpoint{}
	}
	effects, due, err := p.effects(ctx, at, inputs, incidents, silences)
	batch.SuppressionDue = due
	if err != nil {
		return "", time.Time{}, batch, err
	}
	e := newEngine(p.Policy, at, at, nil)
	e.planning = true
	for _, d := range incidents {
		if err := e.applyIncident(ctx, at, d, nil); err != nil {
			return "", time.Time{}, batch, err
		}
	}
	for _, change := range history.Changes(alerts) {
		if err := e.applyAlert(ctx, at, change); err != nil {
			return "", time.Time{}, batch, err
		}
	}
	e.filterGroups(at, effects)
	routes := map[string]*Route{}
	for n := range p.Policy.Routes {
		r := &p.Policy.Routes[n]
		routes[r.Name] = r
	}
	invalidate := map[string]bool{}
	for id, g := range e.groups {
		if _, ok := old.Groups[id]; !ok {
			invalidate[g.id] = true
		}
	}
	for id, state := range old.Groups {
		r := routes[state.Route]
		if r == nil || state.Escalated < 0 || state.Escalated > len(r.Escalations) || state.Due.IsZero() {
			return "", time.Time{}, batch, errors.New("invalid routing checkpoint")
		}
		g := e.groups[id]
		removed := false
		for key := range state.Sent {
			if len(effects[key].Reasons) > 0 {
				delete(state.Sent, key)
				removed = true
				invalidate[id] = true
			}
		}
		if g == nil {
			if len(state.Current) > 0 {
				invalidate[id] = true
			}
			if state.Opened.IsZero() || len(state.Sent) == 0 {
				continue
			}
			g = &group{id: id, route: r, current: map[string]Subject{}, index: -1}
			e.groups[id] = g
		}
		for key, sub := range state.Current {
			if g.current[key] != sub {
				invalidate[id] = true
				break
			}
		}
		if len(state.Current) == 0 && len(g.current) > 0 {
			invalidate[id] = true
		}
		g.sent, g.opened, g.last, g.due, g.escalated = state.Sent, state.Opened, state.Last, state.Due, state.Escalated
		g.refresh = removed || state.Refresh
		g.changed = g.refresh || !maps.Equal(g.current, g.sent)
		e.plan(g, at)
	}
	// A delayed tick coalesces missed repeats rather than replaying a backlog.
	for e.queue.Len() > 0 && !e.queue[0].due.After(at) {
		if err := ctx.Err(); err != nil {
			return "", time.Time{}, batch, err
		}
		g := heap.Pop(&e.queue).(*group)
		g.due = at
		if err := e.fire(g); err != nil {
			return "", time.Time{}, batch, err
		}
	}
	total := 0
	for _, d := range e.trace.Decisions {
		if d.Action == "resolved" || d.Action == "update" {
			invalidate[d.GroupID] = true
		}
		job := notification.Job{
			Mode: p.Mode, Version: p.Policy.Version, GroupID: d.GroupID, Route: d.Route, Receiver: d.Receiver, Target: d.Target,
			Action: d.Action, Reason: d.Reason, CreatedAt: at, UpdatedAt: at, Status: "shadow", History: []notification.Attempt{},
		}
		if p.Mode == "test" || p.Mode == "live" {
			job.Status = "pending"
			job.DueAt = at
		}
		for _, sub := range d.Subjects {
			job.Subjects = append(job.Subjects, notification.Subject(sub))
		}
		ids := []string{""}
		if p.Mode == "live" {
			ids = p.Receivers.Targets()[d.Receiver]
			job.Destination = destination
			payload, err := encodePayload(d, routes[d.Route], inputs, old.Inputs)
			if err != nil {
				return "", time.Time{}, batch, err
			}
			job.Payload = payload
		}
		for _, id := range ids {
			if p.Mode == "live" && d.Action == "resolved" && !p.Receivers.SendResolved(d.Receiver, id) {
				continue
			}
			job.ID, job.Integration = "", id
			data, err := json.Marshal(job)
			if err != nil {
				return "", time.Time{}, batch, err
			}
			total += len(data)
			if total > 64<<20 || len(batch.Jobs) >= 10000 {
				return "", time.Time{}, batch, storage.ErrNotificationLimit
			}
			job.ID = fmt.Sprintf("%x", sha256.Sum256(data))
			batch.Jobs = append(batch.Jobs, job)
		}
	}
	batch.Invalidate = slices.Sorted(maps.Keys(invalidate))
	next := checkpoint{Version: p.Policy.Version, Mode: p.Mode, Destination: destination, Groups: map[string]groupState{}}
	if p.Mode == "live" {
		next.Inputs = map[string]deliveryPayload{}
	}
	for id, effect := range effects {
		if len(effect.Reasons) > 0 {
			if next.Muted == nil {
				next.Muted = map[string][]string{}
			}
			next.Muted[id] = effect.Reasons
		}
	}
	for id, g := range e.groups {
		if p.Mode == "live" {
			for key := range g.sent {
				item, ok := inputs[key]
				if !ok {
					item = old.Inputs[key]
				}
				next.Inputs[key] = item
			}
		}
		next.Groups[id] = groupState{g.route.Name, g.current, g.sent, g.due, g.opened, g.last, g.escalated, g.refresh}
		if due.IsZero() || g.due.Before(due) {
			due = g.due
		}
	}
	raw, err := json.Marshal(next)
	return string(raw), due, batch, err
}
