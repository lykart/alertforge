# 0002. Separate operational state from history

Status: Accepted

## Context

A single-node installation should work without an external database.
An outage of an optional history database must not stop operational decisions.

## Decision

Support SQLite for both stores by default, PostgreSQL 17+ for both, or local
SQLite state with PostgreSQL history. Keep one transaction for co-located
data. For split storage, commit operational changes and an export outbox
locally before acknowledging input. Use stable IDs and revisions for
idempotent export. Keep everything needed for live decisions in state.

## Consequences

Split history is eventually consistent. Bound the backlog, reserve space for
state and surface lost history as gaps and metrics when capacity is exhausted.
Never discard pending notifications to reclaim history space. Loss of the
state store prevents durable acknowledgements, including in PostgreSQL-only
deployments. Both backends need shared contract tests and portable IDs for
future data migration. Shared storage alone does not provide application HA.
