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

- Silence edits commit locally. Explicit expiry takes precedence over an
  edit; concurrent edits use the latest update time, then canonical content.
  Incoming revisions are audited as `gossip`. Offline peers can still notify
  during propagation. A lost node can lose an unreplicated edit.
- Live delivery waits one `peer_timeout` at startup, then staggers attempts
  by sorted peer rank times `peer_timeout` (1–10 seconds, default 5).
  Successful receiver acknowledgements produce receipts. A matching
  receipt can complete a local job without another network send.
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
