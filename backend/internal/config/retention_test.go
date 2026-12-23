package config

import (
	"slices"
	"testing"
)

func TestRetentionConfiguration(t *testing.T) {
	const base = "apiVersion: alertforge.io/v1alpha1\nkind: Configuration\nserver:\n  listen: ':9093'\n"
	for _, tt := range []struct {
		name       string
		yaml       string
		occurrence int
		journal    int
		sample     int
		redact     []string
	}{
		{name: "omitted", occurrence: 90, journal: 30, sample: 100},
		{name: "empty", yaml: "retention: {}\n", occurrence: 90, journal: 30, sample: 100},
		{name: "partial", yaml: "retention: {journal_days: 1}\n", occurrence: 90, journal: 1, sample: 100},
		{
			name:       "minimum",
			yaml:       "retention: {occurrence_days: 1, journal_days: 1, annotation_sample_percent: 0, redact_annotations: [summary, detail]}\n",
			occurrence: 1, journal: 1, sample: 0, redact: []string{"summary", "detail"},
		},
		{
			name:       "maximum",
			yaml:       "retention: {occurrence_days: 3650, journal_days: 3650, annotation_sample_percent: 100}\n",
			occurrence: 3650, journal: 3650, sample: 100,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := parse([]byte(base + tt.yaml))
			if err != nil {
				t.Fatal(err)
			}
			got := cfg.Retention
			if got.OccurrenceDays != tt.occurrence || got.JournalDays != tt.journal ||
				got.AnnotationSamplePercent == nil || *got.AnnotationSamplePercent != tt.sample ||
				!slices.Equal(got.RedactAnnotations, tt.redact) {
				t.Fatalf("unexpected retention configuration: %+v", got)
			}
		})
	}

	for name, input := range map[string]string{
		"unknown":          "{occurrences: 90}",
		"null section":     "null",
		"null occurrence":  "{occurrence_days: null}",
		"null journal":     "{journal_days: null}",
		"null percent":     "{annotation_sample_percent: null}",
		"null redact":      "{redact_annotations: null}",
		"null redact key":  "{redact_annotations: [null]}",
		"non-string key":   "{redact_annotations: [123]}",
		"duplicate key":    "{redact_annotations: [summary, 'summary']}",
		"duplicate field":  "{journal_days: 30, journal_days: 31}",
		"zero occurrence":  "{occurrence_days: 0}",
		"large occurrence": "{occurrence_days: 3651}",
		"zero journal":     "{journal_days: 0}",
		"large journal":    "{occurrence_days: 3650, journal_days: 3651}",
		"journal order":    "{occurrence_days: 90, journal_days: 91}",
		"negative percent": "{annotation_sample_percent: -1}",
		"large percent":    "{annotation_sample_percent: 101}",
		"fractional days":  "{journal_days: 10.5}",
		"quoted percent":   "{annotation_sample_percent: '50'}",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parse([]byte(base + "retention: " + input + "\n")); err == nil {
				t.Fatal("invalid retention configuration accepted")
			}
		})
	}
}
