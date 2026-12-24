package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

type activeFixture []storage.ActiveAlert

func (a activeFixture) ActiveAlerts(context.Context, time.Time) ([]storage.ActiveAlert, error) {
	return a, nil
}

func TestActiveAPI(t *testing.T) {
	mux := http.NewServeMux()
	rows := activeFixture{
		{Record: storage.Record{Labels: map[string]string{"alertname": "Lag"}}, Receivers: []string{"db"}},
		{Record: storage.Record{Labels: map[string]string{"alertname": "Error"}}, Receivers: []string{"app"}, SilencedBy: []string{"mute"}},
		{Record: storage.Record{Labels: map[string]string{"alertname": "Down"}}, InhibitedBy: []string{"parent"}},
	}
	registerActive(mux, rows, testSources(t), map[string]map[string]string{"db": {"team": "ops"}, "app": nil})
	for _, path := range []string{"/api/v2/alerts", "/api/v2/alerts/groups", "/api/v2/receivers"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 401 {
			t.Fatalf("unprotected %s", path)
		}
	}
	for _, tc := range []struct {
		path        string
		code, count int
	}{
		{"alerts?active=false", 200, 2},
		{"alerts?silenced=false&inhibited=false", 200, 1},
		{"alerts?filter=alertname!%3DLag&receiver=app", 200, 1},
		{"alerts?receiver=ap", 200, 0},
		{"alerts?filter=unknown%3D%22%22", 200, 3},
		{"alerts?receiver_matchers=team%3Dops", 200, 1},
		{"receivers?receiver_matchers=team%3Dops", 200, 1},
		{"alerts?receiver=%5B", 400, 0},
		{"alerts?filter=%3D", 400, 0},
		{"alerts?active=wrong", 400, 0},
		{"alerts/groups", 200, 0},
		{"alerts/groups?muted=wrong", 400, 0},
		{"alerts/groups?receiver=%5B", 400, 0},
		{"alerts/groups?receiver_matchers=%3D", 400, 0},
	} {
		r := httptest.NewRequest("GET", "/api/v2/"+tc.path, nil)
		r.Header.Set("Authorization", "Bearer east"+strings.Repeat("x", 32))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		var data []json.RawMessage
		if w.Code != tc.code || tc.code == 200 && (json.Unmarshal(w.Body.Bytes(), &data) != nil || data == nil || len(data) != tc.count) {
			t.Errorf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
}

func TestActiveGroups(t *testing.T) {
	mux := http.NewServeMux()
	db := storage.ActiveGroup{ID: "one", Receiver: "db", GroupBy: []string{"service", "missing"}}
	ops := storage.ActiveGroup{ID: "two", Receiver: "ops"}
	other := storage.ActiveGroup{ID: "three", Receiver: "db", GroupBy: db.GroupBy}
	rows := activeFixture{
		{Record: storage.Record{Labels: map[string]string{"service": "api", "instance": "b"}}, Groups: []storage.ActiveGroup{db, ops}, SilencedBy: []string{"s"}},
		{Record: storage.Record{Labels: map[string]string{"service": "api", "instance": "a"}}, Groups: []storage.ActiveGroup{db}},
		{Record: storage.Record{Labels: map[string]string{"service": "api", "instance": "c"}}, Groups: []storage.ActiveGroup{other}, InhibitedBy: []string{"i"}},
		{Record: storage.Record{Labels: map[string]string{"service": "web"}}, Groups: []storage.ActiveGroup{ops}, MutedBy: []string{"night"}},
	}
	registerActive(mux, rows, testSources(t), map[string]map[string]string{"db": {"team": "data"}, "ops": {"team": "infra"}})
	get := func(query string, count int) []*activeGroupView {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/v2/alerts/groups?"+query, nil)
		r.Header.Set("Authorization", "Bearer east"+strings.Repeat("x", 32))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		var got []*activeGroupView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got == nil || len(got) != count {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body.String())
		}
		return got
	}
	all := get("", 3)
	if all[0].Receiver.Name != "ops" || all[0].Labels == nil || len(all[0].Labels) != 0 || all[0].RouteLabels == nil ||
		len(all[0].Alerts) != 2 || len(all[0].Alerts[0].Receivers) != 2 || all[0].Alerts[1].Status.State != "suppressed" {
		t.Fatalf("ops: %+v", all[0])
	}
	if g := all[1]; len(g.Labels) != 1 || g.Labels["service"] != "api" || len(g.Alerts) != 2 || g.Alerts[0].Labels["instance"] != "a" {
		t.Fatalf("db: %+v", g)
	}
	get("receiver=db&receiver_matchers=team%3Dinfra", 0)
	get("receiver=d", 0)
	get("active=false&silenced=false", 1)
	get("silenced=false&muted=false&inhibited=false", 1)
	got := get("filter=instance%3Db&receiver_matchers=team%3Ddata", 1)
	if a := got[0].Alerts[0]; len(a.Receivers) != 1 || a.Receivers[0].Name != "db" || len(a.Status.SilencedBy) != 1 {
		t.Fatalf("filtered alert: %+v", a)
	}
}

func TestActiveGroupsFanoutLimit(t *testing.T) {
	a := storage.ActiveAlert{Record: storage.Record{Labels: map[string]string{"alertname": "Lag"}}}
	a.Record.Occurrence.Annotations = map[string]string{"description": strings.Repeat("x", 1<<20)}
	for i := range maxActiveResponseBytes >> 20 {
		a.Groups = append(a.Groups, storage.ActiveGroup{ID: strconv.Itoa(i), Receiver: "ops"})
	}
	filter := activeFilter{active: true}
	if got, err := filter.groups(t.Context(), activeFixture{a}, nil); !errors.Is(err, storage.ErrRecordingLimit) || got != nil {
		t.Fatalf("got %d groups, error %v", len(got), err)
	}
}

type singleGroupPlanner struct{}

func (singleGroupPlanner) Plan(_ context.Context, _ string, at time.Time, alerts []storage.Entry, _ []storage.Decision, _ []suppression.Silence) (string, time.Time, notification.Batch, error) {
	group := storage.SelectedGroup{Receiver: "ops", Members: make([]string, len(alerts))}
	for i := range alerts {
		group.Members[i] = alerts[i].Record.ID
	}
	data, err := json.Marshal(map[string]map[string]storage.SelectedGroup{"SelectedGroups": {"lag": group}})
	return string(data), time.Time{}, notification.Batch{At: at}, err
}

func TestActiveLargeSnapshot(t *testing.T) {
	const count = 10_001
	ctx := t.Context()
	store, _ := openReader(t, storage.Config{})
	at := time.Now().UTC()
	for start := 0; start < count; start += 1000 {
		batch := make([]storage.Input, min(1000, count-start))
		for i := range batch {
			batch[i] = storage.Input{
				SourceID:    "east",
				Labels:      map[string]string{"alertname": "Lag", "instance": strconv.Itoa(start + i)},
				Observation: alert.Observation{Status: alert.Firing, StartsAt: at, ObservedAt: at, ValidUntil: at.Add(time.Hour)},
			}
		}
		if err := store.Apply(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.ConfigureNotifications(ctx, singleGroupPlanner{}, at); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerActive(mux, store, testSources(t), nil)
	for _, path := range []string{"/api/v2/alerts", "/api/v2/alerts/groups"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer east"+strings.Repeat("x", 32))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		body := w.Body.Bytes()
		if got := bytes.Count(body, []byte(`"fingerprint":`)); w.Code != 200 || !json.Valid(body) || got != count {
			t.Fatalf("%s: status %d, got %d alerts, want %d", path, w.Code, got, count)
		}
	}
}
