package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/template"
	"github.com/prometheus/common/model"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/routing"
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
	registerActive(mux, rows, testSources(t), Adapters{ReceiverLabels: map[string]map[string]string{"db": {"team": "ops"}, "app": nil}})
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
		{"alerts?active=wrong", 200, 2},
		{"alerts?active=false&active=yes", 200, 3},
		{"alerts?receiver=app&receiver=", 200, 3},
		{"receivers?filter=%3D", 200, 2},
		{"alerts/groups", 200, 0},
		{"alerts/groups?muted=wrong", 200, 0},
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
	registerActive(mux, rows, testSources(t), Adapters{ReceiverLabels: map[string]map[string]string{"db": {"team": "data"}, "ops": {"team": "infra"}}})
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

func TestActiveRouteLabels(t *testing.T) {
	p, err := routing.Parse([]byte(`apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
alertmanager_route:
  receiver: ops
  group_by: [service]
  labels:
    region: west
    owner: root
    summary: '{{ .Receiver }}/{{ .GroupLabels.service }}/{{ .CommonAnnotations.note }}/{{ len .Alerts.Firing }}/{{ .CommonLabels.instance }}'
    link: '{{ .ExternalURL }}/{{ routeLabels "owner" }}'
    reason: '{{ .NotificationReason }}'
    cycle: '{{ routeLabels "cycle" }}'
    missing: '{{ routeLabels "undefined" }}'
    custom: '{{ template "custom" . }}'
  routes:
    - receiver: db
      matchers: ['service="api"']
      labels:
        owner: '{{ .CommonLabels.team | toUpper }}'
`))
	if err != nil {
		t.Fatal(err)
	}
	store, _ := openReader(t, storage.Config{})
	at := time.Now().UTC()
	if err := store.ConfigureNotifications(t.Context(), routing.Planner{Policy: p, Mode: "shadow"}.WithCache(), at); err != nil {
		t.Fatal(err)
	}
	tmpl, err := template.FromGlobs(nil)
	if err != nil {
		t.Fatal(err)
	}
	tmpl.ExternalURL = &url.URL{Scheme: "https", Host: "alerts.example"}
	if err := tmpl.Parse(strings.NewReader(`{{ define "custom" }}{{ .Status }}{{ end }}`)); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	current := Adapters{}
	registerActive(mux, store, testSources(t), Adapters{Current: func() Adapters { return current }})
	for i, instance := range []string{"a", "b"} {
		input := storage.Input{
			SourceID:    "east",
			Labels:      map[string]string{"alertname": "Lag", "service": "api", "team": "data", "instance": instance},
			Observation: alert.Observation{Status: alert.Firing, StartsAt: at, ObservedAt: at.Add(time.Duration(i) * time.Second), ValidUntil: at.Add(time.Hour), Annotations: map[string]string{"note": "lag"}},
		}
		if err := store.Apply(t.Context(), []storage.Input{input}); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("GET", "/api/v2/alerts/groups?filter=instance%3Da", nil)
		r.Header.Set("Authorization", "Bearer east"+strings.Repeat("x", 32))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		var groups []activeGroupView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &groups) != nil || len(groups) != 1 || len(groups[0].Alerts) != 1 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		want := model.LabelSet{"region": "west", "owner": "DATA", "summary": "db/api/lag/1/a", "link": "/DATA", "reason": "unknown", "missing": ""}
		if i == 1 {
			want["summary"] = "db/api/lag/2/"
			want["link"] = "https://alerts.example/DATA"
			want["custom"] = "firing"
		}
		if !maps.Equal(groups[0].RouteLabels, want) {
			t.Fatalf("route labels: got %v, want %v", groups[0].RouteLabels, want)
		}
		current.RouteTemplates = tmpl
	}
}

func TestActiveRouteLabelBudget(t *testing.T) {
	const encoded = len(`"x":"\u003c"`)
	for _, budget := range []int{1, encoded - 1, encoded} {
		groups := map[string]*activeRender{
			"db": {group: &activeGroupView{RouteLabels: model.LabelSet{}}, labels: map[string]string{"x": "<"}},
		}
		err := renderActiveLabels(t.Context(), nil, nil, groups, budget)
		var want error
		if budget < encoded {
			want = storage.ErrRecordingLimit
		}
		if !errors.Is(err, want) {
			t.Fatalf("budget %d: %v", budget, err)
		}
	}
}

func TestActiveGroupsFanoutLimit(t *testing.T) {
	a := storage.ActiveAlert{Record: storage.Record{Labels: map[string]string{"alertname": "Lag"}}}
	a.Record.Occurrence.Annotations = map[string]string{"description": strings.Repeat("x", 1<<20)}
	for i := range maxActiveResponseBytes >> 20 {
		a.Groups = append(a.Groups, storage.ActiveGroup{ID: strconv.Itoa(i), Receiver: "ops"})
	}
	filter := activeFilter{active: true}
	if got, err := filter.groups(t.Context(), activeFixture{a}, nil, nil); !errors.Is(err, storage.ErrRecordingLimit) || got != nil {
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
	registerActive(mux, store, testSources(t), Adapters{})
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
