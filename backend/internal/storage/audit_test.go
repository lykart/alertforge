package storage

import (
	"errors"
	"slices"
	"testing"
	"time"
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
	if err := s.RecordDenial(ctx, "basic:reader", "audit.read", at); err != nil {
		t.Fatal(err)
	}
	if err := s.ReloadNotifications(ctx, &rejectingSilencePlanner{}, at, "basic:operator"); !errors.Is(err, ErrNotificationLimit) || s.currentPlanner() != nil {
		t.Fatalf("rejected reload: %v", err)
	}
	if err := s.ReloadNotifications(ctx, mutedPlanner{}, at, "system:sighup"); err != nil {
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
		{5, at, "system:sighup", "config.reload", "notifications", 0},
		{4, at, "basic:reader", "access.denied", "audit.read", 0},
		{3, at, "carol", "silence.expire", first.ID, 3},
		{2, at, "bob", "silence.update", first.ID, 2},
		{1, at, "alice", "silence.create", first.ID, 1},
	}
	if got, err := s.SilenceAudit(ctx, 0, 2); err != nil || !slices.Equal(got, want[2:4]) {
		t.Fatalf("silence pagination: %+v, %v", got, err)
	}
	for _, page := range []struct {
		before int64
		limit  int
		want   []AuditRecord
	}{{0, 101, want}, {0, 2, want[:2]}, {4, 3, want[2:]}, {1, 1, nil}} {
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

func TestAuditActorAndReloadFailure(t *testing.T) {
	ctx := t.Context()
	s := recordingSQLite(t)
	at := time.Unix(1800000000, 0).UTC()
	if err := s.RecordDenial(ctx, "oidc:private\x00subject", "audit.read", at); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.Audit(ctx, 0, 1); err != nil || len(rows) != 1 || rows[0].Actor != "redacted" {
		t.Fatal("unsafe audit actor")
	}
	if _, err := s.state.ExecContext(ctx, `CREATE TRIGGER reject_audit BEFORE INSERT ON admin_audit BEGIN SELECT RAISE(ABORT, 'unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.ReloadNotifications(ctx, mutedPlanner{}, at, "system:sighup"); err == nil || s.currentPlanner() != nil {
		t.Fatal("published reload without audit")
	}
}
