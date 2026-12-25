# AlertForge 0.1.0-rc.1 verification

Local run on 2026-12-24. Build commit
`5f5ec5365ae932f090155e3b13ad6db9312b571417dc288827f60bcd646d55be`.
The evidence covers a candidate, not a published Git tag. Reproduce from
that commit with the [release checks](../release-gates.md). The host was
macOS arm64 with Go 1.27.5 in the backend module, Node 26.13.1, Python
3.15.2, Task 3.54.0, Docker Engine 29.8.2 and Helm 4.3.1.

## HTTP comparison

Baseline: Alertmanager and amtool v0.35.1, darwin/arm64 release archive
SHA256 `c4d75dabccde271a4cb9d1df07386776070c0c60bc4e3e9888278067bba43455`.
The extracted Alertmanager executable had SHA256
`85e98a98250e1dc6a1c2adad79df1e200617df1a763001d7a8114e7d4bf66098`.
The local candidate executable extracted from the macOS release archive
had SHA256 `409dc17db952f26d9f769b82f58715c0d2096b1d4743b6efce093aa307906190`.

Run `task test:api-v2` with `AM_BIN` pointing to the verified upstream
directory and `AF_BIN` to the extracted candidate. The
[api-v2-v1 fixture](../../test/compat/api_v2.py) runs two standalone
processes on loopback. AlertForge uses SQLite, `alertmanager_ingest: true`,
shadow delivery, a one-second group wait, four-second group interval and
one-hour repeat. Both processes use the same synthetic batches and wall
clock. Anonymous reload is enabled **only for this isolated comparison**.

| Observation | Baseline | Candidate |
|---|---|---|
| GET `/-/healthy`, `/-/ready` | 200, `OK` | 200, `OK` |
| HEAD on both probes, POST `/-/reload` | 200, empty | 200, empty |
| 58 paired API v2 requests | 41 × 200, 13 × 400, 4 × 422 | Same code for every pair |
| Alerts, groups, receivers, status, filters and silence lifecycle | Fixture assertions on live responses | Passed, including empty acknowledgements, active membership and partial acceptance |
| Overlap, earlier starts, restart and reopen | Compared reported intervals and metadata | Passed |

The [silence fixture](../../test/compat/silences.py) also passed validation,
replacement, cancellation and wide matching. `task test:amtool` verified
cluster status, alert selection and silence operations. `task test:web`
verified HTTPS, mTLS, path prefix and CORS. `task test:reload` verified
authorized reload, rejected configurations and the previous working
webhook path. Grafana's built-in Alertmanager source created, edited and
expired a silence in `task test:grafana-am`.

These are field and behavior assertions, not a byte-for-byte match of
every JSON response. Native ingestion still returns 204. The
[compatibility matrix](alertmanager-compatibility.md) records limits,
intentional differences and out-of-scope upstream features.

## Decisions and actual delivery

- **Simulation:** `task test:routes` compared ordered offline routes and API
  receiver sets. It did not send notifications. `TestIncidentRecoveryDelivery`
  verified open, repeat, severity and membership updates, and resolution;
  recovery alone produced no update.
- **Observed:** `task test:migration` compared webhook paths, firing and
  resolved groups, routing labels and suppression, including 500 siblings
  and 50 grouping labels. `task test:telegram` used a local HTTP receiver;
  a restart and three-second recovery produced one opening and one closure.
- **Failover:** `task test:ha` found 603 distinct openings for 603
  occurrences. A database stall removed readiness, rejected writes and
  committed one retry. `task test:ha-delivery` observed one Before and one
  After webhook for each product within the six-second observation window.
  `task test:gossip` converged across three independent replicas.
  In `task test:partition`, both sides of a 2+1 partition independently
  delivered the shared alert: one duplicate and no missing alerts. After
  healing, membership returned in 1.17 s; alerts and the silence converged
  in 1.75 s. These are single-run measurements, not failover guarantees.

## Operations and distribution

`task check`, `task integration`, `task test:contracts` and `task test:ui`
passed. `task e2e` verified a single opening per source after restart with
Prometheus 3.5.0 and VMAlert 1.159.0. Companion and Gateway passed their
separate upstream exercises. `task test:upgrade` covered clean installation,
repeat migration and rollback on SQLite, PostgreSQL and hybrid storage,
then ran against a schema 8 preview binary. `task restore-test` passed on
all three layouts. `task test:helm` verified offline renders only.
The WebAssembly site built and `task test:demo` passed in Chromium.

`task test:oidc` verified real Keycloak login, role boundaries, denials,
logout, expiry and audit persistence. `task test:grafana` observed ten
Prometheus data-source panels and two Infinity tables in Chromium with
VictoriaMetrics and VMAlert. `task test:security` reported no reachable
Go advisories in source or binary and no npm audit findings across the
three lockfiles. `task test:package` and `task release:local VERSION=0.1.0-rc.1`
verified three CLI archives and native installation. Image and archive
checksums are specific to the build, not a promise of reproducible bytes.

Docker Hub rehearsal images (`docker.io/lykart/alertforge`, both linux/amd64
and linux/arm64):

| Tag | Index digest |
|---|---|
| `0.1.0-rc.1-7662287` | `sha256:bc876e003ef4911e812207ad104fd507f65c178a3966b2be7fb75ff6db2ea035` |
| `0.1.0-rc.1-5f5ec53` | `sha256:3cb4dbb36bc79ddf7064d81aa00762542f6a2e1ae9d80da7d4fb34e309e04632` |

Both platforms passed pull by platform digest, revision checks, `version`
and `validate`. On a fresh SQLite volume per architecture, a repeated
POST, upgrade, rollback, second upgrade and resolution preserved the
occurrence ID and fingerprint. Exactly one opening and one resolution
were recorded in shadow mode. No external delivery was attempted.

### PostgreSQL startup follow-up (`5135ac2`)

The updated Docker Hub image `docker.io/lykart/alertforge:0.1.0-rc.1-5135ac2`
initializes an empty PostgreSQL 17+ schema from `serve` using one application
role. No migration Job or second DSN is required. The earlier tags require
a pre-initialized database.

| Manifest | Digest |
|---|---|
| Index | `sha256:c8f45380f30e2666d52d4fb229968c17993d4626ae6959cdcfe938ce272be5a3` |
| linux/amd64 | `sha256:c7d3034c4802c1a27e8a10c8951a6b1a30ea462aca4b8f20be722a430fca42ce` |
| linux/arm64 | `sha256:94fe36f0100f718fbc5dcbde392197731040c007320dfa51c377392b722458e8` |

Both platforms passed pull by digest, revision checks, `version` and
`validate`, including the mounted [annotated configuration](../../examples/alertforge.full.yaml).
On linux/arm64 two containers shared a fresh PostgreSQL 17 database and
one non-superuser role. The schema was applied once. Switching between
`5135ac2` and `5f5ec53` twice preserved the occurrence ID, a single worker
leader after convergence and exactly one shadow opening and resolution.

Actual Kubernetes install, upgrade and rollback, Prometheus Operator,
hosted CI and GHCR/Helm OCI publication require separate evidence.
