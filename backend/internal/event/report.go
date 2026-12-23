package event

import "time"

type Receipt struct {
	Accepted   int `json:"accepted"`
	Duplicates int `json:"duplicates"`
}

type Filter struct {
	SourceID, Type string
	From, To       time.Time
	Before         int64
	Limit          int
}

type Record struct {
	Sequence   int64             `json:"sequence"`
	SourceID   string            `json:"sourceId"`
	ID         string            `json:"id"`
	Type       string            `json:"type"`
	OccurredAt time.Time         `json:"occurredAt"`
	ObservedAt time.Time         `json:"observedAt"`
	Weight     int64             `json:"weight"`
	Labels     map[string]string `json:"labels,omitempty"`
}

type Daily struct {
	Day      string `json:"day"`
	SourceID string `json:"sourceId"`
	Type     string `json:"type"`
	Count    int64  `json:"count"`
	Weight   int64  `json:"weight"`
	Distinct int    `json:"distinct"`
	Capped   bool   `json:"capped"`
}

type Source struct {
	SourceID    string    `json:"sourceId"`
	LastSeenAt  time.Time `json:"lastSeenAt"`
	LastEventAt time.Time `json:"lastEventAt,omitzero"`
	Status      string    `json:"status"`
}

type History struct {
	Available    bool  `json:"available"`
	PendingBytes int64 `json:"pendingBytes"`
	Dropped      int64 `json:"dropped"`
}

type Report struct {
	Data              []Record `json:"data"`
	Next              int64    `json:"next,omitempty"`
	Daily             []Daily  `json:"daily"`
	DailyTruncated    bool     `json:"dailyTruncated"`
	Sources           []Source `json:"sources"`
	SourcesTruncated  bool     `json:"sourcesTruncated"`
	StaleAfterSeconds int64    `json:"staleAfterSeconds"`
	History           History  `json:"history"`
}
