# AlertForge

AlertForge is a standalone alert management engine for Prometheus-compatible
systems, written in Go. The goal is to turn related alerts into incidents and
let operators test routing and correlation rules against recorded history.

**v0.1.0 — Passive Alert History.** AlertForge accepts Prometheus alert
batches and exposes observed lifetimes through a [read API](docs/openapi.yaml).
There is no notification sender yet. Keep your existing notification path.

Start with the [installation and upgrade guide](docs/install.md) for a
binary archive or image. See the [release notes](CHANGELOG.md) for limits.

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

## Run from source

With Go 1.27.5 or later and Go Task v3:

```sh
task build
./bin/alertforge version
./bin/alertforge validate --config alertforge.yaml
./bin/alertforge migrate --config alertforge.yaml
./bin/alertforge serve --config alertforge.yaml
```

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

Without `auth` or `sources`, ingestion and reads are disabled and operational endpoints
are open. An explicit `auth.default` applies to every group, including
ingestion. Each group can override it with a complete policy:

| Group | Routes |
|---|---|
| `ingest` | `POST /api/v2/alerts` |
| `api` | `GET /api/v1/alerts`, detail, timeline and sources |
| `metrics` | `GET /metrics` |
| `probes` | `GET /healthz`, `GET /readyz` |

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
that address**. The read API stays on `listen` when enabled. Without an
internal listener, all routes use `listen`. Restrict access to the
internal port at the network layer. `none` works in any environment and
uses a fixed source (`anonymous` by default), ignoring claimed identities.
`auth.default: {type: none}` explicitly opens all groups including ingestion.

### Ingestion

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
`generatorURL` is accepted but not retained. Unknown fields, duplicate
keys and grouped Alertmanager webhooks are rejected.

Limits: 2 MiB per request, 1–1,000 alerts, up to 128 labels and 128
annotations per alert, 256 bytes per key and 16 KiB per value.
The whole batch succeeds (`204`) or fails. Check credentials (`401`),
payload (`400`), size (`413`) or media type (`415`) before resending.
Retry `503` with backoff.

### Read API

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
| `/api/v1/alerts` | Occurrences, newest start first |
| `/api/v1/alerts/{id}` | Latest significant snapshot of one occurrence |
| `/api/v1/alerts/{id}/timeline` | Changes in journal order, oldest first |
| `/api/v1/sources` | Known sources, last observation and active/total identity counts |

Filter occurrences by `source`, `status`, RFC 3339 `from` (inclusive)
and `to` (exclusive) on start time, and up to 16 exact `label=key=value`
matches. All predicates must match. Pages default to 10 items (maximum
20). Pass `nextCursor` as `cursor` with the same route and filters.
Pages reflect changes between requests. See [OpenAPI](docs/openapi.yaml).

History excludes unchanged heartbeats. For current freshness use `/sources`,
which reads state even when history is unavailable. Check `history.available`,
`pendingBytes` and `dropped` before interpreting a result. The gap timestamps
bound all recorded losses across sources. History routes return 503 when
the history database cannot be reached.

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

1. **Alert History (v0.1):** receive `POST /api/v2/alerts` directly from
   Prometheus or VMAlert, track alert lifetimes, and expose history and
   timelines. SQLite is the default, with PostgreSQL 17+ optional.
2. **Replay and correlation:** evaluate declarative rules against recorded
   observations, then run them live in shadow mode.
3. **Delivery:** add incident routing, suppression and reliable notification
   delivery. Support Alertmanager as an optional integration.

See the [architecture decisions](docs/adr/) and [contributing guide](CONTRIBUTING.md).

## License

[Apache License 2.0](LICENSE).
