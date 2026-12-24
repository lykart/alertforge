# Trace routing decisions

The [console example](../frontend/src/routing-example.yaml) is also a
standalone CLI policy. Run `alertforge trace-routes --policy FILE --check`
to compile it offline, or supply `--from` and `--to` RFC 3339 timestamps
and optionally `--config FILE` to read existing stores. The equivalent
reader API accepts JSON:

```sh
jq -Rs '{document: .}' frontend/src/routing-example.yaml |
  curl -fsS -H 'Content-Type: application/json' --data-binary @- \
    'http://127.0.0.1:9093/api/v1/routing/trace?from=2026-01-01T10:00:00Z&to=2026-01-01T12:00:00Z'
```

## Selection

A `RoutingPolicy` contains 1–32 ordered `routes`. Each has a unique `name`,
a `target` of `alert` or `incident`, a boolean [CEL match](rules.md) and a
logical `receiver` ID. Receiver IDs are names, not addresses or credentials.
Only routes for the current target are considered. The first match stops
traversal unless `continue: true`. Skipped predicates are not evaluated.
Any evaluated predicate error invalidates the run.

- Alerts use recorded labels, annotations, observation time, change kind
  and source. Only firing occurrences are eligible.
- Incidents use recorded decision snapshots. `kind` is `incident`, `status`
  is the lifecycle state, `labels` contains the group labels with `rule`
  and `severity` set from the incident, and `annotations` is empty. `source`
  is the common member source or an empty string for mixed sources.
  Active and recovering incidents are eligible. Pending and resolved
  incidents do not select routes.
- An incident that selects a route covers its member occurrences immediately.
  Normal alert routes are suppressed while any routed incident covers them.
  Set `bypass: true` on an alert route to ignore coverage. Put a critical
  bypass before a catch-all. When coverage ends, still-firing members are
  evaluated again. A policy without an incident route never hides members.

## Grouping and timers

Groups are scoped by effective policy version, route, source and the values
of up to eight `group_by` labels. Omit `group_by` to group by route and
source alone. Missing or empty keys isolate the subject. Mixed-source
incidents are isolated by incident ID.

| Setting | Default | Effect |
| --- | --- | --- |
| `group_wait` | `30s` | Delay from the first selected subject to `open`. A group that empties first is cancelled. |
| `group_interval` | `5m` | Minimum time after the last primary notification before a changed group can emit `update` or `resolved`. |
| `repeat_interval` | `4h` | Repeat an unchanged group after this interval. Must be at least `group_interval`. |
| `send_resolved` | `true` | Include resolved members in live primary updates and notify previously reached receivers when the group empties. Integration settings also apply. |
| `escalations` | `[]` | Up to five `{after: 5m, receiver: lead}` steps with increasing delays from opening. Each fires once while nonempty. |

Use Go durations. Wait is 0–24h, group interval 1s–24h, and repeats and
escalations are bounded by 720h. An escalation does not reset primary
timers. A new evidence sequence counts as a change. A `resolved` action
ends a route group, which can also happen when an incident takes over.
It does not prove that the underlying resource recovered.

## Reading the trace

The half-open interval `[from,to)` starts with firing occurrences and
unresolved incidents just before `from`. Timers start fresh at `from`.
At a shared timestamp, incident decisions and alert changes precede timers.
For example, resolution at the opening deadline cancels the opening.
A deadline at `to` is excluded. `selected` is a match, not a notification;
`dueAt` is the next scheduled check at that point and may change. Expand
decisions for the alert journal or incident decision sequence.

Review coverage warnings. The two recordings are separate reads and late
exports may affect repeated runs. Each input is limited to 10,000 rows
and 32 MiB of stored JSON. Output is bounded at 20,000 decisions, 50,000
subject references and 8 MiB of subject ID, name and source strings.
Exceeding a limit returns no partial trace. See [OpenAPI](openapi.yaml)
and [ADR 0016](adr/0016-routing-traces.md).
