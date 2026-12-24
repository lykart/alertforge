package config

import (
	"strings"
	"testing"
	"time"
)

func TestScopedOIDC(t *testing.T) {
	const settings = `roles:
  - name: staff
    groups: [monitoring]
    subjects: ["oidc:example"]
oidc:
  issuer: https://issuer.example.test
  client_id: console
  client_secret_file: /run/secrets/client
  redirect_url: https://alerts.example.test/auth/callback
auth:
  ui: {type: oidc, roles: [staff]}
  api: {type: oidc, roles: [staff]}
  ingest: {type: none}
  reload: {type: basic, users_file: users}
`
	cfg, err := parse([]byte(sourceConfigBase + settings))
	if err != nil || cfg.OIDC.SessionTTL != time.Hour || cfg.Auth.Audit != nil {
		t.Fatal(err)
	}
	prefixed := sourceConfigBase + "  route_prefix: /alerts\n" + settings
	if _, err := parse([]byte(prefixed)); err == nil {
		t.Fatal("accepted callback outside route prefix")
	}
	if _, err := parse([]byte(strings.Replace(prefixed, "/auth/callback", "/alerts/auth/callback", 1))); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{"reload: {type: basic, users_file: users}", "reload: {type: oidc, roles: [staff]}"},
		{"[staff]", "[missing]"}, {"[staff]", "[]"}, {"[staff]", "null"}, {"[staff]", "[true]"},
		{"https://issuer", "http://issuer"}, {"auth/callback", "auth/other"}, {"oidc:example", "example"},
		{"ingest: {type: none}", "ingest: {type: oidc, roles: [staff]}"}, {"type: none", "type: none, roles: [staff]"},
	} {
		if _, err := parse([]byte(sourceConfigBase + strings.Replace(settings, change[0], change[1], 1))); err == nil {
			t.Errorf("accepted %q", change)
		}
	}
}
