-- +goose Up
CREATE TABLE storage_meta (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    schema_version INTEGER NOT NULL,
    last_sequence BIGINT NOT NULL DEFAULT 0,
    pending_bytes BIGINT NOT NULL DEFAULT 0 CHECK (pending_bytes >= 0),
    dropped BIGINT NOT NULL DEFAULT 0,
    first_gap_ns BIGINT,
    last_gap_ns BIGINT
);
INSERT INTO storage_meta (singleton, schema_version) VALUES (1, 1);

CREATE TABLE alert_state (
    fingerprint TEXT PRIMARY KEY NOT NULL,
    deadline_ns BIGINT,
    snapshot TEXT NOT NULL
);
CREATE INDEX alert_due ON alert_state (deadline_ns, fingerprint) WHERE deadline_ns IS NOT NULL;

CREATE TABLE alert_identities (
    fingerprint TEXT PRIMARY KEY NOT NULL,
    source_id TEXT NOT NULL,
    labels TEXT NOT NULL
);

CREATE TABLE alert_occurrences (
    id TEXT PRIMARY KEY NOT NULL,
    fingerprint TEXT NOT NULL REFERENCES alert_identities(fingerprint),
    start_ns BIGINT NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    snapshot TEXT NOT NULL,
    UNIQUE (fingerprint, start_ns)
);
CREATE INDEX alert_by_start ON alert_occurrences (start_ns, id);

CREATE TABLE alert_changes (
    seq BIGINT PRIMARY KEY NOT NULL,
    occurrence_id TEXT NOT NULL REFERENCES alert_occurrences(id),
    revision BIGINT NOT NULL,
    kind TEXT NOT NULL,
    observed_ns BIGINT NOT NULL,
    schema_version INTEGER NOT NULL,
    snapshot TEXT NOT NULL,
    UNIQUE (occurrence_id, revision)
);
CREATE INDEX alert_timeline ON alert_changes (occurrence_id, seq);

CREATE TABLE history_outbox (
    seq BIGINT PRIMARY KEY NOT NULL,
    payload TEXT NOT NULL,
    size_bytes BIGINT NOT NULL CHECK (size_bytes > 0)
);

-- +goose Down
DROP TABLE history_outbox;
DROP TABLE alert_changes;
DROP TABLE alert_occurrences;
DROP TABLE alert_identities;
DROP TABLE alert_state;
DROP TABLE storage_meta;
