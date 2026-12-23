# 0006. Persist current state and export significant changes

Status: Accepted

## Context

One process must survive a restart and continue processing while an optional
history destination is unavailable. Replayed writes may follow a successful
remote commit and a failed local acknowledgement.

## Decision

Use the same embedded Goose migration and sqlc queries over `database/sql`
for SQLite (modernc) and PostgreSQL (pgx). Use the PostgreSQL parser for
code generation and test the resulting queries on both engines. Store indexed
times as signed Unix nanoseconds and snapshots as JSON text. Reject times
outside the representable range. Keep logical identity, source labels,
occurrence history and versioned changes separate.

Serialize writes in this single-instance release. SQLite uses one connection,
immediate transactions, WAL and full synchronization. PostgreSQL takes a
transactional row lock on the metadata record. Sequence allocation in the
history transaction gives committed changes a stable order. Batches contain
at most 1,000 observations. The state row retains the latest closed period
to reject stale input. Renewals update state without appending journal rows.

Use UUIDv5 for occurrence IDs, derived from a fixed namespace, fingerprint
and normalized start. A random UUIDv7 cannot be recovered when a dropped
opening is followed by a late resolution. UUIDs are identifiers, not clocks.
The history writer applies only increasing revisions and resolves delayed
corrections against the matching historical period.

In split mode enqueue changes with the state transaction. Read a bounded
batch without holding a SQLite transaction over the network. Commit the
PostgreSQL batch before deleting local entries. Retry failures with capped
backoff and smaller batches. Expiry runs independently of export.

## Consequences

The 64 MiB default bounds pending payload bytes, not total file size. Reserve
the final quarter of the queue for lifecycle events over annotation updates.
Stop buffering near a 16 MiB free-space floor. Persist the drop count and
the earliest and latest affected observation times locally. This range is
conservative; it does not identify every missing record. Monitor real disk
usage separately: WAL, indexes and other writers can exhaust the disk.

State must remain writable. In split mode the two stores form a pair:
do not reuse a history database with another state store or switch modes
on the same data without migration. No cross-database snapshot is promised.
Multi-writer scaling, retention and data transfer are separate work.
