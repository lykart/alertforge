package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/correlation"
	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/replay"
	"github.com/lykart/alertforge/internal/routing"
	"github.com/lykart/alertforge/internal/storage"
)

type reader interface {
	OpenIncidents(context.Context) ([]incident.Incident, error)
	routing.Reader
	correlation.Reader
	Incidents(context.Context, string, int64, int) ([]storage.Decision, error)
	Notifications(context.Context, string, int64, int) ([]notification.Job, error)
	Suppression(context.Context) (storage.SuppressionView, error)
	IncidentDecisions(context.Context, string, int64, int) ([]storage.Decision, error)
	Overview(context.Context, time.Time, time.Duration, bool) (storage.Overview, error)
	List(context.Context, storage.Filter) ([]storage.Record, error)
	Find(context.Context, string) (storage.Record, error)
	Timeline(context.Context, string, int64, int) ([]storage.Entry, error)
	Sources(context.Context, string, int) ([]storage.SourceStatus, error)
	SystemStatus(context.Context, time.Time, bool) (storage.SystemStatus, error)
}

type sourceView struct {
	ID         string    `json:"id"`
	LastSeenAt time.Time `json:"lastSeenAt"`
	Active     int64     `json:"active"`
	Total      int64     `json:"total"`
}

type historyView struct {
	Available    bool      `json:"available"`
	PendingBytes int64     `json:"pendingBytes"`
	Dropped      int64     `json:"dropped"`
	FirstGapAt   time.Time `json:"firstGapAt,omitzero"`
	LastGapAt    time.Time `json:"lastGapAt,omitzero"`
}

type readResponse struct {
	Data       any         `json:"data,omitempty"`
	NextCursor string      `json:"nextCursor,omitempty"`
	History    historyView `json:"history"`
	Error      string      `json:"error,omitempty"`
}

