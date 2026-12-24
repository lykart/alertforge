package shadow

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/lykart/alertforge/internal/correlation"
	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/storage"
)

type Store interface {
	GossipIncidentsEnabled() bool
	Window(context.Context, time.Time, time.Time) ([]storage.Entry, error)
	HistoryStatus(context.Context) (storage.HistoryStatus, error)
	FiringIDs(context.Context, time.Time) (map[string]bool, error)
	OpenIncidents(context.Context) ([]incident.Incident, error)
	SaveDecisions(context.Context, []storage.Decision) error
}

type Worker struct {
	policy   *correlation.Policy
	settings incident.Settings
	minimum  int
	version  string
}

func New(p *correlation.Policy, settings incident.Settings, minimum int) *Worker {
	version := sha256.Sum256(fmt.Appendf(nil, "v1:%s:%d:%d:%d:%d:%d", p.Version, minimum, settings.Wait, settings.StableFor, settings.FlapWindow, settings.FlapTransitions))
	return &Worker{p, settings, minimum, fmt.Sprintf("%x", version)}
}

func (w *Worker) Version() string { return w.version }

func (w *Worker) Run(ctx context.Context, s Store) {
	var failed bool
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := w.Tick(attempt, s, time.Now().UTC())
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil && !failed {
			slog.Warn("shadow incident evaluation paused", "stage", err.Error())
		}
		if err == nil && failed {
			slog.Info("shadow incident evaluation resumed")
		}
		failed = err != nil
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (w *Worker) Tick(ctx context.Context, s Store, now time.Time) error {
	now = now.UTC()
	open, err := s.OpenIncidents(ctx)
	if err != nil {
		return errors.New("read incident state")
	}
	for _, prev := range open {
		if now.Before(prev.UpdatedAt) {
			return errors.New("clock precedes last decision")
		}
	}
	from := now.Add(-w.policy.MaxWindow)
	status, err := s.HistoryStatus(ctx)
	if err != nil || !status.Available || status.PendingBytes > 0 || status.Dropped > 0 && (status.LastGapAt.IsZero() || !status.LastGapAt.Before(from)) {
		return errors.New("incomplete journal")
	}
	rows, err := s.Window(ctx, from, now)
	if err != nil {
		return errors.New("read correlation window")
	}
	firing, err := s.FiringIDs(ctx, now)
	if err != nil {
		return errors.New("read active leases")
	}
	result, err := w.policy.Evaluate(ctx, history.Changes(rows), now)
	if err != nil {
		return errors.New("evaluate correlation policy")
	}
	groups := w.groups(result, rows, open, firing, s.GossipIncidentsEnabled())
	var batch []storage.Decision
	advance := func(prev *incident.Incident, g *incident.Group) {
		count := 0
		if g != nil {
			count = len(g.Members)
		}
		if count < w.minimum {
			g = nil
		}
		if prev == nil && g == nil {
			return
		}
		next, reason := incident.Advance(prev, g, now, w.settings)
		if reason != "" {
			explanation := fmt.Sprintf("%s: %d matching, minimum %d", strings.ReplaceAll(reason, "_", " "), count, w.minimum)
			if prev != nil && prev.Severity != next.Severity {
				explanation += fmt.Sprintf("; severity %s to %s", prev.Severity, next.Severity)
			}
			batch = append(batch, storage.Decision{Incident: next, Reason: explanation})
		}
	}
	for _, prev := range open {
		if prev.Version != w.version {
			prev.State, prev.UpdatedAt, prev.Deadline, prev.Flapping = "resolved", now, time.Time{}, false
			prev.Transitions = nil
			batch = append(batch, storage.Decision{Incident: prev, Reason: "Incident policy replaced"})
			continue
		}
		advance(&prev, groups[prev.GroupID])
		delete(groups, prev.GroupID)
	}
	for _, id := range slices.Sorted(maps.Keys(groups)) {
		advance(nil, groups[id])
	}
	if len(batch) > 0 {
		if err := s.SaveDecisions(ctx, batch); err != nil {
			return errors.New("persist incident decisions")
		}
	}
	return nil
}

func (w *Worker) groups(result correlation.Result, rows []storage.Entry, open []incident.Incident, firing map[string]bool, replicated bool) map[string]*incident.Group {
	latest := make(map[string]storage.Entry, len(rows))
	for _, row := range rows {
		latest[row.Record.ID] = row
	}
	groups := map[string]*incident.Group{}
	assigned := map[string]bool{}
	for _, g := range result.Groups {
		group := &incident.Group{GroupID: g.ID, Rule: g.Rule, Version: w.version, Labels: g.Labels}
		for _, m := range g.Members {
			if !firing[m.OccurrenceID] {
				continue
			}
			assigned[m.OccurrenceID] = true
			if replicated {
				m.Sequence = 0
			}
			severity := strings.ToLower(latest[m.OccurrenceID].Record.Labels["severity"])
			switch severity {
			case "info", "warning", "critical":
			default:
				severity = "unknown"
			}
			group.Members = append(group.Members, incident.Member{OccurrenceID: m.OccurrenceID, Sequence: m.Sequence, SourceID: m.SourceID, AlertName: m.AlertName, Instance: m.Instance, Severity: severity, ObservedAt: m.ObservedAt})
		}
		groups[g.ID] = group
	}
	// Window expiry alone is not recovery. Keep admitted, unchanged leases.
	for _, prev := range open {
		if prev.Version != w.version {
			continue
		}
		g := groups[prev.GroupID]
		if g == nil {
			copyGroup := prev.Group
			copyGroup.Members = nil
			g = &copyGroup
			groups[prev.GroupID] = g
		}
		var current map[string]*incident.Member
		if replicated {
			current = make(map[string]*incident.Member, len(g.Members))
			for n, m := range g.Members {
				current[m.OccurrenceID] = &g.Members[n]
			}
			// Journal positions are local; observation times can also differ.
			for _, m := range prev.Members {
				if cur := current[m.OccurrenceID]; cur != nil && m.ObservedAt.After(cur.ObservedAt) {
					cur.ObservedAt = m.ObservedAt
				}
			}
		}
		for _, m := range prev.Members {
			if !firing[m.OccurrenceID] || w.policy.Overlap == "first" && assigned[m.OccurrenceID] {
				continue
			}
			last, ok := latest[m.OccurrenceID]
			if replicated {
				if current[m.OccurrenceID] != nil || ok && last.ObservedAt.After(m.ObservedAt) {
					continue
				}
				m.Sequence = 0
			} else if ok && last.Sequence != m.Sequence {
				continue
			}
			if m.ObservedAt.Before(result.AsOf.Add(-w.window(prev.Rule))) {
				g.Members = append(g.Members, m)
			}
		}
	}
	return groups
}

func (w *Worker) window(rule string) time.Duration {
	for _, r := range w.policy.Rules {
		if r.Name == rule {
			return r.Window
		}
	}
	return w.policy.MaxWindow
}
