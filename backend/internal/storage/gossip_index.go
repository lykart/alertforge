package storage

import (
	"context"
	"errors"
)

type GossipRow struct {
	Sequence int64
	Kind     string
	Snapshot string
}

var errGossipStorage = errors.New("gossip deltas require standalone SQLite")

// OpenGossip preserves the local cursor across gossip writer restarts.
func OpenGossip(ctx context.Context, c Config) (*Store, error) {
	if c.SQLitePath == "" || c.PostgresDSN != "" {
		return nil, errGossipStorage
	}
	return openWriter(ctx, c, true)
}

// EnableGossipDeltas bootstraps a regular SQLite writer from current heads.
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

// Persistent triggers survive database/sql replacing its single connection.
// A regular writer removes them and keeps only the AUTOINCREMENT high-water mark.
func (s *Store) configureGossipIndex(ctx context.Context, enable bool) error {
	var table, triggers int
	err := s.state.QueryRowContext(ctx, `
		SELECT count(*) FILTER (WHERE name = 'gossip_index'),
		       count(*) FILTER (WHERE type = 'trigger' AND name GLOB 'gossip_index_*')
		FROM sqlite_schema`).Scan(&table, &triggers)
	if err != nil {
		return err
	}
	if (enable && table == 1 && triggers == 5) || (!enable && triggers == 0) {
		return nil
	}
	tx, err := s.state.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
		DROP TRIGGER IF EXISTS gossip_index_alert_insert;
		DROP TRIGGER IF EXISTS gossip_index_alert_update;
		DROP TRIGGER IF EXISTS gossip_index_alert_delete;
		DROP TRIGGER IF EXISTS gossip_index_incident_insert;
		DROP TRIGGER IF EXISTS gossip_index_incident_delete;
		CREATE TABLE IF NOT EXISTS gossip_index (
			sequence INTEGER PRIMARY KEY AUTOINCREMENT,
			kind TEXT NOT NULL,
			id TEXT NOT NULL,
			UNIQUE(kind, id)
		);
		DELETE FROM gossip_index;`); err != nil {
		return err
	}
	if enable {
		if _, err := tx.ExecContext(ctx, gossipBootstrap); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const gossipBootstrap = `
INSERT INTO gossip_index(kind, id) SELECT 'alert', fingerprint FROM alert_state;
INSERT INTO gossip_index(kind, id) SELECT 'incident', incident_id FROM incident_decisions WHERE is_latest;

CREATE TRIGGER gossip_index_alert_insert AFTER INSERT ON alert_state BEGIN
	INSERT INTO gossip_index(kind, id) VALUES ('alert', NEW.fingerprint);
END;
CREATE TRIGGER gossip_index_alert_update AFTER UPDATE ON alert_state BEGIN
	DELETE FROM gossip_index WHERE kind = 'alert' AND id = OLD.fingerprint;
	INSERT INTO gossip_index(kind, id) VALUES ('alert', NEW.fingerprint);
END;
CREATE TRIGGER gossip_index_alert_delete AFTER DELETE ON alert_state BEGIN
	DELETE FROM gossip_index WHERE kind = 'alert' AND id = OLD.fingerprint;
END;
CREATE TRIGGER gossip_index_incident_insert AFTER INSERT ON incident_decisions WHEN NEW.is_latest BEGIN
	INSERT OR REPLACE INTO gossip_index(kind, id) VALUES ('incident', NEW.incident_id);
END;
CREATE TRIGGER gossip_index_incident_delete AFTER DELETE ON incident_decisions WHEN OLD.is_latest BEGIN
	DELETE FROM gossip_index WHERE kind = 'incident' AND id = OLD.incident_id;
END;`

// GossipPage returns current snapshots in local change order. Start at zero
// and resume after the last returned sequence, even for a short page.
func (s *Store) GossipPage(ctx context.Context, after int64) ([]GossipRow, error) {
	if s.stateDir == "" || s.history != s.state {
		return nil, errGossipStorage
	}
	rows, err := s.state.QueryContext(ctx, `
		SELECT g.sequence, g.kind, CASE g.kind
			WHEN 'alert' THEN (SELECT snapshot FROM alert_state WHERE fingerprint = g.id)
			WHEN 'incident' THEN (SELECT snapshot FROM incident_decisions WHERE incident_id = g.id AND is_latest)
		END
		FROM gossip_index g WHERE g.sequence > ? ORDER BY g.sequence LIMIT 128`, after)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var page []GossipRow
	const budget = 3 << 20
	size := 0
	for rows.Next() {
		var row GossipRow
		if err := rows.Scan(&row.Sequence, &row.Kind, &row.Snapshot); err != nil {
			return nil, err
		}
		if len(page) > 0 && size+len(row.Snapshot) > budget {
			break
		}
		page = append(page, row)
		size += len(row.Snapshot)
		if size >= budget {
			break
		}
	}
	return page, rows.Err()
}
