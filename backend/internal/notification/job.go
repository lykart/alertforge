package notification

import (
	"encoding/json"
	"errors"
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
	Prune          map[string]map[string]bool
	Jobs           []Job
}

type Job struct {
	FirstOpen      bool            `json:"firstOpen,omitempty"`
	UnmutedBy      string          `json:"unmutedBy,omitempty"`
	RepeatInterval time.Duration   `json:"repeatInterval,omitempty"`
	Sequence       int64           `json:"sequence"`
	ID             string          `json:"id"`
	Version        string          `json:"version"`
	GroupID        string          `json:"groupId"`
	Route          string          `json:"route"`
	Receiver       string          `json:"receiver"`
	Integration    string          `json:"integration,omitempty"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	Destination    string          `json:"destination,omitempty"`
	Target         string          `json:"target"`
	Action         string          `json:"action"`
	Reason         string          `json:"reason"`
	Mode           string          `json:"mode"`
	Status         string          `json:"status"`
	CreatedAt      time.Time       `json:"createdAt"`
	UpdatedAt      time.Time       `json:"updatedAt"`
	DueAt          time.Time       `json:"dueAt,omitzero"`
	Attempts       int             `json:"attempts"`
	RetryAfter     time.Duration   `json:"-"`
	History        []Attempt       `json:"history"`
	Subjects       []Subject       `json:"subjects"`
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

// Prune fences a claimed snapshot while preserving unrelated work and retry deadlines.
func (j *Job) Prune(stale map[string]bool, at time.Time) (bool, error) {
	if j.Action == "resolved" {
		return false, nil
	}
	var data struct {
		Alerts      []json.RawMessage `json:"alerts"`
		GroupLabels json.RawMessage   `json:"groupLabels"`
	}
	if err := json.Unmarshal(j.Payload, &data); err != nil {
		return false, err
	}
	if len(data.Alerts) != len(j.Subjects) {
		return false, errors.New("inconsistent notification payload")
	}
	n, firing := 0, 0
	for i, sub := range j.Subjects {
		var a struct{ EndsAt time.Time }
		if err := json.Unmarshal(data.Alerts[i], &a); err != nil {
			return false, err
		}
		if a.EndsAt.IsZero() {
			if stale[sub.ID] {
				continue
			}
			firing++
		}
		j.Subjects[n], data.Alerts[n] = sub, data.Alerts[i]
		n++
	}
	if n == len(j.Subjects) {
		return false, nil
	}
	j.UpdatedAt = at
	if n == 0 {
		if j.Status == "sending" {
			j.History = append(j.History, Attempt{Number: j.Attempts, At: at, Outcome: "obsolete"})
		}
		j.Status, j.DueAt = "obsolete", time.Time{}
		return true, nil
	}
	if firing == 0 {
		j.Action, j.Reason = "resolved", "Only resolved subjects remain in this delivery"
	}
	if j.Status == "sending" {
		j.History = append(j.History, Attempt{Number: j.Attempts, At: at, Outcome: "superseded"})
		j.Status, j.DueAt = "retry", at
	}
	j.Subjects, data.Alerts = j.Subjects[:n], data.Alerts[:n]
	payload, err := json.Marshal(data)
	j.Payload = payload
	return true, err
}
