package event

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestDecode(t *testing.T) {
	at := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	const fields = `"id":"x","type":"a","occurredAt":"2026-03-01T03:00:00+03:00"`
	const body = `{"events":[{` + fields + `},{` + fields + `,"weight":9}],"heartbeat":true}`
	b, err := Decode([]byte(body), at)
	if err != nil || !b.Heartbeat || len(b.Events) != 2 || b.Events[0].Weight != 1 ||
		b.Events[1].Weight != 9 || b.Events[0].OccurredAt != at {
		t.Fatalf("decoded %+v: %v", b, err)
	}
	const beat = `{"heartbeat":true}`
	padded := beat + strings.Repeat(" ", (2<<20)-len(beat))
	if b, err := Decode([]byte(padded), at); err != nil || !b.Heartbeat || len(b.Events) != 0 {
		t.Fatalf("heartbeat: %+v, %v", b, err)
	}
	for _, s := range []string{
		`null`, `{}`, `{"events":[]}`, `{"heartbeat":false}`, `{"heartbeat":1}`,
		`{"heartbeat":true,"events":null}`, `{"heartbeat":true,"source":"x"}`,
		`{"heartbeat":true,"heartbeat":true}`, `{"Heartbeat":true}`, beat + beat, padded + " ",
	} {
		if _, err := Decode([]byte(s), at); err == nil {
			t.Errorf("accepted %.80s", s)
		}
	}
	for _, extra := range []string{
		`"source":"x"`, `"ID":"x"`, `"id":"x"`, `"weight":0`, `"weight":null`,
		`"weight":"1"`, `"weight":1.5`, `"distinctKey":null`, `"labels":null`,
		`"labels":{"a":null}`, `"labels":{"a":"x","\u0061":"y"}`, `"labels":{"source":"x"}`,
		`"labels":{"k":1}`, `"distinctKey":"` + "\xff" + `"`,
	} {
		if _, err := Decode([]byte(`{"events":[{`+fields+`,`+extra+`}]} `), at); err == nil {
			t.Errorf("accepted %q", extra)
		}
	}
}

func TestValidateBounds(t *testing.T) {
	at := time.Date(2026, 1, 1, 1, 0, 0, 0, time.FixedZone("east", 3*3600))
	first := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	key := strings.Repeat("é", 128)
	i := Input{ID: key, Type: "9" + strings.Repeat("a_.-Z01", 9), OccurredAt: first,
		Weight: 1_000_000_000, DistinctKey: key, Labels: map[string]string{}}
	for n := range 32 {
		i.Labels[fmt.Sprint(n)] = "ok"
	}
	b := Batch{Events: make([]Input, 1000)}
	for n := range b.Events {
		b.Events[n] = i
	}
	if err := Validate(b, at); err != nil {
		t.Fatal(err)
	}
	b.Events = append(b.Events, i)
	if Validate(b, at) == nil {
		t.Fatal("accepted 1001 events")
	}
	for name, change := range map[string]func(*Input){
		"missing ID":    func(v *Input) { v.ID = "" },
		"long ID":       func(v *Input) { v.ID += "x" },
		"invalid UTF-8": func(v *Input) { v.ID = "\xff" },
		"long key":      func(v *Input) { v.DistinctKey += "x" },
		"invalid type":  func(v *Input) { v.Type = "-bad" },
		"zero weight":   func(v *Input) { v.Weight = 0 },
		"large weight":  func(v *Input) { v.Weight++ },
		"too old":       func(v *Input) { v.OccurredAt = first.Add(-1) },
		"future":        func(v *Input) { v.OccurredAt = at.Add(1) },
		"source":        func(v *Input) { v.Labels = map[string]string{"source": "other"} },
		"invalid label": func(v *Input) { v.Labels = map[string]string{"k": "\x00"} },
	} {
		v := i
		change(&v)
		if Validate(Batch{Events: []Input{i, v}}, at) == nil {
			t.Errorf("accepted %s", name)
		}
	}
	i.Labels["extra"] = ""
	if Validate(Batch{Events: []Input{i}}, at) == nil {
		t.Fatal("accepted 33 labels")
	}
	for _, s := range []string{"", "_a", "a/b", "é", "a\n", i.Type + "x"} {
		if ValidType(s) {
			t.Errorf("accepted type %q", s)
		}
	}
}

func TestDigest(t *testing.T) {
	i := Input{ID: "1", Type: "test", OccurredAt: time.Unix(1, 2).UTC(), Weight: 1}
	d := Digest(i)
	i.OccurredAt = i.OccurredAt.In(time.FixedZone("west", -3600))
	i.Labels = map[string]string{}
	if len(d) != 64 || Digest(i) != d {
		t.Fatal("non-canonical digest")
	}
	i.Labels = map[string]string{"b": "2", "a": "1"}
	labeled := Digest(i)
	i.Labels = map[string]string{"a": "1", "b": "2"}
	if labeled == d || Digest(i) != labeled {
		t.Fatal("labels must affect digest independently of order")
	}
	i.Weight++
	if Digest(i) == labeled {
		t.Fatal("weight omitted from digest")
	}
}
