package httpapi

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/alertmanager/matcher/compat"
	"github.com/prometheus/alertmanager/pkg/labels"
	"github.com/prometheus/common/model"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/storage"
)

const maxActiveResponseBytes = 128 << 20

type activeStore interface {
	ActiveAlerts(context.Context, time.Time) ([]storage.ActiveAlert, error)
}

type receiverRef struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
}

type activeStatus struct {
	State       string   `json:"state"`
	SilencedBy  []string `json:"silencedBy"`
	InhibitedBy []string `json:"inhibitedBy"`
	MutedBy     []string `json:"mutedBy"`
}

type activeView struct {
	Labels       model.LabelSet    `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"`
	UpdatedAt    time.Time         `json:"updatedAt"`
	GeneratorURL string            `json:"generatorURL,omitempty"`
	Fingerprint  string            `json:"fingerprint"`
	Receivers    []receiverRef     `json:"receivers"`
	Status       activeStatus      `json:"status"`
}

type activeFilter struct {
	active, silenced, inhibited, muted bool
	match, receivers                   labels.Matchers
	receiver                           *regexp.Regexp
}

func parseActive(q url.Values, grouped bool) (activeFilter, error) {
	f := activeFilter{active: true, silenced: true, inhibited: true, muted: true}
	var unprocessed bool
	flags := map[string]*bool{"active": &f.active, "silenced": &f.silenced, "inhibited": &f.inhibited}
	if grouped {
		flags["muted"] = &f.muted
	} else {
		flags["unprocessed"] = &unprocessed
	}
	for name, dest := range flags {
		if q.Has(name) {
			b, err := strconv.ParseBool(q.Get(name))
			if err != nil {
				return f, err
			}
			*dest = b
		}
	}
	parse := compat.FallbackMatcherParser(slog.New(slog.DiscardHandler))
	for key, dest := range map[string]*labels.Matchers{"filter": &f.match, "receiver_matchers": &f.receivers} {
		for _, raw := range q[key] {
			m, err := parse(raw, "api")
			if err != nil {
				return f, err
			}
			*dest = append(*dest, m)
		}
	}
	if q.Has("receiver") {
		re, err := regexp.Compile("^(?:" + q.Get("receiver") + ")$")
		if err != nil {
			return f, err
		}
		f.receiver = re
	}
	return f, nil
}

func matchesV2(ms labels.Matchers, values map[string]string) bool {
	for _, m := range ms {
		v, exists := values[m.Name]
		negative := m.Type == labels.MatchNotEqual || m.Type == labels.MatchNotRegexp
		if m.Value == "" && exists == negative {
			continue
		}
		if !m.Matches(v) {
			return false
		}
	}
	return true
}

func (f activeFilter) matchesAlert(a storage.ActiveAlert, grouped bool) bool {
	active := len(a.SilencedBy)+len(a.InhibitedBy) == 0 && (grouped || len(a.MutedBy) == 0)
	return (f.active || !active) && (f.silenced || len(a.SilencedBy) == 0) &&
		(f.inhibited || len(a.InhibitedBy) == 0) && (f.muted || len(a.MutedBy) == 0) &&
		matchesV2(f.match, a.Record.Labels)
}

func (f activeFilter) includes(a storage.ActiveAlert, receivers map[string]map[string]string) bool {
	if f.receiver != nil && !slices.ContainsFunc(a.Receivers, f.receiver.MatchString) {
		return false
	}
	if len(f.receivers) > 0 && !slices.ContainsFunc(a.Receivers, func(name string) bool {
		values, ok := receivers[name]
		return ok && matchesV2(f.receivers, values)
	}) {
		return false
	}
	return f.matchesAlert(a, false)
}

func activeResponse(a storage.ActiveAlert) *activeView {
	o := a.Record.Occurrence
	set := make(model.LabelSet, len(a.Record.Labels))
	for k, v := range a.Record.Labels {
		set[model.LabelName(k)] = model.LabelValue(v)
	}
	status := activeStatus{State: "active", SilencedBy: append([]string{}, a.SilencedBy...), InhibitedBy: append([]string{}, a.InhibitedBy...), MutedBy: append([]string{}, a.MutedBy...)}
	if len(status.SilencedBy)+len(status.InhibitedBy)+len(status.MutedBy) > 0 {
		status.State = "suppressed"
	}
	refs := make([]receiverRef, 0, len(a.Receivers))
	for _, name := range a.Receivers {
		refs = append(refs, receiverRef{Name: name})
	}
	annotations := o.Annotations
	if annotations == nil {
		annotations = map[string]string{}
	}
	return &activeView{Labels: set, Annotations: annotations, StartsAt: o.StartsAt, EndsAt: o.ValidUntil, UpdatedAt: o.LastSeenAt,
		GeneratorURL: o.GeneratorURL, Fingerprint: set.Fingerprint().String(), Receivers: refs, Status: status}
}

type activeGroupView struct {
	Labels      model.LabelSet `json:"labels"`
	RouteLabels model.LabelSet `json:"routeLabels"`
	Receiver    receiverRef    `json:"receiver"`
	Alerts      []*activeView  `json:"alerts"`
}

