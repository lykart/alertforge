package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/comparison"
	"github.com/lykart/alertforge/internal/replay"
	"github.com/lykart/alertforge/internal/storage"
)

func TestReplayCommand(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "alerts.db")
	configFile := filepath.Join(dir, "alertforge.yaml")
	data := fmt.Sprintf(`apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {listen: ':9093'}
storage: {state: {path: %q}}
`, path)
	if err := os.WriteFile(configFile, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	const from, to = "2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z"
	args := []string{"replay", "--config", configFile}
	window := []string{"--from", from, "--to", to}
	var out bytes.Buffer
	if err := runCLI(append(args, window...), &out); err == nil || out.Len() != 0 {
		t.Fatal("expected a missing database error without output")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("replay created a database: %v", err)
	}
	writer, err := storage.Open(t.Context(), storage.Config{SQLitePath: path})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 1, 10, 15, 0, 0, time.UTC)
	input := func(source, team, env string) storage.Input {
		return storage.Input{
			SourceID:    source,
			Labels:      map[string]string{"alertname": "HighLoad", "team": team, "env": env},
			Observation: alert.Observation{Status: alert.Firing, StartsAt: at, ObservedAt: at},
		}
	}
	err = writer.Apply(t.Context(), []storage.Input{
		input("monitor", "ops", "test"), input("other", "ops", "test"),
		input("monitor", "dev", "test"), input("monitor", "ops", "prod"),
	})
	if closeErr := writer.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]string{
		{"--from", from},
		{"--to", to},
		{"--from", "yesterday", "--to", to},
		{"--from", to, "--to", from},
		{"--from", from, "--to", to, "--label", "invalid", "--label", "team=ops"},
		{"--from", from, "--to", to, "--label", "team=ops", "--label", "invalid"},
		{"--from", from, "--to", to, "extra"},
	} {
		if err := runCLI(append(args, invalid...), &out); err == nil || out.Len() != 0 {
			t.Fatalf("expected error without output for %q", invalid)
		}
	}
	valid := append(window, "--source", "monitor", "--label", "team=ops", "--label", "env=test")
	if err := runCLI(append(args, valid...), &out); err != nil {
		t.Fatal(err)
	}
	var result replay.Result
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || len(result.Changes) != 1 || result.ActiveAtEnd != 1 {
		t.Fatalf("expected one matching alert, got %q", out.String())
	}
	old := filepath.Join(dir, "current.yaml")
	next := filepath.Join(dir, "proposed.yaml")
	for file, team := range map[string]string{old: "dev", next: "ops"} {
		doc := fmt.Sprintf(`apiVersion: alertforge.io/v1alpha1
kind: RuleSet
rules:
  - name: notify
    receiver: triage
    match: 'labels["team"] == %q'
`, team)
		if err := os.WriteFile(file, []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := append([]string{"compare", "--config", configFile, "--baseline", old, "--candidate", next}, valid...)
	out.Reset()
	if err := runCLI(cmd, &out); err != nil {
		t.Fatal(err)
	}
	var report comparison.Report
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.ChangedRows != 1 || len(report.Rows) != 1 {
		t.Fatalf("compare: %s (%v)", out.String(), err)
	}
	row := report.Rows[0]
	if row.OccurrenceID != result.Changes[0].Alert.ID || len(row.Observed) != 0 ||
		len(row.Simulation.Added) != 1 || row.Simulation.Added[0].Receiver != "triage" {
		t.Fatalf("wrong comparison: %+v", row)
	}
	out.Reset()
	if err := runCLI(append(cmd, "--evidence", old), &out); err == nil || out.Len() != 0 {
		t.Fatal("invalid evidence must not produce a comparison")
	}
}

func TestStorageCommands(t *testing.T) {
	const common = "apiVersion: alertforge.io/v1alpha1\nkind: Configuration\nserver: {listen: ':9093'}\n"
	t.Run("offline validation", func(t *testing.T) {
		dir := t.TempDir()
		configFile := filepath.Join(dir, "alertforge.yaml")
		dsnFile := filepath.Join(dir, "dsn")
		data := fmt.Sprintf("%sstorage: {state: {driver: postgres, dsn_file: %q}}\n", common, dsnFile)
		if err := os.WriteFile(configFile, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{"validate", "--config", configFile}); err != nil {
			t.Fatal(err)
		}
		for _, command := range []string{"serve", "migrate"} {
			if err := run([]string{command, "--config", configFile}); err == nil || !strings.Contains(err.Error(), "storage.state.dsn_file") {
				t.Fatalf("%s with missing DSN file: %v", command, err)
			}
		}
		const secret = "test-dsn-password"
		if err := os.WriteFile(dsnFile, []byte("postgres://user:"+secret+"@postgres.invalid:bad/db\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{"validate", "--config", configFile}); err != nil {
			t.Fatal(err)
		}
		for _, command := range []string{"serve", "migrate"} {
			err := run([]string{command, "--config", configFile})
			if err == nil || !strings.Contains(err.Error(), "invalid PostgreSQL DSN") {
				t.Fatalf("%s should fail for an invalid PostgreSQL DSN", command)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("%s exposed credentials from the DSN", command)
			}
		}
	})
	t.Run("sqlite migration", func(t *testing.T) {
		dir := t.TempDir()
		configFile := filepath.Join(dir, "alertforge.yaml")
		db := filepath.Join(dir, "test.db")
		data := fmt.Sprintf("%sstorage:\n  state: {path: %q}\n", common, db)
		if err := os.WriteFile(configFile, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{"validate", "--config", configFile}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(db); !os.IsNotExist(err) {
			t.Fatalf("validate should not create the SQLite database: %v", err)
		}
		for range 2 {
			if err := run([]string{"migrate", "--config", configFile}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := os.Stat(db); err != nil {
			t.Fatal(err)
		}
	})
}
