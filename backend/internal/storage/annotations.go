package storage

import (
	"encoding/binary"
	"maps"

	"github.com/lykart/alertforge/internal/alert"
)

type AnnotationPolicy struct {
	Redact        []string
	SamplePercent *int
}

func (p AnnotationPolicy) Filter(fp alert.Fingerprint, annotations map[string]string) map[string]string {
	if p.SamplePercent != nil {
		// Fingerprints are already uniformly distributed hashes.
		bucket := int(binary.BigEndian.Uint64(fp[:8]) % 100)
		if bucket >= *p.SamplePercent {
			return nil
		}
	}
	filtered := maps.Clone(annotations)
	for _, key := range p.Redact {
		delete(filtered, key)
	}
	return filtered
}
