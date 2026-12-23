# 0003. Record observed transitions for replay

Status: Accepted

## Context

Repeated updates are normal. Storing each heartbeat is expensive, while a
final state alone cannot explain a transition.

## Decision

Identify an alert by logical source and canonical labels. Track each active
period separately. Reject stale updates to newer periods. Persist renewed
validity in state and distinguish expiry from explicit resolution. Keep a
versioned journal of significant changes with source time, observation time,
application order and gaps. Make the same transition logic usable with an
explicit clock and isolated state.

## Consequences

Replay needs a starting state and recorded expiry transitions. It cannot
recover unseen inputs or arbitrary discarded heartbeat details. Default
retention targets 90 days for closed periods and 30 days for journal detail.
