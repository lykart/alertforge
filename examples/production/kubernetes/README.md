# Kubernetes: shared PostgreSQL

Use the repository's `deploy/helm/alertforge` chart with an existing
isolated `alerts` namespace and external PostgreSQL 17+ primary. Replace
the synthetic registry and tag in `values.yaml` with a verified immutable
build. Size the example resources under representative load. Arrange pod
spread across failure domains and disruption protection at the platform
level. The chart provides a ClusterIP Service; terminate HTTPS at a trusted
ingress, restrict pod traffic and keep `/metrics` private.

## Offline checks

Run from this directory. If copying it, set `chart` to the chart location.

```sh
chart=../../../deploy/helm/alertforge
helm lint "$chart" -f values.yaml
helm template shared "$chart" -n alerts -f values.yaml
../../../bin/alertforge validate --config alertforge.yaml
```

Check for three replicas, `af-runtime-v1` and the target image. Helm cannot
verify credentials or schema compatibility.

## Start

Prepare files outside source control on a trusted operator host. Allow
UID 65532 to read both directories for the Docker commands below. Use
separate migration and runtime roles, the same database and schema, and
direct or session-pooled connections with TLS `verify-full`. Budget eight
connections per pod. Grant DDL only to the migrator and ensure the runtime
role can use the migrated tables and sequences.

```sh
umask 077
mkdir runtime migration
cp alertforge.yaml runtime/
cp alertforge.yaml migration/
htpasswd -nB -C 12 operator | sed 's/:/: /' > runtime/users.yaml
openssl rand -hex -out runtime/ingest-token 32
openssl rand -hex -out runtime/metrics-token 32
```

Provision `runtime/postgres-dsn` and `migration/postgres-dsn` from the
secret manager. Include any required CA in each directory with the DSN
referencing its `/run/secrets/` path. Basic protects UI and reads; ingestion
and scraping use different Bearer tokens. Only probes are anonymous.
Silence writes, audit and reload are disabled.

**Optional Telegram:** delivery is off by default. Copy `routes.yaml` and
`receivers.yaml` to both directories. Add `telegram-token` and `telegram-chat`
(numeric chat ID) to `runtime/`. Uncomment `notifications` in both configuration
copies and set the HTTPS URL. Active alerts can notify on startup.

Confirm context, namespace, registry access and database target. Run the
following only for installation, with no writers. Stop on failure. The
chart defaults to manual migration. To have Helm run the migration instead,
follow the [optional PostgreSQL hook instructions](../../../docs/guides/helm.md#optional-postgresql-migration-hook)
and skip the manual `migrate` command below.

```sh
image=registry.example.test/monitoring/alertforge:build-001
docker run --rm --read-only -v "$PWD/runtime:/run/secrets:ro" \
  "$image" validate --config /run/secrets/alertforge.yaml
docker run --rm --read-only -v "$PWD/migration:/run/secrets:ro" \
  "$image" migrate --config /run/secrets/alertforge.yaml
kubectl -n alerts create secret generic af-runtime-v1 --from-file=runtime/
helm install shared "$chart" -n alerts -f values.yaml --wait
kubectl -n alerts port-forward svc/af-shared 9093:9093
```

In another terminal check `curl -fsS http://127.0.0.1:9093/readyz` and
`curl -fsS -u operator http://127.0.0.1:9093/api/v2/alerts`. Configure
the sender to use `runtime/ingest-token` over HTTPS. Store Secret data
encrypted at rest and restrict read access.

## Failover

Scrape each pod with the metrics token. Expect three ready endpoints and
exactly one `alertforge_worker_leader 1`. During a staging drill remove
the elected pod, verify ingestion through ingress and confirm election on
a survivor and recovery to three ready pods. Retry transient errors with
stable timestamps. Delivery can repeat. Database failover requires fencing
the old primary before promotion; check write access and election again.

## Backup, restore and upgrade

1. Pause senders, record a known timeline, suspend reconciliations and
   scale `deployment/af-shared` to zero. Wait for all writers to exit.
2. With protected libpq settings, run `pg_dump -Fc -f backup.dump alertforge`.
   Save checksums and the encrypted dump off-host. Retain the matching
   values, image and Secret version separately. Rehearse `pg_restore -1
   -d restored backup.dump` into an empty isolated database with matching
   roles. Compare the timeline with delivery blocked.
3. For backup alone, restore the replica count. For upgrade, prepare a
   versioned runtime Secret, update `existingSecret` and the image in
   `values.yaml`, repeat offline checks and run the target migration once.
   Run `helm upgrade shared "$chart" -n alerts -f values.yaml --wait`.
4. Verify readiness, election and authenticated ingestion before resuming.
   For rollback, stop new writers and restore compatible data, image and
   Secret together. Helm rollback cannot reverse database migrations.
