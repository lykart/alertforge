# Compare two rule sets

```sh
alertforge compare --config alertforge.yaml \
  --from 2026-01-01T00:00:00Z --to 2026-01-02T00:00:00Z \
  --source demo --label team=platform \
  --baseline current.yaml --candidate proposed.yaml
```

Both files are AlertForge `RuleSet` documents. Omit the optional source and
label filters to include all sources and labels. Add `--evidence evidence.json`
to join external measurements. The command evaluates recorded inputs offline;
it never starts Alertmanager or contacts a receiver.

## Read the report

The version 1 JSON report carries the replay interval, its `warnings` and
`rows` in replay order. Review retention, gap and pending-export warnings
before interpreting coverage. Initial firing snapshots (`initial: true`)
precede changes in `[from, to)` and retain their original observation times.
They describe existing state, not new notifications. Use **both** `occurrenceId`
and `sequence` to identify a row, even across tied times or a reopened alert.

* `simulation.baseline` and `simulation.candidate` are the ordered CEL
  matches. `removed` and `added` compare exact rule name and receiver pairs.
  Moving `route-1` from `old` to `new` removes the old pair and adds the new
  one. A reorder alone sets `changed` with empty differences. `changedRows`
  counts changed inputs, including initial snapshots, not unique alerts.
* `baseline` outside `simulation` holds only supplied measurements from the
  pinned Alertmanager run. `observed` holds measurements from named live,
  shadow or receiver points. An empty array means **missing evidence** for
  that stream. An absent point or receiver is also unknown.
* Each measurement keeps its outcome and identifies whether any rule matched
  its receiver on each side (`baselineRuleMatched`, `candidateRuleMatched`).
  For timed outcomes, `offsetFromReplayNs` is the signed difference between
  measurement time and recorded observation time. `statusMatchesReplay`
  compares literal statuses; no expiry or supersession is recoded as a
  resolution. Check clock alignment and compare like observation points.
  These offsets are not predicted delivery latencies.

For example, review a removed route against the receiver that accepted the
original alert. A matching rule predicts neither suppression nor a send.
An emission does not prove acceptance. The report makes no delivery counts,
parity judgments or missed-incident claims.

## Optional evidence (strict JSON, version 1)

Run once without evidence to obtain the exact replay keys. Substitute your
own keys and measurements for these synthetic examples:

```json
{
  "formatVersion": 1,
  "baselineVersion": "v0.35.1",
  "records": [
    {
      "occurrenceId": "demo-1",
      "sequence": 42,
      "baseline": [
        {
          "point": "fixture-am-egress",
          "receiver": "old",
          "outcome": "emitted",
          "at": "2026-01-01T00:01:00Z",
          "status": "firing"
        }
      ],
      "observed": [
        {
          "point": "live-sink",
          "receiver": "old",
          "outcome": "accepted",
          "at": "2026-01-01T00:01:02Z",
          "status": "firing"
        },
        {
          "point": "shadow-sink",
          "receiver": "new",
          "outcome": "truncated"
        }
      ],
      "groundTruth": "incident"
    }
  ]
}
```

`formatVersion` and `records` are required. Supply `baselineVersion` exactly
as shown whenever baseline measurements exist. The version is an assertion
by the evidence producer. Keep the binary digest, fixture, configuration,
clock and topology with the run as described in
[versioned verification](alertmanager-compatibility.md#versioned-verification-and-comparison).

Each record requires a unique replay key and both arrays; use `[]` for a
missing stream. Optional `groundTruth` is an explicit external label
(`incident` or `non_incident`), never inferred from routing or delivery.
Within each array provide one assessment per `(point, receiver)` pair.
Use nonempty names without surrounding whitespace, up to 256 bytes each.
Use redacted identifiers. Compare equivalent windows and account for retries
before summarizing a point.

| `outcome` | Meaning | `at` and `status` |
| --- | --- | --- |
| `emitted`, `accepted`, `suppressed` | Actual emission, acceptance or explicit suppression at this point | Required: RFC 3339 timestamp and `firing` or `resolved` |
| `not_observed` | Complete coverage explicitly establishes absence at this point in the assessed window | Omit both |
| `truncated`, `incomplete`, `inconclusive` | Cut-off data, partial coverage or ambiguous attribution; none establishes absence | Omit both |

Unknown or duplicate fields, nulls, trailing values, unmatched keys and
duplicate assessments fail the comparison. Limits: 8 MiB of evidence,
10,000 records, 30,000 records and measurements combined, 10,000 replay
rows and 100,000 CEL matches across both sets. Narrow the interval or filter
the recording and corresponding evidence if a limit is exceeded. Errors
return no partial report.
