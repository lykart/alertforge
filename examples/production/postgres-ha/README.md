# PostgreSQL HA: shared state and history

Caddy terminates HTTPS. HAProxy balances across three ready replicas.
PostgreSQL 17 elects one worker group by session lock. The bundled database
runs on a private bridge without TLS, with a non-superuser database owner
for both migration and runtime. It demonstrates application failover only.

For database HA, use an externally managed single writable primary. Remove
`postgres`, its volume and the internal database network; connect `migrate`
and the replicas to a network with access to the primary. Skip local DB
bootstrap, supply a `verify-full` DSN and trusted CA, and mount a separate
DDL credential for migration. Budget eight connections per instance and
use direct connections or session pooling, never transaction pooling.

## Start

Run in a fresh private copy of this directory on a trusted Docker host.
Use Compose v2+, OpenSSL, bcrypt-capable `htpasswd` and a verified local
`alertforge:dev` image (or set `ALERTFORGE_IMAGE` in `.env`). Pin image
digests for deployment. Only HTTPS is published. This one-host layout
cannot survive host loss.

Create credentials once. The parent must remain owner-only: the bind
mounts below allow container users to read files inside it. Use private
group ACLs instead on shared hosts. Stop on any command failure.

```sh
set -eu
chmod 700 .
umask 077
mkdir secrets
htpasswd -nB -C 12 operator | sed 's/:/: /' > secrets/users.yaml
test -s secrets/users.yaml
openssl rand -hex -out secrets/ingest-token 32
openssl rand -hex -out secrets/metrics-token 32
mkdir db-secrets
openssl rand -hex -out db-secrets/admin-password 32
openssl rand -hex -out db-secrets/app-password 32
{
  printf 'postgres://alertforge:'
  tr -d '\n' < db-secrets/app-password
  printf '@postgres:5432/alertforge?sslmode=disable\n'
} > secrets/postgres-dsn
chmod 755 db-secrets
chmod 444 db-secrets/*
chmod 755 secrets
chmod 444 secrets/*
docker compose config -q
for node in af1 af2 af3; do
  docker compose run --rm "$node" validate
done
docker compose up -d --wait postgres
docker compose run --rm migrate
docker compose up -d
docker compose ps
```

`init.sql` runs only on an empty database volume. Changing a password file
does not rotate a database role. Coordinate role and DSN rotation. Run
`migrate` once with writers stopped before every schema change.

For local checks, copy only Caddy's public root certificate. Wait for
readiness, then ingest a synthetic alert and read it with the operator
password. An unauthenticated API read should return 401.

```sh
docker compose cp caddy:/data/caddy/pki/authorities/local/root.crt ./local-ca.crt
url=https://localhost:8443
curl --cacert local-ca.crt -fsS "$url/readyz"
{ printf 'Authorization: Bearer '; cat secrets/ingest-token; } | \
  curl --cacert local-ca.crt -fsS -H @- -H 'Content-Type: application/json' \
    -d '[{"labels":{"alertname":"Smoke","cluster":"demo"}}]' "$url/api/v2/alerts"
curl --cacert local-ca.crt -fsS -u operator "$url/api/v2/alerts"
```

For public HTTPS set `SITE=alerts.example.test` (replace with your DNS
name) and `HTTPS_BIND=0.0.0.0:443` in `.env`, point DNS to the host and
allow TCP 443 for ACME TLS-ALPN and clients. Recreate Caddy, use the public
URL and system trust. Preserve its `/data` volume. Basic auth covers `/ui/`
and reads; silence writes, audit and HTTP reload are disabled. Scrape
`/metrics` directly on each private port 9093 with the separate metrics
Bearer token. Probes are anonymous. Protect the internal HTTP network.

## Optional Telegram

Delivery starts disabled. Copy `routes.yaml` and `receivers.yaml` into
`secrets/`. Provision `telegram-token` and `telegram-chat` there as single
lines (bot token and numeric chat ID), readable by UID 65532. Uncomment
`notifications` and its fields in `alertforge.yaml`, set the actual
external URL, validate and recreate the application containers together.
All active alerts may notify immediately. Test with a private chat first;
a lost acknowledgement can cause duplicate delivery.

## Failover

Check that exactly one replica reports `alertforge_worker_leader 1`.
Stop that replica (substitute its name below). A standby should take the
lock after session release. If the database fails, fence the former
primary before promotion; restore a single writable endpoint and verify
readiness and election. There is no offline queue or automatic promotion.

In a staging drill, run `docker compose stop af1`, wait for HAProxy to
remove it, repeat the HTTPS checks and run `docker compose start af1`.
Verify recovery on all three nodes. Retry transient failures during health
check convergence. Caddy and HAProxy each need redundancy across hosts for
end-to-end HA.

## Backup and restore

Pause senders, record a known timeline and stop every writer. Use a new
backup directory each time. Keep credentials and configuration separately.

```sh
umask 077
mkdir backup
docker compose stop af1 af2 af3
docker compose exec -T postgres pg_dump -U postgres -Fc alertforge > backup/store.dump
docker compose exec -T postgres pg_restore -l < backup/store.dump > backup/contents
shasum -a 256 backup/store.dump > backup/SHA256SUMS
```

On an isolated PostgreSQL 17 server with the `alertforge` role provisioned,
verify checksums, then use an empty database and protected libpq settings:

```sh
createdb -T template0 -O alertforge restored
pg_restore -1 -d restored backup/store.dump
```

Point a matching build at `restored` using a fresh DSN. Verify election
and the recorded timeline with outbound delivery blocked.

Store the recovery set encrypted off-host. After a successful backup,
`docker compose start af1 af2 af3` resumes the original writers.

## Upgrade

Pause traffic, stop writers and complete the backup above without restarting.
Set the target `ALERTFORGE_IMAGE`, validate with the target image, run
`docker compose run --rm migrate` once and
run `docker compose up -d --force-recreate af1 af2 af3`.
Repeat readiness, failover and ingestion checks
before resuming traffic. For rollback stop all new writers and restore the
matching data, configuration and old image together.
