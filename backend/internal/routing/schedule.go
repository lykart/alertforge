package routing

import (
	"cmp"
	"container/heap"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/lykart/alertforge/internal/suppression"
)

var ErrLimit = errors.New("routing trace exceeds decision or evidence limits")

const (
	maxDeliverySubjects = 50_000
	maxPlanMemberships  = 250_000
)

type Trace struct {
	From      time.Time  `json:"from"`
	To        time.Time  `json:"to"`
	Version   string     `json:"version"`
	Warnings  []string   `json:"warnings"`
	Decisions []Decision `json:"decisions"`
}

type Subject struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	SourceID string `json:"sourceId"`
	Sequence int64  `json:"sequence"`
}

// Alert revisions are delivery evidence, not membership changes. Incident
// sequences also track changes to members and severity within one incident.
func (r *Route) sameMember(a, b Subject) bool {
	if r.Target == "alert" {
		a.Sequence = b.Sequence
	}
	return a == b
}

type Decision struct {
	At       time.Time `json:"at"`
	Action   string    `json:"action"`
	Reason   string    `json:"reason"`
	Route    string    `json:"route"`
	Receiver string    `json:"receiver"`
	Target   string    `json:"target"`
	GroupID  string    `json:"groupId,omitempty"`
	DueAt    time.Time `json:"dueAt,omitzero"`
	Subjects []Subject `json:"subjects"`
}

type group struct {
	id                string
	route             *Route
	groupBy           []string
	current, sent     map[string]Subject
	due, opened, last time.Time
	escalated         int
	index             int
	changed           bool
	refresh           bool
}

