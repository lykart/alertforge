-- +goose Up
ALTER TABLE notification_checkpoint ADD COLUMN suppression_ns BIGINT NOT NULL DEFAULT 0;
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
UPDATE storage_meta SET schema_version = 5 WHERE singleton = 1;

-- +goose Down
ALTER TABLE notification_checkpoint DROP COLUMN suppression_ns;
DROP TABLE silence_revisions;
UPDATE storage_meta SET schema_version = 4 WHERE singleton = 1;
