package auth

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/lykart/alertforge/internal/config"
)

type Provider interface {
	Authenticate(*http.Request) (Principal, bool)
}

type Policy struct {
	Provider
	Challenge string
	checks    chan struct{}
	kind      string
	roles     []config.Role
	oidc      *OIDC
}

// Authorize returns zero on success. A 403 retains the verified subject for audit only.
func (p *Policy) Authorize(r *http.Request) (Principal, int) {
	if p.checks != nil {
		select {
		case p.checks <- struct{}{}:
			defer func() { <-p.checks }()
		default:
			return Principal{}, http.StatusServiceUnavailable
		}
	}
	var principal Principal
	var groups []string
	var ok bool
	if p.oidc != nil {
		principal.Subject, groups, ok = p.oidc.Identity(r)
	} else {
		principal, ok = p.Authenticate(r)
	}
	if !ok {
		return Principal{}, http.StatusUnauthorized
	}
	if !p.allowed(principal.Subject, groups) {
		return Principal{Subject: principal.Subject}, http.StatusForbidden
	}
	return principal, 0
}

func (p *Policy) AuditActor(principal Principal) string {
	if principal.Subject == "" {
		return "anonymous"
	}
	return p.kind + ":" + principal.Subject
}

func (p *Policy) allowed(subject string, groups []string) bool {
	if len(p.roles) == 0 {
		return p.kind != "oidc"
	}
	for _, role := range p.roles {
		for _, id := range role.Subjects {
			if id == p.kind+":"+subject {
				return true
			}
		}
		for _, name := range role.Groups {
			for _, group := range groups {
				if group == name {
					return true
				}
			}
		}
	}
	return false
}

type Policies struct {
	Ingest, API, Silences, UI, Metrics, Probes, Audit, Reload *Policy
	OIDC                                                      *OIDC
}

func (p *Policy) Restricted() bool { return len(p.roles) > 0 }

func (p Policies) ReaderMethods() []string {
	methods := []string{}
	if p.OIDC != nil {
		return methods
	}
	for _, policy := range []*Policy{p.API, p.Silences, p.Audit} {
		if policy == nil {
			continue
		}
		var method string
		switch policy.kind {
		case "basic":
			method = "Basic"
		case "bearer":
			method = "Bearer"
		default:
			continue
		}
		if !slices.Contains(methods, method) {
			methods = append(methods, method)
		}
	}
	return methods
}

type anonymous string

func (a anonymous) Authenticate(*http.Request) (Principal, bool) {
	return Principal{SourceID: string(a)}, true
}

func LoadPolicies(cfg config.Config) (Policies, error) {
	return LoadPoliciesContext(context.Background(), cfg)
}

func LoadPoliciesContext(ctx context.Context, cfg config.Config) (Policies, error) {
	a := cfg.Auth
	if a.Reload != nil && a.Reload.Type == "oidc" {
		return Policies{}, fmt.Errorf("auth.reload cannot use browser sessions")
	}
	if len(cfg.Sources) != 0 {
		a.Ingest = &config.Policy{Type: "bearer", Sources: cfg.Sources}
	}
	var policies Policies
	if cfg.OIDC != nil {
		o, err := NewOIDC(ctx, *cfg.OIDC)
		if err != nil {
			return Policies{}, err
		}
		policies.OIDC = o
	}
	load := func(spec config.Policy) (*Policy, error) {
		p := &Policy{oidc: policies.OIDC, Challenge: "OIDC"}
		if spec.Type != "oidc" {
			var err error
			p, err = loadPolicy(spec)
			if err != nil {
				return nil, err
			}
		} else if policies.OIDC == nil {
			return nil, fmt.Errorf("OIDC is not configured")
		}
		p.kind = spec.Type
		for _, name := range spec.Roles {
			for _, role := range cfg.Roles {
				if role.Name == name {
					p.roles = append(p.roles, role)
				}
			}
		}
		if len(p.roles) != len(spec.Roles) {
			return nil, fmt.Errorf("unknown role")
		}
		return p, nil
	}
	var fallback *Policy
	if a.Default != nil {
		var err error
		fallback, err = load(*a.Default)
		if err != nil {
			return Policies{}, fmt.Errorf("auth.default: %w", err)
		}
	}
	for _, group := range []struct {
		name   string
		spec   *config.Policy
		target **Policy
	}{
		{"ingest", a.Ingest, &policies.Ingest},
		{"api", a.API, &policies.API},
		{"ui", a.UI, &policies.UI},
		{"metrics", a.Metrics, &policies.Metrics},
		{"probes", a.Probes, &policies.Probes},
	} {
		if group.spec == nil {
			*group.target = fallback
			continue
		}
		p, err := load(*group.spec)
		if err != nil {
			return Policies{}, fmt.Errorf("auth.%s: %w", group.name, err)
		}
		*group.target = p
	}
	if policies.API != policies.Ingest && sharesBearerToken(policies.API, policies.Ingest) {
		return Policies{}, fmt.Errorf("auth.api and effective auth.ingest must not share bearer tokens unless both inherit auth.default")
	}
	for _, admin := range []struct {
		name   string
		spec   *config.Policy
		target **Policy
	}{
		{"silences", a.Silences, &policies.Silences}, {"audit", a.Audit, &policies.Audit},
		{"reload", a.Reload, &policies.Reload},
	} {
		if admin.spec == nil {
			continue
		}
		p, err := load(*admin.spec)
		if err != nil {
			return Policies{}, fmt.Errorf("auth.%s: %w", admin.name, err)
		}
		if sharesBearerToken(p, policies.Ingest) {
			return Policies{}, fmt.Errorf("auth.%s and effective auth.ingest must not share bearer tokens", admin.name)
		}
		*admin.target = p
	}
	return policies, nil
}

func sharesBearerToken(api, ingest *Policy) bool {
	if api == nil || ingest == nil {
		return false
	}
	reader, readerOK := api.Provider.(*Authenticator)
	sender, senderOK := ingest.Provider.(*Authenticator)
	if !readerOK || !senderOK {
		return false
	}
	for _, readCredential := range reader.credentials {
		for _, sendCredential := range sender.credentials {
			if readCredential.digest == sendCredential.digest {
				return true
			}
		}
	}
	return false
}

func loadPolicy(spec config.Policy) (*Policy, error) {
	switch spec.Type {
	case "none":
		id := spec.SourceID
		if id == "" {
			id = "anonymous"
		}
		return &Policy{Provider: anonymous(id)}, nil
	case "basic":
		p, err := LoadBasic(spec.UsersFile)
		return &Policy{Provider: p, Challenge: `Basic realm="alertforge"`, checks: make(chan struct{}, maxBasicChecks)}, err
	case "bearer":
		p, err := Load(spec.Sources)
		return &Policy{Provider: p, Challenge: `Bearer realm="alertforge"`}, err
	default:
		return nil, fmt.Errorf("unsupported authentication type %q", spec.Type)
	}
}
