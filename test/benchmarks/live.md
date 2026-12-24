# Concurrent senders and live delivery

See the [source revision mapping](README.md) to reproduce the recorded builds.

## Follow-up: AlertForge cfa233d

The five scenarios below ran concurrently on the same macOS ARM64 development
host, using native binaries, standalone SQLite with FULL synchronous writes
and Alertmanager v0.35.1. These are single trials. See the baseline below
for workload details. The outbox trace now classifies each member by its
own `endsAt`, including mixed updates.

| Check | AlertForge 4883829 | AlertForge cfa233d | Alertmanager follow-up |
|---|---:|---:|---:|
| Synchronized POSTs accepted first try | 104/640 | 640/640 | 640/640 |
| Mixed firing coverage | 1,610/2,000 | 2,000/2,000 | 2,000/2,000 |
| Mixed resolved coverage | 208/1,200 | 1,200/1,200 | 1,200/1,200 |
| Mixed firing p95 | See below | 1.91 s | 1.91 s |
| Mixed resolved p95 | See below | 1.93 s | 1.89 s |

Both servers passed all control checks and retained the expected 800 active
identities and deadlines after 700 mixed POSTs. All 12 burst cells had full
webhook coverage and matching State. At 100 × 1,000, POST p95 was 9.17 s
for AlertForge and 0.32 s for Alertmanager; firing webhook p95 was 11.90 s
and 2.34 s respectively. In the separate retry profile AlertForge accepted
200/200 on the first attempt; the retry path was not exercised.

| Outage size | Server | Firing POSTs complete | First firing | All firing | All resolved |
|---:|---|---:|---:|---:|---:|
| 10,000 | Alertmanager | 0.06 s | 2.01 s | 2.06 s | 4.99 s |
| 10,000 | AlertForge default | 0.74 s | 3.04 s | 12.05 s | 10.04 s |
| 10,000 | AlertForge 10 ms | 0.75 s | 3.05 s | 3.15 s | 5.96 s |
| 50,000 | Alertmanager | 0.28 s | 2.01 s | 2.28 s | 4.96 s |
| 50,000 | AlertForge default | 12.51 s | 3.33 s | 54.80 s | 55.55 s |
| 50,000 | AlertForge 10 ms | 12.23 s | 2.86 s | 14.23 s | 17.64 s |

All six outage trials completed without observed duplicates, missing items
or HTTP errors during measurement. With a single receiver and 50 groups,
the default 1 s start spacing alone requires at least 49 s between the
first and last send. The 10 ms setting is for a fast local webhook.
These results measure first receipt, not exactly-once delivery.

[Bursts](results/cfa233d/burst.json) · [Retry profile](results/cfa233d/retry.json) ·
[Mixed and trace](results/cfa233d/mixed.json) · [Default](results/cfa233d/storm.json) ·
[10 ms](results/cfa233d/storm-fast.json)

## Baseline: AlertForge 4883829

AlertForge 4883829 (standalone SQLite) and Alertmanager v0.35.1 on macOS
ARM64. One fresh local process per cell, synthetic alerts, one loopback
webhook grouped by `alertname`, 1 s group wait, 2 s group interval, 1 h
repeat, resolved enabled. AlertForge uses a 10 ms receiver interval. The
servers run without clustering or TLS. This is a shared development host;
the first mixed, retry and burst runs overlapped. These are individual
observations, not sustained throughput or production sizing estimates.

## Synchronized bursts

One preconnected HTTP client per sender, one POST per client released by
a thread barrier. Each cell below shows **AlertForge POSTs accepted on the
first attempt**. Each batch contains distinct new alerts. Ten adjacent
senders share a group. No retry in this matrix.

| Senders | Batch 1 | Batch 10 | Batch 100 | Batch 1,000 |
|---:|---:|---:|---:|---:|
| 10 | 8 | 8 | 8 | 8 |
| 50 | 10 | 8 | 8 | 8 |
| 100 | 12 | 10 | 8 | 8 |

Across the 12 bursts, AlertForge accepted 104/640 POSTs and returned
HTTP 503 for 536. Alertmanager accepted 640/640. Both servers returned
the expected active identities and deadlines, and all accepted identities
appeared in at least one firing webhook. Each rejected POST is excluded
from delivery coverage. The eight-slot nonblocking admission guard in
`backend/internal/httpapi/ingest.go` limits in-flight requests, not total
requests per burst: slots can free up while other clients start.
[Burst trials](results/concurrent.json)

With up to six additional attempts on 503 (100 ms exponential backoff
capped at 2 s before 0.5–1.5× jitter), the following separate trials
completed. These retry settings belong to the test client.

| AlertForge senders × batch | First attempt | Final | POST p95 incl. retries | First firing webhook p95 |
|---|---:|---:|---:|---:|
| 100 × 10 | 11/100 | 100/100 | 818 ms | 2.06 s |
| 100 × 100 | 8/100 | 100/100 | 6.20 s | 8.91 s |

