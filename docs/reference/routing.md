# Trace routing decisions

The Routing page shows the active routes, effective grouping, receivers,
timers and escalation steps. Use **Refresh policy** after a server reload.
**View YAML** displays the loaded document. Select a period and **Trace routes**
to inspect matches, skipped routes and planned notifications. For changes,
use **Edit and compare** to open [Rule comparison](comparison.md#routing).
Neither tracing nor comparing contacts receivers.

![Active routes, escalation settings and planned notifications with a critical alert selected](../images/routing.png)

`GET /api/v1/policies` returns `routing` and `correlation` as YAML strings
under the reader API policy. `routingOverview` and `correlationOverview`
include the effective settings after parsing. Disabled features return an
empty YAML string and omit their overview. The response reflects the last accepted
configuration on the responding replica, not pending file edits. It excludes
comments, receiver definitions and credentials. Policy values, including
match expressions, labels and receiver names, are visible to API readers.

The [console example](../../frontend/src/routing-example.yaml) is also a
standalone CLI policy. Run `alertforge trace-routes --policy FILE --check`
to compile it offline, or supply `--from` and `--to` RFC 3339 timestamps
and optionally `--config FILE` to read existing stores. The equivalent
reader API accepts JSON:

```sh
jq -Rs '{document: .}' frontend/src/routing-example.yaml |
  curl -fsS -H 'Content-Type: application/json' --data-binary @- \
    'http://127.0.0.1:9093/api/v1/routing/trace?from=2026-01-01T10:00:00Z&to=2026-01-01T12:00:00Z'
```

## Alertmanager route trees

Choose exactly one top-level routing field: `alertmanager_route` or `routes`.
For `alertmanager_route`, copy the **value** of Alertmanager's `route` key
as a YAML mapping. Keep receiver definitions, credentials, templates and
calendar definitions out of the routing document.

```yaml
apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
alertmanager_route:
  receiver: default
  group_by: [alertname, cluster]
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 4h
  labels: {owner: operations}
  routes:
    - receiver: audit
      matchers: ['severity="critical"']
      continue: true
    - receiver: Database team
      matchers: ['service=~"mysql|postgres"']
      labels: {owner: database}
      routes:
        - receiver: pager
          matchers: ['severity="critical"']
          group_by: ['...']
          mute_time_intervals: [maintenance]
```

The live planner and offline trace use Alertmanager v0.35.1's route decoder
and dispatcher on recorded alert labels. The root needs a receiver and
cannot match conditionally, continue or specify time intervals. A matching
child replaces its parent. If no child matches, the parent handles the
alert. `continue: true` searches later siblings at that level. In this
example a critical MySQL alert selects `audit` and `pager`. During
maintenance it still selects both, but only `audit` can notify. It never
falls back to `Database team`. Route names in traces use zero-based paths:
`am`, `am.0`, `am.1`, `am.1.0`.

- `matchers`, legacy `match` and `match_re` use upstream semantics.
  Children inherit the receiver, grouping and timers unless overridden.
  Route `labels` merge down the tree; child values win. Live payloads carry
  the original `routeLabels` values, including templates, for rendering at
  delivery. They do not affect matching or grouping. API v2 group reads
  render labels against the whole group before applying member filters.
  Live mode uses the sender's templates, shadow mode the built-in set.
  Offline traces do not render templates.
- [Imported policies](../guides/import.md) group across sources by default. Missing grouping labels are omitted,
  `group_by: []` clears inherited grouping and `group_by: ['...']` uses all
  recorded labels. Groups use AlertForge's checkpoint and deadlines below.
  Upstream durations are accepted within the same timer bounds; repeats
  round up to a multiple of the group interval. Resolved delivery is set by
  each integration. A configured receiver with no integrations discards
  live notifications.
- `mute_time_intervals` and `active_time_intervals` are local to the selected
  node. Any matching mute or no match in a nonempty active list blocks
  delivery. Due firing groups are checked again at the next UTC minute;
  resolutions due while muted are suppressed. Define names under
  `time_intervals` in `notifications.suppression_file`. For example:

```yaml
apiVersion: alertforge.io/v1alpha1
kind: SuppressionPolicy
time_intervals:
  - name: maintenance
    time_intervals:
      - times: [{start_time: '02:00', end_time: '03:00'}]
        location: UTC
```

Use `alertforge trace-routes --policy routing.yaml --suppression suppression.yaml --check`
and pass the same files for a trace. Offline routing uses only the named
intervals from that file. Missing references are errors. HTTP traces and
comparisons use the active instance's named intervals for both documents.

The 256 KiB routing document has no fixed count limit for tree nodes or
grouping labels. YAML depth and expanded inherited metadata are bounded
(80 levels and a 64 MiB accounting budget). Receiver names allow spaces and
Unicode, up to 256 bytes; blank names, controls and URLs are rejected.
Quote names such as `"null"`. YAML nulls, anchors, aliases, merges and tags
are unsupported. Trees route alerts only; use CEL for incident coverage,
bypass and escalation steps.

## CEL selection

A CEL `RoutingPolicy` contains 1–32 ordered `routes`. Each has a unique `name`,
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
  Moving between active and recovering alone does not trigger a group
  update. Routes still evaluate the current status. Changes to membership,
  labels or severity can trigger updates, and repeat timers still apply.
- An incident that selects a route covers its member occurrences immediately.
  Normal alert routes are suppressed while any routed incident covers them.
  Set `bypass: true` on an alert route to ignore coverage. Put a critical
  bypass before a catch-all. When coverage ends, still-firing members are
  evaluated again. A policy without an incident route never hides members.

## Grouping and timers

Groups are scoped by effective policy version, route and the values of
`group_by` labels. The top-level `group_by_source` boolean controls whether
source identity is also part of the key, for both CEL and tree policies:

- Omitted or `true`: keep sources separate. Mixed-source incidents are
  isolated by incident ID. This preserves existing policy versions.
- `false`: group matching subjects from different sources together.
  Migration writes this explicitly to follow Alertmanager. Each member
  retains its own identity and source. Inhibition remains source-scoped.

With no grouping labels, all eligible alerts on a route share a group
within that scope. In CEL policies, missing or empty keys isolate the subject.
Changing scope resets the planning checkpoint and can notify active groups again.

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
Exceeding a limit returns no partial trace. See [OpenAPI](../openapi.yaml)
and [ADR 0016](../adr/0016-routing-traces.md).
