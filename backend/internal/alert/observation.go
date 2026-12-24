package alert

import (
	"errors"
	"time"
)

const DefaultResolveTimeout = 5 * time.Minute

// OpenEnded represents an observation without a locally expiring lease.
func OpenEnded() time.Time { return time.Unix(0, 1<<63-1).UTC() }

// Observation separates a firing lease from an explicit resolution.
type Observation struct {
	Fingerprint   Fingerprint
	Status        Status
	StartsAt      time.Time
	ReportedStart time.Time `json:",omitzero"`
	ObservedAt    time.Time
	ValidUntil    time.Time
	EndsAt        time.Time
	Annotations   map[string]string
	GeneratorURL  string `json:",omitempty"`
}

func (o Observation) normalize(timeout time.Duration) (Observation, error) {
	o.StartsAt = o.StartsAt.UTC()
	o.ObservedAt = o.ObservedAt.UTC()
	o.ValidUntil = o.ValidUntil.UTC()
	o.EndsAt = o.EndsAt.UTC()
	if o.Fingerprint == (Fingerprint{}) {
		return Observation{}, errors.New("missing fingerprint")
	}
	if o.StartsAt.IsZero() || o.ObservedAt.IsZero() || o.StartsAt.After(o.ObservedAt) {
		return Observation{}, errors.New("expected start at or before observation")
	}
	switch o.Status {
	case Firing:
		if !o.EndsAt.IsZero() {
			return Observation{}, errors.New("firing observation cannot have an end time")
		}
		if o.ValidUntil.IsZero() {
			if timeout <= 0 {
				return Observation{}, errors.New("missing positive resolve timeout")
			}
			o.ValidUntil = o.ObservedAt.Add(timeout)
		}
		if !o.ValidUntil.After(o.ObservedAt) {
			return Observation{}, errors.New("firing lease must extend past observation")
		}
	case Resolved:
		if !o.ValidUntil.IsZero() || o.EndsAt.IsZero() || o.EndsAt.Before(o.StartsAt) || o.EndsAt.After(o.ObservedAt) {
			return Observation{}, errors.New("expected resolution between start and observation without a lease")
		}
	default:
		return Observation{}, errors.New("expected firing or resolved observation")
	}
	return o, nil
}
