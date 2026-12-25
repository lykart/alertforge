package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/notification"
	"github.com/lykart/alertforge/internal/storage/db"
	"github.com/lykart/alertforge/internal/suppression"
)

type commitPlanner struct{}

type mutedPlanner struct{}

func (mutedPlanner) Plan(_ context.Context, _ string, at time.Time, alerts []Entry, _ []Decision, _ []suppression.Silence) (string, time.Time, notification.Batch, error) {
	muted := map[string][]string{}
	for _, entry := range alerts {
		if entry.Record.Labels["alertname"] == "HighLoad" {
			muted[entry.Record.ID] = []string{"mute:maintenance"}
		}
	}
	data, err := json.Marshal(SuppressionView{Muted: muted})
	return string(data), time.Time{}, notification.Batch{At: at}, err
}

func TestMutedFilterBeforePagination(t *testing.T) {
	testStorageBackends(t, func(t *testing.T, cfg Config) {
		ctx := t.Context()
		if err := Migrate(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		s, err := Open(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		in := splitInput()
		in.Observation.ValidUntil = in.Observation.StartsAt.Add(time.Hour)
		if err := s.ConfigureNotifications(ctx, mutedPlanner{}, in.Observation.ObservedAt); err != nil {
			t.Fatal(err)
		}
		batch := []Input{in}
		for i := range 102 {
			in.Observation.StartsAt = in.Observation.StartsAt.Add(time.Second)
			in.Observation.ObservedAt = in.Observation.StartsAt
			in.Labels = map[string]string{"alertname": "Other", "instance": strconv.Itoa(i)}
			batch = append(batch, in)
		}
		if err := s.Apply(ctx, batch); err != nil {
			t.Fatal(err)
		}
		for _, muted := range []bool{true, false} {
			rows, err := s.List(ctx, Filter{Muted: &muted, Limit: 1, SourceID: in.SourceID, Status: "firing"})
			if err != nil || len(rows) != 1 || (rows[0].Labels["alertname"] == "HighLoad") != muted {
				t.Fatalf("muted=%v: %v %v", muted, rows, err)
			}
		}
	})
}

func (commitPlanner) Plan(_ context.Context, _ string, at time.Time, alerts []Entry, decisions []Decision, _ []suppression.Silence) (string, time.Time, notification.Batch, error) {
	b := notification.Batch{At: at}
	for _, d := range decisions {
		b.Jobs = append(b.Jobs, notification.Job{ID: d.Incident.ID, GroupID: "group", Status: "pending"})
	}
	for _, a := range alerts {
		b.Jobs = append(b.Jobs, notification.Job{ID: a.Record.ID, GroupID: "alert", Status: "pending"})
	}
	return "checkpoint", at.Add(time.Minute), b, nil
}

func TestNotificationCommit(t *testing.T) {
	check := func(t *testing.T, cfg Config) {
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
		in := splitInput()
		at := in.Observation.ObservedAt
		if err := s.ConfigureNotifications(ctx, commitPlanner{}, at); err != nil {
			t.Fatal(err)
		}
		if err := s.ConfigureNotifications(ctx, &rejectingSilencePlanner{}, at); !errors.Is(err, ErrNotificationLimit) {
			t.Fatalf("reload should reject failed replan: %v", err)
		}
		if err := s.Apply(ctx, []Input{in}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.state.ExecContext(ctx, "UPDATE notifications SET size_bytes = $1", maxNotificationBytes); err != nil {
			t.Fatal(err)
		}
		change := []Decision{{Incident: incident.Incident{ID: "demo", State: "active", UpdatedAt: at}}}
		if err := s.SaveDecisions(ctx, change); !errors.Is(err, ErrNotificationLimit) {
			t.Fatalf("capacity: %v", err)
		}
		if heads, err := s.OpenIncidents(ctx); err != nil || len(heads) != 0 {
			t.Fatalf("partial commit: %+v %v", heads, err)
		}
		j, ok, err := s.Claim(ctx, at, time.Minute)
		if err != nil || !ok || j.GroupID != "alert" {
			t.Fatalf("drain: %+v %v", j, err)
		}
		if err := s.Finish(ctx, j, at, "delivered"); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveDecisions(ctx, change); err != nil {
			t.Fatal(err)
		}
		if jobs, err := s.Notifications(ctx, "pending", 0, 10); err != nil || len(jobs) != 1 || jobs[0].ID != "demo" {
			t.Fatalf("retry: %+v %v", jobs, err)
		}
	}
	testStorageBackends(t, check)
	t.Run("OfflineHistory", func(t *testing.T) { check(t, splitConfig(t)) })
}

func TestNotifications(t *testing.T) {
	testStorageBackends(t, checkNotifications)
	t.Run("OfflineHistory", func(t *testing.T) { checkNotifications(t, splitConfig(t)) })
}

func TestNotificationRecoveryAtCapacity(t *testing.T) {
	testStorageBackends(t, func(t *testing.T, cfg Config) {
		ctx := t.Context()
		if err := Migrate(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		s, err := Open(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		now := time.Unix(1000, 0).UTC()
		save := func(b notification.Batch) error {
			b.At = now
			return transaction(ctx, s.state, func(q *db.Queries) error { return saveNotifications(ctx, q, b) })
		}
		open := notification.Job{
			ID: "opening", Mode: "live", GroupID: "one", Action: "open", Status: "pending",
			NewSubjects: []string{"a"}, Subjects: []notification.Subject{{ID: "a"}}, Payload: []byte(`{"alerts":[{}]}`),
		}
		if err := save(notification.Batch{Jobs: []notification.Job{open}}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.state.ExecContext(ctx, `UPDATE notifications SET size_bytes = $1 WHERE id = 'opening'`, maxNotificationBytes); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 6; i++ {
			j, ok, err := s.Claim(ctx, now, time.Minute)
			if err != nil || !ok || j.Attempts != i {
				t.Fatal(i, j, err)
			}
			if i == 6 {
				j.RetryAfter = time.Hour
			}
			if err := s.Finish(ctx, j, now, "retry"); err != nil {
				t.Fatal(err)
			}
			now = now.Add(notification.Backoff(i))
		}
		if _, ok, err := s.Claim(ctx, now, time.Minute); err != nil || ok {
			t.Fatal("ignored retry delay", err)
		}
		update := notification.Job{
			ID: "update", Mode: "live", GroupID: "one", Action: "update", Status: "pending",
			NewSubjects: []string{"b"}, Subjects: []notification.Subject{{ID: "b"}, {ID: "a"}},
			Payload: []byte(`{"alerts":[{},{"endsAt":"2026-01-01T00:00:00Z"}],"routeLabels":{"team":"test"}}`),
		}
		b := notification.Batch{Jobs: []notification.Job{update}}
		if err := save(b); !errors.Is(err, ErrNotificationLimit) {
			t.Fatal("lost backpressure", err)
		}
		b.Prune = map[string]map[string]bool{"one": {"a": true}}
		b.Retain = map[string]map[string]bool{"one": {"b": true}}
		if err := save(b); err != nil {
			t.Fatal(err)
		}
		j, ok, err := s.Claim(ctx, now, time.Minute)
		if err != nil || !ok || len(j.Subjects) != 1 || j.Subjects[0].ID != "b" || j.Action != "update" {
			t.Fatalf("unexpected recovery after prune: %+v %v", j, err)
		}
		var payload struct {
			RouteLabels map[string]string
			Alerts      []json.RawMessage
		}
		if json.Unmarshal(j.Payload, &payload) != nil || len(payload.Alerts) != 1 || payload.RouteLabels["team"] != "test" {
			t.Fatal(string(j.Payload))
		}
		if err := s.Finish(ctx, j, now, "delivered"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.New(s.state).AdapterCheckpoint(ctx, "unopened:one"); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("orphaned opening evidence", err)
		}
	})
}

func checkNotifications(t *testing.T, cfg Config) {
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
	now := time.Unix(1000, 123).UTC()
	const lease = time.Minute
	save := func(b notification.Batch) {
		t.Helper()
		b.At = now
		if err := transaction(ctx, s.state, func(q *db.Queries) error {
			return saveNotifications(ctx, q, b)
		}); err != nil {
			t.Fatal(err)
		}
	}
	page := func(status string, after int64, limit int, ids ...string) []notification.Job {
		t.Helper()
		rows, err := s.Notifications(ctx, status, after, limit)
		if err != nil || len(rows) != len(ids) {
			t.Fatalf("want %v, got %+v: %v", ids, rows, err)
		}
		for i, id := range ids {
			if rows[i].ID != id || (status != "" && rows[i].Status != status) {
				t.Fatalf("want %s %s, got %+v", status, id, rows[i])
			}
		}
		return rows
	}
	claim := func(id string, attempt int) notification.Job {
		t.Helper()
		j, ok, err := s.Claim(ctx, now, lease)
		if err != nil || ok != (id != "") || j.ID != id || j.Attempts != attempt ||
			(ok && (j.Status != "sending" || !j.DueAt.Equal(now.Add(lease)))) {
			t.Fatalf("claim %s #%d: %+v %v %v", id, attempt, j, ok, err)
		}
		return j
	}
	finish := func(j notification.Job, outcome string) {
		t.Helper()
		if err := s.Finish(ctx, j, now, outcome); err != nil {
			t.Fatal(err)
		}
	}
	a := notification.Job{
		ID: "a", GroupID: "one", Status: "pending", Reason: "initial",
		Subjects: []notification.Subject{{ID: "subject", Sequence: 42}},
	}
	shadow := notification.Job{ID: "shadow", GroupID: "one", Status: "shadow"}
	batch := notification.Batch{At: now, Jobs: []notification.Job{a, shadow, a}}
	rollback := errors.New("rollback")
	err := transaction(ctx, s.state, func(q *db.Queries) error {
		if err := saveNotifications(ctx, q, batch); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	page("", 0, 10)
	save(batch)
	first := page("", 0, 1, "shadow")[0]
	page("", first.Sequence, 1, "a")
	old := claim("a", 1)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	now = old.DueAt.Add(-1)
	claim("", 0)
	now = old.DueAt
	current := claim("a", 2)
	finish(old, "delivered")
	page("sending", 0, 10, "a")
	current.Reason = "mutated"
	finish(current, "retry")
	finish(current, "failed")
	now = now.Add(notification.Backoff(2) - 1)
	claim("", 0)
	now = now.Add(1)
	finish(claim("a", 3), "delivered")
	save(batch)
	got := page("delivered", 0, 10, "a")[0]
	if got.Reason != a.Reason || len(got.Subjects) != 1 || got.Subjects[0] != a.Subjects[0] ||
		!got.DueAt.IsZero() || len(got.History) != 6 || !got.History[1].At.Equal(old.DueAt) {
		t.Fatalf("delivery: %+v", got)
	}
	for i, outcome := range []string{"sending", "lease_expired", "sending", "retry", "sending", "delivered"} {
		if got.History[i].Number != i/2+1 || got.History[i].Outcome != outcome {
			t.Fatalf("history: %+v", got.History)
		}
	}

	b := notification.Job{ID: "b", GroupID: "one", Status: "pending"}
	c := notification.Job{ID: "c", GroupID: "one", Integration: "other", Status: "pending"}
	d := notification.Job{ID: "d", GroupID: "two", Status: "pending"}
	save(notification.Batch{Jobs: []notification.Job{b, c, d}})
	finish(claim("b", 1), "retry")
	inFlight := claim("c", 1)
	e := notification.Job{ID: "e", GroupID: "one", Status: "pending"}
	save(notification.Batch{Invalidate: []string{"one"}, Jobs: []notification.Job{b, c, e}})
	finish(inFlight, "retry")
	obsolete := page("obsolete", 0, 10, "c", "b")
	if len(obsolete[0].History) != 2 || obsolete[0].History[1].Outcome != "obsolete" {
		t.Fatalf("obsolete: %+v", obsolete)
	}
	page("pending", 0, 10, "e", "d")
	if n, err := s.PruneNotifications(ctx, now, 10); err != nil || n != 1 {
		t.Fatalf("strict cutoff: %d %v", n, err)
	}
	if n, err := s.PruneNotifications(ctx, now.Add(1), 2); err != nil || n != 2 {
		t.Fatalf("prune limit: %d %v", n, err)
	}
	page("pending", 0, 10, "e", "d")
	for i := 1; i <= notification.MaxAttempts; i++ {
		claim("d", i)
		if i == 1 {
			finish(claim("e", 1), "failed")
		}
		now = now.Add(lease)
	}
	claim("", 0)
	failed := page("failed", 0, 10, "e", "d")
	if len(failed[1].History) != 2*notification.MaxAttempts || !failed[1].DueAt.IsZero() {
		t.Fatalf("expired last attempt: %+v", failed[1])
	}

	f := notification.Job{ID: "f", GroupID: "two", Status: "pending"}
	g := notification.Job{ID: "g", GroupID: "three", Status: "pending"}
	save(notification.Batch{Jobs: []notification.Job{f}})
	if _, err := s.state.ExecContext(ctx, `UPDATE notifications SET size_bytes = $1 WHERE id = 'f'`, maxNotificationBytes); err != nil {
		t.Fatal(err)
	}
	err = transaction(ctx, s.state, func(q *db.Queries) error {
		return saveNotifications(ctx, q, notification.Batch{At: now, Jobs: []notification.Job{g}})
	})
	if !errors.Is(err, ErrNotificationLimit) {
		t.Fatalf("capacity: %v", err)
	}
	page("pending", 0, 10, "f")
	save(notification.Batch{Reset: true, Jobs: []notification.Job{g}})
	for i := 1; i <= notification.MaxAttempts; i++ {
		finish(claim("g", i), "retry")
		now = now.Add(notification.Backoff(i))
	}
	claim("", 0)
	page("failed", 0, 10, "g", "e", "d")
}
