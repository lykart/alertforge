-- +goose Up
CREATE INDEX alert_change_age ON alert_changes (observed_ns, seq);
UPDATE storage_meta SET schema_version = 2 WHERE singleton = 1;

-- +goose Down
DROP INDEX alert_change_age;
UPDATE storage_meta SET schema_version = 1 WHERE singleton = 1;
