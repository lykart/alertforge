package storage

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/incident"
	"github.com/lykart/alertforge/internal/storage/db"
)

func TestRoutingInputPages(t *testing.T) {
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
		_, err = s.state.ExecContext(ctx, `WITH RECURSIVE n(i) AS (
			SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 10003
		) INSERT INTO alert_state (fingerprint, deadline_ns, snapshot)
		SELECT CAST(i AS TEXT), CASE WHEN i=1 THEN 1 WHEN i=2 THEN 9223372036854775807 ELSE 2 END,
			'{"ID":"' || CAST(i AS TEXT) || '"}' FROM n`)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.state.ExecContext(ctx, `WITH RECURSIVE n(i) AS (
			SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 1024
		) INSERT INTO incident_decisions (seq, incident_id, state, updated_ns, is_latest, reason, snapshot, size_bytes)
		SELECT i, CAST(i AS TEXT), 'active', 1, TRUE, '', '{}', 2 FROM n`)
		if err != nil {
			t.Fatal(err)
		}
		var got RoutingInputs
		err = transaction(ctx, s.state, func(q *db.Queries) error {
			return s.routingInputs(ctx, q, time.Unix(0, 1), &got)
		})
		if err != nil || len(got.Alerts) != 10001 || len(got.Incidents) != 1024 {
			t.Fatalf("alerts=%d incidents=%d err=%v", len(got.Alerts), len(got.Incidents), err)
		}
		n, size, deadline, open, err := db.New(s.state).ActiveSize(ctx, 1, maxActiveEntries+1)
		if err != nil || n != len(got.Alerts) || size <= 0 || deadline != 2 || !open {
			t.Fatalf("active budget: %d %d %t %v", n, size, open, err)
		}
		seen := map[string]bool{"1": true, "2": true}
		for _, a := range got.Alerts {
			if seen[a.Record.ID] {
				t.Fatalf("duplicate or ineligible alert %s", a.Record.ID)
			}
			seen[a.Record.ID] = true
		}
		for i, d := range got.Incidents {
			if d.Sequence != int64(i+1) {
				t.Fatalf("unexpected incident sequence %d", d.Sequence)
			}
		}
	})
}

func TestRoutingDecisions(t *testing.T) {
	testStorageBackends(t, checkRoutingDecisions)
	t.Run("OfflineHistory", func(t *testing.T) { checkRoutingDecisions(t, splitConfig(t)) })
}

func checkRoutingDecisions(t *testing.T, cfg Config) {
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
	from := time.Unix(1000, 123).UTC()
	to := from.Add(2)
	for _, end := range []time.Time{{}, from, from.Add(-1), from.AddDate(400, 0, 0)} {
		if _, _, err := s.RoutingDecisions(ctx, from, end); err == nil {
			t.Errorf("accepted invalid end %v", end)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := s.RoutingDecisions(canceled, from, to); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled query: %v", err)
	}

	var decisions []Decision
	add := func(id, state string, offset time.Duration) Decision {
		d := Decision{
			Sequence: int64(len(decisions) + 1), Reason: state,
			Incident: incident.Incident{ID: id, State: state, UpdatedAt: from.Add(offset)},
		}
		decisions = append(decisions, d)
		return d
	}
	add("a", "pending", -1)
	a := add("a", "active", -1)
	b := add("b", "pending", -2)
	c := add("c", "active", -1)
	add("c", "pending", -3)
	add("d", "active", -2)
	add("d", "resolved", -1)
	last := add("b", "resolved", 1)
	first := add("a", "resolved", 0)
	second := add("e", "active", 0)
	add("c", "resolved", 2)
	if err := s.SaveDecisions(ctx, decisions); err != nil {
		t.Fatal(err)
	}
	initial, changes, err := s.RoutingDecisions(ctx, from, to)
	if err != nil || !reflect.DeepEqual(initial, []Decision{b, a, c}) ||
		!reflect.DeepEqual(changes, []Decision{first, second, last}) {
		t.Fatalf("initial: %+v, changes: %+v, error: %v", initial, changes, err)
	}
}

func TestRoutingDecisionLimits(t *testing.T) {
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
		from := time.Unix(1000, 0).UTC()
		_, err = s.state.ExecContext(ctx, `WITH RECURSIVE n(i) AS (
		    SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 10001
		) INSERT INTO incident_decisions (seq, incident_id, state, updated_ns, is_latest, reason, snapshot, size_bytes)
		SELECT i, 'a', 'active', CAST($1 AS BIGINT)+i, i=10001, '', '{}', 2 FROM n`, from.UnixNano())
		if err != nil {
			t.Fatal(err)
		}
		check := func(count int) {
			t.Helper()
			initial, changes, err := s.RoutingDecisions(ctx, from.Add(2), from.Add(time.Duration(count+1)))
			if err != nil || len(initial) != 1 || len(changes) != count-1 {
				t.Fatalf("at limit: %d initial, %d changes, %v", len(initial), len(changes), err)
			}
			initial, changes, err = s.RoutingDecisions(ctx, from.Add(2), from.Add(time.Duration(count+2)))
			if !errors.Is(err, ErrRecordingLimit) || initial != nil || changes != nil {
				t.Fatalf("over limit: %d initial, %d changes, %v", len(initial), len(changes), err)
			}
		}
		check(10_000)
		if _, err := s.state.ExecContext(ctx, `UPDATE incident_decisions SET reason = $1, size_bytes = 8192
		    WHERE seq <= 4096`, strings.Repeat("x", 8190)); err != nil {
			t.Fatal(err)
		}
		check(4096)
	})
}
