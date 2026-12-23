# Changelog

## Unreleased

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
