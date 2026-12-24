package storage

import (
	"errors"
	"io/fs"
	"slices"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/lykart/alertforge/internal/storage/db"
)

func TestAudit(t *testing.T) {
	testStorageBackends(t, checkAudit)
	t.Run("OfflineHistory", func(t *testing.T) { checkAudit(t, splitConfig(t)) })
}

func checkAudit(t *testing.T, cfg Config) {
	ctx := t.Context()
	if cfg.SQLitePath == "" {
		if err := Migrate(ctx, cfg); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	at := time.Unix(1800000000, 123).UTC()
	input := silenceInput(at)
	input.Actor = "spoofed"
	first, err := s.SaveSilence(ctx, input, "alice", at)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.SaveSilence(ctx, first, "bob", at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExpireSilence(ctx, first.ID, first.Revision, "alice", at); !errors.Is(err, ErrSilenceConflict) {
		t.Fatalf("stale expiration: %v", err)
	}
	s.planner = &rejectingSilencePlanner{}
	if _, err := s.ExpireSilence(ctx, first.ID, second.Revision, "bob", at); !errors.Is(err, ErrNotificationLimit) {
		t.Fatalf("rejected plan: %v", err)
	}
	s.planner = nil
	if _, err := s.ExpireSilence(ctx, first.ID, second.Revision, "carol", at); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := []AuditRecord{
		{3, at, "carol", "silence.expire", first.ID, 3},
		{2, at, "bob", "silence.update", first.ID, 2},
		{1, at, "alice", "silence.create", first.ID, 1},
	}
	for _, page := range []struct {
		before int64
		limit  int
		want   []AuditRecord
	}{{0, 101, want}, {0, 2, want[:2]}, {2, 2, want[2:]}, {1, 1, nil}} {
		got, err := s.Audit(ctx, page.before, page.limit)
		if err != nil || !slices.Equal(got, page.want) {
			t.Fatalf("before %d limit %d: %+v, %v", page.before, page.limit, got, err)
		}
	}
	for _, limit := range []int{0, 102} {
		if _, err := s.Audit(ctx, 0, limit); err == nil {
			t.Fatalf("accepted limit %d", limit)
		}
	}
	if _, err := s.Audit(ctx, -1, 1); err == nil {
		t.Fatal("accepted negative cursor")
	}
}

func TestAuditUpgrade(t *testing.T) {
	testStorageBackends(t, func(t *testing.T, cfg Config) {
		ctx := t.Context()
		s, err := openStorage(cfg, false)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		files, err := fs.Sub(storageMigrations, "migrations")
		if err != nil {
			t.Fatal(err)
		}
		dialect := goose.DialectSQLite3
		if cfg.PostgresDSN != "" {
			dialect = goose.DialectPostgres
		}
		provider, err := goose.NewProvider(dialect, s.state, files, goose.WithDisableGlobalRegistry(true))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := provider.UpTo(ctx, 7); err != nil {
			t.Fatal(err)
		}
		q := db.New(s.state)
		if _, err := q.NextSequence(ctx); err != nil {
			t.Fatal(err)
		}
		const snapshot = `{"actor":"alice","updatedAt":"2026-01-01T00:00:00.000000123Z","comment":"private"}`
		for _, id := range []string{"b", "a"} {
			if err := q.InsertSilence(ctx, db.InsertSilenceParams{ID: id, Revision: 1, Snapshot: snapshot}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := q.SupersedeSilence(ctx, db.SupersedeSilenceParams{ID: "a", Revision: 1}); err != nil {
			t.Fatal(err)
		}
		if err := q.InsertSilence(ctx, db.InsertSilenceParams{ID: "a", Revision: 2, Expired: true, Snapshot: snapshot}); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := Migrate(ctx, cfg); err != nil {
				t.Fatal(err)
			}
		}
		at := time.Date(2026, 1, 1, 0, 0, 0, 123, time.UTC)
		want := []AuditRecord{
			{4, at, "alice", "silence.create", "b", 1},
			{3, at, "alice", "silence.expire", "a", 2},
			{2, at, "alice", "silence.create", "a", 1},
		}
		if got, err := s.Audit(ctx, 0, 101); err != nil || !slices.Equal(got, want) {
			t.Fatalf("backfill: %+v, %v", got, err)
		}
	})
}
