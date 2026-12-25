package config

import (
	"fmt"
	"strings"
	"unicode"
)

type Auth struct {
	Default  *Policy `yaml:"default"`
	Ingest   *Policy `yaml:"ingest"`
	API      *Policy `yaml:"api"`
	Silences *Policy `yaml:"silences"`
	Audit    *Policy `yaml:"audit"`
	Reload   *Policy `yaml:"reload"`
	UI       *Policy `yaml:"ui"`
	Metrics  *Policy `yaml:"metrics"`
	Probes   *Policy `yaml:"probes"`
}

type Policy struct {
	Type      string   `yaml:"type"`
	UsersFile string   `yaml:"users_file"`
	Sources   []Source `yaml:"sources"`
	SourceID  string   `yaml:"source_id"`
	Roles     []string `yaml:"roles"`
}

func (a *Auth) validate() error {
	for _, entry := range []struct {
		field  string
		policy *Policy
	}{
		{"auth.default", a.Default},
		{"auth.ingest", a.Ingest},
		{"auth.api", a.API},
		{"auth.silences", a.Silences},
		{"auth.audit", a.Audit},
		{"auth.reload", a.Reload},
		{"auth.ui", a.UI},
		{"auth.metrics", a.Metrics},
		{"auth.probes", a.Probes},
	} {
		if entry.policy != nil {
			if err := entry.policy.validate(entry.field); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Policy) validate(field string) error {
	if p.UsersFile != "" && p.Type != "basic" {
		return fmt.Errorf("%s.users_file requires type basic", field)
	}
	if p.Sources != nil && p.Type != "bearer" {
		return fmt.Errorf("%s.sources requires type bearer", field)
	}
	if p.SourceID != "" && (field != "auth.ingest" || p.Type != "none") {
		return fmt.Errorf("%s.source_id is only allowed with type none in auth.ingest", field)
	}

	switch p.Type {
	case "oidc":
		if field != "auth.ui" && field != "auth.api" && field != "auth.silences" && field != "auth.audit" {
			return fmt.Errorf("%s cannot use browser sessions", field)
		}
		if len(p.Roles) == 0 {
			return fmt.Errorf("%s requires explicit roles", field)
		}
	case "none":
		if field == "auth.ingest" {
			if p.SourceID == "" {
				p.SourceID = "anonymous"
			}
			if !sourceIDPattern.MatchString(p.SourceID) {
				return fmt.Errorf("%s.source_id must match %s", field, sourceIDPattern)
			}
		}
	case "basic":
		if strings.TrimSpace(p.UsersFile) == "" || strings.ContainsFunc(p.UsersFile, unicode.IsControl) {
			return fmt.Errorf("%s.users_file must be a non-empty path without control characters", field)
		}
	case "bearer":
		if field == "auth.ui" {
			return fmt.Errorf("auth.ui requires basic or none; configure bearer credentials on auth.api")
		}
		if len(p.Sources) == 0 {
			return fmt.Errorf("%s.sources must contain at least one entry", field)
		}
		return validateSources(p.Sources, field+".sources")
	default:
		return fmt.Errorf("%s.type must be none, basic, bearer or oidc", field)
	}
	return nil
}
