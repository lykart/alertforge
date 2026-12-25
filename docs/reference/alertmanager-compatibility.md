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

The first public AlertForge v0.1.0 targets **stable API v2 and management
HTTP compatibility** for existing clients. Other rows document differences,
not a requirement to clone Alertmanager. See [ADR 0033](../adr/0033-api-replacement.md).
Development builds support both
[shared PostgreSQL](../guides/ha.md) and [autonomous SQLite replicas](../guides/gossip.md).
See the [roadmap](../roadmap.md#release-gates) for
AlertForge-specific release gates, including HA. Mixed cluster membership,
experimental RPC, Event Recorder export, tracing, matching CLI commands and
identical UI workflows are outside the v0.1.0 compatibility contract.

**Implemented** means the feature exists; parity is unverified. **Partial**
marks a known difference or missing capability. **Absent** means no runtime
implementation. **Planned** denotes a target. Links identify implementation,
tests or recorded runs; a test alone is not a recorded result. **Verified**
requires published release-candidate evidence against v0.35.1. No row qualifies yet.

## Core behavior and configuration

| Area | Status | What must match and how to verify it |
|---|---|---|
| Passive alert history | Implemented (AlertForge) | Source-scoped direct ingestion, occurrence history, timelines, retention, and Alerts, Sources and System read endpoints exist. AlertForge's [Read API](../openapi.yaml) and [ingestion contract](../adr/0007-ingestion.md) are separate from upstream conformance. |
| Alert ingestion and lifecycle | Partial | [API v2 results](#prometheus-protocol-scope-and-api-v2-evidence) cover retries, refresh, explicit resolution, omitted times, future starts and invalid siblings in opt-in mode. [Native ingestion](../adr/0025-alertmanager-api.md) is atomic and rejects future starts. Resource limits differ. |
| Configuration and reload | Partial | [Reload](notifications.md#reload) via `SIGHUP` or opt-in `POST /-/reload` covers native routing, suppression and upstream `global`, `receivers` and `templates`. [Webhook fixture](../../test/compat/reload.py) checks rejected changes preserve delivery. Server settings require restart. [Import](../guides/import.md) assesses other sections offline. |
| Matcher semantics | Partial | [Pinned parsers](../../backend/internal/amimport/matchers_test.go) cover combined strings, escapes, classic, fallback and UTF-8 strict modes. Compare remaining [API filter](../../backend/internal/httpapi/active.go) and [silence](../../backend/internal/suppression/silence_test.go) edge cases across surfaces. |
| Routing | Partial | [Live and simulated routing](routing.md#alertmanager-route-trees) supports upstream trees alongside native CEL policies. [Webhook comparison](../../test/compat/migration.py) exercises inheritance, fallback, `continue`, wildcard grouping, optional source isolation and rendered route labels. Timer and document size limits remain. |
| Group timing and delivery | Partial | [Timers](../../backend/internal/routing/trace_test.go) track planned membership; [live updates](../../backend/internal/routing/membership_test.go) preserve individual resolutions subject to route and integration `send_resolved`. Compare repeat rounding, retention, notification-log deduplication, resets and retry timing. See [measured differences](#native-receivers). |
| Silences | Partial | [Native silences](suppression.md) support edits, audit, expiry and [persistence with local limits](../../backend/internal/storage/silences_test.go). Compare overlap, limits and upstream silence migration; YAML import excludes live state. |
| Inhibition | Partial | [Tests](../../backend/internal/suppression/policy_test.go) cover source-scoped inhibition and self-inhibition guards. [Group close](../../backend/internal/routing/tree_test.go) rechecks inhibited siblings against remaining sources. Compare interactions with overlapping silences and timed routes. |
| Calendar intervals | Implemented | [Named calendars](suppression.md) use the upstream interval library. [Tests](../../backend/internal/suppression/calendar_test.go) cover negative days, weekday, month and year ranges, leap days, IANA zones and DST. Verify long-running delivery across transitions. |
| Notification templates | Implemented | [Receiver templates](notifications.md#live-delivery) support relative globs, group data and external URL; [Telegram tests](../../backend/internal/delivery/templates_test.go) exercise rendering. [Incident messages](../../test/compat/telegram.py) are an AlertForge extension. Compare defaults, overrides, functions, text/HTML escaping, errors and typed JSON leaves. |

## Native receivers

[Live delivery](notifications.md) embeds [v0.35.1](../../backend/go.mod).
The [matrix tests](../../backend/internal/delivery/matrix_test.go) enumerate all
18 targets and exercise 14 HTTP stubs and SMTP. [Sender tests](../../backend/internal/delivery/sender_test.go)
cover Pushover over TLS, Telegram and webhook sends, including selected errors
and fan-out. Slack thread references are process-local.

In the historical standalone webhook comparison (`git show 4feac08fca93:test/benchmarks/live.md`),
AlertForge `108ab58c533c` (recorded as `cfa233d`)
and v0.35.1 both delivered 2,000/2,000 firing and 1,200/1,200 resolved
identities in the mixed trial. At 50,000 alerts, all firing groups arrived
in 54.80 s with default AlertForge spacing versus 2.28 s upstream (14.23 s
at 10 ms spacing). For 100 simultaneous batches of 1,000 alerts, POST p95
was 9.17 s versus 0.32 s upstream. These single trials on a shared macOS
ARM64 host used SQLite FULL and a local webhook. They measure first receipt,
not exactly-once delivery. Size sender timeouts and receiver spacing under
representative load before switching traffic.

The table enumerates all 18 `Receiver` integration types in the pinned
[schema][receiver-schema]. For every row, compare defaults and per-receiver
overrides, inline/file credential support where available, receiver
fan-out, default and custom template rendering, firing and resolved
notifications, and transient versus permanent failures. Use local HTTP,
SMTP or protocol test endpoints and synthetic credentials. Verify the
shared outbound HTTP contract where applicable: authentication, OAuth2,
TLS, proxy, headers, redirects and HTTP/2. Test service-specific behavior
as well as configuration acceptance.

| Implemented receiver | Cases requiring baseline comparison |
|---|---|
| Amazon SNS — `sns_configs` | Topic, target and phone destinations, attributes, SigV4, role assumption and external ID. |
| Discord — `discord_configs` | Content, embeds, truncation and 429 retries. |
| Email — `email_configs` | Envelope, authentication, headers, text/HTML, STARTTLS and implicit TLS. |
| incident.io — `incidentio_configs` | Alert Sources v2 authentication, identity, statuses and metadata. |
| Jira — `jira_configs` | REST v2/v3 search, creation, templated fields, resolve/reopen and OAuth2. |
| Mattermost — `mattermost_configs` | Channel overrides, attachments, props and priority. |
| Microsoft Teams — `msteams_configs` | Legacy connector MessageCard defaults against a stub. |
| Microsoft Teams v2 — `msteamsv2_configs` | Workflows Adaptive Card and inherited HTTP settings. |
| OpsGenie — `opsgenie_configs` | Alias deduplication, responders, update/close, priority, timeout and retries. |
| PagerDuty — `pagerduty_configs` | Events v1/v2, trigger/resolve, dedup keys, details, links, images and errors. |
| Pushover — `pushover_configs` | Recipient/application keys, priority, retry/expiry and length. |
| Rocket.Chat — `rocketchat_configs` | Token and ID, channels, notifications and attachments/actions including `message_text`. |
| Slack — `slack_configs` | Webhook and bot-token modes, attachments/actions, updates, threads and `Retry-After`. |
| Splunk On-Call (VictorOps) — `victorops_configs` | Routing key, message types, entity identity, state and custom fields. |
| Telegram — `telegram_configs` | Send-only Bot API, chat ID/file, topic, parse modes, notification settings, visible HTML length, timeout and token redaction. Interactive commands and callbacks are excluded. |
| Webex — `webex_configs` | Room, Markdown, Unicode truncation and `Retry-After`. |
| Generic webhook — `webhook_configs` | Versioned payload, group key, truncation, `notification_reason`, templated JSON, timeout and response handling. |
| WeChat — `wechat_configs` | Token acquisition/refresh, application, recipients, templates and errors. |

## APIs, UI, tooling and integrations

API paths below are root-relative. Check external route prefixes separately.
Check methods, status codes, schema, filters, ordering and error behavior
using both raw requests and the pinned clients.

| Surface | Status | What must match and how to verify it |
|---|---|---|
| API v2 alerts | Partial | [GET alerts and groups](../../backend/internal/httpapi/active_test.go) cover filters including `receiver_matchers` and rendered route labels. Processing is synchronous. When several sources inhibit a target, the chosen source can differ. See POST results below. |
| API v2 status and receivers | Partial | Receivers expose labels and matcher filtering. [Status](../../backend/internal/httpapi/v2status.go) reports local gossip peers and public routing YAML. [Grafana](../guides/grafana.md) and remote amtool tests cover nested routes. CEL has only a fallback projection. |
| API v2 silences | Partial | [Differential tests](../../test/compat/silences.py) cover validation, errors, exact filters, replacement and cancellation. [Client tests](../../test/compat/amtool.py) exercise active and scheduled edits, expiry and recovery. Local limits and access policies apply. |
| Experimental RPC API | Absent | [HTTP server](../../backend/internal/httpapi/server.go) lacks [GetStatus][rpc] over Connect, gRPC and gRPC-Web, health and reflection. |
| HTTP management and security | Implemented | [Probe aliases][management] share the native probe policy; HTTP reload is opt-in. [Web tests](../../test/ui/web.js) cover [TLS/mTLS][https], API v2 CORS and path prefixes. AlertForge owns `/api/v1`. |
| Web UI | Partial | [Chromium tests](../../test/ui/smoke.js) cover search, deep links, timeline, replay, policy preview, incidents, silences and unavailable data. Compare [upstream][ui] grouping, receiver views, silence links, cluster/config visibility, prefixes and auth. |
| `amtool` and equivalent tooling | Partial | [Client fixture](../../test/compat/amtool.py) compares disabled cluster status, alert add/query and silence add/query/expire. [Offline fixtures](#offline-validation-evidence) use pinned validation and route tests; [native CLI](../../backend/cmd/alertforge/main.go) validates, traces and compares. No standalone template renderer. Check [amtool][tool] silence update/import, config and route display, output modes, exits, client options, completion and manuals. |
| Prometheus and other senders | Implemented | [E2E probes](../../test/e2e/probe.py) check real Prometheus and VMAlert traffic, source isolation and renewals across restart. Compare sender resolution and outage retries; Prometheus Operator deployment remains unverified. |
| Metrics, logs and tracing | Partial | Native metrics include [outbox](notifications.md), [worker election](../guides/ha.md) and [gossip](../guides/gossip.md). Compare labels, limits, notification and silence logs and [mixin][mixin] queries. Upstream tracing is [assessment-only](../guides/import.md#reading-the-assessment); no collector export. |
| Experimental event recorder | Absent | [Native events](events.md) are ingested observations. No [events/v2][events] JSON/protobuf export, selection, batching or file, HTTP, Kafka and stdout sinks. |
| Operating and packaging workflows | Partial | [Local checks](../release-gates.md) cover contracts, upgrades, restores, archives and offline Helm rendering. Compare flags, limits, snapshots, signals and memory controls. Verify cluster install/upgrade, non-root image, published digests and [dashboards](../guides/grafana.md). |
| Companion and Gateway (AlertForge) | Implemented | [Companion](../../test/alertmanager/companion.py) exercises grouped webhooks, reconciliation, silences and restart. [Gateway](../../test/alertmanager/gateway.py) checks identities, renewal, severity changes, resolution and loop prevention. Verify HA failover, gaps, truncation and [manual fallback](../guides/gateway.md). |
| Replay, correlation and incidents (AlertForge) | Implemented | [Read-only playback](../adr/0012-replay.md) orders recorded transitions by time and sequence. Tests cover [live/replay correlation](../../backend/internal/httpapi/rules_test.go), [incident restart](../../backend/internal/storage/incidents_test.go) and [evidence separation](../../backend/internal/comparison/comparison_test.go). Repeat with fixed inputs and clock; separate stores lack a joint snapshot. |
| Notification Outbox (AlertForge) | Implemented | [Storage tests](../../backend/internal/storage/notifications_test.go) cover transactional jobs, rollback, obsolete work, leases and retries. [Dispatch](../adr/0029-live-delivery.md) preserves per-integration order. Fault-test commit/send/ACK boundaries; lost ACKs can duplicate delivery. |
| OIDC, RBAC and audit (AlertForge) | Partial | [Keycloak and Chromium](../../test/ui/keycloak.js) exercise authorization code with PKCE, group and subject roles, UI and API denial, independent bearer ingestion, session expiry, logout and restart. [Audit](../guides/access.md#administrative-history) covers committed silence changes only, not configuration changes or denials. Sessions are process-local. |

## Prometheus protocol scope and API v2 evidence

For Prometheus and VMAlert senders, configure the Alertmanager **v2**
notification protocol: HTTP `POST /api/v2/alerts`, `application/json`, an
uncompressed array of alert objects. Enable an [ingestion policy](../adr/0008-access-policies.md)
on the service listener. Native mode accepts up to 1,000 alerts and 2 MiB per
request. Default success is `204`; `server.alertmanager_ingest: true`
allows 10,000 alerts and 4 MiB per request without separate limits on label
and annotation counts or field lengths. The compatibility endpoint
returns `200` on success and can commit valid siblings before returning
`400`. Success acknowledges local State, not downstream delivery.
`GET /metrics` is a Prometheus scrape endpoint. Remote Write, Remote Read,
PromQL, rule evaluation and Alertmanager API v1 are outside this contract.
AlertForge's [native API](../openapi.yaml), [Companion webhook](../guides/companion.md)
and [Gateway publisher](../guides/gateway.md) are separate interfaces.

Run the [alert checks](../../test/compat/api_v2.py) and [silence checks](../../test/compat/silences.py) from the repository root
with Python 3.11+ and the extracted v0.35.1 release directory:

```sh
task build
AM_BIN=/path/to/extracted-release task test:api-v2
```

`AF_BIN` can override `bin/alertforge`. The fixture checks the baseline
version, prints both executable SHA-256 values and starts two single-node
processes on ephemeral loopback ports with disposable storage. Alertmanager
has clustering disabled and one `sink` receiver without integrations.
AlertForge uses SQLite, anonymous access, `server.alertmanager_ingest: true`
and a shadow route to `sink`. Both receive the same synthetic
HTTP requests. Relative to the UTC test clock, the explicit period starts
at −60 s, renews from +300 s to +600 s and resolves at −1 s. The second
alert omits both timestamps. Native history is a separate observation
point, never a substitute for a successful v2 read.

Local run on 2026-12-24 (darwin/arm64, [archive checksum below](#offline-validation-evidence),
AlertForge development tree based on `1fefdd9`):

| Fixture | Baseline: Alertmanager v0.35.1 | Observed: AlertForge |
|---|---|---|
| `batch`, `retry`, `renew` | 200, empty body; stable fingerprints; updated UTF-8 annotation and lease | 200; matching fingerprints, annotations, receivers, status, explicit period and generator link |
| `empty`, `malformed` | `[]` → 200; truncated JSON → 400 with JSON error object | Same |
| `mixed`, `partial-ingest` | 400 with JSON string for empty labels; valid sibling visible | Same |
| `multiple-errors`, `future-retry`, `end-only-state` | Ordered rejection messages, valid siblings committed, future timestamps preserved across retry, inferred resolution | Same on v2 reads; [native period semantics](../adr/0034-v2-wire-metadata.md) differ |
| `query-binder`, `filter-error` | Last scalar value, default on empty flag, invalid receiver or matcher returns 400 with a JSON string | Same for tested inputs |
| `resolve`, `resolved` | 200; resolved alert absent from active list | 200; native history also records `resolved` and supplied end |
| `batch-state`, `filter`, `receivers` | 200; exact and combined regex/negative/receiver filters select one alert; one receiver | 200 with matching results |
| `groups`, `status` | 200; two groups by alert name, cluster disabled | 200; matching groups, actual AlertForge version, gossip disabled |
| `create`, `lookup`, `update`, `silences`, `expire`, `expired` | 200; same ID across comment edit, active → expired after DELETE | Same lifecycle, including suppression and recovery |

The [period comparison](../../test/compat/api_v2.py) also checks
overlaps, out-of-order starts, shorter leases, resolutions and reopening
the same start. These semantics require `server.alertmanager_ingest: true`;
see [ADR 0036](../adr/0036-alertmanager-periods.md) for native history and
replication differences.

Active reads exclude passive Companion observations and closed periods.
Two sources with identical labels produce separate rows with the same v2
fingerprint. Without routing there are no selected receivers. Route calendars
are evaluated per selected group at read time. `muted=false` can hide one
route while keeping another for the same alert. The flat list does not
inherit route calendar status. V2 silence writes use a [weighted matcher
budget](suppression.md), including support for the 17-matcher differential
fixture. Silence windows and inhibition are checked
at read time. `inhibitedBy` contains the source alert fingerprint for the
first matching rule. Active snapshots allow 125,000 rows and 128 MiB of stored JSON.
The response has a separate 128 MiB budget. Exceeding a limit returns 503
rather than a partial result. Live receivers follow file order. Without a
receiver file the API sorts the receiver names derived from routing.

Pass means the recorded differences reproduced. A changed result fails
the fixture and requires review. This run covers raw HTTP only; it does
not establish automatic expiry, full filter semantics,
authenticated or split listeners, real sender retries, RPC, delivery or HA.
There is no simulation or receiver-delivery evidence in this fixture.

## Grafana client acceptance

`task test:grafana-am` passed with Grafana 13.4.1 and Chromium: built-in
Prometheus Alertmanager source Test, grouped alerts, notification configuration,
silence preview and creation, edit, expiry, suppression and recovery. Both
Grafana proxy paths parsed status. This is separate from the
[Prometheus and Infinity dashboard](../guides/grafana.md).

- Compare forwarding Grafana-managed alerts and read-only contact points, policies
  and templates. Confirm reader permissions cannot mutate silences.
- Exercise the Camptocamp Prometheus Alertmanager data source on a supported
  Grafana version. Switch only the server URL. Compare existing table and
  stat panels with receiver, label, active, silenced and inhibited filters.
- Verify API and ingestion routing with split listeners and separate
  credentials. The read-only Infinity credential must never grant writes.

## Cluster and HA

These are Stage 20 checks for a full-parity claim. Compare with the tagged
[HA design and operating guide][ha], from normal operation to faults.
Compare each topology separately. The PostgreSQL sender-loss sample
below does not measure autonomous SQLite failover.

| Area | Status | Required evidence |
|---|---|---|
| Shared PostgreSQL | Implemented | [Three-process results](../../test/ha/README.md) cover leader loss, interrupted write retry, expiry and rejoin. [Storage tests](../../backend/internal/storage/ha_test.go) cover silence conflicts and job takeover. Writes require a writable primary; verify TLS, promotion fencing and rolling replacement. |
| Autonomous SQLite peers | Implemented | [Encrypted gossip](../guides/gossip.md) exposes local membership via API v2. The [three-process fixture](../../test/compat/gossip.py) checks cross-node alert updates, incident and silence convergence, receipt sharing, sender loss and rejoin. History and leases stay local; a local ACK does not guarantee replication. |
| Partition and delivery guarantees | Partial | SQLite peers stagger sends without quorum. [Local testing](../guides/gossip.md#behavior-and-limits) saw a duplicate resolution when the sender died before receipt propagation. A [live 2+1 partition](../../test/compat/partition.py) exercises independent delivery and convergence after healing. Compare asymmetric isolation, clock skew and retention under load. |

### Sender loss fixture

Run `task build` and `AM_BIN=/path/to/extracted-release task test:ha-delivery`.
The [fixture](../../test/compat/ha.py) starts two gossip peers, then two AlertForge
instances sharing PostgreSQL 17. Send the same firing alert to both peers,
kill the sender after delivery, then submit the original and a new group
to the survivor. With one-second group wait, two-second upstream peer
timeout and a six-second observation window, the local sample was:

| Pair | Initial webhook | New group after resubmission | Counts before / after |
|---|---:|---:|---:|
| Alertmanager v0.35.1 | 1.003 s | 3.018 s | 1 / 1 |
| AlertForge (shared PostgreSQL) | 1.923 s | 1.041 s | 1 / 1 |

This run saw no duplicate. It did not interrupt a send between receiver
acceptance and ACK, simulate an isolated database primary or measure
worst-case takeover latency.

## Offline validation evidence

The [offline importer](../guides/import.md) implements a subset of the contract below.
Live routing, matcher modes and notification delivery remain separate gates.
Run `task build`, then `AM_BIN=/path/to/extracted-release task test:routes`
with both v0.35.1 executables from the same verified release archive.
The [test](../../test/compat/routes.py) prints binary hashes. Record those,
the release archive checksum and `git rev-parse HEAD` alongside the result.
For darwin-arm64 the v0.35.1 archive SHA-256 is
`c4d75dabccde271a4cb9d1df07386776070c0c60bc4e3e9888278067bba43455`.

| Fixture | Expected and observed result on v0.35.1 | Scope |
|---|---|---|
| `routes-v1` | `fanout` → audit, oncall; `inherited` and `parent` → platform; `missing` → archive; `anchored` → fallback; `continue` → audit | Isolated loopback Alertmanager, no peers or integrations. Compare API receiver sets, ordered amtool results and CEL decisions at a fixed fixture time. No timing predicates. |
| `assessment-v1` | `amtool check-config` accepted all 18 integrations; all 18 appeared in diagnostics, with inline bindings redacted and `deployable: false`. | Local validation only. No integrations contacted. |
| `legacy-v1` | `included` → ops; `debug`, `excluded` and `prefix` → fallback. Removing the template blocked the candidate. | Compare amtool and CEL on legacy maps, `!=`, `!~` and anchored matching. Check a template glob inside the supplied root. |

## Live migration evidence

After `task build`, run `AM_BIN=/path/to/v0.35.1 task test:migration`.
The [fixture](../../test/compat/migration.py) runs the original server and a
fresh AlertForge instance using the generated live configuration, with the
source directory moved away. Each received the same 11 alert identities.
Eight firing and eight resolved webhook requests per server matched by URL,
receiver, group labels, rendered route labels, status and member labels
after excluding `alertforge_source`. When the inhibition source resolved
with its targets, the group resolution included both the previously
inhibited and the previously visible sibling. The test does not compare
timestamps, HTTP headers, retry timing or other providers.

The same fixture compares ten active API groups, including rendered
`routeLabels`, and remote `amtool config routes show` and `test` results.
It also compares filter acceptance on alerts, groups, receivers and
silences in fallback, classic and UTF-8 strict modes.

A second fixture selects the last of 500 sibling routes with 50 inherited
grouping labels. Four alerts from two senders produced two webhook groups
on both servers, including a control differing only in the last grouping
key among those 50. Enabling `group_by_source` on AlertForge produced
three groups. The test checks each member's source as well as group labels.

## Configuration import contract

[Migration](../guides/import.md) can generate a private shadow/live pair and a
redacted summary with `--output`. The separate CEL assessment reports
`deployable: false`. Neither starts receiver traffic or imports live state.
[Native database transfer](../guides/transfer.md)
is separate from upstream silence migration. The following are acceptance
requirements, not a list of implemented mappings.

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
- For each in-scope contract publish fixture IDs, commands, expected and actual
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
