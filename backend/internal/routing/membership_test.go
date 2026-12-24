package routing

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/storage"
)

type splitTargets struct{}

func (splitTargets) Version() string { return "v1" }
func (splitTargets) Targets() map[string][]string {
	return map[string][]string{"sink": {"both", "firing"}}
}
func (splitTargets) SendResolved(_, id string) bool { return id == "both" }

func TestPartialResolutionAcrossClaims(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p, err := Parse([]byte(routingHeader + `- {name: load, target: alert, receiver: sink, match: 'true', group_by: [alertname], group_wait: 0s, group_interval: 2s}
`))
	must(err)
	cfg := storage.Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")}
	open := func(at int) *storage.Store {
		s, err := storage.Open(ctx, cfg)
		must(err)
		must(s.ConfigureNotifications(ctx, Planner{Policy: p, Mode: "live", Receivers: splitTargets{}}.WithCache(), instant(at)))
		return s
	}
	s := open(0)
	defer func() { must(s.Close()) }()
	item := func(name string, at int, close bool) storage.Input {
		o := alert.Observation{Status: alert.Firing, ObservedAt: instant(at), StartsAt: instant(0), ValidUntil: instant(60)}
		if close {
			o.ValidUntil = time.Time{}
			o.Status, o.EndsAt = alert.Resolved, instant(at)
		}
		return storage.Input{SourceID: "west", Labels: map[string]string{"alertname": "Lag", "instance": name}, Observation: o}
	}
	claim := func(at int, id, action string, want map[string]bool) notification.Job {
		t.Helper()
		j, ok, err := s.Claim(ctx, instant(at), time.Minute)
		must(err)
		if !ok || j.Integration != id || j.Action != action || len(j.Subjects) != len(want) {
			t.Fatalf("want %s %s %v; got %+v", id, action, want, j)
		}
		var data struct{ Alerts []deliveryPayload }
		must(json.Unmarshal(j.Payload, &data))
		for _, a := range data.Alerts {
			name := a.Labels["instance"]
			if resolved, exists := want[name]; !exists || resolved == a.EndsAt.IsZero() {
				t.Fatalf("unexpected member %s: %s", name, j.Payload)
			}
			delete(want, name)
		}
		if len(want) > 0 {
			t.Fatal("missing members", want)
		}
		return j
	}
	must(s.Apply(ctx, []storage.Input{item("a", 0, false), item("b", 0, false)}))
	old := claim(0, "both", "open", map[string]bool{"a": false, "b": false})
	must(s.Apply(ctx, []storage.Input{item("a", 1, true), item("c", 1, false)}))
	if current, err := s.Current(ctx, old, instant(1)); err != nil || current {
		t.Fatal("stale claim", err)
	}
	must(s.Finish(ctx, old, instant(1), "delivered"))
	must(s.Finish(ctx, claim(1, "firing", "open", map[string]bool{"b": false}), instant(1), "delivered"))
	retry := claim(1, "both", "open", map[string]bool{"b": false})
	retry.RetryAfter = 2 * time.Second
	must(s.Finish(ctx, retry, instant(1), "retry"))
	must(s.Close())
	s = open(2)
	must(s.Finish(ctx, claim(2, "firing", "update", map[string]bool{"b": false, "c": false}), instant(2), "delivered"))
	if _, ok, err := s.Claim(ctx, instant(2), time.Minute); err != nil || ok {
		t.Fatal("update overtook retry", err)
	}
	must(s.Finish(ctx, claim(3, "both", "open", map[string]bool{"b": false}), instant(3), "delivered"))
	must(s.Finish(ctx, claim(3, "both", "update", map[string]bool{"a": true, "b": false, "c": false}), instant(3), "delivered"))
	must(s.Apply(ctx, []storage.Input{item("b", 4, true), item("c", 4, true)}))
	must(s.Finish(ctx, claim(4, "both", "resolved", map[string]bool{"b": true, "c": true}), instant(4), "delivered"))
	if _, ok, err := s.Claim(ctx, instant(4), time.Minute); err != nil || ok {
		t.Fatal("extra delivery", err)
	}
}
