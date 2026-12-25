-- name: State :one
SELECT snapshot FROM alert_state WHERE fingerprint = $1;

-- name: EventDigest :one
SELECT digest FROM event_receipts WHERE source_id = $1 AND event_type = $2 AND external_id = $3;

-- name: SaveEventReceipt :exec
INSERT INTO event_receipts (source_id, event_type, external_id, digest, occurred_ns)
VALUES ($1, $2, $3, $4, $5);

-- name: TouchEventSource :exec
INSERT INTO event_sources (source_id, seen_ns, event_ns) VALUES ($1, $2, $3)
ON CONFLICT (source_id) DO UPDATE SET
    seen_ns = CASE WHEN excluded.seen_ns > event_sources.seen_ns THEN excluded.seen_ns ELSE event_sources.seen_ns END,
    event_ns = CASE WHEN event_sources.event_ns IS NULL OR excluded.event_ns > event_sources.event_ns THEN excluded.event_ns ELSE event_sources.event_ns END;

-- name: AddEvent :execrows
INSERT INTO event_log (seq, source_id, event_type, external_id, occurred_ns, observed_ns, weight, labels)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (source_id, event_type, external_id) DO NOTHING;

-- name: EventDay :one
SELECT * FROM event_daily WHERE day_utc = $1 AND source_id = $2 AND event_type = $3;

-- name: SaveEventDay :exec
INSERT INTO event_daily (day_utc, source_id, event_type, total, weight, distinct_count, capped, hashes)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (day_utc, source_id, event_type) DO UPDATE SET total = excluded.total,
weight = excluded.weight, distinct_count = excluded.distinct_count, capped = excluded.capped, hashes = excluded.hashes;

-- name: EventSources :many
SELECT * FROM event_sources WHERE source_id = $1 OR $1 = '' ORDER BY source_id LIMIT 201;

-- name: EventRows :many
SELECT * FROM event_log WHERE occurred_ns >= $1 AND occurred_ns < $2
AND (source_id = $3 OR $3 = '') AND (event_type = $4 OR $4 = '') AND seq < $5
ORDER BY seq DESC LIMIT $6;

-- name: EventDays :many
SELECT day_utc, source_id, event_type, total, weight, distinct_count, capped FROM event_daily
WHERE day_utc >= $1 AND day_utc < $2 AND (source_id = $3 OR $3 = '') AND (event_type = $4 OR $4 = '')
ORDER BY day_utc DESC, source_id, event_type LIMIT 501;

-- name: PruneEventReceipts :execrows
DELETE FROM event_receipts WHERE (source_id,event_type,external_id) IN (
    SELECT r.source_id,r.event_type,r.external_id FROM event_receipts r WHERE r.occurred_ns < $1 ORDER BY r.occurred_ns LIMIT $2
);

-- name: PruneEvents :execrows
DELETE FROM event_log WHERE seq IN (
    SELECT e.seq FROM event_log e WHERE e.occurred_ns < $1 ORDER BY e.occurred_ns LIMIT $2
);

-- name: PruneEventDays :execrows
DELETE FROM event_daily WHERE (day_utc,source_id,event_type) IN (
    SELECT d.day_utc,d.source_id,d.event_type FROM event_daily d WHERE d.day_utc < $1 ORDER BY d.day_utc LIMIT $2
);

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

-- name: AdapterCheckpoint :one
SELECT snapshot FROM adapter_checkpoints WHERE adapter = $1;

-- name: SaveAdapterCheckpoint :exec
INSERT INTO adapter_checkpoints (adapter, snapshot) VALUES ($1, $2)
ON CONFLICT (adapter) DO UPDATE SET snapshot = excluded.snapshot;

-- name: RoutingCheckpoint :one
SELECT snapshot, next_ns, suppression_ns FROM notification_checkpoint WHERE singleton = 1;

-- name: SuppressionDue :one
SELECT EXISTS(SELECT 1 FROM notification_checkpoint WHERE singleton = 1 AND suppression_ns <> 0 AND suppression_ns <= $1);

-- name: RoutingDue :one
SELECT EXISTS(SELECT 1 FROM notification_checkpoint WHERE singleton = 1 AND next_ns <> 0 AND next_ns <= $1);

-- name: SaveRoutingCheckpoint :exec
INSERT INTO notification_checkpoint (singleton, snapshot, next_ns, suppression_ns) VALUES (1, $1, $2, $3)
ON CONFLICT (singleton) DO UPDATE SET snapshot = excluded.snapshot, next_ns = excluded.next_ns, suppression_ns = excluded.suppression_ns;

