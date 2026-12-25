package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/event"
	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/storage"
)

type eventStore interface {
	ApplyEvents(context.Context, string, event.Batch, time.Time) (event.Receipt, error)
	Events(context.Context, event.Filter, time.Time, time.Duration) (event.Report, error)
}

func registerEvents(internal, external *http.ServeMux, store eventStore, policies auth.Policies, staleAfter time.Duration) {
	writes, reads := make(chan struct{}, maxInFlight), make(chan struct{}, 2)
	handle := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		policy, slots := policies.API, reads
		if r.Method == http.MethodPost {
			policy, slots = policies.Ingest, writes
		}
		principal, status := authorize(w, r, policy)
		if status != 0 {
			http.Error(w, http.StatusText(status), status)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "Busy", http.StatusServiceUnavailable)
			return
		}
		if r.Method == http.MethodPost {
			ingestEvents(w, r, store, principal.SourceID)
			return
		}
		at := time.Now().UTC()
		filter, ok := parseEventFilter(r.URL.RawQuery, at)
		if !ok {
			http.Error(w, "Invalid query", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		report, err := store.Events(ctx, filter, at, staleAfter)
		if report.Data == nil {
			report.Data = []event.Record{}
		}
		if report.Daily == nil {
			report.Daily = []event.Daily{}
		}
		if report.Sources == nil {
			report.Sources = []event.Source{}
		}
		eventResponse(w, report, err)
	}
	if policies.Ingest != nil {
		internal.HandleFunc("POST /api/v1/events", handle)
	}
	if policies.API != nil {
		external.HandleFunc("GET /api/v1/events", handle)
	}
}

func ingestEvents(w http.ResponseWriter, r *http.Request, store eventStore, source string) {
	if r.URL.RawQuery != "" {
		http.Error(w, "Invalid query", http.StatusBadRequest)
		return
	}
	media, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	charset, specified := params["charset"]
	encoding := r.Header.Values("Content-Encoding")
	if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 ||
		specified && !strings.EqualFold(charset, "utf-8") ||
		len(encoding) > 1 || len(encoding) == 1 && !strings.EqualFold(encoding[0], "identity") {
		http.Error(w, "Expected application/json", http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			http.Error(w, "Payload too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "Invalid body", http.StatusBadRequest)
		}
		return
	}
	at := time.Now().UTC()
	batch, err := event.Decode(body, at)
	if err != nil {
		http.Error(w, "Invalid event batch", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	receipt, err := store.ApplyEvents(ctx, source, batch, at)
	eventResponse(w, receipt, err)
}

func eventResponse(w http.ResponseWriter, result any, err error) {
	switch {
	case errors.Is(err, storage.ErrEventConflict):
		http.Error(w, "Event conflict", http.StatusConflict)
	case errors.Is(err, storage.ErrEventLimit):
		http.Error(w, "Event limit exceeded", http.StatusRequestEntityTooLarge)
	case err != nil:
		http.Error(w, "Events unavailable", http.StatusServiceUnavailable)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	}
}

func parseEventFilter(raw string, at time.Time) (event.Filter, bool) {
	const day = 24 * time.Hour
	today := at.UTC().Truncate(day)
	f := event.Filter{From: today.Add(-6 * day), To: today.Add(day), Limit: 20}
	if len(raw) > 32<<10 {
		return f, false
	}
	params, err := url.ParseQuery(raw)
	if err != nil {
		return f, false
	}
	for key, values := range params {
		if len(values) != 1 || values[0] == "" {
			return f, false
		}
		v := values[0]
		switch key {
		case "source":
			if !history.ValidSource(v) {
				return f, false
			}
			f.SourceID = v
		case "type":
			if !event.ValidType(v) {
				return f, false
			}
			f.Type = v
		case "from":
			f.From, err = time.Parse(time.DateOnly, v)
		case "to":
			f.To, err = time.Parse(time.DateOnly, v)
		case "before":
			n, err := strconv.ParseUint(v, 10, 63)
			if err != nil || n == 0 {
				return f, false
			}
			f.Before = int64(n)
		case "limit":
			n, err := strconv.ParseUint(v, 10, 8)
			if err != nil || n == 0 || n > 100 {
				return f, false
			}
			f.Limit = int(n)
		default:
			return f, false
		}
		if err != nil {
			return f, false
		}
	}
	return f, f.From.Before(f.To) && f.To.Sub(f.From) <= 90*day &&
		!f.From.Before(today.Add(-729*day)) && !f.To.After(today.Add(day))
}
