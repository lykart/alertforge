package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
)

func TestGossipAlertLifecycle(t *testing.T) {
	ctx := t.Context()
	a, b := recordingSQLite(t), recordingSQLite(t)
	for _, s := range []*Store{a, b} {
		if err := s.EnableGossipDeltas(ctx); err != nil {
			t.Fatal(err)
		}
	}
	in := splitInput()
	start := in.Observation.StartsAt
	in.Observation.GeneratorURL = "https://example.test/graph"
	fp, _ := alert.NewFingerprint(in.SourceID, in.Labels)
	push := func(s *Store) {
		t.Helper()
		if err := s.Apply(ctx, []Input{in}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(s *Store, after int64) ([]byte, int64) {
		t.Helper()
		page, next, err := s.ReadGossipPage(ctx, after)
		if err != nil || next <= after || len(page) == 0 {
			t.Fatalf("missing page %d: %v", next, err)
		}
		return page, next
	}
	merge := func(s *Store, page []byte) {
		t.Helper()
		if err := s.ApplyGossipPage(ctx, page, "", in.Observation.ObservedAt); err != nil {
			t.Fatal(err)
		}
	}
	push(a)
	first, seq := read(a, 0)
	merge(b, first)
	merge(b, first)
	r, err := b.Latest(ctx, fp)
	if err != nil || r.Occurrence.Revision != 1 || r.Occurrence.GeneratorURL != in.Observation.GeneratorURL {
		t.Fatalf("initial: %+v %v", r, err)
	}
	in.Observation.ObservedAt = start.Add(time.Minute)
	push(a)
	renewal, _ := read(a, seq)
	merge(b, renewal)
	merge(b, first)
	r, err = b.Latest(ctx, fp)
	if err != nil || !r.Occurrence.ValidUntil.Equal(start.Add(6*time.Minute)) {
		t.Fatalf("lease: %+v %v", r, err)
	}
	history, err := b.Timeline(ctx, r.ID, 0, 10)
	if err != nil || len(history) != 1 || history[0].Record.Occurrence.GeneratorURL != "" {
		t.Fatalf("journal: %+v %v", history, err)
	}
	in.Observation.Status = alert.Resolved
	in.Observation.EndsAt = in.Observation.ObservedAt
	push(b)
	closed, _ := read(b, 0)
	in.Observation.Status = alert.Firing
	in.Observation.EndsAt = time.Time{}
	in.Observation.ObservedAt = start.Add(2 * time.Minute)
	push(a)
	stale, _ := read(a, 0)
	merge(a, closed)
	merge(b, stale)
	for _, s := range []*Store{a, b} {
		head, err := s.Latest(ctx, fp)
		if err != nil || head.Occurrence.Status != alert.Resolved || head.Occurrence.GeneratorURL != "" {
			t.Fatalf("resolution lost: %+v %v", head, err)
		}
	}
	in.Observation.StartsAt = in.Observation.ObservedAt
	push(a)
	reopened, _ := read(a, 0)
	merge(b, reopened)
	merge(b, closed)
	next, err := b.Latest(ctx, fp)
	if err != nil || next.ID == r.ID || next.Occurrence.Status != alert.Firing {
		t.Fatalf("new period: %+v %v", next, err)
	}
}

func TestGossipAlertAtomicityAndExpiry(t *testing.T) {
	ctx := t.Context()
	s := recordingSQLite(t)
	in := splitInput()
	fp, _ := alert.NewFingerprint(in.SourceID, in.Labels)
	start := in.Observation.ObservedAt
	o := alert.Occurrence{StartsAt: start, FirstSeenAt: start, LastSeenAt: start, ValidUntil: start.Add(time.Minute), Status: alert.Firing, Fingerprint: fp}
	r := Record{SourceID: in.SourceID, Labels: in.Labels, ID: periodID(o), Occurrence: o}
	raw, _ := json.Marshal(r)
	page := gossipPage{Version: 1, Alerts: []json.RawMessage{raw, json.RawMessage(`{}`)}}
	data, _ := json.Marshal(page)
	if err := s.ApplyGossipPage(ctx, data, "", start); !errors.Is(err, errGossipAlert) {
		t.Fatalf("invalid record accepted: %v", err)
	}
	if _, err := s.Latest(ctx, fp); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("partial write: %v", err)
	}
	page.Alerts = page.Alerts[:1]
	data, _ = json.Marshal(page)
	if err := s.ApplyGossipPage(ctx, data, "", start.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	head, err := s.Latest(ctx, fp)
	if err != nil || head.Occurrence.Status != alert.Expired {
		t.Fatalf("stale lease restored: %+v %v", head, err)
	}
}
