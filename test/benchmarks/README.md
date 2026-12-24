# AlertForge and Alertmanager v0.35.1

See [concurrent senders and live webhook delivery](live.md) for admission
limits and per-alert notification coverage that the shadow trials do not measure.

The raw samples retain their original development build IDs. After history
consolidation, use the following commits to check out the identical source
trees. The IDs identify measurements, not public release versions.

| Recorded ID | Checkout | Workload |
|---|---|---|
| `0185576` | `2db03ef8daf9` | Baseline |
| `4883829` | `02d04aef0764` | Optimized |
| `cfa233d` | `d918b247d7c3` | Live delivery follow-up |

## Optimized AlertForge (4883829)

The original measurements below use 0185576. The follow-up used the same
machine and payloads, with shadow routing at **every** size. The native
burst, paced, restart and Docker network trials overlapped. These are
development measurements on a shared host, not production capacity targets.

| Alerts | Initial alerts/s | Renewals/s | CPU ms/1k renewals | Loaded MiB | Renewed MiB | Disk MiB |
|---:|---:|---:|---:|---:|---:|---:|
| 1,000 | 16,720 | 39,708 | 45.3 | 49.2 | 49.8 | 7.2 |
| 10,000 | 14,684 | 53,422 | 29.1 | 78.8 | 79.0 | 39.5 |
| 50,000 | 5,985 | 25,010 | 48.2 | 190.7 | 191.0 | 183.4 |
| 100,000 | 3,568 | 17,637 | 62.8 | 342.7 | 562.1 | 377.7 |

At 10,000 alerts, median renewals/s increased 5.58× over 0185576 and
post-renewal RSS fell from 110.4 to 79.0 MiB. All 12 trials verified
the count and final deadline through API v2 and SQLite. The earlier
50,000 and 100,000 trials had routing disabled. The 100,000-alert run
crosses the 30-second group wait during the workload; the shadow job and
checkpoint can materially increase memory. No receiver delivery was timed.

The five-minute trial at 1,000 renewals/s used 0.040 CPU cores on average
and 53.9 MiB median RSS in the last minute. Batch p95 was 39.4 ms versus
60.9 ms previously. All 300,000 renewals left 1,000 journal entries.
The restart result was unchanged in all three trials.

[Burst samples](results/optimized.json) · [Paced samples](results/optimized-heartbeat.json) ·
[Restart trials](results/optimized-restart.json)

### Three-node network comparison

| AlertForge TX, KiB/s | 0185576 | 4883829 |
|---|---:|---:|
| Idle, all three ingress nodes | 22.93 | 1.70 |
| Heartbeat, all three ingress nodes | 170.20 | 13.59 |
| Idle, one ingress node | 22.91 | 1.71 |
| Heartbeat, one ingress node | 123.02 | 9.73 |

One 60-second window per scenario, using the baseline cluster setup
below. All replicas returned the updated deadlines for all 1,000 alerts
after each refresh. With one ingress node, verification took 0.49–0.51 s,
including client startup and polling. Compression gains depend on payload
repetition. [Raw counters](results/optimized-gossip.json)

Use the reproduction steps below with revision `02d04aef0764`, adding
`--optimized --af-only` to both burst and paced `standalone.py` commands
and choosing new output names. Run `restart.py` with the updated binary.
The historical `--control` and default profiles retain the old expectations.
For network traffic, run `python3 test/benchmarks/gossip.py --revision 02d04aef0764 --af-only --output "$OUT/optimized-gossip.json"`.

## Baseline (0185576)

### Recovery after a process crash

**10,000 of 10,000 acknowledged alerts were visible after an AlertForge
restart, before any resend, in all three trials.**

| Standalone server | Trial 1 | Trial 2 | Trial 3 |
|---|---:|---:|---:|
| AlertForge, SQLite with shadow routing | 10,000 | 10,000 | 10,000 |
| Alertmanager v0.35.1 | 0 | 0 | 0 |

Each process accepted ten batches of 1,000 distinct firing alerts with an
hour left on their leases. After the last HTTP success the test sent
`SIGKILL`, restarted the same executable with its original data directory,
waited for readiness and checked the unique instance labels returned by
`GET /api/v2/alerts`. No sender was running during recovery. Alertmanager
normally relies on senders refreshing active alerts. This measures the gap
before that happens, not permanent alert loss, notification delivery,
host power loss or loss of the SQLite volume.
[Raw trials](results/restart.json) · [Test](restart.py) · [Shareable chart](recovery.svg)

