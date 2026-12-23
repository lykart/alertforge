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
	"os/signal"
	"syscall"
	"time"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/httpapi"
	"github.com/lykart/alertforge/internal/replay"
	"github.com/lykart/alertforge/internal/storage"
)

var version = "dev"

const usage = `usage: alertforge {serve|validate|migrate} [--config alertforge.yaml] | version
       alertforge replay [--config alertforge.yaml] --from RFC3339 --to RFC3339 [--source ID] [--label key=value ...]`

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(os.Args[1:]); err != nil {
		slog.Error("alertforge failed", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	return runCLI(args, os.Stdout)
}

func runCLI(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "-h", "--help", "help":
		_, err := fmt.Fprintln(out, usage)
		return err
	case "version":
		if len(args) != 1 {
			return errors.New(usage)
		}
		_, err := fmt.Fprintln(out, "alertforge", version)
		return err
	case "serve", "validate", "migrate", "replay":
	default:
		return errors.New(usage)
	}

	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	path := flags.String("config", "alertforge.yaml", "path to the YAML configuration")
	var from, to, source string
	var labels []string
	if args[0] == "replay" {
		flags.StringVar(&from, "from", "", "start time (RFC3339)")
		flags.StringVar(&to, "to", "", "end time (RFC3339)")
		flags.StringVar(&source, "source", "", "source ID")
		flags.Func("label", "exact key=value match (repeatable)", func(value string) error {
			labels = append(labels, value)
			return nil
		})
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
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	if args[0] == "validate" {
		_, err := fmt.Fprintln(out, "configuration valid")
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dsn, err := cfg.Storage.ReadPostgresDSN()
	if err != nil {
		return err
	}
	db := storage.Config{
		SQLitePath:     cfg.Storage.State.Path,
		PostgresDSN:    dsn,
		MaxBufferBytes: cfg.Storage.MaxBufferBytes,
		Retention:      storage.Retention{OccurrenceDays: cfg.Retention.OccurrenceDays, JournalDays: cfg.Retention.JournalDays},
		Annotations:    storage.AnnotationPolicy{Redact: cfg.Retention.RedactAnnotations, SamplePercent: cfg.Retention.AnnotationSamplePercent},
	}
	if args[0] == "migrate" {
		if err := storage.Migrate(ctx, db); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, "storage migrations applied")
		return err
	}
	if args[0] == "replay" {
		filter, err := replay.Parse(from, to, source, labels)
		if err != nil {
			return err
		}
		store, err := storage.OpenReadOnly(ctx, db)
		if err != nil {
			return err
		}
		result, err := replay.Run(ctx, store, filter, time.Now().UTC())
		if err := errors.Join(err, store.Close()); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(result)
	}

	policies, err := auth.LoadPolicies(cfg)
	if err != nil {
		return err
	}
	store, err := storage.Open(ctx, db)
	if err != nil {
		return err
	}
	workerCtx, cancel := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		store.Run(workerCtx)
	}()
	err = httpapi.Serve(ctx, cfg.Server.Listen, cfg.Server.InternalListen, version, store, policies)
	cancel()
	<-workerDone
	return errors.Join(err, store.Close())
}
