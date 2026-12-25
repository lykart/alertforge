package routing

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/prometheus/alertmanager/config"
	"github.com/prometheus/alertmanager/dispatch"
	"github.com/prometheus/common/model"
	yamlv2 "go.yaml.in/yaml/v2"
	"go.yaml.in/yaml/v4"

	"github.com/lykart/alertforge/internal/suppression"
)

func plainTree(n *yaml.Node) bool {
	if n.Anchor != "" || n.Kind == yaml.AliasNode || n.Style&yaml.TaggedStyle != 0 || n.ShortTag() == "!!merge" || n.ShortTag() == "!!null" {
		return false
	}
	for _, child := range n.Content {
		if !plainTree(child) {
			return false
		}
	}
	return true
}

func (p *Policy) parseTree(n *yaml.Node) (*Policy, error) {
	if !plainTree(n) {
		return nil, errors.New("alertmanager_route: anchors, aliases, merges, explicit tags and nulls are not allowed")
	}
	data, err := yaml.Dump(n)
	var root config.Route
	if err != nil || yamlv2.UnmarshalStrict(data, &root) != nil {
		return nil, errors.New("invalid alertmanager_route: expected an Alertmanager route mapping")
	}
	if root.Receiver == "" || root.Continue || len(root.AllMatchers()) != 0 || len(root.MuteTimeIntervals)+len(root.ActiveTimeIntervals) != 0 {
		return nil, errors.New("alertmanager_route: root requires a default receiver and cannot have matchers, continue or time intervals")
	}
	budget := 64 << 20
	if !fitsTreeBudget(&root, 0, 0, &budget) {
		return nil, errors.New("expanded alertmanager_route exceeds metadata budget")
	}
	p.tree = dispatch.NewRoute(&root, nil)
	// Dispatch numbers nodes in postorder; traces use document order.
	p.treeIndex = make([]int, p.tree.Idx+1)
	if err := p.addNode(p.tree, "am", 0); err != nil {
		return nil, err
	}
	// Keep explicit empty group_by overrides, which config.Route omits on marshal.
	clearComments(n)
	public, err := yaml.Dump(map[string]any{"route": n})
	if err != nil {
		return nil, errors.New("cannot serialize alertmanager_route")
	}
	p.routeYAML = string(public)
	return p.versioned()
}

func clearComments(n *yaml.Node) {
	n.HeadComment, n.LineComment, n.FootComment = "", "", ""
	for _, child := range n.Content {
		clearComments(child)
	}
}

func (p *Policy) AlertmanagerRouteYAML() string { return p.routeYAML }

// Bound inherited metadata before materializing labels across a wide tree.
func fitsTreeBudget(r *config.Route, grouping, labels int, remaining *int) bool {
	if r.GroupBy != nil || r.GroupByAll {
		grouping = 0
		for _, key := range r.GroupBy {
			grouping += len(key) + 16
		}
	}
	for k, v := range r.Labels {
		labels += len(k) + len(v) + 64
	}
	*remaining -= grouping + labels
	if *remaining < 0 {
		return false
	}
	for _, child := range r.Routes {
		if !fitsTreeBudget(child, grouping, labels, remaining) {
			return false
		}
	}
	return true
}

func (p *Policy) addNode(node *dispatch.Route, name string, depth int) error {
	o := node.RouteOpts
	if strings.TrimSpace(o.Receiver) == "" || len(o.Receiver) > 256 || strings.IndexFunc(o.Receiver, unicode.IsControl) >= 0 || strings.Contains(o.Receiver, "://") {
		return fmt.Errorf("%s: expected a receiver name of up to 256 bytes", name)
	}
	r := Route{
		Name: name, Depth: depth, Target: "alert", Receiver: o.Receiver, Match: node.Matchers.String(),
		Continue: node.Continue, SendResolved: true, GroupByAll: o.GroupByAll,
		GroupWait: o.GroupWait, GroupInterval: o.GroupInterval, RepeatInterval: o.RepeatInterval,
		MuteTimeIntervals: o.MuteTimeIntervals, ActiveTimeIntervals: o.ActiveTimeIntervals, node: node,
	}
	if node == p.tree {
		r.Match = "true"
	}
	if r.GroupWait < 0 || r.GroupWait > 24*time.Hour || r.GroupInterval < time.Second || r.GroupInterval > 24*time.Hour ||
		r.RepeatInterval < time.Second || r.RepeatInterval > maxInterval {
		return fmt.Errorf("%s: group_wait must be 0–24h, group_interval 1s–24h and repeat_interval 1s–720h", name)
	}
	if rem := r.RepeatInterval % r.GroupInterval; rem != 0 {
		r.RepeatInterval += r.GroupInterval - rem
	}
	if !o.GroupByAll {
		for key := range o.GroupBy {
			r.GroupBy = append(r.GroupBy, string(key))
		}
		slices.Sort(r.GroupBy)
	}
	if len(o.Labels) != 0 {
		r.Labels = make(map[string]string, len(o.Labels))
		for k, v := range o.Labels {
			r.Labels[string(k)] = string(v)
		}
	}
	if len(r.MuteTimeIntervals)+len(r.ActiveTimeIntervals) > 0 {
		p.hasIntervals = true
	}
	p.treeIndex[node.Idx] = len(p.Routes)
	p.Routes = append(p.Routes, r)
	for i, child := range node.Routes {
		if err := p.addNode(child, fmt.Sprintf("%s.%d", name, i), depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (p *Policy) treeMatches(labels map[string]string) []*dispatch.Route {
	set := make(model.LabelSet, len(labels))
	for k, v := range labels {
		set[model.LabelName(k)] = model.LabelValue(v)
	}
	return p.tree.Match(set)
}

func (p Policy) WithTimeIntervals(calendar *suppression.Policy) (*Policy, error) {
	if err := p.validateIntervals(calendar); err != nil {
		return nil, err
	}
	p.calendar = calendar
	return &p, nil
}

func (p *Policy) validateIntervals(calendar *suppression.Policy) error {
	if !p.hasIntervals {
		return nil
	}
	for _, r := range p.Routes {
		for _, names := range [][]string{r.MuteTimeIntervals, r.ActiveTimeIntervals} {
			for _, name := range names {
				if !calendar.HasTimeInterval(name) {
					return fmt.Errorf("route %s: unknown time interval %q", r.Name, name)
				}
			}
		}
	}
	return nil
}

func (r *Route) muted(calendar *suppression.Policy, at time.Time) bool {
	matches := func(name string) bool { return calendar.InTimeInterval(name, at) }
	return slices.ContainsFunc(r.MuteTimeIntervals, matches) ||
		len(r.ActiveTimeIntervals) > 0 && !slices.ContainsFunc(r.ActiveTimeIntervals, matches)
}
