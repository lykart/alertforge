package alert

import "time"

type Status string

const (
	Firing     Status = "firing"
	Resolved   Status = "resolved"
	Expired    Status = "expired"
	Superseded Status = "superseded"
)

// Occurrence is a snapshot of one source period. Treat its annotations as immutable.
type Occurrence struct {
	Fingerprint   Fingerprint
	StartsAt      time.Time
	ReportedStart time.Time `json:",omitzero"`
	ImplicitEnd   bool      `json:",omitempty"`
	FirstSeenAt   time.Time
	LastSeenAt    time.Time
	ValidUntil    time.Time
	EndsAt        time.Time
	Status        Status
	Annotations   map[string]string
	GeneratorURL  string `json:",omitempty"`
	Revision      uint64
}

// APIStart preserves the sender's clock without using it as a future period ID.
func (o Occurrence) APIStart() time.Time {
	if !o.ReportedStart.IsZero() {
		return o.ReportedStart
	}
	return o.StartsAt
}

type Change string

const (
	Unchanged     Change = "unchanged"
	EarlierPeriod Change = "earlier_period"
	Opened        Change = "opened"
	Renewed       Change = "renewed"
	Updated       Change = "updated"
	Closed        Change = "closed"
	Restored      Change = "restored"
	Corrected     Change = "corrected"
)

// Result.Previous is set only when a new period also ends an active one.
// Persist both snapshots together, in Previous then Current order.
type Result struct {
	Previous *Occurrence
	Current  Occurrence
	Change   Change
}
