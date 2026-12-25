package storage

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
)

func TestAlertmanagerCompactImplicitEnd(t *testing.T) {
	ctx := t.Context()
	source, peer := recordingSQLite(t), recordingSQLite(t)
	if err := source.EnableGossipDeltas(ctx); err != nil {
		t.Fatal(err)
	}
	in := splitInput()
	now := in.Observation.ObservedAt
	in.Alertmanager, in.ImplicitEnd = true, true
	in.Observation.ValidUntil = now.Add(5 * time.Minute)
	if err := source.Apply(ctx, []Input{in}); err != nil {
		t.Fatal(err)
	}
	page, _, err := source.ReadCompactGossipPage(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := peer.ApplyGossipPage(ctx, page, "", now); err != nil {
		t.Fatal(err)
	}
	fp, _ := alert.NewFingerprint(in.SourceID, in.Labels)
	head, err := peer.Latest(ctx, fp)
	if err != nil || !head.Occurrence.ImplicitEnd {
		t.Fatalf("lost inferred timeout: %+v %v", head, err)
	}
	in.ImplicitEnd = false
	in.Observation.ObservedAt = now.Add(time.Second)
	in.Observation.ValidUntil = now.Add(time.Minute)
	if err := peer.Apply(ctx, []Input{in}); err != nil {
		t.Fatal(err)
	}
	head, err = peer.Latest(ctx, fp)
	if err != nil || head.Occurrence.ImplicitEnd || !head.Occurrence.ValidUntil.Equal(in.Observation.ValidUntil) {
		t.Fatalf("explicit deadline did not replace timeout: %+v %v", head, err)
	}
}

func TestAlertmanagerPeriods(t *testing.T) {
	t.Run("PostgreSQL", func(t *testing.T) {
		cfg := Config{PostgresDSN: os.Getenv("ALERTFORGE_TEST_POSTGRES_DSN")}
		if cfg.PostgresDSN == "" {
			t.Skip("ALERTFORGE_TEST_POSTGRES_DSN is unset")
		}
		if err := Migrate(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		s, err := Open(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		checkAlertmanagerPeriods(t, s, nil)
	})
	for _, compact := range []bool{false, true} {
		name := "Full"
		if compact {
			name = "Compact"
		}
		t.Run(name, func(t *testing.T) {
			s := recordingSQLite(t)
			if err := s.EnableGossipDeltas(t.Context()); err != nil {
				t.Fatal(err)
			}
			read := s.ReadGossipPage
			if compact {
				read = s.ReadCompactGossipPage
			}
			peer := recordingSQLite(t)
			var stale []byte
			checkAlertmanagerPeriods(t, s, func(now time.Time) *Store {
				page, _, err := read(t.Context(), 0)
				if err != nil {
					t.Fatal(err)
				}
				for _, data := range [][]byte{page, page, stale} {
					if data != nil {
						if err := peer.ApplyGossipPage(t.Context(), data, "", now); err != nil {
							t.Fatal(err)
						}
					}
				}
				stale = page
				return peer
			})
		})
	}
}

func checkAlertmanagerPeriods(t *testing.T, s *Store, syncPeer func(time.Time) *Store) {
	t.Helper()
	ctx := t.Context()
	in := splitInput()
	in.Alertmanager = true
	fp, _ := alert.NewFingerprint(in.SourceID, in.Labels)
	now := in.Observation.ObservedAt
	at := func(seconds int) time.Time { return now.Add(time.Duration(seconds) * time.Second) }
	var id string
	var changes []string
	for i, step := range []struct {
		start, end, wire, deadline int
		change                     string
	}{
		{-10, 300, -10, 300, "opened"},
		{-60, 600, -60, 600, ""},
		{-5, 900, -60, 900, ""},
		{-60, 90, -60, 900, ""},
		{-60, -1, -60, -1, "closed"},
		{-60, -1, -60, -1, ""},
		{-60, 600, -60, 600, "restored"},
		{-60, -1, -60, -1, "closed"},
	} {
		o := alert.Observation{StartsAt: at(step.start), ObservedAt: at(i), Status: alert.Firing, ValidUntil: at(step.end)}
		if step.end < 0 {
			o.Status, o.EndsAt, o.ValidUntil = alert.Resolved, at(step.end), time.Time{}
		}
		in.Observation = o
		if err := s.Apply(ctx, []Input{in}); err != nil {
			t.Fatal(err)
		}
		stores := []*Store{s}
		if syncPeer != nil {
			stores = append(stores, syncPeer(o.ObservedAt))
		}
		if step.change != "" {
			changes = append(changes, step.change)
		}
		for _, store := range stores {
			r, err := store.Latest(ctx, fp)
			if err != nil {
				t.Fatal(err)
			}
			if id == "" {
				id = r.ID
			}
			head := r.Occurrence
			end := head.ValidUntil
			if head.Status == alert.Resolved {
				end = head.EndsAt
			}
			if r.ID != id || !head.StartsAt.Equal(at(-10)) || !head.APIStart().Equal(at(step.wire)) ||
				!head.LastSeenAt.Equal(at(i)) || !end.Equal(at(step.deadline)) || head.Status != o.Status {
				t.Fatalf("step %d: %+v", i, r)
			}
			history, err := store.Timeline(ctx, id, 0, 20)
			if err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for _, e := range history {
				kinds = append(kinds, e.Kind)
				if !e.Record.Occurrence.ReportedStart.IsZero() || e.Record.Occurrence.ImplicitEnd {
					t.Fatalf("wire metadata in history: %+v", e)
				}
			}
			if !slices.Equal(kinds, changes) {
				t.Fatalf("step %d: history %v, want %v", i, kinds, changes)
			}
		}
	}
}
