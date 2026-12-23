# Prometheus Alertmanager compatibility

## Baseline and release scope

The pinned baseline is **Prometheus Alertmanager v0.35.1**, published on
2026-11-24 and verified as the latest stable release on 2026-12-23 via the
[official GitHub releases API][latest] and [tagged release][release]. Use the
[configuration reference][config], [receiver schema][receiver-schema],
[API v2 OpenAPI contract][api], [integration list][integrations] and other
tagged sources below as the versioned specification. The
[Prometheus configuration docs][public-config] are a navigation aid; the
pinned tag and executable determine the expected behavior.

The first public AlertForge v0.1.0 targets every functional row below,
including the Stage 20 cluster checks. Until those checks pass, describe
development builds as single-instance only. See the [roadmap](roadmap.md#release-gates) for
AlertForge-specific release gates. Functional parity allows a different UI,
storage engine, internal clustering protocol and CLI entry point. It
requires equivalent operator workflows and observable behavior, with wire
compatibility for documented client interfaces and exported event formats.
It does not imply mixed AlertForge/Alertmanager cluster membership.

**Implemented** identifies existing AlertForge behavior only. **Partial**
means some behavior exists but does not establish parity. **Planned** means
the feature is a target, including upstream experimental features where
marked. Use **Verified** only with published release-candidate evidence
against the pinned baseline. No row below is currently marked Verified.

## Core behavior and configuration

| Area | Status | What must match and how to verify it |
|---|---|---|
| Passive alert history | Implemented (AlertForge) | Source-scoped direct ingestion, occurrence history, timelines, retention, and Alerts, Sources and System read endpoints exist. AlertForge's [Read API](openapi.yaml) and [ingestion contract](adr/0007-ingestion.md) are separate from upstream conformance. |
| Alert ingestion and lifecycle | Partial | Compare API v2 batches, labels and annotations (including UTF-8), fingerprint identity, generator URLs, omitted timestamps, refresh, explicit and automatic resolution, duplicate input, malformed input, and per-alert-name limits with the upstream executable. Check response codes/bodies as well as state; the current passive `POST /api/v2/alerts` is not proof of contract parity. |
| Configuration and reload | Planned | Support `global`, `route`, `inhibit_rules`, `receivers`, `templates`, legacy `mute_time_intervals`, `time_intervals`, `tracing` and `event_recorder`. Compare defaults, inheritance, validation, paths, name/reference resolution, and reload via `POST /-/reload` and `SIGHUP`. A rejected reload must preserve the previous active configuration. |
| Matcher semantics | Partial | Match `=`, `!=`, `=~`, `!~`, anchored regular expressions, quoting/escaping, missing and empty labels, deprecated matcher maps and baseline fallback, classic and UTF-8 strict modes. Apply the same cases across routes, inhibition, silences, receiver filters and tooling. |
| Routing | Planned | Check root constraints, ordered child traversal, inheritance, fallback, `continue`, receiver selection, route labels including templates, receiver labels, `group_by` (including `...`), and active/mute interval interactions with route traversal. Compare selected routes and reasons for non-delivery. |
| Group timing and delivery | Partial | Compare group identity, `group_wait`, `group_interval`, `repeat_interval` rounding and retention interaction, firing/resolved membership, per-integration `send_resolved`, notification-log deduplication and reset behavior. Exercise failure, retry/backoff, rate limits, restart and reload; record any outbox timing differences and their effect. |
| Silences | Partial | [Native silences](suppression.md) support creation, updates, audit, expiry and restart. Compare upstream import, API v2, matchers, creator, comments, overlap and limits. |
| Inhibition | Partial | Compare source/target matchers, `equal` labels including missing values, self-inhibition safeguards, suppression as firing sources appear and resolve, and interaction with silences and timed routes. Native inhibition is source-scoped. |
| Calendar intervals | Partial | Native windows support weekdays, named zones, minute boundaries and DST. Compare upstream intervals including weekday ranges, negative days of month, month/year ranges and leap days. |
| Notification templates | Partial | Compare built-ins, file globs, overrides, alert/group/common data, `ExternalURL`, sorted labels, text versus HTML escaping, and template functions (including `now`, `addDuration`, and `join`). Check errors and rendered default/custom payloads, including typed JSON leaves. |

## Native receivers

[Live delivery](notifications.md) embeds the pinned receiver constructors.
All 18 types have local send tests in [delivery](../backend/internal/delivery).
The remaining cases below are release conformance targets; successful
local delivery alone does not establish full parity.

The table enumerates all 18 `Receiver` integration types in the pinned
[schema][receiver-schema]. For every row, compare defaults and per-receiver
overrides, inline/file credential support where available, receiver
fan-out, default and custom template rendering, firing and resolved
notifications, and transient versus permanent failures. Use local HTTP,
SMTP or protocol test endpoints and synthetic credentials. Verify the
shared outbound HTTP contract where applicable: authentication, OAuth2,
TLS, proxy, headers, redirects and HTTP/2. Test service-specific behavior
as well as configuration acceptance.

| Receiver YAML key | Status | Representative baseline cases |
|---|---|---|
| Amazon SNS — `sns_configs` | Partial | Topic ARN, target ARN and phone destinations; message attributes; SigV4, credentials and role assumption with external ID. |
| Discord — `discord_configs` | Partial | Webhook destination, content and embeds, truncation and HTTP 429 retries. |
| Email — `email_configs` | Partial | SMTP envelope and authentication, headers, text/HTML templates, STARTTLS and implicit TLS. |
| incident.io — `incidentio_configs` | Partial | Alert Sources v2 authentication, alert identity, statuses and templated metadata. |
| Jira — `jira_configs` | Partial | REST v2/v3 issue creation and matching, custom fields, templated project/type, resolve/reopen transitions and OAuth2. |
| Mattermost — `mattermost_configs` | Partial | Incoming webhook, channel overrides, attachments, props and priority. |
| Microsoft Teams — `msteams_configs` | Partial | Legacy connector MessageCard and webhook payload defaults; use a stub even where vendor support has ended. |
| Microsoft Teams v2 — `msteamsv2_configs` | Partial | Workflows Adaptive Card shape and inherited HTTP settings. |
| OpsGenie — `opsgenie_configs` | Partial | Alias deduplication, responders, update and close, priority, timeout and retry behavior. |
| PagerDuty — `pagerduty_configs` | Partial | Events v1/v2, trigger and resolve with dedup keys, details, links, images and failure categories. |
| Pushover — `pushover_configs` | Partial | Recipient/application keys, priority, retry/expiry and message length. |
| Rocket.Chat — `rocketchat_configs` | Partial | Token and token ID, channels, notifications and attachments/actions including `message_text`. |
| Slack — `slack_configs` | Partial | Incoming webhook and bot-token modes, attachments/actions, message updates, threaded updates and `Retry-After`. |
| Splunk On-Call (VictorOps) — `victorops_configs` | Partial | Routing key, message types, entity identity, state messages and custom fields. |
| Telegram — `telegram_configs` | Partial | Bot API send-only delivery, chat ID or file, topic ID, parse modes, notification settings, visible-HTML length handling, timeout and token redaction. Interactive commands, callbacks and bot administration are outside scope. |
| Webex — `webex_configs` | Partial | Room targeting, Markdown, Unicode truncation and `Retry-After`. |
| Generic webhook — `webhook_configs` | Partial | Versioned grouped payload, group key, truncation, `notification_reason`, custom templated JSON, timeout and response handling; exercise third-party webhook examples without adding native receiver types. |
| WeChat — `wechat_configs` | Partial | Token acquisition and refresh, application and recipient options, message templates and upstream error handling. |

## APIs, UI, tooling and integrations

API paths below are relative to the configured external route prefix.
Check methods, status codes, schema, filters, ordering and error behavior
using both raw requests and the pinned clients.

| Surface | Status | What must match and how to verify it |
|---|---|---|
| API v2 alerts | Partial | `GET` and `POST /api/v2/alerts` and `GET /api/v2/alerts/groups`: compare batch ingestion, status flags (including unprocessed alerts and muted groups), label/receiver filters including `receiver_matchers`, grouping, fingerprints and silence/inhibition identifiers. |
| API v2 status and receivers | Planned | `GET /api/v2/status` and `GET /api/v2/receivers`: check uptime, version and cluster/status data, redacted original config, receiver labels and receiver matcher filtering. |
| API v2 silences | Planned | `GET` and `POST /api/v2/silences`, `GET` and `DELETE /api/v2/silence/{silenceID}`: exercise creation, update, lookup, expiration, matchers and state filters. |
| Experimental RPC API | Planned | Under `/api/`, exercise the pinned [`status.v3alpha.StatusService/GetStatus`][rpc] over Connect, gRPC and gRPC-Web, plus gRPC health and reflection, route prefixes and request limits. Treat the upstream experimental contract as version-specific. |
| HTTP management and security | Partial | Existing AlertForge probes, metrics and scoped Basic/Bearer policies are distinct. Verify upstream [management endpoints][management] (`GET`/`HEAD /-/healthy`, `GET`/`HEAD /-/ready`, `POST /-/reload`), scrape endpoints, external URLs, reverse proxy paths, CORS defaults/allowlist, request limits and [web TLS, mTLS and Basic authentication][https]. Test the pinned server's retired API v1 responses on the compatibility surface without shadowing AlertForge's own Read API. |
| Web UI | Partial | Cover the operator workflows in the tagged [classic UI and Mantine `/ui/`][ui]: grouped alerts, filters and receiver/status views, links from alerts and silences, silence creation/edit/expiry and query, status/cluster visibility and redacted configuration display. Stage 7.1 provides Alerts, Timeline, Sources and System backed by the generated client. Test route prefixes, auth and stale or unavailable data in a browser. |
| `amtool` interoperability and equivalent tooling | Planned | Run the [pinned `amtool`][tool] against the compatibility API: alert add/query, silence add/query/update/expire/import, config show and route tree/test, cluster show. Provide equivalent offline `check-config`, route tests with receiver assertions, and template rendering; test output modes, exit codes, HTTP client/config options, completion and man-page workflows. |
| Prometheus and other senders | Partial | Validate real Prometheus and VMAlert alert delivery, refresh, resolution and outage/retry behavior. Exercise clients and Prometheus Operator deployments through documented API, config import, reload, probes and metrics contracts; test source isolation separately from upstream semantics. |
| Metrics, logs and tracing | Partial | Existing runtime/storage metrics cover AlertForge only. Compare upstream operational signals and labels for ingestion, dispatch, filters, silences, notifications, config reload, limits and cluster health; verify the [upstream mixin][mixin] or document equivalent queries and alerts. Exercise configurable metric labels, silence logs, bounded logging, and baseline tracing export with a local collector. |
| Experimental event recorder | Planned | Check named file, HTTP webhook, Kafka and stdout outputs, event selection, webhook batching and output failure handling; compare versioned [events/v2][events] JSON/protobuf where applicable, including alert, silence and notification events and mute reasons. |
| Operating and packaging workflows | Partial | Local binary/container workflows exist. Validate startup flags and options by operational behavior: file paths, retention and snapshots, alert/silence limits, maintenance and dispatch controls, process signals and memory controls. Verify archives/checksums, a non-root OCI image, Helm lifecycle, GHCR digests and shipped Grafana dashboards independently of where upstream publishes artifacts. |
| Companion and Gateway (AlertForge) | Planned | With a real pinned Alertmanager, exercise Companion grouped webhooks, truncation, API reconciliation, silences and HA duplicates. Exercise Gateway publication, renewal, synthetic identities, fallback and loop prevention. Prove missing observations never resolve active alerts in bulk or bypass suppression. |
| Replay, correlation and Notification Outbox (AlertForge) | Planned | Replay twice from the same clock, order and snapshot without touching live state or sending. Validate live/replay correlation, incident state across restarts, atomic outbox writes, obsolete-job checks and commit/send/ack crash recovery. |
| OIDC, RBAC and audit (AlertForge) | Planned | Exercise OIDC sessions, scoped service/user credentials, read/ingest/admin access, and auditable configuration and suppression changes and denials. Verify role checks on both the UI and direct API requests. |

## Grafana client acceptance

These are planned compatibility tests, separate from the existing
[Prometheus and Infinity dashboard](grafana.md). Record client versions
and run the same fixtures against the baseline and AlertForge.

- Provision Grafana's built-in `alertmanager` source with `implementation:
  prometheus`. Verify Save & Test, forwarding Grafana-managed alerts,
  silence list/create/edit/expire and read-only contact points, policies
  and templates. Confirm reader permissions cannot mutate silences.
- Exercise the Camptocamp Prometheus Alertmanager data source on a supported
  Grafana version. Switch only the server URL. Compare existing table and
  stat panels with receiver, label, active, silenced and inhibited filters.
- Verify API and ingestion routing with split listeners and separate
  credentials. The read-only Infinity credential must never grant writes.

## Cluster and HA

These are Stage 20 checks for a full-parity claim. Compare with the tagged
[HA design and operating guide][ha], from normal operation to faults.
AlertForge may implement coordination through PostgreSQL. A different
mechanism is acceptable only if the corresponding external guarantees
are demonstrated; record any differences in partition or dependency
failure behavior.

| Area | Status | Required evidence |
|---|---|---|
| Deployment, peers and status | Planned | Verify single-instance and multi-instance operation, startup convergence, health/status/metrics, joins, replacement, peer loss and reconnect. Map upstream peer discovery, address/transport, settling and timeout settings to the supported topology, and demonstrate protected coordination traffic, including the equivalent of upstream experimental gossip mTLS. Document differing deployment and network requirements. |
| State convergence and persistence | Planned | Show that silence creation, edits and expiry and notification deduplication converge across replicas and survive restart. Exercise concurrent writes, rolling restart, state retention and recovery. Confirm Prometheus fan-out to every instance works with duplicate input; avoid assumptions that only one node sees an alert. |
| Notification coordination and failure | Planned | Compare healthy-cluster deduplication, timers, bounded takeover and recovery with a failed sender. Test network partitions and database loss separately: upstream favors delivery with possible duplicates during a split. Record duplicate/missed sends and convergence after healing; a topology that cannot deliver during an equivalent partition cannot count that row as Verified. |

## Offline validation evidence

The [offline importer](import.md) implements a subset of the contract below.
Live routing, matcher modes and notification delivery remain separate gates.
Run `task build`, then `AM_BIN=/path/to/extracted-release task test:routes`
with both v0.35.1 executables from the same verified release archive.
The [test](../test/compat/routes.py) prints binary hashes. Record those,
the release archive checksum and `git rev-parse HEAD` alongside the result.
For darwin-arm64 the v0.35.1 archive SHA-256 is
`c4d75dabccde271a4cb9d1df07386776070c0c60bc4e3e9888278067bba43455`.

| Fixture | Expected and observed result on v0.35.1 | Scope |
|---|---|---|
| `routes-v1` | `fanout` → audit, oncall; `inherited` and `parent` → platform; `missing` → archive; `anchored` → fallback; `continue` → audit | Isolated loopback Alertmanager, no peers or integrations. Compare API receiver sets, ordered amtool results and CEL decisions at a fixed fixture time. No timing predicates. |
| `assessment-v1` | `amtool check-config` accepted all 18 integrations; all 18 appeared in diagnostics, with inline bindings redacted and `deployable: false`. | Local validation only. No integrations contacted. |
| `legacy-v1` | `included` → ops; `debug`, `excluded` and `prefix` → fallback. Removing the template blocked the candidate. | Compare amtool and CEL on legacy maps, `!=`, `!~` and anchored matching. Check a template glob inside the supplied root. |

## Configuration import contract

Import is partially implemented. It is an offline translation from a versioned upstream
configuration to an AlertForge candidate configuration and a report. It
does not apply the candidate, start receiver traffic or import live state.
Silence import is a separate operator workflow; moving AlertForge database
contents is deferred separately in Stage 19.

1. Require an explicit baseline version and source config root. Validate
   with pinned `amtool check-config` and the tagged server where behavior
   differs. Resolve relative file references and template globs as upstream
   does, against supplied inputs only. Accept separately supplied web or
   CLI settings for a deployment assessment, and identify settings absent
   from the main YAML.
2. Preserve effective semantics, including nested route order and inherited
   defaults, matcher mode, named references, group timing, suppression and
   time zones, receiver fan-out and per-integration defaults, templates,
   credential references and transport behavior. Include deprecated syntax
   accepted by the baseline. Retain secret references; require operator
   bindings for inline secrets and unavailable files. Never write secret
   values into reports, logs, examples or fixture artifacts.
3. Emit a redacted human-readable and machine-readable report with baseline
   and importer versions, source/target field paths, and an outcome for each
   input and relevant implicit default: preserved, translated,
   manual action required, unsupported or invalid. Include reasons and the
   impact of any difference. Deterministic repeated imports must produce
   equivalent candidates and reports. Unknown fields, broken references,
   semantic loss, or unresolved requirements must prevent reporting a
   deployable equivalent configuration; never silently drop behavior.
4. With synthetic fixtures, compare upstream validation and execution of
   the original config with AlertForge validation and execution of the
   candidate. Cover every receiver and config section, inherited and
   legacy forms, route/interval interactions, templates and secrets supplied
   by reference, and negative cases such as unavailable files or an unknown
   matcher mode. Report remaining mismatches before cutover.

## Versioned verification and comparison

- Pin the upstream binary or image and `amtool` to v0.35.1, recording the
  archive checksum or image digest, AlertForge revision, fixture version,
  configuration, clocks/intervals and deployed topology. Upgrade the
  baseline only by reviewing the new stable tag and rerunning the matrix.
- Run the baseline executable and AlertForge side by side against equivalent
  synthetic alert streams and configuration in isolated environments. Keep
  receiver sinks separate. Assert API payloads and statuses, route/receiver
  decisions, suppression, group membership, firing/resolved transitions,
  timing windows, redacted event data and rendered notifications. Normalize
  generated IDs, absolute timestamps or network addresses only when the
  observable relationship is preserved. Cover empty inputs, malformed
  inputs, retries, restarts, reloads, time boundaries and transport outages.
- Keep three evidence streams separate in the report: **baseline** (what
  the pinned Alertmanager run did), **observed** (what a receiver or
  instrumented live/shadow path actually accepted or emitted, with the
  observation point named), and **simulation** (what offline AlertForge
  replay predicts). Compare route, timing, suppression, firing/resolved
  outcome and provenance. Distinguish missing evidence, truncation and
  inconclusive results from real differences. Missed-incident claims require
  labeled ground truth; simulated sends are never counted as delivered.
- For each matrix row publish fixture IDs, commands, expected and actual
  results, and reproducible evidence for the candidate release. A skipped
  fixture, unresolved difference or unavailable observation does not
  establish parity. Before a full-parity claim, also run the HA suite and
  record each supported topology and its failure behavior.

[latest]: https://api.github.com/repos/prometheus/alertmanager/releases/latest
[release]: https://github.com/prometheus/alertmanager/releases/tag/v0.35.1
[config]: https://github.com/prometheus/alertmanager/blob/v0.35.1/docs/configuration.md
[receiver-schema]: https://github.com/prometheus/alertmanager/blob/v0.35.1/config/config.go
[public-config]: https://prometheus.io/docs/alerting/latest/configuration/
[api]: https://github.com/prometheus/alertmanager/blob/v0.35.1/api/v2/openapi.yaml
[integrations]: https://github.com/prometheus/alertmanager/blob/v0.35.1/docs/integrations.md
[rpc]: https://github.com/prometheus/alertmanager/blob/v0.35.1/proto/api/status/v3alpha/status.proto
[management]: https://github.com/prometheus/alertmanager/blob/v0.35.1/docs/management_api.md
[https]: https://github.com/prometheus/alertmanager/blob/v0.35.1/docs/https.md
[ui]: https://github.com/prometheus/alertmanager/tree/v0.35.1/ui
[tool]: https://github.com/prometheus/alertmanager/tree/v0.35.1/cli
[mixin]: https://github.com/prometheus/alertmanager/tree/v0.35.1/doc/alertmanager-mixin
[events]: https://github.com/prometheus/alertmanager/blob/v0.35.1/proto/eventrecorder/events/v2/events.proto
[ha]: https://github.com/prometheus/alertmanager/blob/v0.35.1/docs/high_availability.md
