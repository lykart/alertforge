package notification

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

type dispatchQueue struct {
	job      Job
	expires  time.Time
	finished time.Time
	ackErr   error
}

func (q *dispatchQueue) Claim(_ context.Context, now time.Time, lease time.Duration) (Job, bool, error) {
	if q.job.Status == "delivered" || q.job.Status == "failed" || now.Before(q.expires) {
		return Job{}, false, nil
	}
	q.expires = now.Add(lease)
	q.job.Status = "sending"
	q.job.Attempts++
	return q.job, true, nil
}

func (q *dispatchQueue) Finish(ctx context.Context, j Job, now time.Time, outcome string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if q.ackErr != nil {
		return q.ackErr
	}
	if j.ID != q.job.ID || j.Attempts != q.job.Attempts {
		return errors.New("stale claim")
	}
	q.finished = now
	q.job.Status = outcome
	q.job.RetryAfter = j.RetryAfter
	return nil
}

type dispatchSender func(context.Context, Job) error

func (s dispatchSender) Send(ctx context.Context, j Job) error { return s(ctx, j) }

func dispatchOne(ctx context.Context, q Queue, sender Sender, now func() time.Time) bool {
	d := dispatcher{mode: "test"}
	return d.dispatchOne(ctx, q, sender, now)
}

func (d *dispatcher) dispatchOne(ctx context.Context, q Queue, sender Sender, now func() time.Time) bool {
	c := d.claim(ctx, q, now, 0)
	if c == nil {
		return false
	}
	return d.deliver(ctx, q, sender, now, c)
}

func TestDispatchRecovery(t *testing.T) {
	for _, boundary := range []string{"before send", "after send", "ack failure"} {
		t.Run(boundary, func(t *testing.T) {
			ctx := t.Context()
			at := time.Unix(100, 0)
			now := func() time.Time { return at }
			q := &dispatchQueue{job: Job{ID: "job-1", Mode: "test", Status: "pending"}}
			var accepted []string
			sender := dispatchSender(func(_ context.Context, j Job) error {
				accepted = append(accepted, j.ID)
				return nil
			})
			want := []string{"job-1", "job-1"}
			if boundary == "ack failure" {
				q.ackErr = errors.New("ack lost")
				if dispatchOne(ctx, q, sender, now) {
					t.Fatal("continued after failed acknowledgement")
				}
				q.ackErr = nil
			} else {
				j, ok, err := q.Claim(ctx, at, dispatchLease)
				if err != nil || !ok {
					t.Fatal("expected initial claim")
				}
				if boundary == "after send" {
					if err := sender.Send(ctx, j); err != nil {
						t.Fatal(err)
					}
				} else {
					want = want[:1]
				}
			}
			at = at.Add(30*time.Second - time.Nanosecond)
			if dispatchOne(ctx, q, sender, now) {
				t.Fatal("reclaimed active lease")
			}
			at = at.Add(time.Nanosecond)
			if !dispatchOne(ctx, q, sender, now) || q.job.Status != "delivered" || !slices.Equal(accepted, want) {
				t.Fatalf("recovery: status %s, accepted %v", q.job.Status, accepted)
			}
			at = at.Add(time.Minute)
			if dispatchOne(ctx, q, sender, now) || !slices.Equal(accepted, want) {
				t.Fatal("replayed acknowledged job")
			}
		})
	}
}

func TestDispatchMode(t *testing.T) {
	ctx := t.Context()
	for _, mode := range []string{"shadow", "live", "", "TEST"} {
		q := &dispatchQueue{job: Job{Mode: mode}}
		if !errors.Is((TestSink{}).Send(ctx, q.job), ErrPermanent) {
			t.Fatalf("sink accepted %q", mode)
		}
		sender := dispatchSender(func(context.Context, Job) error {
			t.Fatalf("dispatched %q", mode)
			return nil
		})
		if !dispatchOne(ctx, q, sender, time.Now) || q.job.Status != "failed" {
			t.Fatalf("did not reject %q", mode)
		}
	}
	q := &dispatchQueue{job: Job{Mode: "test"}}
	if !dispatchOne(ctx, q, TestSink{}, time.Now) || q.job.Status != "delivered" {
		t.Fatal("test sink did not accept test job")
	}
}