func compareAlerts(a, b *activeView) int {
	for _, key := range []model.LabelName{"job", "instance"} {
		x, okX := a.Labels[key]
		y, okY := b.Labels[key]
		if !okX && okY {
			return 1
		}
		if okX && !okY {
			return -1
		}
		if x != y {
			return cmp.Compare(x, y)
		}
	}
	return compareLabels(a.Labels, b.Labels)
}

func compareLabels(a, b model.LabelSet) int {
	if a.Equal(b) {
		return 0
	}
	if a.Before(b) {
		return -1
	}
	return 1
}

func (f activeFilter) groups(ctx context.Context, rows []storage.ActiveAlert, receivers map[string]map[string]string) ([]*activeGroupView, error) {
	byID := make(map[string]*activeGroupView)
	remaining := maxActiveResponseBytes - 3
	for _, a := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !f.matchesAlert(a, true) {
			continue
		}
		var selected []*activeGroupView
		a.Receivers = nil
		for _, g := range a.Groups {
			values, known := receivers[g.Receiver]
			if f.receiver != nil && !f.receiver.MatchString(g.Receiver) ||
				len(f.receivers) > 0 && (!known || !matchesV2(f.receivers, values)) {
				continue
			}
			group := byID[g.ID]
			if group == nil {
				group = &activeGroupView{Labels: model.LabelSet{}, RouteLabels: model.LabelSet{}, Receiver: receiverRef{Name: g.Receiver}}
				for _, key := range g.GroupBy {
					if v, ok := a.Record.Labels[key]; ok {
						group.Labels[model.LabelName(key)] = model.LabelValue(v)
					}
				}
				byID[g.ID] = group
				data, err := json.Marshal(group)
				if err != nil {
					return nil, err
				}
				remaining -= len(data) + 1
				if remaining < 0 {
					return nil, storage.ErrRecordingLimit
				}
			}
			selected = append(selected, group)
			a.Receivers = append(a.Receivers, g.Receiver)
		}
		if len(selected) == 0 {
			continue
		}
		slices.Sort(a.Receivers)
		view := activeResponse(a)
		// A single alert can be serialized once per matching route.
		data, err := json.Marshal(view)
		if err != nil {
			return nil, err
		}
		if len(data)+1 > remaining/len(selected) {
			return nil, storage.ErrRecordingLimit
		}
		remaining -= len(selected) * (len(data) + 1)
		for _, group := range selected {
			group.Alerts = append(group.Alerts, view)
		}
	}
	list := make([]*activeGroupView, 0, len(byID))
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		group := byID[id]
		slices.SortStableFunc(group.Alerts, compareAlerts)
		list = append(list, group)
	}
	slices.SortStableFunc(list, func(a, b *activeGroupView) int {
		return cmp.Or(compareLabels(a.Labels, b.Labels), strings.Compare(a.Receiver.Name, b.Receiver.Name))
	})
	return list, ctx.Err()
}

func registerActive(mux *http.ServeMux, store activeStore, policy *auth.Policy, receivers map[string]map[string]string) {
	slots := make(chan struct{}, 2)
	handle := protect(policy, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		q, parseErr := url.ParseQuery(r.URL.RawQuery)
		grouped := r.URL.Path == "/api/v2/alerts/groups"
		filter, err := parseActive(q, grouped)
		if parseErr != nil || err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode("invalid filter")
			return
		}
		if r.URL.Path == "/api/v2/receivers" {
			list := make([]receiverRef, 0, len(receivers))
			for _, name := range slices.Sorted(maps.Keys(receivers)) {
				if matchesV2(filter.receivers, receivers[name]) {
					list = append(list, receiverRef{Name: name, Labels: receivers[name]})
				}
			}
			_ = json.NewEncoder(w).Encode(list)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		rows, err := store.ActiveAlerts(ctx, time.Now().UTC())
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if grouped {
			groups, err := filter.groups(ctx, rows, receivers)
			if err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(groups)
			return
		}
		list := make([]*activeView, 0, len(rows))
		for _, a := range rows {
			if ctx.Err() != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if filter.includes(a, receivers) {
				list = append(list, activeResponse(a))
			}
		}
		slices.SortStableFunc(list, func(a, b *activeView) int { return strings.Compare(a.Fingerprint, b.Fingerprint) })
		// Check the encoded size before committing a partial response.
		var body bytes.Buffer
		body.WriteByte('[')
		enc := json.NewEncoder(&body)
		for i, view := range list {
			if i > 0 {
				body.WriteByte(',')
			}
			if ctx.Err() != nil || enc.Encode(view) != nil || body.Len()+2 > maxActiveResponseBytes {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			body.Truncate(body.Len() - 1)
		}
		body.WriteString("]\n")
		_, _ = body.WriteTo(w)
	}))
	mux.Handle("GET /api/v2/alerts", handle)
	mux.Handle("GET /api/v2/alerts/groups", handle)
	mux.Handle("GET /api/v2/receivers", handle)
}
