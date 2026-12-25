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

func matcherConfig(input string) string {
	return `route:
  receiver: main
  routes:
  - receiver: hit
    matchers: ['` + input + `']
receivers: [{name: main}, {name: hit}]
`
}

func TestMatcherSelection(t *testing.T) {
	for _, tc := range []struct {
		mode, input string
		labels      map[string]string
		want        string
	}{
		{MatcherFallback, `{team=ops, zone!="west", service=~"api\\d+", env!~"test.*"}`, map[string]string{"team": "ops", "service": "api5"}, "hit"},
		{MatcherFallback, `{team=ops, zone!="west", service=~"api\\d+", env!~"test.*"}`, map[string]string{"team": "ops", "service": "api5", "env": "testing"}, "main"},
		{MatcherFallback, `team="a,\"b\"\\c\nd"`, map[string]string{"team": "a,\"b\"\\c\nd"}, "hit"},
		{MatcherFallback, `"имя команды"="東京", 地域!=北`, map[string]string{"имя команды": "東京"}, "hit"},
		{MatcherFallback, `team=,service!~".+",zone!="west"`, nil, "hit"},
		{MatcherClassic, `team!=`, nil, "main"},
		{MatcherUTF8Strict, `team!~".*"`, nil, "main"},
		{MatcherUTF8Strict, `team=~"ops|dev"`, map[string]string{"team": "devops"}, "main"},
		{MatcherFallback, `team="\x61"`, map[string]string{"team": `\x61`}, "hit"},
		{MatcherClassic, `team="\x61"`, map[string]string{"team": "a"}, "main"},
		{MatcherUTF8Strict, `team="\x61"`, map[string]string{"team": "a"}, "hit"},
	} {
		r, err := PreviewWithMatcherMode([]byte(matcherConfig(tc.input)), tc.mode)
		if err != nil || r.Candidate == nil {
			t.Fatalf("%s %s: %v", tc.mode, tc.input, err)
		}
		set, err := rules.Compile(*r.Candidate)
		if err != nil {
			t.Fatal(err)
		}
		var change history.Change
		change.Alert.Labels = tc.labels
		got, err := set.Evaluate(t.Context(), change)
		if err != nil || len(got) != 1 || got[0].Receiver != tc.want {
			t.Errorf("%s %s: got %v, %v; want %s", tc.mode, tc.input, got, err, tc.want)
		}
	}
}

func TestMatcherRejection(t *testing.T) {
	for _, tc := range []struct{ mode, input string }{
		{"synthetic-private", "team=ops"},
		{MatcherClassic, `地域=synthetic-private`},
		{MatcherUTF8Strict, `team=`},
		{MatcherUTF8Strict, `team="\xff"`},
		{MatcherFallback, `team=synthetic-private,broken`},
		{MatcherFallback, `team=~")|("`},
		{MatcherFallback, `{}`},
		{MatcherFallback, ""},
		{MatcherFallback, "team=a" + strings.Repeat(" ", maxMatcherBytes)},
	} {
		r, err := PreviewWithMatcherMode([]byte(matcherConfig(tc.input)), tc.mode)
		data, marshalErr := json.Marshal(r)
		if err == nil || r.Candidate != nil || marshalErr != nil || strings.Contains(string(data)+err.Error(), "synthetic-private") {
			t.Errorf("unsafe result for %q", tc.mode)
		}
	}
}

func TestImportMatcherModes(t *testing.T) {
	root := t.TempDir()
	config := matcherConfig(`team="\x61",service!=test`)
	write(t, root, "config.yml", config)
	for _, tc := range []struct{ mode, flag string }{
		{MatcherFallback, ""},
		{MatcherClassic, "--enable-feature=classic-mode"},
		{MatcherUTF8Strict, "--enable-feature=utf8-strict-mode"},
	} {
		var bin string
		if dir := os.Getenv("AM_BIN"); dir != "" {
			bin = filepath.Join(dir, "amtool")
		} else {
			bin = write(t, t.TempDir(), "amtool", `#!/bin/sh
if [ "$1" = --version ]; then echo "amtool, version 0.35.1"; exit 0; fi
test "$*" = "`+strings.TrimSpace(tc.flag+" check-config ./config.yml")+`"
`)
		}
		r, err := ImportWithMatcherMode(t.Context(), root, "config.yml", baseline, bin, tc.mode)
		preview, previewErr := PreviewWithMatcherMode([]byte(config), tc.mode)
		if err != nil || previewErr != nil || r.Candidate == nil || !reflect.DeepEqual(r.Candidate, preview.Candidate) {
			t.Errorf("%s: import %v, preview %v", tc.mode, err, previewErr)
		}
	}
}
