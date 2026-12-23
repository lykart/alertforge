package auth

import (
	"fmt"
	"net/http"

	"github.com/lykart/alertforge/internal/config"
)

type Provider interface {
	Authenticate(*http.Request) (Principal, bool)
}

type Policy struct {
	Provider
	Challenge string
	checks    chan struct{}
}

// Authorize returns zero on success or the HTTP status to send on failure.
func (p *Policy) Authorize(r *http.Request) (Principal, int) {
	if p.checks != nil {
		select {
		case p.checks <- struct{}{}:
			defer func() { <-p.checks }()
		default:
			return Principal{}, http.StatusServiceUnavailable
		}
	}
	principal, ok := p.Authenticate(r)
	if !ok {
		return Principal{}, http.StatusUnauthorized
	}
	return principal, 0
}

type Policies struct {
	Ingest, API, Silences, UI, Metrics, Probes *Policy
}

type anonymous string

func (a anonymous) Authenticate(*http.Request) (Principal, bool) {
	return Principal{SourceID: string(a)}, true
}

func LoadPolicies(cfg config.Config) (Policies, error) {
	a := cfg.Auth
	if len(cfg.Sources) != 0 {
		a.Ingest = &config.Policy{Type: "bearer", Sources: cfg.Sources}
	}
	var policies Policies
	var fallback *Policy
	if a.Default != nil {
		var err error
		fallback, err = loadPolicy(*a.Default)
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
		p, err := loadPolicy(*group.spec)
		if err != nil {
			return Policies{}, fmt.Errorf("auth.%s: %w", group.name, err)
		}
		*group.target = p
	}
	if policies.API != policies.Ingest && sharesBearerToken(policies.API, policies.Ingest) {
		return Policies{}, fmt.Errorf("auth.api and effective auth.ingest must not share bearer tokens unless both inherit auth.default")
	}
	if a.Silences != nil {
		p, err := loadPolicy(*a.Silences)
		if err != nil {
			return Policies{}, fmt.Errorf("auth.silences: %w", err)
		}
		if sharesBearerToken(p, policies.Ingest) {
			return Policies{}, fmt.Errorf("auth.silences and effective auth.ingest must not share bearer tokens")
		}
		policies.Silences = p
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
