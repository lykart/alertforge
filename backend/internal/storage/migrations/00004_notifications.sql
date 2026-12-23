-- +goose Up
ALTER TABLE storage_meta ADD COLUMN last_notification BIGINT NOT NULL DEFAULT 0;

CREATE TABLE notification_checkpoint (
    singleton INTEGER PRIMARY KEY,
    snapshot TEXT NOT NULL,
    next_ns BIGINT NOT NULL DEFAULT 0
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
UPDATE storage_meta SET schema_version = 4 WHERE singleton = 1;

-- +goose Down
DROP TABLE notifications;
DROP TABLE notification_checkpoint;
ALTER TABLE storage_meta DROP COLUMN last_notification;
UPDATE storage_meta SET schema_version = 3 WHERE singleton = 1;
