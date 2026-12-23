# 0010. Bound history independently of live state

Status: Accepted

## Context

Renewals, late corrections and split-store retries make start time a poor
retention clock. An alert opened months ago can still be active today.

## Decision

Use the UTC observation time of journal changes. Keep all changes in the
detail window and the last preceding snapshot in sequence order per period.
Remove an older terminal snapshot only when it is the sole remaining change
and strictly older than the longer occurrence window. Delete the occurrence
and any orphaned history identity atomically with that final change.

Run cleanup after one minute and then every minute, with up to 100 journal
rows per transaction. Yield for a second between full batches. Back off to
smaller batches on failures. Skip a split-store pass when pending work is
observed. Never hold a SQLite transaction over a remote request.

Filter annotations before reducing input. Select identities deterministically
using the fingerprint so consecutive heartbeats do not toggle sampling.

## Consequences

The latest state row, even when closed, is the stale-input guard. It is not
subject to history retention. Active history and a baseline can outlive
both windows. An old correction may create a new historical record after
retirement. Replay before the retained baseline cannot be reconstructed.
These limits do not bound state cardinality or physical database size.
Freed pages, WAL and backups require separate capacity planning.
