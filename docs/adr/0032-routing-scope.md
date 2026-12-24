# 0032. Separate notification grouping from source identity

Status: Accepted

Amend [0031](0031-alertmanager-migration.md). Migrated trees group by route
and selected labels across senders. Write `group_by_source: false` explicitly
so previously deployed documents still use source isolation and keep their
checkpoint version. Changing scope changes the effective policy version.
Source identity remains part of alert storage, inhibition and membership.

Bound trees by document size, depth and expanded metadata rather than by
node and label counts. The planner visits only selected nodes after the
upstream match; traces retain document order and explain skipped routes.
Keep the separate CEL route count budget for predicate execution.
