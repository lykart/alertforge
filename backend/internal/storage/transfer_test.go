package storage

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lykart/alertforge/internal/alert"
	"github.com/lykart/alertforge/internal/incident"
)

func transferSQLite(t *testing.T) Config {
	return Config{SQLitePath: filepath.Join(t.TempDir(), "transfer.db")}
}

func transferExec(t *testing.T, s *Store, statements ...string) {
	t.Helper()
	for _, query := range statements {
		if _, err := s.state.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTransferRoundTrip(t *testing.T) {
	testStorageBackends(t, func(t *testing.T, middle Config) {
		ctx := t.Context()
		from, to := transferSQLite(t), transferSQLite(t)
		run := Transfer
		if middle.SQLitePath != "" {
			// Exercise the transaction locally even without the integration DSN.
			run = transferStores
		}
		for _, cfg := range []Config{middle, to} {
			if err := Migrate(ctx, cfg); err != nil {
				t.Fatal(err)
			}
		}
		s, err := Open(ctx, from)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		in := splitInput()
		fp, err := alert.NewFingerprint(in.SourceID, in.Labels)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Apply(ctx, []Input{in}); err != nil {
			t.Fatal(err)
		}
		record, err := s.Latest(ctx, fp)
		if err != nil {
			t.Fatal(err)
		}
		at := in.Observation.StartsAt
		item := incident.Incident{ID: "incident-a", State: "active", CreatedAt: at, UpdatedAt: at,
			Group: incident.Group{GroupID: "node", Rule: "load", Version: "v1",
				Members: []incident.Member{{OccurrenceID: record.ID, Sequence: 1, ObservedAt: at}}}}
		if err := s.SaveDecisions(ctx, []Decision{{Reason: "active", Incident: item}}); err != nil {
			t.Fatal(err)
		}
		transferExec(t, s,
			`UPDATE storage_meta SET last_sequence=91,last_decision=42,last_notification=17`,
			`INSERT INTO notification_checkpoint VALUES (1,'{}',-12,123)`,
			`INSERT INTO notifications VALUES (17,'job','group','pending',-1,1730000000123456789,0,'{}',2)`,
			`INSERT INTO silence_revisions VALUES ('s',1,FALSE,FALSE,12,'{}'),('s',2,TRUE,TRUE,13,'{}')`,
			`INSERT INTO adapter_checkpoints VALUES ('a','{"value":"private-marker"}')`,
			`INSERT INTO event_receipts VALUES ('Z','type','external','digest',-123)`,
			`INSERT INTO event_sources VALUES ('Z',42,NULL),('a',12,0)`,
			`INSERT INTO event_log VALUES (90,'Z','type','external',-123,42,1,'{}')`,
			`INSERT INTO event_daily VALUES ('2026-01-01','Z','type',1,1,1,TRUE,'[]')`,
			`INSERT INTO admin_audit VALUES (9,-17,'private-marker','expire','s',2)`,
			`UPDATE goose_db_version SET tstamp='2000-01-01 00:00:00'`)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		first, err := run(ctx, from, middle)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := run(ctx, from, middle); err == nil {
			t.Fatal("accepted a populated destination")
		}
		second, err := run(ctx, middle, to)
		if err != nil {
			t.Fatal(err)
		}
		if !first.Verified || !second.Verified || first.Total != 17 || second.Total != first.Total ||
			len(first.Rows) != 16 || first.Rows["admin_audit"] != 1 || !maps.Equal(first.Rows, second.Rows) {
			t.Fatalf("unexpected reports: %+v %+v", first, second)
		}
		data, err := json.Marshal(first)
		if err != nil || strings.Contains(string(data), "private-marker") || strings.Contains(string(data), from.SQLitePath) {
			t.Fatal("unsafe transfer report")
		}
		out, err := Open(ctx, to)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = out.Close() }()
		entries, err := out.Timeline(ctx, record.ID, 0, 10)
		if err != nil || len(entries) != 1 || entries[0].Sequence != 1 || !entries[0].ObservedAt.Equal(at) {
			t.Fatal("lost journal identity, time or sequence", err)
		}
		open, err := out.OpenIncidents(ctx)
		if err != nil || len(open) != 1 || open[0].ID != item.ID || open[0].Group.Members[0].OccurrenceID != record.ID {
			t.Fatal("lost incident identity or link", err)
		}
		var ok bool
		err = out.state.QueryRowContext(ctx, `SELECT last_sequence=91 AND last_decision=42 AND last_notification=17
			AND EXISTS (SELECT 1 FROM notifications WHERE seq=17 AND status='pending' AND due_ns=1730000000123456789)
			AND EXISTS (SELECT 1 FROM admin_audit WHERE seq=9 AND at_ns=-17 AND revision=2)
			AND NOT EXISTS (SELECT 1 FROM goose_db_version WHERE tstamp='2000-01-01 00:00:00') FROM storage_meta`).Scan(&ok)
		if err != nil || !ok {
			t.Fatal("unexpected transferred metadata, job or audit", err)
		}
	})
}

func TestTransferGuardsAndRollback(t *testing.T) {
	ctx := t.Context()
	from, to := transferSQLite(t), transferSQLite(t)
	for _, pair := range [][2]Config{{from, to}, {splitConfig(t), to}, {from, splitConfig(t)}, {{}, to}} {
		if _, err := Transfer(ctx, pair[0], pair[1]); err == nil {
			t.Fatal("accepted invalid endpoints")
		}
	}
	src, err := Open(ctx, from)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	reject := func(want string) {
		t.Helper()
		report, err := transferStores(ctx, from, to)
		if err == nil || !strings.Contains(err.Error(), want) || report.Verified {
			t.Fatalf("expected %q, got %+v, %v", want, report, err)
		}
	}
	reject("migrated")
	dst, err := Open(ctx, to)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dst.Close() }()
	transferExec(t, src, `INSERT INTO history_outbox VALUES (1,'{}',2)`)
	reject("split history")
	transferExec(t, src, `DELETE FROM history_outbox`, `UPDATE storage_meta SET last_sequence=123`,
		`INSERT INTO event_sources VALUES ('a',1,NULL)`, `INSERT INTO admin_audit VALUES (1,1,'actor','action','resource',1)`)
	transferExec(t, dst, `UPDATE storage_meta SET last_decision=1`)
	reject("fresh")
	transferExec(t, dst, `UPDATE storage_meta SET last_decision=0`,
		`CREATE TRIGGER corrupt AFTER INSERT ON admin_audit BEGIN UPDATE event_sources SET seen_ns=2; END`)
	reject("verification failed for event_sources")
	var clean bool
	err = dst.state.QueryRowContext(ctx, `SELECT last_sequence=0 AND NOT EXISTS (SELECT 1 FROM event_sources)
		AND NOT EXISTS (SELECT 1 FROM admin_audit) FROM storage_meta`).Scan(&clean)
	if err != nil || !clean {
		t.Fatal("failed transfer left partial data", err)
	}
}
