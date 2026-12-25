package amimport

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/suppression"
)

func TestBundlePrivateInputs(t *testing.T) {
	root := t.TempDir()
	const marker = "synthetic-private-value"
	write(t, root, "private/auth", marker)
	write(t, root, "templates/name.tmpl", `{{ define "title" }}synthetic{{ end }}`)
	write(t, root, "not-referenced", "unused")
	file := write(t, root, "am.yml", `global: {resolve_timeout: 7m}
templates: ['templates/*.tmpl']
route:
  receiver: sink
  routes:
    - matchers: ['service="api", env!="dev"']
      mute_time_intervals: [monthly]
mute_time_intervals:
  - name: monthly
    time_intervals: [{days_of_month: [-1], location: UTC}]
inhibit_rules:
  - source_match: {severity: critical}
    target_match_re: {severity: 'warning|info'}
    equal: [cluster]
receivers:
  - name: sink
    webhook_configs:
      - url: https://example.invalid/notify
        http_config:
          authorization: {credentials_file: private/auth}
`)
	dir := filepath.Join(t.TempDir(), "out")
	report, err := Bundle("", file, dir, MatcherFallback)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(report)
	if err != nil || report.Routes != 2 || report.TimeIntervals != 1 || report.InhibitRules != 1 || strings.Contains(string(data), marker) {
		t.Fatal("invalid migration summary")
	}
	for _, name := range []string{".", "private/auth", "templates/name.tmpl", "receivers.yaml", "migration-report.json"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatalf("unprotected output: %s", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "not-referenced")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("copied unrelated input")
	}
	if _, err := Bundle("", file, dir, MatcherFallback); err == nil {
		t.Fatal("accepted existing destination")
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "private/auth")); err != nil || string(raw) != marker {
		t.Fatal("credential was not preserved")
	}
	cfg, err := config.Load(filepath.Join(dir, "alertforge.yaml"))
	if err != nil || cfg.Notifications.Mode != "shadow" || cfg.Server.ResolveTimeout != 7*time.Minute {
		t.Fatal("unsafe or incorrect defaults")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "suppression.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := suppression.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2024, 2, 29, 12, 0, 0, 0, time.UTC)
	effects, _ := p.Evaluate(at, []suppression.Subject{
		{ID: "a", Labels: map[string]string{"severity": "critical"}},
		{ID: "b", Labels: map[string]string{"severity": "warning"}},
	})
	if !p.InTimeInterval("monthly", at) || len(effects["b"].Reasons) != 1 {
		t.Fatal("lost inhibition or calendar")
	}
}

func TestBundleRejectsUnsafeReferences(t *testing.T) {
	root := t.TempDir()
	outside := write(t, t.TempDir(), "outside", "synthetic")
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"link", "../outside", "missing", "/absolute"} {
		file := write(t, root, "am.yml", minimal+"templates: ['"+ref+"']\n")
		dir := filepath.Join(t.TempDir(), "output")
		if _, err := Bundle("", file, dir, MatcherFallback); err == nil {
			t.Fatal("accepted unsafe template")
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("left partial output")
		}
	}
}
