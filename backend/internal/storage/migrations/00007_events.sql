-- +goose Up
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
UPDATE storage_meta SET schema_version = 7 WHERE singleton = 1;

-- +goose Down
DROP TABLE event_daily;
DROP TABLE event_log;
DROP TABLE event_sources;
DROP TABLE event_receipts;
UPDATE storage_meta SET schema_version = 6 WHERE singleton = 1;
