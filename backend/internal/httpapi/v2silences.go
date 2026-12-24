package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/alertmanager/matcher/compat"
	"github.com/prometheus/common/model"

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
		if _, err := uuid.Parse(id); err != nil {
			silenceValidationError(w, 601, fmt.Sprintf("silenceID in path must be of type uuid: %q", id))
			return
		}
		head, err := v2SilenceHead(ctx, store, id, now)
		if errors.Is(err, storage.ErrSilenceNotFound) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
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
		writeV2Silence(w, http.StatusOK, v2SilenceView(head))
	}
	mux.HandleFunc("GET /api/v2/silences", handle)
	mux.HandleFunc("POST /api/v2/silences", handle)
	mux.HandleFunc("GET /api/v2/silence/{id}", handle)
	mux.HandleFunc("DELETE /api/v2/silence/{id}", handle)
}

func writeV2Silence(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = jsonv2.MarshalWrite(w, value, jsonv2.WithMarshalers(jsonv2.MarshalFunc(func(t time.Time) ([]byte, error) {
		return json.Marshal(t.UTC().Format("2006-01-02T15:04:05.000Z"))
	})))
}

func silenceValidationError(w http.ResponseWriter, code int, message string) {
	status := code
	if code >= 600 {
		status = http.StatusUnprocessableEntity
	}
	writeV2Silence(w, status, struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{code, message})
}

func validV2SilenceOrigin(r *http.Request) bool {
	if r.PathValue("corsOrigin") != "" && len(r.Header.Values("Cookie")) == 0 {
		return true
	}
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
	if len(r.URL.RawQuery) > 32<<10 {
		http.Error(w, "Invalid query", http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	states := map[string]bool{"active": v2Flag(q["active"]), "pending": v2Flag(q["pending"]), "expired": v2Flag(q["expired"])}
	matchers, err := v2Matchers(q["filter"])
	if err != nil {
		writeV2Silence(w, http.StatusBadRequest, err.Error())
		return
	}
	var filters []suppression.Matcher
	for _, m := range matchers {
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
	writeV2Silence(w, http.StatusOK, list)
}

func postV2Silence(ctx context.Context, w http.ResponseWriter, r *http.Request, store silenceStore, actor string) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		if media == "" {
			media = "application/octet-stream"
		}
		silenceValidationError(w, 415, fmt.Sprintf("unsupported media type %q, only [application/json] are allowed", media))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "Request exceeds 64 KiB", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		http.Error(w, "Invalid silence", http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()
	s, ok := decodeV2Silence(w, body, now)
	if !ok {
		return
	}
	result, err := saveV2Silence(ctx, store, s, actor, now)
	if errors.Is(err, storage.ErrSilenceNotFound) {
		writeV2Silence(w, http.StatusNotFound, "silence not found")
		return
	}
	if errors.Is(err, storage.ErrSilenceInvalid) {
		writeV2Silence(w, http.StatusBadRequest, "invalid silence")
		return
	}
	silenceResponse(w, map[string]string{"silenceID": result.ID}, err)
}

func parseSilenceTime(data []byte, dest *time.Time) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value == "" {
		*dest = time.Time{}
		return nil
	}
	var err error
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", time.DateTime, time.DateOnly} {
		*dest, err = time.Parse(layout, value)
		if err == nil {
			return nil
		}
	}
	return err
}

func decodeV2Silence(w http.ResponseWriter, body []byte, now time.Time) (suppression.Silence, bool) {
	var v v2Silence
	var s suppression.Silence
	required := func(field string) (suppression.Silence, bool) {
		silenceValidationError(w, 602, field+" in body is required")
		return s, false
	}
	invalid := func(message string) (suppression.Silence, bool) {
		writeV2Silence(w, http.StatusBadRequest, message)
		return s, false
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return required("silence")
	}
	if err := jsonv2.Unmarshal(body, &v, jsonv2.WithUnmarshalers(jsonv2.UnmarshalFunc(parseSilenceTime))); err != nil {
		message := "invalid JSON"
		var parseError *time.ParseError
		switch {
		case errors.Is(err, io.ErrUnexpectedEOF):
			message = "unexpected EOF"
		case errors.As(err, &parseError):
			message = parseError.Error()
		}
		silenceValidationError(w, 400, `parsing silence body from "" failed, because `+message)
		return s, false
	}
	switch {
	case v.Comment == nil:
		return required("comment")
	case v.CreatedBy == nil:
		return required("createdBy")
	case v.EndsAt == nil:
		return required("endsAt")
	case v.Matchers == nil:
		return required("matchers")
	case len(v.Matchers) == 0:
		silenceValidationError(w, 612, "matchers in body should have at least 1 items")
		return s, false
	}
	for i, m := range v.Matchers {
		switch {
		case m.IsRegex == nil:
			return required(fmt.Sprintf("matchers.%d.isRegex", i))
		case m.Name == nil:
			return required(fmt.Sprintf("matchers.%d.name", i))
		case m.Value == nil:
			return required(fmt.Sprintf("matchers.%d.value", i))
		}
	}
	if v.StartsAt == nil {
		return required("startsAt")
	}
	if !v.StartsAt.Before(*v.EndsAt) {
		return invalid("Failed to create silence: start time must be before end time")
	}
	if !v.EndsAt.After(now) {
		return invalid("Failed to create silence: end time can't be in the past")
	}
	s = suppression.Silence{ID: v.ID, StartsAt: v.StartsAt.UTC(), EndsAt: v.EndsAt.UTC(), CreatedBy: v.CreatedBy, Comment: *v.Comment, Annotations: v.Annotations}
	if s.StartsAt.IsZero() {
		s.StartsAt = now
	}
	for i, m := range v.Matchers {
		if !compat.IsValidLabelName(model.LabelName(*m.Name)) {
			return invalid(fmt.Sprintf("invalid silence: invalid label matcher %d in set 0: invalid label name %q", i, *m.Name))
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
	if err := suppression.Validate(s); err != nil {
		if errors.Is(err, suppression.ErrMatcherBudget) {
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			return s, false
		}
		return invalid("invalid silence: " + err.Error())
	}
	return s, true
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
