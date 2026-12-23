package httpapi

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage"
)

const (
	listRoute     = "GET /api/v1/alerts"
	detailRoute   = "GET /api/v1/alerts/{id}"
	timelineRoute = "GET /api/v1/alerts/{id}/timeline"
	sourcesRoute  = "GET /api/v1/sources"
)

var sourceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

type readQuery struct {
	id       string
	limit    int
	scope    string
	filter   storage.Filter
	sequence int64
	after    string
}

func validID(s string) bool {
	id, err := uuid.Parse(s)
	return err == nil && id.String() == s
}

func parseQuery(r *http.Request) (readQuery, bool) {
	q := readQuery{id: r.PathValue("id"), limit: 10}
	if len(r.URL.RawQuery) > 32<<10 || q.id != "" && !validID(q.id) {
		return q, false
	}
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return q, false
	}
	if r.Pattern == detailRoute {
		return q, len(params) == 0
	}
	for key, values := range params {
		if len(values) != 1 && key != "label" || values[0] == "" {
			return q, false
		}
		switch key {
		case "limit":
			n, err := strconv.ParseUint(values[0], 10, 8)
			if err != nil || n < 1 || n > 20 {
				return q, false
			}
			q.limit = int(n)
		case "cursor":
		case "from", "to", "status", "source", "label":
			if r.Pattern != listRoute {
				return q, false
			}
		default:
			return q, false
		}
	}
	cursor := params.Get("cursor")
	params.Del("cursor")
	params.Del("limit")
	if r.Pattern == listRoute && !q.parseFilters(params) {
		return q, false
	}
	q.scope = fmt.Sprintf("%x:", sha256.Sum256([]byte(r.URL.Path+"?"+params.Encode())))
	if cursor == "" {
		return q, true
	}
	if len(cursor) > 256 {
		return q, false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	value, ok := strings.CutPrefix(string(raw), q.scope)
	if err != nil || !ok || strings.ContainsAny(cursor, "\r\n") {
		return q, false
	}
	switch r.Pattern {
	case listRoute:
		ns, id, ok := strings.Cut(value, ",")
		start, err := strconv.ParseInt(ns, 10, 64)
		if !ok || err != nil || !validID(id) {
			return q, false
		}
		q.filter.Before = time.Unix(0, start).UTC()
		q.filter.BeforeID = id
	case timelineRoute:
		q.sequence, err = strconv.ParseInt(value, 10, 64)
		if err != nil || q.sequence < 1 {
			return q, false
		}
	case sourcesRoute:
		if !sourceName.MatchString(value) {
			return q, false
		}
		q.after = value
	}
	return q, true
}

func (q readQuery) cursor(value string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(q.scope + value))
}

func (q *readQuery) parseFilters(params url.Values) bool {
	f := &q.filter
	f.Limit = q.limit + 1
	f.SourceID = params.Get("source")
	if f.SourceID != "" && !sourceName.MatchString(f.SourceID) {
		return false
	}
	f.Status = alert.Status(params.Get("status"))
	switch f.Status {
	case "", alert.Firing, alert.Expired, alert.Superseded, alert.Resolved:
	default:
		return false
	}
	for name, dst := range map[string]*time.Time{"from": &f.From, "to": &f.To} {
		if s := params.Get(name); s != "" {
			t, err := time.Parse(time.RFC3339Nano, s)
			if err != nil || !time.Unix(0, t.UnixNano()).Equal(t) {
				return false
			}
			*dst = t.UTC()
		}
	}
	if !f.From.IsZero() && !f.To.IsZero() && !f.From.Before(f.To) {
		return false
	}
	if len(params["label"]) > 16 {
		return false
	}
	f.Labels = make(map[string]string)
	for _, s := range params["label"] {
		k, v, ok := strings.Cut(s, "=")
		if _, duplicate := f.Labels[k]; duplicate || !ok || k == "" || len(k) > 256 || len(v) > 16<<10 || !utf8.ValidString(s) {
			return false
		}
		f.Labels[k] = v
	}
	return true
}
