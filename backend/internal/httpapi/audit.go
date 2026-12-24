package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/lykart/alertforge/internal/storage"
)

type auditStore interface {
	Audit(context.Context, int64, int) ([]storage.AuditRecord, error)
}

func auditHandler(s auditStore) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			http.Error(w, "Invalid query", http.StatusBadRequest)
			return
		}
		var before int64
		limit := 20
		for k, values := range query {
			n, err := strconv.ParseUint(values[0], 10, 63)
			if len(values) != 1 || err != nil || n == 0 || (k != "before" && k != "limit") || (k == "limit" && n > 100) {
				http.Error(w, "Invalid audit filter", http.StatusBadRequest)
				return
			}
			if k == "limit" {
				limit = int(n)
			} else {
				before = int64(n)
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		rows, err := s.Audit(ctx, before, limit+1)
		if err != nil {
			http.Error(w, "Audit unavailable", http.StatusServiceUnavailable)
			return
		}
		result := struct {
			Data []storage.AuditRecord `json:"data"`
			Next int64                 `json:"next,omitempty"`
		}{Data: rows}
		if len(rows) > limit {
			result.Next = rows[limit-1].Sequence
			result.Data = rows[:limit]
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})
}
