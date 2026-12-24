# AlertForge

AlertForge is a standalone alert management engine for Prometheus-compatible
systems, written in Go. The goal is to turn related alerts into incidents and
let operators test routing and correlation rules against recorded history.

**Development preview.** Run one instance with SQLite or hybrid storage,
or multiple instances with [shared PostgreSQL](docs/ha.md) or
[autonomous SQLite replicas](docs/gossip.md). AlertForge accepts
Prometheus alert batches, exposes observed lifetimes through a
[read API](docs/openapi.yaml) and compares rule sets against recorded history.
Optional [native delivery](docs/notifications.md) uses all 18 receiver types
from Alertmanager v0.35.1. Delivery is disabled by default.

Start with the [installation and upgrade guide](docs/install.md) for a
binary archive or image. See [Helm](docs/helm.md) for Kubernetes and
[release checks](docs/release-gates.md) for supported protocols and gaps.

## Quick start with Docker Compose

From the repository root, run:

```sh
docker compose up --build -d
```

Check the service:

```sh
curl -i http://127.0.0.1:9093/healthz
curl -i http://127.0.0.1:9093/readyz
curl -fsS http://127.0.0.1:9093/metrics | grep '^alertforge_build_info'
```

`/healthz` returns 200 while the server is alive. `/readyz` checks the state
database and its schema. During shutdown, an accepted readiness request may
return 503, but the server stops accepting new connections immediately.
`/metrics` exposes build information and runtime metrics in Prometheus format.

