# SQLite performance baseline

See [recovery, history, replay and incident benchmarks](../../test/benchmarks/README.md)
for measured outcomes and [compatibility notes](../reference/alertmanager-compatibility.md)
for burst and delivery limitations.

From the repository root, build the binary and run the benchmark with Python 3
on macOS or Linux. The script uses only the Python standard library.

```sh
task build
python3 scripts/measure.py
```

Use `--binary`, `--batches`, `--batch-size` or `--reads` to change the workload.
For example:

```sh
python3 scripts/measure.py --batches 20 --batch-size 50 --reads 50
```

The script launches a fresh instance with a temporary config and SQLite file,
`auth.default.type: none`, and a randomly selected IPv4 loopback port. After
readiness, it sends 200 batches of 100 distinct synthetic firing alerts, then
reads the first page of 20 alerts 200 times. A single client makes sequential
requests over one HTTP connection. The instance and its temporary files are
removed after the run.

- **Latency:** nearest-rank p50 and p95 for POST batches and GET pages, from
  sending the request through reading the full response. Payload generation
  and client-side response validation are outside the timed interval.
- **Peak RSS:** OS-reported high-water mark for the server process lifetime.
- **Disk growth:** difference in the sum of SQLite main, WAL and SHM file
  lengths between readiness and the end of the workload, while the server is
  still running. WAL size varies with checkpoint timing.

Compare runs on the same host with the same workload. This test does
not measure PostgreSQL, concurrent traffic, or retention cleanup.

## Storage metrics

`alertforge_storage_database_size_bytes{role="state"}` reports the state
database, including history when co-located. Split storage adds
`role="history"` for the separate history database. SQLite reports allocated
pages multiplied by page size, including reusable pages but excluding WAL
and SHM. PostgreSQL reports `pg_database_size(current_database())` for the
entire database.

`alertforge_history_export_lag_seconds` reports the age of the first queued
record in export order, measured from its observation timestamp. An empty
outbox or a future timestamp reports zero. If a database size or the queue
head cannot be read, the affected sample is omitted.
