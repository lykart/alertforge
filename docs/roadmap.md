# AlertForge roadmap

Stages are independently testable changes. Release numbers describe intended
scope, not dates. Keep the existing notification path active throughout
passive evaluation. No release automatically switches production routing.

## Release gates

The first local Passive Alert History build at Stage 7 is a **technical
milestone (not published)**. The first public release is **v0.1.0**. Its scope
is replacement through the stable Alertmanager HTTP API, plus AlertForge's
own workflows. The [compatibility matrix](reference/alertmanager-compatibility.md)
tracks client contracts and differences, including optional upstream features.

The public v0.1.0 gate requires:

- Acceptance of Stages 0–17, including 3.1 and 7.1: passive history,
  isolated replay, correlation and incidents, routing, Notification Outbox,
  native delivery, silences, inhibition, schedules, Companion and Gateway.
  Native delivery covers every baseline receiver, including outbound Telegram
  notifications. An interactive Telegram bot is outside this scope.
- Versioned evidence for stable API v2 and management endpoints, including
  real Prometheus, Grafana and amtool clients. See [ADR 0033](adr/0033-api-replacement.md).
- Embedded UI acceptance: Alerts, Timeline, Sources and System, plus
  native operational workflows.
- Stage 19 authentication, OIDC, scoped RBAC and administrative audit:
  exercise service credentials, interactive sign-in, authorization on API
  and UI actions, and audit records for privileged changes and denials.
- Published installation instructions that pass the Stage 7 clean-install
  exercise, a versioned Helm chart with a verified install and configuration rollout,
  tagged OCI images published to GHCR with recorded digests, and Grafana
  dashboards verified against Prometheus metrics for ingestion, storage and
  history lag, routing, suppression and delivery.
- Optional [Grafana integration](guides/grafana.md): test the built-in Alertmanager
  source and existing Camptocamp panels against the compatibility API.
  Use Prometheus for metrics and Infinity for extended reads. Add documented
  queries for each new UI resource, including replay, incidents, delivery,
  suppression and comparison. Verify time ranges, variables, annotations,
  cursor handling and server-side aggregates against known fixtures.
  A custom Grafana plugin is not a release requirement.
- A comparison report separating the pinned Alertmanager baseline, observed
  deliveries and AlertForge simulation, plus a redacted import report
  accounting for every configuration input and migration blocker.

Stage 20 HA is a release gate for v0.1.0. Stage 18 and data transfer in
Stage 19 are not release blockers. Keep the numbered implementation order;
release gates identify the minimum evidence required. Stage 21 gates v1.0.

## Passive Alert History

Stages 0–3 establish the CLI, configuration, operational endpoints, lifecycle
reducer, storage and Prometheus Alerts API v2 ingestion. Stage 3.1 adds
[group access policies and an optional internal listener](adr/0008-access-policies.md).

### Stage 4 — Read API

Expose occurrences, timelines, source status and observation gaps through
`GET /api/v1/alerts`, `/api/v1/alerts/{id}`, `/api/v1/alerts/{id}/timeline`
and `/api/v1/sources`. Add separate reader credentials, time and label
filters, bounded cursor pagination and an OpenAPI contract.

**Acceptance:** reader tokens cannot write and source tokens cannot read.
SQLite and PostgreSQL return equivalent pages on a fixed dataset. Explicit,
expired and superseded endings are distinguishable. Split deployments show
history lag or unavailability without blocking state writes.

### Stage 5 — Retention and operating limits

Add configurable retention, bounded cleanup, annotation redaction and
sampling, database size and export lag metrics, backups and restore guidance.
Start with 90 days of closed occurrences and 30 days of journal detail.

**Acceptance:** cleanup preserves active state, pending work and replay
boundaries. Restoring a backup passes integrity checks. Publish measured
latency, memory and disk growth for a documented workload.

### Stage 6 — End-to-end and failure tests

