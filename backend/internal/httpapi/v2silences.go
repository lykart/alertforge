package httpapi

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/alertmanager/matcher/compat"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/storage"
	"github.com/lykart/alertforge/internal/suppression"
)

type v2SilenceMatcher struct {
	Name    *string `json:"name"`
	Value   *string `json:"value"`
	IsRegex *bool   `json:"isRegex"`
	IsEqual *bool   `json:"isEqual"`
}

type v2Silence struct {
	ID          string             `json:"id"`
	Matchers    []v2SilenceMatcher `json:"matchers"`
	StartsAt    *time.Time         `json:"startsAt"`
	EndsAt      *time.Time         `json:"endsAt"`
	CreatedBy   *string            `json:"createdBy"`
	Comment     *string            `json:"comment"`
	Annotations map[string]string  `json:"annotations,omitempty"`
	UpdatedAt   time.Time          `json:"updatedAt"`
	Status      struct {
		State string `json:"state"`
	} `json:"status"`
}

func registerV2Silences(mux *http.ServeMux, store silenceStore, policies auth.Policies) {
	slots := make(chan struct{}, 2)
	handle := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		write := r.Method == http.MethodPost || r.Method == http.MethodDelete
		policy := policies.API
		if write {
			policy = policies.Silences
		}
		if policy == nil {
			http.NotFound(w, r)
			return
		}
		if write && !validV2SilenceOrigin(r) {
			http.Error(w, "Forbidden write", http.StatusForbidden)
			return
		}
		principal, status := authorize(w, r, policy)
		if status != 0 {
			http.Error(w, http.StatusText(status), status)
			return
		}
		actor := principal.Subject
		if actor == "" {
			actor = "anonymous"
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
		if r.Method == http.MethodPost {
			postV2Silence(ctx, w, r, store, actor)
			return
		}
		now := time.Now().UTC()
		id := r.PathValue("id")
		if id == "" {
			listV2Silences(ctx, w, r, store, now)
			return
		}
		if !validID(id) {
			http.Error(w, "Invalid silence ID", http.StatusBadRequest)
			return
		}
		head, err := v2SilenceHead(ctx, store, id, now)
		if err != nil {
			silenceResponse(w, nil, err)
			return
		}
		if r.Method == http.MethodDelete {
			if head.Status != "expired" {
				if _, err := store.ExpireSilence(ctx, id, head.Revision, actor, now); err != nil {
					silenceResponse(w, nil, err)
					return
				}
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		silenceResponse(w, v2SilenceView(head), nil)
	}
	mux.HandleFunc("GET /api/v2/silences", handle)
	mux.HandleFunc("POST /api/v2/silences", handle)
	mux.HandleFunc("GET /api/v2/silence/{id}", handle)
	mux.HandleFunc("DELETE /api/v2/silence/{id}", handle)
}

func validV2SilenceOrigin(r *http.Request) bool {
	site := r.Header.Values("Sec-Fetch-Site")
	if len(site) != 0 && (len(site) != 1 || site[0] != "same-origin") {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) != 1 {
		return len(origins) == 0
	}
	if strings.EqualFold(origins[0], "https://"+r.Host) {
		return r.TLS != nil || len(site) == 1
	}
	return r.TLS == nil && strings.EqualFold(origins[0], "http://"+r.Host)
}

func v2SilenceHead(ctx context.Context, store silenceStore, id string, now time.Time) (suppression.Silence, error) {
	rows, err := store.Silences(ctx, id, now)
	if err != nil {
		return suppression.Silence{}, err
	}
	if len(rows) == 0 {
		return suppression.Silence{}, storage.ErrSilenceNotFound
	}
	return rows[0], nil
}

func v2SilenceView(s suppression.Silence) v2Silence {
	if !s.ExpiredAt.IsZero() {
		s.EndsAt = s.ExpiredAt
		if s.StartsAt.After(s.EndsAt) {
			s.StartsAt = s.EndsAt
		}
	}
	if s.CreatedBy == nil {
		s.CreatedBy = &s.Actor
	}
	v := v2Silence{ID: s.ID, StartsAt: &s.StartsAt, EndsAt: &s.EndsAt, UpdatedAt: s.UpdatedAt,
		Comment: &s.Comment, CreatedBy: s.CreatedBy, Annotations: s.Annotations}
	v.Status.State = s.Status
	for _, m := range s.Matchers {
		regex, equal := strings.HasSuffix(m.Op, "~"), !strings.HasPrefix(m.Op, "!")
		v.Matchers = append(v.Matchers, v2SilenceMatcher{&m.Name, &m.Value, &regex, &equal})
	}
	return v
}

func listV2Silences(ctx context.Context, w http.ResponseWriter, r *http.Request, store silenceStore, now time.Time) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(r.URL.RawQuery) > 32<<10 {
		http.Error(w, "Invalid query", http.StatusBadRequest)
		return
	}
	states := map[string]bool{"active": true, "pending": true, "expired": true}
	for state := range states {
		if q.Has(state) {
			states[state], err = strconv.ParseBool(q.Get(state))
			if err != nil {
				http.Error(w, "Invalid state filter", http.StatusBadRequest)
				return
			}
		}
	}
	parse := compat.FallbackMatcherParser(slog.New(slog.DiscardHandler))
	var filters []suppression.Matcher
	for _, raw := range q["filter"] {
		m, err := parse(raw, "api")
		if err != nil {
			http.Error(w, "Invalid matcher", http.StatusBadRequest)
			return
		}
		filters = append(filters, suppression.Matcher{Name: m.Name, Op: m.Type.String(), Value: m.Value})
	}
	rows, err := store.Silences(ctx, "", now)
	if err != nil {
		silenceResponse(w, nil, err)
		return
	}
	list := make([]v2Silence, 0, len(rows))
rows:
	for _, s := range rows {
		if !states[s.Status] {
			continue
		}
		for _, filter := range filters {
			if !slices.Contains(s.Matchers, filter) {
				continue rows
			}
		}
		list = append(list, v2SilenceView(s))
	}
	order := map[string]int{"active": 1, "pending": 2, "expired": 3}
	slices.SortStableFunc(list, func(a, b v2Silence) int {
		if a.Status.State != b.Status.State {
			return order[a.Status.State] - order[b.Status.State]
		}
		switch a.Status.State {
		case "pending":
			return a.StartsAt.Compare(*b.StartsAt)
		case "expired":
			return b.EndsAt.Compare(*a.EndsAt)
		default:
			return a.EndsAt.Compare(*b.EndsAt)
		}
	})
	silenceResponse(w, list, nil)
}

func postV2Silence(ctx context.Context, w http.ResponseWriter, r *http.Request, store silenceStore, actor string) {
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
	now := time.Now().UTC()
	s, ok := decodeV2Silence(body, now)
	if err != nil || !ok {
		http.Error(w, "Invalid silence", http.StatusBadRequest)
		return
	}
	result, err := saveV2Silence(ctx, store, s, actor, now)
	if errors.Is(err, storage.ErrSilenceInvalid) {
		http.Error(w, "Invalid silence", http.StatusBadRequest)
		return
	}
	silenceResponse(w, map[string]string{"silenceID": result.ID}, err)
}

func decodeV2Silence(body []byte, now time.Time) (suppression.Silence, bool) {
	var v v2Silence
	var s suppression.Silence
	if jsonv2.Unmarshal(body, &v) != nil || v.CreatedBy == nil || v.Comment == nil || v.StartsAt == nil || v.EndsAt == nil || !v.EndsAt.After(now) {
		return s, false
	}
	s = suppression.Silence{ID: v.ID, StartsAt: v.StartsAt.UTC(), EndsAt: v.EndsAt.UTC(), CreatedBy: v.CreatedBy, Comment: *v.Comment, Annotations: v.Annotations}
	if s.StartsAt.IsZero() {
		s.StartsAt = now
	}
	for _, m := range v.Matchers {
		if m.Name == nil || m.Value == nil || m.IsRegex == nil {
			return s, false
		}
		negative := m.IsEqual != nil && !*m.IsEqual
		op := "="
		switch {
		case negative && *m.IsRegex:
			op = "!~"
		case negative:
			op = "!="
		case *m.IsRegex:
			op = "=~"
		}
		s.Matchers = append(s.Matchers, suppression.Matcher{Name: *m.Name, Op: op, Value: *m.Value})
	}
	return s, suppression.Validate(s) == nil
}

func saveV2Silence(ctx context.Context, store silenceStore, s suppression.Silence, actor string, now time.Time) (suppression.Silence, error) {
	if s.ID != "" {
		head, err := v2SilenceHead(ctx, store, s.ID, now)
		if err != nil {
			return suppression.Silence{}, err
		}
		s.Revision = head.Revision
		sameStart := head.Status == "active" && head.StartsAt.Unix() == s.StartsAt.Unix()
		if slices.Equal(head.Matchers, s.Matchers) && (sameStart || head.Status == "pending" && !s.StartsAt.Before(now)) {
			if sameStart {
				s.StartsAt = head.StartsAt
			}
			return store.SaveSilence(ctx, s, actor, now)
		}
		if head.Status == "expired" {
			s.ID, s.Revision = "", 0
		}
	}
	if s.StartsAt.Before(now) {
		s.StartsAt = now
	}
	if s.ID != "" {
		replacer, ok := store.(interface {
			ReplaceSilence(context.Context, suppression.Silence, string, time.Time) (suppression.Silence, error)
		})
		if !ok {
			return suppression.Silence{}, storage.ErrSilenceConflict
		}
		return replacer.ReplaceSilence(ctx, s, actor, now)
	}
	return store.SaveSilence(ctx, s, actor, now)
}
