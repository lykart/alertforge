package storage

import (
	"bytes"
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/suppression"
)

type renewalPlanner struct {
	calls  int
	active int
}

func (p *renewalPlanner) Plan(_ context.Context, _ string, at time.Time, alerts []Entry, _ []Decision, _ []suppression.Silence) (string, time.Time, notification.Batch, error) {
	p.calls++
	p.active = len(alerts)
	return "{}", at.Add(time.Minute), notification.Batch{At: at}, nil
}

func TestRenewalPlanning(t *testing.T) {
	ctx := t.Context()
	a, b := recordingSQLite(t), recordingSQLite(t)
	in := splitInput()
	start := in.Observation.StartsAt
	in.Observation.Annotations = map[string]string{"summary": "original"}
	var batch []Input
	for i := range 32 {
		in.Labels = map[string]string{"alertname": "Lag", "instance": strconv.Itoa(i)}
		batch = append(batch, in)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(a.EnableGossipDeltas(ctx))
	planners := []*renewalPlanner{{}, {}}
	for i, s := range []*Store{a, b} {
		must(s.ConfigureNotifications(ctx, planners[i], start))
	}
	var cursor int64
	send := func(sec, calls int) {
		t.Helper()
		at := start.Add(time.Duration(sec) * time.Second)
		for i := range batch {
			batch[i].Observation.ObservedAt = at
			batch[i].Observation.ValidUntil = at.Add(90 * time.Second)
		}
		must(a.Apply(ctx, batch))
		page, next, err := a.ReadCompactGossipPage(ctx, cursor)
		must(err)
		if next <= cursor || bytes.Contains(page, []byte("Fingerprint")) {
			t.Fatal("expected compact delta")
		}
		cursor = next
		must(b.ApplyGossipPage(ctx, page, "", at))
		for i, p := range planners {
			if p.calls != calls || p.active != len(batch) {
				t.Fatalf("node %d at %d: %+v", i, sec, p)
			}
		}
	}
	send(0, 2)
	send(10, 2)
	send(60, 3)
	batch[0].Observation.Annotations = map[string]string{"summary": "changed"}
	send(65, 4)
	batch[0].Observation.GeneratorURL = "https://example.test/graph"
	send(70, 5)
	for i, s := range []*Store{a, b} {
		must(s.AdvanceNotifications(ctx, start.Add(161*time.Second)))
		if planners[i].active != 0 {
			t.Fatal("lease expiry missed")
		}
	}
	send(162, 7)
}
