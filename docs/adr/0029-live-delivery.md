# 0029. Preserve individual transitions through live group changes

Status: Accepted

## Context

Invalidating an entire outbox group on each membership change lost
pending firing notifications. Waiting for the group to empty also lost
the resolutions of members that left between two updates. A nonblocking
admission guard rejected most synchronized senders.

## Decision

The checkpoint tracks **planned** membership. The outbox separately tracks
each integration through acknowledgement. On a primary update, include
previously planned members that left, using their saved payload and a
resolution timestamp, unless muted or resolved delivery is disabled.
Remove stale firing members transactionally from queued snapshots. Fence
superseded claims and keep remaining work, including queued resolutions.
The FIFO boundary is group, receiver and integration. Allow four concurrent
claims, serialize each group during dispatch, protect mutable upstream
clients, and share receiver rate limits across workers. This revises
the immutable-job and serial-dispatch choices in ADR 0018.

Bound admission before reading request bodies. For standalone SQLite,
combine up to sixteen already waiting firing batches in one transaction
and evaluate their final state once. Retry them separately only after a
confirmed rollback. Keep FULL synchronous durability. Reuse an immutable
decoded checkpoint only on exact snapshot equality. Retain active live
payloads for incremental planning, recheck active counts, byte limits
and the earliest expiry in SQL, and rebuild on missing inputs or changed
dependencies. Defer excess independent due groups to the next pass.

## Consequences

Queued requests trade immediate rejection for bounded latency. Concurrent
observations can coalesce before routing. Caching increases resident memory
and live payloads count toward the checkpoint limit. A slow integration
can delay its own later updates. A transport already in flight cannot be
recalled; a superseded or lost acknowledgement can cause duplicate sends.
Group wait and group interval can coalesce short-lived observations.
