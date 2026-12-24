# 0040. Start public migrations at schema 1

Status: Accepted

## Context

Eight development migrations preceded the first public release. The last
preview and the release have the same tables, constraints and indexes.

## Decision

Use `00001_initial.sql` for new installations. Future changes start at 2.
Do not install preview migrations or run their audit backfill at startup.
An offline conversion for the final development schema changes only
`storage_meta.schema_version` and the Goose ledger. It does not change the
independently versioned alert journal or application sequence counters.

## Consequences

Fresh databases and converted stores use the same schema. The preview
binary must only be restarted on a matching backup. A hybrid conversion
requires stopping writers, draining the export queue and backing up both
stores. The two transactions cannot commit atomically across engines.
Earlier development schemas are unsupported.
