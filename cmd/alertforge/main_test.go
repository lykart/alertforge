package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
