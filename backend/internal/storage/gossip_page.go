package storage

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/storage/db"
)

type gossipPage struct {
	Version   int               `json:"version"`
	Alerts    []json.RawMessage `json:"alerts,omitempty"`
	Incidents []json.RawMessage `json:"incidents,omitempty"`
}

// ErrGossipClockSkew means valid heads committed, but the page needs replay.
var ErrGossipClockSkew = errors.New("gossip heads ahead of local clock")

// Keep each head self-contained even when a peer misses earlier renewals.
// The fingerprint and period ID are derived; local revisions never travel.
type compactHead struct {
	SourceID   string
	Labels     map[string]string
	Occurrence struct {
		StartsAt      time.Time
		ReportedStart time.Time `json:",omitzero"`
		ImplicitEnd   bool      `json:",omitempty"`
		FirstSeenAt   time.Time
		LastSeenAt    time.Time
		ValidUntil    time.Time `json:",omitzero"`
		EndsAt        time.Time `json:",omitzero"`
		Status        alert.Status
		Annotations   map[string]string `json:",omitempty"`
		GeneratorURL  string            `json:",omitempty"`
	}
}

func (s *Store) ConfigureGossipIncidents(enabled bool) { s.gossipIncidents = enabled }

func (s *Store) ReadGossipPage(ctx context.Context, after int64) ([]byte, int64, error) {
	return s.readGossipPage(ctx, after, 1)
}

func (s *Store) ReadCompactGossipPage(ctx context.Context, after int64) ([]byte, int64, error) {
	return s.readGossipPage(ctx, after, 2)
}

func (s *Store) readGossipPage(ctx context.Context, after int64, version int) ([]byte, int64, error) {
	rows, err := s.GossipPage(ctx, after)
	if err != nil || len(rows) == 0 {
		return nil, after, err
	}
	page := gossipPage{Version: version}
	for _, row := range rows {
		switch row.Kind {
		case "alert":
			raw := json.RawMessage(row.Snapshot)
			if version == 2 {
				var head compactHead
				if err := json.Unmarshal(raw, &head); err != nil {
					return nil, after, err
				}
				raw, err = json.Marshal(head)
				if err != nil {
					return nil, after, err
				}
			}
			page.Alerts = append(page.Alerts, raw)
		case "incident":
			if s.gossipIncidents {
				page.Incidents = append(page.Incidents, json.RawMessage(row.Snapshot))
			}
		default:
			return nil, after, errors.New("invalid gossip index entry")
		}
	}
	data, err := json.Marshal(page)
	return data, rows[len(rows)-1].Sequence, err
}

func (s *Store) ApplyGossipPage(ctx context.Context, data []byte, version string, at time.Time) error {
	var page gossipPage
	if s.stateDir == "" || s.state != s.history || at.IsZero() || !validTime(at) || len(data) > 34<<20 || json.Unmarshal(data, &page) != nil || (page.Version != 1 && page.Version != 2) || len(page.Alerts)+len(page.Incidents) > 128 {
		return errors.New("invalid gossip page")
	}
	var deferred bool
	cutoff := at.Add(time.Minute)
	err := transaction(ctx, s.state, func(q *db.Queries) error {
		if len(page.Alerts) >= 16 {
			if err := q.PrepareAlertBatch(ctx, true); err != nil {
				return err
			}
		}
		changed := false
		var added []Entry
		for _, raw := range page.Alerts {
			var r Record
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			observed := r.Occurrence.LastSeenAt
			if r.Occurrence.Status == alert.Expired {
				observed = r.Occurrence.EndsAt
			}
			if observed.After(cutoff) {
				if err := validateGossipAlert(&r, observed, page.Version == 2); err != nil {
					return err
				}
				deferred = true
				continue
			}
			updated, err := s.mergeGossipAlert(ctx, q, r, at, page.Version == 2, &added)
			if err != nil {
				return err
			}
			changed = changed || updated
		}
		for _, raw := range page.Incidents {
			var i incident.Incident
			if err := json.Unmarshal(raw, &i); err != nil {
				return err
			}
			if !s.gossipIncidents || version == "" || i.Version != version {
				continue
			}
			if i.UpdatedAt.After(cutoff) {
				if !validGossipIncident(i, i.UpdatedAt) {
					return errGossipIncident
				}
				deferred = true
				continue
			}
			if i.State == "resolved" && i.UpdatedAt.Before(at.AddDate(0, 0, -s.retention.OccurrenceDays)) {
				continue
			}
			updated, err := s.mergeGossipIncident(ctx, q, i, at)
			if err != nil {
				return err
			}
			changed = changed || updated
		}
		if len(added) > 0 && len(added) == len(page.Alerts) && len(page.Incidents) == 0 {
			return s.planAdditions(ctx, q, at, added)
		}
		return s.planNotifications(ctx, q, at, changed)
	})
	if err == nil && deferred {
		return ErrGossipClockSkew
	}
	return err
}
