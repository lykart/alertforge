# AlertForge roadmap

Stages are independently testable changes. Release numbers describe intended
scope, not dates. Keep the existing notification path active throughout
passive evaluation. No release automatically switches production routing.

## v0.1 — Passive Alert History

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

### Stage 7 — First release

Ship versioned archives, checksums and a non-root image. Document installation,
configuration, upgrades, supported databases and compatibility limits.

**Acceptance:** a fresh user can deploy, ingest, query, restart and retrieve
the same history following only published instructions. No notification
sender is enabled or required.

## v0.2 — Replay and rules

### Stage 8 — Historical replay

Add a replay CLI with a virtual clock, ordered changes, initial snapshots,
format versions and explicit gap handling.

**Acceptance:** replaying a fixed recording twice produces identical
transitions, including alerts open before the selected interval. Replay
cannot modify live state or send notifications.

### Stage 9 — Declarative rules and comparison

Compile and type-check versioned YAML rules with CEL, limit evaluation
cost, and add verification fixtures and baseline/candidate comparison.

**Acceptance:** invalid rules fail offline with field-level diagnostics.
Comparisons report predicted changes and missing evidence separately from
real deliveries. Missed incidents require labeled ground truth.

## v0.3 — Shadow incidents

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

## v0.4 — Routing and delivery decisions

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

## v0.5 — Native delivery

### Stage 14 — Webhook and Telegram

Add opt-in receivers, templates, message limits, backoff and rate limiting.

**Acceptance:** test servers verify opening, escalation and resolution,
including invalid credentials, throttling and timeouts. Split-mode delivery
continues during a history outage. Logs contain no receiver credentials.

## v0.6 — Suppression

### Stage 15 — Silences, inhibition and schedules

Add audited silences, inhibition matchers, maintenance windows and repeat
schedules with explicit time zones and permissions.

**Acceptance:** suppressed alerts remain visible. Expiry, daylight saving
boundaries, restart and overlapping suppressions have deterministic tests.

## v0.7 — Optional Alertmanager integration

### Stage 16 — Companion

Implement grouped webhook ingestion and API v2 reconciliation, including
truncation, silences, HA duplicates and missing observations.

**Acceptance:** incomplete snapshots never trigger mass resolution. Mixed
groups preserve per-alert state. Inferred endings carry distinct evidence.

### Stage 17 — Gateway and publishing

Add state publication to Alertmanager, lease renewal, synthetic incident
identities and explicit loop prevention.

**Acceptance:** verify against a real Alertmanager with a local receiver.
No feedback loop, stranded old severity or accidental suppression bypass.
Document fallback routing before enabling any production path.

## v0.8 — Additional inputs and administration

### Stage 18 — Discrete events and analytics

Add weighted events with stable external IDs, generic ingestion, source
freshness, bounded distinct counts and daily summaries.

**Acceptance:** repeated and out-of-order events preserve totals. Source
silence during an outage cannot be mistaken for recovery.

### Stage 19 — Access and portability

Add optional OIDC, scoped permissions, administrative audit records and
offline SQLite/PostgreSQL transfer with verification.

**Acceptance:** permission tests cover read, ingest and administration.
Round trips preserve IDs, timestamps, journal order and pending jobs.

## v0.9 — Resilience and scale

### Stage 20 — Multi-instance PostgreSQL

Replace single-writer bottlenecks where measurements justify it. Coordinate
timers, expiry, outbox leases and recovery across replicas.

**Acceptance:** failover and concurrent workers preserve lifecycle invariants.
Publish load results, failure modes, recovery objectives and independent
monitoring guidance. SQLite remains single-instance.

## v1.0 — Stable standalone operation

### Stage 21 — Compatibility and release gates

Stabilize public API and YAML contracts, document supported Prometheus
protocols and migration paths, and rehearse upgrade and rollback.

**Acceptance:** compatibility fixtures, fault tests, package verification
and clean-install exercises pass. Operators can run standalone without an
external Alertmanager. Full Alertmanager configuration parity is out of scope.