func (a Adapters) readHandler(store reader, policy *auth.Policy, version string) http.Handler {
	if policy == nil {
		return http.NotFoundHandler()
	}
	mux := http.NewServeMux()
	slots := make(chan struct{}, 2)
	read := protect(policy, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, ok := parseQuery(r)
		if !ok {
			http.Error(w, "Invalid query or ID", http.StatusBadRequest)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "Busy", http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		current := a
		if a.Current != nil && (r.Pattern == policiesRoute || r.Pattern == traceRoute || r.Pattern == compareRoutingRoute) {
			current = a.Current()
		}
		if r.Method == http.MethodPost {
			current.previewRules(ctx, w, r, store, q)
			return
		}
		if r.Pattern == replayRoute {
			result, err := replay.Run(ctx, store, q.filter, time.Now())
			if errors.Is(err, storage.ErrRecordingLimit) {
				http.Error(w, "Narrow the replay window or filters", http.StatusRequestEntityTooLarge)
				return
			}
			if err != nil {
				http.Error(w, "Replay unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(result)
			return
		}
		if r.Pattern == groupIncidentsRoute {
			open, err := store.OpenIncidents(ctx)
			if err != nil {
				http.Error(w, "State unavailable", http.StatusServiceUnavailable)
				return
			}
			links := make(map[string][]string)
			for _, i := range open {
				links[i.GroupID] = append(links[i.GroupID], i.ID)
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(links)
			return
		}
		if r.Pattern == policiesRoute {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(current.Policies)
			return
		}
		if r.Pattern == suppressionRoute {
			view, err := store.Suppression(ctx)
			if err != nil {
				http.Error(w, "State unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(view)
			return
		}
		if r.Pattern == notificationsRoute {
			data, err := store.Notifications(ctx, q.state, q.sequence, q.limit+1)
			for i := range data {
				if data[i].History == nil {
					data[i].History = []notification.Attempt{}
				}
				if data[i].Subjects == nil {
					data[i].Subjects = []notification.Subject{}
				}
			}
			writeStatePage(w, q, a.NotificationMode, data, err, func(j notification.Job) int64 { return j.Sequence })
			return
		}
		if r.Pattern == incidentsRoute || r.Pattern == incidentRoute {
			a.writeIncidents(ctx, w, store, q)
			return
		}
		stats, err := store.HistoryStatus(ctx)
		if err != nil {
			http.Error(w, "State unavailable", http.StatusServiceUnavailable)
			return
		}
		resp := readResponse{History: historyView{stats.Available, stats.PendingBytes, stats.Dropped, stats.FirstGapAt, stats.LastGapAt}}
		if r.Pattern == overviewRoute {
			writeOverview(ctx, w, store, q.window, resp.History)
			return
		}
		if r.Pattern == systemRoute {
			status, err := store.SystemStatus(ctx, time.Now(), stats.Available)
			if err != nil {
				http.Error(w, "State unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(systemView{
				Version: version, StateDriver: status.StateDriver, HistoryDriver: status.HistoryDriver,
				Split: status.Split, Ready: status.Ready, History: resp.History, ExportLagSeconds: status.ExportLagSeconds,
				StateBytes: status.StateBytes, HistoryBytes: status.HistoryBytes,
				Retention: map[string]int{"occurrenceDays": status.Retention.OccurrenceDays, "journalDays": status.Retention.JournalDays},
			})
			return
		}
		code := http.StatusOK
		if !stats.Available && r.Pattern != sourcesRoute {
			resp.Error = "History unavailable"
			code = http.StatusServiceUnavailable
		} else {
			if err := resp.fetch(ctx, store, r.Pattern, q); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					http.Error(w, "Not found", http.StatusNotFound)
					return
				}
				http.Error(w, "Read unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(resp)
	}))
	for _, pattern := range []string{listRoute, detailRoute, timelineRoute, sourcesRoute, systemRoute, replayRoute, overviewRoute, incidentsRoute, incidentRoute, notificationsRoute, suppressionRoute, policiesRoute, groupIncidentsRoute} {
		mux.Handle(pattern, read)
	}
	for _, pattern := range []string{validateRulesRoute, importRulesRoute, compareRulesRoute, correlationRoute, traceRoute, compareRoutingRoute, compareCorrelationRoute} {
		mux.Handle(pattern, read)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func (a Adapters) writeIncidents(ctx context.Context, w http.ResponseWriter, s reader, q readQuery) {
	var data []storage.Decision
	var err error
	if q.id == "" {
		data, err = s.Incidents(ctx, q.state, q.sequence, q.limit+1)
	} else {
		data, err = s.IncidentDecisions(ctx, q.id, q.sequence, q.limit+1)
	}
	writeStatePage(w, q, a.NotificationMode, data, err, func(d storage.Decision) int64 { return d.Sequence })
}

func writeStatePage[T any](w http.ResponseWriter, q readQuery, mode string, data []T, err error, sequence func(T) int64) {
	var page struct {
		NotificationMode string `json:"notificationMode"`
		Data             []T    `json:"data"`
		Next             int64  `json:"next,omitempty"`
	}
	if mode == "" {
		mode = "disabled"
	}
	page.NotificationMode = mode
	page.Data = data
	if err != nil {
		http.Error(w, "State unavailable", http.StatusServiceUnavailable)
		return
	}
	if len(page.Data) == 0 && q.id != "" && q.sequence == 0 {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	if page.Data == nil {
		page.Data = []T{}
	}
	if len(page.Data) > q.limit {
		page.Data = page.Data[:q.limit]
		page.Next = sequence(page.Data[q.limit-1])
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(page)
}

type systemView struct {
	Version          string         `json:"version"`
	StateDriver      string         `json:"stateDriver"`
	HistoryDriver    string         `json:"historyDriver"`
	Split            bool           `json:"split"`
	Ready            bool           `json:"ready"`
	History          historyView    `json:"history"`
	ExportLagSeconds float64        `json:"exportLagSeconds"`
	StateBytes       *int64         `json:"stateBytes,omitempty"`
	HistoryBytes     *int64         `json:"historyBytes,omitempty"`
	Retention        map[string]int `json:"retention"`
}

func (resp *readResponse) fetch(ctx context.Context, s reader, route string, q readQuery) error {
	switch route {
	case listRoute:
		rows, err := s.List(ctx, q.filter)
		if err != nil {
			return err
		}
		if len(rows) > q.limit {
			rows = rows[:q.limit]
			last := rows[q.limit-1]
			resp.NextCursor = q.cursor(fmt.Sprintf("%d,%s", last.Occurrence.StartsAt.UnixNano(), last.ID))
		}
		items := make([]history.Alert, len(rows))
		for i, r := range rows {
			items[i] = history.View(r)
		}
		resp.Data = items
	case detailRoute:
		r, err := s.Find(ctx, q.id)
		if err != nil {
			return err
		}
		resp.Data = history.View(r)
	case timelineRoute:
		rows, err := s.Timeline(ctx, q.id, q.sequence, q.limit+1)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			if _, err := s.Find(ctx, q.id); err != nil {
				return err
			}
		}
		if len(rows) > q.limit {
			rows = rows[:q.limit]
			resp.NextCursor = q.cursor(strconv.FormatInt(rows[q.limit-1].Sequence, 10))
		}
		resp.Data = history.Changes(rows)
	case sourcesRoute:
		rows, err := s.Sources(ctx, q.after, q.limit+1)
		if err != nil {
			return err
		}
		if len(rows) > q.limit {
			rows = rows[:q.limit]
			resp.NextCursor = q.cursor(rows[q.limit-1].ID)
		}
		items := make([]sourceView, len(rows))
		for i, r := range rows {
			items[i] = sourceView{r.ID, r.LastSeenAt, r.Active, r.Total}
		}
		resp.Data = items
	}
	return nil
}
