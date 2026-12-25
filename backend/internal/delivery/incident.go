package delivery

import (
	html "html/template"
	"net/url"
	text "text/template"
	"time"

	"github.com/prometheus/alertmanager/template"
	"github.com/prometheus/common/model"

	"github.com/lykart/alertforge/internal/notification"
)

type deliveryAlert struct {
	model.Alert
	MemberCount int                           `json:"memberCount"`
	IncidentEnd time.Time                     `json:"incidentEnd"`
	Members     []notification.IncidentMember `json:"members"`
}

type incidentData struct {
	ID          string
	URL         string
	Duration    time.Duration
	MemberCount int
	Members     []notification.IncidentMember
}

// Each Telegram client owns a lookup protected by its existing send lock.
type incidentLookup map[string]*incidentData

func (l incidentLookup) register(t *text.Template, h *html.Template) {
	lookup := func(a template.Alert) *incidentData { return l[a.Labels["incident_id"]] }
	t.Funcs(text.FuncMap{"incident": lookup})
	h.Funcs(html.FuncMap{"incident": lookup})
}

func (l incidentLookup) populate(alerts []deliveryAlert, at time.Time, base *url.URL) {
	for _, a := range alerts {
		id := string(a.Labels["incident_id"])
		if id == "" {
			continue
		}
		data := &incidentData{ID: id, MemberCount: a.MemberCount, Members: a.Members}
		if base.Host != "" {
			data.URL = base.JoinPath("ui", "incidents", url.PathEscape(id)).String()
		}
		end := a.IncidentEnd
		if end.IsZero() {
			end = a.EndsAt
		}
		if end.IsZero() {
			end = at
		}
		if !a.StartsAt.IsZero() && end.After(a.StartsAt) {
			data.Duration = end.Sub(a.StartsAt).Truncate(time.Second)
		}
		l[id] = data
	}
}
