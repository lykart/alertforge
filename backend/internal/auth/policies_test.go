package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lykart/alertforge/internal/config"
)

func TestScopedPermissions(t *testing.T) {
	users := writeToken(t, "operator: "+testBasicHash(t, "sample-password")+"\nreader: "+testBasicHash(t, "sample-password")+"\n")
	scoped := func(role string) *config.Policy {
		return &config.Policy{Type: "basic", UsersFile: users, Roles: []string{role}}
	}
	cfg := config.Config{Roles: []config.Role{
		{Name: "read", Subjects: []string{"basic:reader", "basic:operator"}},
		{Name: "admin", Subjects: []string{"basic:operator"}},
		{Name: "send", Subjects: []string{"bearer:reader"}},
	}, Auth: config.Auth{API: scoped("read"), Ingest: scoped("send"), Audit: scoped("admin"), Silences: scoped("admin"), Reload: scoped("admin")}}
	p, err := LoadPolicies(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		user   string
		policy *Policy
		want   int
	}{
		{"reader", p.API, 0}, {"reader", p.Audit, http.StatusForbidden}, {"operator", p.Audit, 0},
		{"reader", p.Reload, http.StatusForbidden}, {"operator", p.Reload, 0},
		{"reader", p.Silences, http.StatusForbidden}, {"operator", p.Silences, 0}, {"reader", p.Ingest, http.StatusForbidden},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.SetBasicAuth(tc.user, "sample-password")
		who, status := tc.policy.Authorize(r)
		if status != tc.want {
			t.Fatalf("%s: got %d want %d", tc.user, status, tc.want)
		}
		if status == http.StatusForbidden && (tc.policy.AuditActor(who) != "basic:"+tc.user || who.SourceID != "") {
			t.Fatal("expected verified subject without sender identity")
		}
	}
}

