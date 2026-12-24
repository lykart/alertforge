package storage

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/notification"
)

func testPostgresPair(t *testing.T, check func(*testing.T, [2]*Store)) {
	t.Helper()
	testStorageBackends(t, func(t *testing.T, cfg Config) {
		if cfg.PostgresDSN == "" {
			t.Skip("requires PostgreSQL")
		}
		if err := Migrate(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		var stores [2]*Store
		for i := range stores {
			s, err := Open(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			stores[i] = s
		}
		check(t, stores)
	})
}

func raceStores(stores [2]*Store, run func(int, *Store)) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, s := range stores {
		wg.Go(func() {
			<-start
			run(i, s)
		})
	}
	close(start)
	wg.Wait()
}

func TestHALifecycle(t *testing.T) {
	testPostgresPair(t, func(t *testing.T, stores [2]*Store) {
		ctx := t.Context()
		in := splitInput()
		fp, err := alert.NewFingerprint(in.SourceID, in.Labels)
		if err != nil {
			t.Fatal(err)
		}
		raceStores(stores, func(i int, s *Store) {
			if err := s.Apply(ctx, []Input{in}); err != nil {
				t.Errorf("apply %d: %v", i, err)
			}
		})
		first, err := stores[0].Latest(ctx, fp)
		if err != nil || first.Occurrence.Status != alert.Firing {
			t.Fatalf("opening: %+v %v", first, err)
		}
		var expired [2]int
		raceStores(stores, func(i int, s *Store) {
			n, err := s.Expire(ctx, first.Occurrence.ValidUntil, 1)
			if err != nil {
				t.Errorf("expire %d: %v", i, err)
			}
			expired[i] = n
		})
		if expired[0]+expired[1] != 1 {
			t.Fatalf("expected one expiry, got %v", expired)
		}
		last, err := stores[1].Latest(ctx, fp)
		if err != nil || last.ID != first.ID || last.Occurrence.Status != alert.Expired ||
			last.Occurrence.EndsAt != first.Occurrence.ValidUntil {
			t.Fatalf("expiry: %+v %v", last, err)
		}
		entries, err := stores[0].Timeline(ctx, first.ID, 0, 3)
		if err != nil || len(entries) != 2 || entries[0].Kind != "opened" ||
			entries[1].Kind != "expired" || entries[0].Sequence >= entries[1].Sequence {
			t.Fatalf("timeline: %+v %v", entries, err)
		}
	})
}

func TestHANotificationTakeover(t *testing.T) {
	testPostgresPair(t, func(t *testing.T, stores [2]*Store) {
		ctx := t.Context()
		in := splitInput()
		now := in.Observation.ObservedAt
		const lease = time.Minute
		for _, s := range stores {
			if err := s.ConfigureNotifications(ctx, commitPlanner{}, now); err != nil {
				t.Fatal(err)
			}
		}
		if err := stores[0].Apply(ctx, []Input{in}); err != nil {
			t.Fatal(err)
		}
		var jobs [2]notification.Job
		var claimed [2]bool
		raceStores(stores, func(i int, s *Store) {
			var err error
			jobs[i], claimed[i], err = s.Claim(ctx, now, lease)
			if err != nil {
				t.Errorf("claim %d: %v", i, err)
			}
		})
		if claimed[0] == claimed[1] {
			t.Fatalf("expected one claim, got %v", claimed)
		}
		winner := 0
		if claimed[1] {
			winner = 1
		}
		old, owner, peer := jobs[winner], stores[winner], stores[1-winner]
		if old.Attempts != 1 || !old.DueAt.Equal(now.Add(lease)) {
			t.Fatalf("first lease: %+v", old)
		}
		if _, ok, err := peer.Claim(ctx, old.DueAt.Add(-time.Nanosecond), lease); err != nil || ok {
			t.Fatalf("early takeover: %v %v", ok, err)
		}
		current, ok, err := peer.Claim(ctx, old.DueAt, lease)
		if err != nil || !ok || current.ID != old.ID || current.Attempts != 2 {
			t.Fatalf("takeover: %+v %v", current, err)
		}
		if err := owner.Finish(ctx, old, old.DueAt, "delivered"); err != nil {
			t.Fatal(err)
		}
		if ok, err := peer.Current(ctx, current, old.DueAt); err != nil || !ok {
			t.Fatalf("lease after stale ACK: %v %v", ok, err)
		}
		if err := peer.Finish(ctx, current, old.DueAt, "delivered"); err != nil {
			t.Fatal(err)
		}
		got, err := owner.Notifications(ctx, "delivered", 0, 2)
		if err != nil || len(got) != 1 || got[0].ID != old.ID || len(got[0].History) != 4 ||
			got[0].History[1].Outcome != "lease_expired" || got[0].History[3].Number != 2 ||
			got[0].History[3].Outcome != "delivered" {
			t.Fatalf("delivery: %+v %v", got, err)
		}
	})
}

func TestHASilenceCAS(t *testing.T) {
	testPostgresPair(t, func(t *testing.T, stores [2]*Store) {
		ctx := t.Context()
		at := time.Unix(1800000000, 123).UTC()
		first, err := stores[0].SaveSilence(ctx, silenceInput(at), "alice", at)
		if err != nil {
			t.Fatal(err)
		}
		now := at.Add(time.Minute)
		actors := [2]string{"bob", "carol"}
		var errs [2]error
		raceStores(stores, func(i int, s *Store) {
			edit := first
			edit.Comment = "Edited by " + actors[i]
			_, errs[i] = s.SaveSilence(ctx, edit, actors[i], now)
		})
		winner := 0
		if errs[0] != nil {
			winner = 1
		}
		if errs[winner] != nil || !errors.Is(errs[1-winner], ErrSilenceConflict) {
			t.Fatalf("expected one successful edit and one conflict, got %v", errs)
		}
		got, err := stores[1-winner].Silences(ctx, first.ID, now)
		if err != nil || len(got) != 2 || got[0].Revision != 2 || got[1].Revision != 1 ||
			got[0].Actor != actors[winner] || got[0].Comment != "Edited by "+actors[winner] {
			t.Fatalf("silence revisions: %+v %v", got, err)
		}
	})
}
