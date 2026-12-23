package config

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	const header = "apiVersion: alertforge.io/v1alpha1\nkind: Configuration\n"
	const valid = header + "server:\n  listen: '[::1]:9093'\n"
	cfg, err := parse([]byte(valid))
	if err != nil || cfg.Server.Listen != "[::1]:9093" {
		t.Fatalf("IPv6 configuration: %+v, %v", cfg, err)
	}

	for name, input := range map[string]string{
		"unknown field":  valid + "  listne: ':1234'\n",
		"null key":       valid + "null: ignored\n",
		"nested null":    valid + "  ~: ignored\n",
		"duplicate":      valid + "  listen: ':1234'\n",
		"extra document": valid + "---\n" + valid,
		"missing server": header,
		"future version": strings.Replace(valid, "v1alpha1", "v2", 1),
		"invalid port":   strings.Replace(valid, "9093", "65536", 1),
		"ephemeral port": strings.Replace(valid, "9093", "0", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parse([]byte(input)); err == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
}
