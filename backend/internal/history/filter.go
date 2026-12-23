package history

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lykart/alertforge/internal/storage"
)

var sourceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

func ValidSource(s string) bool { return sourceName.MatchString(s) }

func Filter(from, to, source string, labels []string) (storage.Filter, error) {
	f := storage.Filter{SourceID: source}
	if source != "" && !ValidSource(source) {
		return f, errors.New("invalid source")
	}
	for _, bound := range []struct {
		value string
		dst   *time.Time
	}{{from, &f.From}, {to, &f.To}} {
		if bound.value == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, bound.value)
		if err != nil || !time.Unix(0, t.UnixNano()).Equal(t) {
			return f, errors.New("expected RFC3339 timestamps in the supported range")
		}
		*bound.dst = t.UTC()
	}
	if !f.From.IsZero() && !f.To.IsZero() && !f.From.Before(f.To) {
		return f, errors.New("from must precede to")
	}
	if len(labels) > 16 {
		return f, errors.New("at most 16 labels are allowed")
	}
	f.Labels = make(map[string]string, len(labels))
	for _, s := range labels {
		k, v, ok := strings.Cut(s, "=")
		if _, duplicate := f.Labels[k]; duplicate || !ok || k == "" || len(k) > 256 || len(v) > 16<<10 || !utf8.ValidString(s) {
			return f, errors.New("expected distinct key=value labels")
		}
		f.Labels[k] = v
	}
	return f, nil
}
