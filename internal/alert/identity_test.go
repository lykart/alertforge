package alert

import (
	"encoding/hex"
	"maps"
	"testing"
)

func TestNewFingerprintGolden(t *testing.T) {
	const want = "6b69e7a1f222ff7afe21fe40d6a1102b1b66f30892e369497bc5cf5eec1ded78"
	labels := map[string]string{"team": "", "instance": "db:9090", "alertname": "DiskFull"}
	before := maps.Clone(labels)

	got := requireFingerprint(t, "prometheus/eu-1", labels)
	if encoded := hex.EncodeToString(got[:]); encoded != want {
		t.Fatalf("fingerprint = %s, want %s", encoded, want)
	}
	if !maps.Equal(labels, before) {
		t.Fatalf("labels changed: got %v, want %v", labels, before)
	}
}

func TestNewFingerprintRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name     string
		sourceID string
		labels   map[string]string
	}{
		{"empty source", "", map[string]string{"key": "value"}},
		{"nil labels", "source", nil},
		{"empty labels", "source", map[string]string{}},
		{"empty label name", "source", map[string]string{"key": "value", "": "value"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewFingerprint(tt.sourceID, tt.labels); err == nil {
				t.Fatal("expected invalid input to be rejected")
			}
		})
	}
}

func TestNewFingerprintIdentity(t *testing.T) {
	base := requireFingerprint(t, "ab", map[string]string{"cd": "ef"})
	tests := []struct {
		name     string
		sourceID string
		labels   map[string]string
	}{
		{"different source", "source", map[string]string{"cd": "ef"}},
		{"different label name", "ab", map[string]string{"key": "ef"}},
		{"different label value", "ab", map[string]string{"cd": "value"}},
		{"extra empty label", "ab", map[string]string{"cd": "ef", "key": ""}},
		{"source and key boundary", "a", map[string]string{"bcd": "ef"}},
		{"key and value boundary", "ab", map[string]string{"cde": "f"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := requireFingerprint(t, tt.sourceID, tt.labels); got == base {
				t.Fatalf("distinct identities have the same fingerprint: %x", got)
			}
		})
	}
}

func FuzzNewFingerprint(f *testing.F) {
	f.Add("prometheus", "instance", "db:9090", "team", "")
	f.Add("源\x00", "\xff", "\x00", "é", "值")
	f.Add("", "", "", "", "")
	f.Fuzz(func(t *testing.T, sourceID, key, value, otherKey, otherValue string) {
		const fixedKey = "fixed"
		labels := map[string]string{fixedKey: "", key: value, otherKey: otherValue}
		before := maps.Clone(labels)
		got, err := NewFingerprint(sourceID, labels)
		if !maps.Equal(labels, before) {
			t.Fatalf("labels changed: got %v, want %v", labels, before)
		}
		if sourceID == "" || key == "" || otherKey == "" {
			if err == nil {
				t.Fatal("expected invalid input to be rejected")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}

		reordered := make(map[string]string, len(labels))
		reordered[otherKey] = labels[otherKey]
		reordered[key] = labels[key]
		reordered[fixedKey] = labels[fixedKey]
		if want := requireFingerprint(t, sourceID, reordered); got != want {
			t.Fatalf("fingerprint changed with insertion order: %x != %x", got, want)
		}
	})
}

func BenchmarkNewFingerprint(b *testing.B) {
	labels := map[string]string{
		"alertname": "DiskFull",
		"cluster":   "eu-1",
		"instance":  "db:9090",
		"job":       "database",
		"severity":  "warning",
		"team":      "platform",
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := NewFingerprint("prometheus/eu-1", labels); err != nil {
			b.Fatal(err)
		}
	}
}

func requireFingerprint(t *testing.T, sourceID string, labels map[string]string) Fingerprint {
	t.Helper()
	got, err := NewFingerprint(sourceID, labels)
	if err != nil {
		t.Fatal(err)
	}
	return got
}
