package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/lykart/alertforge/internal/alert"
)

func TestRetention(t *testing.T) {
	testStorageBackends(t, checkRetention)
}

func testStorageBackends(t *testing.T, check func(*testing.T, Config)) {
	t.Helper()
	t.Run("SQLite", func(t *testing.T) {
		check(t, Config{SQLitePath: filepath.Join(t.TempDir(), "history.db")})
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		dsn := os.Getenv("ALERTFORGE_TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("requires test database")
		}
		c, err := pgx.ParseConfig(dsn)
		if err != nil {
			t.Fatal("invalid test DSN")
		}
		pool := stdlib.OpenDB(*c)
		defer func() { _ = pool.Close() }()
		schema := "storage_" + strings.ToLower(rand.Text())
		if _, err := pool.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := pool.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
				t.Error(err)
			}
		}()
		if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
			u, err := url.Parse(dsn)
			if err != nil {
				t.Fatal("invalid test URL")
			}
			params := u.Query()
			params.Set("search_path", schema)
			u.RawQuery = params.Encode()
			dsn = u.String()
		} else {
			dsn += " search_path=" + schema
		}
		t.Run("isolated", func(t *testing.T) { check(t, Config{PostgresDSN: dsn}) })
	})
}

func checkRetention(t *testing.T, c Config) {
	ctx := t.Context()
	c.Annotations.Redact = []string{"sensitive"}
	if err := Migrate(ctx, c); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	day := 24 * time.Hour
	start := time.Date(2026, 1, 1, 0, 0, 0, 1, time.UTC)
	in := splitInput()
	in.Observation.StartsAt = start
	in.Observation.ValidUntil = start.Add(200 * day)
	for i := range 3 {
		in.Observation.ObservedAt = start.Add(time.Duration(i) * day)
		in.Observation.Annotations = map[string]string{"sensitive": "private", "summary": string(rune('a' + i))}
		if err := s.Apply(ctx, []Input{in}); err != nil {
			t.Fatal(err)
		}
	}
	fp, _ := alert.NewFingerprint(in.SourceID, in.Labels)
	r, err := s.Latest(ctx, fp)
	if err != nil || len(r.Occurrence.Annotations) != 1 {
		t.Fatalf("redaction failed: %v", err)
	}
	prune := func(now time.Time, want int) {
		t.Helper()
		if got, err := s.Prune(ctx, now, 1); err != nil || got != want {
			t.Fatalf("prune %v: got %d want %d err %v", now, got, want, err)
		}
	}
	prune(start.Add(32*day), 1)
	prune(start.Add(32*day), 0)
	rows, err := s.Timeline(ctx, r.ID, 0, 10)
	if err != nil || len(rows) != 2 || rows[0].Record.Occurrence.Revision != 2 || len(rows[0].Record.Occurrence.Annotations) != 1 {
		t.Fatalf("lost boundary snapshot: %+v %v", rows, err)
	}
	prune(start.Add(100*day), 1)
	prune(start.Add(100*day), 0)
	if _, err := s.Find(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	in.Observation.Status = alert.Resolved
	in.Observation.ValidUntil = time.Time{}
	in.Observation.ObservedAt = start.Add(101 * day)
	in.Observation.EndsAt = in.Observation.ObservedAt
	if err := s.Apply(ctx, []Input{in}); err != nil {
		t.Fatal(err)
	}
	prune(start.Add(191*day), 1)
	prune(start.Add(191*day), 0)
	prune(start.Add(191*day+1), 1)
	if _, err := s.Find(ctx, r.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("history still present: %v", err)
	}
	if latest, err := s.Latest(ctx, fp); err != nil || latest.Occurrence.Status != alert.Resolved {
		t.Fatal("lost state")
	}
	if err := s.Apply(ctx, []Input{in}); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.Timeline(ctx, r.ID, 0, 10); err != nil || len(rows) != 0 {
		t.Fatal("duplicate revived retired history")
	}
}

func TestRetentionSkipsPendingExport(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, splitConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Apply(ctx, []Input{splitInput()}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Prune(ctx, time.Now(), 100); err != nil || n != 0 {
		t.Fatalf("pending: %d %v", n, err)
	}
	if stats, err := s.HistoryStatus(ctx); err != nil || stats.PendingBytes == 0 {
		t.Fatal("lost pending history")
	}
}