Automate direct Prometheus and VMAlert scenarios, retries, restarts,
clock boundaries, disk pressure and PostgreSQL outages. Exercise the parallel
notification path with a local test receiver.

**Acceptance:** duplicates never open a second occurrence, expired leases
survive restart correctly, and history export resumes without duplicate
changes. Disabling AlertForge leaves the existing receiver functional.

### Stage 7 — Passive technical milestone (not published)

Build local versioned archives, checksums and a non-root image. Document
installation, configuration, upgrades, supported databases and compatibility
limits.

**Acceptance:** a fresh user can deploy, ingest, query, restart and retrieve
the same history following only the standalone installation instructions
intended for publication. No notification sender is enabled or required.

### Stage 7.1 — Monorepo and embedded UI

Keep the Go backend and the React, Vite, Tailwind CSS and TypeScript frontend
in one repository. Generate the typed frontend client from the backend
OpenAPI contract. Embed the production UI assets in the Go binary and serve
them from the same origin. Start with Alerts, Timeline, Sources and System.

**Acceptance:** a clean checkout builds one runnable binary and container
with the embedded UI; running either requires no frontend server. Verify
generated-client drift in CI and exercise the four views against the real
API, including filters, pagination, route access, and degraded history
without presenting an outage as an empty result.

## Replay and rules

### Stage 8 — Historical replay

Add a replay CLI with a virtual clock, ordered changes, initial snapshots,
format versions and explicit gap handling.

**Acceptance:** replaying a fixed recording twice produces identical
transitions, including alerts open before the selected interval. Replay
cannot modify live state or send notifications.

### Stage 8.1 — Operational console

Expose server-side state and activity aggregates, keyboard search, compact
filters and responsive views with distinct severity and lifecycle indicators.

**Acceptance:** counts include all pages. Current state remains visible
during history outages. Mobile users can inspect alerts before opening filters.

### Stage 9 — Declarative rules and comparison

Compile and type-check versioned YAML rules with CEL, limit evaluation
cost, and add verification fixtures and baseline/candidate comparison.
Keep pinned Alertmanager baseline results, observed deliveries and offline
simulation separately attributable. Import Alertmanager configuration with
the diagnostics and evidence described in the compatibility matrix.

**Acceptance:** invalid rules fail offline with field-level diagnostics.
Comparisons report predicted changes and missing evidence separately from
real deliveries. Missed incidents require labeled ground truth.

### Stage 9.1 — Rules workspace

Validate YAML/CEL drafts, preview upstream route selection, and compare
simulated matches on recorded history from the console.

**Acceptance:** Replay carries its filters into the CEL rules tab of Rule comparison. Changes, additions,
removals and reordering are visible. Drafts cannot change the active policy,
read server files or trigger notifications.

## Correlation and incident tracking

### Stage 10 — Correlation

Add rule-scoped grouping, bounded windows, aggregates and policies for
missing labels, overlapping rules and rule updates.

**Acceptance:** replay and live evaluation agree on membership. Missing
labels never merge unrelated resources. Duplicate input does not inflate
aggregates or cross source boundaries without an explicit rule.

### Stage 11 — Incident lifecycle

Persist pending, active, recovering and resolved incidents, membership,
severity changes, flapping and decision explanations. Expose read APIs.

**Acceptance:** timers and membership survive restart. Every decision is
traceable to evidence and a rule version. Shadow mode emits no messages.

## Routing and delivery decisions

### Stage 12 — Policies and routing

Route both individual alerts and incidents. Add grouping deadlines, repeats,
escalation policies and a route tracing command.

**Acceptance:** fixture tests explain each selected or suppressed route.
Critical alerts can bypass correlation. Time-based decisions are replayable.

### Stage 13 — Notification outbox

Persist decisions and delivery jobs atomically with state. Add bounded retries,
deduplication, obsolete-job checks and delivery history.

**Acceptance:** crash tests cover commit, send and acknowledgement boundaries.
No stale retry reopens a resolved incident. Document possible duplicate sends
when a receiver accepts a request but its response is lost.

