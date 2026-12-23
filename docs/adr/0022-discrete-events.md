# 0022. Count immutable events separately from alert state

Status: Accepted

## Decision

Deduplicate by authenticated source, event type and external ID in State.
Reject conflicting content atomically. Store a receipt and the source's
last contact in the same transaction as the event or its outbox entry.
When the hybrid queue reaches its low-priority budget, reject the batch
so the sender can retry. Do not silently drop observations from a total.

History updates daily totals only on a successful new event insert. This
also covers a retry after a lost export acknowledgement. Use the UTC day
of occurrence, not arrival. Keep at most 256 distinct key hashes per
bucket and flag overflow rather than estimating cardinality.

## Consequences

Counts are exact within the retained window; late records can revise past
days. Summaries lag while History is unavailable. Raw normalized records,
receipts and daily rows share a 730-day window so no still-admissible retry
can increment an expired bucket. Source contact persists independently.
An event or heartbeat never changes an alert or incident lifecycle.
