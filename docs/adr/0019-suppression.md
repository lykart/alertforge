# 0019. Evaluate suppression inside the State transaction

Status: Accepted

## Decision

Keep silence revisions and their current heads in State. Require an
explicit write policy and compare revisions before replacing a head.
Reconcile the outbox and persist the updated routing checkpoint in the
same transaction. Evaluate inhibition against all eligible subjects,
then filter groups after route selection and incident coverage. Persist
the next suppression boundary separately from ordinary delivery timers
so leases cannot cross a pending mute before reconciliation.

## Consequences

Silence changes work with History offline. Restarts reevaluate absolute
deadlines and local calendar windows. A partial mute invalidates queued
group payloads and schedules an update for remaining members. Already
started network requests can still complete. Calendar policies require
minute reevaluation, and retained revisions increase State backup size.
