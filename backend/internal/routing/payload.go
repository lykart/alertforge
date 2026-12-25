package routing

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/storage"
)

type deliveryPayload struct {
	source       string
	Labels       map[string]string             `json:"labels"`
	Annotations  map[string]string             `json:"annotations"`
	GeneratorURL string                        `json:"generatorURL,omitempty"`
	StartsAt     time.Time                     `json:"startsAt"`
	EndsAt       time.Time                     `json:"endsAt"`
	MemberCount  int                           `json:"memberCount,omitempty"`
	IncidentEnd  time.Time                     `json:"incidentEnd,omitzero"`
	Members      []notification.IncidentMember `json:"members,omitempty"`
}

func deliveryInputs(alerts []storage.Entry, incidents []storage.Decision) map[string]deliveryPayload {
	inputs := make(map[string]deliveryPayload, len(alerts)+len(incidents))
	add := func(id, source string, labels, annotations map[string]string, start time.Time, generatorURL string) {
		p := deliveryPayload{source: source, Labels: map[string]string{}, Annotations: map[string]string{}, StartsAt: start, GeneratorURL: generatorURL}
		if source != "" {
			p.Labels["alertforge_source"] = source
		}
		maps.Copy(p.Labels, labels)
		maps.Copy(p.Annotations, annotations)
		inputs[id] = p
	}
	for _, entry := range alerts {
		r := entry.Record
		add(r.ID, r.SourceID, r.Labels, r.Occurrence.Annotations, r.Occurrence.StartsAt, r.Occurrence.GeneratorURL)
	}
	for _, decision := range incidents {
		i := decision.Incident
		source := ""
		for n, member := range i.Members {
			if n > 0 && member.SourceID != source {
				source = ""
				break
			}
			source = member.SourceID
		}
		add(i.ID, source, i.Labels, nil, i.CreatedAt, "")
		labels := inputs[i.ID].Labels
		labels["alertname"], labels["rule"] = i.Rule, i.Rule
		labels["severity"], labels["incident_id"] = i.Severity, i.ID
	}
	return inputs
}

func preview(s string, limit int) string {
	for i := range s {
		if limit == 0 {
			return s[:i] + "…"
		}
		limit--
	}
	return s
}

func isTelegram(id string) bool { return strings.HasPrefix(id, "telegram/") }

func snapshotMembers(inputs, previous map[string]deliveryPayload, incidents []storage.Decision, groups map[string]*group, targets map[string][]string) {
	selected := make(map[string]bool)
	for _, g := range groups {
		r := g.route
		if r.Target != "incident" {
			continue
		}
		if slices.ContainsFunc(targets[r.Receiver], isTelegram) || slices.ContainsFunc(r.Escalations, func(step Escalation) bool {
			return slices.ContainsFunc(targets[step.Receiver], isTelegram)
		}) {
			for key := range g.current {
				selected[key] = true
			}
		}
	}
	for _, d := range incidents {
		i := d.Incident
		if !selected[i.ID] {
			continue
		}
		p := inputs[i.ID]
		p.MemberCount = len(i.Members)
		// During recovery a member may already have left the active alert set.
		saved := make(map[string]notification.IncidentMember)
		for _, m := range previous[i.ID].Members {
			saved[m.OccurrenceID] = m
		}
		for _, m := range i.Members[:min(10, len(i.Members))] {
			item := saved[m.OccurrenceID]
			item.OccurrenceID, item.AlertName, item.Instance = m.OccurrenceID, preview(m.AlertName, 96), preview(m.Instance, 96)
			if a, ok := inputs[m.OccurrenceID]; ok {
				item.Summary = preview(a.Annotations["summary"], 160)
				item.Description = preview(a.Annotations["description"], 160)
			}
			p.Members = append(p.Members, item)
		}
		inputs[i.ID] = p
	}
}

func encodeGroup(d Decision, r *Route, current, previous map[string]deliveryPayload, closed []Subject, members bool) (json.RawMessage, error) {
	inputs := current
	var end time.Time
	if d.Action == "resolved" {
		inputs, end = previous, d.At
	}
	alerts := make([]deliveryPayload, 0, len(d.Subjects)+len(closed))
	group := map[string]string{}
	for n, subject := range append(d.Subjects[:len(d.Subjects):len(d.Subjects)], closed...) {
		if n == len(d.Subjects) {
			inputs, end = previous, d.At
		}
		p, ok := inputs[subject.ID]
		if !ok {
			return nil, fmt.Errorf("missing delivery payload for subject %q", subject.ID)
		}
		p.EndsAt = end
		if !members {
			p.IncidentEnd = time.Time{}
			p.MemberCount = 0
			p.Members = nil
		}
		alerts = append(alerts, p)
		if n == 0 {
			for _, name := range r.GroupBy {
				if value, ok := p.Labels[name]; ok {
					group[name] = value
				}
			}
			continue
		}
		for name, value := range group {
			if other, ok := p.Labels[name]; !ok || other != value {
				delete(group, name)
			}
		}
	}
	return json.Marshal(struct {
		Alerts      []deliveryPayload `json:"alerts"`
		GroupLabels map[string]string `json:"groupLabels"`
		RouteLabels map[string]string `json:"routeLabels,omitempty"`
	}{alerts, group, r.Labels})
}
