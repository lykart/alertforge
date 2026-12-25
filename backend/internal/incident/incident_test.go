package incident

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func sample(now time.Time) *Group {
	return &Group{
		GroupID: "group", Rule: "hosts", Version: "v1", Labels: map[string]string{"host": "test"},
		Members: []Member{
			{OccurrenceID: "b", Sequence: 2, Severity: "warning", ObservedAt: now},
			{OccurrenceID: "a", Sequence: 1, Severity: "info", ObservedAt: now},
		},
	}
}

func restart(t *testing.T, i Incident) Incident {
	t.Helper()
	data, err := json.Marshal(i)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(`"deadline"`)) == i.Deadline.IsZero() {
		t.Fatalf("unexpected deadline encoding: %s", data)
	}
	var restored Incident
	if err := json.Unmarshal(data, &restored); err != nil || !reflect.DeepEqual(i, restored) {
		t.Fatalf("restart: %+v, %v", restored, err)
	}
	return restored
}

func TestWaitAndRecovery(t *testing.T) {
	start := time.Unix(100, 0).UTC()
	g := sample(start)
	s := Settings{Wait: 5 * time.Second, StableFor: 3 * time.Second}
	var prev *Incident
	for _, step := range []struct {
		second   int
		group    *Group
		state    string
		deadline int
		changed  bool
	}{
		{0, g, "pending", 5, true},
		{4, g, "pending", 5, false},
		{5, g, "active", 0, true},
		{6, nil, "recovering", 9, true},
		{7, nil, "recovering", 9, false},
		{8, g, "active", 0, true},
		{9, nil, "recovering", 12, true},
		{12, nil, "resolved", 0, true},
		{13, nil, "resolved", 0, false},
	} {
		now := start.Add(time.Duration(step.second) * time.Second)
		got, reason := Advance(prev, step.group, now, s)
		var deadline time.Time
		if step.deadline != 0 {
			deadline = start.Add(time.Duration(step.deadline) * time.Second)
		}
		if got.State != step.state || got.Deadline != deadline || (reason != "") != step.changed ||
			got.CreatedAt != start || got.Severity != "warning" || !slices.Equal(got.Members, g.snapshot().Members) {
			t.Fatalf("at %d: %+v (%s)", step.second, got, reason)
		}
		if step.changed && got.UpdatedAt != now || !step.changed && !reflect.DeepEqual(*prev, got) {
			t.Fatalf("unexpected update at %d", step.second)
		}
		restored := restart(t, got)
		prev = &restored
	}
}

func TestCancellationAndImmediateLifecycle(t *testing.T) {
	now := time.Unix(100, 0)
	g := sample(now)
	s := Settings{Wait: time.Minute}
	pending, _ := Advance(nil, g, now, s)
	cancelled, reason := Advance(&pending, nil, now.Add(time.Second), s)
	if reason != "cancelled" || cancelled.State != "resolved" || !cancelled.Deadline.IsZero() {
		t.Fatal(cancelled, reason)
	}
	now = now.Add(2 * time.Second)
	active, _ := Advance(&cancelled, g, now, Settings{})
	replayed, _ := Advance(nil, g, now.UTC(), Settings{})
	id, err := uuid.Parse(active.ID)
	if err != nil || id.Version() != 5 || active.ID != replayed.ID || active.ID == pending.ID || active.State != "active" {
		t.Fatal(active)
	}
	end, reason := Advance(&active, nil, now, Settings{})
	if end.State != "resolved" || reason == "" || !slices.Equal(end.Members, active.Members) {
		t.Fatal(end, reason)
	}
}

func TestMemberUpdates(t *testing.T) {
	now := time.Unix(100, 0)
	g := sample(now)
	i, _ := Advance(nil, g, now, Settings{})
	if g.Members[0].OccurrenceID != "b" {
		t.Fatal("input reordered")
	}
	slices.Reverse(g.Members)
	if _, reason := Advance(&i, g, now, Settings{}); reason != "" {
		t.Fatal(reason)
	}
	g.Members[0].Sequence++
	next, reason := Advance(&i, g, now, Settings{})
	if reason == "" || next.Members[0].Sequence != 2 || i.Members[0].Sequence != 1 {
		t.Fatal(next, reason)
	}
	next.Labels["host"] = "other"
	next.Members[0].Sequence++
	if g.Labels["host"] != "test" || i.Labels["host"] != "test" || g.Members[0].Sequence != 2 {
		t.Fatal("shared snapshot")
	}
	for _, level := range []string{"critical", "info", "unknown"} {
		g.Members[0].Severity = level
		g.Members[1].Severity = "other"
		i, reason = Advance(&i, g, now, Settings{})
		if reason == "" || i.Severity != level {
			t.Fatal(i, reason)
		}
	}
}

func TestRollingFlapping(t *testing.T) {
	start := time.Unix(100, 0).UTC()
	s := Settings{StableFor: time.Minute, FlapWindow: 5 * time.Second, FlapTransitions: 3}
	g := sample(start)
	i, _ := Advance(nil, g, start, s)
	for sec := 1; sec <= 10; sec++ {
		var present *Group
		if sec%2 == 0 {
			present = g
		}
		i, _ = Advance(&i, present, start.Add(time.Duration(sec)*time.Second), s)
		if i.Flapping != (sec >= 3) || len(i.Transitions) != min(sec, 3) {
			t.Fatalf("at %d: %+v", sec, i)
		}
		i = restart(t, i)
	}
	if _, reason := Advance(&i, g, start.Add(12*time.Second), s); reason != "" {
		t.Fatal(reason)
	}
	next, reason := Advance(&i, g, start.Add(13*time.Second), s)
	if next.Flapping || reason == "" || len(next.Transitions) != 2 || len(i.Transitions) != 3 {
		t.Fatal(next, reason)
	}
	if _, reason := Advance(&next, g, start.Add(13*time.Second), s); reason != "" {
		t.Fatal(reason)
	}
}
