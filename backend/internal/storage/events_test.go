package storage

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/event"
)

func TestEventAccounting(t *testing.T) {
	testStorageBackends(t, func(t *testing.T, cfg Config) {
		ctx := t.Context()
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		must(Migrate(ctx, cfg))
		s, err := Open(ctx, cfg)
		must(err)
		defer func() { must(s.Close()) }()
		at := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
		a := event.Input{ID: "1", Type: "reject", OccurredAt: at, Weight: 570, DistinctKey: "node"}
		b := a
		b.ID = "2"
		b.OccurredAt = at.Add(-2 * time.Hour)
		batch := event.Batch{Events: []event.Input{a, b, a}}
		got, err := s.ApplyEvents(ctx, "east", batch, at)
		must(err)
		if got.Accepted != 2 || got.Duplicates != 1 {
			t.Fatal(got)
		}
		must(s.Close())
		s, err = Open(ctx, cfg)
		must(err)
		got, err = s.ApplyEvents(ctx, "east", batch, at)
		must(err)
		if got.Duplicates != 3 {
			t.Fatal(got)
		}
		other := a
		other.Type = "accept"
		conflict := a
		conflict.Weight++
		if _, err := s.ApplyEvents(ctx, "east", event.Batch{Events: []event.Input{other, conflict}}, at); !errors.Is(err, ErrEventConflict) {
			t.Fatal(err)
		}
		got, err = s.ApplyEvents(ctx, "east", event.Batch{Events: []event.Input{other}}, at)
		must(err)
		if got.Accepted != 1 {
			t.Fatal("failed batch left partial state")
		}
		_, err = s.ApplyEvents(ctx, "west", batch, at)
		must(err)
		f := event.Filter{SourceID: "east", Type: "reject", From: at.Truncate(24 * time.Hour).Add(-24 * time.Hour), To: at.Truncate(24 * time.Hour).Add(24 * time.Hour), Limit: 1}
		now := at.Add(time.Minute)
		read := func() event.Report { r, err := s.Events(ctx, f, now, time.Minute); must(err); return r }
		r := read()
		if len(r.Daily) != 2 || r.Daily[0].Weight != 570 || r.Daily[1].Count != 1 || r.Next == 0 || r.Data[0].ID != "2" || r.Sources[0].Status != "stale" || !r.Sources[0].LastEventAt.Equal(at) {
			t.Fatal(r)
		}
		f.Before = r.Next
		_, err = s.ApplyEvents(ctx, "east", event.Batch{Heartbeat: true}, now)
		must(err)
		r = read()
		if r.Next != 0 || r.Data[0].ID != "1" || r.Sources[0].Status != "fresh" || !r.Sources[0].LastEventAt.Equal(at) {
			t.Fatal(r)
		}
		var many event.Batch
		for j := range 257 {
			i := a
			i.ID = strconv.Itoa(j + 3)
			i.DistinctKey = strconv.Itoa(j)
			i.Weight = 1
			many.Events = append(many.Events, i)
		}
		_, err = s.ApplyEvents(ctx, "east", many, now)
		must(err)
		d := read().Daily[0]
		if !d.Capped || d.Distinct != 256 || d.Count != 258 || d.Weight != 827 {
			t.Fatal(d)
		}
		for {
			n, err := s.Prune(ctx, at.AddDate(0, 0, 730), 100)
			must(err)
			if n == 0 {
				break
			}
		}
		r = read()
		if len(r.Daily) != 0 || len(r.Data) != 0 || len(r.Sources) != 1 {
			t.Fatal(r)
		}
	})
}

func TestEventPressure(t *testing.T) {
	cfg := splitConfig(t)
	cfg.MaxBufferBytes = 1
	s, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	at := time.Now().UTC()
	b := event.Batch{Events: []event.Input{{ID: "x", Type: "error", Weight: 1, OccurredAt: at}}}
	for range 2 {
		if _, err := s.ApplyEvents(t.Context(), "east", b, at); !errors.Is(err, ErrEventBackpressure) {
			t.Fatal(err)
		}
	}
}
