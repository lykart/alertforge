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
	"strings"
	"sync/atomic"
	"time"

	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

type Planner struct {
	cache       *atomic.Pointer[cachedPlan]
	Gossip      bool
	Suppression *suppression.Policy
	Policy      *Policy
	Mode        string
	Receivers   interface {
		Version() string
		Targets() map[string][]string
		SendResolved(string, string) bool
	}
}

type cachedPlan struct {
	raw   string
	state checkpoint
}

// Resolve templates and calendars once per route against the checkpoint policy.
func (p Planner) ActiveRouteLabels(version string, at time.Time) map[string]storage.ActiveRoute {
	if version != p.Policy.Version {
		return nil
	}
	routes := make(map[string]storage.ActiveRoute)
	for i := range p.Policy.Routes {
		r := &p.Policy.Routes[i]
		if len(r.Labels)+len(r.ActiveTimeIntervals)+len(r.MuteTimeIntervals) == 0 {
			continue
		}
		routes[r.Name] = storage.ActiveRoute{
			Labels:  r.Labels,
			MutedBy: p.Suppression.MutedBy(r.ActiveTimeIntervals, r.MuteTimeIntervals, at),
		}
	}
	return routes
}

// Cached snapshots are usable only when the transaction read the exact same checkpoint.
func (p Planner) WithCache() Planner {
	p.cache = new(atomic.Pointer[cachedPlan])
	return p
}

// RoutingCounts describes the last local evaluation, not delivery receipts.
func (p Planner) RoutingCounts() (selected, muted int, available bool) {
	if p.cache != nil {
		if plan := p.cache.Load(); plan != nil {
			return len(plan.state.Receivers), len(plan.state.Muted), true
		}
	}
	return 0, 0, false
}

