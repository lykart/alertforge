# 0024. Elect a background worker group with PostgreSQL

Status: Accepted

All HTTP replicas can read and write the same PostgreSQL State. Retain the
metadata row lock for ordered journal allocation, incident decisions,
notification planning and silence revisions. Scaling HTTP processes does
not remove this serialization point. Changing it would require a replacement
for committed ordering and atomic cross-subject routing.

Use one PostgreSQL session advisory lock per metadata table. A dedicated
connection holds the lock without keeping a transaction or MVCC snapshot
open. Its backend PID travels with worker contexts. After obtaining the
writer row, each worker transaction checks that the session still owns the
lock. A transaction already inside the guard finishes before another writer
can enter. Stale contexts cannot start new work after session loss.
Discard the connection rather than returning a lock to the pool.

Elect the whole group to avoid multiplying poll frequency, missing-snapshot
counts, receiver concurrency and expensive periodic scans. HTTP webhooks
still apply on any replica. Session loss cancels work; notification
attempts retain their existing durable lease and ACK checks. External
systems cannot be fenced by the database: delivery remains at least once.
SQLite, including hybrid State, bypasses election.
