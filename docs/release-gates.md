# Compatibility and release checks

The first release candidate is `v0.1.0-rc.1`. A passing local suite verifies
the recorded expectations, including known differences. It does not qualify
the build for publication. The [roadmap](roadmap.md#release-gates) and
[versioned comparison](reference/alertmanager-compatibility.md) define the public gate.
See the [0.1.0-rc.1 run](reference/rc-0.1.0-1.md) for observed results.

## Supported contracts

- Use `POST /api/v2/alerts` for Prometheus-compatible JSON batches.
  Configure the sender for API v2, preserve starts across retries and
  handle a successful 204 by default. `server.alertmanager_ingest: true`
  enables 200 responses and partial acceptance on validation errors. See the
  [ingestion decision](adr/0007-ingestion.md) and [OpenAPI](openapi.yaml).
  Metrics are scraped at `/metrics`; this is not a remote-write endpoint.
- Use [Companion](guides/companion.md) for Alertmanager v4 grouped webhooks
  and optional v2 reconciliation, and [Gateway](guides/gateway.md) to publish
  selected subjects upstream. Neither mode is needed for standalone use.
- Use the native `/api/v1` resources for history, rules, simulation,
  notifications and silences. Never substitute native history for the
  upstream active-alert API. Use `GET /api/v2/alerts` and `GET /api/v2/receivers`
  for compatible reads. Groups, status and silences also use API v2.
  Silence writes require explicit `auth.silences`. See the matrix for remaining tooling,
  reload, protocol, UI and partition differences.
- Keep existing paths, methods, accepted input shapes and required response
  fields within an API version. Introduce incompatible changes under a new
  version with a migration guide. Clients must tolerate additional fields.
  Keep `alertforge.io/v1alpha1` document kinds explicit. Unknown fields
  fail validation. Preserve old configuration fixtures; a new incompatible
  configuration requires its own `apiVersion`. [Alertmanager import](guides/import.md)
  provides a selection assessment or a runnable private migration directory.
  Compare actual deliveries before switching senders.

## Reproduce from a full checkout

Use Go, Go Task, Node.js, Python 3.12+, Docker Compose, Helm and GoReleaser
v2. Preserve Git history for the preview binary and historical benchmarks.
Set `AM_BIN` to the verified directory with both v0.35.1 binaries.

```sh
task check
task test:security
task test:contracts
task integration
task test:ha
task test:ha-delivery
task test:gossip
task test:partition
task test:api-v2
task test:amtool
task test:reload
task test:routes
task test:migration
task test:companion test:gateway e2e
task test:telegram
task test:ui
task test:web
task test:grafana-am
task test:oidc
task restore-test
task test:upgrade
task test:helm
task test:package
```

`test:security` requires network access to the Go vulnerability database,
the Go module proxy and the npm registry. It checks Go source and binary
reachability and the console, website and browser test npm lockfiles.

`test:amtool` runs the pinned client against both servers to compare
standalone cluster status, alert submission, filtering and the silence
lifecycle. `test:oidc` requires OpenSSL 3+ and runs an isolated
[Keycloak browser test](guides/access.md#local-keycloak-test).

`test:contracts` regenerates types in a temporary directory, checks
request and response assignability against the frozen Stage 19 client and validates its six
configuration examples. Structural types do not prove semantic compatibility.
`test:upgrade` checks clean schema 1 installs, repeated migration, backups
and restores on SQLite, PostgreSQL and hybrid storage. Set
`ALERTFORGE_PREVIOUS_BIN` to an absolute path to the schema 8 preview binary
to also compare table definitions, rehearse the offline metadata conversion
and test the previous binary against the restored backup.
For preview schema 8 only, use `scripts/preview-v8.sql` from the source
checkout after stopping writers, verifying an empty export queue and backing
up both stores. Apply with stop-on-error separately to each database.
If either conversion fails, restore both backups before restarting the preview.
Use [the recovery procedure](guides/install.md) for an actual upgrade.

`test:package` checks **committed HEAD** in a disposable clone. It validates
three archive checksums, relative documentation links and all six console
screenshots. In binary archives, links to tests and backend sources point to
the packaged Git revision on GitHub and require that revision to be public.
The check also runs the native binary and Helm
lint from an extracted archive. No release is published. Preserve the
commit, tool versions, checksums, test output and observed differences
for every candidate. For `v0.1.0-rc.1`, use the recorded
[Kubernetes shadow installation](reference/rc-0.1.0-1.md#kubernetes-shadow-deployment-2026-12-25)
as deployment evidence. A Kubernetes version rollout, rollback, failover and
operator-managed scraping are not prerequisites for this prerelease.
For the stable release, verify Helm installation and upgrade separately.
Record actual OCI digests before announcing public availability.
Missing evidence for the stable HTTP contract or required deployment
paths blocks release. Optional upstream features are tracked separately.

See the [manual publication procedure](guides/release.md) for registry
checks, digest recording and release assets.
