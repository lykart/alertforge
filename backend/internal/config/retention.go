package config

import "errors"

type Retention struct {
	OccurrenceDays          int      `yaml:"occurrence_days"`
	JournalDays             int      `yaml:"journal_days"`
	RedactAnnotations       []string `yaml:"redact_annotations"`
	AnnotationSamplePercent *int     `yaml:"annotation_sample_percent"`
}

func (r Retention) validate() error {
	if r.OccurrenceDays < 1 || r.OccurrenceDays > 3650 {
		return errors.New("retention.occurrence_days must be between 1 and 3650")
	}
	if r.JournalDays < 1 || r.JournalDays > 3650 {
		return errors.New("retention.journal_days must be between 1 and 3650")
	}
	if r.JournalDays > r.OccurrenceDays {
		return errors.New("retention.journal_days must not exceed retention.occurrence_days")
	}
	if r.AnnotationSamplePercent != nil && (*r.AnnotationSamplePercent < 0 || *r.AnnotationSamplePercent > 100) {
		return errors.New("retention.annotation_sample_percent must be between 0 and 100")
	}
	seen := make(map[string]struct{}, len(r.RedactAnnotations))
	for _, key := range r.RedactAnnotations {
		if _, ok := seen[key]; ok {
			return errors.New("retention.redact_annotations must not contain duplicate keys")
		}
		seen[key] = struct{}{}
	}
	return nil
}
