package httpapi

import (
	"context"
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

func handler(ctx context.Context, version string, store backend, policies auth.Policies) http.Handler {
	registry := prometheus.NewRegistry()
	build := prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "alertforge_build_info",
		Help:        "AlertForge build information.",
		ConstLabels: prometheus.Labels{"version": version},
	})
	build.Set(1)
	registry.MustRegister(build, collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}), store.Collector())

	mux := http.NewServeMux()
	if policies.Ingest != nil {
		mux.Handle("POST /api/v2/alerts", newIngest(store, policies.Ingest, registry))
	}
	mux.Handle("GET /metrics", protect(policies.Metrics, promhttp.HandlerFor(registry, promhttp.HandlerOpts{MaxRequestsInFlight: 4})))
	mux.Handle("GET /healthz", protect(policies.Probes, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	mux.Handle("GET /readyz", protect(policies.Probes, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		w.WriteHeader(http.StatusOK)
	})))
	return mux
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

func Serve(ctx context.Context, address, internal, version string, store serverStore, policies auth.Policies, adapters Adapters) error {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	services, public := adapters.routes(handler(ctx, version, store, policies), publicHandler(store, policies, version), policies)
	writes, reads := http.NewServeMux(), http.NewServeMux()
	writes.Handle("/", services)
	reads.Handle("/", public)
	registerEvents(writes, reads, store, policies, adapters.EventStaleAfter)
	listeners := []net.Listener{listener}
	if internal != "" {
		second, err := net.Listen("tcp", internal)
		if err != nil {
			return errors.Join(err, listener.Close())
		}
		listeners = append(listeners, second)
	}
	return serveListeners(ctx, version, writes, reads, listeners)
}

func serveListeners(ctx context.Context, version string, services, public http.Handler, listeners []net.Listener) error {
	if len(listeners) == 1 {
		mux := http.NewServeMux()
		mux.Handle("POST /api/v1/events", services)
		mux.Handle("/api/v1/", public)
		mux.Handle("/ui/", public)
		mux.Handle("/", services)
		services = mux
	}
	servers := make([]*http.Server, len(listeners))
	done := make(chan error, len(servers))
	for i, listener := range listeners {
		h := services
		if len(listeners) == 2 && i == 0 {
			h = public
		}
		server := newServer(h)
		servers[i] = server
		slog.Info("listening", "address", listener.Addr().String(), "version", version)
		go func() { done <- server.Serve(listener) }()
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
