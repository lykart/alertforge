package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/prometheus/alertmanager/featurecontrol"
	"github.com/prometheus/alertmanager/matcher/compat"

	"github.com/lykart/alertforge/internal/amimport"
	"github.com/lykart/alertforge/internal/comparison"
	"github.com/lykart/alertforge/internal/replay"
	"github.com/lykart/alertforge/internal/rules"
)

func readInput(path string, limit int64) ([]byte, error) {
	if path == "" {
		return nil, errors.New("file required")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err := errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	if len(data) == 0 || int64(len(data)) > limit {
		return nil, fmt.Errorf("expected 1 to %d bytes", limit)
	}
	return data, nil
}

func loadRules(path string) (*rules.Set, error) {
	data, err := readInput(path, 1<<20)
	if err != nil {
		return nil, err
	}
	return rules.Parse(data)
}

type comparisonFiles struct{ baseline, candidate, evidence string }
type comparisonPlan struct {
	baseline, candidate *rules.Set
	evidence            []byte
}

func (f comparisonFiles) load() (*comparisonPlan, error) {
	baseline, err := loadRules(f.baseline)
	if err != nil {
		return nil, fmt.Errorf("--baseline: %w", err)
	}
	candidate, err := loadRules(f.candidate)
	if err != nil {
		return nil, fmt.Errorf("--candidate: %w", err)
	}
	p := &comparisonPlan{baseline: baseline, candidate: candidate}
	if f.evidence != "" {
		p.evidence, err = readInput(f.evidence, comparison.MaxEvidenceBytes)
		if err != nil {
			return nil, fmt.Errorf("--evidence: %w", err)
		}
	}
	return p, nil
}

func (p *comparisonPlan) run(ctx context.Context, recording replay.Result, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	report, err := comparison.Compare(ctx, recording, p.baseline, p.candidate, p.evidence)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(report)
}

// The upstream parser is process-wide. Set it before starting any workers.
func configureMatchers(mode string) error {
	var feature string
	switch mode {
	case "", amimport.MatcherFallback:
	case amimport.MatcherClassic:
		feature = featurecontrol.FeatureClassicMode
	case amimport.MatcherUTF8Strict:
		feature = featurecontrol.FeatureUTF8StrictMode
	default:
		return errors.New("expected matcher mode fallback, classic or utf8-strict")
	}
	logger := slog.New(slog.DiscardHandler)
	flags, err := featurecontrol.NewFlags(logger, feature)
	if err != nil {
		return err
	}
	compat.InitFromFlags(logger, flags)
	return nil
}

func offlineCommand(args []string, out io.Writer) error {
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	var path, fixtures, root, filename, version, tool, format, output, mode string
	if args[0] == "check-rules" {
		flags.StringVar(&path, "rules", "", "RuleSet file")
		flags.StringVar(&fixtures, "fixtures", "", "optional RuleTests file")
	} else {
		flags.StringVar(&root, "root", "", "source configuration directory")
		flags.StringVar(&filename, "file", "", "configuration file (relative to --root if supplied)")
		flags.StringVar(&output, "output", "", "write a private migration directory including receiver credentials")
		flags.StringVar(&mode, "matcher-mode", amimport.MatcherFallback, "fallback, classic or utf8-strict")
		flags.StringVar(&version, "baseline", "", "upstream version (v0.35.1)")
		flags.StringVar(&tool, "amtool", "", "path to pinned amtool executable")
		flags.StringVar(&format, "format", "json", "json or text")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(usage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if args[0] == "check-rules" {
		set, err := loadRules(path)
		if err != nil {
			return fmt.Errorf("--rules: %w", err)
		}
		if fixtures != "" {
			data, err := readInput(fixtures, 1<<20)
			if err != nil {
				return fmt.Errorf("--fixtures: %w", err)
			}
			n, err := verify(ctx, set, data)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(out, "rules valid; %d cases passed\n", n)
			return err
		}
		_, err = fmt.Fprintln(out, "rules valid")
		return err
	}
	if output != "" {
		if filename == "" || format != "json" || tool != "" || version != "" && version != "v0.35.1" {
			return errors.New(usage)
		}
		if err := configureMatchers(mode); err != nil {
			return err
		}
		report, err := amimport.Bundle(root, filename, output, mode)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(report)
	}
	if root == "" || filename == "" || version == "" || tool == "" || (format != "text" && format != "json") {
		return errors.New(usage)
	}
	report, err := amimport.ImportWithMatcherMode(ctx, root, filename, version, tool, mode)
	var writeErr error
	if format == "text" {
		_, writeErr = fmt.Fprintln(out, report.Text())
	} else {
		writeErr = json.NewEncoder(out).Encode(report)
	}
	return errors.Join(err, writeErr)
}
