# Notification outbox

`notifications.policy_file` points to a [RoutingPolicy](routing.md).
Use `mode: shadow` (default) to record scheduled decisions
or `mode: test` to exercise the dispatcher against a local sink.
`delivered` in test mode means local acceptance only. A routing trace never adds jobs.
All three modes honor [silences, inhibition and schedules](suppression.md).
The optional [Gateway](../guides/gateway.md) is independent: configuring it enables
real publication to Alertmanager even if native jobs are shadow-only.

## Reload

Validate with `alertforge validate --config FILE`, then send `kill -HUP PID`
or `POST /-/reload` on the service listener. HTTP reload requires an
explicit policy at startup; it never inherits `auth.default`. For example:

```yaml
auth:
  reload:
    type: bearer
    sources: [{id: operator, token_file: /run/secrets/reload}]
```

Use a separate operator credential. `basic` and explicit `none` are also
supported. Requests with `Origin` or `Sec-Fetch-Site` are rejected.
HTTP 200 means applied; HTTP 500 means rejected. Check the process log
for the reason. Both triggers reread the server YAML, notification routing,
suppression, live receivers, templates and external URL. Validation or
replanning failure leaves the previous configuration active.

Changing the routing version or receiver YAML resets the planning checkpoint:
active alerts can notify again, and in-flight requests can still complete.
Reload rebuilds in-memory integration clients and thread caches. Restart to
enable or disable notifications, change mode, rate limits, incident policy
or other server settings (including auth and its credential files).
Reload is local. Coordinate identical files on all replicas; use a coordinated
restart for shared PostgreSQL HA to avoid competing policy versions.

## Live delivery

Set `mode: live` only when ready to contact receivers. Existing active
subjects are eligible on startup. A server configuration fragment:

```yaml
notifications:
  mode: live
  policy_file: /etc/alertforge/routes.yaml
  receivers_file: /etc/alertforge/receivers.yaml
  external_url: https://alerts.example.test
  min_interval: 1s
  receiver_intervals:
    oncall: 500ms
```

