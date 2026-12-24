package amimport

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	am "github.com/prometheus/alertmanager/config"
	"go.yaml.in/yaml/v4"

	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/delivery"
	"github.com/lykart/alertforge/internal/routing"
	"github.com/lykart/alertforge/internal/suppression"
)

type Migration struct {
	Baseline      string   `json:"baseline"`
	MatcherMode   string   `json:"matcherMode"`
	DefaultMode   string   `json:"defaultMode"`
	Routes        int      `json:"routes"`
	Receivers     int      `json:"receivers"`
	InhibitRules  int      `json:"inhibitRules"`
	TimeIntervals int      `json:"timeIntervals"`
	Review        []string `json:"review"`
}

const serverYAML = `apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {listen: "127.0.0.1:9093", alertmanager_ingest: true, matcher_mode: %s, resolve_timeout: %s}
storage:
  state: {driver: sqlite, path: %s}
auth:
  ingest: {type: none, source_id: prometheus}
  api: {type: none}
  ui: {type: none}
notifications:
  policy_file: routing.yaml
  suppression_file: suppression.yaml
  mode: %s
`

// Bundle keeps private delivery inputs separate from the public assessment.
func Bundle(root, filename, output, mode string) (report Migration, err error) {
	if mode != MatcherFallback && mode != MatcherClassic && mode != MatcherUTF8Strict {
		return report, errors.New("invalid matcher mode")
	}
	if root == "" {
		root, filename = filepath.Split(filename)
		if root == "" {
			root = "."
		}
	}
	if !filepath.IsLocal(filename) || filepath.Base(filename) != filename {
		return report, errors.New("use the configuration's directory as the source root")
	}
	src, err := os.OpenRoot(root)
	if err != nil {
		return report, errors.New("cannot open source root")
	}
	defer func() { _ = src.Close() }()
	s := inputs{root: src, file: filename, dir: output, remaining: 16 << 20, filesLeft: 257}
	data, err := s.read(filename)
	if err != nil {
		return report, errors.New("cannot read source configuration within import limits")
	}
	doc := parse(data, 80, 1<<20)
	if doc == nil {
		return report, errors.New("expected a single unambiguous YAML mapping")
	}
	// Malformed null receiver entries can panic in upstream decoders.
	defer func() {
		if recover() != nil {
			err = errors.New("invalid Alertmanager configuration")
		}
	}()
	source, err := am.Load(string(data))
	if err != nil {
		return report, errors.New("source rejected by Alertmanager v0.35.1")
	}
	routeData, err := yaml.Dump(map[string]any{"apiVersion": "alertforge.io/v1alpha1", "kind": "RoutingPolicy", "group_by_source": false, "alertmanager_route": field(doc, "route")})
	if err != nil {
		return report, errors.New("cannot encode route tree")
	}
	policy, err := routing.Parse(routeData)
	if err != nil {
		return report, errors.New("route tree is not representable in AlertForge")
	}
	suppressData, err := suppressionDocument(doc, source)
	if err != nil {
		return report, err
	}
	suppress, err := suppression.Parse(suppressData)
	if err != nil {
		return report, errors.New("inhibition or calendar exceeds AlertForge policy limits")
	}
	report = Migration{Baseline: baseline, MatcherMode: mode, DefaultMode: "shadow", Routes: len(policy.Routes), Receivers: len(source.Receivers),
		InhibitRules: len(source.InhibitRules), TimeIntervals: len(source.TimeIntervals) + len(source.MuteTimeIntervals),
		Review: []string{
			"Private directory includes original receiver configuration, templates and referenced credentials.",
			"Loopback only, anonymous access, single source. Review authentication, external URL and receiver rate limits before cutover.",
			"Notification groups span sources. Set group_by_source: true for isolation. Inhibition remains source-scoped.",
			"Silences, history, cluster membership and runtime flags are not migrated.",
		}}
	timeout := time.Duration(source.Global.ResolveTimeout)
	if timeout <= 0 || timeout > 365*24*time.Hour {
		return report, errors.New("unsupported global.resolve_timeout: expected a positive duration up to 8760h")
	}
	for _, name := range []string{"tracing", "event_recorder"} {
		if field(doc, name) != nil {
			report.Review = append(report.Review, name+" is not activated.")
		}
	}
	if err = os.Mkdir(output, 0700); err != nil {
		return report, errors.New("output must be a new directory in an existing parent")
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(output)
		}
	}()
	if !s.stage("receivers.yaml", data) || !s.stage("routing.yaml", routeData) || !s.stage("suppression.yaml", suppressData) {
		return report, errors.New("cannot write migration policies")
	}
	check := func(ref string, template, outputFile bool) bool {
		if !s.reference(ref, template, outputFile) {
			return false
		}
		if template || outputFile {
			return true
		}
		content, err := s.read(filepath.Clean(ref))
		return err == nil && s.stage(filepath.Clean(ref), content)
	}
	var review Report
	if !review.assess(doc, check) {
		return report, errors.New("unresolved or conflicting local reference; keep templates and credentials inside the source directory")
	}
	sender, err := delivery.Load(filepath.Join(output, "receivers.yaml"), "")
	if err != nil {
		return report, errors.New("cannot initialize migrated receivers or templates")
	}
	plan := routing.Planner{Policy: policy, Suppression: suppress, Receivers: sender, Mode: "live"}
	if err = plan.Validate(); err != nil {
		return report, errors.New("invalid receiver or interval binding")
	}
	for _, mode := range []string{"shadow", "live"} {
		name := "alertforge.yaml"
		body := fmt.Sprintf(serverYAML, report.MatcherMode, timeout, mode+".db", mode)
		if mode == "live" {
			name = "alertforge.live.yaml"
			body += "  receivers_file: receivers.yaml\n"
		}
		if !s.stage(name, []byte(body)) {
			return report, errors.New("cannot write server configuration")
		}
		if _, err = config.Load(filepath.Join(output, name)); err != nil {
			return report, errors.New("invalid generated server configuration")
		}
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil || !s.stage("migration-report.json", append(raw, '\n')) {
		return report, errors.New("cannot write migration report")
	}
	complete = true
	return report, nil
}

