# 0041. Initialize PostgreSQL from the writer

Status: Accepted

`serve` uses one application DSN by default. A writable PostgreSQL primary
with missing metadata or a supported older schema runs embedded migrations
before serving. Current schemas skip DDL and the migration lock. Read-only
commands never initialize storage. The offline preview conversion in
[0040](0040-initial-schema.md) remains explicit.

Goose checks and creates its ledger before taking its session lock.
Use a separate transaction-scoped advisory lock around the entire operation
so concurrent starts wait without polling or racing to create the ledger.
The guard uses a second connection from the existing pool during migration.
This serializes migrators, not application writers. Drain old versions before
incompatible upgrades. A dedicated application role owns its objects; sites
that restrict DDL can set `auto_migrate: false` on the PostgreSQL database
and pre-migrate with a separate role.

Hybrid History initializes in the export worker with its normal retry
policy. SQLite remains available during database outages; monitor History
health and the bounded export queue separately from readiness.
