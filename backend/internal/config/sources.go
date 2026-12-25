package config

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

const maxSources = 128

var sourceIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

type Source struct {
	ID        string `yaml:"id"`
	TokenFile string `yaml:"token_file"`
}

// ValidateSources checks source settings without accessing the filesystem.
func ValidateSources(sources []Source) error {
	return validateSources(sources, "sources")
}

func validateSources(sources []Source, field string) error {
	if len(sources) > maxSources {
		return fmt.Errorf("%s must contain at most %d entries", field, maxSources)
	}
	ids := make(map[string]struct{}, len(sources))
	paths := make(map[string]struct{}, len(sources))
	for i, source := range sources {
		if !sourceIDPattern.MatchString(source.ID) {
			return fmt.Errorf("%s[%d].id must match %s", field, i, sourceIDPattern)
		}
		if strings.TrimSpace(source.TokenFile) == "" || strings.ContainsFunc(source.TokenFile, unicode.IsControl) {
			return fmt.Errorf("%s[%d].token_file must be a non-empty path without control characters", field, i)
		}
		if _, exists := ids[source.ID]; exists {
			return fmt.Errorf("%s[%d].id must be unique", field, i)
		}
		path := filepath.Clean(source.TokenFile)
		if _, exists := paths[path]; exists {
			return fmt.Errorf("%s[%d].token_file must be unique", field, i)
		}
		ids[source.ID] = struct{}{}
		paths[path] = struct{}{}
	}
	return nil
}
