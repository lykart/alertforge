# Incident lifecycle

Use the [configuration example](configuration.md#incident-tracking) with a
[CorrelationPolicy](correlation.md). The optional `incidents` section
requires `policy_file`. Paths resolve relative to the process working
directory. Mount the policy read-only in a container. Both `validate` and
`serve` compile it before opening storage. Editing a temporary policy in
the browser does not change the worker.

Tracking alone sends no notifications. A [CEL route](routing.md#cel-selection)
with `target: incident` can select active or recovering incidents for
[native delivery](notifications.md). The [Gateway](../guides/gateway.md)
can also forward incidents to Alertmanager independently of native delivery.

## Open a specific incident

Expand a row and choose **Open incident** or **Copy link**. The console
loads `/ui/incidents/<id>` directly from the incident history, including
resolved incidents outside the latest page. A configured `route_prefix`
precedes `/ui/`. Links require the same access as the list and stop
working when retention removes the incident.
If you need to sign in through OIDC, the callback opens Overview. Reopen
the original incident link after signing in.

![An active payments incident with three alerts, a shareable link and its decision history](../images/incidents.png)

## What opens an incident?

The worker checks groups at startup and five seconds after each pass. It
counts distinct firing occurrences per group. Only the latest result at
each evaluation is observed; changes entirely between passes may be missed.
`min_members` defaults to 1 (range 1–10,000). For example, with a threshold
of two, a third alert joining the same group updates its membership rather
than opening another incident.

| State | Condition | Next state |
| --- | --- | --- |
| New | Threshold reached | Pending, or active with zero wait |
| Pending | Still qualifying at the wait deadline | Active |
| Pending | Below threshold before activation | Resolved (cancelled) |
| Active | Below threshold | Recovering, or resolved with zero stable time |
| Recovering | Threshold reached again | Active, same ID |
| Recovering | Still below threshold at the recovery deadline | Resolved |
| Resolved | Threshold reached again | New incident ID |

`wait` and `stable_for` default to zero and accept durations up to 24h.
Deadlines use UTC wall time and survive restart. An overdue deadline is
evaluated against the next successful snapshot. The worker does not infer
intermediate transitions while offline.

Severity is the highest current member level: critical, warning, info or
unknown. Recovering and resolved decisions retain the last qualifying
membership and severity as evidence. To mark repeated active/recovering
crossings, set both `flap_window` (1s–24h) and `flap_transitions` (2–100).
The flag clears when crossings age out or the incident resolves. It does
not suppress transitions.

The correlation window controls admission. Existing members with a valid
lease can remain after their journal observation ages out. A terminal
change, expired lease or new nonmatching snapshot can remove a member.
The incident version covers the correlation policy, threshold and timing
settings. Changing the version resolves prior incidents with a replacement
reason and evaluates new groups separately. Removing `incidents` stops the
worker and leaves existing snapshots readable.

## Inspection and failure handling

- `GET /api/v1/incidents?state=active&limit=10` lists latest decisions.
- `GET /api/v1/incidents/{id}` lists snapshots for one incident.
- Both require `auth.api`, sort newest first and accept `limit` (1–20).
  Pass `next` as `after` for the next page. Decision sequences are separate
  from alert journal sequences. Each member references the occurrence and
  journal sequence that contributed to the decision.

The worker pauses on unavailable history, pending export, a gap in the
maximum window, evaluation failures or exceeded limits. Check service logs
and System if decisions stop advancing. Existing decisions remain readable
from State. Limits include the [correlation limits](correlation.md), 10,000
firing leases and 32 MiB for open snapshots or a decision page. Closed
incidents are pruned after `retention.occurrence_days` from resolution.
Detailed alert history can expire earlier than its decision evidence.
See [ADR 0015](../adr/0015-shadow-incidents.md).
