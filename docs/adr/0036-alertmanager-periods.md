# 0036. Merge Alertmanager updates under the State writer lock

Status: Accepted

Amend [0005](0005-alert-periods.md) and [0034](0034-v2-wire-metadata.md)
only for Alertmanager ingestion. Native observations still reject a firing
retry for a resolved start and route earlier resolutions to history.

Use the v0.35.1 memory provider's strict overlap test: either incoming
endpoint must fall inside the stored interval. On overlap keep the earliest
reported start and the latest observation's annotations and generator link.
An explicit lease can extend a shorter firing update; an inferred timeout
cannot. A resolution closes the active alert. If both intervals ended, keep
the later end on overlap. Without overlap the new wire interval replaces
the old one, including an earlier start or a reopening. Retained terminal
heads can outlive the upstream in-memory garbage collection window.

Keep the original native start and ID for a continuing period. Record a
same-start reopening as `restored`, not another opening. A repeated close
refreshes State without duplicating history. A distinct period starting
at or beyond the old end gets its own ID. A close predating the native
anchor supersedes any live period at observation and records the earlier
interval separately. Advance local compatible revisions across replacements
so returning to a previously used ID cannot overwrite a newer revision.

Persist `ReportedStart` on all compatible heads, including terminal heads,
as the wire start and compatibility marker. Keep it and the inferred lease
flag out of history. Compare compatible gossip snapshots by observation
time before the native tie breakers. Replaying a pre-close or pre-reopen
page must not undo the later observation. Gossip transmits heads, not a
globally ordered observation log: independently received updates may lose
intermediate transitions. Upgrade peers together and use synchronized clocks.