func TestLoadPoliciesIndependentBearer(t *testing.T) {
	policies, err := LoadPolicies(config.Config{Auth: config.Auth{
		API: &config.Policy{Type: "bearer", Sources: []config.Source{
			{ID: "reader", TokenFile: writeToken(t, "sample-reader")},
		}},
		Ingest: &config.Policy{Type: "bearer", Sources: []config.Source{
			{ID: "sender", TokenFile: writeToken(t, "sample-sender")},
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		token string
		id    string
		allow *Policy
		deny  *Policy
	}{
		{"sample-reader", "reader", policies.API, policies.Ingest},
		{"sample-sender", "sender", policies.Ingest, policies.API},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Authorization", "Bearer "+tt.token)
		if got, status := tt.allow.Authorize(r); status != 0 || got != (Principal{Subject: tt.id, SourceID: tt.id}) {
			t.Fatalf("%s policy: got %+v and status %d", tt.id, got, status)
		}
		if _, status := tt.deny.Authorize(r); status != http.StatusUnauthorized {
			t.Fatalf("%s accepted by the other policy: status %d", tt.id, status)
		}
	}
}

func TestLoadPoliciesRejectsSharedBearer(t *testing.T) {
	const token = "sample-shared"
	reader := &config.Policy{Type: "bearer", Sources: []config.Source{
		{ID: "reader", TokenFile: writeToken(t, token+"\r\n")},
	}}
	sender := &config.Policy{Type: "bearer", Sources: []config.Source{
		{ID: "other", TokenFile: writeToken(t, "sample-other")},
		{ID: "sender", TokenFile: writeToken(t, token)},
	}}
	for name, cfg := range map[string]config.Config{
		"both explicit":         {Auth: config.Auth{API: reader, Ingest: sender}},
		"API inherits":          {Auth: config.Auth{Default: reader, Ingest: sender}},
		"ingest inherits":       {Auth: config.Auth{API: reader, Default: sender}},
		"same explicit policy":  {Auth: config.Auth{API: reader, Ingest: reader}},
		"API and legacy":        {Auth: config.Auth{API: reader}, Sources: sender.Sources},
		"inherited API, legacy": {Auth: config.Auth{Default: reader}, Sources: sender.Sources},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := LoadPolicies(cfg)
			if err == nil || !strings.Contains(err.Error(), "auth.api and effective auth.ingest") {
				t.Fatalf("expected shared bearer token error, got %v", err)
			}
			if strings.Contains(err.Error(), token) {
				t.Fatal("error disclosed token")
			}
		})
	}

	policies, err := LoadPolicies(config.Config{Auth: config.Auth{Default: reader}})
	if err != nil || policies.API == nil || policies.API != policies.Ingest || policies.API != policies.Metrics {
		t.Fatalf("expected shared default policy, got %+v, %v", policies, err)
	}

	policies, err = LoadPolicies(config.Config{Auth: config.Auth{
		Default: reader,
		API:     &config.Policy{Type: "none"},
		Ingest:  sender,
	}})
	if err != nil || policies.API == nil {
		t.Fatalf("ineffective API default should not cause a conflict: %+v, %v", policies, err)
	}
}

func TestReloadPolicy(t *testing.T) {
	cfg := config.Config{Auth: config.Auth{Default: &config.Policy{Type: "none"}}}
	p, err := LoadPolicies(cfg)
	if err != nil || p.Reload != nil {
		t.Fatalf("unexpected default reload access: %+v, %v", p.Reload, err)
	}
	r := httptest.NewRequest(http.MethodPost, "/-/reload", nil)
	cfg.Auth.Reload = &config.Policy{Type: "none"}
	p, err = LoadPolicies(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, status := p.Reload.Authorize(r); status != 0 {
		t.Fatalf("explicit anonymous reload: %d", status)
	}
	cfg.Auth.Reload = &config.Policy{Type: "bearer", Sources: []config.Source{
		{ID: "operator", TokenFile: writeToken(t, "sample-reload")},
	}}
	p, err = LoadPolicies(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, status := p.Reload.Authorize(r); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated reload: %d", status)
	}
	r.Header.Set("Authorization", "Bearer sample-reload")
	if got, status := p.Reload.Authorize(r); status != 0 || got.Subject != "operator" {
		t.Fatalf("bearer reload: %+v, %d", got, status)
	}
	cfg.Auth.Default = cfg.Auth.Reload
	if _, err := LoadPolicies(cfg); err == nil || !strings.Contains(err.Error(), "auth.reload and effective auth.ingest") {
		t.Fatalf("expected shared bearer error, got %v", err)
	}
	cfg.Auth.Reload = &config.Policy{Type: "oidc"}
	if _, err := LoadPolicies(cfg); err == nil || !strings.Contains(err.Error(), "auth.reload cannot use browser sessions") {
		t.Fatalf("expected browser session error, got %v", err)
	}
}

func TestSilencesPolicy(t *testing.T) {
	writer := &config.Policy{Type: "bearer", Sources: []config.Source{
		{ID: "writer", TokenFile: writeToken(t, "sample-shared")},
	}}
	sender := &config.Policy{Type: "bearer", Sources: []config.Source{
		{ID: "sender", TokenFile: writeToken(t, "sample-shared\n")},
	}}
	for _, cfg := range []config.Config{
		{Auth: config.Auth{Default: sender, Silences: writer}},
		{Auth: config.Auth{Ingest: sender, Silences: writer}},
		{Auth: config.Auth{Silences: writer}, Sources: sender.Sources},
	} {
		if _, err := LoadPolicies(cfg); err == nil || !strings.Contains(err.Error(), "auth.silences and effective auth.ingest") {
			t.Fatalf("expected shared bearer error, got %v", err)
		}
	}
	p, err := LoadPolicies(config.Config{Auth: config.Auth{Default: writer}})
	if err != nil || p.Silences != nil {
		t.Fatalf("unexpected default write access: %+v, %v", p, err)
	}
	users := writeToken(t, "ops: "+testBasicHash(t, "sample-password")+"\n")
	p, err = LoadPolicies(config.Config{Auth: config.Auth{
		Default: &config.Policy{Type: "none"}, Silences: &config.Policy{Type: "basic", UsersFile: users},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	if _, status := p.Silences.Authorize(r); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated write: %d", status)
	}
	r.SetBasicAuth("ops", "sample-password")
	if got, status := p.Silences.Authorize(r); status != 0 || got.Subject != "ops" {
		t.Fatalf("basic writer: %+v, %d", got, status)
	}
}

func TestLoadPoliciesAPIAccess(t *testing.T) {
	users := writeToken(t, "reader: "+testBasicHash(t, "sample-password")+"\n")
	policies, err := LoadPolicies(config.Config{Auth: config.Auth{
		Default: &config.Policy{Type: "none"},
		API:     &config.Policy{Type: "basic", UsersFile: users},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if _, status := policies.API.Authorize(r); status != http.StatusUnauthorized || policies.API.Challenge != `Basic realm="alertforge"` {
		t.Fatalf("Basic API authorization status %d, challenge %q", status, policies.API.Challenge)
	}
	r.SetBasicAuth("reader", "sample-password")
	if got, status := policies.API.Authorize(r); status != 0 || got.Subject != "reader" {
		t.Fatalf("Basic API authorization: got %+v and status %d", got, status)
	}

	policies, err = LoadPolicies(config.Config{Auth: config.Auth{
		Default: &config.Policy{Type: "basic", UsersFile: users},
		API:     &config.Policy{Type: "none"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Del("Authorization")
	if got, status := policies.API.Authorize(r); status != 0 || got.Subject != "" || policies.API.Challenge != "" {
		t.Fatalf("anonymous API authorization: got %+v and status %d", got, status)
	}
	if _, status := policies.Ingest.Authorize(r); status != http.StatusUnauthorized {
		t.Fatalf("API override changed default ingestion policy: status %d", status)
	}

	policies, err = LoadPolicies(config.Config{Auth: config.Auth{Ingest: &config.Policy{Type: "none"}}})
	if err != nil || policies.API != nil {
		t.Fatalf("API without explicit or default policy: got %+v, %v", policies, err)
	}
}