## Burst results

Alertmanager accepted new alerts faster at both routed sizes. At 10,000,
AlertForge used 110.4 MiB RSS after renewals versus 68.4 MiB, while also
persisting state, history and the routing checkpoint.

| Alerts | Profile | Initial alerts/s | Renewals/s | CPU ms/1k renewals | Idle MiB | Loaded MiB | Renewed MiB | Disk MiB |
|---:|---|---:|---:|---:|---:|---:|---:|---:|
| 1,000 | am | 41,746 | 111,362 | 20.1 | 38.1 | 43.3 | 48.7 | 0.0 |
| 1,000 | shadow | 11,542 | 25,701 | 62.4 | 35.9 | 49.0 | 51.5 | 7.2 |
| 10,000 | am | 120,768 | 161,246 | 12.8 | 38.2 | 58.2 | 68.4 | 0.0 |
| 10,000 | shadow | 8,613 | 9,570 | 134.8 | 35.9 | 105.0 | 110.4 | 39.6 |

### Larger sets: different workloads, no AlertForge routing

| Alerts | Profile | Initial alerts/s | Renewals/s | CPU ms/1k renewals | Idle MiB | Loaded MiB | Renewed MiB | Disk MiB |
|---:|---|---:|---:|---:|---:|---:|---:|---:|
| 50,000 | am | 180,076 | 195,885 | 10.9 | 38.0 | 117.8 | 141.6 | 0.0 |
| 50,000 | store | 8,176 | 21,232 | 56.8 | 34.6 | 48.9 | 49.6 | 146.4 |
| 100,000 | am | 188,325 | 196,941 | 11.1 | 38.3 | 194.2 | 231.7 | 0.0 |
| 100,000 | store | 6,353 | 17,431 | 63.5 | 35.1 | 48.8 | 50.3 | 278.3 |

## Workload

Native macOS ARM64, Apple M5 Max, 128 GiB RAM. Official Alertmanager
v0.35.1 (Go 1.27.4) and AlertForge 0185576 (Go 1.27.5, release flags).
One fresh process and data directory per trial, clustering disabled.
One HTTP client over loopback, sequential 1,000-alert POSTs on a persistent
connection. Each alert has three labels, one annotation and an explicit
start and end. All alerts belong to one group. No external integrations,
TLS, authentication, incident correlation or concurrent readers.

- `am`: Alertmanager with an empty receiver.
- `shadow`: AlertForge with SQLite State and History, a catch-all route
  and shadow planning. Both routing profiles group by `alertname` with
  a 30-second group wait. Short bursts generally finish before this timer.
- `store`: AlertForge with SQLite and notifications disabled. Large runs
  test storage only. Alertmanager still groups alerts, so these rows are
  not equivalent routing workloads.

The client times complete HTTP requests through response consumption,
excluding payload generation. Initial throughput covers one pass of new
alerts. Renewal throughput divides three full passes by their total request
time. Server CPU is user plus system time, excluding the client. RSS is
the median of five samples 100 ms apart at readiness, after ingestion
and after renewals, before verification. It is not peak memory or total
system memory; SQLite also uses the OS file cache. Disk is the sum of
logical file lengths in the running server's data directory, including
SQLite WAL and SHM. Zero does not imply zero disk I/O.

Each reported burst metric is the median across three trials, reversing
server order in the middle trial. The machine was shared with other local
tests; these are indicative rates, not saturation limits or an SLA.
With only one batch at 1,000 alerts, startup effects are particularly large.
[Raw samples](results/standalone.json) · [Driver](standalone.py)

A separate [10,000-alert SQLite control](results/control.json) disabled
planning. Median initial throughput was 11,725 alerts/s; renewal throughput
was 38,649/s, using 42.2 CPU ms per 1,000 renewals. Median RSS after
renewals was 48.9 MiB. This isolates the cost of enabling shadow routing
in this scenario. The planner currently rebuilds an active snapshot on
each batch, including heartbeat-only batches.

## Paced heartbeats

One five-minute trial per server, 1,000 existing alerts renewed in one
POST every second. Both servers accepted all 300 batches and returned the
final deadline for every alert. AlertForge kept exactly 1,000 journal
entries: the initial openings, with no extra entries for 300,000 renewals.

