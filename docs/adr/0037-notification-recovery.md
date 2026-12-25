# 0037. Bound live recovery and remember unopened subjects

Status: Accepted

## Context

The routing checkpoint records plans. A short receiver outage can exhaust
six attempts before a long repeat interval. A group can then close without
any successful firing notification.

## Decision

Extend the exponential backoff of a retryable live firing job by two
attempts. Reuse its ID, FIFO position, lease fencing, Gossip receipt key
and bounded history. Never create recovery jobs or reset the budget on
heartbeats. Stop on permanent failure, obsolescence or exhaustion.

Keep a sparse State adapter checkpoint per group of unopened subjects by
receiver and integration. Create markers with the first plan, clear them
on acceptance or possible acceptance, and discard them with group membership
or a configuration reset. Filter resolved members before queue admission.
The same State writer transaction handles the outbox and the markers.
This keeps evidence independent of terminal-job retention. Missing evidence
is not proof of failure.

## Consequences

Recovery can block later jobs for the same endpoint longer. Capacity
remains bounded by the active queue and per-job attempt reserve. Markers
add separate State storage proportional to outstanding subject/integration
pairs. Each replica decides locally: a receipt must be observed before
cancellation to count. Partitions, transport ambiguity and crashes can
still cause duplicates, missed closures or a resolution without a visible
opening. Neither indefinite retry nor global acknowledgement is provided.
