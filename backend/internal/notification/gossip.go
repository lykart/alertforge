package notification

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"
)

const (
	maxDeliveries = 10_000
	retention     = 30 * 24 * time.Hour
)

type Gossip struct {
	name    string
	delay   time.Duration
	members func() []string

	mu   sync.Mutex
	sent map[string]time.Time
}

func NewGossip(name string, delay time.Duration, members func() []string) *Gossip {
	return &Gossip{name: name, delay: delay, members: members, sent: make(map[string]time.Time)}
}

func (g *Gossip) stagger() time.Duration {
	if g == nil || g.members == nil || g.delay <= 0 {
		return 0
	}
	peers := make(map[string]bool)
	for _, peer := range g.members() {
		if peer != "" && peer < g.name {
			peers[peer] = true
		}
	}
	return min(time.Duration(len(peers)), retention/g.delay) * g.delay
}

func (g *Gossip) Snapshot() map[string]time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return maps.Clone(g.sent)
}

func (g *Gossip) Merge(snapshot map[string]time.Time, now time.Time) error {
	if len(snapshot) > maxDeliveries || now.IsZero() {
		return errors.New("invalid notification snapshot")
	}
	for key, at := range snapshot {
		if len(key) != sha256.Size*2 || at.IsZero() || at.After(now.Add(time.Minute)) {
			return errors.New("invalid notification delivery")
		}
		if _, err := hex.DecodeString(key); err != nil {
			return errors.New("invalid notification key")
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for key, at := range snapshot {
		if at.After(g.sent[key]) {
			g.sent[key] = at.UTC()
		}
	}
	g.trim(now)
	return nil
}

func (g *Gossip) record(key string, j Job, at time.Time) {
	// Repeats are scheduled from planning time, not receiver completion.
	if !j.CreatedAt.IsZero() && j.CreatedAt.Before(at) {
		at = j.CreatedAt
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if at.After(g.sent[key]) {
		g.sent[key] = at.UTC()
	}
	if len(g.sent) > maxDeliveries {
		g.trim(at)
	}
}

func (g *Gossip) trim(now time.Time) {
	cutoff := now.Add(-retention)
	maps.DeleteFunc(g.sent, func(_ string, at time.Time) bool { return !at.After(cutoff) })
	if len(g.sent) > maxDeliveries {
		keys := slices.Sorted(maps.Keys(g.sent))
		slices.SortStableFunc(keys, func(a, b string) int { return g.sent[b].Compare(g.sent[a]) })
		for _, k := range keys[maxDeliveries:] {
			delete(g.sent, k)
		}
	}
}

func (g *Gossip) delivered(key, opposite string, j Job, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	last, ok := g.sent[key]
	if !ok || g.sent[opposite].After(last) {
		return false
	}
	// A mute ending can cause another open or update with identical content.
	skew := max(time.Second, g.delay)
	interval := skew
	if (j.Action == "repeat" || j.Action == "open" && (j.UnmutedBy != "" || j.FirstOpen)) && j.RepeatInterval > 0 {
		interval = j.RepeatInterval
	}
	if !j.CreatedAt.IsZero() {
		now = j.CreatedAt
	}
	return now.After(last.Add(-skew)) && now.Before(last.Add(interval))
}

// Group and subject IDs can include replica-local occurrence IDs.
func deliveryKeys(j Job) (string, string) {
	var payload struct {
		GroupLabels map[string]string
		Alerts      []struct {
			Labels, Annotations map[string]string
			StartsAt            time.Time
			EndsAt              time.Time `json:",omitzero"`
		}
	}
	if json.Unmarshal(j.Payload, &payload) != nil || len(payload.Alerts) == 0 {
		return "", ""
	}
	if j.Target == "incident" {
		delete(payload.GroupLabels, "incident_id")
	}
	alerts := make([]string, 0, len(payload.Alerts))
	for _, alert := range payload.Alerts {
		closed := j.Action == "update" && !alert.EndsAt.IsZero()
		alert.EndsAt = time.Time{}
		if j.Target == "incident" {
			delete(alert.Labels, "incident_id")
			alert.StartsAt = time.Time{}
		} else {
			alert.StartsAt = alert.StartsAt.UTC()
		}
		data, _ := json.Marshal(alert)
		if closed {
			data = append(data, ":resolved"...)
		}
		alerts = append(alerts, string(data))
	}
	slices.Sort(alerts)
	var sources []string
	for _, s := range j.Subjects {
		if s.SourceID != "" {
			sources = append(sources, s.SourceID)
		}
	}
	slices.Sort(sources)
	data, _ := json.Marshal([]any{j.Version, j.Route, j.Target, j.Receiver, j.Integration, j.Destination,
		payload.GroupLabels, alerts, sources, j.UnmutedBy})
	key := func(action string) string {
		sum := sha256.Sum256(append(data, action...))
		return hex.EncodeToString(sum[:])
	}
	if j.Action == "resolved" {
		return key(j.Action), key("open")
	}
	return key(j.Action), key("resolved")
}
