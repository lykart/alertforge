package companion

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/lykart/alertforge/internal/alert"
)

const (
	maxPayload = 8 << 20
	maxItems   = 1000
)

var errPayload = errors.New("invalid Alertmanager payload")

// Bound collections before allocation and reject null instead of decoding it as a zero value.
func decode(data []byte, dst any) error {
	if len(data) > maxPayload {
		return errPayload
	}
	d := jsontext.NewDecoder(bytes.NewReader(data))
	for {
		t, err := d.ReadToken()
		if err == io.EOF {
			break
		}
		if err != nil || t.Kind() == 'n' || d.StackDepth() > 5 {
			return errPayload
		}
		if t.Kind() == '"' && strings.ContainsRune(t.String(), 0) {
			return errPayload
		}
		kind, n := d.StackIndex(d.StackDepth())
		if kind == '[' && n > maxItems || kind == '{' && n > 2*maxItems {
			return errPayload
		}
	}
	if json.Unmarshal(data, dst, json.RejectUnknownMembers(true)) != nil {
		return errPayload
	}
	return nil
}

type alertFields struct {
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       *time.Time        `json:"endsAt"`
	Fingerprint  string            `json:"fingerprint"`
	GeneratorURL *string           `json:"generatorURL"`
}

type webhookAlert struct {
	alertFields
	Status string `json:"status"`
}

type webhook struct {
	Version            string            `json:"version"`
	GroupKey           string            `json:"groupKey"`
	Truncated          *int              `json:"truncatedAlerts"`
	Receiver           string            `json:"receiver"`
	Status             string            `json:"status"`
	Alerts             []webhookAlert    `json:"alerts"`
	GroupLabels        map[string]string `json:"groupLabels"`
	CommonLabels       map[string]string `json:"commonLabels"`
	CommonAnnotations  map[string]string `json:"commonAnnotations"`
	ExternalURL        *string           `json:"externalURL"`
	NotificationReason string            `json:"notification_reason"`
	RouteLabels        map[string]string `json:"routeLabels"`
}

func DecodeWebhook(data []byte, at time.Time) (Batch, error) {
	var w webhook
	if decode(data, &w) != nil || w.Version != "4" || w.GroupKey == "" || w.Receiver == "" ||
		w.Truncated == nil || *w.Truncated < 0 || len(w.Alerts) == 0 ||
		w.GroupLabels == nil || w.CommonLabels == nil || w.CommonAnnotations == nil || w.ExternalURL == nil ||
		(w.Status != "firing" && w.Status != "resolved") {
		return Batch{}, errPayload
	}
	b := Batch{Truncated: *w.Truncated}
	seen := newAlertSet()
	for _, a := range w.Alerts {
		if a.GeneratorURL == nil || (a.Status != "firing" && a.Status != "resolved") {
			return Batch{}, errPayload
		}
		item := Item{Resolved: a.Status == "resolved"}
		if err := seen.add(&b, a.alertFields, item, a, at); err != nil {
			return Batch{}, err
		}
	}
	return b, nil
}

type apiAlert struct {
	alertFields
	UpdatedAt time.Time `json:"updatedAt"`
	Receivers []struct {
		Name string `json:"name"`
	} `json:"receivers"`
	Status struct {
		State       string   `json:"state"`
		SilencedBy  []string `json:"silencedBy"`
		InhibitedBy []string `json:"inhibitedBy"`
		MutedBy     []string `json:"mutedBy"`
	} `json:"status"`
}

func decodeAlerts(data []byte, at time.Time) (Batch, error) {
	var alerts []apiAlert
	if decode(data, &alerts) != nil {
		return Batch{}, errPayload
	}
	var b Batch
	seen := newAlertSet()
	for _, a := range alerts {
		s := a.Status
		if !validTime(a.UpdatedAt) || a.Receivers == nil || a.EndsAt == nil || a.EndsAt.IsZero() ||
			!validIDs(s.SilencedBy) || !validIDs(s.InhibitedBy) || !validIDs(s.MutedBy) {
			return Batch{}, errPayload
		}
		for _, r := range a.Receivers {
			if r.Name == "" {
				return Batch{}, errPayload
			}
		}
		suppressed := len(s.SilencedBy)+len(s.InhibitedBy)+len(s.MutedBy) > 0
		if (s.State != "active" && s.State != "unprocessed" && s.State != "suppressed") ||
			(s.State == "suppressed") != suppressed {
			return Batch{}, errPayload
		}
		item := Item{State: s.State, SilencedBy: s.SilencedBy, InhibitedBy: s.InhibitedBy, MutedBy: s.MutedBy}
		if err := seen.add(&b, a.alertFields, item, a, at); err != nil {
			return Batch{}, err
		}
	}
	return b, nil
}

