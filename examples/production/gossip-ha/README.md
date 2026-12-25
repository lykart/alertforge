# Gossip HA: three autonomous SQLite nodes (preview)

Caddy terminates HTTPS; HAProxy checks `/readyz` before forwarding to three
nodes with independent volumes. Reserve `172.30.95.0/24` or change the
subnet and addresses in Compose, HAProxy and all three YAML files together.
Keep stable names, synchronized clocks and identical policies. Allow TCP
and UDP 9095 only between trusted peers. Use a unique key per cluster.

The proxy accepts writes on any ready node. Supply stable `startsAt` and
labels on retries. Acceptance is local. For partition tolerance send to
all nodes over individual secured endpoints. Current alert and incident
heads, silences and successful live receipts propagate; full history,
audit and leases stay local. Reads can differ between requests. Pin a
client to one node for local history or revision-based edits.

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
openssl rand -base64 -out secrets/cluster-key 32
chmod 755 secrets
chmod 444 secrets/*
docker compose config -q
for node in af1 af2 af3; do
  docker compose run --rm "$node" validate
done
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
`notifications` and its fields in all three `af*.yaml` files, set the actual
external URL, validate and recreate the application containers together.
All active alerts may notify immediately. Test with a private chat first;
a lost acknowledgement can cause duplicate delivery.

## Failover

Every node runs workers. Check `alertforge_gossip_members` is 3 on each
node and monitor merge freshness, state errors and clock skew. Readiness
alone does not prove convergence. During partitions nodes can notify
independently and duplicate messages. A failed node can lose a write
before replication. Rejoin it with its own volume and identity.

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
for node in af1 af2 af3; do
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
`docker compose start af1 af2 af3` resumes the original writers.

## Upgrade

Pause traffic, stop writers and complete the backup above without restarting.
Set the target `ALERTFORGE_IMAGE`, validate with the target image and
run `docker compose up -d --force-recreate af1 af2 af3`.
SQLite migrates at startup. Repeat readiness, failover and ingestion checks
before resuming traffic. For rollback stop all new writers and restore the
matching data, configuration and old image together.
