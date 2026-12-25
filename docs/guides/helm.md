# AlertForge on Kubernetes

Start with the [profile matrix](../../examples/production/kubernetes/README.md)
and [chart defaults](../../deploy/helm/alertforge/values.yaml). From the
repository root, render a three-replica shadow deployment:

```sh
chart=deploy/helm/alertforge
profiles=examples/production/kubernetes
helm template shared "$chart" -n alerts -f "$profiles/values.yaml" \
  -f "$profiles/values-postgres-ha.yaml" -f "$profiles/values-shadow.yaml"
```

Run `task test:helm` for offline checks. Use `helm package "$chart"` to
package the source chart. Override its local image with a verified build.
The [release workflow](release.md) pins the published image by digest.

## Configuration and credentials

The chart generates a ConfigMap from `config` and `configFiles`, mounted
read-only at `/etc/alertforge`. It supplies the API version, kind, listener
addresses and default SQLite path. Use absolute paths for referenced files.
See the [server settings](../reference/configuration.md). Helm rejects
unknown configuration keys, invalid authentication types and malformed
route prefixes. Run `alertforge validate --config /etc/alertforge/alertforge.yaml`
with the intended image and mounted files to check application semantics.

Keep credentials out of values, ConfigMaps and command arguments. Mount a
pre-existing Secret with `existingSecret`, or supply a CSI volume and
service account. The application runs as UID/GID 65532 with a read-only
root filesystem and no automatic service account token mount. Check file
access for that identity. Changing a generated file changes the pod checksum.
Rotate external files using a versioned Secret name or a revision in
`podAnnotations` to restart all pods.

For a fresh installation, replace preview `storage.driver` with
`config.storage.state.driver`, `storage.sqlite` with `persistence`, and
`monitoring.podAnnotations` with explicit `podAnnotations` or `metrics`.
Move the old Secret's server configuration to `config`. The chart no longer
reads `alertforge.yaml` from a Secret or runs a migration hook.

## Storage and recovery

- SQLite and hybrid use `Recreate`, one replica and one ReadWriteOnce PVC.
  Supply `persistence.existingClaim` for a restored volume. The generated PVC
  survives uninstall; verify ownership and contents before reuse. Monitor the
  hybrid export queue and PostgreSQL History independently of readiness.
- PostgreSQL State needs one writable PostgreSQL 17+ database, no PVC.
  All replicas share the DSN. `serve` initializes the schema automatically.
  For restricted DDL, run `alertforge migrate` separately with an owner role
  and set `config.storage.state.auto_migrate: false` for runtime.
- The HA profile spreads pods by hostname on a best-effort basis. Verify actual
  placement and leader failover. A disruption budget covers voluntary evictions,
  not node loss. Browser sessions are local to each process. Gossip requires
  separate identities and volumes; use the [Gossip example](../../examples/production/gossip-ha/)
  instead of scaling a SQLite Deployment.

Before incompatible upgrades, pause senders, stop writers and verify a
[backup](backup.md). Keep the image, values and credential versions with
the recovery plan. Helm rollback does not revert SQL. Restore compatible
data before starting an older binary. Use [offline transfer](transfer.md)
to switch storage drivers.

## Network and monitoring

`service.ports.http` controls the public Service and container ports.
Adding `service.ports.internal` moves ingest, metrics and probes to a second
unprefixed HTTP listener. Restrict its network access. The Ingress forwards
only the public port and preserves `config.server.route_prefix`. Without a
second listener the public route also serves operational endpoints.
Use the internal listener with public mTLS. Keep `auth.probes.type: none`
and size `startupProbe` for schema initialization.

`metrics.enabled` creates one scrape resource. `auto` prefers VMServiceScrape
over ServiceMonitor. Select `victoriametrics` or `prometheus` explicitly
when both exist. Missing required CRDs fail rendering. Set `metrics.labels`
to match operator discovery and reference a dedicated token-only Secret via
`metrics.existingSecret` and `metrics.secretKey`. Scrape each pod and verify
targets in the operator. For annotation-based discovery use `podAnnotations`
instead. See [Grafana](grafana.md) for dashboards.
