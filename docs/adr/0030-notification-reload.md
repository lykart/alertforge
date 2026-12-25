# 0030. Reload notification configuration per process

Status: Accepted

Amend [0004](0004-configuration.md) for notification files. Use the same
strict loader at startup and on reload. Keep listeners, credentials for
incoming requests, worker topology and rate limits stable. Require explicit
HTTP authorization independent of ingestion; also accept SIGHUP.

Serialize reload attempts. Replan active state under the database writer
lock and publish the candidate planner only on commit. Block new sender
and receiver metadata lookups during the switch. Requests already admitted
may finish. Reuse startup checkpoint reset semantics rather than carrying
old jobs across incompatible destinations. This can notify active groups
again. Replicas have no distributed configuration transaction.
