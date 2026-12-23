package alert

import (
	"reflect"
	"testing"
	"time"
)

func TestHeartbeatJournal(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var current *Occurrence
	openings := 0
	for i := 0; i < 1440; i++ {
		now := start.Add(time.Duration(i) * time.Minute)
		result, err := Apply(current, Observation{
			Fingerprint: Fingerprint{1},
			Status:      Firing,
			StartsAt:    start,
			ObservedAt:  now,
			ValidUntil:  now.Add(5 * time.Minute),
		}, 0)
		if err != nil {
			t.Fatalf("heartbeat %d: %v", i, err)
		}
		if result.Change == Opened {
			openings++
		}
		if i == 0 && result.Current.Revision != 1 {
			t.Fatalf("initial revision = %d, want 1", result.Current.Revision)
		}
		if i > 0 && result.Change != Renewed {
			t.Fatalf("heartbeat %d: change = %v, want Renewed", i, result.Change)
		}
		current = &result.Current
	}
	if openings != 1 {
		t.Fatalf("opening records = %d, want 1", openings)
	}
}

func TestReplayDeterministic(t *testing.T) {
	start := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	first := Observation{
		Fingerprint: Fingerprint{1},
		Status:      Firing,
		StartsAt:    start,
		ObservedAt:  start,
		ValidUntil:  start.Add(5 * time.Minute),
	}
	renewal := first
	renewal.ObservedAt = start.Add(time.Minute)
	renewal.ValidUntil = start.Add(6 * time.Minute)

	replay := func() ([]Result, Occurrence) {
		t.Helper()
		var current *Occurrence
		var results []Result
		for _, obs := range []Observation{first, first, renewal} {
			result, err := Apply(current, obs, 0)
			if err != nil {
				t.Fatalf("apply: %v", err)
			}
			results = append(results, result)
			current = &results[len(results)-1].Current
		}
		if results[0].Change != Opened || results[1].Change != Unchanged || results[2].Change != Renewed {
			t.Fatalf("unexpected replay changes: %v, %v, %v", results[0].Change, results[1].Change, results[2].Change)
		}
		expired, ok := Expire(*current, renewal.ValidUntil.Add(time.Second))
		if !ok {
			t.Fatal("expected expiry after validity deadline")
		}
		return results, expired
	}
	firstResults, firstExpired := replay()
	secondResults, secondExpired := replay()
	if !reflect.DeepEqual(firstResults, secondResults) || !reflect.DeepEqual(firstExpired, secondExpired) {
		t.Fatal("replaying the same observations and expiry produced different results")
	}
}

func BenchmarkApplyHeartbeat(b *testing.B) {
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	obs := Observation{
		Fingerprint: Fingerprint{1},
		Status:      Firing,
		StartsAt:    start,
		ObservedAt:  start,
		ValidUntil:  start.Add(5 * time.Minute),
	}
	initial, err := Apply(nil, obs, 0)
	if err != nil {
		b.Fatal(err)
	}
	current := initial.Current
	b.ReportAllocs()
	for b.Loop() {
		obs.ObservedAt = obs.ObservedAt.Add(time.Second)
		obs.ValidUntil = obs.ValidUntil.Add(time.Second)
		result, err := Apply(&current, obs, 0)
		if err != nil {
			b.Fatal(err)
		}
		current = result.Current
	}
}

func FuzzApplyFiringIdempotent(f *testing.F) {
	f.Add(uint32(0), "example")
	f.Add(uint32(3600), "")
	f.Fuzz(func(t *testing.T, seconds uint32, annotation string) {
		start := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
		observed := start.Add(time.Duration(seconds) * time.Second)
		obs := Observation{
			Fingerprint: Fingerprint{1},
			Status:      Firing,
			StartsAt:    start,
			ObservedAt:  observed,
			ValidUntil:  observed.Add(5 * time.Minute),
			Annotations: map[string]string{"summary": annotation},
		}
		initial, err := Apply(nil, obs, 0)
		if err != nil {
			t.Fatalf("initial apply: %v", err)
		}
		before := initial.Current
		repeated, err := Apply(&initial.Current, obs, 0)
		if err != nil {
			t.Fatalf("repeat apply: %v", err)
		}
		if repeated.Change != Unchanged || !reflect.DeepEqual(before, repeated.Current) {
			t.Fatalf("repeat changed occurrence: change = %v", repeated.Change)
		}
	})
}
