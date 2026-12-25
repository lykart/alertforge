# Discrete events

Use events for immutable observations, such as a batch of rejected requests.
Use alerts for conditions with firing and resolved states. The two inputs
have separate identities and lifecycles.

## Submit

`POST /api/v1/events` uses `auth.ingest` on the ingestion listener. The
principal determines the source. Give regional senders independent IDs if
they reuse external IDs. For a local anonymous development server:

```sh
at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
curl -fsS http://127.0.0.1:9093/api/v1/events \
  -H 'Content-Type: application/json' \
  -d "{\"events\":[{\"id\":\"batch-$at\",\"type\":\"request.rejected\",\"occurredAt\":\"$at\",\"weight\":570,\"distinctKey\":\"node-1\",\"labels\":{\"region\":\"east\"}}]}"
```

This adds one event with weight 570. Retry with the same ID and timestamp:
the reply changes from `{"accepted":1,"duplicates":0}` to
`{"accepted":0,"duplicates":1}`. Reusing the same source, type and ID
with changed content returns 409 and rolls back the entire batch.
Retry a 503 with unchanged content, including after a lost response.

Use UTF-8 JSON, at most 2 MiB and 1,000 records. `id` is nonempty and
at most 256 bytes. `type` starts with an ASCII letter or digit and may
include letters, digits, dot, underscore and hyphen (64 bytes total).
`occurredAt` is RFC 3339, no later than server time, within the last
730 UTC days including today. `weight` defaults to 1 (1–1,000,000,000).
`distinctKey` is optional, at most 256 bytes. Empty keys are not counted.
Only hashes are kept for counting. Labels are visible to readers; use at
most 32 string pairs (128 bytes per name, 1,024 per value). `source` is
reserved. Do not put credentials in IDs or labels.

## Read

Open **Events** or `GET /api/v1/events` with `auth.api`. Use `source`,
`type`, `from` (inclusive UTC date) and `to` (exclusive UTC date).
The default window spans seven days including today; maximum 90 days.
Records are newest committed first, 20 per page (`limit` 1–100).
Pass `next` as `before`. Daily totals cover the full filter, independent
of pagination. Each UTC day, source and type has a record count, weight
sum and distinct key count. `capped: true` means more than 256 keys.
The report flags truncation beyond 500 daily groups or 200 sources.

Only `source` filters freshness. Each committed request, including a retry
or `{"heartbeat":true}`, updates last contact. Last event time is the
maximum occurrence time seen. Set top-level `event_stale_after: 5m`
(default; whole seconds from 1s to 720h). Stale means missing traffic;
fresh means recent contact. Neither indicates recovery.

In hybrid mode State keeps freshness available while History is offline.
`history.pendingBytes` and `history.dropped` describe the shared buffer.
Queued events appear after export. Full buffers reject new events with
503. See [the storage decision](../adr/0022-discrete-events.md).
