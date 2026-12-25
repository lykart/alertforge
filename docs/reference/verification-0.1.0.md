# AlertForge 0.1.0 pre-release verification

The [release checks](../release-gates.md) ran on 2026-12-24 and 2026-12-25
across local candidate builds. All 58 paired API v2 requests matched
Alertmanager's HTTP status codes. Recovery checks passed on all three
storage layouts. The Kubernetes deployment received a copy of the alert
stream without sending notifications.

## Test environment

The local test host ran
macOS arm64 with Go 1.27.5 in the backend module, Node 26.13.1, Python
3.15.2, Task 3.54.0, Docker Engine 29.8.2 and Helm 4.3.1.

## HTTP comparison

Baseline: Alertmanager and amtool v0.35.1, darwin/arm64 release archive
SHA256 `c4d75dabccde271a4cb9d1df07386776070c0c60bc4e3e9888278067bba43455`.
The extracted Alertmanager executable had SHA256
`85e98a98250e1dc6a1c2adad79df1e200617df1a763001d7a8114e7d4bf66098`.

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
  healing, membership returned in 1.17 s and 2.98 s across two runs.
  Alerts and the silence converged in 1.75 s and 3.58 s respectively.
  These observations are not failover guarantees.

## Integration, access and security

`task check`, `task integration`, `task test:contracts` and `task test:ui`
passed. `task e2e` verified a single opening per source after restart with
Prometheus 3.5.0 and VMAlert 1.159.0. Companion and Gateway passed their
separate upstream exercises.
The WebAssembly site built and `task test:demo` passed in Chromium.

`task test:oidc` verified real Keycloak login, role boundaries, denials,
logout, expiry and audit persistence. `task test:grafana` observed ten
Prometheus data-source panels and two Infinity tables in Chromium with
VictoriaMetrics and VMAlert. `task test:security` reported no reachable
Go advisories in source or binary and no npm audit findings across the
three lockfiles.

## Storage and recovery

`task test:upgrade` covered clean installation, repeated migration and
rollback on SQLite, PostgreSQL and hybrid storage, including conversion
from preview schema 8. `task restore-test` passed on all three layouts.

- **SQLite:** On Linux amd64 and arm64, a repeated POST, upgrade, rollback,
  second upgrade and resolution preserved the occurrence ID and fingerprint.
  Shadow mode recorded exactly one opening and one resolution.
- **PostgreSQL:** Two Linux arm64 containers shared a fresh PostgreSQL 17
  database and one non-superuser role. `serve` applied the schema once
  without a migration Job. Switching versions twice preserved the occurrence
  ID, a single worker leader after convergence and exactly one shadow
  opening and resolution.

## Kubernetes shadow deployment (2026-12-25)

Argo CD installed the Helm chart with a single replica, PostgreSQL for both State and History
and credentials mounted through CSI. Argo CD reported Synced and Healthy.
The running pod was ready, held worker leadership and reported available
history with no pending bytes or recorded drops. Historical observations
predating a configuration rollout were still readable afterward.

VMAlert sent the same stream to Alertmanager and AlertForge as independent
destinations. At the observation point the sender counters matched, neither
destination reported send errors, and the active label sets matched exactly
via API v2. AlertForge recorded both firing and resolved periods and an
active correlated incident. All inspected notification jobs were in shadow
mode with zero delivery attempts. This was a point-in-time comparison,
not proof of continuous delivery or equivalent notification policies.

All observed syncs used the same chart and image digests. The evidence
covers installation and configuration rollouts only. Kubernetes version
upgrades, rollback, multi-replica failover and operator-managed metric
collection were not tested in this cluster.

## Packaging and publication

`task test:package` and `task release:local VERSION=0.1.0-rc.1` verified CLI
archives for Linux amd64, Linux arm64 and macOS arm64. On macOS, the
extracted binary served the console on loopback. Chromium displayed the
first submitted alert, and its ID and opening event survived a restart.

`task test:helm` passed offline lint and rendering checks. In a local OCI
rehearsal, Linux amd64 and arm64 images passed `validate` and `version`
through the same index. The downloaded chart matched the uploaded archive.

Hosted CI and public artifact availability require separate verification.
The [release workflow](../guides/release.md) records the published GHCR
image index, platform manifests and Helm OCI digest in `digests.txt`.
