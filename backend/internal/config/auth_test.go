package config

import "testing"

func TestAuthConfiguration(t *testing.T) {
	const bearer = "{type: bearer, sources: [{id: reader, token_file: /missing/token}]}"
	cfg, err := parse([]byte(sourceConfigBase + "auth:\n" +
		"  default: {type: basic, users_file: /missing/users}\n" +
		"  ingest: {type: none}\n" +
		"  api: " + bearer + "\n" +
		"  silences: " + bearer + "\n" +
		"  reload: " + bearer + "\n" +
		"  metrics: " + bearer + "\n" +
		"  probes: " + bearer + "\n" +
		"sources: []\n"))
	if err != nil {
		t.Fatal(err)
	}
	auth := cfg.Auth
	if auth.Default == nil || auth.Default.Type != "basic" || auth.Default.UsersFile != "/missing/users" {
		t.Fatalf("default policy: %+v", auth.Default)
	}
	if auth.Ingest == nil || auth.Ingest.Type != "none" || auth.Ingest.SourceID != "anonymous" {
		t.Fatalf("ingest policy: %+v", auth.Ingest)
	}
	want := Source{ID: "reader", TokenFile: "/missing/token"}
	for _, policy := range []*Policy{auth.API, auth.Silences, auth.Reload, auth.Metrics, auth.Probes} {
		if policy == nil || policy.Type != "bearer" || len(policy.Sources) != 1 || policy.Sources[0] != want {
			t.Fatalf("bearer policy: %+v", policy)
		}
	}

	cfg, err = parse([]byte(sourceConfigBase + "auth: {ingest: {type: none, source_id: example.source}}\n"))
	if err != nil || cfg.Auth.Ingest == nil || cfg.Auth.Ingest.SourceID != "example.source" {
		t.Fatalf("explicit source ID: %+v, %v", cfg.Auth.Ingest, err)
	}
}

func TestAuthWithLegacySources(t *testing.T) {
	const legacy = "sources: [{id: legacy, token_file: /missing/token}]\n"
	for _, policy := range []string{
		"{type: none}",
		"{type: basic, users_file: /missing/users}",
		"{type: bearer, sources: [{id: legacy, token_file: /missing/token}]}",
	} {
		cfg, err := parse([]byte(sourceConfigBase + legacy + "auth: {default: " + policy + "}\n"))
		if err != nil {
			t.Fatal(err)
		}
		if len(cfg.Sources) != 1 || cfg.Auth.Default == nil || cfg.Auth.Ingest != nil ||
			cfg.Auth.API != nil || cfg.Auth.Metrics != nil || cfg.Auth.Probes != nil {
			t.Fatalf("legacy sources or explicit policies changed: %+v", cfg)
		}
	}

	if _, err := parse([]byte(sourceConfigBase + legacy + "auth: {ingest: {type: none}}\n")); err == nil {
		t.Fatal("accepted legacy sources alongside auth.ingest")
	}
}

func TestAuthConfigurationInvalid(t *testing.T) {
	for name, auth := range map[string]string{
		"null auth":           "null",
		"null policy":         "{ingest: null}",
		"unknown policy":      "{internal: {type: none}}",
		"null API":            "{api: null}",
		"null silences":       "{silences: null}",
		"null reload":         "{reload: null}",
		"reload users":        "{reload: {type: basic}}",
		"reload roles":        "{reload: {type: basic, users_file: users, roles: [missing]}}",
		"silences source ID":  "{silences: {type: none, source_id: example}}",
		"silences users":      "{silences: {type: basic}}",
		"silences bearer":     "{silences: {type: bearer, sources: []}}",
		"non-mapping API":     "{api: []}",
		"missing API type":    "{api: {}}",
		"invalid API type":    "{api: {type: oidc}}",
		"null API type":       "{api: {type: null}}",
		"API source ID":       "{api: {type: none, source_id: example}}",
		"null UI":             "{ui: null}",
		"bearer UI":           "{ui: {type: bearer, sources: [{id: reader, token_file: token}]}}",
		"future OIDC":         "{ingest: {type: oidc}}",
		"unknown field":       "{ingest: {type: none, extra: null}}",
		"duplicate field":     "{ingest: {type: none, type: basic}}",
		"missing type":        "{default: {}}",
		"null type":           "{default: {type: null}}",
		"null extra file":     "{default: {type: none, users_file: null}}",
		"extra file":          "{default: {type: none, users_file: /missing/users}}",
		"empty extra file":    "{default: {type: none, users_file: ''}}",
		"null extra list":     "{default: {type: none, sources: null}}",
		"empty extra list":    "{default: {type: none, sources: []}}",
		"extra basic list":    "{default: {type: basic, users_file: /missing/users, sources: []}}",
		"extra source ID":     "{default: {type: none, source_id: example}}",
		"metrics source ID":   "{metrics: {type: none, source_id: example}}",
		"probes source ID":    "{probes: {type: none, source_id: example}}",
		"null source ID":      "{ingest: {type: none, source_id: null}}",
		"empty source ID":     "{ingest: {type: none, source_id: ''}}",
		"invalid source ID":   "{ingest: {type: none, source_id: _example}}",
		"basic source ID":     "{ingest: {type: basic, users_file: /missing/users, source_id: example}}",
		"missing users file":  "{metrics: {type: basic}}",
		"non-string file":     "{metrics: {type: basic, users_file: 123}}",
		"control in file":     `{metrics: {type: basic, users_file: "/users\tfile"}}`,
		"missing sources":     "{probes: {type: bearer}}",
		"empty sources":       "{probes: {type: bearer, sources: []}}",
		"null source":         "{probes: {type: bearer, sources: [null]}}",
		"numeric source ID":   "{probes: {type: bearer, sources: [{id: 123, token_file: /missing/token}]}}",
		"duplicate source ID": "{probes: {type: bearer, sources: [{id: one, token_file: /one}, {id: one, token_file: /two}]}}",
		"inline token":        "{probes: {type: bearer, sources: [{id: one, token_file: /one, token: null}]}}",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parse([]byte(sourceConfigBase + "auth: " + auth + "\n")); err == nil {
				t.Fatal("invalid auth configuration accepted")
			}
		})
	}
}
