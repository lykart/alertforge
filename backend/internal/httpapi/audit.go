package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/storage"
)

type denialStore interface {
	RecordDenial(context.Context, string, string, time.Time) error
}

type auditStore interface {
	denialStore
	Audit(context.Context, int64, int) ([]storage.AuditRecord, error)
	SilenceAudit(context.Context, int64, int) ([]storage.AuditRecord, error)
}

func authorizeAdmin(w http.ResponseWriter, r *http.Request, s denialStore, policy *auth.Policy, resource string, blocked bool) (auth.Principal, bool) {
	w.Header().Set("Cache-Control", "no-store")
	principal, status := policy.Authorize(r)
	if blocked {
		status = http.StatusForbidden
	}
	if status == 0 {
		return principal, true
	}
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", policy.Challenge)
	}
	if status == http.StatusForbidden {
		recordDenial(r, s, policy.AuditActor(principal), resource)
	}
	http.Error(w, http.StatusText(status), status)
	return auth.Principal{}, false
}

func recordDenial(r *http.Request, s denialStore, actor, resource string) {
	if actor == "anonymous" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
	defer cancel()
	if err := s.RecordDenial(ctx, actor, resource, time.Now().UTC()); err != nil {
		slog.Error("cannot persist authorization denial", "resource", resource)
	}
}

func auditHandler(s auditStore, policy *auth.Policy, list func(context.Context, int64, int) ([]storage.AuditRecord, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := authorizeAdmin(w, r, s, policy, "audit.read", false); !ok {
			return
		}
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
		rows, err := list(ctx, before, limit+1)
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