func (p Planner) Validate() error {
	if err := p.Policy.validateIntervals(p.Suppression); err != nil {
		return err
	}
	if p.Mode != "live" {
		return nil
	}
	if p.Receivers == nil {
		return errors.New("missing live integrations")
	}
	targets := p.Receivers.Targets()
	for _, r := range p.Policy.Routes {
		if ids, ok := targets[r.Receiver]; !ok || (r.node == nil && len(ids) == 0) {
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
	plannerState
	SelectedGroups map[string]storage.SelectedGroup `json:",omitempty"`
	Receivers      map[string][]string              `json:",omitempty"`
}

type plannerState struct {
	IncidentRevisions map[string]incidentRevision   `json:",omitempty"`
	Inhibited         map[string]map[string]Subject `json:",omitempty"`
	AppendCount       int                           `json:",omitempty"`
	FirstOpen         map[string]bool               `json:",omitempty"`
	Unmuted           map[string]string             `json:",omitempty"`
	Muted             map[string][]string           `json:",omitempty"`
	Version, Mode     string
	Destination       string                     `json:",omitempty"`
	Inputs            map[string]deliveryPayload `json:",omitempty"`
	Groups            map[string]groupState
}

type groupState struct {
	Route             string
	GroupBy           []string `json:",omitempty"`
	Current, Sent     map[string]Subject
	Due, Opened, Last time.Time
	Escalated         int
	Refresh           bool `json:",omitempty"`
}

func (p Planner) Plan(ctx context.Context, previous string, at time.Time, alerts []storage.Entry, incidents []storage.Decision, silences []suppression.Silence) (string, time.Time, notification.Batch, error) {
	return p.plan(ctx, previous, at, alerts, incidents, silences, 0)
}

// An empty snapshot requests a full evaluation from storage.
func (p Planner) PlanAdditions(ctx context.Context, previous string, at time.Time, alerts []storage.Entry, total int) (string, time.Time, notification.Batch, error) {
	return p.plan(ctx, previous, at, alerts, nil, nil, total)
}

func (p Planner) plan(ctx context.Context, previous string, at time.Time, alerts []storage.Entry, incidents []storage.Decision, silences []suppression.Silence, total int) (string, time.Time, notification.Batch, error) {
	batch := notification.Batch{At: at}
	if err := p.Validate(); err != nil {
		return "", time.Time{}, batch, err
	}
	var old checkpoint
	var cached *cachedPlan
	if p.cache != nil {
		cached = p.cache.Load()
	}
	if previous != "" {
		if cached != nil && previous == cached.raw {
			old = cached.state
		} else if err := json.Unmarshal([]byte(previous), &old); err != nil {
			return "", time.Time{}, batch, err
		}
	}
	var destination string
	var inputs map[string]deliveryPayload
	if p.Mode == "live" || p.Suppression != nil || len(silences) > 0 {
		inputs = deliveryInputs(alerts, incidents)
	}
	if p.Mode == "live" {
		destination = p.Receivers.Version()
	}
	if old.Version != p.Policy.Version || old.Mode != p.Mode || old.Destination != destination {
		batch.Reset = true
		old.plannerState = plannerState{}
		old.SelectedGroups = nil
	}
	// No inhibition is possible until the first matching source enters State.
	if p.Suppression != nil && !p.Policy.hasIntervals && len(p.Suppression.Schedules) == 0 && len(silences) == 0 && len(incidents) == 0 {
		dependent := false
		for _, input := range inputs {
			if input.Labels["alertforge_source"] != input.source || p.Suppression.CanInhibit(input.Labels) {
				dependent = true
				break
			}
		}
		if !dependent {
			p.Suppression = nil
		}
	}
	effects, due, err := p.effects(ctx, at, inputs, incidents, silences, old)
	batch.SuppressionDue = due
	if err != nil {
		return "", time.Time{}, batch, err
	}
	e := newEngine(p.Policy, at, at, nil)
	e.calendar = p.Suppression
	e.planning = true
	e.shadow = p.Mode == "shadow"
	routes := map[string]*Route{}
	for n := range p.Policy.Routes {
		r := &p.Policy.Routes[n]
		routes[r.Name] = r
	}
	if total > 0 {
		if old.AppendCount == 0 || old.AppendCount+len(alerts) != total || p.Suppression != nil || len(old.Unmuted) != 0 {
			return "", time.Time{}, batch, nil
		}
		for id, state := range old.Groups {
			if len(state.Current) == 0 {
				continue
			}
			route := routes[state.Route]
			if route == nil || route.Target != "alert" {
				return "", time.Time{}, batch, nil
			}
			e.memberships += len(state.Current)
			for key, sub := range state.Current {
				if p.Mode == "live" {
					item, ok := old.Inputs[key]
					if !ok {
						return "", time.Time{}, batch, nil
					}
					inputs[key] = item
				}
				e.membershipBytes += len(sub.Name) + len(sub.SourceID) + len(sub.ID)
			}
			g := &group{id: id, route: route, current: maps.Clone(state.Current), index: -1}
			g.groupBy = state.GroupBy
			e.groups[id] = g
			e.plan(g, at)
		}
	}
	if len(incidents) > 0 {
		e.revisions = make(map[string]incidentRevision, len(incidents))
	}
	for _, d := range incidents {
		if prior, ok := old.IncidentRevisions[d.Incident.ID]; ok {
			e.revisions[d.Incident.ID] = prior
		}
		if err := e.applyIncident(ctx, at, d, nil); err != nil {
			return "", time.Time{}, batch, err
		}
	}
	for i := range alerts {
		row := &alerts[i]
		change := history.Change{Sequence: row.Sequence, Kind: row.Kind, ObservedAt: row.ObservedAt, Alert: history.View(row.Record)}
		if err := e.applyAlert(ctx, at, change); err != nil {
			return "", time.Time{}, batch, err
		}
	}
	// Delivery suppression must not erase API group membership.
	selected := make(map[string][]string, max(total, len(alerts)))
	groups := make(map[string]storage.SelectedGroup)
	inhibited := map[string]map[string]Subject{}
	for _, g := range e.groups {
		if g.route.Target == "alert" {
			keys := g.route.GroupBy
			if g.route.GroupByAll {
				keys = g.groupBy
			}
			// Grouping keys are repeated for each selected group in the checkpoint.
			for _, key := range keys {
				e.membershipBytes += len(key) + 3
			}
			var route string
			if len(g.route.Labels)+len(g.route.ActiveTimeIntervals)+len(g.route.MuteTimeIntervals) != 0 {
				route = g.route.Name
				e.membershipBytes += len(route) + len(`,"Route":""`)
			}
			if e.membershipBytes > 64<<20 {
				return "", time.Time{}, batch, ErrLimit
			}
			groups[g.id] = storage.SelectedGroup{
				Receiver: g.route.Receiver, Route: route, GroupBy: keys, Members: slices.Sorted(maps.Keys(g.current)),
			}
		}
		for id := range g.current {
			selected[id] = append(selected[id], g.route.Receiver)
			if p.Mode == "live" && g.route.node != nil && onlyInhibited(effects[id]) {
				if inhibited[g.id] == nil {
					inhibited[g.id] = make(map[string]Subject)
				}
				inhibited[g.id][id] = g.current[id]
			}
		}
	}
	for id, names := range selected {
		if len(names) > 1 {
			slices.Sort(names)
			selected[id] = slices.Compact(names)
		}
	}
	if len(effects) != 0 {
		e.filterGroups(at, effects)
	}
	// A new replica can first see a period long after its original delivery.
	firstOpen := map[string]bool{}
	if p.Gossip && p.Mode == "live" {
		for id, g := range e.groups {
			if g.route.Target != "alert" {
				continue
			}
			if old.FirstOpen[id] || old.SelectedGroups[id].Receiver == "" {
				firstOpen[id] = true
			}
		}
	}
	// Carry the silence identity across group_wait, including a late peer rejoin.
	unmuted := map[string]string{}
	if p.Gossip && p.Mode == "live" {
		for id := range inputs {
			if len(effects[id].Reasons) != 0 {
				continue
			}
			if token := old.Unmuted[id]; token != "" {
				unmuted[id] = token
			}
			for _, reason := range old.Muted[id] {
				if strings.HasPrefix(reason, "silence:") && reason > unmuted[id] {
					unmuted[id] = reason
				}
			}
		}
	}
	invalidate := map[string]bool{}
	for id, g := range e.groups {
		if !e.shadow && len(g.current) > maxDeliverySubjects {
			return "", time.Time{}, batch, ErrLimit
		}
		if _, ok := old.Groups[id]; !ok && p.Mode != "live" {
			invalidate[g.id] = true
		}
	}
	for id, state := range old.Groups {
		r := routes[state.Route]
		if r == nil || state.Escalated < 0 || state.Escalated > len(r.Escalations) || state.Due.IsZero() {
			return "", time.Time{}, batch, errors.New("invalid routing checkpoint")
		}
		g := e.groups[id]
		if r.muted(p.Suppression, at) {
			if p.Mode == "live" {
				batch.Invalidate = append(batch.Invalidate, id)
			} else {
				invalidate[id] = true
			}
		}
		for key, sub := range state.Current {
			if g != nil && r.sameMember(g.current[key], sub) {
				continue
			}
			if p.Mode != "live" {
				invalidate[id] = true
				break
			}
			if batch.Prune == nil {
				batch.Prune = make(map[string]map[string]bool)
			}
			if batch.Prune[id] == nil {
				batch.Prune[id] = make(map[string]bool)
			}
			batch.Prune[id][key] = true
		}
		removed := false
		if len(effects) != 0 {
			for key := range state.Sent {
				if len(effects[key].Reasons) == 0 {
					continue
				}
				if !removed {
					state.Sent = maps.Clone(state.Sent)
				}
				delete(state.Sent, key)
				removed = true
				invalidate[id] = true
			}
		}
		if g == nil {
			if state.Opened.IsZero() || len(state.Sent) == 0 {
				continue
			}
			g = &group{id: id, route: r, groupBy: state.GroupBy, current: map[string]Subject{}, index: -1}
			e.groups[id] = g
		}
		if len(g.current) == 0 && len(old.Inhibited[id]) > 0 {
			inhibited[id] = old.Inhibited[id]
		}
		if len(state.Current) == 0 && len(g.current) > 0 {
			invalidate[id] = true
		}
		g.sent, g.opened, g.last, g.due, g.escalated = state.Sent, state.Opened, state.Last, state.Due, state.Escalated
		g.refresh = removed || state.Refresh
		g.changed = g.refresh || !maps.EqualFunc(g.current, g.sent, r.sameMember)
		e.plan(g, at)
	}
	// A delayed tick coalesces missed repeats rather than replaying a backlog.
	for e.queue.Len() > 0 && !e.queue[0].due.After(at) {
		if !e.shadow && e.evidence > 0 && e.evidence+max(len(e.queue[0].current), len(e.queue[0].sent)) > maxDeliverySubjects {
			break
		}
		if err := ctx.Err(); err != nil {
			return "", time.Time{}, batch, err
		}
		g := heap.Pop(&e.queue).(*group)
		g.due = at
		// Alertmanager rechecks inhibited siblings at the closing group flush.
		if len(g.current) == 0 && len(inhibited[g.id]) > 0 {
			g.sent = maps.Clone(g.sent)
			for key, sub := range inhibited[g.id] {
				if _, active := inputs[key]; !active && len(effects[key].Reasons) == 0 {
					g.sent[key] = sub
				}
			}
		}
		if err := e.fire(g); err != nil {
			return "", time.Time{}, batch, err
		}
	}
	if p.Mode == "live" && len(incidents) > 0 {
		snapshotMembers(inputs, old.Inputs, incidents, e.groups, p.Receivers.Targets())
	}
	jobBytes := 0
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
		job.Subjects = make([]notification.Subject, 0, len(d.Subjects))
		for _, sub := range d.Subjects {
			job.Subjects = append(job.Subjects, notification.Subject(sub))
			if d.Action == "open" && unmuted[sub.ID] > job.UnmutedBy {
				job.UnmutedBy = unmuted[sub.ID]
			}
		}
		ids := []string{""}
		route := routes[d.Route]
		if p.Mode == "live" {
			ids = p.Receivers.Targets()[d.Receiver]
			if d.Action == "open" && firstOpen[d.GroupID] {
				job.FirstOpen = true
				delete(firstOpen, d.GroupID)
			}
			if g := e.groups[d.GroupID]; p.Gossip && g != nil {
				job.RepeatInterval = g.route.RepeatInterval
			}
			job.Destination = destination
			if route.GroupByAll {
				copy := *route
				copy.GroupBy = old.Groups[d.GroupID].GroupBy
				if g := e.groups[d.GroupID]; g != nil {
					copy.GroupBy = g.groupBy
				}
				route = &copy
			}
		}
		var mixed notification.Job
		var resolved []Subject
		if p.Mode == "live" && d.Action == "update" && route.SendResolved {
			closed := make(map[string]Subject)
			for key, sub := range old.Groups[d.GroupID].Sent {
				if _, active := e.groups[d.GroupID].current[key]; !active && len(effects[key].Reasons) == 0 {
					closed[key] = sub
				}
			}
			if len(closed) > 0 {
				resolved = sortedSubjects(closed)
				if err := e.account(resolved); err != nil {
					return "", time.Time{}, batch, err
				}
				mixed = job
				mixed.Subjects = slices.Clone(job.Subjects)
				for _, sub := range resolved {
					mixed.Subjects = append(mixed.Subjects, notification.Subject(sub))
				}
			}
		}
		type variant struct{ mixed, members bool }
		payloads := map[variant]json.RawMessage{}
		for _, id := range ids {
			job := job
			if p.Mode == "live" && d.Action == "resolved" && !p.Receivers.SendResolved(d.Receiver, id) {
				continue
			}
			if p.Mode == "live" {
				v := variant{
					mixed:   len(resolved) > 0 && p.Receivers.SendResolved(d.Receiver, id),
					members: d.Target == "incident" && isTelegram(id),
				}
				var closed []Subject
				if v.mixed {
					job, closed = mixed, resolved
				}
				if payloads[v] == nil {
					raw, err := encodeGroup(d, route, inputs, old.Inputs, closed, v.members)
					if err != nil {
						return "", time.Time{}, batch, err
					}
					payloads[v] = raw
				}
				job.Payload = payloads[v]
			}
			job.ID, job.Integration = "", id
			data, err := json.Marshal(job)
			if err != nil {
				return "", time.Time{}, batch, err
			}
			jobBytes += len(data)
			if jobBytes > 64<<20 || len(batch.Jobs) >= 10000 {
				return "", time.Time{}, batch, storage.ErrNotificationLimit
			}
			job.ID = fmt.Sprintf("%x", sha256.Sum256(data))
			if p.Mode == "live" && route.SendResolved && p.Receivers.SendResolved(d.Receiver, id) && d.Action != "resolved" {
				prior := old.Groups[d.GroupID]
				first := d.Action == "open" || d.Action == "escalate" && d.Receiver != route.Receiver &&
					!slices.ContainsFunc(route.Escalations[:prior.Escalated], func(step Escalation) bool { return step.Receiver == d.Receiver })
				for _, sub := range d.Subjects {
					if _, planned := prior.Sent[sub.ID]; first || !planned {
						job.NewSubjects = append(job.NewSubjects, sub.ID)
					}
				}
			}
			batch.Jobs = append(batch.Jobs, job)
		}
	}
	if p.Mode != "live" {
		batch.Invalidate = slices.Sorted(maps.Keys(invalidate))
	} else {
		slices.Sort(batch.Invalidate)
		for id, state := range old.Groups {
			g := e.groups[id]
			if len(state.Sent) == 0 || g != nil && maps.EqualFunc(state.Sent, g.sent, g.route.sameMember) {
				continue
			}
			if batch.Retain == nil {
				batch.Retain = make(map[string]map[string]bool)
			}
			keep := make(map[string]bool)
			if g != nil {
				for key := range g.sent {
					keep[key] = true
				}
			}
			batch.Retain[id] = keep
		}
	}
	next := checkpoint{
		plannerState:   plannerState{Version: p.Policy.Version, Mode: p.Mode, Destination: destination, Groups: map[string]groupState{}},
		SelectedGroups: groups, Receivers: selected,
	}
	if p.Mode == "live" {
		next.Inputs = map[string]deliveryPayload{}
	}
	if p.Suppression == nil && len(incidents) == 0 && len(silences) == 0 {
		next.AppendCount = max(total, len(alerts))
	}
	next.Unmuted = unmuted
	next.IncidentRevisions = e.revisions
	next.FirstOpen = firstOpen
	next.Inhibited = inhibited
	for id, members := range inhibited {
		if g := e.groups[id]; g == nil || len(g.sent) == 0 {
			delete(inhibited, id)
			continue
		}
		for key := range members {
			item, ok := inputs[key]
			if !ok {
				item = old.Inputs[key]
			}
			next.Inputs[key] = item
		}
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
			if next.AppendCount > 0 || g.route.Target == "incident" {
				for key := range g.current {
					if next.AppendCount > 0 || inputs[key].MemberCount > 0 {
						next.Inputs[key] = inputs[key]
					}
				}
			}
			for key := range g.sent {
				item, ok := inputs[key]
				if !ok {
					item = old.Inputs[key]
					// The group interval may delay the resolution beyond the incident's lifetime.
					if g.route.Target == "incident" && item.IncidentEnd.IsZero() {
						item.IncidentEnd = at
					}
				}
				next.Inputs[key] = item
			}
		}
		next.Groups[id] = groupState{g.route.Name, g.groupBy, g.current, g.sent, g.due, g.opened, g.last, g.escalated, g.refresh}
		if due.IsZero() || g.due.Before(due) {
			due = g.due
		}
	}
	raw, err := json.Marshal(next)
	snapshot := string(raw)
	if p.cache != nil && err == nil && len(snapshot) <= 128<<20 {
		p.cache.Store(&cachedPlan{raw: snapshot, state: next})
	}
	return snapshot, due, batch, err
}
