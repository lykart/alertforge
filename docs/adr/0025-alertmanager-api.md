# 0025. Expose Alertmanager-compatible resources over native State

Status: Accepted

Serve current alerts, selected groups, receivers, status and silences on
the public listener using the existing API and silence policies. Keep
direct ingestion on the service listener. A display author on a silence
is not an authenticated principal. Apply native revision checks and record
the authenticated actor for every mutation.

Grafana parses `config.original` and requires a root route. Expose receiver
names and the unconditional alert fallback with its grouping keys. If there
is no fallback, use an inert, projection-only receiver. Never render CEL
expressions, credentials or paths. Report the actual build version.
Gossip is disabled, including on installations with PostgreSQL worker
election. Native API v1 remains the interface to source-scoped history.

Keep atomic batch semantics by default. Make best-effort per-alert
validation explicit with `server.alertmanager_ingest`. A 400 in this
mode may follow a commit, so clients must not assume a rollback. Limit
structural failures to whole-batch rejection in both modes. Keep the
same resource limits and reject future starts in both modes.
