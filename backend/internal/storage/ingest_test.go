package storage

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/suppression"
)

type ingestPlanner struct {
	calls       []int
	hold        chan struct{}
	rejectGroup bool
}

func (p *ingestPlanner) Plan(_ context.Context, _ string, at time.Time, alerts []Entry, _ []Decision, _ []suppression.Silence) (string, time.Time, notification.Batch, error) {
	p.calls = append(p.calls, len(alerts))
	if p.hold != nil {
		<-p.hold
	}
	if p.rejectGroup && len(alerts) > 1 {
		return "", time.Time{}, notification.Batch{}, errors.New("planning limit")
	}
	return "{}", at.Add(time.Minute), notification.Batch{At: at}, nil
}

func TestApplyConcurrent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := recordingSQLite(t)
		p := &ingestPlanner{hold: make(chan struct{})}
		s.planner = p
		results := make(chan error, 10)
		send := func(ctx context.Context, n int) {
			in := splitInput()
			batch := make([]Input, n)
			for i := range batch {
				batch[i] = in
				batch[i].Labels = map[string]string{"instance": strconv.Itoa(i)}
			}
			go func() { results <- s.ApplyConcurrent(ctx, batch) }()
		}
		send(t.Context(), 1)
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		send(ctx, 1)
		for range 8 {
			send(t.Context(), 126)
		}
		synctest.Wait()
		cancel()
		if err := <-results; !errors.Is(err, context.Canceled) {
			t.Fatalf("queued cancellation: %v", err)
		}
		synctest.Wait()
		if len(results) != 0 || len(p.calls) != 1 {
			t.Fatal("request completed before commit or multiple writers started")
		}
		close(p.hold)
		for range 9 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		if len(p.calls) != 2 || p.calls[0] != 1 || p.calls[1] != 1009 {
			t.Fatalf("planned active counts: %v", p.calls)
		}
	})
}

func TestIngestRollback(t *testing.T) {
	s := recordingSQLite(t)
	p := &ingestPlanner{rejectGroup: true}
	s.planner = p
	group := []ingestRequest{
		{t.Context(), []Input{splitInput()}, make(chan error, 1)},
		{t.Context(), []Input{splitInput()}, make(chan error, 1)},
	}
	s.commitGroup(group)
	if first, second := <-group[0].done, <-group[1].done; first != nil || second == nil {
		t.Fatalf("individual results: %v, %v", first, second)
	}
	if len(p.calls) != 3 || p.calls[0] != 2 || p.calls[1] != 1 || p.calls[2] != 2 {
		t.Fatalf("planned active counts: %v", p.calls)
	}
}

func TestIngestCommitFailure(t *testing.T) {
	s := recordingSQLite(t)
	p := &ingestPlanner{}
	s.planner = p
	_, err := s.state.ExecContext(t.Context(), `
		CREATE TABLE parent(id INTEGER PRIMARY KEY);
		CREATE TABLE child(id INTEGER REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED);
		CREATE TRIGGER fail_commit AFTER INSERT ON alert_state BEGIN INSERT INTO child VALUES(1); END;`)
	if err != nil {
		t.Fatal(err)
	}
	group := []ingestRequest{
		{t.Context(), []Input{splitInput()}, make(chan error, 1)},
		{t.Context(), []Input{splitInput()}, make(chan error, 1)},
	}
	s.commitGroup(group)
	for _, r := range group {
		if err := <-r.done; err == nil {
			t.Fatal("acknowledged failed commit")
		}
	}
	if len(p.calls) != 1 || p.calls[0] != 2 {
		t.Fatalf("planned active counts: %v", p.calls)
	}
}
