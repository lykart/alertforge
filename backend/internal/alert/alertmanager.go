package alert

import (
	"errors"
	"maps"
	"time"
)

// ApplyAlertmanager uses the v0.35.1 provider's asymmetric overlap test.
// ReportedStart identifies compatible heads, including terminal snapshots.
func ApplyAlertmanager(current *Occurrence, input Observation, implicitEnd bool) (Result, error) {
	if input.StartsAt.IsZero() {
		input.StartsAt = input.ObservedAt
		if input.Status == Resolved {
			input.StartsAt = input.EndsAt
		}
	}
	o, err := input.normalize(DefaultResolveTimeout)
	if err != nil {
		return Result{}, err
	}
	start := o.ReportedStart.UTC()
	if start.IsZero() {
		start = o.StartsAt
	}
	end := o.ValidUntil
	if o.Status == Resolved {
		end = o.EndsAt
	}
	if start.After(end) {
		return Result{}, errors.New("reported start after end")
	}
	result := firstObservation(o)
	next := &result.Current
	next.ReportedStart, next.ImplicitEnd = start, implicitEnd
	if current == nil {
		return result, nil
	}
	prev := *current
	if prev.Fingerprint != o.Fingerprint {
		return Result{}, errors.New("observation belongs to another identity")
	}
	if o.ObservedAt.Before(prev.LastSeenAt) {
		return Result{Current: prev, Change: Unchanged}, nil
	}
	oldStart, oldEnd := prev.APIStart(), prev.ValidUntil
	if prev.Status != Firing {
		oldEnd = prev.EndsAt
	}
	inside := func(t time.Time) bool { return t.After(oldStart) && t.Before(oldEnd) }
	if inside(start) || inside(end) {
		if oldStart.Before(start) {
			next.ReportedStart = oldStart
		}
		if oldEnd.After(end) {
			if o.Status == Firing && !prev.ImplicitEnd {
				next.ValidUntil = oldEnd
			} else if o.Status == Resolved && !oldEnd.After(o.ObservedAt) {
				next.EndsAt = oldEnd
			}
		}
	}

	// A backdated start may extend the wire interval without rekeying history.
	// A close before the native anchor cannot be recorded against that ID.
	separate := !next.ReportedStart.Before(oldEnd) && !next.ReportedStart.Equal(oldStart)
	if (separate && next.StartsAt.After(prev.StartsAt)) || (o.Status == Resolved && next.EndsAt.Before(prev.StartsAt)) {
		if prev.Status == Firing {
			if !prev.ValidUntil.After(o.ObservedAt) {
				prev.close(Expired, prev.ValidUntil)
			} else if next.StartsAt.After(prev.StartsAt) {
				prev.close(Superseded, next.StartsAt)
			} else {
				prev.close(Superseded, o.ObservedAt)
			}
			prev.ImplicitEnd = false
			result.Previous = &prev
		}
		// A later replacement can return to an ID already present in history.
		next.Revision = prev.Revision + 1
		return result, nil
	}
	next.StartsAt, next.FirstSeenAt = prev.StartsAt, prev.FirstSeenAt
	next.Revision = prev.Revision + 1
	result.Change = AlertmanagerChange(prev, *next)
	return result, nil
}

// AlertmanagerChange classifies two snapshots of the same native period.
func AlertmanagerChange(prev, next Occurrence) Change {
	switch {
	case next.Status == Resolved && prev.Status == Firing:
		return Closed
	case next.Status == Resolved:
		if prev.Status == Resolved && next.EndsAt.Equal(prev.EndsAt) && maps.Equal(next.Annotations, prev.Annotations) {
			return Renewed
		}
		return Corrected
	case prev.Status != Firing:
		return Restored
	case !maps.Equal(next.Annotations, prev.Annotations):
		return Updated
	default:
		return Renewed
	}
}
