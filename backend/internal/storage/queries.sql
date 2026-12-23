-- name: State :one
SELECT snapshot FROM alert_state WHERE fingerprint = $1;

-- name: SaveState :exec
INSERT INTO alert_state (fingerprint, deadline_ns, snapshot) VALUES ($1, $2, $3)
ON CONFLICT (fingerprint) DO UPDATE SET deadline_ns = excluded.deadline_ns, snapshot = excluded.snapshot;

-- name: Due :many
SELECT snapshot FROM alert_state WHERE deadline_ns <= $1 ORDER BY deadline_ns, fingerprint LIMIT $2;

-- name: NextSequence :one
UPDATE storage_meta SET last_sequence = last_sequence + 1 WHERE singleton = 1 RETURNING last_sequence;

-- name: SaveIdentity :exec
INSERT INTO alert_identities (fingerprint, source_id, labels) VALUES ($1, $2, $3)
ON CONFLICT (fingerprint) DO NOTHING;

-- name: Historical :one
SELECT id, snapshot FROM alert_occurrences WHERE fingerprint = $1 AND start_ns = $2;

-- name: SaveOccurrence :execrows
INSERT INTO alert_occurrences (id, fingerprint, start_ns, revision, snapshot) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (id) DO UPDATE SET revision = excluded.revision, snapshot = excluded.snapshot
WHERE alert_occurrences.revision < excluded.revision;

-- name: AppendChange :exec
INSERT INTO alert_changes (seq, occurrence_id, revision, kind, observed_ns, schema_version, snapshot)
VALUES ($1, $2, $3, $4, $5, 1, $6);

-- name: Timeline :many
SELECT c.seq, c.kind, c.observed_ns, c.schema_version, c.snapshot, i.source_id, i.labels
FROM alert_changes c
JOIN alert_occurrences o ON o.id = c.occurrence_id
JOIN alert_identities i ON i.fingerprint = o.fingerprint
WHERE c.occurrence_id = $1 AND c.seq > $2 ORDER BY c.seq LIMIT $3;

-- name: Buffer :one
SELECT pending_bytes, dropped, first_gap_ns, last_gap_ns FROM storage_meta WHERE singleton = 1;

-- name: AddBytes :exec
UPDATE storage_meta SET pending_bytes = pending_bytes + $1 WHERE singleton = 1;

-- name: RecordGap :exec
UPDATE storage_meta SET dropped = dropped + 1,
first_gap_ns = CASE WHEN first_gap_ns < $1 THEN first_gap_ns ELSE $1 END,
last_gap_ns = CASE WHEN last_gap_ns > $1 THEN last_gap_ns ELSE $1 END WHERE singleton = 1;

-- name: Enqueue :exec
INSERT INTO history_outbox (seq, payload, size_bytes) VALUES ($1, $2, $3);

-- name: Pending :many
SELECT seq, payload, size_bytes FROM history_outbox ORDER BY seq LIMIT $1;

-- name: Acknowledge :execrows
DELETE FROM history_outbox WHERE seq = $1;

-- name: PruneChanges :execrows
DELETE FROM alert_changes WHERE seq IN (
    SELECT c.seq FROM alert_changes c
    WHERE c.observed_ns < $1 AND EXISTS (
        SELECT 1 FROM alert_changes n WHERE n.occurrence_id = c.occurrence_id
        AND n.seq > c.seq AND n.observed_ns < $1
    )
    ORDER BY c.observed_ns, c.seq LIMIT $2
);

-- name: PruneTerminals :many
DELETE FROM alert_changes WHERE seq IN (
    SELECT c.seq FROM alert_changes c
    WHERE c.observed_ns < $1 AND c.kind IN ('closed', 'corrected', 'expired', 'superseded')
    AND NOT EXISTS (
        SELECT 1 FROM alert_changes n WHERE n.occurrence_id = c.occurrence_id AND n.seq <> c.seq
    )
    ORDER BY c.observed_ns, c.seq LIMIT $2
) RETURNING occurrence_id;

-- name: PruneOccurrence :one
DELETE FROM alert_occurrences WHERE id = $1 RETURNING fingerprint;

-- name: PruneIdentity :exec
DELETE FROM alert_identities WHERE alert_identities.fingerprint = $1
AND NOT EXISTS (SELECT 1 FROM alert_occurrences o WHERE o.fingerprint = alert_identities.fingerprint);

-- name: NextDecision :one
UPDATE storage_meta SET last_decision = last_decision + 1 WHERE singleton = 1 RETURNING last_decision;

-- name: SupersedeDecision :exec
UPDATE incident_decisions SET is_latest = FALSE WHERE incident_id = $1 AND is_latest;

-- name: AppendDecision :exec
INSERT INTO incident_decisions (seq, incident_id, state, updated_ns, is_latest, reason, snapshot, size_bytes)
VALUES ($1, $2, $3, $4, TRUE, $5, $6, $7);

-- name: OpenIncidentBytes :one
SELECT CAST(COALESCE(SUM(size_bytes), 0) AS BIGINT) FROM incident_decisions
WHERE is_latest AND state <> 'resolved';

-- name: PruneDecisions :execrows
DELETE FROM incident_decisions WHERE seq IN (
    SELECT d.seq FROM incident_decisions h
    JOIN incident_decisions d ON d.incident_id = h.incident_id
    WHERE h.is_latest AND h.state = 'resolved' AND h.updated_ns < $1
    ORDER BY h.updated_ns, h.seq, d.seq LIMIT $2
);
