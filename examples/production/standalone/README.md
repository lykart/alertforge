# Standalone: Caddy and SQLite

Caddy terminates HTTPS and forwards to one AlertForge process. Its named
volume holds both state and history. Use local storage with WAL and file
locking support. Never mount it on a second writer.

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
chmod 755 secrets
chmod 444 secrets/*
docker compose config -q
docker compose run --rm alertforge validate
docker compose up -d
docker compose ps
```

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

There is no standby. `restart: unless-stopped` covers process exits. Test
`docker compose restart alertforge` and verify the timeline survives.
On host loss, fence the old writer and restore the latest verified backup
on a replacement host before moving DNS. Senders must retry during downtime.

## Backup and restore

Pause senders, record a known timeline and stop every writer. Use a new
backup directory each time. Keep credentials and configuration separately.

```sh
umask 077
mkdir backup
docker compose stop alertforge
for node in alertforge; do
  docker compose cp "$node:/data/." "backup/$node"
  test -s "backup/$node/alertforge.db"
  sqlite3 -bail "backup/$node/alertforge.db" ".backup 'backup/$node.db'"
  sqlite3 -bail "backup/$node.db" 'PRAGMA integrity_check; PRAGMA foreign_key_check;'
done
shasum -a 256 backup/*.db > backup/SHA256SUMS
```

Expect only `ok` per database. The directory copy includes any WAL files.
Keep the checked `.db` snapshots and checksum manifest. Verify checksums
before restoring each snapshot as `/data/alertforge.db` in its corresponding
**empty** volume, owned by UID/GID 65532 with a writable directory. Start
the matching build in isolation, block notification egress and compare the
recorded timeline. Never mix old WAL files with restored data.

Store the recovery set encrypted off-host. After a successful backup,
`docker compose start alertforge` resumes the original writers.

## Upgrade

Pause traffic, stop writers and complete the backup above without restarting.
Set the target `ALERTFORGE_IMAGE`, validate with the target image and
run `docker compose up -d --force-recreate alertforge`.
SQLite migrates at startup. Repeat readiness, failover and ingestion checks
before resuming traffic. For rollback stop all new writers and restore the
matching data, configuration and old image together.
