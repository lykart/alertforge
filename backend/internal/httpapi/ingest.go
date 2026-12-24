package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/prometheusapi"
	"github.com/lykart/alertforge/internal/storage"
)

const (
	maxBodyBytes = 2 << 20
	maxInFlight  = 32
	maxAdmitted  = 100
	queueTimeout = 18 * time.Second
)

func newIngest(store backend, policy *auth.Policy, registry *prometheus.Registry, compatible bool) http.Handler {
	concurrent, ok := store.(interface {
		ApplyConcurrent(context.Context, []storage.Input) error
	})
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
	admitted := make(chan struct{}, maxAdmitted)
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
		select {
		case admitted <- struct{}{}:
			defer func() { <-admitted }()
		default:
			fail(http.StatusServiceUnavailable)
			return
		}
		controller := http.NewResponseController(w)
		// Exclude admission wait from the server's body and response deadlines.
		_ = controller.SetReadDeadline(time.Now().Add(queueTimeout + 10*time.Second))
		_ = controller.SetWriteDeadline(time.Now().Add(queueTimeout + 24*time.Second))
		wait, stop := context.WithTimeout(r.Context(), queueTimeout)
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-wait.Done():
		}
		err := wait.Err()
		stop()
		if err != nil {
			fail(http.StatusServiceUnavailable)
			return
		}
		_ = controller.SetReadDeadline(time.Now().Add(10 * time.Second))
		_ = controller.SetWriteDeadline(time.Now().Add(24 * time.Second))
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
		decode := prometheusapi.Decode
		if compatible {
			decode = prometheusapi.DecodeAlertmanager
		}
		batch, err := decode(body, principal.SourceID, time.Now().UTC())
		validation, partial := errors.AsType[*prometheusapi.ValidationError](err)
		if err != nil && !partial {
			if errors.Is(err, prometheusapi.ErrTooLarge) {
				fail(http.StatusRequestEntityTooLarge)
			} else if compatible {
				message := "invalid alert batch"
				var raw json.RawMessage
				if errors.Is(json.NewDecoder(bytes.NewReader(body)).Decode(&raw), io.ErrUnexpectedEOF) {
					message = "unexpected EOF"
				}
				requests.WithLabelValues("400").Inc()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 400, "message": message})
			} else {
				fail(http.StatusBadRequest)
			}
			return
		}
		for i := range batch {
			batch[i].InferStart = batch[i].Observation.StartsAt.IsZero()
		}
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		if len(batch) > 0 {
			apply := store.Apply
			if ok && !partial {
				apply = concurrent.ApplyConcurrent
			}
			if err := apply(ctx, batch); err != nil {
				fail(http.StatusServiceUnavailable)
				return
			}
			accepted.WithLabelValues(principal.SourceID).Add(float64(len(batch)))
		}
		if partial {
			requests.WithLabelValues("400").Inc()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(validation.Error())
			return
		}
		if compatible {
			requests.WithLabelValues("200").Inc()
			w.WriteHeader(http.StatusOK)
			return
		}
		requests.WithLabelValues("204").Inc()
		w.WriteHeader(http.StatusNoContent)
	})
}
