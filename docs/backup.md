# Backup and restore

Use a cold backup of the complete AlertForge dataset. Keep PostgreSQL running
for the database tools, but stop **all AlertForge writers**.

| Storage configuration | One recovery set |
| --- | --- |
| SQLite | One SQLite backup containing state and history |
| PostgreSQL 17+ | One custom-format dump containing state and history |
| Hybrid | SQLite state (including the export queue) and a PostgreSQL history dump from the same stop |

## Establish a recovery point

1. Pause senders. In hybrid mode wait for `alertforge_history_up` to be 1
   and `alertforge_history_pending_bytes` to reach zero if possible. Record
   pending bytes and `alertforge_history_dropped_total`. A backup preserves
   queued events but cannot recover dropped history.
2. Record the version, storage mode, UTC time and a recent resolved occurrence
   ID with its timeline for comparison. Keep configuration and credentials
   separately in protected storage.
3. Send SIGTERM to AlertForge, wait for a clean exit and prevent automatic
   restarts. Stop other writers and migrations. Keep writes paused until
   **every** required backup below succeeds. In hybrid mode there is no
   cross-database snapshot; discard an incomplete pair and repeat both steps.
4. Use a new private backup directory (`umask 077`). Run the examples from
   that directory, substituting the actual paths and database names.
   Protect backups like the source data. Store the complete set and its
   checksums together off-host, then resume service and senders.

## SQLite

Use the SQLite CLI backup API. Copying just the main file can miss committed
transactions in the WAL.

```sh
sqlite3 -bail -readonly /data/state.db ".backup 'state.backup.db'"
sqlite3 -bail -readonly state.backup.db 'PRAGMA integrity_check; PRAGMA foreign_key_check;'
```

For recovery, verify the stored checksums first. Restore into a **new**
writable directory with no existing database, `-wal` or `-shm` files:

```sh
sqlite3 -bail /restore/state.db ".restore 'state.backup.db'"
sqlite3 -bail -readonly /restore/state.db 'PRAGMA integrity_check; PRAGMA foreign_key_check;'
```

On both checks expect exactly `ok` from `integrity_check` and **no rows**
from `foreign_key_check`. Inspect the output, not just the exit code.
Stop on any discrepancy. Grant the service access to the file and directory.

## PostgreSQL 17+

Use matching PostgreSQL client tools and a protected libpq connection
configuration. Select the source server and role for backup. Dump the entire
configured database (only the history database in hybrid mode):

```sh
pg_dump --format=custom --file=store.dump --dbname=alertforge
```

For recovery select the isolated destination server and intended owner role.
Start with the same PostgreSQL major version. Create an empty database from
`template0` and restore in one transaction, which implies exit on error:

```sh
createdb --template=template0 alertforge_restored
pg_restore --single-transaction --no-owner --no-acl \
  --dbname=alertforge_restored store.dump
```

The restoring role owns the restored objects. Provision roles separately
and reapply required grants before starting the service. A single database
dump does not include cluster roles. Never restore over a running instance.

## Verify before cutover

Keep the original stores intact. Use the same AlertForge version and storage
mode with an isolated configuration pointing only to the restored targets
(`storage.state.path` for SQLite and the appropriate `dsn_file` for PostgreSQL).
Never mix hybrid generations or start with just one half of the pair.

```sh
bin/alertforge validate --config restore.yaml
# PostgreSQL and hybrid only:
bin/alertforge migrate --config restore.yaml
bin/alertforge serve --config restore.yaml
```

SQLite migrations run on startup. Check `/readyz` for state, then use an
authorized reader to check `/api/v1/sources` and `/api/v1/alerts`. Confirm
history is available, pending exports drain and the drop count has not
increased. Compare the saved ID and `/api/v1/alerts/{id}/timeline` in journal
order. Readiness alone does not check remote history. Expired leases may
cause new changes after restart. Resume traffic only after verification.

## Disposable restore drill

On Linux or macOS with Python 3.9+ (including `sqlite3`), a local Docker
daemon and the Docker CLI, run from the repository root:

```sh
task build
python3 scripts/restore-test.py
```

The script uses temporary directories and one disposable `postgres:17-alpine`
container with trust authentication on a random loopback port. Use a trusted
runner. No host database clients are needed. It posts synthetic firing and
resolution observations, waits for export, stops the process, backs up and
restores into fresh stores, then compares the ID, both timeline entries and
source data through the API. Expect `restore OK` for all three profiles.
This tests a drained queue and same-version restores, not outage recovery,
upgrades or the recoverability of a particular production archive.
