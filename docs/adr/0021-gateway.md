# 0021. Publish renewable state separately from notifications

Status: Accepted

## Decision

Use the intersection of current and previously scheduled group members
in the State checkpoint. Apply an explicit direct-source allowlist and
local suppression. Check member suppression before synthesizing incidents.
Persist the destination digest, labels and start times before firing POSTs.
Reconcile with the current desired state on each tick. Close obsolete
label sets before publishing replacements.

## Consequences

Retries after uncertain responses reuse the identity. Durable intent is
bounded and does not store bearer tokens or annotations. This is a state
publisher: short transitions between ticks can be missed. Alertmanager
controls receiver fan-out and repeat delivery. An outage exceeding the
lease can cause upstream expiry. There is no distributed transaction
between a suppression change and an in-flight request.
