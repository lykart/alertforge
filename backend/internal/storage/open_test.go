package storage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConcurrentPostgresStartup(t *testing.T) {
	testStorageBackends(t, func(t *testing.T, cfg Config) {
		if cfg.PostgresDSN == "" {
			return
		}
		ctx := t.Context()
		if reader, err := OpenReadOnly(ctx, cfg); err == nil {
			_ = reader.Close()
			t.Fatal("reader initialized empty database")
		}
		manual := cfg
		manual.DisableAutoMigrate = true
		if writer, err := Open(ctx, manual); err == nil {
			_ = writer.Close()
			t.Fatal("manual mode initialized empty database")
		}
		start := make(chan struct{})
		results := make(chan error, 3)
		for range cap(results) {
			go func() {
				<-start
				s, err := Open(ctx, cfg)
				if err == nil {
					err = s.Ready(ctx)
					_ = s.Close()
				}
				results <- err
			}()
		}
		close(start)
		for range cap(results) {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
		s, err := Open(ctx, manual)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		var applied int
		if err := s.state.QueryRowContext(ctx, `SELECT count(*) FROM goose_db_version WHERE version_id > 0`).Scan(&applied); err != nil || applied != 1 {
			t.Fatalf("migrations applied: %d, %v", applied, err)
		}
	})
}

func TestHybridInitializesEmptyHistory(t *testing.T) {
	testStorageBackends(t, func(t *testing.T, cfg Config) {
		if cfg.PostgresDSN == "" {
			return
		}
		cfg.SQLitePath = filepath.Join(t.TempDir(), "state.db")
		s, err := Open(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.Run(ctx)
		}()
		defer func() { cancel(); <-done }()
		for checkSchema(ctx, s.history) != nil {
			if ctx.Err() != nil {
				t.Fatal("empty history not initialized")
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
}

func TestOpenSQLite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	path := filepath.Join(dir, "alert #1?%.db")
	s, err := Open(t.Context(), Config{SQLitePath: path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	if s.state != s.history {
		t.Error("SQLite state and history should share a pool")
	}
	if s.state.Stats().MaxOpenConnections != 1 {
		t.Error("SQLite should allow one connection")
	}
	if err := s.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Errorf("SQLite directory is accessible to other users: %v", info.Mode().Perm())
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]string{
		"PRAGMA journal_mode": "wal",
		"PRAGMA synchronous":  "2",
		"PRAGMA foreign_keys": "1",
		"PRAGMA busy_timeout": "5000",
	} {
		var got string
		if err := s.state.QueryRowContext(t.Context(), query).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s = %q, want %q", query, got, want)
		}
	}
	if _, err := s.state.ExecContext(t.Context(), `UPDATE storage_meta SET schema_version = 0 WHERE singleton = 1`); err != nil {
		t.Fatal(err)
	}
	if err := s.Ready(t.Context()); err == nil {
		t.Error("Ready accepted an incompatible schema version")
	}
}

func TestMigrateSQLite(t *testing.T) {
	c := Config{SQLitePath: filepath.Join(t.TempDir(), "storage.db")}
	for range 2 {
		if err := Migrate(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	db, err := openSQLite(c.SQLitePath, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := checkSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
}

func TestOpenSplitStorageWithOfflineHistory(t *testing.T) {
	dir := t.TempDir()
	c := Config{
		SQLitePath:  filepath.Join(dir, "storage.db"),
		PostgresDSN: "host='" + filepath.ToSlash(filepath.Join(dir, "missing-socket")) + "' user=alertforge sslmode=disable",
	}
	s, err := Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if s.state == s.history {
		t.Error("split storage should use separate pools")
	}
	if s.maxBufferBytes != 64<<20 {
		t.Errorf("split storage max buffer = %d, want 64 MiB", s.maxBufferBytes)
	}
	if err := s.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.history.Stats().OpenConnections != 0 {
		t.Error("split storage readiness opened a history connection")
	}
}

func TestOpenStorageInvalidConfig(t *testing.T) {
	for name, c := range map[string]Config{
		"no database":            {},
		"negative buffer":        {SQLitePath: "unused.db", PostgresDSN: "host=unused", MaxBufferBytes: -1},
		"SQLite-only buffer":     {SQLitePath: "unused.db", MaxBufferBytes: 1},
		"PostgreSQL-only buffer": {PostgresDSN: "host=unused", MaxBufferBytes: 1},
		"invalid PostgreSQL DSN": {PostgresDSN: "postgres://user:synthetic-secret@host:invalid-port/database"},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := Open(t.Context(), c)
			if err == nil {
				_ = s.Close()
				t.Fatal("invalid configuration accepted")
			}
			if strings.Contains(err.Error(), "synthetic-secret") {
				t.Fatal("storage error exposes PostgreSQL credentials")
			}
		})
	}
}
