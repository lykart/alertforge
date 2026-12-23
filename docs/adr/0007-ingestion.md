# 0007. Authenticate direct alert batches and infer missing starts atomically

Status: Accepted

## Context

Prometheus-compatible senders renew firing alerts and retry failed requests.
Some omit timestamps. A fresh start on every retry would split one period
into many. A label supplied by the sender cannot authenticate its origin.

## Decision

Enable the route only for configured sources. Derive the logical source
from one bearer credential, never from a label or query parameter. Validate
the full array against one observation time before applying it atomically.
Allow eight concurrent ingestion requests. Return 503 on saturation or
storage failure and 204 only after the state transaction commits.

Treat zero timestamps as absent. Infer a missing start under the state writer
lock. Reuse an unexpired firing period's start or open at observation time.
For a resolution, reuse the latest start if the end is not earlier; with
no state use the end as the start. Ignore stale observations whose period
cannot be inferred safely. Explicit starts follow ADR 0005.

## Consequences

Without explicit starts, a retry after expiry may open another period.
Senders should provide stable starts for accurate historical corrections.
An acknowledgement covers state, not asynchronous history delivery.
Ingestion counters include accepted retries and are not occurrence counts.
