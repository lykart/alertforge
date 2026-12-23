package httpapi

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/replay"
	"github.com/lykart/alertforge/internal/storage"
)

const (
	listRoute     = "GET /api/v1/alerts"
	detailRoute   = "GET /api/v1/alerts/{id}"
	timelineRoute = "GET /api/v1/alerts/{id}/timeline"
	sourcesRoute  = "GET /api/v1/sources"
	systemRoute   = "GET /api/v1/system"
	replayRoute   = "GET /api/v1/replay"
	overviewRoute = "GET /api/v1/overview"
)

type readQuery struct {
	id       string
	limit    int
	scope    string
	filter   storage.Filter
	sequence int64
	after    string
	window   time.Duration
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
	if r.Pattern == detailRoute || r.Pattern == systemRoute {
		return q, len(params) == 0
	}
	if r.Pattern == overviewRoute {
		q.window = 24 * time.Hour
		if len(params) == 0 {
			return q, true
		}
		if len(params) != 1 || len(params["window"]) != 1 {
			return q, false
		}
		switch params.Get("window") {
		case "1h":
			q.window = time.Hour
		case "6h":
			q.window = 6 * time.Hour
		case "24h":
		case "7d":
			q.window = 7 * 24 * time.Hour
		default:
			return q, false
		}
		return q, true
	}
	for key, values := range params {
		if len(values) != 1 && key != "label" || values[0] == "" {
			return q, false
		}
		if r.Pattern == replayRoute {
			if key != "from" && key != "to" && key != "source" && key != "label" {
				return q, false
			}
			continue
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
	if r.Pattern == replayRoute {
		q.filter, err = replay.Parse(params.Get("from"), params.Get("to"), params.Get("source"), params["label"])
		return q, err == nil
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
		if !history.ValidSource(value) {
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
	f, err := history.Filter(params.Get("from"), params.Get("to"), params.Get("source"), params["label"])
	if err != nil {
		return false
	}
	f.Limit = q.limit + 1
	f.Status = alert.Status(params.Get("status"))
	switch f.Status {
	case "", alert.Firing, alert.Expired, alert.Superseded, alert.Resolved:
	default:
		return false
	}
	q.filter = f
	return true
}
