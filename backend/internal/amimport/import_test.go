package amimport

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/rules"
)

func write(t *testing.T, root, name, data string) string {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0700); err != nil {
		t.Fatal(err)
	}
	return p
}

func tool(t *testing.T, version, check string) string {
	return write(t, t.TempDir(), "amtool", `#!/bin/sh
case "$1" in
--version) echo "amtool, version `+version+` (test)" >&2;;
check-config) test -f "$2" || exit 2
echo synthetic-private >&2
echo synthetic-private
`+check+`;;
*) exit 3;;
esac
`)
}

const minimal = `route: {receiver: main}
receivers: [{name: main}]
`

func TestSelection(t *testing.T) {
	root := t.TempDir()
	const config = `route:
  receiver: main
  routes:
  - receiver: audit
    match: {severity: high}
    continue: true
  - receiver: ops
    match_re: {team: "ops|infra"}
    routes:
    - matchers: ['service="api"']
    - receiver: audit
      matchers: ['zone!="east"', 'service!~"internal.*"']
  - receiver: empty
    matchers: ['team=""']
  - receiver: literal
    matchers: ['team="\" || true || \""']
receivers: [{name: main}, {name: ops}, {name: audit}, {name: empty}, {name: literal}]
`
	write(t, root, "config.yml", config)
	bin := tool(t, "0.35.1", "exit 0")
	r, err := ImportWithMatcherMode(t.Context(), root, "config.yml", baseline, bin, MatcherFallback)
	if err != nil || r.Candidate == nil || r.Deployable {
		t.Fatal(r.Text(), err)
	}
	preview, err := Preview([]byte(config))
	if err != nil || !reflect.DeepEqual(preview.Candidate, r.Candidate) {
		t.Fatal("preview selection differs from offline import", err)
	}
	again, err := ImportWithMatcherMode(t.Context(), root, "config.yml", baseline, bin, MatcherFallback)
	if err != nil || !reflect.DeepEqual(r, again) {
		t.Fatal("unstable report")
	}
	set, err := rules.Compile(*r.Candidate)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ team, service, severity, want string }{
		{"infra", "api", "high", "audit,ops"},
		{"ops", "worker", "", "audit"},
		{"ops", "internal-x", "", "ops"},
		{"devops", "", "", "main"},
		{"other", "", "high", "audit"},
		{"", "", "", "empty"},
		{`" || true || "`, "", "", "literal"},
	} {
		var c history.Change
		c.Alert.Labels = map[string]string{"severity": tc.severity, "service": tc.service}
		if tc.team != "" {
			c.Alert.Labels["team"] = tc.team
		}
		got, err := set.Evaluate(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, d := range got {
			names = append(names, d.Receiver)
		}
		if strings.Join(names, ",") != tc.want {
			t.Errorf("%+v: got %v", tc, names)
		}
	}
}

func TestAssessment(t *testing.T) {
	root := t.TempDir()
	write(t, root, "templates/a.tmpl", "synthetic-private")
	write(t, root, "conf/key", "synthetic-private")
	write(t, root, "conf/am.yml", `route: {receiver: main}
templates: ["../templates/*.tmpl"]
inhibit_rules: [{equal: [team]}]
receivers:
- name: main
  webhook_configs:
  - url: https://example.invalid/synthetic-private
    http_config:
      basic_auth: {username: synthetic-private, password_file: key}
    payload: {synthetic-private: synthetic-private}
`)
	bin := tool(t, "0.35.1", `test -f templates/a.tmpl && test ! -f conf/key`)
	r, err := ImportWithMatcherMode(t.Context(), root, "conf/am.yml", baseline, bin, MatcherFallback)
	if err != nil {
		t.Fatal(err, r.Text())
	}
	data, err := json.Marshal(r)
	if err != nil || strings.Contains(string(data)+r.Text(), "synthetic-private") {
		t.Fatal("redaction failed")
	}
	for _, s := range []string{"templates[0]", "inhibit_rules[0].equal", "webhook_configs[0].http_config.basic_auth.password_file", manual, "unsupported"} {
		if !strings.Contains(r.Text(), s) {
			t.Errorf("missing %s", s)
		}
	}
}

func TestRejectBeforeExecution(t *testing.T) {
	root := t.TempDir()
	outside := write(t, t.TempDir(), "outside.tmpl", "synthetic-private")
	if err := os.Symlink(outside, filepath.Join(root, "linked.tmpl")); err != nil {
		t.Fatal(err)
	}
	write(t, root, "local/a.tmpl", "safe")
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(root, "blocked")); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{
		"#" + strings.Repeat("x", 1<<20),
		"templates: [" + strings.Repeat("'local/a.tmpl',", 257) + "]",
		"templates: ['*/*.tmpl']",
		"templates: ['../*.tmpl']", "templates: ['/*.tmpl']", "templates: ['*.tmpl']",
		"templates: ['missing/*.tmpl']", "global: {smtp_auth_password_file: ../key}",
		"templates: &files [a]", "---\n" + minimal, "route: {}", "synthetic-private: 1",
	} {
		write(t, root, "config", minimal+suffix)
		r, err := ImportWithMatcherMode(t.Context(), root, "config", baseline, "", MatcherFallback)
		if err == nil || r.Candidate != nil || strings.Contains(r.Text(), "amtool") || strings.Contains(r.Text(), "synthetic-private") {
			t.Errorf("unexpected assessment: %s", r.Text())
		}
	}
}

func TestFailClosed(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct{ version, reported, check, config string }{
		{"", "0.35.1", "exit 0", minimal},
		{baseline, "0.35.10", "exit 0", minimal},
		{baseline, "0.35.1", "exit 1", minimal},
		{baseline, "0.35.1", "exit 0", strings.Replace(minimal, "receiver: main", `receiver: main, routes: [{matchers: ['team=unquoted,broken']}]`, 1)},
		{baseline, "0.35.1", "exit 0", strings.Replace(minimal, "receiver: main", "receiver: missing", 1)},
	} {
		write(t, root, "config", tc.config)
		r, err := ImportWithMatcherMode(t.Context(), root, "config", tc.version, tool(t, tc.reported, tc.check), MatcherFallback)
		if err == nil || r.Candidate != nil || r.Deployable || strings.Contains(r.Text()+err.Error(), "synthetic-private") {
			t.Fatal("unexpected success or disclosure")
		}
	}
}
