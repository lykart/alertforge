package storage

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/storage/db"
)

var errGossipIncident = errors.New("invalid replicated incident")

func (s *Store) mergeGossipIncident(ctx context.Context, q *db.Queries, remote incident.Incident, at time.Time) (bool, error) {
	if !s.gossipIncidents {
		return false, nil
	}
	if !validGossipIncident(remote, at) {
		return false, errGossipIncident
	}
	changed, err := reconcileIncident(ctx, q, remote, "Replicated incident", false)
	if err != nil || !changed {
		return false, err
	}
	if err := checkIncidentBytes(ctx, q); err != nil {
		return false, err
	}
	return true, nil
}

func validGossipIncident(i incident.Incident, at time.Time) bool {
	group, err := hex.DecodeString(i.GroupID)
	if err != nil || len(group) != 32 || i.Version == "" || i.Rule == "" || !validGossipLabels(i.Labels) ||
		i.ID != incident.ID(i.GroupID, i.CreatedAt) || i.CreatedAt.IsZero() || !validTime(i.CreatedAt) ||
		!validTime(i.UpdatedAt) || i.UpdatedAt.Before(i.CreatedAt) || i.UpdatedAt.After(at.Add(time.Minute)) ||
		!validTime(i.Deadline) || len(i.Members) == 0 || len(i.Members) > 10000 || len(i.Transitions) > 100 ||
		i.Superseded && i.State != "resolved" || i.Flapping && len(i.Transitions) < 2 {
		return false
	}
	switch i.State {
	case "pending", "recovering":
		if !i.Deadline.After(i.UpdatedAt) || i.Deadline.After(i.UpdatedAt.Add(24*time.Hour)) {
			return false
		}
	case "active", "resolved":
		if !i.Deadline.IsZero() {
			return false
		}
	default:
		return false
	}
	if (i.State == "pending" || i.State == "resolved") && len(i.Transitions) != 0 {
		return false
	}
	last := i.CreatedAt
	for _, ts := range i.Transitions {
		if ts.Before(last) || ts.After(i.UpdatedAt) {
			return false
		}
		last = ts
	}
	var prev string
	for _, m := range i.Members {
		id, err := uuid.Parse(m.OccurrenceID)
		if err != nil || id == uuid.Nil || id.String() != m.OccurrenceID || m.OccurrenceID <= prev ||
			m.SourceID == "" || len(m.SourceID) > 256 || m.Sequence < 0 || m.ObservedAt.IsZero() ||
			!validTime(m.ObservedAt) || m.ObservedAt.After(i.UpdatedAt) {
			return false
		}
		switch m.Severity {
		case "unknown", "info", "warning", "critical":
		default:
			return false
		}
		prev = m.OccurrenceID
	}
	return i.Severity == incident.Severity(i.Members)
}

func canonicalIncident(i incident.Incident) incident.Incident {
	i.CreatedAt, i.UpdatedAt, i.Deadline = i.CreatedAt.UTC(), i.UpdatedAt.UTC(), i.Deadline.UTC()
	i.Transitions = slices.Clone(i.Transitions)
	for n, t := range i.Transitions {
		i.Transitions[n] = t.UTC()
	}
	i.Members = slices.Clone(i.Members)
	for n, m := range i.Members {
		i.Members[n].Sequence = 0
		i.Members[n].ObservedAt = m.ObservedAt.UTC()
	}
	return i
}

func incidentWins(a, b incident.Incident) bool {
	if (a.State == "resolved") != (b.State == "resolved") {
		return a.State == "resolved"
	}
	if a.Superseded != b.Superseded {
		return !a.Superseded
	}
	if !a.UpdatedAt.Equal(b.UpdatedAt) {
		return a.UpdatedAt.After(b.UpdatedAt)
	}
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return bytes.Compare(left, right) > 0
}

// A later tick alone is not evidence for a new episode.
func staleEpisode(i incident.Incident, closed time.Time) bool {
	return !i.CreatedAt.After(closed) || !slices.ContainsFunc(i.Members, func(m incident.Member) bool {
		return m.ObservedAt.After(closed)
	})
}

func retireIncident(ctx context.Context, q *db.Queries, i incident.Incident) error {
	i.State, i.Superseded, i.Flapping = "resolved", true, false
	i.Deadline, i.Transitions = time.Time{}, nil
	return appendDecision(ctx, q, i, "Superseded by another incident head")
}

func reconcileIncident(ctx context.Context, q *db.Queries, i incident.Incident, reason string, worker bool) (bool, error) {
	i = canonicalIncident(i)
	rows, err := q.GossipIncidentHeads(ctx, i.ID, i.GroupID, i.Version)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	var open []incident.Incident
	var closed time.Time
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return false, err
		}
		var head incident.Incident
		if err := json.Unmarshal(data, &head); err != nil {
			return false, err
		}
		if head.ID == i.ID {
			if head.Version != i.Version || head.GroupID != i.GroupID || worker && head.State == "resolved" || !incidentWins(i, canonicalIncident(head)) {
				return false, nil
			}
		} else if head.State == "resolved" {
			closed = head.UpdatedAt
		} else {
			open = append(open, canonicalIncident(head))
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	if i.State != "resolved" {
		if staleEpisode(i, closed) || worker && len(open) != 0 {
			return false, nil
		}
		// An older episode may arrive before its tombstone. Never retire
		// a newer generation for it, even if its timer advanced later.
		for _, other := range open {
			if other.CreatedAt.After(i.CreatedAt) {
				return false, nil
			}
		}
	}
	for _, other := range open {
		if i.Superseded || i.State == "resolved" && !staleEpisode(other, i.UpdatedAt) {
			continue
		}
		if err := retireIncident(ctx, q, other); err != nil {
			return false, err
		}
	}
	if err := appendDecision(ctx, q, i, reason); err != nil {
		return false, err
	}
	return true, nil
}
