package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/lykart/alertforge/internal/config"
	"github.com/lykart/alertforge/internal/storage"
)

func transferCommand(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("transfer", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	from := flags.String("from", "", "source configuration")
	to := flags.String("to", "", "destination configuration")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *from == "" || *to == "" || *from == *to {
		return errors.New(usage)
	}
	var db [2]storage.Config
	for i, path := range []string{*from, *to} {
		c, err := config.Load(path)
		if err != nil {
			return err
		}
		dsn, err := c.Storage.ReadPostgresDSN()
		if err != nil {
			return err
		}
		db[i] = storage.Config{SQLitePath: c.Storage.State.Path, PostgresDSN: dsn}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report, err := storage.Transfer(ctx, db[0], db[1])
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(report)
}
