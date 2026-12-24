package httpapi

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/routing"
	"github.com/lykart/alertforge/internal/storage"
)

func TestNotificationPages(t *testing.T) {
	s, h := openReader(t, storage.Config{})
	readRequest(t, readHandler(s, nil, "test"), "notifications", 404)
	readRequest(t, readHandler(s, testSources(t), "test"), "notifications", 401)
	for _, bad := range []string{"?status=unknown", "?after=0", "?limit=21", "?cursor=x", "?state=active", "?source=x"} {
		readRequest(t, h, "notifications"+bad, 400)
	}
	p, err := routing.Parse([]byte(`apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
- {name: ops, target: incident, receiver: team, match: 'true', group_wait: 0s, group_interval: 1s}
`))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1000, 0).UTC()
	if err := s.ConfigureNotifications(t.Context(), routing.Planner{Policy: p, Mode: "shadow"}, at); err != nil {
		t.Fatal(err)
	}
	i := incident.Incident{ID: "i", State: "active", UpdatedAt: at}
	for _, state := range []string{"active", "resolved"} {
		i.State = state
		i.UpdatedAt = i.UpdatedAt.Add(time.Second)
		if err := s.SaveDecisions(t.Context(), []storage.Decision{{Incident: i}}); err != nil {
			t.Fatal(err)
		}
	}
	var page struct {
		Data []notification.Job
		Next int64
	}
	if err := json.Unmarshal(readRequest(t, h, "notifications?status=shadow&limit=1", 200), &page); err != nil || len(page.Data) != 1 || page.Next != 2 || page.Data[0].Action != "resolved" {
		t.Fatalf("first: %+v %v", page, err)
	}
	if err := json.Unmarshal(readRequest(t, h, "notifications?after=2", 200), &page); err != nil || len(page.Data) != 1 || page.Data[0].Action != "open" || page.Data[0].History == nil {
		t.Fatalf("second: %+v %v", page, err)
	}
	if _, ok, err := s.Claim(t.Context(), at.Add(time.Hour), time.Second); ok || err != nil {
		t.Fatalf("shadow claim: %v %v", ok, err)
	}
}

func TestIncidentPages(t *testing.T) {
	s, h := openReader(t, storage.Config{})
	readRequest(t, readHandler(s, nil, "test"), "incidents", 404)
	readRequest(t, readHandler(s, testSources(t), "test"), "incidents", 401)
	if string(readRequest(t, h, "incidents", 200)) != "{\"notificationMode\":\"disabled\",\"data\":[]}\n" {
		t.Fatal("empty page")
	}
	for _, bad := range []string{"?after=0", "?state=unknown", "?state=active&state=pending", "?limit=21", "?cursor=x", "/bad"} {
		readRequest(t, h, "incidents"+bad, 400)
	}
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	group := incident.Group{GroupID: "demo", Version: "v1", Rule: "demo", Members: []incident.Member{{OccurrenceID: "a", Sequence: 9}}}
	first, _ := incident.Advance(nil, &group, start, incident.Settings{})
	last, _ := incident.Advance(&first, nil, start.Add(time.Minute), incident.Settings{})
	other, _ := incident.Advance(nil, &group, start.Add(2*time.Minute), incident.Settings{})
	path := "incidents/" + first.ID
	readRequest(t, h, path, 404)
	readRequest(t, h, path+"?state=active", 400)
	if err := s.SaveDecisions(t.Context(), []storage.Decision{{Incident: first, Reason: "opened"}, {Incident: last, Reason: "closed"}, {Incident: other, Reason: "new"}}); err != nil {
		t.Fatal(err)
	}
	page := func(path, reason string) int64 {
		t.Helper()
		var result struct {
			Data []storage.Decision
			Next int64
		}
		if err := json.Unmarshal(readRequest(t, h, path, 200), &result); err != nil || len(result.Data) != 1 || result.Data[0].Reason != reason {
			t.Fatalf("%s: %+v %v", path, result, err)
		}
		return result.Next
	}
	next := page("incidents?limit=1", "new")
	page("incidents?after="+strconv.FormatInt(next, 10), "closed")
	page("incidents?state=active", "new")
	next = page(path+"?limit=1", "closed")
	page(path+"?after="+strconv.FormatInt(next, 10), "opened")
}
