# 0035. Bound compatible ingestion by request rather than label count

Status: Accepted

Alertmanager v0.35.1 does not cap labels per alert. Its per-alertname
limit counts distinct alerts. Applying native field limits to imported
configurations rejected valid batches before routing.

In Alertmanager ingestion mode, allow 4 MiB and 10,000 observations per
request. Return 413 before writing an oversized batch. The byte limit
bounds decoding and the count bounds transaction work for tiny alerts.
These are AlertForge resource limits, not upstream defaults. Keep native
ingestion limits and the SQLite group-commit threshold unchanged.

Use the aggregate input budget plus 1 KiB of metadata in CEL, retaining
the per-rule execution cost limit. Gossip accepts the same wide maps
inside its existing page budget. Roll out compatible readers on all
replicas before sending wider alerts.