func TestDispatchFailure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		prior int
		err   error
		want  string
	}{
		{"transient", 0, errors.New("private receiver response"), "retry"},
		{"permanent", 0, fmt.Errorf("private response: %w", ErrPermanent), "failed"},
		{"exhausted", MaxAttempts - 1, errors.New("unavailable"), "failed"},
		{"last success", MaxAttempts - 1, nil, "delivered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := &dispatchQueue{job: Job{Mode: "test", Attempts: tc.prior}}
			sender := dispatchSender(func(context.Context, Job) error { return tc.err })
			if !dispatchOne(t.Context(), q, sender, time.Now) || q.job.Status != tc.want {
				t.Fatalf("got %q, want %q", q.job.Status, tc.want)
			}
		})
	}
}

func TestDispatchTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		q := &dispatchQueue{job: Job{Mode: "test"}}
		sender := dispatchSender(func(ctx context.Context, _ Job) error {
			<-ctx.Done()
			return ctx.Err()
		})
		if !dispatchOne(t.Context(), q, sender, time.Now) || q.job.Status != "retry" ||
			q.finished.Sub(start) != 10*time.Second {
			t.Fatal("expected retry at send deadline")
		}
	})
}

func TestRunCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := &dispatchQueue{job: Job{Mode: "test"}}
		done := make(chan struct{})
		go func() {
			defer close(done)
			Run(ctx, q, TestSink{})
		}()
		synctest.Wait()
		if q.job.Status != "delivered" {
			t.Fatal("expected immediate dispatch")
		}
		start := time.Now()
		cancel()
		<-done
		if !time.Now().Equal(start) {
			t.Fatal("shutdown waited for polling interval")
		}
	})
}

type liveQueue []dispatchQueue

func (q liveQueue) Current(_ context.Context, j Job, _ time.Time) (bool, error) {
	for i := range q {
		if q[i].job.ID == j.ID {
			return q[i].job.Status == "sending", nil
		}
	}
	return false, nil
}

func (q liveQueue) Claim(ctx context.Context, now time.Time, lease time.Duration) (Job, bool, error) {
	for i := range q {
		if q[i].job.Attempts == 0 {
			return q[i].Claim(ctx, now, lease)
		}
	}
	return Job{}, false, nil
}

func (q liveQueue) Finish(ctx context.Context, j Job, now time.Time, outcome string) error {
	for i := range q {
		if q[i].job.ID == j.ID {
			return q[i].Finish(ctx, j, now, outcome)
		}
	}
	return errors.New("unknown job")
}

func TestRunLive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := liveQueue{
			{job: Job{ID: "test", Mode: "test"}},
			{job: Job{ID: "first", Mode: "live", Receiver: "a"}},
			{job: Job{ID: "other", Mode: "live", Receiver: "b"}},
			{job: Job{ID: "second", Mode: "live", Receiver: "a"}},
		}
		start := time.Now()
		var sent []string
		sender := dispatchSender(func(ctx context.Context, j Job) error {
			sent = append(sent, j.ID)
			if j.ID == "first" {
				return fmt.Errorf("private response: %w", RetryAfterError{Delay: time.Minute})
			}
			if j.ID == "second" {
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		})
		done := make(chan struct{})
		go func() {
			defer close(done)
			RunLiveWithIntervals(ctx, q, sender, 5*time.Second, nil, nil)
		}()
		time.Sleep(5*time.Second + sendTimeout)
		synctest.Wait()
		cancel()
		<-done
		if q[0].job.Status != "failed" || q[1].job.Status != "retry" || q[1].job.RetryAfter != time.Minute ||
			q[2].job.Status != "delivered" || !q[2].finished.Equal(start) {
			t.Fatalf("unexpected initial dispatch: %v", sent)
		}
		if !slices.Equal(sent, []string{"first", "other", "second"}) || q[3].job.Attempts != 1 {
			t.Fatalf("unexpected dispatch after wait: %v", sent)
		}
		if q[3].job.Status != "retry" || q[3].finished.Sub(start) != 5*time.Second+sendTimeout ||
			!q[3].finished.Before(q[3].expires) {
			t.Fatal("send timeout did not fit within the lease")
		}
	})
}

func TestLiveWaitCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := liveQueue{
			{job: Job{ID: "first", Mode: "live", Receiver: "a"}},
			{job: Job{ID: "second", Mode: "live", Receiver: "a"}},
		}
		var calls int
		done := make(chan struct{})
		go func() {
			defer close(done)
			RunLiveWithIntervals(ctx, q, dispatchSender(func(context.Context, Job) error {
				calls++
				return nil
			}), time.Second, nil, nil)
		}()
		start := time.Now()
		synctest.Wait()
		cancel()
		<-done
		if calls != 1 || q[1].job.Status != "sending" || !time.Now().Equal(start) {
			t.Fatal("cancellation did not interrupt the receiver wait")
		}
	})
}

func TestDispatchParallelGroups(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := make(liveQueue, dispatchLimit+2)
		for i := range q {
			id := fmt.Sprint(i)
			q[i].job = Job{ID: id, GroupID: id, Mode: "live", Receiver: "ops"}
		}
		q[1].job.GroupID = "0"
		started := make(chan string, len(q))
		release := make(chan struct{})
		sender := dispatchSender(func(ctx context.Context, j Job) error {
			started <- j.ID
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		done := make(chan struct{})
		go func() {
			defer close(done)
			RunLiveWithIntervals(ctx, q, sender, 0, nil, nil)
		}()
		synctest.Wait()
		if len(started) != dispatchLimit-1 || q[dispatchLimit].job.Attempts != 0 {
			t.Fatal("expected bounded parallel claims and one blocked group")
		}
		for len(started) > 0 {
			if <-started == "1" {
				t.Fatal("second send overtook the first in its group")
			}
		}
		close(release)
		synctest.Wait()
		cancel()
		<-done
		for _, item := range q {
			if item.job.Status != "delivered" || item.job.Attempts != 1 {
				t.Fatalf("unexpected completion: %+v", item.job)
			}
		}
	})
}

func TestDispatchIdleAndReceiverIntervals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := make(liveQueue, 4)
		start := time.Now()
		for i, receiver := range []string{"fast", "default", "fast", "default"} {
			id := fmt.Sprint(i)
			q[i].job = Job{ID: id, GroupID: id, Mode: "live", Receiver: receiver}
			q[i].expires = start.Add(time.Millisecond)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			RunLiveWithIntervals(ctx, q, dispatchSender(func(context.Context, Job) error {
				time.Sleep(time.Second)
				return nil
			}), time.Second, nil, map[string]time.Duration{"fast": 100 * time.Millisecond})
		}()
		time.Sleep(2050 * time.Millisecond)
		synctest.Wait()
		cancel()
		<-done
		if q[0].finished.IsZero() || q[0].finished.After(start.Add(1050*time.Millisecond)) ||
			!q[1].finished.Equal(q[0].finished) || q[2].finished.Sub(q[0].finished) != 100*time.Millisecond ||
			q[3].finished.Sub(q[1].finished) != time.Second {
			t.Fatalf("unexpected receiver timing: %v", q)
		}
	})
}

func TestDispatchConcurrentGossipDedup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := liveQueue{{job: gossipJob()}, {job: gossipJob()}}
		q[0].job.CreatedAt, q[1].job.CreatedAt = time.Now(), time.Now()
		q[1].job.ID, q[1].job.GroupID = "another", "different"
		sent := make(chan string, 2)
		sender := dispatchSender(func(_ context.Context, j Job) error {
			sent <- j.ID
			time.Sleep(time.Second)
			return nil
		})
		done := make(chan struct{})
		go func() {
			defer close(done)
			RunLiveWithIntervals(ctx, q, sender, 0, NewGossip("a", 0, nil), nil)
		}()
		time.Sleep(time.Second)
		synctest.Wait()
		cancel()
		<-done
		if len(sent) != 1 || <-sent != "local" || q[1].job.Status != "delivered" {
			t.Fatal("concurrent claims bypassed gossip deduplication")
		}
	})
}
