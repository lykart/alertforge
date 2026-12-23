-- +goose Up
ALTER TABLE storage_meta ADD COLUMN last_decision BIGINT NOT NULL DEFAULT 0;

CREATE TABLE incident_decisions (
    seq BIGINT PRIMARY KEY NOT NULL,
    incident_id TEXT NOT NULL,
    state TEXT NOT NULL,
    updated_ns BIGINT NOT NULL,
    is_latest BOOLEAN NOT NULL,
    reason TEXT NOT NULL,
    snapshot TEXT NOT NULL,
    size_bytes BIGINT NOT NULL CHECK (size_bytes > 0)
);
CREATE UNIQUE INDEX incident_head ON incident_decisions (incident_id) WHERE is_latest;
CREATE INDEX incident_page ON incident_decisions (seq) WHERE is_latest;
CREATE INDEX incident_state ON incident_decisions (state, seq) WHERE is_latest;
CREATE INDEX incident_timeline ON incident_decisions (incident_id, seq);
CREATE INDEX incident_retention ON incident_decisions (updated_ns, seq) WHERE is_latest AND state = 'resolved';
UPDATE storage_meta SET schema_version = 3 WHERE singleton = 1;

-- +goose Down
DROP TABLE incident_decisions;
ALTER TABLE storage_meta DROP COLUMN last_decision;
UPDATE storage_meta SET schema_version = 2 WHERE singleton = 1;
