# Autonomous SQLite replicas (preview)

Run two or three independent processes on a trusted LAN. Each process
uses a separate persistent SQLite file. No database server, broker or
leader election is required. Do not mix these nodes with an Alertmanager
cluster. For a shared history use [PostgreSQL HA](ha.md).

Add this block to the normal standalone configuration on the first node:

```yaml
cluster:
  mode: gossip
  name: monitoring
  node: replica-a
  bind: "0.0.0.0:9095"
  advertise: "192.0.2.10:9095"
  peers: ["192.0.2.11:9095", "192.0.2.12:9095"]
  key_file: /run/secrets/cluster-key
  peer_timeout: 5s
```

Give each node a unique stable `node`, reachable advertised IP and a seed
list of other nodes. Seeds accept DNS names. Allow TCP and UDP on the
cluster port between replicas only. Generate a shared key once with
`openssl rand -base64 -out cluster-key 32` in a private directory and
mount the file on every node. The server reads it on startup. A member
with the key is trusted to publish suppression and delivery state. Use
different keys and cluster names for different environments.

Configure identical source identities, policy files, receiver files,
templates, authentication rules, retention and synchronized clocks.
Send batches with stable explicit `startsAt` to any ready replica behind
a load balancer. Renewals and resolutions can reach a different node.
The response confirms only the local transaction. Losing that node before
replication can lose the observation. For better availability during
partitions, Prometheus can still target every replica directly:

```yaml
alerting:
  alertmanagers:
    - api_version: v2
      static_configs:
        - targets: ["192.0.2.10:9093", "192.0.2.11:9093", "192.0.2.12:9093"]
```

Configure credentials to match `auth.ingest`. Pin browser sessions and
native revision-based edits to one instance. Hybrid storage, Companion
and Gateway are excluded. Full history, discrete events, configuration,
outbox leases and audit trails remain local. Missing input or clock skew
can change grouping and incident decisions.

## Incremental state exchange

The same encrypted TCP listener exchanges current alert and incident
records. A local SQLite index retains one sequence per identity, updated in
the writer transaction. Once caught up, peers check for local changes every
250 ms and send encrypted UDP wake hints instead of continuous TCP pulls.
Idle peers resume polling after 10 seconds even if hints are lost. Catch-up
requests follow each successful page immediately. Peers negotiate compact
heads and bounded zlib compression; older peers can still request full
pages. Fingerprints and period IDs are derived locally from each compact
head. Pages carry up to 128 records and
normally at most 3 MiB. A single larger record can use a fragmented message
up to 34 MiB. A new peer session scans current heads from the beginning.
Intermediate updates can coalesce. This is not a replicated audit log.

Within one source and label set a newer period wins. An explicit resolution
beats a stale firing observation for the same start. A longer lease can
restore an expired alert. Incident synchronization requires matching
correlation policy and timing settings. Concurrent heads converge on one
open incident per group. Journal sequence numbers are local, not transferable.
An isolated replica can temporarily disagree with its peers. Keep the
cluster private: its members can read and publish alert and incident data.

## Behavior and limits

- Keep clock offsets well below `peer_timeout`. Watch increases in
  `alertforge_gossip_clock_skew_total` (affected delta pages, receipt sets
  and silence sets). Updates dated more than one minute ahead are skipped
  without blocking other valid entries. Future alert and incident heads
  trigger a rescan from the first affected page after 30 seconds; receipt
  and silence updates rely on subsequent snapshots. A persistent offset
  can still delay fresh updates indefinitely or expire leases early.
- Silence edits commit locally. Explicit expiry takes precedence over an
  edit; concurrent edits use the latest update time, then canonical content.
  Incoming revisions are audited as `gossip`. Offline peers can still notify
  during propagation. A lost node can lose an unreplicated edit.
- Live delivery waits one `peer_timeout` at startup, then staggers attempts
  by sorted peer rank times `peer_timeout` (1–10 seconds, default 5).
  Successful receiver acknowledgements produce receipts. A matching
  receipt can complete a local job without another network send.
  When a receipt arrives during the stagger, the backup also accounts
  for the sender's receiver interval. This keeps a series of skipped
  jobs from overtaking a rate-limited sender.
  No quorum is required. Network partitions, delayed acknowledgements,
  clock skew, restarts and differing payloads can produce duplicates.
- Silence and receipt snapshots use gossip for small changes and TCP
  for larger updates and periodic repair. There are at most
  10,000 receipts. A snapshot above 8 MiB degrades to receipt-only sync;
  investigate state errors before relying on remote silences. Existing
  limits of 200 planned silences and 500 revisions per ID still apply.
- `GET /api/v2/status` lists locally visible peers. `ready` means the
  startup delay elapsed, not that every peer is reachable. `/readyz` checks
  local storage. All nodes run workers. Scrape `alertforge_gossip_members`,
  `alertforge_gossip_pages_applied_total`,
  `alertforge_gossip_last_merge_timestamp_seconds` and
  `alertforge_gossip_state_errors_total` on each instance. Alert on fewer
  members than expected, stale merges or increasing errors.

Run `task build` and `task test:gossip` with Python 3 on a POSIX host.
The disposable three-process test opens, renews and resolves an alert
through different nodes and checks incident convergence. It uses a real
webhook, waits for replicated delivery receipts, kills the sender,
pauses a second process and checks recovery on rejoin. A paused process
cannot send; this is not a two-sided live network partition test. Killing
the sender immediately after the receiver accepts a request, before the
receipt propagates, produced a duplicate resolution in local testing.

## Live partition test

`task test:partition` runs three SQLite replicas with independent local
webhooks on an internal Docker network. It disconnects one network interface
while leaving the process, its local client and its webhook running.
The client rotates writes across replicas. It checks both partitions can
deliver, state stays isolated during the split, and alerts and a silence
converge after reconnection. This does not exercise a separate load balancer.

Local development samples with one-second receiver spacing, one run per
peer timeout, measured from the start of network reconnection:

| Peer timeout | Membership observed | Alerts and silence observed | Observation window per phase |
|---|---:|---:|---:|
| 1 s | 1.17 s | 1.82 s | 6 s |
| 2 s | 1.49 s | 2.14 s | 7 s |
| 5 s | 1.51 s | 2.17 s | 13 s |

Each run received 11 firing items for 10 eligible identities. The same
alert submitted to both isolated sides was delivered once per side. No
other duplicates or missing identities were observed in these windows.
Before replica pacing was corrected, the two-node side could send a
third copy. Reproduce shorter delays after building the test image with
`python3 -B test/compat/partition.py --peer-timeout 2` or `1`.
