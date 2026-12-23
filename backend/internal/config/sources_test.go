package config

import (
	"fmt"
	"strings"
	"testing"
)

const sourceConfigBase = "apiVersion: alertforge.io/v1alpha1\nkind: Configuration\nserver:\n  listen: ':9093'\n"

func TestSourcesConfiguration(t *testing.T) {
	for _, sources := range []string{"", "sources: []\n"} {
		cfg, err := parse([]byte(sourceConfigBase + sources))
		if err != nil || len(cfg.Sources) != 0 {
			t.Fatalf("optional sources: %+v, %v", cfg.Sources, err)
		}
	}

	want := Source{ID: "Example_1.prod-east", TokenFile: "/missing/source-token"}
	cfg, err := parse([]byte(sourceConfigBase + fmt.Sprintf("sources: [{id: %s, token_file: %s}]\n", want.ID, want.TokenFile)))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sources) != 1 || cfg.Sources[0] != want {
		t.Fatalf("sources: %+v, want [%+v]", cfg.Sources, want)
	}
}

func TestSourcesConfigurationInvalid(t *testing.T) {
	for name, value := range map[string]string{
		"null sequence":      "null",
		"mapping":            "{id: one, token_file: /one}",
		"null source":        "[null]",
		"scalar source":      "[one]",
		"unknown field":      "[{id: one, token_file: /one, token: inline}]",
		"duplicate key":      "[{id: one, id: two, token_file: /one}]",
		"missing ID":         "[{token_file: /one}]",
		"numeric ID":         "[{id: 123, token_file: /one}]",
		"invalid ID prefix":  "[{id: _one, token_file: /one}]",
		"invalid ID rune":    "[{id: 'oné', token_file: /one}]",
		"invalid ID length":  "[{id: " + strings.Repeat("a", 65) + ", token_file: /one}]",
		"duplicate ID":       "[{id: one, token_file: /one}, {id: one, token_file: /two}]",
		"missing token file": "[{id: one}]",
		"null token file":    "[{id: one, token_file: null}]",
		"blank token file":   "[{id: one, token_file: ' '}]",
		"control in path":    `[{id: one, token_file: "/one\tfile"}]`,
		"duplicate file":     "[{id: one, token_file: /one}, {id: two, token_file: /./one}]",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parse([]byte(sourceConfigBase + "sources: " + value + "\n")); err == nil {
				t.Fatal("invalid source configuration accepted")
			}
		})
	}
}

func TestSourcesConfigurationLimit(t *testing.T) {
	var yaml strings.Builder
	yaml.WriteString(sourceConfigBase + "sources:\n")
	for i := range maxSources {
		fmt.Fprintf(&yaml, "  - {id: %s%d, token_file: /tokens/%d}\n", strings.Repeat("a", 61), i, i)
	}
	cfg, err := parse([]byte(yaml.String()))
	if err != nil || len(cfg.Sources) != maxSources {
		t.Fatalf("want %d sources, got %d: %v", maxSources, len(cfg.Sources), err)
	}
	yaml.WriteString("  - {id: extra, token_file: /tokens/extra}\n")
	if _, err := parse([]byte(yaml.String())); err == nil {
		t.Fatal("accepted too many sources")
	}
}
