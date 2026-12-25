package notification

import (
	"context"
	"errors"
	"maps"
	"testing"
	"testing/synctest"
	"time"
)

func gossipJob() Job {
	return Job{
		ID: "local", Mode: "live", Route: "default", Receiver: "ops", Integration: "webhook/0",
		Target: "incident", Action: "open", RepeatInterval: time.Minute,
		Payload: []byte(`{"alerts":[{"labels":{"incident_id":"abc","rule":"Lag"},"startsAt":"2026-01-01T00:00:00Z"},{"labels":{"rule":"Errors"}}],"groupLabels":{"incident_id":"abc"}}`),
	}
}

func TestGossipKey(t *testing.T) {
	j := gossipJob()
	key, _ := deliveryKeys(j)
	j.ID, j.GroupID, j.Sequence = "remote", "other", 42
	j.Subjects = []Subject{{ID: "different", Sequence: 5}}
	j.CreatedAt = time.Unix(42, 0)
	j.Payload = []byte(`{"alerts":[{"labels":{"rule":"Errors"}},{"labels":{"rule":"Lag","incident_id":"xyz"},"endsAt":"2026-02-01T00:00:00Z"}],"groupLabels":{"incident_id":"xyz"}}`)
	if remote, _ := deliveryKeys(j); key == "" || remote != key {
		t.Fatal("replica-local fields or alert order changed the key")
	}
	for _, change := range []func(*Job){
		func(j *Job) { j.Action = "resolved" },
		func(j *Job) { j.Version = "v2" },
		func(j *Job) { j.Subjects = []Subject{{SourceID: "different"}} },
		func(j *Job) { j.Route = "secondary" },
		func(j *Job) { j.Receiver = "other" },
		func(j *Job) { j.Integration = "webhook/1" },
		func(j *Job) { j.Payload = []byte(`{"alerts":[{"labels":{"rule":"Lag"}}]}`) },
	} {
		other := j
		change(&other)
		if distinct, _ := deliveryKeys(other); distinct == key {
			t.Fatal("distinct notifications shared a key")
		}
	}
}

func TestGossipMixedUpdate(t *testing.T) {
	j := gossipJob()
	j.Action = "update"
	j.Payload = []byte(`{"alerts":[{"labels":{"rule":"Lag"}},{"labels":{"rule":"Errors"},"endsAt":"2026-01-01T00:00:00Z"}]}`)
	key, _ := deliveryKeys(j)
	j.Payload = []byte(`{"alerts":[{"labels":{"rule":"Errors"},"endsAt":"2026-01-01T00:00:01Z"},{"labels":{"rule":"Lag"}}]}`)
	if other, _ := deliveryKeys(j); key == "" || other != key {
		t.Fatal("local resolution time changed the receipt")
	}
	j.Payload = []byte(`{"alerts":[{"labels":{"rule":"Lag"},"endsAt":"2026-01-01T00:00:00Z"},{"labels":{"rule":"Errors"}}]}`)
	if other, _ := deliveryKeys(j); other == key {
		t.Fatal("different resolved members shared a receipt")
	}
}

func TestGossipDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		members := func() []string { return []string{"c", "a", "b", "a"} }
		first := NewGossip("a", 20*time.Second, members)
		last := NewGossip("c", 20*time.Second, members)
		start := time.Now()
		q := liveQueue{{job: gossipJob()}}
		calls := 0
		send := dispatchSender(func(context.Context, Job) error { calls++; return nil })
		d := dispatcher{mode: "live", gossip: last, current: q.Current}
		done := make(chan bool, 1)
		go func() { done <- d.dispatchOne(t.Context(), q, send, time.Now) }()
		synctest.Wait()
		if calls != 0 || !q[0].expires.After(start.Add(40*time.Second+sendTimeout)) {
			t.Fatal("rank delay missing or not covered by lease")
		}
		leader := dispatcher{mode: "live", gossip: first}
		if !leader.dispatchOne(t.Context(), &dispatchQueue{job: gossipJob()}, send, time.Now) || calls != 1 {
			t.Fatal("first peer did not send")
		}
		if err := last.Merge(first.Snapshot(), time.Now()); err != nil {
			t.Fatal(err)
		}
		if !<-done || calls != 1 || q[0].job.Status != "delivered" || q[0].finished.Sub(start) != 40*time.Second {
			t.Fatal("peer receipt during stagger did not suppress delivery")
		}
		if !maps.Equal(first.Snapshot(), last.Snapshot()) {
			t.Fatal("duplicate extended the receipt")
		}
	})
}

func TestGossipStaggerAcrossReceiverQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		g := NewGossip("b", 2*time.Second, func() []string { return []string{"a", "b"} })
		var q liveQueue
		var keys []string
		for _, name := range []string{"first", "second", "third"} {
			j := gossipJob()
			j.ID, j.Route, j.GroupID, j.CreatedAt = name, name, name, time.Now()
			key, _ := deliveryKeys(j)
			keys = append(keys, key)
			q = append(q, dispatchQueue{job: j})
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			RunLiveWithIntervals(ctx, q, dispatchSender(func(_ context.Context, j Job) error {
				t.Errorf("backup overtook the rate-limited sender: %s", j.ID)
				return nil
			}), time.Second, g, nil)
		}()
		synctest.Wait()
		time.Sleep(300 * time.Millisecond)
		for i, key := range keys {
			g.record(key, q[i].job, time.Now())
			time.Sleep(time.Second)
		}
		time.Sleep(time.Second)
		cancel()
		<-done
		for _, row := range q {
			if row.job.Status != "delivered" {
				t.Fatalf("incomplete job %s", row.job.ID)
			}
		}
	})
}

func TestGossipWait(t *testing.T) {
	for _, cancelWait := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			q := liveQueue{{job: gossipJob()}}
			g := NewGossip("b", time.Minute, func() []string { return []string{"a"} })
			start := time.Now()
			d := dispatcher{mode: "live", gossip: g, current: func(_ context.Context, _ Job, at time.Time) (bool, error) {
				return at.Before(start.Add(time.Second)), nil
			}}
			done := make(chan bool, 1)
			sender := dispatchSender(func(context.Context, Job) error { t.Error("unexpected send"); return nil })
			go func() { done <- d.dispatchOne(ctx, q, sender, time.Now) }()
			synctest.Wait()
			if cancelWait {
				cancel()
			}
			if <-done || len(g.Snapshot()) != 0 || cancelWait && !time.Now().Equal(start) {
				t.Fatal("ignored invalidation or cancellation")
			}
		})
	}
}

func TestGossipRetryAndRepeat(t *testing.T) {
	at := time.Unix(100, 0)
	now := func() time.Time { return at }
	g := NewGossip("a", 0, nil)
	d := dispatcher{mode: "live", gossip: g}
	j := gossipJob()
	j.Action, j.CreatedAt = "repeat", at
	q := &dispatchQueue{job: j}
	calls := 0
	sender := dispatchSender(func(context.Context, Job) error {
		calls++
		if calls == 1 {
			return errors.New("unavailable")
		}
		return nil
	})
	if !d.dispatchOne(t.Context(), q, sender, now) || q.job.Status != "retry" || len(g.Snapshot()) != 0 {
		t.Fatal("failure suppressed retry")
	}
	at = q.expires
	if !d.dispatchOne(t.Context(), q, sender, now) || calls != 2 || len(g.Snapshot()) != 1 {
		t.Fatal("retry did not publish success")
	}
	for i, delta := range []time.Duration{time.Minute - 1, time.Minute} {
		at = j.CreatedAt.Add(delta)
		next := &dispatchQueue{job: j}
		next.job.CreatedAt = at
		if !d.dispatchOne(t.Context(), next, sender, now) || calls != 2+i {
			t.Fatalf("unexpected sends at %v: %d", delta, calls)
		}
	}
}

