package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"syscall/js"
	"time"

	"github.com/google/uuid"
	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/correlation"
	"github.com/lykart/alertforge/internal/httpapi"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/routing"
	"github.com/lykart/alertforge/internal/shadow"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

const groups = `apiVersion: alertforge.io/v1alpha1
kind: CorrelationPolicy
rules:
  - name: by-service
    match: 'status == "firing"'
    group_by: [service, region]
    window: 1h
    aggregates:
      - {name: hosts, function: count_distinct, label: instance}
`

const routes = `apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
  - name: critical
    target: alert
    match: 'labels["severity"] == "critical"'
    receiver: oncall
    bypass: true
    group_by: [service, region]
    group_wait: 0s
    repeat_interval: 4h
  - name: incidents
    target: incident
    match: 'true'
    receiver: operations
    group_by: [service, region]
    group_wait: 30s
    escalations: [{after: 5m, receiver: duty-lead}]
  - name: remaining
    target: alert
    match: 'true'
    receiver: triage
    group_by: [service]
    group_wait: 1m
`

type store struct {
	now       time.Time
	entries   []storage.Entry
	records   []storage.Record
	decisions []storage.Decision
	jobs      []notification.Job
	silences  []suppression.Silence
}

func main() {
	s := &store{now: time.Now().UTC().Truncate(time.Second)}
	p, err := correlation.Parse([]byte(groups))
	check(err)
	r, err := routing.Parse([]byte(routes))
	check(err)
	s.seed(p, r)
	handler := httpapi.DemoHandler(s, httpapi.PolicyDocuments{
		Correlation: groups, Routing: routes,
		CorrelationOverview: httpapi.NewCorrelationOverview(p), RoutingOverview: httpapi.NewRoutingOverview(r),
	})
	js.Global().Set("demoRequest", js.FuncOf(func(_ js.Value, args []js.Value) any {
		req := httptest.NewRequest(args[0].String(), args[1].String(), strings.NewReader(args[2].String()))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-AlertForge-Write", "1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return map[string]any{"status": w.Code, "body": w.Body.String(), "type": w.Header().Get("Content-Type")}
	}))
	select {}
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func (s *store) seed(p *correlation.Policy, r *routing.Policy) {
	ctx := context.Background()
	names := []string{"HighRequestLatency", "QueueBacklog", "HighErrorRate", "ReplicaLag", "SlowQueries", "MemoryPressure", "PodRestarts"}
	add := func(minutes int, service, region string, n, idx int, severity string, duration int) {
		at := s.now.Add(-time.Duration(minutes) * time.Minute)
		source := "prometheus"
		if region == "eu-west" {
			source = "vmalert"
		}
		labels := map[string]string{"alertname": names[n], "region": region, "service": service, "environment": "production", "instance": fmt.Sprintf("%s-%02d", service, idx), "severity": severity}
		fp, err := alert.NewFingerprint(source, labels)
		check(err)
		id := uuid.NewSHA1(uuid.NameSpaceURL, []byte(fmt.Sprintf("demo/%s/%d/%d/%d", service, n, idx, minutes))).String()
		rec := storage.Record{ID: id, SourceID: source, Labels: labels, Occurrence: alert.Occurrence{
			Fingerprint: fp, StartsAt: at, FirstSeenAt: at, LastSeenAt: at, ValidUntil: s.now.Add(24 * time.Hour), Revision: 1, Status: alert.Firing,
			Annotations: map[string]string{"summary": names[n] + " on " + labels["instance"] + " in " + region},
		}}
		s.entries = append(s.entries, storage.Entry{Kind: "opened", ObservedAt: at, Record: rec})
		if duration > 0 {
			end := at.Add(time.Duration(duration) * time.Minute)
			o := &rec.Occurrence
			o.EndsAt, o.LastSeenAt, o.ValidUntil, o.Status, o.Revision = end, end, time.Time{}, alert.Resolved, 2
			s.entries = append(s.entries, storage.Entry{Kind: "closed", ObservedAt: end, Record: rec})
		}
		s.records = append(s.records, rec)
	}
	for h, count := range []int{2, 4, 3, 7, 5, 4, 2, 1, 3, 6, 9, 7, 5, 2, 3, 5, 6, 2, 1, 3, 7, 10, 6} {
		for i := range count {
			add(1430-60*h-4*i, []string{"catalog", "billing", "orders"}[i%3], "eu-west", (i+h)%7, i+1, "warning", 3)
		}
	}
	add(49, "catalog", "eu-west", 3, 1, "warning", 9)
	add(48, "catalog", "eu-west", 4, 2, "critical", 8)
	add(32, "search", "eu-west", 6, 1, "info", 0)
	add(24, "billing", "eu-west", 3, 1, "warning", 0)
	add(21, "checkout", "us-east", 1, 1, "warning", 0)
	add(19, "checkout", "us-east", 0, 2, "critical", 0)
	add(13, "payments", "us-east", 4, 1, "warning", 0)
	add(10, "payments", "us-east", 2, 2, "critical", 0)
	add(7, "payments", "us-east", 0, 3, "critical", 0)
	add(4, "orders", "eu-west", 5, 1, "warning", 0)
	add(2, "orders", "eu-west", 1, 2, "warning", 1)
	slices.SortStableFunc(s.entries, func(a, b storage.Entry) int { return a.ObservedAt.Compare(b.ObservedAt) })
	for i := range s.entries {
		s.entries[i].Sequence = int64(i + 1)
	}
	slices.Reverse(s.records)
	w := shadow.New(p, incident.Settings{Wait: time.Minute, StableFor: time.Minute}, 2)
	for _, m := range []int{47, 46, 39, 38, 18, 17, 9, 8, 6, 1, 0} {
		check(w.Tick(ctx, s, s.now.Add(-time.Duration(m)*time.Minute)))
	}
	// Each demo group has one incident. Keep shared links stable across reloads.
	for i := range s.decisions {
		item := &s.decisions[i].Incident
		item.ID = uuid.NewSHA1(uuid.NameSpaceURL, []byte("demo/"+item.GroupID)).String()
	}
	t, err := routing.Run(ctx, s, r, storage.Filter{From: s.now.Add(-time.Hour), To: s.now}, s.now)
	check(err)
	for _, d := range t.Decisions {
		switch d.Action {
		case "open", "update", "repeat", "escalate", "resolved":
			j := notification.Job{
				ID: uuid.NewString(), Sequence: int64(len(s.jobs) + 1), Mode: "shadow", Status: "shadow",
				CreatedAt: d.At, UpdatedAt: d.At, Route: d.Route, GroupID: d.GroupID, Receiver: d.Receiver,
				Target: d.Target, Action: d.Action, Reason: d.Reason, Version: t.Version,
			}
			for _, sub := range d.Subjects {
				j.Subjects = append(j.Subjects, notification.Subject(sub))
			}
			s.jobs = append(s.jobs, j)
		}
	}
}
