# SQLite performance baseline

For the newer comparison with Alertmanager v0.35.1, see the
[standalone, restart and cluster benchmarks](../../test/benchmarks/README.md).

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

## Example run

One run with the default workload against the schema v2 development binary
on macOS arm64:

| Metric | Result |
|---|---:|
| POST latency p50 / p95 | 9.936 / 23.478 ms |
| GET latency p50 / p95 | 0.212 / 0.332 ms |
| Peak server RSS | 35,569,664 bytes |
| SQLite file lengths (before → after) | 148,136 → 57,086,056 bytes |
| SQLite growth (main + WAL + SHM) | 56,937,920 bytes |

This run provides a baseline for comparison using the same workload. It does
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
