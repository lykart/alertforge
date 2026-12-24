-- Offline only, after backing up both stores. Stop on the first SQL error.
BEGIN;
CREATE TEMP TABLE preview_guard (ok INTEGER NOT NULL CHECK (ok = 1));
INSERT INTO preview_guard SELECT CASE WHEN
    (SELECT COUNT(*) FROM storage_meta WHERE singleton = 1 AND schema_version = 8 AND pending_bytes = 0) = 1
    AND NOT EXISTS (SELECT 1 FROM history_outbox)
    AND (SELECT COUNT(*) FROM goose_db_version) = 9
    AND (SELECT COUNT(DISTINCT version_id) FROM goose_db_version WHERE is_applied AND version_id BETWEEN 0 AND 8) = 9
    AND NOT EXISTS (SELECT 1 FROM admin_audit WHERE revision IS NULL)
    THEN 1 ELSE 0 END;
UPDATE storage_meta SET schema_version = 1 WHERE singleton = 1 AND schema_version = 8;
DELETE FROM goose_db_version WHERE version_id BETWEEN 2 AND 8;
INSERT INTO preview_guard SELECT CASE WHEN
    (SELECT schema_version FROM storage_meta WHERE singleton = 1) = 1
    AND (SELECT COUNT(*) FROM goose_db_version) = 2
    THEN 1 ELSE 0 END;
DROP TABLE preview_guard;
COMMIT;
