package httpapi

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/storage"
)

type reader interface {
	List(context.Context, storage.Filter) ([]storage.Record, error)
	Find(context.Context, string) (storage.Record, error)
	Timeline(context.Context, string, int64, int) ([]storage.Entry, error)
	Sources(context.Context, string, int) ([]storage.SourceStatus, error)
	HistoryStatus(context.Context) (storage.HistoryStatus, error)
}

type alertView struct {
	ID          string            `json:"id"`
	SourceID    string            `json:"sourceId"`
	Fingerprint string            `json:"fingerprint"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	Status      alert.Status      `json:"status"`
	Revision    uint64            `json:"revision"`
	StartsAt    time.Time         `json:"startsAt"`
	FirstSeenAt time.Time         `json:"firstSeenAt"`
	LastSeenAt  time.Time         `json:"lastSeenAt"`
	ValidUntil  time.Time         `json:"validUntil,omitzero"`
	EndsAt      time.Time         `json:"endsAt,omitzero"`
}

func view(r storage.Record) alertView {
	o := r.Occurrence
	if o.Annotations == nil {
		o.Annotations = map[string]string{}
	}
	return alertView{
		ID: r.ID, SourceID: r.SourceID, Fingerprint: hex.EncodeToString(o.Fingerprint[:]),
		Labels: r.Labels, Annotations: o.Annotations, Status: o.Status, Revision: o.Revision,
		StartsAt: o.StartsAt, FirstSeenAt: o.FirstSeenAt, LastSeenAt: o.LastSeenAt,
		ValidUntil: o.ValidUntil, EndsAt: o.EndsAt,
	}
}

type changeView struct {
	Sequence   int64     `json:"sequence"`
	Kind       string    `json:"kind"`
	ObservedAt time.Time `json:"observedAt"`
	Alert      alertView `json:"alert"`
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

func readHandler(store reader, policy *auth.Policy) http.Handler {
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
		stats, err := store.HistoryStatus(ctx)
		if err != nil {
			http.Error(w, "State unavailable", http.StatusServiceUnavailable)
			return
		}
		resp := readResponse{History: historyView{stats.Available, stats.PendingBytes, stats.Dropped, stats.FirstGapAt, stats.LastGapAt}}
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
	for _, pattern := range []string{listRoute, detailRoute, timelineRoute, sourcesRoute} {
		mux.Handle(pattern, read)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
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
		items := make([]alertView, len(rows))
		for i, r := range rows {
			items[i] = view(r)
		}
		resp.Data = items
	case detailRoute:
		r, err := s.Find(ctx, q.id)
		if err != nil {
			return err
		}
		resp.Data = view(r)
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
		items := make([]changeView, len(rows))
		for i, r := range rows {
			items[i] = changeView{r.Sequence, r.Kind, r.ObservedAt, view(r.Record)}
		}
		resp.Data = items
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
