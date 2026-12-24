# Correlation

Use `/ui/correlation` to ask which recent firing occurrences belong together.
The read-only view shows the active rules, grouping keys, source scope,
windows and aggregates. Expand a live group to see alert timelines and
open incidents with the same group ID. Links use `GET /api/v1/correlation/incidents`
and reflect current State, so historical replay omits them. A group can
exist before it meets the incident threshold.

**Live** reads the journal automatically when the page opens and again
15 seconds after each successful response. **Refresh groups** runs it immediately.
**View YAML** shows the loaded policy. **Edit and compare** opens a draft
in [Rule comparison](comparison.md#correlation). If tracking is disabled,
examples are available there instead of showing simulated groups as live.
**Freeze for replay** retains the exact UTC `asOf` value, including fractional
seconds. Run again to recompute the groups for that instant, or select
**Replay** and supply another cutoff. A late export or retention pass may
change the evidence available for an old window. Check `warnings`.

![Service and region grouping with the payments group expanded to show its linked incident and three alerts](../images/correlation.png)

## Policy

```yaml
apiVersion: alertforge.io/v1alpha1
kind: CorrelationPolicy
overlap: all
rules:
  - name: service-health
    match: 'status == "firing" && "team" in labels && labels["team"] == "ops"'
    group_by: [cluster, service]
    window: 10m
    missing: isolate
    cross_source: false
    aggregates:
      - {name: hosts, function: count_distinct, label: instance}
      - {name: regions, function: count_distinct, label: region}
```

### Group different alerts on the same instance

Paste [the instance policy](../../examples/rules/correlation-by-instance.yaml)
into the candidate in **Rule comparison → Correlation** and select **Compare policies**. With one source, these
four firing occurrences produce three groups:

| environment | instance | cluster | alertname | Group |
|---|---|---|---|---|
| prod | node-01 | east | HighCPU | A |
| prod | node-01 | east | DiskFull | A |
| staging | node-01 | east | HighCPU | B |
| prod | node-01 | west | HighCPU | C |

Group A has `count: 2` and `alert_types: 2`. Missing or empty grouping
labels isolate an occurrence, even if the other two labels match.

### Evaluation

Each rule uses the same [typed CEL inputs](rules.md) as offline comparisons.
The evaluation selects the latest change per occurrence in
`[asOf - window, asOf)` by observation time, then sequence. It considers
only firing snapshots. A terminal change removes a member; a restoration
can rejoin. A significant update replaces the previous contribution.
An unchanged heartbeat neither adds a member nor refreshes its window.
This is a recent-activity view, not a count of all currently firing alerts.

- `group_by`: one to eight distinct label names. Values are exact strings.
  The logical source is automatically part of the key unless
  `cross_source: true`. Member records always identify their original source.
- `missing: isolate` (default): if any key is absent or empty, put the
  occurrence in its own group. `skip` omits that rule match and increments
  `skipped`. A different rule can still accept it.
- `overlap: all` (default): each matching rule creates independent groups.
  `first` assigns the occurrence only to the first eligible match in YAML
  order. All in-window predicates must evaluate successfully. Membership
  counts across overlapping rules are not unique occurrence counts.
- `window`: Go duration from `1s` through `24h`. Each rule has its own cutoff.
- `count` is the built-in membership count. Optional `aggregates` lists
  up to eight named operations on labels. `count_distinct` ignores missing
  and empty strings. `sum` and `max` require a finite number on every
  participating member, parsed as float64. Invalid input or overflow fails
  the entire evaluation. These operations reduce one value per occurrence;
  they do not sum revisions or infer counter deltas.

The policy version fingerprints the normalized configuration, including
rule order. Changing it recomputes membership from the journal in a new
group ID namespace. No previous aggregate state is carried forward.

## CLI and API

`alertforge correlate --policy FILE --check` validates offline. Omit
`--check` to open the existing configured stores read-only. `--config`
defaults to `alertforge.yaml`. `--at` accepts an RFC 3339 cutoff.
Use [the example](../../examples/rules/correlation.yaml) to try the same policy
as the console.

```sh
jq -Rs '{document: .}' examples/rules/correlation.yaml |
  curl -fsS -H 'Content-Type: application/json' --data-binary @- \
    http://127.0.0.1:9093/api/v1/correlation
```

The [API](../openapi.yaml) requires reader access. Append `?at=` with the
URL-encoded `asOf` from a response to repeat that evaluation. Both transports
return groups sorted by descending count and then ID, with members in
occurrence ID order. Use the sequence and occurrence ID to find each
contributing change in the timeline.

Limits: a single 256 KiB document, 32 rules, 10,000 journal changes,
32 MiB of stored JSON across the longest window, 20,000 memberships and
16 MiB of group label and member name/instance strings. Narrow the window
or reduce overlapping rules if the run exceeds a limit. No partial groups
are returned. See [ADR 0014](../adr/0014-shadow-correlation.md).