`receivers_file` is a standard Alertmanager v0.35.1 configuration.
AlertForge loads `global`, `receivers` and `templates`. The upstream parser
requires a valid root `route`, but only the separate AlertForge routing
policy selects destinations. The upstream route tree, inhibition and
time intervals are not applied. Every receiver and escalation referenced
by a CEL policy must have at least one integration. With
[`alertmanager_route`](routing.md#alertmanager-route-trees), a declared
receiver with no integrations intentionally discards notifications. For example, with a
policy that references only `oncall`:

```yaml
route: {receiver: oncall}
receivers:
  - name: oncall
    webhook_configs:
      - url_file: /run/secrets/webhook_url
        max_alerts: 50
        timeout: 5s
    telegram_configs:
      - bot_token_file: /run/secrets/telegram_token
        chat_id_file: /run/secrets/telegram_chat
        message: '{{ .Status }}: {{ .CommonLabels.alertname }}'
        send_resolved: true
```

Run `alertforge validate --config FILE` before reload. Validation
parses configuration and templates without sending a test message. Some
files and credentials are only checked at send time. The [local receiver
example](../../examples/integrations/local.yaml) pairs with the [console
policy](../../frontend/src/routing-example.yaml) and expects the synthetic
`receiver:8080` service from the E2E network.

All [18 receiver types](alertmanager-compatibility.md#native-receivers)
use the upstream Go integrations in the same binary. A receiver can have
multiple integrations of the same or different types. Each gets a separate
job, for example `webhook/0` and `telegram/0`. Only integrations with
`send_resolved` enabled receive a route's resolution. The dispatcher
spaces attempt starts per receiver by `min_interval` (default 1s, range
1ms–5s). `receiver_intervals` overrides this spacing by configured receiver
name in live mode, with the same range. All integrations of a receiver
share the limit. Up to four jobs can be in flight. Independent groups
can send concurrently; an earlier retry holds later jobs for the same
group, receiver and integration. Other integrations can still proceed.

An update to a live group can contain both firing and resolved alerts.
Only integrations with `send_resolved` enabled on both the route and
integration receive the resolved members. Silencing an alert does not
generate a resolution. A pending job loses stale firing members without
dropping its other members or previously queued resolutions.
An upstream retry delay, when supplied, raises the backoff up to 24h.
Telegram commands and callbacks are excluded. Slack thread references
are in memory and may be lost on restart or cache reset.

Custom Go templates use the Alertmanager `templates` list in the receiver
file. Relative globs resolve from that file's directory. Reference a named
template from a supported integration field such as Telegram `message`:

```yaml
templates: ["templates/*.tmpl"]
receivers:
  - name: demo
    telegram_configs:
      - bot_token_file: /run/secrets/telegram-token
        chat_id: 1
        send_resolved: true
        parse_mode: ""
        message: '{{ template "demo.telegram" . }}'
```

See the [complete local example](../../examples/notifications/README.md)
and [template](../../examples/notifications/templates/telegram.tmpl).
Validate and reload after changes. Template files are local to each
replica. Changing their content alone does not change the receiver YAML
revision. Integration-specific payload formats still apply.

Templates receive the group labels, receiver, notification reason and
the configured `external_url`. Alert snapshots include stored annotations
and an `alertforge_source` label unless already present. Active alerts can
also expose an accepted HTTP(S) `GeneratorURL` in the delivery payload. Incidents become
alerts with the group labels plus `alertname`, `rule`, `severity` and
`incident_id`. State stores the delivery snapshot so retries work without
History. The public job API omits payloads and destination revisions.
Changing receiver YAML bytes resets timers and invalidates outstanding
jobs. Changing a referenced secret file alone does not reset timers.

### Telegram incident details

The [HTML example](../../examples/notifications/templates/incident.tmpl)
uses `{{ range .Alerts }}{{ with incident . }}…{{ end }}{{ end }}`.
The `incident` function is an AlertForge extension. Keep templates using it
outside any glob loaded by upstream Alertmanager. It returns `nil` for
ordinary alerts and non-Telegram integrations. Use `.Status` on the outer
alert to distinguish firing and resolved entries in a mixed group.

| Field inside `with incident .` | Meaning |
| --- | --- |
| `.ID` | Stable incident ID. |
| `.URL` | `notifications.external_url` plus `/ui/incidents/<id>`. Empty without a public URL. Include the route prefix in the configured URL. |
| `.Duration` | Time from incident creation, including pending time, to the scheduled notification or resolution, truncated to seconds. A retry does not increase it. |
| `.MemberCount` | Full number of members in the snapshot, not the cumulative number of alerts over the incident's lifetime. |
| `.Members` | Up to ten members with `.OccurrenceID`, `.AlertName`, `.Instance`, `.Summary` and `.Description`. |

Names and instances are limited to 96 characters, summaries and descriptions
to 160 each, plus an ellipsis when truncated. Missing annotations are empty.
Recovery and resolution can reuse saved member details after the alerts
leave active State. Older queued payloads without membership have a zero
count and an empty preview; omit the count in this case.
Use `parse_mode: HTML` for automatic escaping. Limit displayed rows per
message to fit Telegram's 4096-character limit. The outbox and checkpoint
retain the preview for Telegram routes; it is not added to webhook bodies.

On activation, the planner starts with unexpired alerts and open incident
heads in State. Group waits start at activation for existing subjects.
The checkpoint preserves group membership, the last planned primary
notification, escalation progress and deadlines across restarts. A delayed
tick coalesces missed repeats. Changing the effective policy or mode starts
new timers and marks outstanding work obsolete. Removing the section also
invalidates outstanding jobs. Use one writer configuration per State database.

An annotation change alone does not change alert group membership or reset
the repeat timer. Newly planned notifications use the latest stored values.
Already queued jobs keep their original payloads. If a changed annotation
affects a route match, the resulting membership change still counts.

## Inspect a job

Open **Notifications**, select a status, then expand a row for the job ID,
route, receiver, evidence and attempt history. The `auth.api` endpoint
`GET /api/v1/notifications?status=delivered&limit=20` returns newest first.
The page's `notificationMode` reports the current configuration (`disabled`,
`shadow`, `test` or `live`), even for an empty outbox. Each job's `mode`
records how it was originally scheduled.
Pass `next` as `after` for the following page. Alert evidence uses the
occurrence revision of the last meaningful change, not the History journal
sequence. Incident evidence uses the State decision sequence.

| Status | Meaning |
| --- | --- |
| `shadow` | Recorded without an attempt |
| `pending` | Ready for first dispatch |
| `sending` | Claimed; `dueAt` is the lease deadline |
| `retry` | Waiting until `dueAt` |
| `delivered` | Accepted and acknowledged |
| `failed` | Permanent rejection or attempt budget exhausted |
| `obsolete` | Superseded; no further attempts |

Claims start at 30 seconds plus allowances for earlier in-flight jobs
and Gossip staggering; sends have a 10-second timeout. Transient errors
back off for 1, 2, 4, 8 and 16 seconds. Live firing jobs (open, update,
repeat and escalation) have two more recovery attempts after 32 and 64
seconds, eight attempts total. Test and resolved-only jobs stop at six.
These are minimum delays after failure, not delivery deadlines. Receiver
backoff, leases, queueing and Gossip staggering can increase them. A permanent
error ends that job immediately. Recovery uses the same queue slot and
lease checks; a heartbeat is not required. A lost
acknowledgement can cause duplicate sends: a receiver may accept a request
before the process crashes or its response is lost. Retries reuse the job
ID internally. Wire formats use the integration's own identifiers, such
as the webhook group key. A late acknowledgement cannot
override a newer claim or revive obsolete work. An already started send
cannot be recalled.

For each live integration, State tracks new subjects whose opening is
pending or has only been rejected. When they leave, their resolutions
are omitted, including from mixed updates. A successful send, a Gossip
receipt consumed by the dispatcher, or an uncertain outcome (for example,
a lost lease or a superseded in-flight attempt) permits a resolution.
An earlier success is not undone by a failed repeat. This policy cannot
guarantee that a receiver saw an opening. A remote success may not reach
the local dispatcher before cancellation; a lost response may hide success.
Existing checkpoints without this evidence retain their prior behavior.

## Capacity and recovery

State commits group timers, job decisions and invalidations with each
alert or incident transaction. Split-mode dispatch does not read History.
New correlation decisions still depend on the incident worker's history
coverage. A notification `resolved` ends a routed group, not necessarily
the underlying incident.

Planning reads up to 125,000 active alerts and incidents combined, with
128 MiB of input JSON and a separate 128 MiB checkpoint limit. A full
plan rebuilds up to 250,000 route memberships (64 MiB of subject IDs,
names and sources, counting each matching route). Shadow decisions can
include 250,000 subjects and 32 MiB of subject IDs, names and sources
per plan; live and test retain 50,000 subjects and 8 MiB per plan.
The active outbox allows 10,000 jobs and 64 MiB including attempt reserves.
Capacity errors roll back the transaction. Monitor
`alertforge_notification_outbox_jobs` and `alertforge_notification_outbox_bytes`.
Terminal jobs are eligible for cleanup after seven days. Back up State
including the checkpoint and outbox; restoring older data may replay work.
After an outage, inspect `retry`, `failed` and `delivered` jobs for each
integration and compare with receiver logs. Fix connectivity or credentials.
Terminal jobs, including pre-upgrade failures, are not requeued. An active
group can notify again on a normal update or repeat. For urgent alerts,
contact the on-call team directly rather than waiting for that interval.
See [ADR 0017](../adr/0017-notification-outbox.md) and
[ADR 0037](../adr/0037-notification-recovery.md).
