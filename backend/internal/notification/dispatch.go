package notification

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"
)

const (
	dispatchLease = 30 * time.Second
	sendTimeout   = 10 * time.Second
	dispatchLimit = 4
	dispatchIdle  = 40 * time.Millisecond
)

var ErrPermanent = errors.New("permanent notification failure")

type RetryAfterError struct {
	Delay     time.Duration
	Uncertain bool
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
	d := dispatcher{mode: "test"}
	d.run(ctx, q, sender)
}

type LiveQueue interface {
	Queue
	Current(context.Context, Job, time.Time) (bool, error)
}

func RunLive(ctx context.Context, q LiveQueue, sender Sender, interval time.Duration) {
	RunLiveWithGossip(ctx, q, sender, interval, nil)
}

func RunLiveWithGossip(ctx context.Context, q LiveQueue, sender Sender, interval time.Duration, gossip *Gossip) {
	RunLiveWithIntervals(ctx, q, sender, interval, gossip, nil)
}

func RunLiveWithIntervals(ctx context.Context, q LiveQueue, sender Sender, interval time.Duration, gossip *Gossip, overrides map[string]time.Duration) {
	if interval < 0 || interval > 5*time.Second {
		return
	}
	for _, delay := range overrides {
		if delay < 0 || delay > 5*time.Second {
			return
		}
	}
	d := dispatcher{mode: "live", interval: interval, overrides: maps.Clone(overrides), next: make(map[string]time.Time), current: q.Current, gossip: gossip}
	d.run(ctx, q, sender)
}

type dispatcher struct {
	gossip    *Gossip
	current   func(context.Context, Job, time.Time) (bool, error)
	mode      string
	interval  time.Duration
	overrides map[string]time.Duration
	mu        sync.Mutex
	next      map[string]time.Time
}

type claim struct {
	job            Job
	start          time.Time
	lease, stagger time.Duration
	key, opposite  string
	done           chan struct{}
	admitted       chan struct{}
}

func (c *claim) follows(prev *claim) bool {
	return prev.job.GroupID == c.job.GroupID ||
		c.key != "" && (prev.key == c.key || prev.key == c.opposite || prev.opposite == c.key)
}

func (d *dispatcher) delay(receiver string) time.Duration {
	if delay, ok := d.overrides[receiver]; ok {
		return delay
	}
	return d.interval
}

func (d *dispatcher) run(ctx context.Context, q Queue, sender Sender) {
	var active []*claim
	finished := make(chan *claim, dispatchLimit)
	defer func() {
		for range active {
			<-finished
		}
	}()
	for ctx.Err() == nil {
		var poll <-chan time.Time
		if len(active) < dispatchLimit {
			if c := d.claim(ctx, q, time.Now, len(active)); c != nil {
				before := d.dependencies(c, active)
				active = append(active, c)
				go func() {
					for _, done := range before {
						<-done
					}
					d.deliver(ctx, q, sender, time.Now, c)
					close(c.done)
					finished <- c
				}()
				continue
			}
			poll = time.After(dispatchIdle)
		}
		select {
		case <-ctx.Done():
			return
		case c := <-finished:
			i := slices.Index(active, c)
			active = slices.Delete(active, i, i+1)
		case <-poll:
		}
	}
}

func (d *dispatcher) dependencies(c *claim, active []*claim) []<-chan struct{} {
	var before []<-chan struct{}
	for _, prev := range active {
		if c.follows(prev) {
			before = append(before, prev.done)
		} else if prev.job.Receiver == c.job.Receiver && d.delay(c.job.Receiver) > 0 {
			before = append(before, prev.admitted)
		}
	}
	return before
}

func (d *dispatcher) claim(ctx context.Context, q Queue, now func() time.Time, active int) *claim {
	if ctx.Err() != nil {
		return nil
	}
	stagger := d.gossip.stagger()
	lease := dispatchLease + stagger + time.Duration(active)*sendTimeout
	d.mu.Lock()
	start := now()
	j, ok, err := q.Claim(ctx, start, lease)
	d.mu.Unlock()
	if err != nil || !ok || ctx.Err() != nil {
		return nil
	}
	c := &claim{job: j, start: start, lease: lease, stagger: stagger}
	c.done = make(chan struct{})
	c.admitted = make(chan struct{})
	if d.gossip != nil {
		c.key, c.opposite = deliveryKeys(j)
		if c.key != "" && d.gossip.delivered(c.key, c.opposite, j, start) {
			c.stagger = 0
		}
	}
	return c
}

// A receiver's next claim waits for admission, a group's next claim for Finish.
func (d *dispatcher) admit(ctx context.Context, now func() time.Time, c *claim) (time.Duration, bool) {
	defer close(c.admitted)
	j := c.job
	d.mu.Lock()
	next := d.next[j.Receiver]
	d.mu.Unlock()
	at := now()
	if wait := max(next.Sub(at), c.start.Add(c.stagger).Sub(at)); wait > 0 {
		select {
		case <-ctx.Done():
			return 0, false
		case <-time.After(wait):
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.current != nil {
		current, err := d.current(ctx, j, now())
		if err != nil || !current {
			return 0, false
		}
	}
	at = now()
	timeout := min(sendTimeout, c.lease-at.Sub(c.start))
	if timeout <= 0 || ctx.Err() != nil {
		return 0, false
	}
	delivered := c.key != "" && d.gossip.delivered(c.key, c.opposite, j, c.start)
	// A receipt arriving during the stagger consumed a slot on the sending peer.
	if interval := d.delay(j.Receiver); interval > 0 && (!delivered || c.stagger > 0) {
		d.next[j.Receiver] = at.Add(interval)
	}
	if delivered {
		return 0, true
	}
	return timeout, true
}

func (d *dispatcher) deliver(ctx context.Context, q Queue, sender Sender, now func() time.Time, c *claim) bool {
	j := c.job
	outcome := "failed"
	if j.Mode != d.mode || sender == nil || j.Attempts > j.AttemptLimit() {
		close(c.admitted)
	} else if timeout, ok := d.admit(ctx, now, c); !ok {
		return false
	} else if timeout == 0 {
		outcome = "delivered"
	} else {
		sendCtx, cancel := context.WithTimeout(ctx, timeout)
		err := sender.Send(sendCtx, j)
		cancel()
		switch {
		case err == nil:
			outcome = "delivered"
			if c.key != "" {
				d.gossip.record(c.key, j, now())
			}
		case !errors.Is(err, ErrPermanent):
			if j.Attempts < j.AttemptLimit() {
				outcome = "retry"
			}
			j.Uncertain = true
			if retry, ok := errors.AsType[*RetryAfterError](err); ok && retry != nil {
				j.RetryAfter = max(0, retry.Delay)
				j.Uncertain = retry.Uncertain
			} else if retry, ok := errors.AsType[RetryAfterError](err); ok {
				j.RetryAfter = max(0, retry.Delay)
				j.Uncertain = retry.Uncertain
			}
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return q.Finish(ctx, j, now(), outcome) == nil
}
