# 0031. Preserve Alertmanager trees during migration

Status: Accepted

Keep the [selection assessment](0013-offline-rules.md) for comparing CEL
rules. Flattening to CEL loses route-level grouping, timers and calendar
semantics. Add an alternative `alertmanager_route` policy using the pinned
upstream route matcher and calendar library. Keep planning, durable delivery
and source boundaries in AlertForge. Configure the process-wide matcher
parser before starting workers, never during a reload.

The explicit `--output` operation creates a private directory. Preserve the
original receiver document and its relative files instead of serializing
upstream objects that redact credentials. The directory is sensitive; only
the summary can be shared. Generate separate shadow and live entry points
and State files. Do not start a server or contact a receiver during import.
Operators must compare delivery before cutover. A successful conversion
does not establish equivalence across all provider and HA behaviors.
