package notification

import (
	"encoding/json"
	"errors"
	"time"
)

const (
	MaxAttempts       = 6
	MaxFiringAttempts = MaxAttempts + 2
)

func (j Job) AttemptLimit() int {
	if j.Mode == "live" && (j.Action == "open" || j.Action == "update" || j.Action == "repeat" || j.Action == "escalate") {
		return MaxFiringAttempts
	}
	return MaxAttempts
}

func Backoff(attempt int) time.Duration {
	return time.Second << min(max(attempt-1, 0), MaxAttempts)
}

type Batch struct {
	SuppressionDue time.Time
	At             time.Time
	Reset          bool
	Invalidate     []string
	Prune          map[string]map[string]bool
	Retain         map[string]map[string]bool
	Jobs           []Job
}

type Job struct {
	NewSubjects    []string        `json:"-"`
	Uncertain      bool            `json:"-"`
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

type IncidentMember struct {
	OccurrenceID string `json:"occurrenceId"`
	AlertName    string `json:"alertName"`
	Instance     string `json:"instance,omitempty"`
	Summary      string `json:"summary,omitempty"`
	Description  string `json:"description,omitempty"`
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
	return j.filter(stale, false, at)
}

func (j *Job) OmitUnopened(unopened map[string]bool) error {
	if len(unopened) == 0 || (j.Action != "resolved" && j.Action != "update") {
		return nil
	}
	_, err := j.filter(unopened, true, j.CreatedAt)
	return err
}

func (j *Job) filter(stale map[string]bool, resolved bool, at time.Time) (bool, error) {
	var data struct {
		Alerts      []json.RawMessage `json:"alerts"`
		GroupLabels json.RawMessage   `json:"groupLabels"`
		RouteLabels json.RawMessage   `json:"routeLabels,omitempty"`
	}
	if err := json.Unmarshal(j.Payload, &data); err != nil {
		return false, err
	}
	if len(data.Alerts) != len(j.Subjects) {
		return false, errors.New("inconsistent notification payload")
	}
	kept := make([]Subject, 0, len(j.Subjects))
	firing := 0
	for i, sub := range j.Subjects {
		var a struct{ EndsAt time.Time }
		if err := json.Unmarshal(data.Alerts[i], &a); err != nil {
			return false, err
		}
		if stale[sub.ID] && resolved == !a.EndsAt.IsZero() {
			continue
		}
		if a.EndsAt.IsZero() {
			firing++
		}
		data.Alerts[len(kept)] = data.Alerts[i]
		kept = append(kept, sub)
	}
	n := len(kept)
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
	j.Subjects, data.Alerts = kept, data.Alerts[:n]
	payload, err := json.Marshal(data)
	j.Payload = payload
	return true, err
}
