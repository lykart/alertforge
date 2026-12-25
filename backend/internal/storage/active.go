package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/common/model"

	"github.com/lykart/alertforge/internal/storage/db"
	"github.com/lykart/alertforge/internal/suppression"
)

const (
	maxActiveEntries = 125_000
	maxActiveBytes   = 128 << 20
)

type ActiveAlert struct {
	Record                                      Record
	Receivers, SilencedBy, InhibitedBy, MutedBy []string
	Groups                                      []ActiveGroup
}

type ActiveGroup struct {
	ID, Receiver string
	GroupBy      []string
	RouteLabels  map[string]string
	MutedBy      []string
}

type ActiveRoute struct {
	Labels  map[string]string
	MutedBy []string
}

type SelectedGroup struct {
	Receiver string
	Route    string   `json:",omitempty"`
	GroupBy  []string `json:",omitempty"`
	Members  []string
}

type activePlan struct {
	Version          string
	Receivers, Muted map[string][]string
	SelectedGroups   map[string]SelectedGroup
}

// ActiveAlerts reads current leases and suppression from one State snapshot.
func (s *Store) ActiveAlerts(ctx context.Context, at time.Time) ([]ActiveAlert, error) {
	if at.IsZero() || !validTime(at) {
		return nil, errors.New("invalid active alert time")
	}
	tx, err := s.state.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := db.New(tx)
	out, err := s.activeRecords(ctx, tx, at)
	if err != nil {
		return nil, err
	}
	silences, err := plannedSilences(ctx, q, at)
	if err != nil {
		return nil, err
	}
	cp, err := q.RoutingCheckpoint(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	var plan activePlan
	if len(cp.Snapshot) > maxActiveBytes {
		return nil, ErrRecordingLimit
	}
	if cp.Snapshot != "" {
		if err := json.Unmarshal([]byte(cp.Snapshot), &plan); err != nil {
			return nil, err
		}
	}
	planner := s.currentPlanner()
	if p, ok := planner.(interface{ SuppressionPolicy() *suppression.Policy }); ok {
		if policy := p.SuppressionPolicy(); policy != nil && len(policy.InhibitRules) != 0 {
			activeInhibitors(out, policy)
		}
	}
	if len(plan.SelectedGroups) > 0 {
		var routes map[string]ActiveRoute
		if p, ok := planner.(interface {
			ActiveRouteLabels(string, time.Time) map[string]ActiveRoute
		}); ok {
			routes = p.ActiveRouteLabels(plan.Version, at)
		}
		byID := make(map[string]*ActiveAlert, len(out))
		for i := range out {
			byID[out[i].Record.ID] = &out[i]
		}
		for id, g := range plan.SelectedGroups {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			route := routes[g.Route]
			for _, member := range g.Members {
				if a := byID[member]; a != nil {
					a.Groups = append(a.Groups, ActiveGroup{ID: id, Receiver: g.Receiver, GroupBy: g.GroupBy, RouteLabels: route.Labels, MutedBy: route.MutedBy})
				}
			}
		}
	}
	matches := make(map[string]suppression.Matchers)
	for _, silence := range silences {
		if silence.Status == "active" {
			match, err := silence.Compile()
			if err != nil {
				return nil, err
			}
			matches[silence.ID] = match
		}
	}
	remaining := maxActiveBytes
	for i := range out {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		a := &out[i]
		r := &a.Record
		a.Receivers = plan.Receivers[r.ID]
		for _, reason := range plan.Muted[r.ID] {
			kind, name, ok := strings.Cut(reason, ":")
			if !ok || name == "" {
				continue
			}
			switch kind {
			case "mute", "inactive":
				a.MutedBy = append(a.MutedBy, name)
			}
		}
		// Silence boundaries can pass before the planner's next tick.
		if len(matches) > 0 {
			labels := maps.Clone(r.Labels)
			labels["alertforge_source"] = r.SourceID
			for id, match := range matches {
				if match.Matches(labels) {
					remaining -= len(id) + 3
					if remaining < 0 {
						return nil, ErrRecordingLimit
					}
					a.SilencedBy = append(a.SilencedBy, id)
				}
			}
			slices.Sort(a.SilencedBy)
		}
	}
	return out, nil
}

// Re-evaluate current leases: a checkpoint may still list an expired inhibitor.
func activeInhibitors(rows []ActiveAlert, policy *suppression.Policy) {
	subjects := make([]suppression.Subject, len(rows))
	byID := make(map[string]int, len(rows))
	for i := range rows {
		r := &rows[i].Record
		labels := maps.Clone(r.Labels)
		labels["alertforge_source"] = r.SourceID
		subjects[i] = suppression.Subject{ID: r.ID, SourceID: r.SourceID, Labels: labels}
		byID[r.ID] = i
	}
	fingerprints := make(map[string]string)
	for target, source := range policy.Inhibitors(subjects) {
		if fingerprints[source] == "" {
			set := model.LabelSet{}
			for k, v := range rows[byID[source]].Record.Labels {
				set[model.LabelName(k)] = model.LabelValue(v)
			}
			fingerprints[source] = set.Fingerprint().String()
		}
		rows[byID[target]].InhibitedBy = []string{fingerprints[source]}
	}
}

// Stream the routing candidates so the byte limit applies before buffering all rows.
func (s *Store) activeRecords(ctx context.Context, tx *sql.Tx, at time.Time) ([]ActiveAlert, error) {
	rows, err := tx.QueryContext(ctx, `SELECT snapshot FROM alert_state
		WHERE deadline_ns > $1 AND deadline_ns < 9223372036854775807
		ORDER BY fingerprint LIMIT $2`, at.UnixNano(), maxActiveEntries+1)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []ActiveAlert{}
	remaining := maxActiveBytes
	for n := 0; rows.Next(); n++ {
		var raw sql.RawBytes
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		remaining -= len(raw)
		if n >= maxActiveEntries || remaining < 0 {
			return nil, ErrRecordingLimit
		}
		var r Record
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		if s.companionSource == "" || r.SourceID != s.companionSource {
			out = append(out, ActiveAlert{Record: r})
		}
	}
	return out, rows.Err()
}
