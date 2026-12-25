# What survives an alert storm?

These are synthetic checks on a shared macOS ARM64 development host.
They measure different outcomes: visibility before a resend, journal growth,
the cost of comparing policy drafts, and decisions made in shadow mode.
They are not production sizing estimates.

## Reproduce

Use Python 3.10+ and the project build tools. Set `AM_BIN` to the directory
containing the official Alertmanager v0.35.1 executable. From the repository
root, run the following with a fresh output directory:

```sh
task build
out=$(mktemp -d)
python3 test/benchmarks/restart.py "$AM_BIN/alertmanager" bin/alertforge "$out/restart.json"
python3 test/benchmarks/standalone.py bin/alertforge "$out/heartbeat.json"
python3 test/benchmarks/incidents.py "$out/incidents.json"
```

The recorded restart and history runs used AlertForge `594d8b9` (identical source tree: `4feac08fca93`)
(`task build`, schema 1). To reproduce that binary later, build it in a
separate checkout of that revision and pass its path to the current scripts.
Each run uses loopback HTTP and temporary storage. No external receivers
are configured.

## Visibility immediately after SIGKILL

| Standalone server | Trial 1 | Trial 2 | Trial 3 |
|---|---:|---:|---:|
| AlertForge, SQLite, shadow | 10,000 | 10,000 | 10,000 |
| Alertmanager v0.35.1, clustering off | 0 | 0 | 0 |

Each process acknowledged ten batches of 1,000 distinct firing alerts
with one-hour deadlines. The client killed it, restarted it on the same
volume and counted unique expected instances via `GET /api/v2/alerts`
as soon as it was ready. No sender refreshed alerts. Alertmanager relies
on such refreshes; zero visible alerts does not imply permanent loss.
This does not simulate disk failure or test notification delivery.
[Trials](results/restart.json) · [Chart](recovery.svg)

## A million deadline extensions

One client opened 1,000 distinct alerts, then advanced every deadline
by one second per batch for 1,000 batches, with routing disabled.
At each checkpoint the script verified all 1,000 current deadlines in
SQLite and counted `alert_changes`.

| Renewals | Journal entries | Allocated SQLite bytes | WAL bytes |
|---:|---:|---:|---:|
| 0 | 1,000 | 2,625,536 | 2,719,232 |
| 100,000 | 1,000 | 2,666,496 | 4,358,992 |
| 500,000 | 1,000 | 2,666,496 | 4,358,992 |
| 1,000,000 | 1,000 | 2,666,496 | 4,358,992 |

Only openings entered the journal. State still changed on disk.
Allocated pages include reusable space; WAL length depends on checkpoint
timing and does not measure total bytes written. Label changes, resolution
and reopening are different workloads. [Samples](results/heartbeat.json)

## Replaying a rule change

On that same database, `POST /api/v1/rules/compare` compared a rule
matching every event with one matching only critical severity. All 11
responses contained 1,000 rows, 500 changed matches and no warnings.
The first request took 7.929 ms; the median of the next ten was **6.63 ms**.
Timing includes loopback HTTP through the final response byte and excludes
client JSON decoding. This replays 1,000 recorded openings, not a million
transitions. CEL matches do not predict successful deliveries.
[Individual timings](results/heartbeat.json)

## Incident routing and closed history

Two fresh SQLite instances received identical opening and closing batches.
Four workers each reported four distinct symptoms; three other workers
reported one each. Both routes grouped by `alertname, instance` with a
10-second wait. The candidate also correlated by instance within ten
minutes, requiring two members, and routed incidents before individual alerts.

| Shadow jobs | Alert route | Incident route with alert fallback |
|---|---:|---:|
| Open | 19 | 7 |
| Resolved | 19 | 7 |
| Total | 38 | 14 |
| Of which, singleton controls | 6 | 6 |

This is **63.16% fewer planned jobs** on this constructed workload.
Grouping alerts by instance alone could also reduce counts. The result
depends on the policy and symptom mix; it does not measure live deliveries
or compare against Alertmanager.

After closure and a clean restart, the candidate returned identical evidence:
4 incidents, 8 decisions, 16 members and 19 timelines with 38 events.
Readiness took 23.95 ms (5 ms polling); the first 25 sequential API reads
took 8.35 ms in total. These are single local observations on `594d8b9`.
[Conditions and results](results/incidents.json)

## Operational checks

See [worker failover](../ha/) and the [release checks](../../docs/release-gates.md)
for HA and partition tests. [Performance notes](../../docs/benchmarks/performance.md)
cover local sizing and link to observed burst and webhook limitations.
The earlier throughput, retry, outage and network experiments are available
with their raw data via `git archive -o benchmarks.tar.gz 4feac08fca93 test/benchmarks`.
