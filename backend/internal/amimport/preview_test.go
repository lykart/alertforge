package amimport

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestPreviewUnverified(t *testing.T) {
	const source = `route: {receiver: main}
templates: ['/missing/synthetic-private/*.tmpl']
global: {smtp_auth_password_file: ../synthetic-private}
receivers:
- name: main
  webhook_configs:
  - url: https://example.invalid/synthetic-private
    payload: {synthetic-private: synthetic-private}
- name: synthetic-private
  slack_configs:
  - text: '{{ template "synthetic-private" . }}'
`
	r, err := Preview([]byte(source))
	if err != nil || r.Deployable || r.Candidate == nil || len(r.Candidate.Rules) != 1 || r.Candidate.Rules[0].Receiver != "main" {
		t.Fatal("expected selection-only preview", err)
	}
	if len(r.Diagnostics) == 0 || r.Diagnostics[0].Outcome != manual || !strings.Contains(r.Diagnostics[0].Reason, "amtool check-config was not run") {
		t.Fatal("missing upstream check warning")
	}
	data, err := json.Marshal(r)
	if err != nil || strings.Contains(string(data)+r.Text(), "synthetic-private") || strings.Contains(r.Text(), "preserved") {
		t.Fatal("unsafe report")
	}
	for _, path := range []string{"templates[0]", "global.smtp_auth_password_file"} {
		if !strings.Contains(r.Text(), path+" -> -: "+manual+": file reference unverified") {
			t.Errorf("missing file warning for %s", path)
		}
	}
}

func TestPreviewReject(t *testing.T) {
	configs := []string{
		"", "[]", "route: [synthetic-private", minimal + "---\n" + minimal,
		minimal + "synthetic-private: true", minimal + "route: {}", minimal + "global: []",
		minimal + "global: {smtp_auth_password_file: []}", minimal + "templates: [false]",
		minimal + "templates: &list [x]", minimal + "templates: [!!str x]",
		minimal + "inhibit_rules: [null]", minimal + "time_intervals: {}",
		"route: {receiver: 42}\nreceivers: [{name: '42'}]",
		"route: {receiver: '42'}\nreceivers: [{name: 42}]",
		"route: {receiver: main}\nreceivers: [{name: main, webhook_configs: [true]}]",
		"route: {receiver: main}\nreceivers: [{name: main, synthetic-private: true}]",
		"route: {receiver: main}\nreceivers: [{name: main}, {name: main}]",
		minimal + "#" + strings.Repeat("x", maxPreviewBytes),
		minimal + "global: {x: [" + strings.Repeat("a,", maxPreviewNodes) + "]}",
		minimal + "global: {x: " + strings.Repeat("[", 8000) + strings.Repeat("]", 8000) + "}",
		minimal + "#\xff",
	}
	for _, extra := range []string{
		`continue: "false"`, "continue: true", "match: {}", "routes: {}", "routes: [null]",
		"routes: [{receiver: []}]", "routes: [{receiver: null}]", "routes: [{receiver: ''}]",
		"routes: [{receiver: synthetic-private}]", "routes: [{synthetic-private: 1}]",
		"routes: [{continue: 1}]", "routes: [{matchers: [true]}]", "routes: [{matchers: {}}]",
		"routes: [{match: {service: 1}}]", "routes: [{match_re: {team: ')|('}}]",
		"routes: [{match_re: {bad-key: '.*'}}]", `routes: [{matchers: ['team=~"["']}]`,
		"group_by: [false]", "labels: []", "group_interval: 42", "active_time_intervals: [night]",
	} {
		configs = append(configs, strings.Replace(minimal, "receiver: main", "receiver: main, "+extra, 1))
	}
	for i, config := range configs {
		r, err := Preview([]byte(config))
		data, marshalErr := json.Marshal(r)
		if err == nil || r.Candidate != nil || r.Deployable || len(r.Diagnostics) < 2 ||
			marshalErr != nil || strings.Contains(fmt.Sprint(string(data), r.Text(), err), "synthetic-private") {
			t.Errorf("case %d: unexpected success or unsafe report", i)
		}
	}
}
