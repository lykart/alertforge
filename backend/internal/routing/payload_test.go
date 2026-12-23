package routing

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/storage"
)

func TestDeliveryInputs(t *testing.T) {
	a := storage.Record{
		ID: "a", SourceID: "west", Labels: map[string]string{"alertname": "Lag", "alertforge_source": "recorded"},
		Occurrence: alert.Occurrence{StartsAt: instant(1), FirstSeenAt: instant(2), Annotations: map[string]string{"summary": "Queue lag"}},
	}
	i := incident.Incident{
		ID: "i", Severity: "critical", CreatedAt: instant(3), UpdatedAt: instant(4),
		Group: incident.Group{Rule: "load", Labels: map[string]string{"service": "api"},
			Members: []incident.Member{{SourceID: "west"}, {SourceID: "west"}}},
	}
	inputs := deliveryInputs([]storage.Entry{{Record: a}}, []storage.Decision{{Incident: i}})
	a.Labels["alertname"], a.Occurrence.Annotations["summary"] = "changed", "changed"
	p := inputs["a"]
	if p.Labels["alertname"] != "Lag" || p.Labels["alertforge_source"] != "recorded" ||
		p.Annotations["summary"] != "Queue lag" || !p.StartsAt.Equal(instant(1)) {
		t.Fatalf("alert snapshot: %+v", p)
	}
	want := map[string]string{
		"alertname": "load", "rule": "load", "severity": "critical", "incident_id": "i",
		"service": "api", "alertforge_source": "west",
	}
	p = inputs["i"]
	if !maps.Equal(p.Labels, want) || p.Annotations == nil || !p.StartsAt.Equal(instant(3)) || len(i.Labels) != 1 {
		t.Fatalf("incident snapshot: %+v", p)
	}
	i.Members[1].SourceID = "east"
	mixed := deliveryInputs(nil, []storage.Decision{{Incident: i}})
	if _, ok := mixed["i"].Labels["alertforge_source"]; ok {
		t.Fatal("mixed incident attributed to a single source")
	}
}

func TestEncodePayload(t *testing.T) {
	r := &Route{GroupBy: []string{"service", "zone", "missing"}}
	d := Decision{At: instant(9), Action: "open", Subjects: []Subject{{ID: "b"}, {ID: "a"}}}
	inputs := map[string]deliveryPayload{
		"a": {Labels: map[string]string{"service": "api", "zone": "east", "team": "ops"}, StartsAt: instant(1)},
		"b": {Labels: map[string]string{"service": "api", "zone": "west", "team": "ops"}, StartsAt: instant(2), EndsAt: instant(5)},
	}
	for _, action := range []string{"open", "resolved"} {
		d.Action = action
		current, previous := inputs, map[string]deliveryPayload{"a": {}}
		if action == "resolved" {
			current, previous = previous, current
		}
		raw, err := encodePayload(d, r, current, previous)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Alerts      []deliveryPayload `json:"alerts"`
			GroupLabels map[string]string `json:"groupLabels"`
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(got.GroupLabels, map[string]string{"service": "api"}) || len(got.Alerts) != 2 ||
			!got.Alerts[0].StartsAt.Equal(instant(2)) || !got.Alerts[1].StartsAt.Equal(instant(1)) {
			t.Fatalf("%s: %s", action, raw)
		}
		for _, p := range got.Alerts {
			if action == "resolved" && !p.EndsAt.Equal(d.At) || action == "open" && !p.EndsAt.IsZero() {
				t.Fatalf("%s: unexpected end %v", action, p.EndsAt)
			}
		}
		if _, err := encodePayload(d, r, previous, current); err == nil {
			t.Fatalf("%s: accepted missing subject", action)
		}
	}
}