func TestGossipReopen(t *testing.T) {
	g := NewGossip("a", 0, nil)
	d := dispatcher{mode: "live", gossip: g}
	at := time.Unix(100, 0)
	calls := 0
	send := dispatchSender(func(context.Context, Job) error { calls++; return nil })
	for _, action := range []string{"open", "open", "resolved", "open", "resolved"} {
		j := gossipJob()
		j.Action, j.CreatedAt = action, at
		if !d.dispatchOne(t.Context(), &dispatchQueue{job: j}, send, func() time.Time { return at }) {
			t.Fatal("dispatch failed")
		}
		at = at.Add(time.Millisecond)
	}
	if calls != 4 {
		t.Fatalf("got %d deliveries, want 4", calls)
	}
}

func TestGossipAlertPeriodsAndUnmute(t *testing.T) {
	g := NewGossip("a", 0, nil)
	d := dispatcher{mode: "live", gossip: g}
	at := time.Unix(100, 0)
	calls := 0
	send := dispatchSender(func(context.Context, Job) error { calls++; return nil })
	j := gossipJob()
	j.Target, j.RepeatInterval = "alert", time.Hour
	j.Payload = []byte(`{"alerts":[{"labels":{"alertname":"Lag"},"startsAt":"2026-01-01T00:00:00Z"}]}`)
	dispatch := func(action string) {
		t.Helper()
		j.Action, j.CreatedAt = action, at
		if !d.dispatchOne(t.Context(), &dispatchQueue{job: j}, send, func() time.Time { return at }) {
			t.Fatal("dispatch failed")
		}
		at = at.Add(time.Millisecond)
	}
	dispatch("open")
	dispatch("resolved")
	dispatch("open")
	j.Payload = []byte(`{"alerts":[{"labels":{"alertname":"Lag"},"startsAt":"2026-01-01T00:00:01Z"}]}`)
	dispatch("open")
	dispatch("update")
	at = at.Add(time.Second)
	dispatch("open")
	dispatch("update")
	if calls != 7 {
		t.Fatalf("suppressed a new period or unmute: %d deliveries", calls)
	}
}

func TestGossipLateUnmute(t *testing.T) {
	g := NewGossip("b", 2*time.Second, nil)
	at := time.Unix(100, 0)
	j := gossipJob()
	j.Action, j.CreatedAt, j.RepeatInterval, j.UnmutedBy = "open", at, time.Hour, "silence:a"
	key, opposite := deliveryKeys(j)
	g.record(key, j, at)
	j.CreatedAt = at.Add(15 * time.Second)
	if !g.delivered(key, opposite, j, j.CreatedAt) {
		t.Fatal("late rejoin repeated an acknowledged unmute")
	}
	j.UnmutedBy = "silence:b"
	key, opposite = deliveryKeys(j)
	if g.delivered(key, opposite, j, j.CreatedAt) {
		t.Fatal("another silence was suppressed")
	}
}

func TestGossipMerge(t *testing.T) {
	g := NewGossip("a", 0, nil)
	now := time.Unix(1_800_000_000, 0).UTC()
	key, _ := deliveryKeys(gossipJob())
	for _, at := range []time.Time{now, now.Add(-time.Hour)} {
		if err := g.Merge(map[string]time.Time{key: at}, now); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := g.Snapshot()
	delete(snapshot, key)
	if g.Merge(map[string]time.Time{key: now.Add(time.Second), "bad": now}, now) == nil ||
		g.Merge(map[string]time.Time{key: now.Add(time.Hour)}, now) == nil ||
		!g.Snapshot()[key].Equal(now) {
		t.Fatal("snapshot mutation or stale/invalid merge changed receipt")
	}
	if err := g.Merge(nil, now.Add(retention)); err != nil || len(g.Snapshot()) != 0 {
		t.Fatal("expired receipt retained")
	}
	if err := g.Merge(map[string]time.Time{key: now.Add(5 * time.Second)}, now); err != nil {
		t.Fatal(err)
	}
	if g.delivered(key, "", gossipJob(), now) {
		t.Fatal("clock skew extended the suppression window")
	}
}
