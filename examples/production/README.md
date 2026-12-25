# Production deployment examples

| Runbook | Storage and recovery boundary |
| --- | --- |
| [Standalone](standalone/) | One SQLite volume. Restore it on a replacement host. |
| [Gossip HA](gossip-ha/) | Three independent SQLite stores. Current heads converge; history stays local. Preview. |
| [PostgreSQL HA](postgres-ha/) | Three HTTP replicas, one elected worker group and a shared database. |
| [Kubernetes](kubernetes/) | Helm profiles for SQLite, hybrid and single or replicated PostgreSQL clients. |

Each directory contains its own application configuration and optional
Telegram routing. Copy one directory to a private location outside the
checkout. Kubernetes also needs the repository chart. Start with a verified
AlertForge image matching the configuration. To build the local example
tag from the repository root:

```sh
task image
```

Compose runs on one Docker host. It exercises process loss; the host,
Caddy, HAProxy and any local database are single failure points. For host
failover, distribute replicas across failure domains, provide redundant
ingress and secure all cross-host links. Pin tested images by digest before
deployment. Keep senders retrying transient failures with stable labels,
source and timestamps. Delivery can repeat after a lost acknowledgement.

Monitor each instance directly over a protected network using the metrics
token. Track readiness, free disk, history health and notification backlog
independently of the service. Test recovery on an isolated network with
delivery blocked. Compare a known occurrence and timeline before admitting
traffic. Store encrypted backups, checksums and matching image/configuration
versions off-host; protect credentials and Caddy's certificate volume
separately. See [backup and recovery](../../docs/guides/backup.md),
[access policies](../../docs/guides/access.md) and [delivery](../../docs/reference/notifications.md).
