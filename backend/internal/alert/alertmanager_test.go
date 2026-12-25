package alert

import (
	"testing"
	"time"
)

func TestAlertmanagerLeaseAndMetadata(t *testing.T) {
	now := time.Unix(1000, 123456789).UTC()
	o := Observation{Fingerprint: Fingerprint{1}, Status: Firing, ObservedAt: now,
		StartsAt: now.Add(-time.Minute), ValidUntil: now.Add(5 * time.Minute)}
	for _, implicit := range []bool{false, true} {
		first, err := ApplyAlertmanager(nil, o, implicit)
		if err != nil {
			t.Fatal(err)
		}
		update := o
		update.ObservedAt = now.Add(time.Second)
		update.ValidUntil = now.Add(time.Minute)
		update.Annotations = map[string]string{"summary": "new"}
		update.GeneratorURL = "https://example.invalid/new"
		got, err := ApplyAlertmanager(&first.Current, update, false)
		want := o.ValidUntil
		if implicit {
			want = update.ValidUntil
		}
		if err != nil || got.Change != Updated || !got.Current.ValidUntil.Equal(want) ||
			got.Current.GeneratorURL != update.GeneratorURL || !got.Current.LastSeenAt.Equal(update.ObservedAt) {
			t.Fatalf("implicit=%t: %+v %v", implicit, got, err)
		}
		stale, err := ApplyAlertmanager(&got.Current, o, false)
		if err != nil || stale.Change != Unchanged {
			t.Fatalf("stale update: %+v %v", stale, err)
		}
	}
}

func TestAlertmanagerFutureStartAndExpiry(t *testing.T) {
	now := time.Unix(1000, 123456789).UTC()
	start := now.Add(time.Minute)
	o := Observation{Fingerprint: Fingerprint{1}, Status: Firing, ObservedAt: now,
		ReportedStart: start, ValidUntil: start.Add(time.Minute)}
	first, err := ApplyAlertmanager(nil, o, false)
	if err != nil {
		t.Fatal(err)
	}
	expired, ok := Expire(first.Current, o.ValidUntil)
	if !ok {
		t.Fatal("expected expiry")
	}
	o.ReportedStart, o.StartsAt = time.Time{}, start
	o.ObservedAt, o.ValidUntil = o.ValidUntil, o.ValidUntil.Add(time.Minute)
	restore, err := ApplyAlertmanager(&expired, o, false)
	if err != nil || restore.Change != Restored || !restore.Current.StartsAt.Equal(now) ||
		!restore.Current.APIStart().Equal(start) {
		t.Fatalf("restore: %+v %v", restore, err)
	}
	o.Status, o.ValidUntil, o.EndsAt = Resolved, time.Time{}, o.ObservedAt
	closeResult, err := ApplyAlertmanager(&restore.Current, o, false)
	if err != nil || closeResult.Change != Closed || !closeResult.Current.StartsAt.Equal(now) {
		t.Fatalf("close: %+v %v", closeResult, err)
	}
	o.StartsAt = o.EndsAt
	o.Status, o.ValidUntil, o.EndsAt = Firing, o.ObservedAt.Add(time.Minute), time.Time{}
	next, err := ApplyAlertmanager(&closeResult.Current, o, false)
	if err != nil || next.Change != Opened || !next.Current.StartsAt.Equal(o.StartsAt) {
		t.Fatalf("touching boundary: %+v %v", next, err)
	}
}
