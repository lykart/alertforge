package comparison

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/rules"
)

const (
	MaxEvidenceBytes = 8 << 20
	pinnedVersion    = "v0.35.1"
)

type evidenceFile struct {
	FormatVersion   int      `json:"formatVersion"`
	BaselineVersion string   `json:"baselineVersion,omitempty"`
	Records         []record `json:"records"`
}

type record struct {
	Key
	Baseline    []Observation `json:"baseline"`
	Observed    []Observation `json:"observed"`
	GroundTruth string        `json:"groundTruth,omitempty"`
}

type Observation struct {
	Point    string       `json:"point"`
	Receiver string       `json:"receiver"`
	Outcome  string       `json:"outcome"`
	At       time.Time    `json:"at,omitzero"`
	Status   alert.Status `json:"status,omitempty"`
}

type Finding struct {
	Observation
	BaselineRuleMatched  bool   `json:"baselineRuleMatched"`
	CandidateRuleMatched bool   `json:"candidateRuleMatched"`
	StatusMatchesReplay  *bool  `json:"statusMatchesReplay,omitempty"`
	OffsetFromReplay     *int64 `json:"offsetFromReplayNs,omitempty"`
}

// Bound allocations before decoding arrays of potentially empty objects.
func checkEvidence(ctx context.Context, data []byte) error {
	if len(data) > MaxEvidenceBytes {
		return errors.New("file exceeds 8 MiB")
	}
	d := jsontext.NewDecoder(bytes.NewReader(data))
	objects := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		token, err := d.ReadToken()
		if err == io.EOF {
			return nil
		}
		if err != nil || token.Kind() == 'n' || d.StackDepth() > 5 {
			return errors.New("invalid JSON, duplicate key, null or excessive nesting")
		}
		if token.Kind() == '{' {
			objects++
			if objects > 30_001 {
				return errors.New("more than 30000 records and observations")
			}
		}
	}
}

func (r *Report) attach(ctx context.Context, index map[Key]int, data []byte) error {
	if err := checkEvidence(ctx, data); err != nil {
		return err
	}
	var file evidenceFile
	if err := json.Unmarshal(data, &file, json.RejectUnknownMembers(true)); err != nil {
		return errors.New("invalid JSON or unexpected field")
	}
	if file.FormatVersion != 1 || file.Records == nil || len(file.Records) > maxRows {
		return errors.New("expected formatVersion 1 and at most 10000 records")
	}
	if file.BaselineVersion != "" && file.BaselineVersion != pinnedVersion {
		return errors.New("expected Alertmanager " + pinnedVersion)
	}
	r.BaselineVersion = file.BaselineVersion
	for i, rec := range file.Records {
		if err := ctx.Err(); err != nil {
			return err
		}
		pos, ok := index[rec.Key]
		if !ok {
			return fmt.Errorf("records[%d]: unknown or duplicate replay key", i)
		}
		delete(index, rec.Key)
		if rec.Baseline == nil || rec.Observed == nil {
			return fmt.Errorf("records[%d]: baseline and observed arrays required", i)
		}
		if len(rec.Baseline) > 0 && file.BaselineVersion == "" {
			return fmt.Errorf("records[%d]: baselineVersion required", i)
		}
		if rec.GroundTruth != "" && rec.GroundTruth != "incident" && rec.GroundTruth != "non_incident" {
			return fmt.Errorf("records[%d]: invalid groundTruth", i)
		}
		row := &r.Rows[pos]
		row.GroundTruth = rec.GroundTruth
		var err error
		row.Baseline, err = row.findings(rec.Baseline)
		if err != nil {
			return fmt.Errorf("records[%d].baseline: %w", i, err)
		}
		row.Observed, err = row.findings(rec.Observed)
		if err != nil {
			return fmt.Errorf("records[%d].observed: %w", i, err)
		}
	}
	return nil
}

func (r *Row) findings(events []Observation) ([]Finding, error) {
	result := make([]Finding, 0, len(events))
	seen := make(map[[2]string]bool)
	for i, event := range events {
		key := [2]string{event.Point, event.Receiver}
		if seen[key] || !validName(event.Point) || !validName(event.Receiver) {
			return nil, fmt.Errorf("item %d: invalid or duplicate point and receiver", i)
		}
		seen[key] = true
		f := Finding{
			Observation:          event,
			BaselineRuleMatched:  matches(r.Simulation.Baseline, event.Receiver),
			CandidateRuleMatched: matches(r.Simulation.Candidate, event.Receiver),
		}
		switch event.Outcome {
		case "accepted", "emitted", "suppressed":
			if event.At.IsZero() || (event.Status != alert.Firing && event.Status != alert.Resolved) {
				return nil, fmt.Errorf("item %d: at and firing/resolved status required", i)
			}
			offset := event.At.Sub(r.ObservedAt)
			if !r.ObservedAt.Add(offset).Equal(event.At) {
				return nil, fmt.Errorf("item %d: time offset out of range", i)
			}
			ns := offset.Nanoseconds()
			same := event.Status == r.Status
			f.OffsetFromReplay, f.StatusMatchesReplay = &ns, &same
		case "not_observed", "truncated", "incomplete", "inconclusive":
			if !event.At.IsZero() || event.Status != "" {
				return nil, fmt.Errorf("item %d: unexpected at or status", i)
			}
		default:
			return nil, fmt.Errorf("item %d: invalid outcome", i)
		}
		result = append(result, f)
	}
	return result, nil
}

func validName(s string) bool {
	return s != "" && len(s) <= 256 && strings.TrimSpace(s) == s
}

func matches(decisions []rules.Decision, receiver string) bool {
	for _, d := range decisions {
		if d.Receiver == receiver {
			return true
		}
	}
	return false
}
