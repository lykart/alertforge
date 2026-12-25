package config

import "testing"

func TestPublicListenerConfig(t *testing.T) {
	cfg, err := parse([]byte(sourceConfigBase + `  route_prefix: /ops/alerts
  cors_origin: 'https://(a|b)\.example\.test'
  tls: {cert_file: cert, key_file: key, client_ca_file: ca}
`))
	if err != nil || cfg.Server.RoutePrefix != "/ops/alerts" || cfg.Server.TLS.ClientCAFile != "ca" {
		t.Fatalf("public listener: %v", err)
	}
	for _, invalid := range []string{
		"tls: null", "tls: {}", "tls: {key_file: key}", "tls: {cert_file: cert}",
		"tls: {client_ca_file: ca}", "tls: {cert_file: cert, key_file: key, client_ca_file: ''}",
		"tls: {cert_file: cert, key_file: false}", "cors_origin: '['", "cors_origin: 'a)|(?:b'",
		"route_prefix: relative", "route_prefix: //host", "route_prefix: /a/../b",
		"route_prefix: /a//b", "route_prefix: /%2f", "route_prefix: /a?b", "route_prefix: /{wild}",
	} {
		if _, err := parse([]byte(sourceConfigBase + "  " + invalid)); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
}
