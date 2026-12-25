# Running multiple AlertForge instances

Choose shared PostgreSQL for one writable history and serialized decisions.
Choose [Gossip HA](gossip.md) for autonomous SQLite replicas that can deliver
without a database service or majority. The deployment and monitoring rules
below apply only to shared PostgreSQL.

## Shared PostgreSQL

Use PostgreSQL 17+ for **both** State and History in one database. Use one
application role with permission to create and own objects in its schema.
Replicas serialize startup migrations on the primary. Run
`alertforge serve --config deploy/compose/configs/postgres.yaml`
on each host. Mount the DSN at the configured path. The example disables
ingestion and reads: configure [access](access.md) before sending traffic.
Use identical versions, source mappings, policies, templates, credentials
and synchronized clocks. Drain all old instances for schema or policy
changes. Never share SQLite files across replicas, including hybrid mode.

Point every instance at the same primary and schema using direct connections
or session pooling. Transaction pooling is incompatible with session locks.
Budget eight database connections per process, including one reserved by
the elected worker. Use TLS with certificate verification. PostgreSQL
replication, backups, promotion and fencing of a former primary belong to
the database operator. Two writable primaries can produce two leaders.

Balance traffic across ready instances; retry failed submissions with the
same labels, source and timestamps. All replicas handle API requests,
including silence changes and Companion webhooks. Use session affinity
for OIDC from login through callback and subsequent requests. A lost
instance requires sign-in again. Gateway counters are process-local.

## Recovery objectives

| Failure | Expected behavior |
|---|---|
| One HTTP process exits | Other ready replicas keep serving. Committed State survives if PostgreSQL keeps its commits (application RPO zero). Retry requests whose response was lost. |
| Worker process exits | Standbys retry once per second. Target under five seconds to elect after the lock is released on a healthy local database. Expiry, incident evaluation, retention, dispatch, Companion polling and Gateway renewal restart together. |
| Lock connection stalls | A one-second heartbeat has a two-second timeout. The server closes an idle leader session after ten seconds. Paused hosts, network faults or database overload can extend recovery. |
| Delivery interrupted | Recovery may wait for the remaining 30-second job lease plus scheduling and backoff. An accepted send with a lost ACK may repeat. Rate-limit memory resets. Choose Gateway leases longer than expected outages. |
| PostgreSQL unavailable or read-only | Readiness fails and writes cannot commit. Restore a single writable primary; clients must retry. No offline queue or automatic database promotion is provided. |

These are operational targets, not guaranteed deadlines. The surviving
replicas must have capacity for the entire workload. Writer transactions
remain serialized; measure queueing and latency before increasing traffic.

## Independent checks

Scrape `/metrics` on **each** replica with an external Prometheus or
VictoriaMetrics installation. Set a common job label per database and a
distinct instance label per replica. Route monitoring alerts independently
of this cluster. With a five-second scrape interval, investigate:

- `absent(up{job="alertforge"})` or `sum(up{job="alertforge"}) < 2`
  for 30 seconds in a three-instance installation;
- `absent(alertforge_worker_leader{job="alertforge"})` or
  `sum(alertforge_worker_leader{job="alertforge"}) != 1` for 20 seconds;
- rising `alertforge_notification_outbox_jobs`, failed ingestion requests,
  unhealthy History, database lock waits and replication lag.

Probe readiness directly and periodically send a synthetic alert through
the load balancer to an independent webhook. A leader gauge alone does not
prove that a receiver is reachable. See [the local exercise](../../test/ha/README.md)
and `task integration` for process and database-session failure tests.
