package storage

import (
	"maps"
	"testing"

	"github.com/lykart/alertforge/internal/alert"
)

func TestAnnotationPolicyRedaction(t *testing.T) {
	policy := AnnotationPolicy{Redact: []string{"detail", "missing"}}
	fp := alert.Fingerprint{1}
	annotations := map[string]string{"summary": "example", "detail": "redacted"}
	got := policy.Filter(fp, annotations)
	if !maps.Equal(got, map[string]string{"summary": "example"}) {
		t.Fatalf("filtered annotations: %v", got)
	}
	got["summary"] = "changed"
	if !maps.Equal(annotations, map[string]string{"summary": "example", "detail": "redacted"}) {
		t.Fatalf("input annotations changed: %v", annotations)
	}
	if got := policy.Filter(fp, nil); got != nil {
		t.Fatalf("nil annotations produced %v", got)
	}
}

func TestAnnotationPolicySampling(t *testing.T) {
	annotations := map[string]string{"summary": "example"}
	for _, percent := range []int{0, 25, 100} {
		policy := AnnotationPolicy{SamplePercent: &percent}
		kept := 0
		for i := range 100 {
			fp := alert.Fingerprint{7: byte(i), 31: 1}
			got := policy.Filter(fp, annotations)
			if got != nil {
				kept++
			}
			updated := map[string]string{"summary": "updated"}
			again := policy.Filter(fp, updated)
			if (got == nil && again != nil) || (got != nil && (!maps.Equal(got, annotations) || !maps.Equal(again, updated))) {
				t.Fatalf("sample decision or annotations changed for fingerprint %x at %d%%: %v, %v", fp, percent, got, again)
			}
		}
		if kept != percent {
			t.Fatalf("kept %d of 100 fingerprints at %d%%", kept, percent)
		}
	}
}
