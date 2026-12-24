package storage

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/lykart/alertforge/internal/suppression"
)

func gossipSnapshot(t *testing.T, s *Store) []suppression.Silence {
	t.Helper()
	rows, err := s.GossipSilences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []suppression.Silence
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestGossipWideSilence(t *testing.T) {
	ctx := t.Context()
	a, b := recordingSQLite(t), recordingSQLite(t)
	in := splitInput()
	at := in.Observation.ObservedAt
	if err := b.Apply(ctx, []Input{in}); err != nil {
		t.Fatal(err)
	}
	v := silenceInput(at)
	v.CreatedBy = new("ops")
	v.Matchers = slices.Repeat([]suppression.Matcher{{Name: "alertforge_source", Op: "=", Value: in.SourceID}}, 17)
	head, err := a.SaveSilence(ctx, v, "alice", at)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.MergeGossipSilences(ctx, gossipSnapshot(t, a), at); err != nil {
		t.Fatal(err)
	}
	rows, err := b.ActiveAlerts(ctx, at)
	if err != nil || len(rows) != 1 || !slices.Equal(rows[0].SilencedBy, []string{head.ID}) {
		t.Fatalf("replicated silence: %+v %v", rows, err)
	}
}

func TestGossipSilencesConverge(t *testing.T) {
	ctx := t.Context()
	a, b := recordingSQLite(t), recordingSQLite(t)
	at := time.Unix(1800000000, 123).UTC()
	head, err := a.SaveSilence(ctx, silenceInput(at), "alice", at)
	if err != nil {
		t.Fatal(err)
	}
	merge := func(s *Store, rows ...suppression.Silence) {
		t.Helper()
		if err := s.MergeGossipSilences(ctx, rows, at.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	first := gossipSnapshot(t, a)[0]
	if first.CreatedBy == nil || *first.CreatedBy != "alice" || first.Actor != "" {
		t.Fatalf("display author: %+v", first)
	}
	merge(b, first)
	x, y := first, first
	x.UpdatedAt = at.Add(time.Second)
	y.UpdatedAt = x.UpdatedAt.In(time.FixedZone("local", 3600))
	x.Annotations = map[string]string{"ticket": "a"}
	y.Annotations = map[string]string{"ticket": "b"}
	x.Actor, x.Revision, x.Status = "spoofed", 495, "expired"
	merge(a, x)
	merge(b, y, x)
	merge(a, gossipSnapshot(t, b)...)
	merge(b, gossipSnapshot(t, a)...)
	left, right := gossipSnapshot(t, a), gossipSnapshot(t, b)
	if !reflect.DeepEqual(left, right) || left[0].Annotations["ticket"] != "b" {
		t.Fatalf("tie: %+v / %+v", left, right)
	}
	if _, err := a.SaveSilence(ctx, head, "alice", at); !errors.Is(err, ErrSilenceConflict) {
		t.Fatalf("stale CAS: %v", err)
	}
	history, err := a.Silences(ctx, head.ID, at)
	if err != nil || len(history) != 3 || history[0].Revision != 3 || history[1].Actor != "gossip" || history[2].Actor != "alice" {
		t.Fatalf("history: %+v %v", history, err)
	}
	audit, err := a.Audit(ctx, 0, 10)
	if err != nil || len(audit) != 3 || audit[1].Actor != "gossip" || audit[1].Revision != 2 || !audit[1].At.Equal(at.Add(time.Minute)) {
		t.Fatalf("audit: %+v %v", audit, err)
	}
	if _, err := b.ExpireSilence(ctx, head.ID, 2, "bob", at.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SaveSilence(ctx, history[0], "alice", at.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	edit, tombstone := gossipSnapshot(t, a), gossipSnapshot(t, b)
	for _, s := range []*Store{a, b} {
		if err := s.MergeGossipSilences(ctx, append(tombstone, edit...), at.Add(4*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if got := gossipSnapshot(t, s); !reflect.DeepEqual(got, tombstone) || got[0].ExpiredAt.IsZero() {
			t.Fatalf("resurrected: %+v", got)
		}
	}
}

func TestGossipSilencesAtomic(t *testing.T) {
	ctx := t.Context()
	s := recordingSQLite(t)
	at := time.Unix(1800000000, 0).UTC()
	v := silenceInput(at)
	v.ID, v.UpdatedAt = uuid.NewString(), at
	bad := v
	bad.ID = uuid.NewString()
	bad.Matchers = nil
	if err := s.MergeGossipSilences(ctx, []suppression.Silence{v, bad}, at); !errors.Is(err, ErrSilenceInvalid) {
		t.Fatalf("invalid batch: %v", err)
	}
	p := &rejectingSilencePlanner{}
	s.planner = p
	if err := s.MergeGossipSilences(ctx, []suppression.Silence{v}, at); !errors.Is(err, ErrNotificationLimit) || len(p.seen) != 1 {
		t.Fatalf("planning: %+v %v", p.seen, err)
	}
	if audit, err := s.Audit(ctx, 0, 10); err != nil || len(audit) != 0 || len(gossipSnapshot(t, s)) != 0 {
		t.Fatalf("partial commit: %+v %v", audit, err)
	}
	s.planner = nil
	rows := make([]suppression.Silence, 501)
	for i := range rows {
		rows[i] = v
		rows[i].ID = uuid.NewString()
	}
	if err := s.MergeGossipSilences(ctx, rows, at); !errors.Is(err, ErrSilenceLimit) {
		t.Fatalf("active limit: %v", err)
	}
	if err := s.MergeGossipSilences(ctx, rows, v.EndsAt); err != nil {
		t.Fatal(err)
	}
	s.planner = p
	if got := gossipSnapshot(t, s); len(got) != len(rows) {
		t.Fatalf("expired heads: %d", len(got))
	} else if err := s.MergeGossipSilences(ctx, got, v.EndsAt); err != nil {
		t.Fatalf("replanned duplicate: %v", err)
	}
}
