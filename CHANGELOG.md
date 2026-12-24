# Changelog

## Unreleased

- Replicate current alert and incident heads between Gossip peers over TCP.
- Pass accepted generator links to notification templates and add a tested
  Telegram template example.

- Add opt-in encrypted Gossip HA with per-node SQLite, replicated silence
  heads and delivery receipts, peer status and metrics.

- Support Alertmanager v2 groups, status, audited silences and optional
  best-effort ingestion. Provision the built-in Grafana Alertmanager source.

- Add authenticated Alertmanager v2 reads for active alerts and receivers,
  with label matchers, suppression filters and active generator links.

- Ship a local Helm chart and expand OpenAPI to cover direct ingestion,
  probes and metrics. Add upgrade, rollback, client compatibility, webhook
  failover, database outage and package checks.

- Coordinate PostgreSQL background workers across replicas. Expose
  `alertforge_worker_leader` and reject read-only PostgreSQL State at readiness.

- Add optional OIDC sign-in, scoped roles and a transactional audit log
  for silence mutations. Schema 8 backfills existing revisions.
- Add verified offline transfer between SQLite and PostgreSQL.

- Use consistent dropdown menus and show timestamps in browser time or
  UTC. Keep the same instants when switching the display or editing forms.

- Switch between English and Russian in the web console without losing
  drafts or filters. Remember the selection in the browser.

- Add weighted events, atomic deduplication, source heartbeats and UTC
  daily summaries with bounded distinct counts. Requires schema 7.

- Publish selected direct alerts and synthetic incidents through the optional
  Alertmanager Gateway, with durable identities, lease renewal, suppression
  checks, explicit closures and counters in Notifications.

- Add optional Alertmanager Companion ingestion, API v2 reconciliation,
  passive suppression visibility, inferred-end evidence and Sources status.
  Requires schema 6.

- Add audited silences, separate write access, inhibition, maintenance
  and repeat windows, and suppression reasons in the console. Requires
  storage schema 5.

- Enable native opt-in delivery through all 18 Alertmanager v0.35.1
  integration types, with independent jobs, per-receiver pacing, template
  support and integration names in Notifications. Telegram is send-only.

- Add an opt-in transactional notification outbox, restart-safe timers,
  leased retries and a Notifications view. Schema 4 is required. Test
  delivery uses a local sink; shadow decisions never dispatch.

- Simulate alert and incident routing from recorded evidence in the CLI,
  API and Routing view. Explain bypass, suppression, grouping, repeat and
  escalation decisions without contacting receivers.

- Track shadow incidents with durable deadlines, member evidence, severity
  and flapping. Add read APIs and an Incidents view. Storage schema 3
  requires explicit migration for PostgreSQL and hybrid installations.

- Group recent firing occurrences by versioned CEL policies with source
  isolation, rolling windows and aggregates in the CLI, API and web console.

- Add a temporary Rules workspace with YAML highlighting, CEL validation,
  route previews and a side-by-side comparison linked from Replay.

- Check typed CEL rule sets and fixtures offline, compare two versions on a
  read-only replay, and assess Alertmanager v0.35.1 route imports.

- Add a server-backed operational overview, keyboard search, severity and
  duration indicators, and compact responsive views in both themes.

- Replay historical transitions with baseline snapshots, coverage warnings
  and step controls via the CLI, read API and embedded console.

- Embed the history UI, add a separate `auth.ui` policy and expose system
  health and retention settings through the read API.

## Passive Alert History — local 0.1.0 milestone (unpublished)

- Accept direct Prometheus Alerts API v2 batches from Prometheus and VMAlert.
- Track occurrences, renewals, explicit resolutions, expiry and supersession.
- Read filtered history, timelines and observed sources through the v1 API.
- Use SQLite, PostgreSQL 17+, or SQLite with asynchronous PostgreSQL history.
- Set independent Basic, Bearer or anonymous policies and split HTTP listeners.
- Configure retention, annotation redaction and sampling. Monitor the history
  queue, export lag, data loss and database allocation.

This is a single-instance, passive release. It does not send notifications,
serve a web UI, consume grouped Alertmanager webhooks or implement routing.
Keep existing notification destinations. The YAML schema is `v1alpha1`.
PostgreSQL requires explicit migration to storage schema 2. See
[installation and upgrades](docs/install.md).
