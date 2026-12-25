# 0012. Replay recorded observations in isolation

Status: Accepted

## Context

A period may have opened before the selected range. A final occurrence
snapshot can include later corrections. The journal omits heartbeat-only
renewals, so an old lease deadline alone cannot establish expiry.

## Decision

Use one history query for the latest snapshot per occurrence strictly before
the range and transitions in the half-open observation window. Retain only
firing baselines. Advance a virtual clock by observation time, breaking ties
by journal sequence. Track membership by occurrence ID. A late correction
must not close a newer occurrence with the same fingerprint. Apply recorded
expiry and restoration rather than scheduling synthetic timeouts.

The replay reader has no write or delivery methods. The CLI opens read-only
connections, including normal SQLite WAL visibility, without migrating.
The HTTP route shares the read policy, timeout and concurrency limits.
Reject unsupported journal formats and oversized recordings rather than
returning a prefix. Expose one versioned result to both transports.

## Consequences

Fixed evidence yields the same transitions. Coverage warnings depend on
the evaluation time and separately sampled state metadata. The global loss
interval is conservative: earlier drops might affect the baseline even when
the selected source was not affected. The retention warning uses the current
policy; increasing retention cannot restore deleted rows. Historical reads
cannot reproduce unrecorded renewals or guarantee a cross-store snapshot.
Replay describes recorded alert transitions, not predicted notifications.
