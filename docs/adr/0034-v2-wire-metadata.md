# 0034. Preserve Alertmanager API metadata without changing native period IDs

Status: Accepted

Amend [0025](0025-alertmanager-api.md). In Alertmanager ingestion mode a
valid future start, including one inferred from an explicit future end,
is returned to API v2 clients. A native occurrence cannot start after
observation. Keep the reported start as optional active State metadata
and replicate it in gossip. Map a subsequent retry or resolution bearing
that same start back to the original period, even after the clock catches
up. Exclude the display timestamp from the journal and clear it on close.

Serve a public `config.original` generated at policy load and swapped on
successful reload. Retain the validated tree without comments, including
explicit empty grouping overrides. Include public receiver labels, calendars,
inhibition matchers and resolve timeout. Never read credentials, file paths
or integration settings into the projection. CEL keeps its fallback view.
Use route identity and the matching policy version for group label lookup
instead of duplicating templates into each checkpoint group.
