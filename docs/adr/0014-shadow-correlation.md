# 0014. Recompute bounded shadow groups from journal evidence

Status: Accepted

## Context

Operators need to reproduce a live grouping decision from recorded data.
Current state includes heartbeat renewals that do not appear in the journal.
History export can lag ingestion, and a policy edit can change the meaning
of a group key.

## Decision

Use one indexed history query over the longest configured window for each
evaluation. Pass the cutoff explicitly. Apply each rule's shorter window to
the latest snapshot per occurrence. Use observation time and journal sequence
for ordering. Preserve explicit terminal transitions and ignore heartbeat-only
renewals. Apply the same evaluator to live reads and historical cutoffs.

Scope IDs by effective policy version, rule, source and canonical grouping
labels. Omitting source scope requires an explicit opt-in. Isolate incomplete
keys by occurrence ID unless the policy explicitly skips them. Sort members
before numerical reduction so floating-point summation is reproducible.

## Consequences

Evaluation reads the entire bounded interval on each refresh. This avoids
an additional durable projection, replay cursor or background job and keeps
temporary policies off the ingestion path. A history outage makes correlation
unavailable; lag and gaps surface as warnings. A group leaving a window is
not proof of recovery. Durable incident timers and transitions require their
own state and are outside this read-only projection.
