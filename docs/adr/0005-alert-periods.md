# 0005. Interpret alert periods and leases

Status: Accepted

## Context

A sender can renew an alert many times. A future end time is a lease, not
proof of recovery. A restart can change the reported start time even when
the underlying problem persists. A delayed resolution can arrive after a
new period has opened.

## Decision

Fingerprint the logical source and every label using SHA-256. Version 1
encodes a version byte, length-prefixed source, label count and sorted
length-prefixed key/value pairs. Counts and byte lengths are big-endian
uint64 values. Annotations are not labels.

`Apply` consumes normalized observations with a known start and observation
time. It uses UTC without rounding. The adapter must supply a stable start
when the source omits it; the domain never invents a fresh start per retry.
Separate firing validity from explicit end times. For firing without a lease,
pass a positive timeout (default five minutes) measured from observation.

| Input | Effect |
|---|---|
| First firing | Open a period at revision 1. |
| Resolution seen first | Record a closed period without inventing a firing observation. |
| Same start, same observation | No change. |
| Same start, renewed lease or later sighting | Persist the revision without a journal event for an unchanged heartbeat. |
| Older observation or shorter firing lease | Ignore it; do not roll back annotations or validity. |
| Explicit resolution | Close the matching period. Repeated resolutions and firing for that closed start cannot reopen it. |
| Expiry timer | Check the latest lease. At or after its deadline, record expiry at the deadline, not at worker execution time. |
| Renewed firing after expiry | Restore the same period only if the lease extends beyond the expired deadline. |
| Newer start while firing | End the previous period at its lease deadline if already due by the new start, otherwise mark it superseded at the new start. Persist both results atomically. |
| Older start | Leave the latest period intact. Route late resolutions to the matching historical period; they can correct expiry or supersession. |

## Consequences

Serialize operations per fingerprint. Retain the latest closed start in
operational state to reject stale deliveries after restart. A source period
is evidence about the sender, not a count of real outages. Revision numbers
are local to a period, not a global replay order. Replay must preserve the
order of observations and timer decisions, including corrections.

The reducer owns no clock, database or ID generator. It copies incoming
annotations on changes; snapshots can share unchanged maps and must be
treated as immutable. The integration layer will assign persistent IDs and
decide which annotation changes to journal.
