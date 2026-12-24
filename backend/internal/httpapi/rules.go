package httpapi

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/lykart/alertforge/internal/amimport"
	"github.com/lykart/alertforge/internal/comparison"
	"github.com/lykart/alertforge/internal/correlation"
	"github.com/lykart/alertforge/internal/replay"
	"github.com/lykart/alertforge/internal/routing"
	"github.com/lykart/alertforge/internal/rules"
	"github.com/lykart/alertforge/internal/storage"
)

func (a Adapters) previewRules(ctx context.Context, w http.ResponseWriter, r *http.Request, store reader, q readQuery) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		http.Error(w, "Expected application/json", http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "Request exceeds 2 MiB", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	var document struct {
		YAML *string `json:"document"`
	}
	var pair struct {
		Baseline  *string `json:"baseline"`
		Candidate *string `json:"candidate"`
	}
	var input any = &document
	if r.Pattern == compareRulesRoute || r.Pattern == compareRoutingRoute || r.Pattern == compareCorrelationRoute {
		input = &pair
	}
	if jsonv2.Unmarshal(body, input, jsonv2.RejectUnknownMembers(true)) != nil ||
		(document.YAML == nil && (pair.Baseline == nil || pair.Candidate == nil)) {
		http.Error(w, "Invalid JSON request", http.StatusBadRequest)
		return
	}
	write := func(code int, value any) {
		if ctx.Err() != nil {
			http.Error(w, "Preview timed out", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(value)
	}
	reject := func(message string) {
		write(http.StatusUnprocessableEntity, map[string]string{"error": message})
	}
	switch r.Pattern {
	case traceRoute, compareRoutingRoute:
		parse := func(data []byte) (*routing.Policy, error) {
			p, err := routing.Parse(data)
			if err != nil {
				return nil, err
			}
			return p.WithTimeIntervals(a.Calendar)
		}
		policy, candidate, err := parsePolicies(parse, document.YAML, pair.Baseline, pair.Candidate)
		var trace any
		if err == nil {
			if candidate == nil {
				trace, err = routing.Run(ctx, store, policy, q.filter, time.Now().UTC())
			} else {
				trace, err = routing.Compare(ctx, store, policy, candidate, q.filter, time.Now().UTC())
			}
		}
		switch {
		case errors.Is(err, routing.ErrLimit):
			http.Error(w, "Narrow the window or simplify the routing policy", http.StatusRequestEntityTooLarge)
		case errors.Is(err, routing.ErrRead):
			http.Error(w, "Routing recording unavailable", http.StatusServiceUnavailable)
		case err != nil:
			reject(err.Error())
		default:
			write(http.StatusOK, trace)
		}
	case correlationRoute, compareCorrelationRoute:
		policy, candidate, err := parsePolicies(correlation.Parse, document.YAML, pair.Baseline, pair.Candidate)
		var report any
		if err == nil {
			if candidate == nil {
				report, err = correlation.Run(ctx, store, policy, q.at, time.Now().UTC())
			} else {
				report, err = correlation.Compare(ctx, store, policy, candidate, q.at, time.Now().UTC())
			}
		}
		switch {
		case errors.Is(err, correlation.ErrLimit):
			http.Error(w, "Narrow the correlation window or rule set", http.StatusRequestEntityTooLarge)
		case errors.Is(err, correlation.ErrHistory):
			http.Error(w, "History unavailable", http.StatusServiceUnavailable)
		case err != nil:
			reject(err.Error())
		default:
			write(http.StatusOK, report)
		}
	case validateRulesRoute:
		if _, err := rules.Parse([]byte(*document.YAML)); err != nil {
			reject(err.Error())
			return
		}
		write(http.StatusOK, map[string]bool{"valid": true})
	case importRulesRoute:
		report, err := amimport.Preview([]byte(*document.YAML))
		result := struct {
			Deployable  bool                  `json:"deployable"`
			Diagnostics []amimport.Diagnostic `json:"diagnostics"`
			YAML        string                `json:"yaml,omitempty"`
		}{Diagnostics: report.Diagnostics}
		if err == nil && report.Candidate != nil {
			data, err := yaml.Dump(report.Candidate)
			if err != nil {
				http.Error(w, "Cannot encode candidate", http.StatusServiceUnavailable)
				return
			}
			result.YAML = string(data)
		}
		write(http.StatusOK, result)
	case compareRulesRoute:
		before, after, err := parsePolicies(rules.Parse, nil, pair.Baseline, pair.Candidate)
		if err != nil {
			reject(err.Error())
			return
		}
		recording, err := replay.Run(ctx, store, q.filter, time.Now())
		if errors.Is(err, storage.ErrRecordingLimit) {
			http.Error(w, "Narrow the replay window or filters", http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil {
			http.Error(w, "Replay unavailable", http.StatusServiceUnavailable)
			return
		}
		report, err := comparison.Compare(ctx, recording, before, after, nil)
		if err != nil {
			reject(err.Error())
			return
		}
		write(http.StatusOK, report)
	}
}

func parsePolicies[T any](parse func([]byte) (*T, error), document, baseline, candidate *string) (*T, *T, error) {
	if document != nil {
		policy, err := parse([]byte(*document))
		return policy, nil, err
	}
	before, err := parse([]byte(*baseline))
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", "Baseline", err)
	}
	after, err := parse([]byte(*candidate))
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", "Candidate", err)
	}
	return before, after, nil
}
