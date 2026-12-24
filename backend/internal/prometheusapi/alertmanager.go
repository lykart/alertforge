package prometheusapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage"
)

const MaxAlertmanagerBytes = 4 << 20

type ValidationError struct{ error }

type BodyError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *BodyError) Error() string { return e.Message }

type postableAlert struct {
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     string            `json:"startsAt"`
	EndsAt       string            `json:"endsAt"`
	GeneratorURL string            `json:"generatorURL"`
}

// DecodeAlertmanager returns partial results only for per-alert validation failures.
func DecodeAlertmanager(data []byte, sourceID string, now time.Time) ([]storage.Input, error) {
	return DecodeAlertmanagerWithTimeout(data, sourceID, now, alert.DefaultResolveTimeout)
}

func DecodeAlertmanagerWithTimeout(data []byte, sourceID string, now time.Time, timeout time.Duration) ([]storage.Input, error) {
	if len(data) > MaxAlertmanagerBytes {
		return nil, ErrTooLarge
	}
	now = now.UTC()
	if err := validateInput(data, sourceID, now); err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = alert.DefaultResolveTimeout
	}
	if !json.Valid(data) {
		var raw json.RawMessage
		err := json.NewDecoder(bytes.NewReader(data)).Decode(&raw)
		if err == io.EOF {
			return nil, &BodyError{602, "alerts in body is required"}
		}
		if err == nil {
			return nil, errors.New("expected a single array")
		}
		return nil, parsingError(err)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	first, _ := d.Token()
	if first == nil {
		return nil, nil
	}
	if first != json.Delim('[') {
		var array []json.RawMessage
		return nil, parsingError(json.Unmarshal(data, &array))
	}
	var batch []storage.Input
	var rejected []error
	var schema *BodyError
	for i := 0; d.More(); i++ {
		if i == storage.MaxIngestBatch {
			return nil, ErrTooLarge
		}
		var a *postableAlert
		if err := d.Decode(&a); err != nil {
			return nil, parsingError(err)
		}
		if a == nil {
			return nil, errors.New("null alert")
		}
		start, err := parseTimestamp(a.StartsAt)
		if err != nil {
			return nil, parsingError(err)
		}
		end, err := parseTimestamp(a.EndsAt)
		if err != nil {
			return nil, parsingError(err)
		}
		if schema == nil {
			if a.GeneratorURL != "" {
				if _, err := url.ParseRequestURI(a.GeneratorURL); err != nil {
					schema = &BodyError{601, fmt.Sprintf("%d.generatorURL in body must be of type uri: %q", i, a.GeneratorURL)}
				}
			}
			if schema == nil && a.Labels == nil {
				schema = &BodyError{602, fmt.Sprintf("%d.labels in body is required", i)}
			}
		}
		if start.IsZero() && end.After(now) {
			start = end
		}
		implicitEnd := end.IsZero()
		if implicitEnd {
			end = now.Add(timeout)
			if !fitsUnixNano(end) {
				return nil, errors.New("default lease outside Unix nanosecond range")
			}
		}
		if err := a.validate(start, end); err != nil {
			rejected = append(rejected, err)
			continue
		}
		o := alert.Observation{ObservedAt: now, StartsAt: start, Annotations: a.Annotations,
			GeneratorURL: alert.GeneratorLink(a.GeneratorURL)}
		if end.After(now) {
			o.Status, o.ValidUntil = alert.Firing, end
			if start.After(now) {
				// Keep the wire timestamp separate from the writer-inferred period.
				o.ReportedStart, o.StartsAt = start, time.Time{}
			}
		} else {
			o.Status, o.EndsAt = alert.Resolved, end
		}
		batch = append(batch, storage.Input{SourceID: sourceID, Labels: a.Labels, Observation: o,
			InferStart: o.StartsAt.IsZero(), Alertmanager: true, ImplicitEnd: implicitEnd})
	}
	if schema != nil {
		return nil, schema
	}
	if len(rejected) > 0 {
		return batch, &ValidationError{errors.Join(rejected...)}
	}
	return batch, nil
}

func (a postableAlert) validate(start, end time.Time) error {
	if end.Before(start) {
		return errPeriod
	}
	for k, v := range a.Labels {
		if v == "" {
			delete(a.Labels, k)
		}
	}
	if len(a.Labels) == 0 {
		return errLabels
	}
	if _, ok := a.Labels[""]; ok {
		return errors.New(`invalid label set: invalid name ""`)
	}
	if _, ok := a.Annotations[""]; ok {
		return errors.New(`invalid annotations: invalid name ""`)
	}
	return nil
}

func parseTimestamp(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	var err error
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05", time.DateOnly} {
		var t time.Time
		t, err = time.Parse(layout, value)
		if err == nil {
			if !t.IsZero() && !fitsUnixNano(t) {
				return time.Time{}, errors.New("timestamp outside Unix nanosecond range")
			}
			return t.UTC(), nil
		}
	}
	return time.Time{}, err
}

func parsingError(err error) error {
	message := err.Error()
	if e, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		field, _, _ := strings.Cut(e.Field, ".")
		switch field {
		case "labels", "annotations":
			prefix := ""
			if field == "labels" {
				prefix = "Alert"
			}
			kind := "models.LabelSet"
			if e.Type.Kind() == reflect.String {
				kind = "string"
			}
			message = fmt.Sprintf("json: cannot unmarshal %s into Go struct field %s.%s of type %s", e.Value, prefix, e.Field, kind)
		case "startsAt", "endsAt", "generatorURL":
			message = fmt.Sprintf("json: cannot unmarshal %s into Go value of type string", e.Value)
		default:
			kind := "models.PostableAlerts"
			if e.Type.Kind() != reflect.Slice {
				kind = `struct { Annotations models.LabelSet "json:\"annotations,omitempty\""; EndsAt strfmt.DateTime "json:\"endsAt,omitempty\""; StartsAt strfmt.DateTime "json:\"startsAt,omitempty\"" }`
			}
			message = fmt.Sprintf("json: cannot unmarshal %s into Go value of type %s", e.Value, kind)
		}
	}
	return &BodyError{400, `parsing alerts body from "" failed, because ` + message}
}
