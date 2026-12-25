package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func newIngest(store backend, policy *auth.Policy, registry *prometheus.Registry, adapters Adapters) http.Handler {
	compatible := adapters.AlertmanagerIngest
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
		failJSON := func(status int, payload any) {
			requests.WithLabelValues(strconv.Itoa(status)).Inc()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(payload)
		}
		principal, status := authorize(w, r, policy)
		if status != 0 {
			fail(status)
			return
		}
		if ct := r.Header.Get("Content-Type"); ct != "" || compatible {
			if ct == "" {
				ct = "application/octet-stream"
			}
			if media, _, err := mime.ParseMediaType(ct); err != nil || media != "application/json" {
				if compatible {
					failJSON(415, prometheusapi.BodyError{Code: 415, Message: fmt.Sprintf("unsupported media type %q, only [application/json] are allowed", ct)})
					return
				}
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
		limit := int64(maxBodyBytes)
		if compatible {
			limit = prometheusapi.MaxAlertmanagerBytes
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				fail(http.StatusRequestEntityTooLarge)
			} else {
				fail(http.StatusBadRequest)
			}
			return
		}
		var batch []storage.Input
		now := time.Now().UTC()
		if compatible {
			batch, err = prometheusapi.DecodeAlertmanagerWithTimeout(body, principal.SourceID, now, adapters.ResolveTimeout)
		} else {
			batch, err = prometheusapi.Decode(body, principal.SourceID, now)
		}
		validation, partial := errors.AsType[*prometheusapi.ValidationError](err)
		if err != nil && !partial {
			if errors.Is(err, prometheusapi.ErrTooLarge) {
				fail(http.StatusRequestEntityTooLarge)
			} else if compatible {
				status := http.StatusBadRequest
				detail, ok := errors.AsType[*prometheusapi.BodyError](err)
				if !ok {
					detail = &prometheusapi.BodyError{Code: 400, Message: "invalid alert batch"}
				} else if detail.Code == 601 || detail.Code == 602 {
					status = http.StatusUnprocessableEntity
				}
				failJSON(status, detail)
			} else {
				fail(http.StatusBadRequest)
			}
			return
		}
		for i := range batch {
			o := &batch[i].Observation
			batch[i].InferStart = o.StartsAt.IsZero()
			if adapters.ResolveTimeout > 0 && o.ValidUntil.IsZero() && o.EndsAt.IsZero() {
				o.ValidUntil = o.ObservedAt.Add(adapters.ResolveTimeout)
			}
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
			failJSON(http.StatusBadRequest, validation.Error())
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
