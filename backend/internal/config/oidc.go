package config

import (
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode"
)

type Role struct {
	Name     string   `yaml:"name"`
	Subjects []string `yaml:"subjects"`
	Groups   []string `yaml:"groups"`
}

type OIDC struct {
	Issuer           string        `yaml:"issuer"`
	ClientID         string        `yaml:"client_id"`
	ClientSecretFile string        `yaml:"client_secret_file"`
	RedirectURL      string        `yaml:"redirect_url"`
	SessionTTL       time.Duration `yaml:"session_ttl"`
}

func (c *Config) validateAccess() error {
	known := map[string]bool{}
	for _, role := range c.Roles {
		if known[role.Name] || !sourceIDPattern.MatchString(role.Name) || len(role.Groups)+len(role.Subjects) == 0 {
			return errors.New("roles require unique names and at least one subject or group")
		}
		known[role.Name] = true
		for _, subject := range role.Subjects {
			kind, id, ok := strings.Cut(subject, ":")
			if !ok || strings.TrimSpace(id) == "" || strings.ContainsFunc(id, unicode.IsControl) || (kind != "basic" && kind != "bearer" && kind != "oidc") {
				return errors.New("role subjects require basic:, bearer: or oidc: followed by an ID")
			}
		}
	}
	a := c.Auth
	oidc := false
	for _, p := range []*Policy{a.Default, a.Ingest, a.UI, a.API, a.Metrics, a.Probes, a.Silences, a.Audit, a.Reload} {
		if p == nil {
			continue
		}
		oidc = oidc || p.Type == "oidc"
		if p.Roles != nil && (p.Type == "none" || len(p.Roles) == 0) {
			return errors.New("policy roles require a provider and a non-empty list")
		}
		for _, name := range p.Roles {
			if !known[name] {
				return errors.New("unknown policy role")
			}
		}
	}
	if !oidc && c.OIDC == nil {
		return nil
	}
	if c.OIDC == nil || a.UI == nil || a.UI.Type != "oidc" || a.API == nil || a.API.Type != "oidc" {
		return errors.New("OIDC requires oidc settings and explicit oidc policies for auth.ui and auth.api")
	}
	for _, p := range []*Policy{a.Silences, a.Audit} {
		if p != nil && p.Type != "oidc" && p.Type != "none" {
			return errors.New("OIDC console requires oidc or explicit none on administrative policies")
		}
	}
	o := c.OIDC
	if o.SessionTTL == 0 {
		o.SessionTTL = time.Hour
	}
	if o.ClientID == "" || o.ClientSecretFile == "" || o.SessionTTL < time.Minute || o.SessionTTL > 24*time.Hour {
		return errors.New("oidc requires client_id, client_secret_file and session_ttl between 1m and 24h")
	}
	for _, raw := range []string{o.Issuer, o.RedirectURL} {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
			return errors.New("oidc requires HTTPS URLs without credentials, query or fragment")
		}
	}
	redirect, _ := url.Parse(o.RedirectURL)
	if redirect.EscapedPath() != c.Server.RoutePrefix+"/auth/callback" {
		return errors.New("oidc.redirect_url requires /auth/callback under server.route_prefix")
	}
	return nil
}
