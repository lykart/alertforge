# 0009. Read history separately from operational state

Status: Accepted

## Context

Hybrid deployments may be ahead of their exported history. A query against
an unreachable database must not look like a successful empty result.

## Decision

Read occurrences and changes from history, and aggregate observed sources
from current state. Expose pending bytes and the global drop interval with
each successful response. A failed history probe returns 503 for history
resources but does not prevent reading local sources. No database transaction
spans both pools. No heartbeat overlay is applied to historical snapshots.

Use the main listener for reads. The API policy grants access to the entire
dataset. Reader IDs identify credentials, not source filters. Distinct bearer
policies cannot reuse ingestion tokens. Explicitly sharing a default policy
grants both capabilities.

Use exclusive keyset cursors scoped to a route and its filters. Cursors are
positions, not permissions. Sort tied starts by occurrence ID. Read one
extra result to detect continuation. Apply label and status predicates in
Go over bounded SQL batches to preserve exact JSON string semantics across
engines. Limit concurrent reads to two and database work to five seconds.

## Consequences

Sparse label matches can require scanning many records. Narrow the start
interval and source first. Pagination is not a frozen export. Each response
samples availability and backlog independently of its data. A missing ID
may still be in the local queue. A source's last observation is evidence
of input, not a health probe of the sender.
