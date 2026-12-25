package storage

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/incident"
)

func TestGossipIncidentTombstones(t *testing.T) {
	ctx := t.Context()
	s := recordingSQLite(t)
	at := time.Unix(1800000000, 0).UTC()
	g := incident.Group{GroupID: strings.Repeat("a", 64), Rule: "load", Version: "v1", Members: []incident.Member{{
		OccurrenceID: "2d794ee7-799f-5104-8560-734718079f5a", SourceID: "demo", Sequence: 7, ObservedAt: at, Severity: "warning",
	}}}
	active, _ := incident.Advance(nil, &g, at.Add(time.Second), incident.Settings{})
	closed, _ := incident.Advance(&active, nil, at.Add(3*time.Second), incident.Settings{})
	merge := func(version string, heads ...incident.Incident) error {
		data, err := json.Marshal(struct {
			Version   int                 `json:"version"`
			Incidents []incident.Incident `json:"incidents"`
		}{1, heads})
		if err != nil {
			t.Fatal(err)
		}
		return s.ApplyGossipPage(ctx, data, version, at.Add(time.Minute))
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(merge("v1", active))
	s.ConfigureGossipIncidents(true)
	must(merge("v2", active))
	for _, bad := range []func(*incident.Incident){
		func(i *incident.Incident) { i.ID = "invalid" },
		func(i *incident.Incident) { i.Deadline = at },
		func(i *incident.Incident) { i.State = "bogus" },
		func(i *incident.Incident) { i.Members = append(i.Members, i.Members[0]) },
		func(i *incident.Incident) { i.UpdatedAt = i.CreatedAt.Add(-time.Second) },
	} {
		i := active
		bad(&i)
		if err := merge("v1", active, i); !errors.Is(err, errGossipIncident) {
			t.Fatalf("invalid head: %v", err)
		}
	}
	if rows, err := s.Incidents(ctx, "", 0, 10); err != nil || len(rows) != 0 {
		t.Fatalf("unexpected writes: %+v %v", rows, err)
	}
	future, _ := incident.Advance(nil, &incident.Group{
		GroupID: strings.Repeat("b", 64), Rule: g.Rule, Version: g.Version, Members: g.Members,
	}, at.Add(2*time.Minute+time.Nanosecond), incident.Settings{})
	if err := merge("v1", active, future); !errors.Is(err, ErrGossipClockSkew) {
		t.Fatalf("future incident: %v", err)
	}
	if rows, err := s.OpenIncidents(ctx); err != nil || len(rows) != 1 || rows[0].ID != active.ID {
		t.Fatalf("on-time incident did not commit: %+v %v", rows, err)
	}
	active.Members[0].Sequence = 99
	must(merge("v1", active))
	must(merge("v1", closed))
	active.UpdatedAt = at.Add(4 * time.Second)
	must(merge("v1", active))
	stale, _ := incident.Advance(nil, &g, at.Add(5*time.Second), incident.Settings{})
	must(s.SaveDecisions(ctx, []Decision{{Incident: stale}}))
	must(merge("v1", stale))
	if rows, err := s.Incidents(ctx, "", 0, 10); err != nil || len(rows) != 1 || rows[0].Sequence != 2 || rows[0].Incident.State != "resolved" {
		t.Fatalf("stale write: %+v %v", rows, err)
	}
	g.Members[0].ObservedAt = at.Add(6 * time.Second)
	next, _ := incident.Advance(nil, &g, at.Add(7*time.Second), incident.Settings{})
	must(s.SaveDecisions(ctx, []Decision{{Incident: next}}))
	must(merge("v1", closed))
	if rows, err := s.OpenIncidents(ctx); err != nil || len(rows) != 1 || rows[0].ID != next.ID {
		t.Fatalf("new episode: %+v %v", rows, err)
	}
}
