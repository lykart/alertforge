package alert

import (
	"reflect"
	"testing"
	"time"
)

func firingAt(start time.Time) Observation {
	return Observation{
		Fingerprint: Fingerprint{1}, Status: Firing,
		StartsAt: start, ObservedAt: start, ValidUntil: start.Add(5 * time.Minute),
	}
}

func apply(t *testing.T, current *Occurrence, obs Observation, want Change) Result {
	t.Helper()
	got, err := Apply(current, obs, DefaultResolveTimeout)
	if err != nil || got.Change != want {
		t.Fatalf("Apply: got %+v, %v; want %s", got, err, want)
	}
	if (want == Unchanged || want == EarlierPeriod) && !reflect.DeepEqual(got.Current, *current) {
		t.Fatalf("ignored observation changed state: %+v", got)
	}
	return got
}

func TestRenewal(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 123456789, time.FixedZone("test", 3600))
	obs := firingAt(start)
	obs.ValidUntil = time.Time{}
	obs.Annotations = map[string]string{"value": "80"}
	first := apply(t, nil, obs, Opened).Current
	if first.StartsAt != start.UTC() || first.ValidUntil != start.UTC().Add(5*time.Minute) {
		t.Fatalf("unexpected normalized times: %+v", first)
	}
	obs.Annotations["value"] = "90"
	obs.ObservedAt = start.Add(time.Minute)
	updated := apply(t, &first, obs, Updated).Current
	if first.Annotations["value"] != "80" || updated.Annotations["value"] != "90" ||
		updated.Revision != 2 || updated.FirstSeenAt != first.FirstSeenAt || updated.LastSeenAt != obs.ObservedAt.UTC() {
		t.Fatalf("unexpected annotation update: %+v -> %+v", first, updated)
	}
	if _, ok := Expire(updated, first.ValidUntil); ok {
		t.Fatal("stale timer expired a renewed lease")
	}
	obs.ValidUntil = first.ValidUntil
	obs.ObservedAt = start.Add(2 * time.Minute)
	obs.Annotations["value"] = "80"
	apply(t, &updated, obs, Unchanged)
	obs.ValidUntil = start.Add(time.Hour)
	obs.ObservedAt = start
	apply(t, &updated, obs, Unchanged)
}

func TestExplicitResolution(t *testing.T) {
	start := time.Unix(100, 0).UTC()
	obs := firingAt(start)
	first := apply(t, nil, obs, Opened).Current
	end := start.Add(time.Minute)
	resolution := Observation{
		Fingerprint: obs.Fingerprint, Status: Resolved, StartsAt: start,
		EndsAt: end, ObservedAt: end.Add(time.Second),
	}
	closed := apply(t, &first, resolution, Closed).Current
	if closed.Status != Resolved || closed.EndsAt != end || !closed.ValidUntil.IsZero() {
		t.Fatalf("unexpected resolution: %+v", closed)
	}
	resolution.ObservedAt = end.Add(time.Minute)
	apply(t, &closed, resolution, Unchanged)
	obs.ObservedAt = resolution.ObservedAt
	apply(t, &closed, obs, Unchanged)
	second := apply(t, &closed, firingAt(end.Add(30*time.Second)), Opened)
	if second.Previous != nil || second.Current.Revision != 1 {
		t.Fatalf("unexpected second period: %+v", second)
	}
	apply(t, &second.Current, resolution, EarlierPeriod)
	orphan := apply(t, nil, resolution, Closed).Current
	if orphan.FirstSeenAt != resolution.ObservedAt || orphan.EndsAt != end || orphan.Status != Resolved {
		t.Fatalf("lost resolution without prior firing: %+v", orphan)
	}
}

func TestExpiryAndCorrection(t *testing.T) {
	start := time.Unix(100, 0).UTC()
	obs := firingAt(start)
	active := apply(t, nil, obs, Opened).Current
	if _, ok := Expire(active, active.ValidUntil.Add(-time.Nanosecond)); ok {
		t.Fatal("early expiry")
	}
	expired, ok := Expire(active, active.ValidUntil)
	if !ok || expired.Status != Expired || expired.EndsAt != active.ValidUntil || expired.Revision != 2 {
		t.Fatalf("unexpected expiration: %+v", expired)
	}
	if _, ok := Expire(expired, active.ValidUntil.Add(time.Hour)); ok {
		t.Fatal("duplicate expiration")
	}
	apply(t, &expired, obs, Unchanged)
	obs.ObservedAt = expired.EndsAt.Add(time.Minute)
	obs.ValidUntil = obs.ObservedAt.Add(time.Minute)
	restored := apply(t, &expired, obs, Restored).Current
	if restored.Status != Firing || !restored.EndsAt.IsZero() || restored.FirstSeenAt != active.FirstSeenAt {
		t.Fatalf("unexpected restored period: %+v", restored)
	}
	obs.Status, obs.ValidUntil, obs.EndsAt = Resolved, time.Time{}, start.Add(time.Minute)
	corrected := apply(t, &expired, obs, Corrected).Current
	if corrected.EndsAt != obs.EndsAt || corrected.Status != Resolved {
		t.Fatalf("unexpected correction: %+v", corrected)
	}
}

func TestPeriodRollover(t *testing.T) {
	start := time.Unix(100, 0).UTC()
	first := apply(t, nil, firingAt(start), Opened).Current
	for _, tt := range []struct {
		gap    time.Duration
		status Status
	}{
		{time.Minute, Superseded},
		{5 * time.Minute, Expired},
		{time.Hour, Expired},
	} {
		t.Run(string(tt.status)+tt.gap.String(), func(t *testing.T) {
			next := firingAt(start.Add(tt.gap))
			result := apply(t, &first, next, Opened)
			prev := result.Previous
			if prev == nil || prev.Status != tt.status || prev.EndsAt.After(first.ValidUntil) ||
				prev.EndsAt.After(next.StartsAt) || result.Current.StartsAt != next.StartsAt || first.Status != Firing {
				t.Fatalf("incorrect rollover: %+v, previous %+v", result, prev)
			}
			late := Observation{Fingerprint: first.Fingerprint, StartsAt: start, Status: Resolved,
				ObservedAt: next.ObservedAt.Add(time.Minute), EndsAt: start.Add(30 * time.Second)}
			apply(t, &result.Current, late, EarlierPeriod)
			apply(t, prev, late, Corrected)
		})
	}
}

func TestInvalidObservation(t *testing.T) {
	start := time.Unix(100, 0).UTC()
	active := apply(t, nil, firingAt(start), Opened).Current
	for name, mutate := range map[string]func(*Observation){
		"wrong identity":            func(o *Observation) { o.Fingerprint = Fingerprint{2} },
		"no identity":               func(o *Observation) { o.Fingerprint = Fingerprint{} },
		"no start":                  func(o *Observation) { o.StartsAt = time.Time{} },
		"future start":              func(o *Observation) { o.StartsAt = start.Add(time.Second) },
		"missing lease and timeout": func(o *Observation) { o.ValidUntil = time.Time{} },
		"expired lease":             func(o *Observation) { o.ValidUntil = start },
		"ambiguous end":             func(o *Observation) { o.EndsAt = start },
		"invalid status":            func(o *Observation) { o.Status = Expired },
		"resolution before start": func(o *Observation) {
			o.Status, o.ValidUntil, o.EndsAt = Resolved, time.Time{}, start.Add(-time.Second)
		},
	} {
		t.Run(name, func(t *testing.T) {
			obs := firingAt(start)
			mutate(&obs)
			if _, err := Apply(&active, obs, 0); err == nil {
				t.Fatal("accepted invalid observation")
			}
		})
	}
}
