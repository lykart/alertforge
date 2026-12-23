package notification

import (
	"context"
	"errors"
	"time"
)

const (
	dispatchLease = 30 * time.Second
	sendTimeout   = 10 * time.Second
)

var ErrPermanent = errors.New("permanent notification failure")

type RetryAfterError struct {
	Delay time.Duration
}

func (RetryAfterError) Error() string { return "notification retry requested" }

type Queue interface {
	Claim(ctx context.Context, now time.Time, lease time.Duration) (Job, bool, error)
	Finish(ctx context.Context, j Job, now time.Time, outcome string) error
}

type Sender interface {
	Send(context.Context, Job) error
}

type TestSink struct{}

func (TestSink) Send(ctx context.Context, j Job) error {
	if j.Mode != "test" {
		return ErrPermanent
	}
	return ctx.Err()
}

func Run(ctx context.Context, q Queue, sender Sender) {
	dispatcher{mode: "test"}.run(ctx, q, sender)
}

type LiveQueue interface {
	Queue
	Current(context.Context, Job, time.Time) (bool, error)
}

func RunLive(ctx context.Context, q LiveQueue, sender Sender, interval time.Duration) {
	if interval < 0 || interval > 5*time.Second {
		return
	}
	dispatcher{mode: "live", interval: interval, next: make(map[string]time.Time), current: q.Current}.run(ctx, q, sender)
}

type dispatcher struct {
	current  func(context.Context, Job, time.Time) (bool, error)
	mode     string
	interval time.Duration
	next     map[string]time.Time
}

func (d dispatcher) run(ctx context.Context, q Queue, sender Sender) {
	for ctx.Err() == nil {
		for range 32 {
			if !d.dispatchOne(ctx, q, sender, time.Now) {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// Continue draining only after a successful acknowledgement.
func (d dispatcher) dispatchOne(ctx context.Context, q Queue, sender Sender, now func() time.Time) bool {
	if ctx.Err() != nil {
		return false
	}
	start := now()
	j, ok, err := q.Claim(ctx, start, dispatchLease)
	if err != nil || !ok || ctx.Err() != nil {
		return false
	}

	outcome := "failed"
	if j.Mode == d.mode && sender != nil && j.Attempts <= MaxAttempts {
		if wait := d.next[j.Receiver].Sub(now()); wait > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(wait):
			}
		}
		if d.current != nil {
			current, err := d.current(ctx, j, now())
			if err != nil || !current {
				return false
			}
		}
		at := now()
		timeout := min(sendTimeout, dispatchLease-at.Sub(start))
		if timeout <= 0 || ctx.Err() != nil {
			return false
		}
		if d.interval > 0 {
			d.next[j.Receiver] = at.Add(d.interval)
		}
		sendCtx, cancel := context.WithTimeout(ctx, timeout)
		err = sender.Send(sendCtx, j)
		cancel()
		switch {
		case err == nil:
			outcome = "delivered"
		case !errors.Is(err, ErrPermanent) && j.Attempts < MaxAttempts:
			outcome = "retry"
			if retry, ok := errors.AsType[*RetryAfterError](err); ok && retry != nil {
				j.RetryAfter = max(0, retry.Delay)
			} else if retry, ok := errors.AsType[RetryAfterError](err); ok {
				j.RetryAfter = max(0, retry.Delay)
			}
		}
	}
	return q.Finish(ctx, j, now(), outcome) == nil
}
