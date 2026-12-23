package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenReadOnlySQLiteWAL(t *testing.T) {
	ctx := t.Context()
	cfg := Config{SQLitePath: filepath.Join(t.TempDir(), "alert #1?%.db")}
	writer, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	if _, err := writer.state.ExecContext(ctx, `UPDATE storage_meta SET last_sequence = 42`); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadOnly(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	if reader.state != reader.history || reader.retention != (Retention{OccurrenceDays: 90, JournalDays: 30}) {
		t.Fatal("expected a shared pool and default retention")
	}
	var seq int
	if err := reader.history.QueryRowContext(ctx, `SELECT last_sequence FROM storage_meta`).Scan(&seq); err != nil || seq != 42 {
		t.Fatalf("read WAL sequence = %d, err = %v", seq, err)
	}
	if _, err := reader.state.ExecContext(ctx, `UPDATE storage_meta SET last_sequence = 0`); err == nil {
		t.Fatal("read-only SQLite accepted an update")
	}
}

func TestOpenReadOnlyRequiresExistingSchema(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "missing", "alerts.db")
	cfg := Config{SQLitePath: path}
	reject := func(c Config) {
		t.Helper()
		s, err := OpenReadOnly(ctx, c)
		if err == nil {
			_ = s.Close()
			t.Fatal("unexpected success")
		}
		if c.PostgresDSN != "" && (!strings.Contains(err.Error(), "PostgreSQL") || strings.Contains(err.Error(), "synthetic-secret")) {
			t.Fatal("expected a sanitized history connection error")
		}
	}
	reject(cfg)
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("unexpected SQLite directory: %v", err)
	}
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	reject(cfg)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected SQLite file: %v", err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	reject(cfg)
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatal("empty database was modified")
	}
	writer, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	reject(Config{SQLitePath: path, Retention: Retention{JournalDays: -1}})
	reject(Config{SQLitePath: path, PostgresDSN: "host='/.missing' user=alertforge password=synthetic-secret sslmode=disable"})
	if _, err := writer.state.ExecContext(ctx, `UPDATE storage_meta SET schema_version = 0`); err != nil {
		t.Fatal(err)
	}
	reject(cfg)
}

func TestOpenReadOnlyPostgres(t *testing.T) {
	dsn := os.Getenv("ALERTFORGE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("ALERTFORGE_TEST_POSTGRES_DSN is unset")
	}
	ctx := t.Context()
	for _, path := range []string{"", filepath.Join(t.TempDir(), "state.db")} {
		cfg := Config{SQLitePath: path, PostgresDSN: dsn, Retention: Retention{OccurrenceDays: 14, JournalDays: 7}}
		if err := Migrate(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		s, err := OpenReadOnly(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		if (s.state == s.history) != (path == "") || s.retention != cfg.Retention {
			t.Fatal("incorrect pool selection or retention")
		}
		if _, err := s.history.ExecContext(ctx, `UPDATE storage_meta SET last_sequence = last_sequence`); err == nil {
			t.Fatal("read-only PostgreSQL accepted an update")
		}
	}
}
