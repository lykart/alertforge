package httpapi

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/storage"
)

func TestIncidentPages(t *testing.T) {
	s, h := openReader(t, storage.Config{})
	readRequest(t, readHandler(s, nil, "test"), "incidents", 404)
	readRequest(t, readHandler(s, testSources(t), "test"), "incidents", 401)
	if string(readRequest(t, h, "incidents", 200)) != "{\"data\":[]}\n" {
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
