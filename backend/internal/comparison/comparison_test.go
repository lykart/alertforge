package comparison

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/replay"
	"github.com/lykart/alertforge/internal/rules"
)

func compile(t *testing.T, match, receiver string) *rules.Set {
	t.Helper()
	set, err := rules.Compile(rules.Document{
		APIVersion: "alertforge.io/v1alpha1", Kind: "RuleSet",
		Rules: []rules.Rule{{Name: "route-1", Match: match, Receiver: receiver}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func fixture() replay.Result {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a := history.Alert{ID: "a", Fingerprint: "same", Status: alert.Firing}
	b := a
	b.ID = "b"
	resolved := a
	resolved.Status = alert.Resolved
	return replay.Result{
		FormatVersion: 1, From: from, To: from.Add(time.Hour), Warnings: []string{"history gap"},
		Initial: []history.Change{{Sequence: 1, ObservedAt: from.Add(-time.Hour), Alert: a}},
		Changes: []history.Change{
			{Sequence: 2, ObservedAt: from, Alert: b},
			{Sequence: 3, ObservedAt: from, Alert: resolved},
		},
	}
}

func TestSimulation(t *testing.T) {
	before := compile(t, `status == "firing"`, "old")
	after := compile(t, `status == "firing"`, "new")
	r, err := Compare(t.Context(), fixture(), before, after, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.ChangedRows != 2 || len(r.Rows) != 3 || len(r.Warnings) != 1 || r.Warnings[0] != "history gap" {
		t.Fatalf("%+v", r)
	}
	for i, row := range r.Rows {
		if row.Initial != (i == 0) || row.Sequence != int64(i+1) || len(row.Observed)+len(row.Baseline) != 0 || row.GroundTruth != "" {
			t.Fatalf("%+v", row)
		}
		s := row.Simulation
		if i < 2 && (!s.Changed || len(s.Removed) != 1 || s.Removed[0].Receiver != "old" || len(s.Added) != 1 || s.Added[0].Receiver != "new") {
			t.Fatalf("%+v", s)
		}
		if i == 2 && (s.Changed || len(s.Baseline)+len(s.Candidate) != 0) {
			t.Fatalf("%+v", s)
		}
	}
}

const sample = `{
  "formatVersion":1, "baselineVersion":"v0.35.1",
  "records":[{"occurrenceId":"a","sequence":3,"groundTruth":"incident",
    "baseline":[{"point":"am","receiver":"old","outcome":"suppressed","at":"2026-01-01T00:00:00Z","status":"resolved"}],
    "observed":[
      {"point":"sink","receiver":"new","outcome":"accepted","at":"2026-01-01T00:00:02Z","status":"firing"},
      {"point":"shadow","receiver":"new","outcome":"not_observed"},
      {"point":"mirror","receiver":"new","outcome":"incomplete"},
      {"point":"proxy","receiver":"new","outcome":"truncated"},
      {"point":"other","receiver":"new","outcome":"inconclusive"}
    ]}]
}`

func TestEvidenceAttribution(t *testing.T) {
	before, after := compile(t, "true", "old"), compile(t, "true", "new")
	var previous string
	for range 2 {
		r, err := Compare(t.Context(), fixture(), before, after, []byte(sample))
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(r)
		if err != nil || previous != "" && previous != string(data) {
			t.Fatalf("unstable JSON: %s %v", data, err)
		}
		previous = string(data)
		row := r.Rows[2]
		if len(r.Rows[0].Baseline)+len(r.Rows[1].Observed) != 0 || row.GroundTruth != "incident" ||
			r.BaselineVersion != pinnedVersion || len(row.Baseline) != 1 || len(row.Observed) != 5 {
			t.Fatal(previous)
		}
		b, o := row.Baseline[0], row.Observed[0]
		if !b.BaselineRuleMatched || b.CandidateRuleMatched || !*b.StatusMatchesReplay ||
			o.BaselineRuleMatched || !o.CandidateRuleMatched || *o.StatusMatchesReplay || *o.OffsetFromReplay != 2e9 {
			t.Fatal(previous)
		}
		for i, want := range []string{"not_observed", "incomplete", "truncated", "inconclusive"} {
			if f := row.Observed[i+1]; f.Outcome != want || f.OffsetFromReplay != nil || f.StatusMatchesReplay != nil {
				t.Fatal(previous)
			}
		}
	}
}

func TestRejectEvidence(t *testing.T) {
	set := compile(t, "true", "sink")
	for _, invalid := range []string{
		"", "null", sample + `{}`, strings.Repeat(" ", MaxEvidenceBytes+1),
		strings.Replace(sample, `"formatVersion":1`, `"formatVersion":1,"formatVersion":1`, 1),
		strings.Replace(sample, "groundTruth", "GroundTruth", 1),
		strings.Replace(sample, `"incident"`, `null`, 1),
		strings.Replace(sample, "v0.35.1", "v0.35.0", 1),
		strings.Replace(sample, `"baselineVersion":"v0.35.1",`, "", 1),
		strings.Replace(sample, `"sequence":3`, `"sequence":2`, 1),
		strings.Replace(sample, "shadow", "sink", 1),
		strings.Replace(sample, "not_observed", "accepted", 1),
		strings.Replace(sample, "accepted", "incomplete", 1),
		strings.Replace(sample, "not_observed", "predicted", 1),
	} {
		if r, err := Compare(t.Context(), fixture(), set, set, []byte(invalid)); err == nil || len(r.Rows) != 0 {
			t.Fatalf("accepted invalid evidence: %.500s", invalid)
		}
	}
}

func TestFailClosed(t *testing.T) {
	set := compile(t, "true", "sink")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Compare(ctx, fixture(), set, set, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	r := fixture()
	r.Changes = make([]history.Change, maxRows)
	if _, err := Compare(t.Context(), r, set, set, nil); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatal(err)
	}
	bad := compile(t, `status == "firing" || labels["missing"] == "value"`, "other")
	if report, err := Compare(t.Context(), fixture(), set, bad, nil); err == nil || !strings.Contains(err.Error(), "sequence 3: candidate") || len(report.Rows) != 0 {
		t.Fatalf("%+v %v", report, err)
	}
}
