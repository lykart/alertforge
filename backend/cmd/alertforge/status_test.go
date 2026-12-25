package main

import (
	"strings"
	"testing"
	"time"

	am "github.com/prometheus/alertmanager/config"
	"github.com/prometheus/alertmanager/dispatch"
	"github.com/prometheus/common/model"

	"github.com/lykart/alertforge/internal/routing"
	"github.com/lykart/alertforge/internal/suppression"
)

func TestPublicRouteRoundtrip(t *testing.T) {
	p, err := routing.Parse([]byte(`apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
alertmanager_route:
  receiver: default
  group_by: [job]
  routes:
    # private-comment
    - receiver: ops
      group_by: [] # private-comment
      matchers: ['job="storage"']
      active_time_intervals: [weekend]
`))
	if err != nil {
		t.Fatal(err)
	}
	s, err := suppression.Parse([]byte(`apiVersion: alertforge.io/v1alpha1
kind: SuppressionPolicy
time_intervals:
  - name: weekend
    time_intervals: [{weekdays: [saturday,sunday], location: Europe/Paris}]
inhibit_rules:
  - name: maintenance
    source_matchers: [{name: job, op: '=', value: storage}]
    target_matchers: [{name: job, op: '!~', value: 'db.+"x"'}]
    equal: [region]
`))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := statusConfig(p.AlertmanagerRouteYAML(), 90*time.Second, []string{"ops", "default"}, map[string]map[string]string{"default": nil, "ops": {"team": "support"}}, s)
	if err != nil || strings.Contains(doc, "private-comment") {
		t.Fatalf("public document: %v", err)
	}
	cfg, err := am.Load(doc)
	if err != nil {
		t.Fatal(err)
	}
	selected := dispatch.NewRoute(cfg.Route, nil).Match(model.LabelSet{"job": "storage"})
	if len(selected) != 1 || selected[0].RouteOpts.Receiver != "ops" || len(selected[0].RouteOpts.GroupBy) != 0 ||
		time.Duration(cfg.Global.ResolveTimeout) != 90*time.Second || cfg.Receivers[0].Labels["team"] != "support" ||
		len(cfg.InhibitRules) != 1 || cfg.InhibitRules[0].TargetMatchers[0].Value != `db.+"x"` ||
		len(cfg.TimeIntervals) != 1 || cfg.TimeIntervals[0].TimeIntervals[0].Location.String() != "Europe/Paris" {
		t.Fatal("public config changed route selection, grouping, suppression or receiver metadata")
	}
}
