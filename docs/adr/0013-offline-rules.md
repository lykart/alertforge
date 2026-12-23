# 0013. Evaluate typed rules against one recording

Status: Accepted

## Context

An operator needs to review proposed rules before trusting them with live
alerts. Two independent reads could observe different exports or retention
passes. A rule match is not a notification.

## Decision

Compile versioned standalone RuleSet documents using CEL-Go, with a closed
set of typed inputs, boolean output, expression limits and runtime cost
accounting. Keep time and lifecycle in Go. Evaluate both rule sets on one
read-only replay, including initial snapshots, in stable order. Keep actual
baseline measurements and observed delivery evidence separate from matches.
Join evidence by occurrence ID and sequence, never by label similarity.

Use the operator's pinned amtool for offline source validation. Translate
supported route selection to the same rule format. Report unsupported
behavior and required bindings; never install a translated candidate.

## Consequences

CEL adds a build dependency but no runtime service. A failed evaluation
invalidates the comparison. Findings depend on the supplied evidence and
recorded coverage. Grouping, suppression, timing and transport need their
own implementations and independent compatibility tests.
