package suppression

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type Matcher struct {
	Name  string `json:"name" yaml:"name"`
	Op    string `json:"op" yaml:"op"`
	Value string `json:"value" yaml:"value"`
}

type Silence struct {
	ID          string            `json:"id"`
	Revision    int64             `json:"revision"`
	Matchers    []Matcher         `json:"matchers"`
	StartsAt    time.Time         `json:"startsAt"`
	EndsAt      time.Time         `json:"endsAt"`
	Comment     string            `json:"comment"`
	CreatedBy   *string           `json:"createdBy,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	Actor       string            `json:"actor"`
	UpdatedAt   time.Time         `json:"updatedAt"`
	ExpiredAt   time.Time         `json:"expiredAt,omitzero"`
	Status      string            `json:"status"`
}

func (s Silence) State(at time.Time) string {
	if !at.Before(s.EndsAt) || !s.ExpiredAt.IsZero() && !at.Before(s.ExpiredAt) {
		return "expired"
	}
	if at.Before(s.StartsAt) {
		return "pending"
	}
	return "active"
}

type compiledMatcher struct {
	Matcher
	re *regexp.Regexp
}
type Matchers []compiledMatcher

var ErrMatcherBudget = errors.New("silence exceeds matcher work budget (256 units)")

func Compile(spec []Matcher) (Matchers, error) {
	return compileMatchers(spec, false)
}

func (s Silence) Compile() (Matchers, error) {
	return compileMatchers(s.Matchers, s.CreatedBy != nil)
}

func compileMatchers(spec []Matcher, v2 bool) (Matchers, error) {
	if !v2 && (len(spec) == 0 || len(spec) > 16) {
		return nil, errors.New("expected 1 to 16 matchers")
	}
	if v2 {
		if len(spec) == 0 {
			return nil, errors.New("expected at least one matcher")
		}
		// Bound repeated evaluation across active alerts before compiling any regex.
		work := 0
		for _, m := range spec {
			if m.Op == "=~" || m.Op == "!~" {
				work += 8
			} else {
				work++
			}
			if work > 256 {
				return nil, ErrMatcherBudget
			}
		}
	}
	out := make(Matchers, len(spec))
	for i, m := range spec {
		if strings.TrimSpace(m.Name) == "" || len(m.Name) > 256 || len(m.Value) > 512 || !utf8.ValidString(m.Name) || !utf8.ValidString(m.Value) || strings.ContainsAny(m.Name, "\x00\r\n") || strings.ContainsRune(m.Value, 0) {
			return nil, errors.New("invalid matcher name or value")
		}
		out[i].Matcher = m
		switch m.Op {
		case "=", "!=":
		case "=~", "!~":
			if v2 {
				if _, err := regexp.Compile(m.Value); err != nil {
					return nil, fmt.Errorf("invalid label matcher %d in set 0: invalid regular expression %q: %w", i, m.Value, err)
				}
			}
			re, err := regexp.Compile("^(?s:" + m.Value + ")$")
			if err != nil {
				return nil, errors.New("invalid matcher regular expression")
			}
			out[i].re = re
		default:
			return nil, errors.New("invalid matcher operator")
		}
	}
	return out, nil
}

func (ms Matchers) Matches(labels map[string]string) bool {
	for _, m := range ms {
		v := labels[m.Name]
		yes := v == m.Value
		if m.re != nil {
			yes = m.re.MatchString(v)
		}
		if yes == (m.Op == "!=" || m.Op == "!~") {
			return false
		}
	}
	return true
}

func Validate(s Silence) error {
	if s.StartsAt.IsZero() || !s.EndsAt.After(s.StartsAt) || !time.Unix(0, s.StartsAt.UnixNano()).Equal(s.StartsAt) || !time.Unix(0, s.EndsAt.UnixNano()).Equal(s.EndsAt) {
		return errors.New("invalid silence interval")
	}
	if (s.CreatedBy == nil && strings.TrimSpace(s.Comment) == "") || len(s.Comment) > 1024 || !utf8.ValidString(s.Comment) || strings.ContainsRune(s.Comment, 0) {
		return errors.New("invalid silence comment")
	}
	ms, err := s.Compile()
	if err != nil {
		return err
	}
	if ms.Matches(nil) {
		if s.CreatedBy != nil {
			// Alertmanager v2 counts negative matchers as non-empty.
			for _, m := range ms {
				if strings.HasPrefix(m.Op, "!") {
					return nil
				}
			}
			return errors.New("matcher set 0: at least one matcher must not match the empty string")
		}
		return errors.New("at least one matcher must reject an empty label")
	}
	return nil
}
