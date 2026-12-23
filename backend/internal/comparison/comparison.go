package comparison

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/history"
	"github.com/lykart/alertforge/internal/replay"
	"github.com/lykart/alertforge/internal/rules"
)

const (
	maxRows    = 10_000
	maxMatches = 100_000
)

type Report struct {
	FormatVersion   int       `json:"formatVersion"`
	From            time.Time `json:"from"`
	To              time.Time `json:"to"`
	Warnings        []string  `json:"warnings"`
	BaselineVersion string    `json:"baselineVersion,omitempty"`
	ChangedRows     int       `json:"changedRows"`
	Rows            []Row     `json:"rows"`
}

type Key struct {
	OccurrenceID string `json:"occurrenceId"`
	Sequence     int64  `json:"sequence"`
}

type Row struct {
	Key
	AlertName   string       `json:"alertName,omitempty"`
	SourceID    string       `json:"sourceId"`
	Initial     bool         `json:"initial"`
	ObservedAt  time.Time    `json:"observedAt"`
	Kind        string       `json:"kind"`
	Status      alert.Status `json:"status"`
	Simulation  Simulation   `json:"simulation"`
	Baseline    []Finding    `json:"baseline"`
	Observed    []Finding    `json:"observed"`
	GroundTruth string       `json:"groundTruth,omitempty"`
}

type Simulation struct {
	Baseline  []rules.Decision `json:"baseline"`
	Candidate []rules.Decision `json:"candidate"`
	Added     []rules.Decision `json:"added"`
	Removed   []rules.Decision `json:"removed"`
	Changed   bool             `json:"changed"`
}

func Compare(ctx context.Context, recording replay.Result, baseline, candidate *rules.Set, evidence []byte) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	if baseline == nil || candidate == nil {
		return Report{}, errors.New("comparison requires two rule sets")
	}
	if recording.FormatVersion != 1 || !recording.From.Before(recording.To) {
		return Report{}, errors.New("invalid replay version or interval")
	}
	n := len(recording.Initial) + len(recording.Changes)
	if n > maxRows {
		return Report{}, errors.New("comparison exceeds replay row limit")
	}
	report := Report{
		FormatVersion: 1, From: recording.From, To: recording.To,
		Warnings: append([]string{}, recording.Warnings...), Rows: make([]Row, 0, n),
	}
	index := make(map[Key]int, n)
	remaining := maxMatches
	for phase, entries := range [][]history.Change{recording.Initial, recording.Changes} {
		for _, change := range entries {
			if err := ctx.Err(); err != nil {
				return Report{}, err
			}
			key := Key{change.Alert.ID, change.Sequence}
			if _, found := index[key]; found || key.OccurrenceID == "" || key.Sequence <= 0 {
				return Report{}, errors.New("invalid or duplicate replay key")
			}
			sim, err := simulate(ctx, change, baseline, candidate)
			if err != nil {
				return Report{}, fmt.Errorf("sequence %d: %w", key.Sequence, err)
			}
			remaining -= len(sim.Baseline) + len(sim.Candidate)
			if remaining < 0 {
				return Report{}, errors.New("comparison exceeds match limit")
			}
			if sim.Changed {
				report.ChangedRows++
			}
			index[key] = len(report.Rows)
			report.Rows = append(report.Rows, Row{
				Key: key, Initial: phase == 0, ObservedAt: change.ObservedAt,
				AlertName: change.Alert.Labels["alertname"], SourceID: change.Alert.SourceID,
				Kind: change.Kind, Status: change.Alert.Status, Simulation: sim,
				Baseline: []Finding{}, Observed: []Finding{},
			})
		}
	}
	if evidence != nil {
		if err := report.attach(ctx, index, evidence); err != nil {
			return Report{}, fmt.Errorf("evidence: %w", err)
		}
	}
	return report, nil
}

func simulate(ctx context.Context, change history.Change, baseline, candidate *rules.Set) (Simulation, error) {
	before, err := baseline.Evaluate(ctx, change)
	if err != nil {
		return Simulation{}, fmt.Errorf("baseline: %w", err)
	}
	after, err := candidate.Evaluate(ctx, change)
	if err != nil {
		return Simulation{}, fmt.Errorf("candidate: %w", err)
	}
	return Simulation{
		Baseline: append([]rules.Decision{}, before...), Candidate: append([]rules.Decision{}, after...),
		Added: difference(after, before), Removed: difference(before, after),
		Changed: !slices.Equal(before, after),
	}, nil
}

func difference(left, right []rules.Decision) []rules.Decision {
	seen := make(map[rules.Decision]bool, len(right))
	for _, d := range right {
		seen[d] = true
	}
	result := []rules.Decision{}
	for _, d := range left {
		if !seen[d] {
			result = append(result, d)
		}
	}
	return result
}
