package routing

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage"
)

func TestLiveRecovery(t *testing.T) {
	for _, scenario := range []string{"permanent", "unclaimed", "uncertain", "lost ack", "exhausted", "cancel", "recovered"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			p, err := Parse([]byte(routingHeader + `- {name: load, target: alert, receiver: sink, match: 'true', group_wait: 0s, group_interval: 1s, repeat_interval: 1h}
`))
			must(err)
			cfg := storage.Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")}
			at := instant(0)
			open := func() *storage.Store {
				s, err := storage.Open(ctx, cfg)
				must(err)
				must(s.ConfigureNotifications(ctx, Planner{Policy: p, Mode: "live", Receivers: splitTargets{}, Gossip: true}, at))
				return s
			}
			s := open()
			defer func() { must(s.Close()) }()
			a := storage.Input{SourceID: "west", Labels: map[string]string{"alertname": "Lag"}, Observation: alert.Observation{
				Status: alert.Firing, ObservedAt: at, StartsAt: at, ValidUntil: at.Add(time.Hour),
			}}
			must(s.Apply(ctx, []storage.Input{a}))
			var id string
			for i, sec := range []int{0, 1, 3, 7, 15, 31, 63, 127} {
				if scenario == "unclaimed" || scenario == "cancel" && i == 6 {
					break
				}
				at = instant(0).Add(time.Duration(sec) * time.Second)
				if i == 6 {
					must(s.Close())
					s = open()
					if _, ok, err := s.Claim(ctx, at.Add(-1), time.Minute); err != nil || ok {
						t.Fatalf("early recovery: %v %v", ok, err)
					}
				}
				j, ok, err := s.Claim(ctx, at, time.Minute)
				must(err)
				if !ok || j.Integration != "both" || j.Attempts != i+1 || i > 0 && id != j.ID {
					t.Fatalf("attempt %d: %+v", i+1, j)
				}
				id = j.ID
				if current, err := s.Current(ctx, j, at); err != nil || !current {
					t.Fatal("invalid recovery lease", err)
				}
				if i == 0 {
					other, ok, err := s.Claim(ctx, at, time.Minute)
					must(err)
					if !ok || other.Integration != "firing" {
						t.Fatal("other integration blocked")
					}
					must(s.Finish(ctx, other, at, "delivered"))
				}
				if scenario == "lost ack" {
					break
				}
				if scenario == "permanent" {
					must(s.Finish(ctx, j, at, "failed"))
					break
				}
				if scenario == "recovered" && i == 6 {
					must(s.Finish(ctx, j, at, "delivered"))
					break
				}
				j.Uncertain = scenario == "uncertain" && i == 0
				must(s.Finish(ctx, j, at, "retry"))
			}
			at = at.Add(2 * time.Second)
			a.Observation.ObservedAt, a.Observation.EndsAt = at, at
			a.Observation.Status, a.Observation.ValidUntil = alert.Resolved, time.Time{}
			must(s.Apply(ctx, []storage.Input{a}))
			want := scenario == "uncertain" || scenario == "lost ack" || scenario == "recovered"
			j, ok, err := s.Claim(ctx, at.Add(time.Minute), time.Minute)
			must(err)
			if ok != want || ok && j.Action != "resolved" {
				t.Fatalf("want resolution %v, got %+v", want, j)
			}
			if scenario == "exhausted" {
				rows, err := s.Notifications(ctx, "failed", 0, 10)
				must(err)
				if len(rows) != 1 || rows[0].Attempts != 8 || len(rows[0].History) != 16 {
					t.Fatal("recovery budget not enforced")
				}
			}
		})
	}
}
