package routing

import (
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/lykart/alertforge/internal/storage"
)

type deliveryPayload struct {
	source       string
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	GeneratorURL string            `json:"generatorURL,omitempty"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"`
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

func encodePayload(d Decision, r *Route, current, previous map[string]deliveryPayload) (json.RawMessage, error) {
	return encodeGroup(d, r, current, previous, nil)
}

func encodeGroup(d Decision, r *Route, current, previous map[string]deliveryPayload, closed []Subject) (json.RawMessage, error) {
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
	}{alerts, group})
}
