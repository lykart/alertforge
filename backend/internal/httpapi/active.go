package httpapi

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	amalert "github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/alertmanager/matcher/compat"
	"github.com/prometheus/alertmanager/notify"
	"github.com/prometheus/alertmanager/pkg/labels"
	"github.com/prometheus/alertmanager/template"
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

func lastParam(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[len(values)-1]
}

// Match the default-true flags of the Alertmanager OpenAPI query binder.
func v2Flag(values []string) bool {
	switch strings.ToLower(lastParam(values)) {
	case "", "true", "1", "yes", "ok", "y", "on", "selected", "checked", "t", "enabled":
		return true
	}
	return false
}

func v2Matchers(values []string) (labels.Matchers, error) {
	var out labels.Matchers
	for _, raw := range values {
		m, err := compat.Matcher(raw, "api")
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func parseActive(q url.Values, path string) (activeFilter, error) {
	var f activeFilter
	var err error
	if path != "/api/v2/receivers" {
		f.active, f.silenced, f.inhibited = v2Flag(q["active"]), v2Flag(q["silenced"]), v2Flag(q["inhibited"])
		f.muted = path != "/api/v2/alerts/groups" || v2Flag(q["muted"])
		f.match, err = v2Matchers(q["filter"])
		if err != nil {
			return f, err
		}
		if receiver := lastParam(q["receiver"]); receiver != "" {
			f.receiver, err = regexp.Compile("^(?:" + receiver + ")$")
			if err != nil {
				return f, fmt.Errorf("failed to parse receiver param: %w", err)
			}
		}
	}
	f.receivers, err = v2Matchers(q["receiver_matchers"])
	if err != nil {
		return f, fmt.Errorf("failed to parse receiver_matchers param: %w", err)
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

func activeLabels(values map[string]string) model.LabelSet {
	set := make(model.LabelSet, len(values))
	for k, v := range values {
		set[model.LabelName(k)] = model.LabelValue(v)
	}
	return set
}

func activeResponse(a storage.ActiveAlert) *activeView {
	o := a.Record.Occurrence
	set := activeLabels(a.Record.Labels)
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
	return &activeView{Labels: set, Annotations: annotations, StartsAt: o.APIStart(), EndsAt: o.ValidUntil, UpdatedAt: o.LastSeenAt,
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

type activeRender struct {
	group  *activeGroupView
	labels map[string]string
	alerts []*amalert.Alert
}

func (f activeFilter) groups(ctx context.Context, rows []storage.ActiveAlert, receivers map[string]map[string]string, tmpl *template.Template) ([]*activeGroupView, error) {
	byID := make(map[string]*activeGroupView)
	render := make(map[string]*activeRender)
	remaining := maxActiveResponseBytes - 3
	for _, a := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !f.matchesAlert(a, true) {
			continue
		}
		var selected []*storage.ActiveGroup
		a.Receivers = nil
		for i := range a.Groups {
			g := &a.Groups[i]
			values, known := receivers[g.Receiver]
			if f.receiver != nil && !f.receiver.MatchString(g.Receiver) ||
				len(f.receivers) > 0 && (!known || !matchesV2(f.receivers, values)) {
				continue
			}
			// Alertmanager collects receivers before filtering muted groups.
			a.Receivers = append(a.Receivers, g.Receiver)
			if !f.muted && len(g.MutedBy) > 0 {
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
				if len(g.RouteLabels) > 0 {
					render[g.ID] = &activeRender{group: group, labels: g.RouteLabels}
				}
				data, err := json.Marshal(group)
				if err != nil {
					return nil, err
				}
				remaining -= len(data) + 1
				if remaining < 0 {
					return nil, storage.ErrRecordingLimit
				}
			}
			selected = append(selected, g)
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
		for _, g := range selected {
			member := view
			if len(g.MutedBy) > 0 {
				muted := *view
				muted.Status.State = "suppressed"
				muted.Status.MutedBy = slices.Concat(view.Status.MutedBy, g.MutedBy)
				extra, err := json.Marshal(g.MutedBy)
				if err != nil {
					return nil, err
				}
				remaining -= len(extra) + len(muted.Status.State) - len(view.Status.State)
				if remaining < 0 {
					return nil, storage.ErrRecordingLimit
				}
				member = &muted
			}
			group := byID[g.ID]
			group.Alerts = append(group.Alerts, member)
		}
	}
	if len(render) > 0 {
		if err := renderActiveLabels(ctx, tmpl, rows, render, remaining); err != nil {
			return nil, err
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

func renderActiveLabels(ctx context.Context, tmpl *template.Template, rows []storage.ActiveAlert, groups map[string]*activeRender, remaining int) error {
	if tmpl == nil {
		var err error
		tmpl, err = template.FromGlobs(nil)
		if err != nil {
			return err
		}
		tmpl.ExternalURL = &url.URL{}
	}
	// Alertmanager renders against all members, even those hidden by API filters.
	for i := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		var alert *amalert.Alert
		for _, g := range rows[i].Groups {
			input := groups[g.ID]
			if input == nil {
				continue
			}
			if alert == nil {
				r := &rows[i].Record
				o := &r.Occurrence
				alert = amalert.New(model.Alert{
					Labels: activeLabels(r.Labels), Annotations: activeLabels(o.Annotations),
					StartsAt: o.APIStart(), EndsAt: o.ValidUntil, GeneratorURL: o.GeneratorURL,
				}, o.LastSeenAt, false)
			}
			input.alerts = append(input.alerts, alert)
		}
	}
	for _, input := range groups {
		group := input.group
		data := tmpl.Data(group.Receiver.Name, group.Labels, activeLabels(input.labels), notify.ReasonUnknown.String(), input.alerts...)
		render := tmpl.RouteLabelRenderer(data)
		size := 0
		for key := range input.labels {
			if err := ctx.Err(); err != nil {
				return err
			}
			value, err := render(key)
			if err != nil {
				continue
			}
			size += len(key) + len(value)
			if size > remaining {
				return storage.ErrRecordingLimit
			}
			group.RouteLabels[model.LabelName(key)] = model.LabelValue(value)
		}
		encoded, err := json.Marshal(group.RouteLabels)
		if err != nil {
			return err
		}
		remaining -= len(encoded) - len("{}")
		if remaining < 0 {
			return storage.ErrRecordingLimit
		}
	}
	return ctx.Err()
}

func registerActive(mux *http.ServeMux, store activeStore, policy *auth.Policy, adapters Adapters) {
	slots := make(chan struct{}, 2)
	handle := protect(policy, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := adapters
		if adapters.Current != nil {
			current = adapters.Current()
		}
		receivers := current.ReceiverLabels
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		grouped := r.URL.Path == "/api/v2/alerts/groups"
		filter, err := parseActive(r.URL.Query(), r.URL.Path)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(err.Error())
			return
		}
		if r.URL.Path == "/api/v2/receivers" {
			list := make([]receiverRef, 0, len(receivers))
			for _, name := range current.ReceiverNames() {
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
			groups, err := filter.groups(ctx, rows, receivers, current.RouteTemplates)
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
