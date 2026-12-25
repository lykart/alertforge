package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func (s *Store) EnableGossipDeltas(ctx context.Context) error {
	if s.stateDir == "" || s.history != s.state {
		return errGossipStorage
	}
	var readOnly bool
	if err := s.state.QueryRowContext(ctx, `PRAGMA query_only`).Scan(&readOnly); err != nil {
		return err
	}
	if readOnly {
		return errors.New("gossip deltas require a writable SQLite store")
	}
	return s.configureGossipIndex(ctx, true)
}

func TestGossipIndexLifecycle(t *testing.T) {
	ctx := t.Context()
	cfg := Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")}
	s, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			_ = s.Close()
		}
	}()
	exec := func(query string) {
		t.Helper()
		if _, err := s.state.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	page := func(after int64, want int) []GossipRow {
		t.Helper()
		rows, err := s.GossipPage(ctx, after)
		if err != nil || len(rows) != want {
			t.Fatalf("after %d: got %v, %v; want %d rows", after, rows, err, want)
		}
		return rows
	}
	exec(`INSERT INTO alert_state VALUES ('a', NULL, '{"closed":true}');
		INSERT INTO incident_decisions VALUES
		(1,'a','active',1,0,'test','{}',2),
		(2,'a','resolved',2,1,'test','{"resolved":true}',17)`)
	if err := s.EnableGossipDeltas(ctx); err != nil {
		t.Fatal(err)
	}
	initial := page(0, 2)
	if initial[0].Kind != "alert" || initial[0].Snapshot != `{"closed":true}` ||
		initial[1].Kind != "incident" || initial[1].Snapshot != `{"resolved":true}` {
		t.Fatal(initial)
	}
	cursor := initial[1].Sequence
	reader, err := OpenReadOnly(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.EnableGossipDeltas(ctx); err == nil {
		t.Error("read-only store enabled gossip")
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenGossip(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EnableGossipDeltas(ctx); err != nil {
		t.Fatal(err)
	}
	page(cursor, 0)
	s.state.SetMaxIdleConns(0)
	exec(`UPDATE alert_state SET snapshot = '{}';
		INSERT INTO alert_state VALUES ('a', 3, '{"active":true}')
			ON CONFLICT(fingerprint) DO UPDATE SET snapshot = excluded.snapshot;
		UPDATE incident_decisions SET is_latest = 0 WHERE is_latest;
		INSERT INTO incident_decisions VALUES (3,'a','active',3,1,'test','{"new":true}',12);
		DELETE FROM incident_decisions WHERE NOT is_latest`)
	changed := page(cursor, 2)
	if changed[0].Snapshot != `{"active":true}` || changed[1].Snapshot != `{"new":true}` {
		t.Fatal(changed)
	}
	page(0, 2)
	cursor = changed[1].Sequence
	exec(`DELETE FROM alert_state; DELETE FROM incident_decisions`)
	page(0, 0)
	exec(`INSERT INTO alert_state VALUES ('b', NULL, '{}')`)
	cursor = page(cursor, 1)[0].Sequence
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE alert_state SET snapshot = '{"offline":true}'`)
	page(0, 0)
	if err := s.EnableGossipDeltas(ctx); err != nil {
		t.Fatal(err)
	}
	if got := page(cursor, 1)[0].Snapshot; got != `{"offline":true}` {
		t.Fatal(got)
	}
}

func TestGossipPageBounds(t *testing.T) {
	ctx := t.Context()
	s, err := OpenGossip(ctx, Config{SQLitePath: filepath.Join(t.TempDir(), "state.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if _, err := s.state.ExecContext(ctx, `WITH RECURSIVE n(i) AS (
		VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i < 129
	) INSERT INTO alert_state SELECT i, NULL, '{}' FROM n`); err != nil {
		t.Fatal(err)
	}
	for i, size := range []int{2 << 20, 2 << 20, 4 << 20, 2} {
		if _, err := s.state.ExecContext(ctx, `INSERT INTO alert_state VALUES (?, NULL, ?)`,
			200+i, `"`+strings.Repeat("x", size-2)+`"`); err != nil {
			t.Fatal(err)
		}
	}
	var cursor int64
	for _, want := range []int{128, 2, 1, 1, 1, 0} {
		rows, err := s.GossipPage(ctx, cursor)
		if err != nil || len(rows) != want {
			t.Fatalf("after %d: got %d rows, %v; want %d", cursor, len(rows), err, want)
		}
		for _, row := range rows {
			if row.Sequence <= cursor {
				t.Fatal("cursor did not advance")
			}
			cursor = row.Sequence
		}
	}
}
