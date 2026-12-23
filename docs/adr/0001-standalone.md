# 0001. Standalone engine with protocol adapters

Status: Accepted

## Context

Notification webhooks can omit short-lived or suppressed alerts. Their group
keys describe delivery batches, not incident identities.

## Decision

Build a single Go binary. Target the Prometheus Alerts API v2 POST format
first. Keep Alertmanager webhooks, snapshot reads and publishing as separate
optional adapters. Compose deployments through adapters rather than a global
mode switch. Start with one instance and a passive history release.

## Consequences

Source identity and domain state are independent of receiver configuration.
The engine will own expiry and eventually delivery. Wire compatibility on
ingest does not imply compatibility with Alertmanager configuration or UI.
The first release needs a parallel notification path.