Use `docker compose logs -f` to follow logs and `docker compose down` to stop.
With [Go Task](https://taskfile.dev/installation/) v3, the shortcuts are
`task up`, `task logs` and `task down`.

Compose publishes only on loopback. If port 9093 is busy, run
`ALERTFORGE_PORT=19093 docker compose up --build -d` and use port 19093
in the checks above. The container runs as a non-root user with a read-only
root filesystem and a writable volume at `/data`. Compose mounts
[configs/container.yaml](configs/container.yaml) read-only by default.

### Local storage profiles

| Go Task command | State | History |
|---|---|---|
| `task up` | SQLite | Same SQLite file |
| `task up:postgres` | PostgreSQL 17 | Same PostgreSQL database |
| `task up:hybrid` | SQLite | Separate PostgreSQL database |
| `task integration` | Temporary SQLite files | Disposable PostgreSQL and SQLite tests |

The PostgreSQL tasks start the database, wait for readiness, run migrations
and start AlertForge. The profiles use independent datasets. Switching does
not transfer data. `task down` stops the stack and keeps named volumes.
Use `docker compose exec postgres psql -U alertforge -d alertforge` for
the PostgreSQL profile or `-d alertforge_history` for hybrid history.
These development databases use trust authentication on an internal network;
only the temporary test database publishes a random loopback port.

## Optional Grafana demo

Run `task up:grafana` and open [AlertForge Overview](http://127.0.0.1:3300/d/alertforge-overview/alertforge-overview).
The isolated local stack includes Grafana, Infinity, VictoriaMetrics,
VMAlert and hybrid storage. Allow a minute for samples to accumulate.
See [Grafana provisioning and API queries](docs/grafana.md).
Stop this demo with `task down:grafana`.

## Run from source

With Go 1.27.5 or later, Node.js 24 with npm and Go Task v3:

```sh
task build
./bin/alertforge version
./bin/alertforge validate --config alertforge.yaml
./bin/alertforge migrate --config alertforge.yaml
./bin/alertforge serve --config alertforge.yaml
```

## Web interface

The binary includes a UI at `/ui/` for the operational overview,
alert history, timelines, replay, rules, correlation, shadow incidents, routing traces, notifications,
silences, events, sources and system status. Silence writes require explicit permission.
Use **EN / RU** next to the theme control to change the interface language
without reloading. The console initially follows the browser language
(Russian or English, with English as fallback). An explicit selection
is saved in this browser when local storage is available. Alert labels,
annotations, YAML and server diagnostics retain their original format.
The globe menu switches between browser time (default) and UTC. This changes
timestamps and date-time inputs together. Filters and API requests preserve
the same instants. Enter ambiguous daylight-saving times in UTC. Daily
event summaries and their date filters always use UTC calendar days.
For a local trial, add these policies to the
loopback configuration before starting the server:

```yaml
auth:
  ui: {type: none}
  api: {type: none}
  ingest: {type: none, source_id: example}
```

Open [Overview](http://127.0.0.1:9093/ui/overview). Use Ctrl+K or Cmd+K
to find a section, an exact alert name or an occurrence UUID. In Alerts,
use the status selector or expand **Filters** for source, labels and dates.
The monitoring Compose
example enables the shell and requires the reader token from
`data/dev-reader-token` for API calls. Enter it in the UI for this tab.
Reader credentials entered in the UI are held in memory until reload or
removal. Browser-managed HTTP Basic credentials can persist separately.

## Configuration

`serve` and `validate` default to `alertforge.yaml` in the working directory.
The file must contain one YAML document, at most 1 MiB. Non-string keys, unknown fields,
duplicate keys and unsupported versions are rejected.

```yaml
apiVersion: alertforge.io/v1alpha1
kind: Configuration
server:
  listen: "127.0.0.1:9093"
storage:
  state:
    driver: sqlite
    path: data/alertforge.db
```

Use an IPv4 or bracketed IPv6 address and a port from 1 to 65535.
`:9093` binds all interfaces. Health, readiness and metrics are open by default.
If another service uses port 9093, copy the example to `alertforge.local.yaml`,
change the port and run `task serve -- --config alertforge.local.yaml`.
Restart to apply changes. SIGINT and SIGTERM allow up to ten seconds to drain
requests.

### Access policies

Without `auth` or `sources`, ingestion, UI and reads are disabled and operational endpoints
are open. An explicit `auth.default` applies to every group except
silence writes and audit reads. Each group can specify a complete policy:

| Group | Routes |
|---|---|
| `ingest` | `POST /api/v2/alerts`, `POST /api/v1/events` and the optional Companion webhook |
| `api` | `GET /api/v2/alerts`, `GET /api/v2/receivers`, `GET /api/v1/alerts`, detail, timeline, incidents, notifications, silences, suppression, sources, system, overview and replay; temporary `POST /api/v1/rules/*`, `POST /api/v1/correlation` and `POST /api/v1/routing/trace` simulations |
| `silences` | Create, edit and expire silences. Disabled unless explicitly configured. |
| `audit` | `GET /api/v1/audit` and the System audit log. Disabled unless explicitly configured. |
| `ui` | `GET /ui/` and its assets |
| `metrics` | `GET /metrics` |
| `probes` | `GET /healthz`, `GET /readyz` |

For `ui`, set `basic`, `none` or [OIDC with roles](docs/access.md).
See [offline transfer](docs/transfer.md) for verified SQLite ↔ PostgreSQL moves.
If the default is Bearer, override `ui`
explicitly for browser navigation: browsers cannot attach a custom Bearer
header on first load. Serving the shell never grants read access by itself.
Protect `api` independently. System status reports storage health, sizes,
export lag and retention windows without paths or connection strings.

For example, require HTTP Basic on all routes except probes:

```yaml
auth:
  default:
    type: basic
    users_file: /run/secrets/users.yaml
  probes:
    type: none
```

`users_file` is a YAML mapping from usernames to bcrypt hashes, not
cleartext passwords. To create a new file interactively:

```sh
umask 077
mkdir -p data
htpasswd -nB -C 10 operator | sed 's/:/: /' > data/users.yaml
```

Mount the file at the configured path. Use 1–128 unique usernames in the
same format as source IDs, bcrypt cost 4–14 and passwords of 1–72 bytes
without ASCII control characters. Basic ingestion uses the username as
the source ID. Use separate files for groups requiring distinct access.
Use TLS at the proxy for Basic and Bearer credentials.

To accept alerts without authentication inside a trusted network:

```yaml
server:
  listen: ":9093"
  internal_listen: ":9094"
auth:
  ingest:
    type: none
    source_id: cluster
  metrics:
    type: bearer
    sources:
      - id: scraper
        token_file: /run/secrets/scraper
  probes:
    type: none
```

With `internal_listen`, **ingestion, metrics and probes move exclusively to
that address**. The read API and UI stay on `listen` when enabled. Without an
internal listener, all routes use `listen`. Restrict access to the
internal port at the network layer. `none` works in any environment and
uses a fixed source (`anonymous` by default), ignoring claimed identities.
`auth.default: {type: none}` opens all groups except silence writes and audit reads.

### Ingestion

For weighted records with external IDs, use [Events](docs/events.md).
The console shows daily totals and source freshness at `/ui/events`.

To observe an existing Alertmanager, use the separate
[Companion webhook and reconciliation API](docs/companion.md).
The grouped webhook is not a direct alert array.

To publish selected alert and incident state to Alertmanager, see
[Gateway and fallback routing](docs/gateway.md). Gateway is an independent
opt-in: even with native delivery in `shadow`, it makes real API requests.

To enable bearer authentication for ingestion only:

```yaml
auth:
  ingest:
    type: bearer
    sources:
      - id: prometheus
        token_file: /run/secrets/prometheus-token
```

Top-level `sources` remains shorthand for this override and cannot be
combined with `auth.ingest`. Configure the sender with the same bearer
token. Each of up to 128 sources per policy needs a distinct token and file.
IDs match `[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}`. Store one RFC 6750 bearer
token (1–4096 bytes) per file. Restart after rotation. `validate` checks
configuration offline; `serve` checks the credentials before listening.

Send an uncompressed JSON array, for example:

```json
[{"labels":{"alertname":"HighLoad","instance":"example"},"annotations":{"summary":"Load is high"}}]
```

Send RFC 3339 `startsAt` and `endsAt` when available. A future end renews
a firing alert; an absent end gives it a five-minute lease. See the
[ingestion contract](docs/adr/0007-ingestion.md) for missing starts.
Active State retains HTTP(S) `generatorURL` links, excluding userinfo and
recognized credential parameters. Never send secrets in links. Links are
omitted from journal snapshots. Unknown fields, duplicate
keys and grouped Alertmanager webhooks are rejected.

Limits: 2 MiB per request, 1–1,000 alerts, up to 128 labels and 128
annotations per alert, 256 bytes per key and 16 KiB per value.
By default the whole batch succeeds (`204`) or fails. Check credentials (`401`),
payload (`400`), size (`413`) or media type (`415`) before resending.
Retry `503` with backoff.

Set `server.alertmanager_ingest: true` to opt into the Alertmanager response
contract on `POST /api/v2/alerts`. Successful requests, including `[]`,
return 200. Empty label values are removed. A 400 for an empty label set
or invalid period can accompany a commit of the other valid alerts.
Malformed JSON and structural errors still reject the whole request.

### Read API

`GET /api/v2/status` returns process and build metadata. `GET /api/v2/alerts/groups`
lists selected routing groups. `GET /api/v2/silences` and
`GET /api/v2/silence/{id}` read current local silences. Creating or updating
via `POST /api/v2/silences` and expiring via `DELETE /api/v2/silence/{id}`
require explicit `auth.silences` permission.

`GET /api/v2/alerts` reads active direct State leases, including the latest
heartbeat. Filter by repeated `filter` expressions, `receiver` (anchored regex),
`receiver_matchers`, `active`, `silenced` and `inhibited`. Alerts are processed
at commit, so `unprocessed` has no effect. `GET /api/v2/receivers` lists
configured names and public labels without integration settings. These reads
use the public listener and `auth.api`. See [compatibility limits](docs/alertmanager-compatibility.md).

Configure `auth.api` to grant read access to all sources. With no `api`
or `default` policy, read routes return 404. To grant a reader access
independently of senders, add this policy under `auth`:

```yaml
auth:
  api:
    type: bearer
    sources:
      - id: reader
        token_file: /run/secrets/reader-token
```

In this policy `id` names the reader. Use distinct bearer tokens for
ingestion and reading. `serve` rejects overlapping tokens unless both
groups inherit the same `auth.default`, which grants both permissions.

| GET route | Result |
|---|---|
| `/api/v1/overview` | Current counts and recorded activity for `window=1h`, `6h`, `24h` (default) or `7d` |
| `/api/v1/alerts` | Occurrences, newest start first |
| `/api/v1/alerts/{id}` | Latest significant snapshot of one occurrence |
| `/api/v1/alerts/{id}/timeline` | Changes in journal order, oldest first |
| `/api/v1/sources` | Known sources, last observation and active/total identity counts |
| `/api/v1/system` | Storage availability, allocation, retention and export lag |
| `/api/v1/replay` | Initial firing snapshots and ordered changes in an observation window |

Overview counts all current firing identities, including the subset with
`severity=critical`, and all known sources. The window only affects the
24 opening-count buckets, five most frequent alert names and eight latest
transitions by observation time. State and history are sampled separately.
When history is offline, `recording` is absent and current counts remain
available. Check export gaps and `outsideRetention` before comparing totals.

Filter occurrences by `source`, `status`, `muted=true|false` (current suppression;
only firing alerts can be muted), RFC 3339 `from` (inclusive)
and `to` (exclusive) on start time, and up to 16 exact `label=key=value`
matches. All predicates must match. Pages default to 10 items (maximum
20). Pass `nextCursor` as `cursor` with the same route and filters.
Pages reflect changes between requests. See [OpenAPI](docs/openapi.yaml).

History excludes unchanged heartbeats. For current freshness use `/sources`,
which reads state even when history is unavailable. Check `history.available`,
`pendingBytes` and `dropped` before interpreting a result. The gap timestamps
bound all recorded losses across sources. History routes return 503 when
the history database cannot be reached.

### Historical replay

Open `/ui/replay`, choose a UTC interval and select **Run simulation**.
Step through recorded transitions or use the slider. Replay reads existing
history without starting timers, delivering notifications or changing alerts.
The CLI opens existing stores read-only and requires the current schema:

```sh
./bin/alertforge replay --config alertforge.yaml \
  --from 2026-01-01T00:00:00Z --to 2026-01-02T00:00:00Z \
  --source example --label severity=critical
```

The equivalent read API call for a local anonymous trial:

```sh
curl -fsSG http://127.0.0.1:9093/api/v1/replay \
  --data-urlencode from=2026-01-01T00:00:00Z \
  --data-urlencode to=2026-01-02T00:00:00Z \
  --data-urlencode source=example --data-urlencode label=severity=critical
```

Both return JSON format version 1. `initial` holds the last firing snapshot
for each period still open immediately before `from`. `changes` is ordered
by **observation time** in `[from, to)` and journal sequence for ties.
`activeAtEnd` counts periods firing after those changes. Always inspect
`warnings` for retention, dropped records, pending exports or future time.
Results are limited to 10,000 snapshots and 32 MiB of stored JSON combined.
On HTTP 413, narrow the interval or filter by source and exact labels.
See [replay semantics](docs/adr/0012-replay.md).

### Offline rules

Open [Rules](http://127.0.0.1:9093/ui/rules) to edit and validate YAML,
preview Alertmanager receiver selection, and compare two versions on a
recorded interval. Select **Compare rules on this window** in Replay to
reuse its filters. The browser sends drafts to this server for evaluation;
it never activates them. Download your YAML before leaving the workspace.

Check a versioned YAML rule set and verify the exact ordered matches against
synthetic cases. This command works without a database or server:

```sh
bin/alertforge check-rules --rules examples/rules/candidate.yaml \
  --fixtures examples/rules/tests.yaml
```

Compare both versions on one read-only replay. Select a window with recorded
observations in your existing store:

```sh
bin/alertforge compare --config alertforge.yaml \
  --from 2026-01-01T00:00:00Z --to 2026-01-02T00:00:00Z \
  --baseline examples/rules/baseline.yaml --candidate examples/rules/candidate.yaml
```

`changedRows` counts changes to predicted matches. The candidate adds
`triage` for firing `HighLatency` warnings. Matches do not prove delivery.
See [rules and fixtures](docs/rules.md), [comparison evidence](docs/comparison.md)
and [offline Alertmanager import](docs/import.md).

### Shadow correlation

Open [Correlation](http://127.0.0.1:9093/ui/correlation) and select **Run
correlation**. The example groups recent firing occurrences by alert name
within each source and counts distinct instances. Expand a group to inspect
member timelines. **Freeze for replay** stops live refresh and retains the
exact cutoff for another run.

```sh
bin/alertforge correlate --policy examples/rules/correlation.yaml --check
bin/alertforge correlate --policy examples/rules/correlation.yaml \
  --config alertforge.yaml --at 2026-01-02T00:00:00Z
```

Omit `--at` for a current snapshot. The [correlation policy](docs/correlation.md)
operates on journal changes, so an alert renewed only by heartbeats can remain
active after it leaves a group. Results are temporary and do not send messages.

### Shadow incidents

To track an incident when two alerts fire on the same instance, add this
section to the server configuration and restart from the repository root:

```yaml
incidents:
  policy_file: examples/rules/correlation-by-instance.yaml
  min_members: 2
  wait: 10s
  stable_for: 1m
  flap_window: 15m
  flap_transitions: 4
```

Open [Incidents](http://127.0.0.1:9093/ui/incidents) and expand a row to
inspect membership, severity, deadlines and decision evidence. The example
groups by `environment`, `instance` and `cluster` within each source.
Tracking and delivery are separate opt-ins. See [incident lifecycle](docs/incidents.md)
and [schema upgrade instructions](docs/install.md#storage-upgrades-and-rollback).

### Trace routing decisions

Open [Routing](http://127.0.0.1:9093/ui/routing), choose a UTC interval and
select **Trace routes**. The example sends critical alerts directly to the
simulated `oncall` receiver and escalates incidents after five minutes.
Use **Planned notifications** to inspect the schedule and **Suppressed** to
see why a route did not fire. No policy is installed or message delivered.

```sh
bin/alertforge trace-routes --policy frontend/src/routing-example.yaml --check
bin/alertforge trace-routes --policy frontend/src/routing-example.yaml \
  --from 2026-01-01T10:00:00Z --to 2026-01-01T12:00:00Z
```

See [routing policies and virtual time](docs/routing.md).

### Persist notification decisions

Add the following to the server configuration when running from the repository root:

```yaml
notifications:
  policy_file: frontend/src/routing-example.yaml
  mode: test
```

Restart and open [Notifications](http://127.0.0.1:9093/ui/notifications).
`test` dispatches to a local sink only. The default `shadow` mode records
decisions without dispatch. Omit the section to disable planning.
For live delivery, set `mode: live` and supply `receivers_file` with
Alertmanager receiver definitions. See [configuration, examples and retry
semantics](docs/notifications.md).

### Silences, inhibition and schedules

Open [Silences](http://127.0.0.1:9093/ui/silences) to review revisions or
set a temporary mute. Configure `auth.silences` separately for operators.
For recurring windows and inhibition, set `notifications.suppression_file`
to [this example](examples/rules/suppression.yaml). Alerts and incidents
remain visible with reasons. See [suppression semantics](docs/suppression.md).

### Local monitoring demo

Run `task up:monitoring` with Docker Compose and OpenSSL. It generates
`data/dev-token` and `data/dev-reader-token` once, starts the hybrid profile and connects VMAlert
to VictoriaMetrics. The `AlertForgeDemo` rule evaluates `vector(1)` every
five seconds. After the first evaluation, check:

```sh
curl -fsS http://127.0.0.1:9093/metrics | grep '^alertforge_ingest_'
sed 's/^/Authorization: Bearer /' data/dev-reader-token |
  curl -fsS -H @- 'http://127.0.0.1:9093/api/v1/alerts?source=vmalert&label=alertname%3DAlertForgeDemo'
```

Expect `alertforge_ingest_observations_total{source="vmalert"}` to increase
on resends. Use `task down` before switching profiles. The demo shares
the hybrid database and retains history across restarts.

### Persistence

Omitting `storage` selects the SQLite configuration above. `serve` applies
embedded SQLite migrations automatically. For PostgreSQL 17+ run `migrate`
explicitly before first use and after upgrades. It updates schema only.
`validate` checks YAML offline; `migrate` and `serve` read `dsn_file` at
runtime. Supply a PostgreSQL connection string in a protected file.
See the [PostgreSQL](configs/postgres.yaml) and [hybrid](configs/hybrid.yaml)
examples. Omit `storage.history` to keep state and history together.

In hybrid mode AlertForge accepts local state changes during history outages.
Check `alertforge_history_up`, `alertforge_history_pending_bytes` and
`alertforge_history_dropped_total`. The queue defaults to 64 MiB of payload
(`storage.max_buffer_bytes: 0` selects the default). History can have gaps
after overflow. See [storage guarantees](docs/adr/0006-storage-contract.md).

### Retention and storage limits

```yaml
retention:
  occurrence_days: 90
  journal_days: 30
  annotation_sample_percent: 100
  redact_annotations: [private_note]
```

By default, keep closed periods for 90 days after the terminal observation
and journal detail for 30 days. Both values are 1–3650 days; the journal
window cannot exceed the occurrence window. Cleanup retains a boundary
snapshot and never removes current state. Hybrid cleanup defers while
exports are queued. Deleted pages may be reused without shrinking files.

Redaction removes exact annotation keys. Sampling (0–100%) selects a stable
subset of identities whose annotations are retained. Neither option removes
labels or lifecycle events. Changes apply to new observations; existing
records, queued payloads and backups are not scrubbed.

Monitor `alertforge_storage_database_size_bytes` and
`alertforge_history_export_lag_seconds` alongside filesystem free space.
See [retention semantics](docs/adr/0010-retention.md),
[backup and restore](docs/backup.md) and [workload measurements](docs/performance.md).

## Roadmap

See the [stage-by-stage roadmap and acceptance criteria](docs/roadmap.md).

1. **Alert History:** receive `POST /api/v2/alerts` directly from
   Prometheus or VMAlert, track alert lifetimes, and expose history and
   timelines. SQLite is the default, with PostgreSQL 17+ optional.
2. **Replay and correlation:** evaluate declarative rules against recorded
   observations, then run them live in shadow mode.
3. **Delivery:** add incident routing, suppression and reliable notification
   delivery. Support Alertmanager as an optional integration.

See the [architecture decisions](docs/adr/) and [contributing guide](CONTRIBUTING.md).

## License

[Apache License 2.0](LICENSE).
