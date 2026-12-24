-- +goose Up
-- migrateAudit runs this DDL and imports silence revisions in one transaction.
CREATE TABLE admin_audit (
    seq BIGINT PRIMARY KEY,
    at_ns BIGINT NOT NULL,
    actor TEXT NOT NULL,
    action TEXT NOT NULL,
    resource TEXT NOT NULL,
    revision BIGINT NOT NULL
);
UPDATE storage_meta SET schema_version = 8 WHERE singleton = 1;

-- +goose Down
DROP TABLE admin_audit;
UPDATE storage_meta SET schema_version = 7 WHERE singleton = 1;
