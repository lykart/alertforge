-- +goose Up
CREATE TABLE storage_meta (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    schema_version INTEGER NOT NULL,
    last_sequence BIGINT NOT NULL DEFAULT 0,
    pending_bytes BIGINT NOT NULL DEFAULT 0 CHECK (pending_bytes >= 0),
    dropped BIGINT NOT NULL DEFAULT 0,
    first_gap_ns BIGINT,
    last_gap_ns BIGINT,
    last_decision BIGINT NOT NULL DEFAULT 0,
    last_notification BIGINT NOT NULL DEFAULT 0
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
CREATE INDEX alert_change_age ON alert_changes (observed_ns, seq);

CREATE TABLE history_outbox (
    seq BIGINT PRIMARY KEY NOT NULL,
    payload TEXT NOT NULL,
    size_bytes BIGINT NOT NULL CHECK (size_bytes > 0)
);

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

CREATE TABLE notification_checkpoint (
    singleton INTEGER PRIMARY KEY,
    snapshot TEXT NOT NULL,
    next_ns BIGINT NOT NULL DEFAULT 0,
    suppression_ns BIGINT NOT NULL DEFAULT 0
);

CREATE TABLE notifications (
    seq BIGINT PRIMARY KEY NOT NULL,
    id TEXT NOT NULL UNIQUE,
    group_id TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('pending', 'retry', 'sending', 'shadow', 'delivered', 'failed', 'obsolete')),
    updated_ns BIGINT NOT NULL,
    due_ns BIGINT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    snapshot TEXT NOT NULL,
    size_bytes BIGINT NOT NULL CHECK (size_bytes > 0)
);
CREATE INDEX notification_due ON notifications (due_ns, seq) WHERE status IN ('pending', 'retry', 'sending');
CREATE INDEX notification_group ON notifications (group_id, size_bytes) WHERE status IN ('pending', 'retry', 'sending');
CREATE INDEX notification_page ON notifications (status, seq);
CREATE INDEX notification_retention ON notifications (updated_ns, seq) WHERE status IN ('shadow', 'delivered', 'failed', 'obsolete');

CREATE TABLE silence_revisions (
    id TEXT NOT NULL,
    revision BIGINT NOT NULL CHECK (revision BETWEEN 1 AND 500),
    is_latest BOOLEAN NOT NULL DEFAULT TRUE,
    expired BOOLEAN NOT NULL,
    end_ns BIGINT NOT NULL,
    snapshot TEXT NOT NULL,
    PRIMARY KEY (id, revision)
);
CREATE UNIQUE INDEX silence_head ON silence_revisions (id) WHERE is_latest;
CREATE INDEX silence_deadline ON silence_revisions (end_ns, id) WHERE is_latest AND NOT expired;

CREATE TABLE adapter_checkpoints (
    adapter TEXT PRIMARY KEY,
    snapshot TEXT NOT NULL
);

CREATE TABLE event_receipts (
    source_id TEXT NOT NULL,
    event_type TEXT NOT NULL,
    external_id TEXT NOT NULL,
    digest TEXT NOT NULL,
    occurred_ns BIGINT NOT NULL,
    PRIMARY KEY (source_id, event_type, external_id)
);
CREATE INDEX event_receipt_age ON event_receipts (occurred_ns);

CREATE TABLE event_sources (
    source_id TEXT PRIMARY KEY,
    seen_ns BIGINT NOT NULL,
    event_ns BIGINT
);

CREATE TABLE event_log (
    seq BIGINT PRIMARY KEY,
    source_id TEXT NOT NULL,
    event_type TEXT NOT NULL,
    external_id TEXT NOT NULL,
    occurred_ns BIGINT NOT NULL,
    observed_ns BIGINT NOT NULL,
    weight BIGINT NOT NULL CHECK (weight > 0),
    labels TEXT NOT NULL,
    UNIQUE (source_id, event_type, external_id)
);
CREATE INDEX event_time ON event_log (occurred_ns, seq);
CREATE INDEX event_source_time ON event_log (source_id, event_type, occurred_ns);

CREATE TABLE event_daily (
    day_utc TEXT NOT NULL,
    source_id TEXT NOT NULL,
    event_type TEXT NOT NULL,
    total BIGINT NOT NULL,
    weight BIGINT NOT NULL,
    distinct_count INTEGER NOT NULL,
    capped BOOLEAN NOT NULL,
    hashes TEXT NOT NULL,
    PRIMARY KEY (day_utc, source_id, event_type)
);

CREATE TABLE admin_audit (
    seq BIGINT PRIMARY KEY,
    at_ns BIGINT NOT NULL,
    actor TEXT NOT NULL,
    action TEXT NOT NULL,
    resource TEXT NOT NULL,
    revision BIGINT NOT NULL
);

-- +goose Down
DROP TABLE admin_audit;
DROP TABLE event_daily;
DROP TABLE event_log;
DROP TABLE event_sources;
DROP TABLE event_receipts;
DROP TABLE adapter_checkpoints;
DROP TABLE silence_revisions;
DROP TABLE notifications;
DROP TABLE notification_checkpoint;
DROP TABLE incident_decisions;
DROP TABLE history_outbox;
DROP TABLE alert_changes;
DROP TABLE alert_occurrences;
DROP TABLE alert_identities;
DROP TABLE alert_state;
DROP TABLE storage_meta;
