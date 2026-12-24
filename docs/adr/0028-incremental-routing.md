# 0028. Reuse group membership between routing deadlines

Status: Accepted

Retain the transactional checkpoint and outbox from ADR 0017. Extending an
active lease without changing delivery inputs only requires a due-time
check. The old wake-up can be early but cannot miss the new expiry. A
lapsed lease, generator change or content update requires evaluation.

For batches consisting entirely of new firing identities, reuse existing
memberships when the checkpoint is current, active counts agree and there
is no cross-subject suppression or incident dependency. Check input bytes
in the database and evaluate routing expressions only for additions.
Rebuild from State for live sends requiring previous payloads, expired
timers, changed configuration or incompatible checkpoints. The membership
count is optional; a checkpoint without it triggers full evaluation.

This still reads and serializes the group checkpoint. Large initial loads
are more expensive than renewals. Bound active snapshots independently
from historical replay and keep delivery queue limits separate. Reuse
SQLite statements within a transaction; retain FULL synchronous writes.
