package prometheusapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage"
)

const (
	maxAlerts     = 1000
	maxEntries    = 128
	maxKeyBytes   = 256
	maxValueBytes = 16 << 10
)

var ErrTooLarge = errors.New("alert payload exceeds limits")
var errLabels = errors.New("at least one label pair required")
var errPeriod = errors.New("start time must be before end time")
var errFuture = errors.New("start time must not be in the future")

// Decode validates a complete POST /api/v2/alerts batch before storage.
func Decode(data []byte, sourceID string, observedAt time.Time) ([]storage.Input, error) {
	observedAt = observedAt.UTC()
	if err := validateInput(data, sourceID, observedAt); err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if err := expect(d, '['); err != nil {
		return nil, err
	}
	var batch []storage.Input
	for i := 0; d.More(); i++ {
		if i == maxAlerts {
			return nil, ErrTooLarge
		}
		in, err := readAlert(d, sourceID, observedAt)
		if err != nil {
			return nil, fmt.Errorf("alert %d: %w", i, err)
		}
		batch = append(batch, in)
	}
	if err := expect(d, ']'); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF || len(batch) == 0 {
		return nil, errors.New("expected a single nonempty array")
	}
	return batch, nil
}

func validateInput(data []byte, sourceID string, observedAt time.Time) error {
	if sourceID == "" || !utf8.ValidString(sourceID) || strings.ContainsRune(sourceID, 0) {
		return errors.New("invalid source ID")
	}
	if !fitsUnixNano(observedAt) {
		return errors.New("invalid observation time")
	}
	if !utf8.Valid(data) || !validSurrogates(data) {
		return errors.New("invalid Unicode")
	}
	return nil
}

func readAlert(d *json.Decoder, sourceID string, now time.Time) (storage.Input, error) {
	in := storage.Input{SourceID: sourceID}
	o := &in.Observation
	o.ObservedAt = now
	o.Status = alert.Firing
	var end time.Time
	if err := expect(d, '{'); err != nil {
		return storage.Input{}, err
	}
	seen := make(map[string]bool)
	for d.More() {
		key, err := readString(d, maxKeyBytes)
		if err != nil {
			return storage.Input{}, err
		}
		if seen[key] {
			return storage.Input{}, errors.New("duplicate alert field")
		}
		seen[key] = true
		switch key {
		case "labels":
			in.Labels, err = readMap(d)
		case "annotations":
			o.Annotations, err = readMap(d)
		case "startsAt":
			o.StartsAt, err = readTime(d)
		case "endsAt":
			end, err = readTime(d)
		case "generatorURL":
			o.GeneratorURL, err = readGeneratorURL(d)
		default:
			return storage.Input{}, errors.New("unknown alert field")
		}
		if err != nil {
			return storage.Input{}, fmt.Errorf("%s: %w", key, err)
		}
	}
	if err := expect(d, '}'); err != nil {
		return storage.Input{}, err
	}
	if len(in.Labels) == 0 {
		return storage.Input{}, errLabels
	}
	if !end.IsZero() && end.Before(o.StartsAt) {
		return storage.Input{}, errPeriod
	}
	if o.StartsAt.After(now) {
		return storage.Input{}, errFuture
	}
	switch {
	case end.IsZero():
		if !fitsUnixNano(now.Add(alert.DefaultResolveTimeout)) {
			return storage.Input{}, errors.New("default lease outside Unix nanosecond range")
		}
	case end.After(now):
		o.ValidUntil = end
	default:
		o.Status, o.EndsAt = alert.Resolved, end
	}
	return in, nil
}

func readGeneratorURL(d *json.Decoder) (string, error) {
	raw, err := readString(d, maxValueBytes)
	if err != nil || raw == "" {
		return "", err
	}
	return alert.GeneratorLink(raw), nil
}

func readMap(d *json.Decoder) (map[string]string, error) {
	if err := expect(d, '{'); err != nil {
		return nil, err
	}
	m := make(map[string]string)
	for d.More() {
		if len(m) == maxEntries {
			return nil, ErrTooLarge
		}
		key, err := readString(d, maxKeyBytes)
		if err != nil {
			return nil, err
		}
		if _, exists := m[key]; exists || key == "" {
			return nil, errors.New("empty or duplicate key")
		}
		value, err := readString(d, maxValueBytes)
		if err != nil {
			return nil, err
		}
		m[key] = value
	}
	return m, expect(d, '}')
}

func expect(d *json.Decoder, delim json.Delim) error {
	if token, err := d.Token(); err != nil || token != delim {
		return fmt.Errorf("expected %q", delim)
	}
	return nil
}

func readString(d *json.Decoder, limit int) (string, error) {
	token, err := d.Token()
	s, ok := token.(string)
	if err != nil || !ok {
		return "", errors.New("expected string")
	}
	if len(s) > limit {
		return "", ErrTooLarge
	}
	return s, nil
}

func readTime(d *json.Decoder) (time.Time, error) {
	s, err := readString(d, maxValueBytes)
	if err != nil {
		return time.Time{}, err
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || (!t.IsZero() && !fitsUnixNano(t)) {
		return time.Time{}, errors.New("expected RFC3339 timestamp within Unix nanosecond range")
	}
	return t.UTC(), nil
}

func fitsUnixNano(t time.Time) bool {
	return time.Unix(0, t.UnixNano()).Equal(t)
}

// encoding/json silently replaces unpaired UTF-16 escapes with U+FFFD.
func validSurrogates(data []byte) bool {
	for {
		i := bytes.IndexByte(data, '\\')
		if i < 0 || i+1 == len(data) {
			return true
		}
		data = data[i+1:]
		if data[0] != 'u' || len(data) < 5 {
			data = data[1:]
			continue
		}
		r, _ := strconv.ParseUint(string(data[1:5]), 16, 16)
		data = data[5:]
		if r < 0xd800 || r > 0xdfff {
			continue
		}
		if r > 0xdbff || len(data) < 6 || !bytes.HasPrefix(data, []byte(`\u`)) {
			return false
		}
		low, _ := strconv.ParseUint(string(data[2:6]), 16, 16)
		if low < 0xdc00 || low > 0xdfff {
			return false
		}
		data = data[6:]
	}
}