func validIDs(ids []string) bool {
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return false
		}
	}
	return ids != nil
}

func validTime(t time.Time) bool {
	return t.Equal(time.Unix(0, t.UnixNano()))
}

type alertSet struct {
	labels map[alert.Fingerprint]any
	ids    map[string]bool
}

func newAlertSet() alertSet {
	return alertSet{make(map[alert.Fingerprint]any), make(map[string]bool)}
}

func (s alertSet) add(b *Batch, a alertFields, item Item, wire any, at time.Time) error {
	key, err := alert.NewFingerprint("alertmanager", a.Labels)
	if err != nil || a.Annotations == nil || strings.TrimSpace(a.Fingerprint) == "" ||
		!validTime(at) || !validTime(a.StartsAt) || a.StartsAt.After(at) || a.EndsAt == nil {
		return errPayload
	}
	if _, ok := a.Annotations[""]; ok {
		return errPayload
	}
	end := *a.EndsAt
	if !end.IsZero() && (!validTime(end) || end.Before(a.StartsAt)) ||
		item.Resolved != (!end.IsZero() && !end.After(at)) {
		return errPayload
	}
	if prev, ok := s.labels[key]; ok {
		if !reflect.DeepEqual(prev, wire) {
			return errPayload
		}
		return nil
	}
	if s.ids[a.Fingerprint] {
		return errPayload
	}
	s.labels[key], s.ids[a.Fingerprint] = wire, true
	if a.Labels["alertforge_origin"] == "alertforge" {
		b.Ignored++
		return nil
	}
	item.Labels, item.Annotations = a.Labels, a.Annotations
	item.StartsAt, item.EndsAt = a.StartsAt.UTC(), end.UTC()
	b.Items = append(b.Items, item)
	return nil
}

type apiSilence struct {
	ID          string            `json:"id"`
	Comment     *string           `json:"comment"`
	CreatedBy   *string           `json:"createdBy"`
	Annotations map[string]string `json:"annotations"`
	StartsAt    time.Time         `json:"startsAt"`
	EndsAt      time.Time         `json:"endsAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
	Status      struct {
		State string `json:"state"`
	} `json:"status"`
	Matchers []struct {
		Name    string  `json:"name"`
		Value   *string `json:"value"`
		IsRegex *bool   `json:"isRegex"`
		IsEqual *bool   `json:"isEqual"`
	} `json:"matchers"`
}

func decodeSilences(data []byte) ([]Silence, error) {
	var rows []apiSilence
	if decode(data, &rows) != nil {
		return nil, errPayload
	}
	seen := make(map[string]apiSilence)
	out := make([]Silence, 0, len(rows))
	for _, r := range rows {
		state := r.Status.State
		if strings.TrimSpace(r.ID) == "" || r.Comment == nil || r.CreatedBy == nil || len(r.Matchers) == 0 ||
			!validTime(r.UpdatedAt) || !validTime(r.StartsAt) || !validTime(r.EndsAt) || r.EndsAt.Before(r.StartsAt) ||
			(state != "active" && state != "pending" && state != "expired") {
			return nil, errPayload
		}
		if prev, ok := seen[r.ID]; ok {
			if !reflect.DeepEqual(prev, r) {
				return nil, errPayload
			}
			continue
		}
		seen[r.ID] = r
		s := Silence{ID: r.ID, Status: state, StartsAt: r.StartsAt.UTC(), EndsAt: r.EndsAt.UTC(),
			Comment: *r.Comment, CreatedBy: *r.CreatedBy}
		for _, m := range r.Matchers {
			if m.Name == "" || m.Value == nil || m.IsRegex == nil {
				return nil, errPayload
			}
			if *m.IsRegex {
				if _, err := regexp.Compile(*m.Value); err != nil {
					return nil, errPayload
				}
			}
			s.Matchers = append(s.Matchers, Matcher{Name: m.Name, Value: *m.Value,
				IsRegex: *m.IsRegex, IsEqual: m.IsEqual == nil || *m.IsEqual})
		}
		out = append(out, s)
	}
	return out, nil
}
