# Offline Alertmanager import

Use the importer to compare **receiver selection** against Alertmanager
v0.35.1. It produces an offline RuleSet candidate and a migration assessment.
It does not load a running server, import silences or other live state, send
notifications, or apply the result. `deployable` is always `false`.

```sh
alertforge import-alertmanager --root DIR --file alertmanager.yml \
  --baseline v0.35.1 --amtool PATH --format json
```

Use `--format text` for a human-readable assessment. For example, with the
repository fixture and a locally installed, trusted release executable:

```sh
alertforge import-alertmanager --root test/compat --file alertmanager.yml \
  --baseline v0.35.1 --amtool /opt/alertmanager/amtool --format json > report.json
jq -e '.candidate // empty' report.json > candidate.yaml
alertforge check-rules --rules candidate.yaml
```

Run each command only after the previous one succeeds. JSON is valid YAML.
Keep reports private: receiver identifiers, label names and matcher literals
are policy data and appear in the candidate. Do not put credentials in these
identifiers or matchers.

## Web preview

**Preview skips upstream validation.** It does not run `amtool check-config`,
read files, expand template globs or contact external services. The first
diagnostic flags this even when selection compiles. File references and
unsupported settings remain unverified. Run the offline importer above
with the original files before relying on the result.

Submit one UTF-8 YAML mapping (at most 256 KiB, 4,096 nodes including
mapping keys, depth 32). Use string receiver names, string matcher values,
ASCII label identifiers and boolean `continue` values. Omit a child receiver
to inherit it. Unknown sections, receiver fields or route fields and invalid
selection structures block the candidate. Integration options are assessed
without checking their full upstream schema. Only receiver IDs used by
routes and matcher data enter the generated selection rules. Template text,
file paths and delivery settings are omitted. `deployable` remains `false`.

## Input boundary and validation

- Supply the root, root-relative filename, exact baseline and executable
  path explicitly. Verify the release archive checksum separately. The
  importer checks the executable's `--version`, then runs `check-config`.
  It does not download tools or expose subprocess output.
- Supply one YAML mapping with unique string keys (up to 1 MiB). The
  configuration and up to 256 template matches share a 16 MiB budget;
  repeated matches count each time. Split multi-document
  files and expand anchors, aliases, merges and explicit tags beforehand.
- Resolve input files and template globs relative to the configuration
  directory inside the root. Absolute paths, backslash escapes, escapes
  through symlinks, unavailable input files and empty globs fail validation.
  This is stricter than `amtool`, which can accept unmatched templates.
  Use a stable, dedicated source tree containing only the intended inputs.
- Validation uses a private temporary copy of the configuration and matched
  templates, removed on return. Credential file references are checked
  against the source tree without copying their contents as credentials.
  Keep credential files outside template globs. No output file is created
  for an event recorder.
- A nonzero exit and `candidate: null` indicate failure, including rejected
  source syntax, unresolved references, unsupported selection syntax or
  failure to compile within the RuleSet limits. Fix the source or translate
  manually. Review diagnostics even on success.

## Selection semantics

Each route contributes an ordered CEL rule. A child requires its ancestors'
conditions and the absence of an earlier matching, non-continuing sibling.
`continue: true` allows later siblings to match. A parent selects its own
effective receiver only if **no** child matched, including continuing children.
An omitted child receiver inherits its parent's receiver. Receiver identifiers
must satisfy RuleSet naming restrictions.

Supported `matchers` entries contain one ASCII identifier, one operator
(`=`, `!=`, `=~`, `!~`) and a double-quoted string. For example:

```yaml
matchers: ['team=~"ops|infra"', 'severity!="info"']
```

Conditions are ANDed, including legacy `match` and `match_re` string maps.
Regular expressions match the whole value. Missing labels compare as empty
strings using a guarded lookup in the CEL `labels` map. Label names and
values are encoded as string literals. Combined matcher strings, ambiguous
escapes and alternate matcher modes require separate review.

## Reading the assessment

`diagnostics` lists source paths, target paths (`-` for no mapping), outcomes
and reasons in deterministic order. Indices start at zero; ranges exclude
the end index. Unrecognized or dynamic keys use `.field[index]` to avoid
printing arbitrary input. `preserved` records source validation only;
`translated` identifies selection mappings. `manual action required` means
the operator must supply a binding or check a setting. Use the source field
path to locate the original reference. Rebind inline secrets externally.
`unsupported` identifies omitted behavior; `invalid` blocks the candidate.

All 18 receiver integrations are assessed, including omitted delivery
defaults. Receiver fan-out, credentials, HTTP/TLS behavior, notification
templates, retries and resolved notifications require separate configuration.
Grouping, timers, route and receiver labels, inhibition, calendar windows
and time zones do not affect the candidate. A selected receiver may therefore
correspond to a suppressed notification. Tracing and event recording are
also assessment-only. Web settings and runtime flags, including matcher mode,
are not inferred from the YAML.

Before cutover, follow the [compatibility matrix](alertmanager-compatibility.md#versioned-verification-and-comparison).
Keep pinned server results, observed deliveries and simulated decisions
separate. Passing `check-config` and compiling the candidate do not establish
server or delivery parity.
