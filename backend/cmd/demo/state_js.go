package main

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/event"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

func (*store) GossipIncidentsEnabled() bool { return false }

func (s *store) SaveDecisions(_ context.Context, batch []storage.Decision) error {
	for _, d := range batch {
		d.Sequence = int64(len(s.decisions) + 1)
		s.decisions = append(s.decisions, d)
	}
	return nil
}

func (s *store) RoutingDecisions(_ context.Context, from, to time.Time) ([]storage.Decision, []storage.Decision, error) {
	initial := map[string]storage.Decision{}
	var changes []storage.Decision
	for _, d := range s.decisions {
		i := d.Incident
		if !i.UpdatedAt.Before(to) {
			break
		}
		if !i.UpdatedAt.Before(from) {
			changes = append(changes, d)
		} else if i.State == "resolved" {
			delete(initial, i.ID)
		} else {
			initial[i.ID] = d
		}
	}
	return slices.SortedFunc(maps.Values(initial), func(a, b storage.Decision) int { return cmp.Compare(a.Sequence, b.Sequence) }), changes, nil
}

func (s *store) OpenIncidents(ctx context.Context) ([]incident.Incident, error) {
	rows, err := s.Incidents(ctx, "", 0, len(s.decisions)+1)
	var open []incident.Incident
	for _, d := range rows {
		if d.Incident.State != "resolved" {
			open = append(open, d.Incident)
		}
	}
	return open, err
}

func (s *store) Incidents(_ context.Context, state string, after int64, limit int) ([]storage.Decision, error) {
	seen := map[string]bool{}
	var rows []storage.Decision
	for _, d := range slices.Backward(s.decisions) {
		if seen[d.Incident.ID] {
			continue
		}
		seen[d.Incident.ID] = true
		if (after == 0 || d.Sequence < after) && (state == "" || d.Incident.State == state) {
			rows = append(rows, d)
		}
	}
	return rows[:min(len(rows), limit)], nil
}

func (s *store) IncidentDecisions(_ context.Context, id string, after int64, limit int) ([]storage.Decision, error) {
	var rows []storage.Decision
	for _, d := range slices.Backward(s.decisions) {
		if d.Incident.ID == id && (after == 0 || d.Sequence < after) {
			rows = append(rows, d)
		}
	}
	return rows[:min(len(rows), limit)], nil
}

func (s *store) Notifications(_ context.Context, status string, after int64, limit int) ([]notification.Job, error) {
	var rows []notification.Job
	for _, j := range slices.Backward(s.jobs) {
		if (status == "" || j.Status == status) && (after == 0 || j.Sequence < after) {
			rows = append(rows, j)
		}
	}
	return rows[:min(len(rows), limit)], nil
}

func (s *store) Silences(_ context.Context, id string, at time.Time) ([]suppression.Silence, error) {
	var rows []suppression.Silence
	seen := map[string]bool{}
	for _, v := range slices.Backward(s.silences) {
		if id == "" && seen[v.ID] || id != "" && id != v.ID {
			continue
		}
		seen[v.ID] = true
		v.Status = v.State(at)
		rows = append(rows, v)
	}
	if id != "" && len(rows) == 0 {
		return nil, storage.ErrSilenceNotFound
	}
	return rows, nil
}

// The in-memory demo has no administrative audit log.
func (*store) RecordDenial(context.Context, string, string, time.Time) error { return nil }

func (s *store) SaveSilence(ctx context.Context, v suppression.Silence, actor string, at time.Time) (suppression.Silence, error) {
	if v.ID == "" {
		v.ID = uuid.NewString()
	} else {
		rows, err := s.Silences(ctx, v.ID, at)
		if err != nil {
			return v, err
		}
		if rows[0].Revision != v.Revision || rows[0].Status == "expired" {
			return v, storage.ErrSilenceConflict
		}
	}
	v.Revision++
	v.Actor, v.UpdatedAt, v.Status = actor, at, v.State(at)
	s.silences = append(s.silences, v)
	return v, nil
}

func (s *store) ExpireSilence(ctx context.Context, id string, rev int64, actor string, at time.Time) (suppression.Silence, error) {
	rows, err := s.Silences(ctx, id, at)
	if err != nil {
		return suppression.Silence{}, err
	}
	v := rows[0]
	v.Revision, v.ExpiredAt = rev, at
	return s.SaveSilence(ctx, v, actor, at)
}

func (s *store) Suppression(ctx context.Context) (storage.SuppressionView, error) {
	out := storage.SuppressionView{
		Enabled: true,
		Policy: &suppression.Policy{APIVersion: "alertforge.io/v1alpha1", Kind: "SuppressionPolicy",
			InhibitRules: []suppression.InhibitRule{}, Schedules: []suppression.Schedule{}},
		Muted: map[string][]string{},
	}
	rows, err := s.Silences(ctx, "", time.Now())
	for _, v := range rows {
		if v.Status != "active" {
			continue
		}
		match, e := v.Compile()
		if e != nil {
			return out, e
		}
		for _, r := range s.records {
			if r.Occurrence.Status == alert.Firing && match.Matches(r.Labels) {
				out.Muted[r.ID] = append(out.Muted[r.ID], "silence:"+v.ID)
			}
		}
	}
	return out, err
}

func (*store) ApplyEvents(context.Context, string, event.Batch, time.Time) (event.Receipt, error) {
	return event.Receipt{}, errors.New("demo events are read-only")
}

func (s *store) Events(_ context.Context, f event.Filter, at time.Time, stale time.Duration) (event.Report, error) {
	const source = "deployments"
	out := event.Report{History: event.History{Available: true}, StaleAfterSeconds: int64(stale.Seconds())}
	if f.SourceID != "" && f.SourceID != source {
		return out, nil
	}
	status := "fresh"
	if at.Sub(s.now) > stale {
		status = "stale"
	}
	out.Sources = []event.Source{{SourceID: source, LastSeenAt: s.now, LastEventAt: s.now.Add(-15 * time.Minute), Status: status}}
	for i, service := range []string{"payments", "checkout", "catalog"} {
		when := s.now.Add(-time.Duration(15+24*60*i) * time.Minute)
		seq := int64(3 - i)
		if when.Before(f.From) || !when.Before(f.To) || f.Type != "" && f.Type != "deploy" {
			continue
		}
		out.Daily = append(out.Daily, event.Daily{Day: when.Format(time.DateOnly), SourceID: source, Type: "deploy", Count: 1, Weight: 1, Distinct: 1})
		if f.Before > 0 && seq >= f.Before {
			continue
		}
		if len(out.Data) == f.Limit {
			out.Next = out.Data[len(out.Data)-1].Sequence
			continue
		}
		out.Data = append(out.Data, event.Record{Sequence: seq, SourceID: source, ID: "deploy-" + service, Type: "deploy", OccurredAt: when, ObservedAt: when, Weight: 1, Labels: map[string]string{"service": service}})
	}
	return out, nil
}
