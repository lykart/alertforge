package prometheusapi

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage"
)

const minimal = `{"labels":{"job":"api"}}`

func TestDecodeMixed(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 0, 0, 123456789, time.UTC)
	data := `[
		{"labels":{"job":"api"},"annotations":{"summary":"\ud83d\ude80","note":"\\ud800"},
		 "startsAt":"2026-01-02T04:00:00.123456788+01:00","endsAt":"2026-01-02T03:00:00.123456790Z",
		 "generatorURL":"https://example.org/graph"},
		{"labels":{"job":"api"},"endsAt":"2026-01-02T05:00:00.123456789+02:00"},
		{"labels":{"job":"api"},"startsAt":"0001-01-01T00:00:00Z","endsAt":"0001-01-01T00:00:00Z"},
		{"labels":{"job":"api"},"endsAt":"2026-01-02T03:00:00.123456788Z"},
		{"labels":{"job":"api"}}
	]`
	got, err := Decode([]byte(data), "test", now.In(time.FixedZone("test", 3600)))
	if err != nil {
		t.Fatal(err)
	}
	want := []alert.Observation{
		{Status: alert.Firing, StartsAt: now.Add(-1), ValidUntil: now.Add(1),
			Annotations: map[string]string{"summary": "🚀", "note": `\ud800`}},
		{Status: alert.Resolved, EndsAt: now},
		{Status: alert.Firing},
		{Status: alert.Resolved, EndsAt: now.Add(-1)},
		{Status: alert.Firing},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d alerts", len(got))
	}
	for i, o := range want {
		o.ObservedAt = now
		in := storage.Input{SourceID: "test", Labels: map[string]string{"job": "api"}, Observation: o}
		if !reflect.DeepEqual(got[i], in) {
			t.Errorf("alert %d: got %+v, want %+v", i, got[i], in)
		}
	}
}

func TestDecodeRejectsInvalidBatch(t *testing.T) {
	for _, data := range []string{
		``, `[]`, `null`, `{"version":"4","alerts":[` + minimal + `]}`,
		`[` + minimal + `] []`, `[` + minimal + `,null]`, `[` + minimal + `,]`, `[` + minimal,
		`[{}]`, `[{"labels":{}}]`, `[{"labels":[]}]`, `[{"labels":{"":"v"}}]`,
		`[{"labels":{"a":1}}]`, `[{"labels":{"a":null}}]`, `[{"labels":{"a":false}}]`,
		`[{"labels":{"a":"v"},"annotations":{"x":[]}}]`, `[{"labels":{"a":"v"},"annotations":null}]`,
		`[{"labels":{"a":"v"},"generatorURL":{}}]`, `[{"labels":{"a":"v"},"endsAt":null}]`,
		`[{"labels":{"a":"v"},"labels":{"b":"v"}}]`, `[{"labels":{"a":"v","\u0061":"w"}}]`,
		`[{"labels":{"a":"v"},"annotations":{"k":"","k":""}}]`,
		`[{"labels":{"a":"\ud800"}}]`, `[{"labels":{"\udfff":"x"}}]`, strings.Replace(`[`+minimal+`]`, "api", "\xff", 1),
		`[{"labels":{"a":"v"},"startsAt":"yesterday"}]`,
		`[{"labels":{"a":"v"},"startsAt":"1970-01-01T00:00:00.000000001Z"}]`,
		`[{"labels":{"a":"v"},"startsAt":"1970-01-01T00:00:00Z","endsAt":"1969-12-31T23:59:59Z"}]`,
		`[{"labels":{"a":"v"},"startsAt":"1677-09-21T00:12:43.145224191Z"}]`,
		`[{"labels":{"a":"v"},"endsAt":"2262-04-11T23:47:16.854775808Z"}]`,
	} {
		if got, err := Decode([]byte(data), "test", time.Unix(0, 0)); err == nil || got != nil || errors.Is(err, ErrTooLarge) {
			t.Errorf("%q: got %v, %v", data, got, err)
		}
	}
}

func TestDecodeLeaseRange(t *testing.T) {
	last := time.Unix(0, math.MaxInt64)
	cutoff := last.Add(-alert.DefaultResolveTimeout)
	for _, tc := range []struct {
		now   time.Time
		end   string
		valid bool
	}{
		{cutoff, "", true},
		{cutoff.Add(1), "", false},
		{last.Add(-1), `,"endsAt":"2262-04-11T23:47:16.854775807Z"`, true},
		{last, `,"endsAt":"2262-04-11T23:47:16.854775807Z"`, true},
		{last.Add(1), `,"endsAt":"1970-01-01T00:00:00Z"`, false},
		{time.Time{}, "", false},
	} {
		_, err := Decode([]byte(`[{"labels":{"x":""}`+tc.end+`}]`), "test", tc.now)
		if (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestDecodeLimits(t *testing.T) {
	var entries []string
	for i := 0; i < maxEntries; i++ {
		entries = append(entries, fmt.Sprintf(`"k%d":""`, i))
	}
	full := strings.Join(entries, ",")
	key := strings.Repeat("x", maxKeyBytes)
	value := strings.Repeat("é", maxValueBytes/2)
	for _, tc := range []struct{ valid, large string }{
		{strings.Repeat(minimal+",", 999) + minimal, strings.Repeat(minimal+",", 1000) + minimal},
		{`{"labels":{` + full + `}}`, `{"labels":{` + full + `,"extra":""}}`},
		{`{"labels":{"` + key + `":""}}`, `{"labels":{"` + key + `x":""}}`},
		{`{"labels":{"x":""},"annotations":{"a":"` + value + `"}}`, `{"labels":{"x":""},"annotations":{"a":"` + value + `x"}}`},
	} {
		if _, err := Decode([]byte("["+tc.valid+"]"), "test", time.Unix(0, 0)); err != nil {
			t.Fatal(err)
		}
		if got, err := Decode([]byte("["+tc.large+"]"), "test", time.Unix(0, 0)); got != nil || !errors.Is(err, ErrTooLarge) {
			t.Fatalf("got %d alerts, %v", len(got), err)
		}
	}
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte("[" + minimal + "]"))
	f.Add([]byte(`[{"labels":{"a":"\ud800"}}]`))
	f.Add([]byte(`[{"labels":{"x":""},"endsAt":"1970-01-01T00:00:00Z"}]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		now := time.Unix(0, 0).UTC()
		batch, err := Decode(data, "test", now)
		if err != nil {
			if batch != nil {
				t.Fatal("partial batch")
			}
			return
		}
		if !utf8.Valid(data) || len(batch) == 0 || len(batch) > maxAlerts {
			t.Fatal("invalid batch")
		}
		for _, in := range batch {
			o := in.Observation
			o.Fingerprint, err = alert.NewFingerprint(in.SourceID, in.Labels)
			if err != nil {
				t.Fatal(err)
			}
			if o.StartsAt.IsZero() {
				o.StartsAt = now
				if o.Status == alert.Resolved {
					o.StartsAt = o.EndsAt
				}
			}
			if _, err := alert.Apply(nil, o, alert.DefaultResolveTimeout); err != nil {
				t.Fatal(err)
			}
		}
	})
}
