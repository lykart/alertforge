package storage

import (
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/companion"
)

func TestCompanionEvidence(t *testing.T) {
	testStorageBackends(t, func(t *testing.T, cfg Config) {
		ctx := t.Context()
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		must(Migrate(ctx, cfg))
		c := companion.Settings{SourceID: "am-local"}
		open := func() *Store {
			s, err := Open(ctx, cfg)
			must(err)
			must(s.ConfigureCompanion(ctx, c.SourceID))
			return s
		}
		s := open()
		defer func() { must(s.Close()) }()
		at := time.Unix(1800000000, 123).UTC()
		tick := func(n int) time.Time { return at.Add(time.Duration(n) * time.Minute) }
		item := companion.Item{Labels: map[string]string{"alertname": "Lag"}, StartsAt: at}
		batch := companion.Batch{Items: []companion.Item{item}, Truncated: 3}
		must(s.ObserveCompanion(ctx, c, batch, false, tick(1)))
		must(s.ObserveCompanion(ctx, c, batch, false, tick(2)))
		fp, err := alert.NewFingerprint(c.SourceID, item.Labels)
		must(err)
		r, err := s.Latest(ctx, fp)
		must(err)
		id := r.ID
		check := func(want alert.Status, kind string, n int) {
			t.Helper()
			got, err := s.Latest(ctx, fp)
			must(err)
			changes, err := s.Timeline(ctx, id, 0, 20)
			must(err)
			if got.ID != id || got.Occurrence.Status != want || len(changes) != n || changes[n-1].Kind != kind {
				t.Fatalf("expected %s %s, got %s %+v", want, kind, got.Occurrence.Status, changes)
			}
		}
		check(alert.Firing, "opened", 1)
		if err := s.ObserveCompanion(ctx, c, batch, true, tick(3)); err == nil {
			t.Fatal("truncated snapshot accepted")
		}
		empty := func(n int) { must(s.ObserveCompanion(ctx, c, companion.Batch{}, true, tick(n))) }
		empty(4)
		empty(5)
		_, err = s.Expire(ctx, tick(60), 10)
		must(err)
		check(alert.Firing, "opened", 1)
		item.StartsAt = at.Truncate(time.Millisecond)
		item.State = "suppressed"
		item.SilencedBy = []string{"maintenance"}
		batch = companion.Batch{Items: []companion.Item{item}}
		must(s.ObserveCompanion(ctx, c, batch, true, tick(61)))
		view, err := s.Suppression(ctx)
		must(err)
		if len(view.Muted[id]) != 1 {
			t.Fatal("missing upstream suppression")
		}
		c.Misses, c.Grace = 2, 2*time.Minute
		empty(62)
		must(s.CompanionFailure(ctx, tick(63)))
		empty(65)
		empty(66)
		check(alert.Firing, "opened", 1)
		must(s.Close())
		s = open()
		empty(67)
		check(alert.Expired, "inferred_end", 2)
		must(s.ObserveCompanion(ctx, c, batch, true, tick(68)))
		check(alert.Firing, "restored", 3)
		item.Resolved, item.EndsAt = true, tick(69)
		batch.Items[0] = item
		must(s.ObserveCompanion(ctx, c, batch, false, tick(70)))
		check(alert.Resolved, "closed", 4)
	})
}
