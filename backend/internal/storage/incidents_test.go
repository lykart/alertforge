package storage

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/lykart/alertforge/internal/incident"
)

func TestPreviewBaseline(t *testing.T) {
	testStorageBackends(t, func(t *testing.T, cfg Config) {
		ctx := t.Context()
		s, err := openStorage(cfg, false)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		if err := Migrate(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		var applied int
		if err := s.state.QueryRowContext(ctx, `SELECT COUNT(*) FROM goose_db_version WHERE version_id > 0`).Scan(&applied); err != nil || applied != 1 {
			t.Fatalf("initial migration count: %d, %v", applied, err)
		}
		if err := s.Apply(ctx, []Input{splitInput()}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.state.ExecContext(ctx, `UPDATE storage_meta SET schema_version = 8`); err != nil {
			t.Fatal(err)
		}
		for v := 2; v <= 8; v++ {
			if _, err := s.state.ExecContext(ctx, `INSERT INTO goose_db_version (version_id, is_applied) VALUES ($1, TRUE)`, v); err != nil {
				t.Fatal(err)
			}
		}
		if err := Migrate(ctx, cfg); err == nil {
			t.Fatal("accepted unconverted preview database")
		}
		if err := s.state.QueryRowContext(ctx, `SELECT COUNT(*) FROM goose_db_version WHERE version_id > 0`).Scan(&applied); err != nil || applied != 8 {
			t.Fatalf("preview ledger changed: %d, %v", applied, err)
		}
		var journal, decisions int64
		if err := s.state.QueryRowContext(ctx, `SELECT last_sequence, last_decision FROM storage_meta`).Scan(&journal, &decisions); err != nil {
			t.Fatal(err)
		}
		if journal != 1 || decisions != 0 {
			t.Fatalf("unexpected sequence counters after upgrade: %d, %d", journal, decisions)
		}
		if open, err := s.OpenIncidents(ctx); err != nil || len(open) != 0 {
			t.Fatalf("upgraded state: %v, %v", open, err)
		}
	})
}

func TestIncidentDecisions(t *testing.T) {
	testStorageBackends(t, checkIncidentDecisions)
	t.Run("OfflineHistory", func(t *testing.T) { checkIncidentDecisions(t, splitConfig(t)) })
}

func checkIncidentDecisions(t *testing.T, cfg Config) {
	ctx := t.Context()
	cfg.Retention = Retention{JournalDays: 1, OccurrenceDays: 2}
	if cfg.SQLitePath == "" {
		if err := Migrate(ctx, cfg); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Unix(1000, 123).UTC()
	group := incident.Group{
		GroupID: "node", Rule: "load", Version: "v1", Labels: map[string]string{"node": "a"},
		Members: []incident.Member{{OccurrenceID: "period", Sequence: 42, ObservedAt: start}},
	}
	first := incident.Incident{ID: "a", Group: group, State: "active", CreatedAt: start, UpdatedAt: start}
	second := incident.Incident{
		ID: "b", Group: group, State: "pending", CreatedAt: start, UpdatedAt: start,
		Deadline: start.Add(time.Minute), Flapping: true, Transitions: []time.Time{start},
	}
	closed := first
	closed.State, closed.UpdatedAt = "resolved", start.Add(time.Minute)
	s, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	err = s.SaveDecisions(ctx, []Decision{{Reason: "active", Incident: first}, {Reason: "pending", Incident: second}})
	if closeErr := s.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	s, err = Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.SaveDecisions(ctx, []Decision{{Reason: "resolved", Incident: closed}, {}}); err == nil {
		t.Fatal("accepted invalid batch")
	}
	if open, err := s.OpenIncidents(ctx); err != nil || !reflect.DeepEqual(open, []incident.Incident{first, second}) {
		t.Fatalf("restart or rollback lost open state: %+v %v", open, err)
	}
	if err := s.SaveDecisions(ctx, []Decision{{Reason: "resolved", Incident: closed}}); err != nil {
		t.Fatal(err)
	}
	if open, err := s.OpenIncidents(ctx); err != nil || !reflect.DeepEqual(open, []incident.Incident{second}) {
		t.Fatalf("unexpected open incidents: %+v %v", open, err)
	}
	page, err := s.Incidents(ctx, "", 0, 1)
	if err != nil || len(page) != 1 || page[0].Sequence != 3 || page[0].Reason != "resolved" {
		t.Fatalf("first page: %+v %v", page, err)
	}
	page, err = s.Incidents(ctx, "", 3, 10)
	if err != nil || len(page) != 1 || page[0].Sequence != 2 {
		t.Fatalf("second page: %+v %v", page, err)
	}
	if got, err := s.Incidents(ctx, "active", 0, 10); err != nil || len(got) != 0 {
		t.Fatalf("stale state: %+v %v", got, err)
	}
	if got, err := s.IncidentDecisions(ctx, "a", 3, 10); err != nil || len(got) != 1 || !reflect.DeepEqual(got[0].Incident, first) {
		t.Fatalf("previous snapshot: %+v %v", got, err)
	}
	if cfg.PostgresDSN != "" && cfg.SQLitePath != "" {
		if err := s.Apply(ctx, []Input{splitInput()}); err != nil {
			t.Fatal(err)
		}
	}
	cutoff := closed.UpdatedAt.Add(48 * time.Hour)
	for step, want := range []int{0, 1, 1} {
		if n, err := s.Prune(ctx, cutoff.Add(time.Duration(step)), 1); err != nil || n != want {
			t.Fatalf("prune step %d: %d %v", step, n, err)
		}
		got, err := s.IncidentDecisions(ctx, "a", 0, 10)
		if err != nil || len(got) != 2-step || (len(got) > 0 && got[0].Sequence != 3) {
			t.Fatalf("retention step %d: %+v %v", step, got, err)
		}
	}
	if open, err := s.OpenIncidents(ctx); err != nil || len(open) != 1 || open[0].ID != "b" {
		t.Fatalf("lost pending incident: %+v %v", open, err)
	}
}

func TestIncidentReloadBudget(t *testing.T) {
	ctx := t.Context()
	s := recordingSQLite(t)
	change := Decision{Incident: incident.Incident{ID: "one", State: "active", UpdatedAt: time.Unix(1, 0)}}
	if err := s.SaveDecisions(ctx, []Decision{change}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.state.ExecContext(ctx, "UPDATE incident_decisions SET size_bytes = $1", maxDecisionBytes); err != nil {
		t.Fatal(err)
	}
	change.Incident.ID = "two"
	if err := s.SaveDecisions(ctx, []Decision{change}); !errors.Is(err, ErrDecisionLimit) {
		t.Fatalf("expected reload budget error, got %v", err)
	}
	if open, err := s.OpenIncidents(ctx); err != nil || len(open) != 1 {
		t.Fatalf("over-budget batch was not rolled back: %+v %v", open, err)
	}
}
