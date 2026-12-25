# Install AlertForge

The examples use `0.1.0-rc.1`. Substitute the version of
your archive. The binary includes the web console.

For SQLite or hybrid storage use one instance with a persistent writable data directory. No external
database, receiver or notification credentials are required for SQLite.
Supported archives: Linux amd64, Linux arm64 and macOS arm64.

## Verify and extract

Obtain the archive for your platform and `checksums.txt` from the same
trusted release. From the directory containing both files, run the following
in a POSIX shell, changing the filename for your platform:

```sh
archive=alertforge_0.1.0-rc.1_linux_amd64.tar.gz
grep -F "  $archive" checksums.txt | shasum -a 256 -c -
mkdir alertforge-0.1.0-rc.1
tar -xzf "$archive" -C alertforge-0.1.0-rc.1
cd alertforge-0.1.0-rc.1
./alertforge version
./alertforge validate
```

Expect `OK` before extraction and `alertforge 0.1.0-rc.1` after it. Use
`sha256sum -c -` instead of `shasum -a 256 -c -` on Linux if needed.

## First observation

The bundled configuration binds `127.0.0.1:9093`, stores SQLite under
`data/` and enables anonymous ingestion, API reads and the web console.
Silence writes, audit reads, HTTP reload and notification delivery are off.

```sh
./alertforge serve
```

Open <http://127.0.0.1:9093/ui/> and send a test alert from another terminal:

```sh
base=http://127.0.0.1:9093
curl -fsS "$base/readyz"
curl -fsS -H 'Content-Type: application/json' \
  -d '[{"labels":{"alertname":"FirstObservation","instance":"example"}}]' \
  "$base/api/v2/alerts"
curl -fsS "$base/api/v1/alerts?source=anonymous"
```

The POST succeeds with 204 and an empty body. Copy `data[0].id` from
the list response. Stop with Ctrl-C and repeat the same `serve` command
from the same directory. Check the original ID:

```sh
id=REPLACE_WITH_THE_COPIED_ID
curl -fsS "$base/api/v1/alerts/$id"
curl -fsS "$base/api/v1/alerts/$id/timeline"
```

Expect the same occurrence and an `opened` change. An unrenewed alert
expires after five minutes. Configure [access policies](../reference/configuration.md#access-policies)
before accepting traffic from other hosts. Use HTTPS directly or at a
trusted proxy. For an Alertmanager cutover, follow the [migration guide](import.md)
and verify delivery before retiring existing destinations.

## Container

Load the matching image archive with `docker load -i IMAGE.tar.gz` after
checking its checksum, or build from the matching source checkout:

```sh
docker build --build-arg VERSION=0.1.0-rc.1 -t alertforge:0.1.0-rc.1 .
```

The image runs as UID/GID 65532 and has no shell. Its built-in configuration
only exposes probes and metrics. For the local UI trial, mount the demo
configuration from the extracted archive or source checkout:

```sh
docker run --rm --name alertforge-trial --read-only \
  -p 127.0.0.1:9093:9093 -v alertforge-trial:/data \
  -v "$PWD/deploy/compose/configs/dev.yaml:/alertforge.yaml:ro" alertforge:0.1.0-rc.1
```

Stop the host process first. Keep the trial on an isolated network; peer
containers can access the anonymous routes. The named volume survives
container replacement. Bind-mounted files must be readable by the service
UID and the data directory must be writable by it.

## Storage, upgrades and rollback

The initial public schema is version 1, including administrative audit.
Development databases with the old eight-step migration history need an
offline conversion before starting this build. See
[the initial schema decision](../adr/0040-initial-schema.md).
Never run the preview binary on a converted database. See [access](access.md) and
[offline transfer](transfer.md). Back up incident, routing and suppression policies
alongside the server configuration.
For Basic authentication, [regenerate bcrypt hashes below cost 10](../reference/configuration.md#access-policies)
before upgrading. The server rejects a users file containing any such hash.

SQLite and PostgreSQL migrate on `serve`. See the [complete annotated configuration](../../examples/alertforge.full.yaml)
for all server settings. For PostgreSQL 17+ see the [shared](../../examples/postgres.yaml)
and [hybrid](../../examples/hybrid.yaml) examples. Both leave UI, reads and
ingestion disabled until you [configure access](../reference/configuration.md#local-storage-profiles).
Supply a protected DSN file
and a dedicated database. Hybrid installations must preserve both stores
together. `migrate` changes schemas; it does not transfer data between engines.

1. Pause senders, stop the old process and take a verified [backup](backup.md).
   Save the old binary and configuration. Use absolute storage and credential
   paths or keep the same working directory across upgrades.
2. Verify the new archive, extract separately and run `alertforge validate
   --config /etc/alertforge.yaml`. Verify file permissions separately.
3. Use a single application role that owns the schema objects and can create
   them. Only if using a separate DDL role, run `alertforge migrate` with
   its configuration before starting the service.
4. Start `alertforge serve --config /etc/alertforge.yaml`. Check `/readyz`,
   `alertforge_history_up`, the export queue and a known timeline. Resume
   senders after verification.
5. To roll back, stop the new instance, restore the complete pre-upgrade
   backup into fresh stores and start the previous binary and configuration.
   Never assume an older binary can read a newer schema. Changes since the
   recovery point require separate reconciliation.

The [OpenAPI contract](../openapi.yaml) describes the API. See
[PostgreSQL HA](ha.md), [OIDC and roles](access.md) and [offline transfer](transfer.md).
For [live delivery](../reference/notifications.md),
mount the receiver configuration, templates and referenced files read-only.
