package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/storage"
)

func TestReloadAudit(t *testing.T) {
	ctx := t.Context()
	path := policyFile(t, `kind: Configuration
server: {listen: ':9093'}
storage: {state: {path: state.db}}
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, storage.Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	r := notificationRuntime{current: &notificationConfig{}, store: store}
	if err := r.reload(ctx, path, cfg, "system:sighup"); err != nil {
		t.Fatal(err)
	}
	current := r.current
	if err := r.reload(ctx, path+".missing", cfg, "basic:operator"); err == nil || current != r.current {
		t.Fatal("accepted invalid reload")
	}
	rows, err := store.Audit(ctx, 0, 10)
	if err != nil || len(rows) != 1 || rows[0].Actor != "system:sighup" || rows[0].Action != "config.reload" {
		t.Fatal("expected only successful signal reload")
	}
}

func policyFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(path, []byte("apiVersion: alertforge.io/v1alpha1\n"+body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPolicyDocuments(t *testing.T) {
	incidents := &config.Incidents{MinMembers: new(1), PolicyFile: policyFile(t, `kind: CorrelationPolicy
rules:
  - name: service
    match: "true"
    group_by: [service]
    window: 10m
  - name: zone
    match: "true"
    group_by: [zone]
    window: 45s
    cross_source: true
    missing: skip
    aggregates: [{name: hosts, function: count_distinct, label: host}]
`)}
	notifications := &config.Notifications{Mode: "shadow", PolicyFile: policyFile(t, `kind: RoutingPolicy
routes:
  - name: urgent.page
    match: "true" # private-note
    target: alert
    receiver: pager
    bypass: true
    continue: true
    escalations: [{after: 10m, receiver: backup}]
`)}
	for _, cfg := range []config.Config{{}, {Incidents: incidents}, {Notifications: notifications}, {Incidents: incidents, Notifications: notifications}} {
		loaded, err := loadNotifications(cfg)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(loaded.adapters.Policies)
		if err != nil || strings.Contains(string(data), "private-note") {
			t.Fatal("invalid or unfiltered policy response")
		}
		var got, want map[string]any
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(`{
		  "correlationOverview":{"overlap":"all","rules":[
		    {"name":"service","match":"true","groupBy":["service"],"window":"10m0s","missing":"isolate","crossSource":false,"aggregates":[]},
		    {"name":"zone","match":"true","groupBy":["zone"],"window":"45s","missing":"skip","crossSource":true,
		     "aggregates":[{"name":"hosts","function":"count_distinct","label":"host"}]}
		  ]},
		  "routingOverview":{"tree":false,"groupBySource":true,"routes":[
		    {"name":"urgent.page","target":"alert","match":"true","receiver":"pager","depth":0,"groupBy":[],
		     "groupWait":"30s","groupInterval":"5m0s","repeatInterval":"4h0m0s","sendResolved":true,"continue":true,"bypass":true,
		     "escalations":[{"after":"10m0s","receiver":"backup"}],"muteTimeIntervals":[],"activeTimeIntervals":[]}
		  ]}
		}`), &want); err != nil {
			t.Fatal(err)
		}
		for key, enabled := range map[string]bool{"correlation": cfg.Incidents != nil, "routing": cfg.Notifications != nil} {
			if doc, ok := got[key].(string); !ok || (doc != "") != enabled {
				t.Fatalf("unexpected %s document", key)
			}
			delete(got, key)
			if !enabled {
				delete(want, key+"Overview")
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("overviews: got %#v, want %#v", got, want)
		}
	}
}

func TestRoutingOverviewInheritance(t *testing.T) {
	n := &config.Notifications{Mode: "shadow", PolicyFile: policyFile(t, `kind: RoutingPolicy
group_by_source: false
alertmanager_route:
  receiver: team
  group_by: ['...']
  group_wait: 0s
  group_interval: 2m
  repeat_interval: 5m
  routes:
    - receiver: pager
      routes:
        - matchers: ['severity="critical"']
          mute_time_intervals: [night]
    - group_by: []
      active_time_intervals: [night]
`), SuppressionFile: policyFile(t, `kind: SuppressionPolicy
time_intervals:
  - name: night
    time_intervals:
      - times: [{start_time: '00:00', end_time: '06:00'}]
`)}
	loaded, err := loadNotifications(config.Config{Notifications: n})
	if err != nil {
		t.Fatal(err)
	}
	o := loaded.adapters.Policies.RoutingOverview
	if o == nil || !o.Tree || o.GroupBySource || len(o.Routes) != 4 {
		t.Fatalf("unexpected tree: %+v", o)
	}
	for i, depth := range []int{0, 1, 2, 1} {
		if o.Routes[i].Depth != depth {
			t.Fatalf("route %d: expected depth %d", i, depth)
		}
	}
	r := o.Routes[2]
	if r.Name != "am.0.0" || r.Receiver != "pager" || !reflect.DeepEqual(r.GroupBy, []string{"..."}) ||
		r.GroupWait != "0s" || r.GroupInterval != "2m0s" || r.RepeatInterval != "6m0s" ||
		!reflect.DeepEqual(r.MuteTimeIntervals, []string{"night"}) || r.Escalations == nil || len(r.Escalations) != 0 {
		t.Fatalf("unexpected inherited route: %+v", r)
	}
	if s := o.Routes[3]; !reflect.DeepEqual(s.GroupBy, []string{}) || !reflect.DeepEqual(s.ActiveTimeIntervals, []string{"night"}) {
		t.Fatalf("unexpected sibling: %+v", s)
	}
}
