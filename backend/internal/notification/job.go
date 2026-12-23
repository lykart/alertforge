package notification

import (
	"encoding/json"
	"time"
)

const MaxAttempts = 6

func Backoff(attempt int) time.Duration {
	return time.Second << min(max(attempt-1, 0), MaxAttempts-2)
}

type Batch struct {
	SuppressionDue time.Time
	At             time.Time
	Reset          bool
	Invalidate     []string
	Jobs           []Job
}

type Job struct {
	Sequence    int64           `json:"sequence"`
	ID          string          `json:"id"`
	Version     string          `json:"version"`
	GroupID     string          `json:"groupId"`
	Route       string          `json:"route"`
	Receiver    string          `json:"receiver"`
	Integration string          `json:"integration,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
	Destination string          `json:"destination,omitempty"`
	Target      string          `json:"target"`
	Action      string          `json:"action"`
	Reason      string          `json:"reason"`
	Mode        string          `json:"mode"`
	Status      string          `json:"status"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
	DueAt       time.Time       `json:"dueAt,omitzero"`
	Attempts    int             `json:"attempts"`
	RetryAfter  time.Duration   `json:"-"`
	History     []Attempt       `json:"history"`
	Subjects    []Subject       `json:"subjects"`
}

type Attempt struct {
	Number  int       `json:"number"`
	At      time.Time `json:"at"`
	Outcome string    `json:"outcome"`
}

type Subject struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	SourceID string `json:"sourceId"`
	Sequence int64  `json:"sequence"`
}
