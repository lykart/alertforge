package alert

import (
	"errors"
	"maps"
	"time"
)

// Apply takes the latest known period, including its terminal state after closure.
// EarlierPeriod lets the caller route late resolutions to historical state.
func Apply(current *Occurrence, input Observation, timeout time.Duration) (Result, error) {
	o, err := input.normalize(timeout)
	if err != nil {
		return Result{}, err
	}
	if current == nil {
		return firstObservation(o), nil
	}
	if current.Fingerprint != o.Fingerprint {
		return Result{}, errors.New("observation belongs to another identity")
	}
	next := *current
	if o.StartsAt.Before(next.StartsAt) {
		return Result{Current: next, Change: EarlierPeriod}, nil
	}
	if o.ObservedAt.Before(next.LastSeenAt) {
		return Result{Current: next, Change: Unchanged}, nil
	}
	if o.StartsAt.After(next.StartsAt) {
		result := firstObservation(o)
		if next.Status == Firing {
			previous := next
			if o.StartsAt.Before(next.ValidUntil) {
				previous.close(Superseded, o.StartsAt)
			} else {
				previous.close(Expired, next.ValidUntil)
			}
			result.Previous = &previous
		}
		return result, nil
	}
	if next.Status == Resolved {
		return Result{Current: next, Change: Unchanged}, nil
	}
	if o.Status == Resolved {
		change := Closed
		if next.Status != Firing {
			change = Corrected
		}
		next.LastSeenAt = o.ObservedAt
		next.Annotations = maps.Clone(o.Annotations)
		next.close(Resolved, o.EndsAt)
		return Result{Current: next, Change: change}, nil
	}
	return renew(next, o), nil
}

func firstObservation(o Observation) Result {
	change := Opened
	if o.Status == Resolved {
		change = Closed
	}
	current := Occurrence{
		Fingerprint: o.Fingerprint,
		StartsAt:    o.StartsAt,
		FirstSeenAt: o.ObservedAt,
		LastSeenAt:  o.ObservedAt,
		Status:      o.Status,
		ValidUntil:  o.ValidUntil,
		EndsAt:      o.EndsAt,
		Annotations: maps.Clone(o.Annotations),
		Revision:    1,
	}
	if o.Status == Firing {
		current.GeneratorURL = o.GeneratorURL
		current.ReportedStart = o.ReportedStart
	}
	return Result{Current: current, Change: change}
}

func renew(next Occurrence, o Observation) Result {
	if next.Status == Superseded || o.ValidUntil.Before(next.ValidUntil) ||
		(next.Status == Expired && !o.ValidUntil.After(next.EndsAt)) {
		return Result{Current: next, Change: Unchanged}
	}
	change := Renewed
	if !maps.Equal(next.Annotations, o.Annotations) {
		next.Annotations = maps.Clone(o.Annotations)
		change = Updated
	}
	if next.Status == Expired {
		next.Status = Firing
		next.EndsAt = time.Time{}
		change = Restored
	}
	earlier := !next.ReportedStart.IsZero() && o.ReportedStart.Before(next.ReportedStart)
	if !earlier && change == Renewed && o.ObservedAt.Equal(next.LastSeenAt) && o.ValidUntil.Equal(next.ValidUntil) &&
		o.GeneratorURL == next.GeneratorURL {
		return Result{Current: next, Change: Unchanged}
	}
	next.GeneratorURL = o.GeneratorURL
	if earlier {
		next.ReportedStart = o.ReportedStart
	}
	next.LastSeenAt = o.ObservedAt
	next.ValidUntil = o.ValidUntil
	next.Revision++
	return Result{Current: next, Change: change}
}

// Expire checks the current lease, not the deadline of a possibly stale timer.
func Expire(current Occurrence, now time.Time) (Occurrence, bool) {
	if current.Status != Firing || now.Before(current.ValidUntil) {
		return current, false
	}
	reported := current.ReportedStart
	current.close(Expired, current.ValidUntil)
	current.ReportedStart = reported
	current.ImplicitEnd = false
	return current, true
}

func (o *Occurrence) close(status Status, at time.Time) {
	o.GeneratorURL = ""
	o.ReportedStart = time.Time{}
	o.Status = status
	o.EndsAt = at
	o.ValidUntil = time.Time{}
	o.Revision++
}
