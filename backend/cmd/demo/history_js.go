package main

import (
	"cmp"
	"context"
	"database/sql"
	"maps"
	"slices"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage"
)

func (*store) JournalDays() int { return 30 }

func (*store) HistoryStatus(context.Context) (storage.HistoryStatus, error) {
	return storage.HistoryStatus{Available: true}, nil
}

func (*store) SystemStatus(context.Context, time.Time, bool) (storage.SystemStatus, error) {
	return storage.SystemStatus{StateDriver: "memory", HistoryDriver: "memory", Ready: true, Retention: storage.Retention{OccurrenceDays: 90, JournalDays: 30}}, nil
}

func matches(r storage.Record, f storage.Filter) bool {
	if f.SourceID != "" && r.SourceID != f.SourceID || f.Status != "" && r.Occurrence.Status != f.Status {
		return false
	}
	for k, v := range f.Labels {
		if value, ok := r.Labels[k]; !ok || value != v {
			return false
		}
	}
	return true
}

func (s *store) List(ctx context.Context, f storage.Filter) ([]storage.Record, error) {
	var rows []storage.Record
	view, err := s.Suppression(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range s.records {
		at := r.Occurrence.StartsAt
		if !matches(r, f) || at.Before(f.From) || !f.To.IsZero() && !at.Before(f.To) {
			continue
		}
		if !f.Before.IsZero() && (at.After(f.Before) || at.Equal(f.Before) && r.ID >= f.BeforeID) {
			continue
		}
		if f.Muted != nil && *f.Muted != (len(view.Muted[r.ID]) > 0) {
			continue
		}
		rows = append(rows, r)
		if len(rows) == f.Limit {
			break
		}
	}
	return rows, nil
}

func (s *store) Find(_ context.Context, id string) (storage.Record, error) {
	for _, r := range s.records {
		if r.ID == id {
			return r, nil
		}
	}
	return storage.Record{}, sql.ErrNoRows
}

func (s *store) Timeline(_ context.Context, id string, after int64, limit int) ([]storage.Entry, error) {
	var rows []storage.Entry
	for _, e := range s.entries {
		if e.Record.ID == id && e.Sequence > after {
			rows = append(rows, e)
		}
	}
	return rows[:min(limit, len(rows))], nil
}

func (s *store) Recording(_ context.Context, f storage.Filter) ([]storage.Entry, []storage.Entry, error) {
	initial := map[string]storage.Entry{}
	var changes []storage.Entry
	for _, e := range s.entries {
		if !e.ObservedAt.Before(f.To) {
			break
		}
		if !matches(e.Record, f) {
			continue
		}
		if !e.ObservedAt.Before(f.From) {
			changes = append(changes, e)
		} else if e.Record.Occurrence.Status == alert.Firing {
			initial[e.Record.ID] = e
		} else {
			delete(initial, e.Record.ID)
		}
	}
	rows := slices.SortedFunc(maps.Values(initial), func(a, b storage.Entry) int { return cmp.Compare(a.Sequence, b.Sequence) })
	return rows, changes, nil
}

func (s *store) Window(ctx context.Context, from, to time.Time) ([]storage.Entry, error) {
	_, rows, err := s.Recording(ctx, storage.Filter{From: from, To: to})
	return rows, err
}

func (s *store) FiringIDs(ctx context.Context, at time.Time) (map[string]bool, error) {
	rows, _, err := s.Recording(ctx, storage.Filter{From: at, To: at})
	ids := map[string]bool{}
	for _, e := range rows {
		ids[e.Record.ID] = true
	}
	return ids, err
}

func (s *store) Sources(_ context.Context, after string, limit int) ([]storage.SourceStatus, error) {
	var sources []storage.SourceStatus
	for _, id := range []string{"prometheus", "vmalert"} {
		if id <= after {
			continue
		}
		src := storage.SourceStatus{ID: id, LastSeenAt: s.now}
		for _, r := range s.records {
			if r.SourceID == id {
				src.Total++
				if r.Occurrence.Status == alert.Firing {
					src.Active++
				}
			}
		}
		sources = append(sources, src)
	}
	return sources[:min(limit, len(sources))], nil
}

func counts(values map[string]int64) []storage.Count {
	var rows []storage.Count
	for k, v := range values {
		rows = append(rows, storage.Count{Name: k, Count: v})
	}
	slices.SortFunc(rows, func(a, b storage.Count) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Name, b.Name))
	})
	return rows
}

func (s *store) Overview(_ context.Context, now time.Time, window time.Duration, _ bool) (storage.Overview, error) {
	from := now.Add(-window)
	out := storage.Overview{Sources: 2, Activity: make([]storage.Bucket, 24)}
	severity, top := map[string]int64{}, map[string]int64{}
	step := window / time.Duration(len(out.Activity))
	for i := range out.Activity {
		out.Activity[i].From = from.Add(time.Duration(i) * step)
	}
	for _, r := range s.records {
		if r.Occurrence.Status == alert.Firing {
			severity[r.Labels["severity"]]++
			out.Active++
		}
	}
	for _, e := range slices.Backward(s.entries) {
		if e.ObservedAt.Before(from) {
			break
		}
		if !e.ObservedAt.Before(now) {
			continue
		}
		if len(out.Recent) < 10 {
			out.Recent = append(out.Recent, e)
		}
		if e.Kind == "opened" {
			out.Activity[e.ObservedAt.Sub(from)/step].Count++
			top[e.Record.Labels["alertname"]]++
		}
	}
	out.Critical, out.Severity, out.Top = severity["critical"], counts(severity), counts(top)
	return out, nil
}
