# 0015. Persist sampled incident decisions in State

Status: Accepted

## Context

An operator needs to understand when a correlation group became actionable
and why it recovered. A heartbeat can keep an alert active without adding
a journal entry. Losing a history connection must not resolve an incident.

## Decision

Run one opt-in evaluator outside ingestion. Admit members from the bounded
correlation window and check current leases in State. Retain admitted
members across window expiry when the lease is still valid and no newer
observation supersedes their evidence. Pass an explicit time to the state
machine and persist absolute deadlines, recent flapping transitions and
the last qualifying members. Commit a pass atomically in State using a
decision sequence independent of journal export. Keep one indexed head per
incident and retain previous snapshots for explanation.

## Consequences

This is a sampled shadow view, not a notification trigger. The journal and
leases are separate reads; concurrent observations can appear on the next
pass. Short-lived failures can be missed. Pausing evaluation on incomplete
history favors stale decisions over false recovery. Storing full snapshots
costs more space but allows inspection during a history outage. A single
writer and periodic evaluation are explicit constraints until HA.
