package incident

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Settings struct {
	Wait            time.Duration `json:"wait"`
	StableFor       time.Duration `json:"stableFor"`
	FlapWindow      time.Duration `json:"flapWindow"`
	FlapTransitions int           `json:"flapTransitions"`
}

type Member struct {
	OccurrenceID string    `json:"occurrenceId"`
	Sequence     int64     `json:"sequence"`
	SourceID     string    `json:"sourceId"`
	AlertName    string    `json:"alertName"`
	Instance     string    `json:"instance"`
	Severity     string    `json:"severity"`
	ObservedAt   time.Time `json:"observedAt"`
}

type Group struct {
	GroupID string            `json:"groupId"`
	Rule    string            `json:"rule"`
	Version string            `json:"version"`
	Labels  map[string]string `json:"labels"`
	Members []Member          `json:"members"`
}

type Incident struct {
	ID string `json:"id"`
	Group
	State       string      `json:"state"`
	Severity    string      `json:"severity"`
	Flapping    bool        `json:"flapping"`
	CreatedAt   time.Time   `json:"createdAt"`
	UpdatedAt   time.Time   `json:"updatedAt"`
	Deadline    time.Time   `json:"deadline,omitzero"`
	Transitions []time.Time `json:"transitions,omitempty"`
	Superseded  bool        `json:"superseded,omitempty"`
}

func (g Group) snapshot() Group {
	g.Labels = maps.Clone(g.Labels)
	g.Members = slices.Clone(g.Members)
	for i := range g.Members {
		g.Members[i].ObservedAt = g.Members[i].ObservedAt.UTC()
	}
	slices.SortFunc(g.Members, func(a, b Member) int {
		return cmp.Or(cmp.Compare(a.OccurrenceID, b.OccurrenceID), cmp.Compare(a.Sequence, b.Sequence))
	})
	return g
}

func Severity(members []Member) string {
	level := "unknown"
	for _, m := range members {
		switch strings.ToLower(m.Severity) {
		case "critical":
			return "critical"
		case "warning":
			level = "warning"
		case "info":
			if level == "unknown" {
				level = "info"
			}
		}
	}
	return level
}

func ID(groupID string, createdAt time.Time) string {
	name := "https://github.com/lykart/alertforge/incident/" + groupID + "/" + createdAt.UTC().Format(time.RFC3339Nano)
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(name)).String()
}

func Advance(previous *Incident, group *Group, now time.Time, settings Settings) (Incident, string) {
	now = now.UTC()
	if previous == nil || (previous.State == "resolved" && group != nil) {
		next := Incident{
			ID:    ID(group.GroupID, now),
			Group: group.snapshot(), Severity: Severity(group.Members),
			State: "active", CreatedAt: now, UpdatedAt: now,
		}
		if settings.Wait > 0 {
			next.State = "pending"
			next.Deadline = now.Add(settings.Wait)
		}
		return next, next.State
	}

	next := *previous
	reason := ""
	if group != nil {
		next.Group = group.snapshot()
		if !slices.Equal(next.Members, previous.Members) || !maps.Equal(next.Labels, previous.Labels) {
			next.Severity = Severity(next.Members)
			reason = "members_changed"
		}
	} else {
		next.Group = previous.snapshot()
	}
	if transition := next.advanceState(group != nil, now, settings); transition != "" {
		reason = transition
	}
	next.updateFlapping(previous.State, now, settings)
	if reason == "" && previous.Flapping != next.Flapping {
		reason = "flapping_ended"
	}
	if reason != "" {
		next.UpdatedAt = now
	} else {
		next.Transitions = slices.Clone(previous.Transitions)
	}
	return next, reason
}

func (i *Incident) advanceState(present bool, now time.Time, settings Settings) string {
	switch i.State {
	case "pending":
		if !present {
			i.State, i.Deadline = "resolved", time.Time{}
			return "cancelled"
		}
		if !now.Before(i.Deadline) {
			i.State, i.Deadline = "active", time.Time{}
			return "active"
		}
	case "active":
		if !present {
			if settings.StableFor <= 0 {
				i.State = "resolved"
				return "resolved"
			}
			i.State, i.Deadline = "recovering", now.Add(settings.StableFor)
			return "recovering"
		}
	case "recovering":
		if present {
			i.State, i.Deadline = "active", time.Time{}
			return "rejoined"
		}
		if !now.Before(i.Deadline) {
			i.State, i.Deadline = "resolved", time.Time{}
			return "resolved"
		}
	}
	return ""
}

func (i *Incident) updateFlapping(from string, now time.Time, settings Settings) {
	n := settings.FlapTransitions
	if n <= 0 || settings.FlapWindow <= 0 || i.State == "resolved" {
		i.Transitions, i.Flapping = nil, false
		return
	}
	times := i.Transitions
	if from == "active" && i.State == "recovering" || from == "recovering" && i.State == "active" {
		times = append(slices.Clip(times), now)
	}
	// Only the latest n crossings can affect the rolling threshold.
	times = times[max(0, len(times)-n):]
	cutoff := now.Add(-settings.FlapWindow)
	for len(times) > 0 && !times[0].After(cutoff) {
		times = times[1:]
	}
	i.Flapping = len(times) == n
	if len(times) == 0 {
		times = nil
	}
	i.Transitions = slices.Clone(times)
}