| Profile | Mean CPU (cores) | First minute RSS | Last minute RSS | Batch p95 | Slowest batch |
|---|---:|---:|---:|---:|---:|
| am | 0.020 | 51.6 MiB | 53.3 MiB | 18.8 ms | 29.8 ms |
| shadow | 0.085 | 55.1 MiB | 57.5 MiB | 60.9 ms | 64.3 ms |

CPU includes the idle time between requests. RSS is the median of 60
once-per-second samples in each window. Latency uses nearest-rank p95
over 300 POSTs. This short run does not establish long-term memory stability.
[Raw samples](results/heartbeat.json)

## Capacity checks

At 10,000 alerts `shadow` accepted the full set and rejected one more
with HTTP 503. The planner limits active alerts plus open incidents to
10,000 and their serialized input to 32 MiB; large records can hit the
byte limit first. The v2 list also bounds its active snapshot. At 50,000
and 100,000 alerts `store` accepted renewals but `GET /api/v2/alerts`
returned 503. The test verifies count, final deadline and journal size
directly in SQLite. Successful v2 reads are checked for count and final
deadline on both servers. Do not advertise 100,000 routed alerts.

## Three-node cluster traffic

All three nodes returned 1,000 active alerts after ingestion and the new
deadline for every alert after each of four renewals, including when
only one AlertForge node received the POSTs.

| Server and POST targets | Idle TX (bytes) | Heartbeat TX (bytes) | Heartbeat KiB/s | POST to verification (s) |
|---|---:|---:|---:|---:|
| Alertmanager, all three | 41,019 | 40,161 | 0.65 | 0.48–0.52 |
| AlertForge, all three | 1,410,611 | 10,466,824 | 170.20 | 0.50–0.55 |
| AlertForge, one | 1,409,778 | 7,568,897 | 123.02 | 0.51–1.35 |

One trial per scenario, local Docker, one CPU and 768 MiB per server,
empty receiver or shadow routing. After a 35-second settling period,
measure about 60 seconds without writes, then 60 seconds with a renewal
every 15 seconds. Sum `eth0` TX across all three nodes; RX would count
the same traffic again. HTTP runs over loopback and is excluded. Heartbeat
includes background traffic. Verification includes Docker exec, client
startup and polling; these times are not pure replication latency.

Alertmanager relies on direct fanout for active alerts. AlertForge also
replicates current alert state, so the traffic covers different work.
Single ingress reduced AlertForge inter-node TX by 28% versus its own
fanout run. This does not measure total sender plus cluster bandwidth.

Run `python3 test/benchmarks/gossip.py` with local Docker and commit
`2db03ef8daf9` available in Git history. The script builds that pinned revision
and replaces [the cluster samples](results/gossip.json).

## Reproduce

Keep the benchmark scripts outside the checkout if rebuilding the original
revision. From the repository root, set `BENCH` to their directory and
`AM` to the official v0.35.1 executable. Use Python 3.11+ and a fresh output
directory. The paced run takes about ten minutes for both processes; use
`--seconds 3600` for an hour per server.

For a 24-hour standalone soak, use `--optimized --af-only --sizes 10000
--seconds 86400`. After population the client rotates through ten batches
of 1,000 identities, scheduling one POST each second. It completes whole
sweeps (at least three), reports progress each minute and checks the final
deadlines and journal size. Use `batch_seconds` for request latency;
multi-batch sweep wall time includes pacing.

```sh
task frontend:build
CGO_ENABLED=0 go -C backend build -trimpath \
  -ldflags="-s -w -X main.version=$(git rev-parse --short HEAD)" \
  -o ../bin/alertforge-bench ./cmd/alertforge
OUT=$(mktemp -d)
python3 -m venv "$OUT/venv"
PY="$OUT/venv/bin/python"
"$PY" -m pip install psutil==7.2.2
"$PY" "$BENCH/standalone.py" "$AM" bin/alertforge-bench "$OUT/standalone.json"
"$PY" "$BENCH/standalone.py" "$AM" bin/alertforge-bench "$OUT/control.json" --control
"$PY" -B "$BENCH/restart.py" "$AM" bin/alertforge-bench "$OUT/restart.json"
"$PY" "$BENCH/standalone.py" "$AM" bin/alertforge-bench "$OUT/heartbeat.json" --seconds 300
"$PY" "$BENCH/summary.py" "$OUT/standalone.json" "$OUT/heartbeat.json"
```
