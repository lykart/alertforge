package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/lykart/alertforge/internal/auth"
	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/httpapi"
	"github.com/lykart/alertforge/internal/storage"
)

var version = "dev"

const usage = "usage: alertforge {serve|validate|migrate} [--config alertforge.yaml] | version"

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(os.Args[1:]); err != nil {
		slog.Error("alertforge failed", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Println(usage)
		return nil
	case "version":
		if len(args) != 1 {
			return errors.New(usage)
		}
		fmt.Println("alertforge", version)
		return nil
	case "serve", "validate", "migrate":
	default:
		return errors.New(usage)
	}

	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	path := flags.String("config", "alertforge.yaml", "path to the YAML configuration")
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
		fmt.Println("configuration valid")
		return nil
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
		fmt.Println("storage migrations applied")
		return nil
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