func suppressionDocument(doc *yaml.Node, source *am.Config) ([]byte, error) {
	var rules []suppression.InhibitRule
	for i, rule := range source.InhibitRules {
		from := am.Route{Match: rule.SourceMatch, MatchRE: rule.SourceMatchRE, Matchers: rule.SourceMatchers}
		to := am.Route{Match: rule.TargetMatch, MatchRE: rule.TargetMatchRE, Matchers: rule.TargetMatchers}
		rules = append(rules, suppression.InhibitRule{Name: fmt.Sprintf("am-%d", i+1), SourceMatchers: inhibitMatchers(from), TargetMatchers: inhibitMatchers(to), Equal: rule.Equal})
	}
	result := map[string]any{"apiVersion": "alertforge.io/v1alpha1", "kind": "SuppressionPolicy", "inhibit_rules": rules}
	var intervals []*yaml.Node
	for _, key := range []string{"time_intervals", "mute_time_intervals"} {
		if n := field(doc, key); n != nil {
			intervals = append(intervals, n.Content...)
		}
	}
	if len(intervals) > 0 {
		result["time_intervals"] = intervals
	}
	return yaml.Dump(result)
}

func inhibitMatchers(side am.Route) []suppression.Matcher {
	var out []suppression.Matcher
	for _, m := range side.AllMatchers() {
		out = append(out, suppression.Matcher{Name: m.Name, Op: m.Type.String(), Value: m.Value})
	}
	if len(out) == 0 {
		return []suppression.Matcher{{Name: "alertname", Op: "=~", Value: ".*"}}
	}
	return out
}
