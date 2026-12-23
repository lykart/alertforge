package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/lykart/alertforge/internal/alert"
)

func TestOverview(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		checkOverview(t, recordingSQLite(t))
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		dsn := os.Getenv("ALERTFORGE_TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("requires test database")
		}
		cfg, err := pgx.ParseConfig(dsn)
		if err != nil {
			t.Fatal("invalid test DSN")
		}
		admin := stdlib.OpenDB(*cfg)
		defer func() { _ = admin.Close() }()
		schema := "overview_" + strings.ToLower(rand.Text())
		if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
				t.Error(err)
			}
		}()
		cfg = cfg.Copy()
		cfg.RuntimeParams["search_path"] = schema
		pool := stdlib.OpenDB(*cfg)
		defer func() { _ = pool.Close() }()
		if err := migrateStorage(t.Context(), pool); err != nil {
			t.Fatal(err)
		}
		checkOverview(t, &Store{state: pool, history: pool})
	})
}

func checkOverview(t *testing.T, s *Store) {
	ctx := t.Context()
	base := splitInput()
	const window = 24 * time.Hour
	from := base.Observation.StartsAt.Add(time.Minute)
	now := from.Add(window)
	empty, err := s.Overview(ctx, now, window, true)
	if err != nil || len(empty.Activity) != 24 || empty.Recent == nil || empty.Top == nil || empty.Severity == nil {
		t.Fatalf("empty overview: %+v, %v", empty, err)
	}

	var batch []Input
	add := func(name, severity string, at time.Time) {
		in := base
		in.Labels = map[string]string{"alertname": name, "instance": strconv.Itoa(len(batch)), "severity": severity}
		in.Observation.ObservedAt = at
		in.Observation.Annotations = map[string]string{"summary": "test\x00value"}
		batch = append(batch, in)
	}
	add("Closed", "critical", from.Add(-1))
	batch[0].SourceID = "closed-only"
	closed := batch[0]
	closed.Observation.Status = alert.Resolved
	closed.Observation.ObservedAt, closed.Observation.EndsAt = now.Add(-1), now.Add(-1)
	batch = append(batch, closed)
	for range 110 {
		add("Load", "critical", from)
	}
	for _, name := range []string{"z", "b", "a\\u0000", "a\x01", "a\x00", "a"} {
		add(name, "", from.Add(time.Hour))
	}
	delete(batch[len(batch)-1].Labels, "severity")
	add("Load", "critical\x00", now.Add(-2))
	add("Outside", "critical", now)
	if err := s.Apply(ctx, batch); err != nil {
		t.Fatal(err)
	}

	local := &Store{state: s.state}
	state, err := local.Overview(ctx, now, window, false)
	if err != nil || state.Activity != nil || state.Top != nil || state.Recent != nil ||
		state.Active != 118 || state.Critical != 111 || state.Sources != 2 ||
		!slices.Equal(state.Severity, []Count{{"critical", 111}, {"unknown", 6}, {"critical\x00", 1}}) {
		t.Fatalf("state only: %+v, %v", state, err)
	}
	got, err := s.Overview(ctx, now, window, true)
	if err != nil {
		t.Fatal(err)
	}
	want := make([]Bucket, 24)
	for i := range want {
		want[i].From = from.Add(time.Duration(i) * time.Hour)
	}
	want[0].Count, want[1].Count, want[23].Count = 110, 6, 1
	if !slices.Equal(got.Activity, want) {
		t.Fatalf("activity: %+v", got.Activity)
	}
	if !slices.Equal(got.Top, []Count{{"Load", 111}, {"a", 1}, {"a\x00", 1}, {"a\x01", 1}, {`a\u0000`, 1}}) {
		t.Fatalf("top: %+v", got.Top)
	}
	if len(got.Recent) != 8 || got.Recent[0].Kind != "closed" || got.Recent[1].ObservedAt != now.Add(-2) {
		t.Fatalf("recent: %+v", got.Recent)
	}
	for i, entry := range got.Recent {
		if i >= 2 && entry.Sequence != int64(118-(i-2)) {
			t.Fatalf("tied entry %d: %d", i, entry.Sequence)
		}
		history, err := s.Timeline(ctx, entry.Record.ID, entry.Sequence-1, 1)
		if err != nil || len(history) != 1 || !reflect.DeepEqual(entry, history[0]) {
			t.Fatalf("recent entry %d differs from timeline: %v", i, err)
		}
	}
	if _, err := s.history.ExecContext(ctx, `UPDATE alert_changes SET schema_version = 2 WHERE seq = $1`, got.Recent[0].Sequence); err != nil {
		t.Fatal(err)
	}
	if result, err := s.Overview(ctx, now, window, true); err == nil || !reflect.DeepEqual(result, Overview{}) {
		t.Fatal("expected unsupported journal version without partial results")
	}
}

func TestOverviewDeadline(t *testing.T) {
	s := recordingSQLite(t)
	now := time.Unix(1000, 0)
	ctx, cancel := context.WithDeadline(t.Context(), now)
	defer cancel()
	if _, err := s.Overview(ctx, now, time.Hour, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
}