Both trials covered every accepted identity. There were 481 HTTP 503
responses across all attempts. [Retry trials](results/retry.json)

## Mixed stream: state and notification coverage differ

100 clients staggered by 50 ms, seven waves over approximately 35 s.
The first wave sends eight alerts per client. Subsequent waves send six
renewals, two new alerts and two resolutions each. Each short-lived
cohort has its own alert name and 200 members; members enter and leave
gradually. Each individual short-lived alert lasts about five seconds.
An independent critical control must reach the webhook, a warning in the
same cluster must be inhibited, and a third control must be silenced.

| Trial | Accepted POSTs | POST p95 | Firing identities received | Resolved identities received | Firing / resolved p95 for received items |
|---|---:|---:|---:|---:|---:|
| AlertForge | 700/700 | 15.86 ms | 1,610/2,000 | 208/1,200 | 2.70 / 2.84 s |
| Alertmanager | 700/700 | 1.53 ms | 2,000/2,000 | 1,200/1,200 | 1.94 / 1.89 s |
| AlertForge, traced repeat | 700/700 | 17.25 ms | 1,612/2,000 | 212/1,200 | 2.87 / 2.94 s |
| Alertmanager, repeat | 700/700 | 1.59 ms | 2,000/2,000 | 1,200/1,200 | 1.94 / 1.89 s |

Both servers passed all control checks. All 800 final workload identities
and their renewed deadlines matched. This does **not** imply all lifecycle
transitions reached the receiver.

The repeat captured the AlertForge outbox. All 388 missing firing
identities appeared in scheduled payloads but not delivered jobs. Updates
became obsolete as groups shrank. The other 988 missing resolutions were
never planned: `schedule.fire` sends a group resolution only when the
group empties and uses the latest planned `sent` membership. For example,
Wave0 had 200 members but its resolution contained only 36. Group-level
closure is documented behavior; it differs from Alertmanager per-alert
recovery in this test. None of the missing transitions was marked delivered.
[First trial](results/mixed.json) · [Repeat and outbox trace](results/mixed-trace.json)

## Mass outage and recovery

A separate test used one sequential sender and 1,000 alerts per group
and POST. Each `TargetDown` group had its own cluster label. The route
used a 2 s group wait, 5 s group interval and one receiver. Resolution
started only after all firing webhooks arrived. Unlike the mixed test,
each group was closed in a single request.

| Alerts | Server | Firing POSTs complete | First firing | All firing | All resolved |
|---:|---|---:|---:|---:|---:|
| 10,000 | Alertmanager | 0.05 s | 2.01 s | 2.06 s | 4.99 s |
| 10,000 | AlertForge default | 0.67 s | 3.12 s | 12.14 s | 10.06 s |
| 10,000 | AlertForge 10 ms | 0.67 s | 3.11 s | 3.20 s | 5.22 s |
| 50,000 | Alertmanager | 0.27 s | 2.01 s | 2.28 s | 4.96 s |
| 50,000 | AlertForge default | 19.96 s | 3.76 s | 63.68 s | 56.95 s |
| 50,000 | AlertForge 10 ms | 18.91 s | 3.61 s | 21.50 s | 19.64 s |

Each time starts at the beginning of its own phase, including ingestion.
All runs achieved full firing and resolved coverage with no HTTP errors
or duplicates observed before coverage completed. Late duplicates were
not measured. Changing only AlertForge `notifications.min_interval`
from the 1 s default to 10 ms in a separate trial substantially reduced
the delivery tail. This local webhook has no external rate limit.
[Default trials](results/storm.json) · [10 ms trials](results/storm-fast.json)

## Measurement and reproduction

Delivery is the first receipt of a given `(instance, status)` by the
webhook, timed from the start of the corresponding POST, including retries.
Group updates may repeat individual alerts. The client waits up to 12 s
after the last POST for coverage, then compares active identities and
deadlines through API v2. Latencies are nearest-rank percentiles. Each
`attempts` row records wave, HTTP status sequence (0 for transport error)
and milliseconds. Trace rows record group name, action, SQL job status
and member count. The first run predates the optional trace fields.

From the repository root with Python 3.11+, set `AM` and `AF` to the
two native executables and use a new directory for results:

```sh
OUT=$(mktemp -d)
for scenario in burst retry mixed; do
  python3 -B test/benchmarks/senders.py "$AM" "$AF" "$OUT/$scenario.json" --scenario "$scenario"
done
python3 -B test/benchmarks/storm.py "$AM" "$AF" "$OUT/storm.json"
python3 -B test/benchmarks/storm.py "$AM" "$AF" "$OUT/storm-fast.json" --fast
```
