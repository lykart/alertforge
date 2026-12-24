package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
)

func TestReportedStartAcrossClockBoundary(t *testing.T) {
	ctx := t.Context()
	a, b := recordingSQLite(t), recordingSQLite(t)
	if err := a.EnableGossipDeltas(ctx); err != nil {
		t.Fatal(err)
	}
	in := splitInput()
	now := in.Observation.ObservedAt
	reported := now.Add(time.Minute)
	in.InferStart = true
	in.Observation.StartsAt = time.Time{}
	in.Observation.ReportedStart = reported
	if err := a.Apply(ctx, []Input{in}); err != nil {
		t.Fatal(err)
	}
	page, _, err := a.ReadCompactGossipPage(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.ApplyGossipPage(ctx, page, "", now); err != nil {
		t.Fatal(err)
	}
	fp, _ := alert.NewFingerprint(in.SourceID, in.Labels)
	for _, s := range []*Store{a, b} {
		head, err := s.Latest(ctx, fp)
		if err != nil || !head.Occurrence.StartsAt.Equal(now) || !head.Occurrence.APIStart().Equal(reported) {
			t.Fatalf("head: %+v %v", head, err)
		}
		renew := in
		renew.InferStart = false
		renew.Observation.ReportedStart = time.Time{}
		renew.Observation.StartsAt = reported
		renew.Observation.ObservedAt = reported.Add(time.Second)
		if err := s.Apply(ctx, []Input{renew}); err != nil {
			t.Fatal(err)
		}
		next, err := s.Latest(ctx, fp)
		if err != nil || head.ID != next.ID || !next.Occurrence.APIStart().Equal(reported) {
			t.Fatalf("renewal: %+v %v", next, err)
		}
		history, err := s.Timeline(ctx, head.ID, 0, 10)
		if err != nil || len(history) != 1 || !history[0].Record.Occurrence.ReportedStart.IsZero() {
			t.Fatalf("journal: %+v %v", history, err)
		}
		renew.Observation.Status = alert.Resolved
		renew.Observation.EndsAt = renew.Observation.ObservedAt
		if err := s.Apply(ctx, []Input{renew}); err != nil {
			t.Fatal(err)
		}
		last, err := s.Latest(ctx, fp)
		if err != nil || last.ID != head.ID || last.Occurrence.Status != alert.Resolved || !last.Occurrence.ReportedStart.IsZero() {
			t.Fatalf("resolution: %+v %v", last, err)
		}
	}
}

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
	for i := range 300 {
		in.Labels["key"+strconv.Itoa(i)] = "value"
	}
	in.Labels[strings.Repeat("k", 257)] = strings.Repeat("v", 16385)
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

func TestGossipAlertSkewReplay(t *testing.T) {
	ctx := t.Context()
	s := recordingSQLite(t)
	in := splitInput()
	fp, _ := alert.NewFingerprint(in.SourceID, in.Labels)
	start := in.Observation.ObservedAt
	o := alert.Occurrence{StartsAt: start, FirstSeenAt: start, LastSeenAt: start, ValidUntil: start.Add(5 * time.Minute), Status: alert.Firing, Fingerprint: fp}
	raw, _ := json.Marshal(Record{SourceID: in.SourceID, Labels: in.Labels, ID: periodID(o), Occurrence: o})
	data, _ := json.Marshal(gossipPage{Version: 1, Alerts: []json.RawMessage{raw}})
	at := start.Add(-time.Minute)
	if err := s.ApplyGossipPage(ctx, data, "", at.Add(-time.Nanosecond)); !errors.Is(err, ErrGossipClockSkew) {
		t.Fatalf("expected deferred page: %v", err)
	}
	if _, err := s.Latest(ctx, fp); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("future alert visible: %v", err)
	}
	for range 2 {
		if err := s.ApplyGossipPage(ctx, data, "", at); err != nil {
			t.Fatal(err)
		}
	}
	if row, err := s.Latest(ctx, fp); err != nil || row.ID != periodID(o) {
		t.Fatalf("replayed alert: %+v %v", row, err)
	}
	o.Status, o.EndsAt, o.ValidUntil = alert.Expired, o.ValidUntil, time.Time{}
	raw, _ = json.Marshal(Record{SourceID: in.SourceID, Labels: in.Labels, ID: periodID(o), Occurrence: o})
	data, _ = json.Marshal(gossipPage{Version: 1, Alerts: []json.RawMessage{raw}})
	if err := s.ApplyGossipPage(ctx, data, "", start); !errors.Is(err, ErrGossipClockSkew) {
		t.Fatalf("expected deferred expiry: %v", err)
	}
	if err := s.ApplyGossipPage(ctx, data, "", o.EndsAt); err != nil {
		t.Fatal(err)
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
