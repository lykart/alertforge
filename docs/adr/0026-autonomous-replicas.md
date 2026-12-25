# 0026. Prefer delivery availability on autonomous SQLite replicas

Status: Accepted

Use encrypted memberlist with an explicit cluster label and a shared
key for opt-in peer discovery, failure detection and state exchange.
This keeps a single deployable binary. A consensus log would require a
majority for new decisions. A broker would introduce a separate service
whose loss could interrupt coordination. Neither provides exactly-once
delivery to an external receiver after a lost acknowledgement.

Each node owns one SQLite database. Send alerts directly to all nodes.
Replicate silence heads and successful live notification receipts, not
SQLite pages, local sequence numbers or leases. Reconcile silence changes
and replan in one local transaction. Local revisions protect local edits;
they are not a cluster-wide compare-and-swap. Explicit expiry wins, then
update time, then canonical content. Keep local audit identity separate
from the display author.

Order peers by stable node name and stagger live sends. A node may deliver
alone. Lost coordination, divergent inputs or a delayed receiver can cause
duplicate sends. Receipts are checkpointed asynchronously. A local commit
is not an acknowledgement from a second node. Keep shared PostgreSQL as
the alternative for serialized state, shared history and worker election.
