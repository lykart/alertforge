# 0017. Commit notification work with operational State

Status: Accepted

## Context

History export can lag or drop records under pressure. Delivery needs
durable deadlines and must not retry an obsolete opening after resolution.

## Decision

Use the State writer transaction to reconcile a bounded snapshot of active
subjects with a versioned routing checkpoint. Persist each due decision
as a job, invalidating stale jobs in that same transaction. Use a unique
job ID and compare the attempt number and sending status on acknowledgement.
Commit a lease before invoking a sender outside the database transaction.

## Consequences

The planner shares routing logic with replay and requires no History reads.
Rebuilding groups costs work proportional to active inputs on each batch
and limits throughput. Capacity errors apply backpressure to writers.
The checkpoint records planned notifications, not receiver success.
After a crash, expiry of the lease permits another attempt. Receiver
acceptance and local acknowledgement cannot be atomic, so duplicates
remain possible. Shadow and local test modes exercise this boundary
before external receivers are enabled.
