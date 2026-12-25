# 0027. Replicate current alert and incident heads over encrypted TCP

Status: Accepted

Extend ADR 0026 to support senders behind a load balancer. Use the existing
encrypted memberlist stream and session-scoped cursors. Keep one SQLite
index entry per current alert or incident, maintained by triggers in the
same transaction as the head. This index is derived and is not part of
database transfer. A regular writer removes the triggers. A gossip writer
rebuilds missing entries when enabling the index.

Apply each page in a local transaction and replan once. Do not copy journal
sequences, worker leases or delivery jobs. Resolve alert conflicts by period,
explicit recovery, deadline, observation time and deterministic content.
Restrict incident exchange to matching policy versions; retain a terminal
record for displaced incident IDs. Replay is idempotent and a failed page
does not advance the cursor.

This trades intermediate history for bounded catch-up work. An acknowledgement
still means local persistence only. Independent replicas can temporarily
make different notification decisions, especially across a partition.
