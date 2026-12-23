package companion

import "time"

type Batch struct {
	Items              []Item
	Silences           []Silence
	Truncated, Ignored int
}

type Item struct {
	Labels, Annotations              map[string]string
	StartsAt, EndsAt                 time.Time
	Resolved                         bool
	SilencedBy, InhibitedBy, MutedBy []string
	State                            string
}

type Silence struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	Comment   string    `json:"comment"`
	CreatedBy string    `json:"createdBy"`
	StartsAt  time.Time `json:"startsAt"`
	EndsAt    time.Time `json:"endsAt"`
	Matchers  []Matcher `json:"matchers"`
}

type Matcher struct {
	Name    string `json:"name"`
	Value   string `json:"value"`
	IsRegex bool   `json:"isRegex"`
	IsEqual bool   `json:"isEqual"`
}

type Alert struct {
	ID           string    `json:"id"`
	State        string    `json:"state"`
	SilencedBy   []string  `json:"silencedBy"`
	InhibitedBy  []string  `json:"inhibitedBy"`
	MutedBy      []string  `json:"mutedBy"`
	Missing      int       `json:"missing"`
	MissingSince time.Time `json:"missingSince,omitzero"`
}

type Status struct {
	SourceID    string    `json:"sourceId"`
	LastSuccess time.Time `json:"lastSuccess,omitzero"`
	LastWebhook time.Time `json:"lastWebhook,omitzero"`
	LastFailure time.Time `json:"lastFailure,omitzero"`
	Ignored     int       `json:"ignored"`
	Truncated   int       `json:"truncated"`
	Inferred    int       `json:"inferred"`
	Failures    int       `json:"failures"`
	Silences    []Silence `json:"silences"`
	Alerts      []Alert   `json:"alerts"`
}

type Settings struct {
	SourceID string
	Misses   int
	Grace    time.Duration
}
