# 0004. Validate configuration before opening listeners

Status: Accepted

## Context

GitOps changes must be checkable offline. Silently skipped keys or documents
can leave operators believing the wrong policy is active.

## Decision

Use a single versioned YAML document and the same strict loader for `validate`
and `serve`. Only accept implemented fields. Apply changes on restart.
When protected endpoints arrive, separate authentication from authorization:
map source and reader tokens to principals, allowing OIDC to be added later.
Keep secret values outside versioned configuration.

## Consequences

Invalid configuration fails before binding. Validation does not check network
availability. The current operational endpoints require network isolation.