func (p *Policy) groupKey(r *Route, s Subject, labels map[string]string) string {
	values := []string{p.Version, r.Name}
	if !p.mergeSources {
		values = append(values, s.SourceID)
		if s.SourceID == "" {
			values = append(values, s.ID)
		}
	}
	keys := r.GroupBy
	if r.GroupByAll {
		keys = slices.Sorted(maps.Keys(labels))
	}
	for _, name := range keys {
		value, present := labels[name]
		if r.node != nil {
			if present {
				values = append(values, name, value)
			}
			continue
		}
		if value == "" {
			values = append(values, "", s.ID)
			break
		}
		values = append(values, value)
	}
	data, _ := json.Marshal(values)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

type timers []*group

func (q timers) Len() int { return len(q) }
func (q timers) Less(i, j int) bool {
	a, b := q[i], q[j]
	if a.due.Equal(b.due) {
		return a.id < b.id
	}
	return a.due.Before(b.due)
}
func (q timers) Swap(i, j int) { q[i], q[j] = q[j], q[i]; q[i].index = i; q[j].index = j }
func (q *timers) Push(v any)   { g := v.(*group); g.index = len(*q); *q = append(*q, g) }
func (q *timers) Pop() any {
	n := len(*q) - 1
	g := (*q)[n]
	(*q)[n] = nil
	*q = (*q)[:n]
	g.index = -1
	return g
}

type schedule struct {
	calendar                     *suppression.Policy
	planning                     bool
	shadow                       bool
	memberships, membershipBytes int
	trace                        Trace
	groups                       map[string]*group
	queue                        timers
	evidence, bytes              int
}

func (s *schedule) emit(d Decision) error {
	if s.planning && (d.Action == "selected" || d.Action == "suppressed") {
		return nil
	}
	if err := s.account(d.Subjects); err != nil {
		return err
	}
	s.trace.Decisions = append(s.trace.Decisions, d)
	return nil
}

func (s *schedule) account(subjects []Subject) error {
	s.evidence += len(subjects)
	for _, a := range subjects {
		s.bytes += len(a.Name) + len(a.SourceID) + len(a.ID)
	}
	maxEvidence, maxBytes := maxDeliverySubjects, 8<<20
	if s.shadow {
		maxEvidence, maxBytes = maxPlanMemberships, 32<<20
	}
	if len(s.trace.Decisions) >= 20_000 || s.evidence > maxEvidence || s.bytes > maxBytes {
		return ErrLimit
	}
	return nil
}

func (g *group) nextEscalation() time.Time {
	if g.opened.IsZero() || len(g.current) == 0 || g.escalated >= len(g.route.Escalations) {
		return time.Time{}
	}
	return g.opened.Add(g.route.Escalations[g.escalated].After)
}

func (s *schedule) plan(g *group, now time.Time) {
	if g.opened.IsZero() {
		if g.due.IsZero() {
			g.due = now.Add(g.route.GroupWait)
		}
	} else {
		g.due = g.last.Add(g.route.RepeatInterval)
		if g.changed {
			g.due = g.last.Add(g.route.GroupInterval)
		}
		if t := g.nextEscalation(); !t.IsZero() && t.Before(g.due) {
			g.due = t
		}
		if g.due.Before(now) {
			g.due = now
		}
	}
	if g.index < 0 {
		heap.Push(&s.queue, g)
	} else {
		heap.Fix(&s.queue, g.index)
	}
}

func sortedSubjects(m map[string]Subject) []Subject {
	items := make([]Subject, 0, len(m))
	for _, sub := range m {
		items = append(items, sub)
	}
	slices.SortFunc(items, func(a, b Subject) int { return cmp.Compare(a.ID, b.ID) })
	return items
}

func (s *schedule) fire(g *group) error {
	at, r := g.due, g.route
	d := Decision{At: at, Route: r.Name, Receiver: r.Receiver, Target: r.Target, GroupID: g.id}
	if r.muted(s.calendar, at) {
		d.Action, d.Reason = "suppressed", "Route muted or outside active time intervals"
		if len(g.current) == 0 {
			delete(s.groups, g.id)
			d.Subjects = sortedSubjects(g.sent)
		} else {
			g.due = s.calendar.NextChange(at)
			heap.Push(&s.queue, g)
			d.DueAt = g.due
			if !s.planning {
				d.Subjects = sortedSubjects(g.current)
			}
		}
		return s.emit(d)
	}
	if len(g.current) == 0 {
		delete(s.groups, g.id)
		d.Subjects = sortedSubjects(g.sent)
		d.Action, d.Reason = "resolved", "No subjects remain on this route"
		if !r.SendResolved {
			d.Action, d.Reason = "suppressed", "Resolved notifications disabled"
		}
		if err := s.emit(d); err != nil {
			return err
		}
		notified := map[string]bool{r.Receiver: true}
		for _, step := range r.Escalations[:g.escalated] {
			if notified[step.Receiver] {
				continue
			}
			notified[step.Receiver] = true
			d.Receiver = step.Receiver
			if err := s.emit(d); err != nil {
				return err
			}
		}
		return nil
	}
	if g.changed && !g.refresh && maps.EqualFunc(g.sent, g.current, g.route.sameMember) {
		g.changed = false
	}
	t := g.nextEscalation()
	escalate := !t.IsZero() && !at.Before(t)
	if g.opened.IsZero() || !at.Before(g.last.Add(r.RepeatInterval)) ||
		(g.changed && !at.Before(g.last.Add(r.GroupInterval))) {
		d.Subjects = sortedSubjects(g.current)
		switch {
		case g.opened.IsZero():
			d.Action, d.Reason = "open", "Group wait elapsed"
			g.opened = at
		case g.changed:
			d.Action, d.Reason = "update", "Group changed and group interval elapsed"
		default:
			d.Action, d.Reason = "repeat", "Repeat interval elapsed"
		}
		g.last, g.sent = at, g.current
		if !s.planning {
			g.sent = maps.Clone(g.current)
		}
		g.refresh = false
		g.changed = false
		if err := s.emit(d); err != nil {
			return err
		}
	}
	if escalate {
		if d.Subjects == nil {
			d.Subjects = sortedSubjects(g.current)
		}
		step := r.Escalations[g.escalated]
		g.escalated++
		d.Action, d.Receiver, d.Reason = "escalate", step.Receiver, "Group still open after "+step.After.String()
		if err := s.emit(d); err != nil {
			return err
		}
	}
	s.plan(g, at)
	return nil
}
