-- +goose Up
CREATE TABLE adapter_checkpoints (
    adapter TEXT PRIMARY KEY,
    snapshot TEXT NOT NULL
);
UPDATE storage_meta SET schema_version = 6 WHERE singleton = 1;

-- +goose Down
DROP TABLE adapter_checkpoints;
UPDATE storage_meta SET schema_version = 5 WHERE singleton = 1;
