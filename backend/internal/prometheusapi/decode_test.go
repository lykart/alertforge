package prometheusapi

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/storage"
)

const minimal = `{"labels":{"job":"api"}}`

func TestAlertmanagerPeriods(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	data := []byte(`[
		{"labels":{"job":"short"},"startsAt":"2026-01-01T00:02:01Z"},
		{"labels":{"job":"boundary"},"startsAt":"2026-01-01T00:02:00Z"},
		{"labels":{"job":"end"},"endsAt":"2026-01-01T00:01:00Z"},
		{"labels":{"job":"past"},"endsAt":"2025-12-31T23:59:59Z"},
		{"labels":{"job":"future"},"startsAt":"2026-01-01T00:03:00Z","endsAt":"2026-01-01T00:04:00Z"},
		{"labels":{"job":"implicit"}},
		{"labels":{"job":"bad"},"startsAt":"2026-01-01T00:01:00Z","endsAt":"2026-01-01T00:00:59Z"}
	]`)
	batch, err := DecodeAlertmanagerWithTimeout(data, "test", now, 2*time.Minute)
	if _, ok := errors.AsType[*ValidationError](err); !ok || err.Error() != errPeriod.Error()+"\n"+errPeriod.Error() {
		t.Fatalf("unexpected validation: %v", err)
	}
	if len(batch) != 5 || !batch[0].Observation.ValidUntil.Equal(now.Add(2*time.Minute)) ||
		!batch[1].Observation.ValidUntil.Equal(now.Add(time.Minute)) ||
		!batch[2].Observation.EndsAt.Equal(now.Add(-time.Second)) || batch[2].Observation.Status != alert.Resolved {
		t.Fatalf("wrong periods: %+v", batch)
	}
	reported := []time.Time{now.Add(2 * time.Minute), now.Add(time.Minute), {}, now.Add(3 * time.Minute), {}}
	for i, in := range batch {
		if !in.Observation.ReportedStart.Equal(reported[i]) {
			t.Errorf("alert %d: reported start %v, want %v", i, in.Observation.ReportedStart, reported[i])
		}
		if !in.InferStart || !in.Observation.StartsAt.IsZero() || !in.Observation.ObservedAt.Equal(now) {
			t.Fatalf("expected writer inference: %+v", in)
		}
	}
}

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
			GeneratorURL: "https://example.org/graph",
			Annotations:  map[string]string{"summary": "🚀", "note": `\ud800`}},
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

func TestGeneratorURLActiveState(t *testing.T) {
	ctx := t.Context()
	s, err := storage.Open(ctx, storage.Config{SQLitePath: filepath.Join(t.TempDir(), "alerts.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	now := time.Unix(100, 0)
	fp, err := alert.NewFingerprint("test", map[string]string{"job": "api"})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, link := range []string{
		"https://example.org/graph?g0.expr=up%7Bjob%3D%22api%22%7D+%3D%3D+0&g0.tab=1",
		"http://example.org:8880/vmalert/alert?group_id=1&alert_id=2#details",
		"",
	} {
		data := fmt.Sprintf(`[{"labels":{"job":"api"},"generatorURL":%q}]`, link)
		batch, err := Decode([]byte(data), "test", now)
		if err != nil {
			t.Fatal(err)
		}
		batch[0].InferStart = true
		if err := s.Apply(ctx, batch); err != nil {
			t.Fatal(err)
		}
		r, err := s.Latest(ctx, fp)
		if err != nil || r.Occurrence.GeneratorURL != link {
			t.Fatalf("unexpected active link: %v", err)
		}
		id = r.ID
	}
	entries, err := s.Timeline(ctx, id, 0, 10)
	if err != nil || len(entries) != 1 || entries[0].Record.Occurrence.GeneratorURL != "" {
		t.Fatalf("unexpected generator metadata in history or extra changes: %v", err)
	}
}

func TestDecodeDropsUnsafeGeneratorURL(t *testing.T) {
	for i, link := range []string{
		"/graph", "javascript:void(0)", "http://:9090", "https://example.org/%zz",
		"https://user@example.org/", "https://user:placeholder@example.org/",
		"https://example.org/?access_%74oken=placeholder", "https://example.org/#apiKey=placeholder",
		"https://example.org/?X-Amz-Signature=placeholder",
	} {
		data := fmt.Sprintf(`[{"labels":{"job":"api"},"generatorURL":%q}]`, link)
		batch, err := Decode([]byte(data), "test", time.Unix(100, 0))
		if err != nil || len(batch) != 1 || batch[0].Observation.GeneratorURL != "" {
			t.Errorf("case %d: expected an alert without a generator link", i)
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

func TestAlertmanagerBatchLimits(t *testing.T) {
	for _, data := range []string{
		"[" + strings.Repeat(minimal+",", storage.MaxIngestBatch) + minimal + "]",
		"[]" + strings.Repeat(" ", MaxAlertmanagerBytes-1),
	} {
		if got, err := DecodeAlertmanagerWithTimeout([]byte(data), "test", time.Unix(0, 0), alert.DefaultResolveTimeout); got != nil || !errors.Is(err, ErrTooLarge) {
			t.Fatalf("compatible: got %d alerts, %v", len(got), err)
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
