package httpapi

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

type silenceStore interface {
	denialStore
	Silences(context.Context, string, time.Time) ([]suppression.Silence, error)
	SaveSilence(context.Context, suppression.Silence, string, time.Time) (suppression.Silence, error)
	ExpireSilence(context.Context, string, int64, string, time.Time) (suppression.Silence, error)
}

var _ silenceStore = (*storage.Store)(nil)

func authorizeSilence(w http.ResponseWriter, r *http.Request, store silenceStore, policies auth.Policies, write bool, validOrigin func(*http.Request) bool) (string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if write {
		if policies.Silences == nil {
			http.NotFound(w, r)
			return "", false
		}
		principal, ok := authorizeAdmin(w, r, store, policies.Silences, "silence.write", !validOrigin(r))
		if !ok {
			return "", false
		}
		if principal.Subject == "" {
			return "anonymous", true
		}
		return principal.Subject, true
	}
	if policies.API == nil {
		http.NotFound(w, r)
		return "", false
	}
	if _, status := authorize(w, r, policies.API); status != 0 {
		http.Error(w, http.StatusText(status), status)
		return "", false
	}
	return "", true
}

func registerSilences(mux *http.ServeMux, store silenceStore, policies auth.Policies) {
	slots := make(chan struct{}, 2)
	handle := func(w http.ResponseWriter, r *http.Request) {
		write := r.Method == http.MethodPost
		actor, ok := authorizeSilence(w, r, store, policies, write, validSilenceOrigin)
		if !ok {
			return
		}
		id := r.PathValue("id")
		if r.URL.RawQuery != "" || id != "" && !validID(id) {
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
		if write {
			writeSilence(ctx, w, r, store, id, actor)
			return
		}
		data, err := store.Silences(ctx, id, time.Now().UTC())
		if data == nil {
			data = []suppression.Silence{}
		}
		writable := policies.Silences != nil
		if writable && policies.Silences.Restricted() {
			_, status := policies.Silences.Authorize(r)
			writable = status == 0
		}
		silenceResponse(w, struct {
			Data     []suppression.Silence `json:"data"`
			Writable bool                  `json:"writable"`
		}{data, writable}, err)
	}
	mux.HandleFunc("GET /api/v1/silences", handle)
	mux.HandleFunc("GET /api/v1/silences/{id}", handle)
	mux.HandleFunc("POST /api/v1/silences", handle)
	mux.HandleFunc("POST /api/v1/silences/{id}/expire", handle)
}

func validSilenceOrigin(r *http.Request) bool {
	if v := r.Header.Values("X-AlertForge-Write"); len(v) != 1 || v[0] != "1" {
		return false
	}
	site := r.Header.Values("Sec-Fetch-Site")
	if len(site) != 0 && (len(site) != 1 || site[0] != "same-origin") {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) != 1 {
		return len(origins) == 0
	}
	// A TLS-terminating proxy can preserve the browser's same-origin signal.
	if strings.EqualFold(origins[0], "https://"+r.Host) {
		return r.TLS != nil || len(site) == 1
	}
	return r.TLS == nil && strings.EqualFold(origins[0], "http://"+r.Host)
}

func writeSilence(ctx context.Context, w http.ResponseWriter, r *http.Request, store silenceStore, id, actor string) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		http.Error(w, "Expected application/json", http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "Request exceeds 64 KiB", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if id != "" {
		var input struct {
			Revision int64 `json:"revision"`
		}
		if jsonv2.Unmarshal(body, &input, jsonv2.RejectUnknownMembers(true)) != nil || input.Revision < 1 {
			http.Error(w, "Expected a positive revision", http.StatusBadRequest)
			return
		}
		result, err := store.ExpireSilence(ctx, id, input.Revision, actor, time.Now().UTC())
		silenceResponse(w, result, err)
		return
	}
	s, ok := decodeSilence(body)
	if !ok {
		http.Error(w, "Invalid silence request", http.StatusBadRequest)
		return
	}
	if err := suppression.Validate(s); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	result, err := store.SaveSilence(ctx, s, actor, time.Now().UTC())
	silenceResponse(w, result, err)
}

func decodeSilence(body []byte) (suppression.Silence, bool) {
	var input struct {
		ID       jsontext.Value `json:"id"`
		Revision jsontext.Value `json:"revision"`
		Matchers []struct {
			Name  *string `json:"name"`
			Op    *string `json:"op"`
			Value *string `json:"value"`
		} `json:"matchers"`
		StartsAt *time.Time `json:"startsAt"`
		EndsAt   *time.Time `json:"endsAt"`
		Comment  *string    `json:"comment"`
	}
	var s suppression.Silence
	if jsonv2.Unmarshal(body, &input, jsonv2.RejectUnknownMembers(true)) != nil ||
		input.Matchers == nil || input.StartsAt == nil || input.EndsAt == nil || input.Comment == nil {
		return s, false
	}
	if input.ID != nil || input.Revision != nil {
		if jsonv2.Unmarshal(input.ID, &s.ID) != nil || !validID(s.ID) ||
			jsonv2.Unmarshal(input.Revision, &s.Revision) != nil || s.Revision < 1 {
			return s, false
		}
	}
	for _, m := range input.Matchers {
		if m.Name == nil || m.Op == nil || m.Value == nil {
			return s, false
		}
		s.Matchers = append(s.Matchers, suppression.Matcher{Name: *m.Name, Op: *m.Op, Value: *m.Value})
	}
	s.StartsAt, s.EndsAt, s.Comment = input.StartsAt.UTC(), input.EndsAt.UTC(), *input.Comment
	return s, true
}

func silenceResponse(w http.ResponseWriter, value any, err error) {
	switch {
	case err == nil:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	case errors.Is(err, storage.ErrSilenceConflict):
		http.Error(w, "Silence revision conflict", http.StatusConflict)
	case errors.Is(err, storage.ErrSilenceNotFound):
		http.Error(w, "Silence not found", http.StatusNotFound)
	case errors.Is(err, storage.ErrSilenceInvalid):
		http.Error(w, "Invalid silence", http.StatusUnprocessableEntity)
	case errors.Is(err, storage.ErrSilenceLimit):
		http.Error(w, "Silence limit reached", http.StatusRequestEntityTooLarge)
	default:
		http.Error(w, "State unavailable", http.StatusServiceUnavailable)
	}
}