-- name: RoutingAlerts :many
SELECT deadline_ns, fingerprint, snapshot FROM alert_state
WHERE deadline_ns IS NOT NULL AND deadline_ns < 9223372036854775807
AND (deadline_ns, fingerprint) > (CAST(sqlc.arg(after_ns) AS BIGINT), COALESCE(CAST(sqlc.arg(after_key) AS TEXT), ''))
ORDER BY deadline_ns, fingerprint LIMIT sqlc.arg(page_size);

-- name: RoutingIncidents :many
SELECT seq, snapshot FROM incident_decisions WHERE is_latest AND state <> 'resolved' AND seq > $1
ORDER BY seq LIMIT $2;

-- name: ResetNotifications :exec
UPDATE notifications SET status = 'obsolete', updated_ns = $1
WHERE status IN ('pending', 'retry', 'sending');

-- name: InvalidateNotifications :exec
UPDATE notifications SET status = 'obsolete', updated_ns = $1
WHERE group_id = $2 AND status IN ('pending', 'retry', 'sending');

-- name: ActiveGroupNotifications :many
SELECT snapshot FROM notifications WHERE group_id = $1 AND status IN ('pending', 'retry', 'sending');

-- name: NextNotification :one
UPDATE storage_meta SET last_notification = last_notification + 1 WHERE singleton = 1 RETURNING last_notification;

-- name: InsertNotification :exec
INSERT INTO notifications (seq, id, group_id, status, updated_ns, due_ns, snapshot, size_bytes)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (id) DO NOTHING;

-- name: NotificationUsage :one
SELECT COUNT(*) AS jobs, CAST(COALESCE(SUM(size_bytes), 0) AS BIGINT) AS bytes
FROM notifications WHERE status IN ('pending', 'retry', 'sending');

-- name: SendingNotification :one
SELECT * FROM notifications WHERE id = $1 AND status = 'sending' AND attempts = $2;

-- name: UpdateNotification :exec
UPDATE notifications SET status = $1, updated_ns = $2, due_ns = $3, attempts = $4, snapshot = $5
WHERE seq = $6;

-- name: Notifications :many
SELECT * FROM notifications WHERE seq <= $1 AND (status = $2 OR $2 = '')
ORDER BY seq DESC LIMIT $3;

-- name: PruneNotifications :execrows
DELETE FROM notifications WHERE seq IN (
    SELECT n.seq FROM notifications n WHERE n.updated_ns < $1
    AND n.status IN ('shadow', 'delivered', 'failed', 'obsolete')
    ORDER BY n.updated_ns, n.seq LIMIT $2
);

-- name: SilenceHead :one
SELECT snapshot FROM silence_revisions WHERE id = $1 AND is_latest;

-- name: SilenceAudit :many
SELECT snapshot FROM silence_revisions WHERE id = $1 ORDER BY revision DESC LIMIT 500;

-- name: SilenceHeads :many
SELECT snapshot FROM silence_revisions WHERE is_latest
ORDER BY CASE WHEN NOT expired AND end_ns > $1 THEN 0 ELSE 1 END, end_ns DESC, id
LIMIT 500;

-- name: PlannedSilences :many
SELECT snapshot FROM silence_revisions WHERE is_latest AND NOT expired AND end_ns > $1
ORDER BY end_ns DESC, id;

-- name: CountPlannedSilences :one
SELECT COUNT(*) FROM silence_revisions WHERE is_latest AND NOT expired AND end_ns > $1;

-- name: SupersedeSilence :execrows
UPDATE silence_revisions SET is_latest = FALSE WHERE id = $1 AND revision = $2 AND is_latest;

-- name: InsertSilence :exec
INSERT INTO silence_revisions (id, revision, expired, end_ns, snapshot)
VALUES ($1, $2, $3, $4, $5);

-- name: InsertAdminAudit :exec
INSERT INTO admin_audit (seq, at_ns, actor, action, resource, revision)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListAdminAudit :many
SELECT * FROM admin_audit WHERE seq <= sqlc.arg(seq)
AND (CAST(sqlc.arg(all_events) AS BOOLEAN) OR action IN ('silence.create', 'silence.update', 'silence.expire'))
ORDER BY seq DESC LIMIT sqlc.arg(page_size);
