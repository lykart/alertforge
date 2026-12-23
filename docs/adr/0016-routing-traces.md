# 0016. Simulate routing against two recorded streams

Status: Accepted

## Context

Operators need to explain both individual alert routes and decisions made
when a shadow incident takes over. A matching predicate alone cannot tell
whether a group will still be present when its timer expires.

## Decision

Merge the alert journal and persisted incident decisions by observation
time. Use the existing correlation results captured in incident membership,
not a fresh evaluation of today's correlation policy. Seed open subjects
at the lower bound. Apply inputs before equal-time deadlines and use a
priority queue with one timer per route group, breaking ties by group ID.
Track coverage by occurrence ID across overlapping incidents. Allow explicit
alert bypass. Return evidence references and match or suppression reasons.

## Consequences

The same fixed inputs reproduce the same decisions without sleeping,
installing configuration or contacting receivers. Alert History and State
may be separate databases, so reading them is not a distributed snapshot.
The simulation starts without earlier notification state and is not
evidence of delivery. Durable scheduling and retries require the outbox.
