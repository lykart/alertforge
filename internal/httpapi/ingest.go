package httpapi

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/prometheusapi"
)

const (
	maxBodyBytes = 2 << 20
	maxInFlight  = 8
)

func newIngest(store backend, policy *auth.Policy, registry *prometheus.Registry) http.Handler {
	requests := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "alertforge_ingest_requests_total", Help: "Ingestion requests by HTTP status.",
	}, []string{"code"})
	accepted := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "alertforge_ingest_observations_total", Help: "Committed input observations, including repeats.",
	}, []string{"source"})
	duration := prometheus.NewHistogram(prometheus.HistogramOpts{
		Name: "alertforge_ingest_duration_seconds", Help: "Time spent handling ingestion requests.",
	})
	registry.MustRegister(requests, accepted, duration)
	slots := make(chan struct{}, maxInFlight)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		timer := prometheus.NewTimer(duration)
		defer timer.ObserveDuration()
		fail := func(code int) {
			requests.WithLabelValues(strconv.Itoa(code)).Inc()
			http.Error(w, http.StatusText(code), code)
		}
		principal, status := authorize(w, r, policy)
		if status != 0 {
			fail(status)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			fail(http.StatusServiceUnavailable)
			return
		}
		if ct := r.Header.Get("Content-Type"); ct != "" {
			if media, _, err := mime.ParseMediaType(ct); err != nil || media != "application/json" {
				fail(http.StatusUnsupportedMediaType)
				return
			}
		}
		if encoding := r.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
			fail(http.StatusUnsupportedMediaType)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				fail(http.StatusRequestEntityTooLarge)
			} else {
				fail(http.StatusBadRequest)
			}
			return
		}
		batch, err := prometheusapi.Decode(body, principal.SourceID, time.Now().UTC())
		if err != nil {
			if errors.Is(err, prometheusapi.ErrTooLarge) {
				fail(http.StatusRequestEntityTooLarge)
			} else {
				fail(http.StatusBadRequest)
			}
			return
		}
		for i := range batch {
			batch[i].InferStart = batch[i].Observation.StartsAt.IsZero()
		}
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		if err := store.Apply(ctx, batch); err != nil {
			fail(http.StatusServiceUnavailable)
			return
		}
		accepted.WithLabelValues(principal.SourceID).Add(float64(len(batch)))
		requests.WithLabelValues("204").Inc()
		w.WriteHeader(http.StatusNoContent)
	})
}
