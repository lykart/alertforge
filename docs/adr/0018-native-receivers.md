# 0018. Embed the pinned Alertmanager receiver integrations

Status: Accepted

## Decision

Use the upstream configuration loader, notification templates and
integration constructors from Alertmanager v0.35.1. Keep AlertForge
routing, deadlines and delivery attempts in State. Create one durable
job per integration, with an immutable input snapshot and a receiver
file revision. Check the lease again after rate limiting. Do not log
upstream errors or expose private delivery payloads in the reader API.

## Consequences

Provider protocols, defaults and message limits follow the pinned Go
module without a second service. The binary and dependency graph grow.
Fan-out consumes additional State space, but one failed integration
does not cause a successful sibling to be retried. The dispatcher
serializes sends because some integrations mutate client state. This
limits throughput. Upstream routing and distributed notification logs
are separate compatibility targets.