## Native delivery

### Stage 14 — Webhook and Telegram

Add opt-in receivers, templates, message limits, backoff and rate limiting.
Start with webhook and outbound Telegram; complete the baseline receiver
matrix for public v0.1.0.

**Acceptance:** test servers verify opening, escalation and resolution,
including invalid credentials, throttling and timeouts. Split-mode delivery
continues during a history outage. Logs contain no receiver credentials.

## Suppression

### Stage 15 — Silences, inhibition and schedules

[Native suppression](reference/suppression.md) includes audited silences, inhibition
matchers, maintenance windows and repeat schedules with explicit time
zones and separate write permissions.

**Acceptance:** suppressed alerts remain visible. Expiry, daylight saving
boundaries, restart and overlapping suppressions have deterministic tests.

## Optional Alertmanager integration

### Stage 16 — Companion

[Companion](guides/companion.md) supports grouped webhook ingestion and API v2 reconciliation, including
truncation, silences, HA duplicates and missing observations.

**Acceptance:** incomplete snapshots never trigger mass resolution. Mixed
groups preserve per-alert state. Inferred endings carry distinct evidence.

### Stage 17 — Gateway and publishing

[Gateway](guides/gateway.md) provides state publication to Alertmanager, lease renewal, synthetic incident
identities and explicit loop prevention.

**Acceptance:** verify against a real Alertmanager with a local receiver.
No feedback loop, stranded old severity or accidental suppression bypass.
Document fallback routing before enabling any production path.

## Additional inputs and administration

### Stage 18 — Discrete events and analytics

[Events](reference/events.md) supports weighted records with stable external IDs,
generic ingestion, source freshness, bounded distinct counts and daily summaries.

**Acceptance:** repeated and out-of-order events preserve totals. Source
silence during an outage cannot be mistaken for recovery.

### Stage 19 — Access and portability

[Access policies](guides/access.md) support optional OIDC, scoped roles and
administrative audit. [Offline transfer](guides/transfer.md) verifies data before commit.
Authentication, OIDC, RBAC and audit are public v0.1.0 gates; offline
database transfer can ship later.

**Acceptance:** permission tests cover read, ingest and administration.
Round trips preserve IDs, timestamps, journal order and pending jobs.

## Resilience and scale

### Stage 20 — Multi-instance PostgreSQL

[PostgreSQL replicas](guides/ha.md) coordinate timers, expiry, outbox leases and
recovery. [Local failover results](../test/ha/README.md) cover process loss
under concurrent ingestion. The ordered State writer remains serialized.
Validate externally visible HA behavior against the baseline before public v0.1.0.

**Acceptance:** failover and concurrent workers preserve lifecycle invariants.
Publish load results, failure modes, recovery objectives and independent
monitoring guidance. Each SQLite database has one owner.

### Stage 20.1 — Autonomous replicas

[Gossip HA](guides/gossip.md) coordinates independent SQLite processes. Check
silence convergence, webhook deduplication, loss of a sender, isolated
delivery and stale rejoin with `task test:gossip`. Exercise live 2+1 network
partitions with `task test:partition` and measure capacity separately before production use.

### Stage 20.2 — Incremental state exchange

Replicate current alert and incident heads through the encrypted peer
listener. Verify opening, renewal and resolution through different nodes,
incident convergence and recovery of missed updates after restart.
Acknowledgements remain local; see [ADR 0027](adr/0027-incremental-state.md).

## v1.0 — Stable standalone operation

### Stage 21 — Compatibility and release gates

[Release checks](release-gates.md) cover API and YAML compatibility,
supported Prometheus protocols, migration paths, upgrade and rollback.
Public acceptance still requires the outstanding compatibility evidence.

**Acceptance:** compatibility fixtures, fault tests, package verification
and clean-install exercises pass. Operators can run standalone without an
external Alertmanager. Maintain the versioned compatibility matrix and
document any remaining differences in the release scope.
