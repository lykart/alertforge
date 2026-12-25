# Three replicas, one PostgreSQL database

From the repository root with Python 3.9+, Docker and an existing
`bin/alertforge` (`task build`):

```sh
python3 test/ha/run.py
```

The script starts a disposable `postgres:17-alpine` container with trust
authentication and starts three local processes with a single non-superuser
role. All replicas start concurrently against an empty schema. The startup
timer excludes PostgreSQL startup and polls readiness every 5 ms. All four
published listeners use random loopback ports. On exit it stops the processes,
removes the container and its volume, and deletes the temporary configuration
and logs. Run on a trusted development host.

## What the exercise checks

1. Six concurrent clients each send 50 batches to assigned replicas. Each
   batch opens a unique alert and submits the same shared alert with a stable
   start. Every POST must return 204.
2. The script scrapes `/metrics` on all three replicas and names the sole
   replica reporting `alertforge_worker_leader 1` A. The other two must report
   zero. A accepts a short lease. A PostgreSQL table lock then holds a
   separate write in flight. Once `pg_locks` confirms a waiting writer,
   the script rechecks leadership, sends SIGKILL to A, checks the connection broke, releases the
   lock and retries the same batch on B. C must see the result.
3. Before the lease deadline, exactly one survivor must report leadership
   and the lease must still be firing. The same load runs against B and C
   with fresh unique labels. The survivors must expire A's lease at its
   original deadline. C resolves the shared alert.
4. A restarts on its original port and accepts retries. All three readers must
   agree on occurrence IDs, statuses and exact timelines: `opened → closed`
   for the shared alert, `opened → expired` for the lease and just `opened`
   for the interrupted write. SQL totals check the entire workload. The
   replacement must remain the sole leader at expiry and after A rejoins.

5. Pause only the disposable PostgreSQL container. All replicas must stay
   live, fail readiness and return 503 for ingestion. After resuming the
   database, verify a sole worker, no rejected writes in history, and one
   occurrence visible everywhere after retry.

## Local sample — 2026-12-23

Passed on macOS, Python 3.15.2, AlertForge `dev` (Go 1.27.5), PostgreSQL 17
in Docker. Binary SHA-256:
`a5490044f7eb86b41b7b3d3ce9b575f4f722761533ecdaa797e88bc2a9119314`.
Each phase sent 600 observations in 300 POSTs with zero HTTP errors.

| Live replicas | Elapsed | POSTs/s | p50 | p95 |
|---|---:|---:|---:|---:|
| A, B, C | 0.587 s | 511.5 | 9.5 ms | 21.6 ms |
| B, C | 0.506 s | 593.4 | 8.1 ms | 18.4 ms |

Before SIGKILL the gauges were A=1, B=0, C=0. The retry on B took **2.0 ms**
after lock release. B was observed as sole leader **130.7 ms** after SIGKILL,
including the retry and metric polling. The lease expired once while A was
down. A reached readiness in **109.8 ms** from launch (100 ms polling interval)
and the gauges were A=0, B=1, C=0. Final counts: 603 state
rows, 603 occurrences, 603 distinct openings and 605 journal entries.

Throughput includes client scheduling. Latency measures individual POSTs
including JSON encoding and a new loopback connection. The intentional
disconnect, retry, lease wait and restart are outside the timed load phases.
The load phases exercise client-directed application failover with a healthy
database. They do not measure automatic routing, database failover or sustained
capacity.
