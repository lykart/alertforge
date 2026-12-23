# 0008. Scope credentials and network exposure by endpoint group

Status: Accepted

## Context

Alert senders, scrapers and health checks may run on a trusted network
while users connect through a public proxy. A global authentication switch
cannot represent those trust boundaries.

## Decision

Select one provider per route group. A group override replaces the entire
default policy. Only credentials in that policy grant access. Legacy source
tokens are an ingestion override. Preserve the old behavior when no policy
applies: open operational endpoints and no ingestion route.

Providers return a principal. Bearer identifies the configured source;
Basic uses the username. An explicit anonymous policy enables access
without an authenticated subject. Anonymous ingestion uses one configured
identity, never a request header. This extends ADR 0007.

Bind both addresses before serving. When split, register service routes
only on the internal listener. Keep user-facing routes separate so a future
OIDC provider does not change how services authenticate.

## Consequences

Anonymous senders sharing labels share a lifecycle. Use per-sender
credentials when attribution matters. Binding a second address does not
implement network isolation. Limit simultaneous bcrypt checks per policy
and return 503 on saturation so senders can retry.
