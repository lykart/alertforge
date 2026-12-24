package httpapi

import (
	"github.com/lykart/alertforge/internal/correlation"
	"github.com/lykart/alertforge/internal/routing"
)

type CorrelationOverview struct {
	Overlap string         `json:"overlap"`
	Rules   []ruleOverview `json:"rules"`
}

type ruleOverview struct {
	Name        string              `json:"name"`
	Match       string              `json:"match"`
	GroupBy     []string            `json:"groupBy"`
	Window      string              `json:"window"`
	Missing     string              `json:"missing"`
	CrossSource bool                `json:"crossSource"`
	Aggregates  []aggregateOverview `json:"aggregates"`
}

type aggregateOverview struct {
	Name     string `json:"name"`
	Function string `json:"function"`
	Label    string `json:"label"`
}

func NewCorrelationOverview(p *correlation.Policy) *CorrelationOverview {
	out := &CorrelationOverview{Overlap: p.Overlap, Rules: make([]ruleOverview, len(p.Rules))}
	for i, r := range p.Rules {
		aggregates := make([]aggregateOverview, len(r.Aggregates))
		for j, a := range r.Aggregates {
			aggregates[j] = aggregateOverview{Name: a.Name, Function: a.Function, Label: a.Label}
		}
		out.Rules[i] = ruleOverview{
			Name: r.Name, Match: r.Match, GroupBy: append([]string{}, r.GroupBy...),
			Window: r.Window.String(), Missing: r.Missing, CrossSource: r.CrossSource, Aggregates: aggregates,
		}
	}
	return out
}

type RoutingOverview struct {
	Tree          bool            `json:"tree"`
	GroupBySource bool            `json:"groupBySource"`
	Routes        []routeOverview `json:"routes"`
}

type routeOverview struct {
	Name                string               `json:"name"`
	Target              string               `json:"target"`
	Match               string               `json:"match"`
	Receiver            string               `json:"receiver"`
	Depth               int                  `json:"depth"`
	GroupBy             []string             `json:"groupBy"`
	GroupWait           string               `json:"groupWait"`
	GroupInterval       string               `json:"groupInterval"`
	RepeatInterval      string               `json:"repeatInterval"`
	SendResolved        bool                 `json:"sendResolved"`
	Continue            bool                 `json:"continue"`
	Bypass              bool                 `json:"bypass"`
	Escalations         []escalationOverview `json:"escalations"`
	MuteTimeIntervals   []string             `json:"muteTimeIntervals"`
	ActiveTimeIntervals []string             `json:"activeTimeIntervals"`
}

type escalationOverview struct {
	After    string `json:"after"`
	Receiver string `json:"receiver"`
}

func NewRoutingOverview(p *routing.Policy) *RoutingOverview {
	out := &RoutingOverview{
		Tree: p.AlertmanagerRouteYAML() != "", GroupBySource: p.GroupBySource(),
		Routes: make([]routeOverview, len(p.Routes)),
	}
	for i, r := range p.Routes {
		groupBy := append([]string{}, r.GroupBy...)
		if r.GroupByAll {
			groupBy = []string{"..."}
		}
		escalations := make([]escalationOverview, len(r.Escalations))
		for j, e := range r.Escalations {
			escalations[j] = escalationOverview{After: e.After.String(), Receiver: e.Receiver}
		}
		out.Routes[i] = routeOverview{
			Name: r.Name, Target: r.Target, Match: r.Match, Receiver: r.Receiver, Depth: r.Depth,
			GroupBy: groupBy, GroupWait: r.GroupWait.String(), GroupInterval: r.GroupInterval.String(),
			RepeatInterval: r.RepeatInterval.String(), SendResolved: r.SendResolved,
			Continue: r.Continue, Bypass: r.Bypass, Escalations: escalations,
			MuteTimeIntervals:   append([]string{}, r.MuteTimeIntervals...),
			ActiveTimeIntervals: append([]string{}, r.ActiveTimeIntervals...),
		}
	}
	return out
}
