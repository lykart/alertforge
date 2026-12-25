package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/prometheus/alertmanager/template"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/companion"
	"github.com/lykart/alertforge/internal/gateway"
	"github.com/lykart/alertforge/internal/suppression"
)

type PolicyDocuments struct {
	Correlation         string               `json:"correlation"`
	Routing             string               `json:"routing"`
	CorrelationOverview *CorrelationOverview `json:"correlationOverview,omitempty"`
	RoutingOverview     *RoutingOverview     `json:"routingOverview,omitempty"`
}

type Adapters struct {
	Policies           PolicyDocuments
	Calendar           *suppression.Policy
	NotificationMode   string
	RoutePrefix        string
	CORSOrigin         string
	Reload             func(context.Context, string) error
	Current            func() Adapters
	Cluster            *Cluster
	AlertmanagerIngest bool
	ResolveTimeout     time.Duration
	ReceiverLabels     map[string]map[string]string
	ReceiverOrder      []string
	PublicConfig       string
	RouteTemplates     *template.Template
	DefaultReceiver    string
	DefaultGroupBy     []string
	EventStaleAfter    time.Duration
	Companion          *companion.Worker
	Gateway            *gateway.Worker
}

type Cluster struct {
	Pages       func() uint64
	Node        string
	Addresses   func() map[string]string
	LastMerge   func() int64
	Failures    func() uint64
	ClockSkew   func() uint64
	SettleUntil time.Time
}

func (a Adapters) routes(services, public http.Handler, policies auth.Policies) (http.Handler, http.Handler) {
	internal, external := http.NewServeMux(), http.NewServeMux()
	internal.Handle("/", services)
	external.Handle("/", public)
	if a.Companion != nil && a.Companion.Webhook && policies.Ingest != nil {
		internal.Handle("POST /api/v2/alertmanager/webhook", companionWebhook(a.Companion, policies.Ingest))
	}
	if policies.API != nil {
		external.Handle("GET /api/v1/companion", protect(policies.API, http.HandlerFunc(a.companionStatus)))
		external.Handle("GET /api/v1/gateway", protect(policies.API, http.HandlerFunc(a.gatewayStatus)))
	}
	return internal, external
}

func (a Adapters) gatewayStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		http.Error(w, "Invalid query", http.StatusBadRequest)
		return
	}
	var result struct {
		Enabled bool `json:"enabled"`
		gateway.Status
	}
	if a.Gateway != nil {
		result.Enabled = true
		result.Status = a.Gateway.Status()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func (a Adapters) companionStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		http.Error(w, "Invalid query", http.StatusBadRequest)
		return
	}
	var result struct {
		Enabled bool `json:"enabled"`
		*companion.Status
	}
	if a.Companion != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		status, err := a.Companion.Store.CompanionStatus(ctx)
		if err != nil {
			http.Error(w, "State unavailable", http.StatusServiceUnavailable)
			return
		}
		result.Enabled, result.Status = true, &status
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func companionWebhook(worker *companion.Worker, policy *auth.Policy) http.Handler {
	slots := make(chan struct{}, 2)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, status := authorize(w, r, policy)
		if status != 0 {
			http.Error(w, http.StatusText(status), status)
			return
		}
		if p.Subject != "" && p.SourceID != worker.Settings.SourceID {
			http.Error(w, "Wrong source", http.StatusForbidden)
			return
		}
		if r.URL.RawQuery != "" {
			http.Error(w, "Invalid query", http.StatusBadRequest)
			return
		}
		if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
			http.Error(w, "Expected application/json", http.StatusUnsupportedMediaType)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "Busy", http.StatusServiceUnavailable)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
		if err != nil {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				http.Error(w, "Payload too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "Invalid body", http.StatusBadRequest)
			return
		}
		at := time.Now().UTC()
		batch, err := companion.DecodeWebhook(data, at)
		if err != nil {
			http.Error(w, "Invalid Alertmanager webhook", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		if err := worker.Store.ObserveCompanion(ctx, worker.Settings, batch, false, at); err != nil {
			http.Error(w, "State unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
