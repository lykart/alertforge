package httpapi

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/storage"
)

const readinessTimeout = time.Second

type backend interface {
	reader
	denialStore
	Ready(context.Context) error
	Collector() prometheus.Collector
	Apply(context.Context, []storage.Input) error
}

func authorize(w http.ResponseWriter, r *http.Request, policy *auth.Policy) (auth.Principal, int) {
	principal, status := policy.Authorize(r)
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", policy.Challenge)
	}
	return principal, status
}

func protect(policy *auth.Policy, next http.Handler) http.Handler {
	if policy == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, status := authorize(w, r, policy); status != 0 {
			http.Error(w, http.StatusText(status), status)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func handler(ctx context.Context, version string, store backend, policies auth.Policies, adapters Adapters) http.Handler {
	registry := prometheus.NewRegistry()
	build := prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "alertforge_build_info",
		Help:        "AlertForge build information.",
		ConstLabels: prometheus.Labels{"version": version},
	})
	build.Set(1)
	registry.MustRegister(build, collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}), store.Collector())
	if c := adapters.Cluster; c != nil {
		if c.ClockSkew != nil {
			registry.MustRegister(prometheus.NewCounterFunc(prometheus.CounterOpts{
				Name: "alertforge_gossip_clock_skew_total", Help: "Gossip batches with data more than one minute ahead of the local clock.",
			}, func() float64 { return float64(c.ClockSkew()) }))
		}
		registry.MustRegister(
			prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "alertforge_gossip_pages_applied_total", Help: "Successfully applied incremental state pages."}, func() float64 { return float64(c.Pages()) }),
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "alertforge_gossip_members", Help: "Locally visible live gossip members including this node."}, func() float64 { return float64(len(c.Addresses())) }),
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "alertforge_gossip_last_merge_timestamp_seconds", Help: "Unix time of the last successful remote snapshot merge."}, func() float64 { return float64(c.LastMerge()) }),
			prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "alertforge_gossip_state_errors_total", Help: "Failed local snapshot or remote merge operations."}, func() float64 { return float64(c.Failures()) }),
		)
	}

	mux := http.NewServeMux()
	if policies.Reload != nil && adapters.Reload != nil {
		mux.HandleFunc("POST /-/reload", func(w http.ResponseWriter, r *http.Request) {
			principal, ok := authorizeAdmin(w, r, store, policies.Reload, "config.reload", false)
			if !ok {
				return
			}
			actor := policies.Reload.AuditActor(principal)
			if len(r.Header.Values("Origin")) != 0 || len(r.Header.Values("Sec-Fetch-Site")) != 0 {
				recordDenial(r, store, actor, "config.reload")
				http.Error(w, "browser reload denied", http.StatusForbidden)
				return
			}
			if err := adapters.Reload(r.Context(), actor); err != nil {
				slog.Error("reload rejected", "reason", err)
				http.Error(w, "reload failed", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		})
	}
	if policies.Ingest != nil {
		mux.Handle("POST /api/v2/alerts", newIngest(store, policies.Ingest, registry, adapters))
	}
	mux.Handle("GET /metrics", protect(policies.Metrics, promhttp.HandlerFor(registry, promhttp.HandlerOpts{MaxRequestsInFlight: 4})))
	health := protect(policies.Probes, http.HandlerFunc(probeOK))
	mux.Handle("GET /healthz", health)
	mux.Handle("GET /-/healthy", health)
	ready := protect(policies.Probes, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ctx.Err() != nil {
			http.Error(w, "shutting down", http.StatusServiceUnavailable)
			return
		}
		probe, cancel := context.WithTimeout(r.Context(), readinessTimeout)
		defer cancel()
		if err := store.Ready(probe); err != nil || probe.Err() != nil || ctx.Err() != nil {
			http.Error(w, "state storage unavailable", http.StatusServiceUnavailable)
			return
		}
		probeOK(w, r)
	}))
	mux.Handle("GET /readyz", ready)
	mux.Handle("GET /-/ready", ready)
	return mux
}

func probeOK(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/-/healthy" || r.URL.Path == "/-/ready" {
		_, _ = w.Write([]byte("OK"))
		return
	}
	w.WriteHeader(http.StatusOK)
}

func newServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    32 << 10,
	}
}

type serverStore interface {
	backend
	eventStore
}

func Serve(ctx context.Context, address, internal, version string, store serverStore, policies auth.Policies, adapters Adapters, publicTLS *tls.Config) error {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	services, public := adapters.routes(handler(ctx, version, store, policies, adapters), adapters.publicHandler(store, policies, version), policies)
	writes, reads := http.NewServeMux(), http.NewServeMux()
	writes.Handle("/", services)
	reads.Handle("/", public)
	registerEvents(writes, reads, store, policies, adapters.EventStaleAfter)
	if policies.API != nil {
		reads.Handle("GET /api/v2/status", protect(policies.API, v2Status(version, adapters)))
	}
	if s, ok := store.(silenceStore); ok {
		registerV2Silences(reads, s, policies)
	}
	if active, ok := store.(activeStore); ok && policies.API != nil {
		registerActive(reads, active, policies.API, adapters)
	}
	listeners := []net.Listener{listener}
	if internal != "" {
		second, err := net.Listen("tcp", internal)
		if err != nil {
			return errors.Join(err, listener.Close())
		}
		listeners = append(listeners, second)
	}
	return serveListeners(ctx, version, writes, reads, listeners, adapters, publicTLS)
}

func serveListeners(ctx context.Context, version string, services, public http.Handler, listeners []net.Listener, adapters Adapters, publicTLS *tls.Config) error {
	if len(listeners) == 1 {
		mux := http.NewServeMux()
		mux.Handle("POST /api/v1/events", services)
		mux.Handle("GET /api/v2/alerts", public)
		mux.Handle("GET /api/v2/alerts/groups", public)
		mux.Handle("GET /api/v2/status", public)
		mux.Handle("/api/v2/silences", public)
		mux.Handle("/api/v2/silence/", public)
		mux.Handle("GET /api/v2/receivers", public)
		mux.Handle("/auth/", public)
		mux.Handle("/api/v1/", public)
		mux.Handle("GET /{$}", public)
		mux.Handle("/ui", public)
		mux.Handle("/ui/", public)
		mux.Handle("/", services)
		services = mux
	}
	servers := make([]*http.Server, len(listeners))
	done := make(chan error, len(servers))
	for i, listener := range listeners {
		h := services
		if i == 0 {
			if len(listeners) == 2 {
				h = public
			}
			h = adapters.webHandler(h)
		}
		server := newServer(h)
		servers[i] = server
		slog.Info("listening", "address", listener.Addr().String(), "version", version)
		if i == 0 && publicTLS != nil {
			server.TLSConfig = publicTLS
			go func() { done <- server.ServeTLS(listener, "", "") }()
		} else {
			go func() { done <- server.Serve(listener) }()
		}
	}

	var err error
	remaining := len(servers)
	select {
	case err = <-done:
		remaining--
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	timeout, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stopped := make(chan error, len(servers))
	for _, server := range servers {
		go func() {
			shutdownErr := server.Shutdown(timeout)
			if shutdownErr != nil {
				shutdownErr = errors.Join(shutdownErr, server.Close())
			}
			stopped <- shutdownErr
		}()
	}
	for range servers {
		err = errors.Join(err, <-stopped)
	}
	for range remaining {
		if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
			err = errors.Join(err, serveErr)
		}
	}
	return err
}
