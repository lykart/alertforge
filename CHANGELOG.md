# Changelog

## v0.1.1

- Fix extra group notifications when only alert annotations change. For
  example, a new value in `summary` no longer triggers an `update` after
  `group_interval`. The next scheduled repeat uses the latest value.
  Active alerts and history still record the change. Routing traces follow
  the same rule, and a real change in group membership still triggers an update.
- Show only the credentials the web console can use for reads, silences
  and audit. A single method opens its form directly. Anonymous-only
  configurations hide **Reader access**. OIDC keeps its sign-in flow.

No database migration or configuration changes are required from v0.1.0.

## v0.1.0

First public release of AlertForge. Start the extracted binary with
`./alertforge serve` and open <http://127.0.0.1:9093/>. The bundled
configuration enables anonymous local access with SQLite and no delivery.

### Alertmanager compatibility

- Accept alerts from Prometheus and VMAlert. Enable
  `server.alertmanager_ingest` for Alertmanager v0.35.1 response codes,
  partial batch acceptance and overlapping alert periods.
- Expose API v2 alerts, groups, receivers, status and silences for Grafana
  and amtool. Report inhibition sources and route-specific mute intervals.
- [Import Alertmanager configurations](docs/guides/import.md) into separate
  shadow and live environments. Preserve route trees, grouping, calendars,
  templates and receiver settings. Live silences and history are not imported.
- Support HTTPS, client certificates, route prefixes, API v2 CORS,
  health and readiness probes, `SIGHUP` and opt-in `POST /-/reload`.
- Reconcile existing Alertmanager data through [Companion](docs/guides/companion.md)
  or forward selected alerts and incidents through [Gateway](docs/guides/gateway.md).

### Routing and delivery

- Compare routing plans and correlation groups against the active policy
  using the same recorded inputs for both versions.
- Evaluate CEL rules, correlate alerts into incidents and simulate routing
  against recorded history. Inspect grouping, inhibition, silences, repeat
  windows and escalation decisions before enabling delivery.
- Send through all 18 Alertmanager v0.35.1 integration types, including
  send-only Telegram. Delivery is disabled by default.
- Include member counts, alert descriptions, elapsed time and direct
  [incident links](examples/notifications/README.md#incidents) in Telegram templates.
- Avoid duplicate firing updates when an incident enters or leaves
  recovery with the same members, labels and severity.
- Persist notification jobs and timers across restarts. Pace receivers
  independently and retry live firing jobs up to eight times. Omit
  resolutions for known undelivered openings. See [delivery limits and
  recovery](docs/reference/notifications.md#capacity-and-recovery).

### History and operations

- Inspect active correlation rules and routes, follow groups to open
  incidents, and share direct incident links. Incidents and Notifications
  display the configured native delivery mode.
- Track alert periods, renewals, resolutions and expiry. Configure retention,
  annotation redaction and sampling. Record deduplicated events, source
  heartbeats and daily summaries.
- Explore timelines, replay changes and compare rule sets in the embedded
  English and Russian console. Use the CLI or native HTTP API for automation.
- Run SQLite, PostgreSQL 17+ or SQLite with asynchronous PostgreSQL history.
  Transfer data offline between database engines.
- Choose [PostgreSQL worker election](docs/guides/ha.md) or [encrypted Gossip](docs/guides/gossip.md)
  with autonomous SQLite replicas. Gossip replicates current alert and
  incident state, silences and delivery receipts. Monitor clock skew and
  deferred updates with `alertforge_gossip_clock_skew_total`.
- Build Linux amd64 and arm64 container images under a shared index.
  The [Helm chart](docs/guides/helm.md) generates configuration from values,
  supports existing Secrets or CSI mounts and offers single and HA profiles.
  The old preview migration Job and Secret-based server config are retired.
- Include the chart, [Grafana provisioning](docs/guides/grafana.md),
  OpenAPI contract, example rules and notification templates in binary archives.

### Access and upgrades

- Configure browser and service access independently. Use OIDC, scoped
  roles, Basic, bearer tokens or explicit anonymous access where supported.
  Audit silence changes, successful reloads and authenticated administrative
  denials separately from alert history. The System page uses the extended
  `/api/v1/audit/events` feed; `/api/v1/audit` retains its silence-only contract.
- Basic users require bcrypt cost **10–14**. Regenerate weaker hashes before
  upgrading. Update `golang.org/x/net` to v0.64.0 for GO-2026-7051 and
  check Go and npm advisories in CI.
- Storage starts at **schema 1**. SQLite and PostgreSQL 17+ migrate on
  startup. Hybrid History initializes in the background. Set `auto_migrate: false`
  on PostgreSQL for a separately managed schema. Follow the [upgrade and
  rollback instructions](docs/guides/install.md#storage-upgrades-and-rollback).
