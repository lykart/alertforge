# Notification outbox

`notifications.policy_file` points to a [RoutingPolicy](routing.md).
Validate the server configuration before restarting. Policies are read
at startup. Use `mode: shadow` (default) to record scheduled decisions
or `mode: test` to exercise the dispatcher against a local sink.
`delivered` in test mode means local acceptance only. A routing trace never adds jobs.
All three modes honor [silences, inhibition and schedules](suppression.md).
The optional [Gateway](gateway.md) is independent: configuring it enables
real publication to Alertmanager even if native jobs are shadow-only.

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
by the policy must have at least one integration. For example, with a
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

Run `alertforge validate --config FILE` before restarting. Validation
parses configuration and templates without sending a test message. Some
files and credentials are only checked at send time. The [local receiver
example](../examples/receivers/local.yaml) pairs with the [console
policy](../frontend/src/routing-example.yaml) and expects the synthetic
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

See the [complete local example](../examples/notifications/README.md)
and [template](../examples/notifications/templates/telegram.tmpl).
Validate and restart after changes. Template files are local to each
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

On activation, the planner starts with unexpired alerts and open incident
heads in State. Group waits start at activation for existing subjects.
The checkpoint preserves group membership, the last planned primary
notification, escalation progress and deadlines across restarts. A delayed
tick coalesces missed repeats. Changing the effective policy or mode starts
new timers and marks outstanding work obsolete. Removing the section also
invalidates outstanding jobs. Use one writer configuration per State database.

## Inspect a job

Open **Notifications**, select a status, then expand a row for the job ID,
route, receiver, evidence and attempt history. The `auth.api` endpoint
`GET /api/v1/notifications?status=delivered&limit=20` returns newest first.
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
back off for 1, 2, 4, 8 and 16 seconds, with six attempts total. A lost
acknowledgement can cause duplicate sends: a receiver may accept a request
before the process crashes or its response is lost. Retries reuse the job
ID internally. Wire formats use the integration's own identifiers, such
as the webhook group key. A late acknowledgement cannot
override a newer claim or revive obsolete work. An already started send
cannot be recalled.

## Capacity and recovery

State commits group timers, job decisions and invalidations with each
alert or incident transaction. Split-mode dispatch does not read History.
New correlation decisions still depend on the shadow worker's history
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
See [ADR 0017](adr/0017-notification-outbox.md).
