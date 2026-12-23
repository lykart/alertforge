package alert

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"slices"
)

// Fingerprint identifies an alert by its source and labels.
type Fingerprint [32]byte

// NewFingerprint hashes a version byte (1), the source ID, the label count,
// then each label key and value in lexicographic key order. All strings have
// a byte-length prefix; lengths and the label count are big-endian uint64s.
func NewFingerprint(sourceID string, labels map[string]string) (Fingerprint, error) {
	if sourceID == "" {
		return Fingerprint{}, errors.New("source ID must not be empty")
	}
	if len(labels) == 0 {
		return Fingerprint{}, errors.New("labels must not be empty")
	}

	size := 1 + 8 + len(sourceID) + 8
	keys := make([]string, 0, len(labels))
	for key, value := range labels {
		if key == "" {
			return Fingerprint{}, errors.New("label name must not be empty")
		}
		keys = append(keys, key)
		size += 16 + len(key) + len(value)
	}
	slices.Sort(keys)

	encoded := make([]byte, 1, size)
	encoded[0] = 1
	encoded = appendFingerprintString(encoded, sourceID)
	encoded = binary.BigEndian.AppendUint64(encoded, uint64(len(keys)))
	for _, key := range keys {
		encoded = appendFingerprintString(encoded, key)
		encoded = appendFingerprintString(encoded, labels[key])
	}
	return sha256.Sum256(encoded), nil
}

func appendFingerprintString(dst []byte, value string) []byte {
	dst = binary.BigEndian.AppendUint64(dst, uint64(len(value)))
	return append(dst, value...)
}
