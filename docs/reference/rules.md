# Offline rule sets

## Web workspace

CEL stands for **Common Expression Language**. For example,
`"severity" in labels && labels["severity"] == "critical"` matches alerts
with a critical severity label. A RuleSet compares those matches directly,
without running group timers or delivering messages.

Open `/ui/rules` and select **CEL rules**. For the other modes see
[policy comparison](comparison.md). **Baseline** and **Candidate** in CEL mode start with editable examples.
Open a RuleSet file or type YAML directly. Use **Validate** on each side to
check types and expressions, or **Compare rules** to check both and run a
fresh simulation. Press Escape then Tab to move focus out of the editor.
Download drafts before navigating away, reloading or changing reader access.

The comparison uses the [replay window](../adr/0012-replay.md). The default is
the preceding 24 hours. From a completed Replay, **Compare rules on this
window** carries over the UTC bounds, source and exact labels. A new read
can include exports that were pending during the original replay. Clear
**Only changed** to see unchanged matches. Follow an occurrence to its
timeline. External evidence is available through the [CLI](comparison.md).

**Import Alertmanager** previews receiver selection from one YAML document.
Remove credentials before submitting. Read the [import limits](../guides/import.md)
and diagnostics. Replacing an editor only changes its temporary draft.

The three `POST /api/v1/rules/` operations use `auth.api` and JSON bodies:
`validate` and `import` accept `{"document":"..."}`, while `compare` accepts
`{"baseline":"...","candidate":"..."}` and the same query parameters as
Replay. The server limits the request body to 2 MiB. Drafts are not stored.
See [OpenAPI](../openapi.yaml) for field and error schemas.

## CLI and expressions

`check-rules --rules FILE` validates one `alertforge.io/v1alpha1` YAML
document of kind `RuleSet`. Each entry in `rules` has a unique `name`,
a boolean CEL `match` string and an optional `receiver` identifier. Quote
literal expressions such as `"true"` so YAML does not turn them into booleans.
Names and receivers are 1–64 ASCII letters, digits, dots, underscores or
hyphens, beginning with a letter or digit. All matching rules contribute in
declaration order. A receiver names an intended destination only.

| CEL variable | Meaning |
|---|---|
| `labels`, `annotations` | Maps of string keys to string values in the recorded snapshot |
| `source` | Logical source ID |
| `status` | `firing`, `resolved`, `expired` or `superseded` |
| `kind` | Recorded transition such as `opened` or `closed` |
| `observedAt` | UTC timestamp of the observation, including for initial snapshots |

Check membership before indexing a possibly absent key:
`"service" in labels && labels["service"] == "api"`. A missing key accessed
without a guard can abort the evaluation. Annotation sampling and redaction
affect the input. Time getters use UTC; `matches` takes a literal RE2 pattern
and performs a substring search unless anchored. `all` and `exists` require
a list literal. No wall clock, network or storage functions are exposed.

Limits: 256 KiB per document, 100 rules, 2,048 bytes per expression, 128 AST
nodes, depth 32, and 10,000 CEL cost units per rule per input. The combined
input strings are limited to 4 MiB plus 1 KiB for lifecycle metadata.
An error fails the run rather than returning a partial list of matches.

## Verification

Pass `--fixtures FILE` to run a single `RuleTests` document of the same API
version. See [the four example cases](../../examples/rules/tests.yaml) and
[candidate](../../examples/rules/candidate.yaml). Each case needs a unique
`name`, `source`, `kind`, `status`, `observedAt`, nonempty `labels` and
optionally `annotations`. Specify `matches` for exact ordered rule names,
`receivers` for ordered nonempty receiver IDs, or both. Use `[]` for an
explicit negative assertion. The CLI accepts 1–1,000 cases in up to 1 MiB.
Invalid rules, evaluation errors and failed assertions exit nonzero.

See [the design decision](../adr/0013-offline-rules.md) and
[comparison report](comparison.md) for replay semantics.
