# AlertForge on Kubernetes

Chart `0.1.0` is a local preview. Run `sh test/helm/run.sh` from the repository
root for offline lint and render checks. To package it, run
`helm package deploy/helm/alertforge`. The chart version and image tag are
independent; the default tag comes from `appVersion`.

## Single-instance SQLite

Build the matching image and preload `alertforge:0.1.0` on every eligible
node (`image.pullPolicy: Never`). For a registry, set `image.repository`,
`image.tag` and `image.pullPolicy=IfNotPresent` to use your verified build.
The examples assume an existing, network-isolated `alerts` namespace.

```sh
docker build --build-arg VERSION=0.1.0 -t alertforge:0.1.0 .
# Load the image into your cluster's node runtimes before installation.
helm install demo deploy/helm/alertforge -n alerts --wait
kubectl -n alerts port-forward svc/af-demo 9093:9093
```

Check `curl -fsS http://127.0.0.1:9093/readyz` in another terminal. The
[image configuration](../../deploy/compose/configs/container.yaml) disables ingestion, reads
and UI. Only probes and metrics are open. The Service is ClusterIP; restrict
pod access with network policy and terminate TLS before exposing any routes.
Pods run as UID/GID 65532 with a read-only root and no API token.

SQLite migrates on startup. The Deployment uses `Recreate` and one replica.
Use a filesystem supporting SQLite WAL, locking and writable group 65532
at `/data`. The 2 GiB ReadWriteOnce claim uses the default StorageClass;
override `storage.sqlite.size` or `storage.sqlite.storageClassName` before
install. Helm keeps the claim on uninstall. To reuse it after stopping the
old writer, set `storage.sqlite.existingClaim=af-demo`. ReadWriteOnce does
not prevent two writers on one node. Never autoscale SQLite or share its
claim between releases.

## External configuration and PostgreSQL

`existingSecret` names a Secret in the release namespace. All keys mount
read-only under `/run/secrets`. Include `alertforge.yaml`, any policy files
and credentials it references. Use absolute paths, `server.listen: ":9093"`
and anonymous `auth.probes` for kubelet. Configure [access policies](../reference/configuration.md#access-policies)
before enabling traffic. For custom SQLite keep the database under `/data`.
Helm cannot check whether a Secret matches `storage.driver`. Validate the
file offline and change the Secret name on rotation to trigger a rollout.
Keep credentials out of Helm values and command arguments.

For multiple replicas use a dedicated external PostgreSQL 17+ database for
both state and history. All pods need the same configuration and database.
The [PostgreSQL example](../../deploy/compose/configs/postgres.yaml) expects `postgres-dsn`
as a second key. Prepare separate protected directories `migration` and
`runtime`, each containing that configuration and its own `postgres-dsn`
file pointing at the same database. Only the migration role needs DDL.

By default, **run the migration once as an operator before starting any replicas.**
Use the target image on a trusted host with database access and files
readable by UID 65532. Stop on any failure.

```sh
docker run --rm --read-only -v "$PWD/migration:/run/secrets:ro" \
  alertforge:0.1.0 migrate --config /run/secrets/alertforge.yaml
docker run --rm --read-only -v "$PWD/runtime:/run/secrets:ro" \
  alertforge:0.1.0 validate --config /run/secrets/alertforge.yaml
kubectl -n alerts create secret generic af-runtime-v1 \
  --from-file=runtime/alertforge.yaml --from-file=runtime/postgres-dsn
helm install shared deploy/helm/alertforge -n alerts --wait \
  --set storage.driver=postgres,existingSecret=af-runtime-v1,replicaCount=3 \
  --set monitoring.podAnnotations=true
```

### Optional PostgreSQL migration hook

Instead of running `migrate` manually, pre-create both Secrets in the release
namespace. The migration Secret must contain `alertforge.yaml` (the storage-only
PostgreSQL example is sufficient), `postgres-dsn` and any referenced CA files.
Both DSNs must target the same database and schema. Grant the runtime role
access to future tables and sequences through the migrator's default privileges
before installation. Keep DDL credentials out of the runtime Secret.

```yaml
storage:
  driver: postgres
existingSecret: af-runtime-v1
migrations:
  enabled: true
  existingSecret: af-migration-v1
```

With these values, `helm install` and `helm upgrade` run a single `pre-install,pre-upgrade`
Job using the target image. Helm waits for success before applying the Deployment.
The Job has a 180-second deadline and no retries. Successful Jobs are deleted;
inspect a failed `af-<release>-schema` Job before retrying, as the next hook
replaces it. A failure blocks the rollout but cannot undo committed SQL.
Keep the migration Secret available for upgrades. No hook runs on rollback.
The hook does not stop existing writers: for incompatible schema changes,
drain them and verify backups **before** invoking Helm.

Replica count alone does not guarantee failover. Test concurrent workers
and pod loss with the selected build. Browser sessions are process-local.
Before a schema upgrade, pause senders, stop all old writers, take a
[verified backup](backup.md), then run `helm upgrade` with the complete target
values. If the hook is disabled, migrate first. Helm rollback cannot undo database changes;
restore compatible data and configuration before restarting an older image.
Changing drivers requires [offline transfer](transfer.md).

## Monitor each pod

Use an independent Prometheus with Kubernetes pod discovery. The optional
annotations require a scraper configured to honor them. Alternatively use
this job for the `shared` release, without a second annotation-based job:

```yaml
scrape_configs:
  - job_name: alertforge
    kubernetes_sd_configs:
      - role: pod
        namespaces:
          names: [alerts]
    relabel_configs:
      - source_labels: [__meta_kubernetes_pod_label_app_kubernetes_io_name,
                        __meta_kubernetes_pod_label_app_kubernetes_io_instance,
                        __meta_kubernetes_pod_container_port_name]
        regex: 'alertforge;shared;http'
        action: keep
      - source_labels: [__meta_kubernetes_pod_name]
        target_label: instance
```

Scrape `/metrics` on each pod, including unready pods, rather than the
load-balanced Service. Supply scraper credentials if metrics are protected.
Check `up{job="alertforge"}` per instance, missing targets and available
replicas against the expected count. Monitor PostgreSQL independently;
do not sum shared database gauges across replicas.
