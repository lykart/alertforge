package storage

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/storage/db"
	"github.com/lykart/alertforge/internal/suppression"
)

func TestSilences(t *testing.T) {
	testStorageBackends(t, checkSilences)
	t.Run("OfflineHistory", func(t *testing.T) { checkSilences(t, splitConfig(t)) })
}

func silenceInput(at time.Time) suppression.Silence {
	return suppression.Silence{
		Matchers: []suppression.Matcher{{Name: "service", Op: "=", Value: "api"}},
		StartsAt: at, EndsAt: at.Add(time.Hour), Comment: "Maintenance",
	}
}

func checkSilences(t *testing.T, cfg Config) {
	ctx := t.Context()
	if cfg.SQLitePath == "" {
		if err := Migrate(ctx, cfg); err != nil {
			t.Fatal(err)
		}
	}
	open := func() *Store {
		t.Helper()
		s, err := Open(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	defer func() { _ = s.Close() }()
	at := time.Unix(1800000000, 123).In(time.FixedZone("local", 3600))
	input := silenceInput(at)
	input.Actor, input.ExpiredAt = "spoofed", at
	first, err := s.SaveSilence(ctx, input, "alice", at)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := uuid.Parse(first.ID); err != nil || id.Version() != 7 || first.Revision != 1 ||
		first.Status != "active" || first.Actor != "alice" || first.UpdatedAt != at.UTC() ||
		first.StartsAt != at.UTC() || first.EndsAt != input.EndsAt.UTC() || !first.ExpiredAt.IsZero() {
		t.Fatalf("create: %+v", first)
	}
	now := at.Add(time.Minute)
	edit := first
	edit.StartsAt = at.Add(time.Second)
	if _, err := s.SaveSilence(ctx, edit, "bob", now); !errors.Is(err, ErrSilenceInvalid) {
		t.Fatalf("retroactive edit: %v", err)
	}
	edit.StartsAt, edit.Comment = first.StartsAt, "Extended maintenance"
	second, err := s.SaveSilence(ctx, edit, "bob", now)
	if err != nil || second.Revision != 2 || second.Actor != "bob" {
		t.Fatalf("edit: %+v %v", second, err)
	}
	if _, err := s.SaveSilence(ctx, first, "alice", now); !errors.Is(err, ErrSilenceConflict) {
		t.Fatalf("stale edit: %v", err)
	}
	if _, err := s.ExpireSilence(ctx, first.ID, 1, "alice", now); !errors.Is(err, ErrSilenceConflict) {
		t.Fatalf("stale expiration: %v", err)
	}
	pending, err := s.SaveSilence(ctx, silenceInput(first.EndsAt), "alice", now)
	if err != nil || pending.Status != "pending" {
		t.Fatalf("pending: %+v %v", pending, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	planned, err := plannedSilences(ctx, db.New(s.state), now)
	if err != nil || !reflect.DeepEqual(planned, []suppression.Silence{pending, second}) {
		t.Fatalf("restart: %+v %v", planned, err)
	}
	expired, err := s.ExpireSilence(ctx, pending.ID, 1, "carol", now)
	if err != nil || expired.Status != "expired" || expired.ExpiredAt != now.UTC() || expired.Actor != "carol" {
		t.Fatalf("expire pending: %+v %v", expired, err)
	}
	if _, err := s.SaveSilence(ctx, expired, "bob", now); !errors.Is(err, ErrSilenceConflict) {
		t.Fatalf("revived expired silence: %v", err)
	}
	if _, err := s.ExpireSilence(ctx, first.ID, 2, "bob", first.EndsAt); !errors.Is(err, ErrSilenceConflict) {
		t.Fatalf("natural expiration: %v", err)
	}
	if got, err := plannedSilences(ctx, db.New(s.state), first.EndsAt); err != nil || len(got) != 0 {
		t.Fatalf("expired in plan: %+v %v", got, err)
	}
	for id, want := range map[string][]suppression.Silence{
		"":         {second, expired},
		first.ID:   {second, first},
		pending.ID: {expired, pending},
	} {
		if got, err := s.Silences(ctx, id, now); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("list %q: %+v %v", id, got, err)
		}
	}
	if _, err := s.Silences(ctx, uuid.Nil.String(), now); !errors.Is(err, ErrSilenceNotFound) {
		t.Fatalf("missing audit: %v", err)
	}
}

func TestSilenceLimits(t *testing.T) {
	ctx := t.Context()
	s := recordingSQLite(t)
	at := time.Unix(1800000000, 0).UTC()
	input := silenceInput(at)
	var head suppression.Silence
	for range 200 {
		var err error
		head, err = s.SaveSilence(ctx, input, "alice", at)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SaveSilence(ctx, input, "alice", at); !errors.Is(err, ErrSilenceLimit) {
		t.Fatalf("active limit: %v", err)
	}
	for head.Revision < 499 {
		var err error
		head, err = s.SaveSilence(ctx, head, "bob", at)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SaveSilence(ctx, head, "bob", at); !errors.Is(err, ErrSilenceLimit) {
		t.Fatalf("revision limit: %v", err)
	}
	if _, err := s.ExpireSilence(ctx, head.ID, head.Revision, "bob", at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveSilence(ctx, input, "alice", at); err != nil {
		t.Fatal(err)
	}
}

type rejectingSilencePlanner struct {
	seen []suppression.Silence
}

func (p *rejectingSilencePlanner) Plan(_ context.Context, _ string, _ time.Time, _ []Entry, _ []Decision, silences []suppression.Silence) (string, time.Time, notification.Batch, error) {
	p.seen = silences
	return "", time.Time{}, notification.Batch{}, ErrNotificationLimit
}

func TestSilencePlanningRollback(t *testing.T) {
	ctx := t.Context()
	s := recordingSQLite(t)
	at := time.Unix(1800000000, 0).UTC()
	head, err := s.SaveSilence(ctx, silenceInput(at), "alice", at)
	if err != nil {
		t.Fatal(err)
	}
	p := &rejectingSilencePlanner{}
	s.planner = p
	edit := head
	edit.Comment = "Rescheduled"
	if _, err := s.SaveSilence(ctx, edit, "bob", at); !errors.Is(err, ErrNotificationLimit) ||
		len(p.seen) != 1 || p.seen[0].Revision != 2 || p.seen[0].Comment != edit.Comment {
		t.Fatalf("plan edit: %+v %v", p.seen, err)
	}
	if _, err := s.ExpireSilence(ctx, head.ID, 1, "bob", at); !errors.Is(err, ErrNotificationLimit) || len(p.seen) != 0 {
		t.Fatalf("plan expiration: %+v %v", p.seen, err)
	}
	if got, err := s.Silences(ctx, head.ID, at); err != nil || !reflect.DeepEqual(got, []suppression.Silence{head}) {
		t.Fatalf("partial commit: %+v %v", got, err)
	}
}
