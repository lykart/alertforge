# Notification suppression

Suppression changes delivery, not ingestion, history or incident lifecycle.
The [outbox](notifications.md) applies it in shadow, test and live modes.
Historical routing traces simulate the routing policy alone.

## Configuration

Example server configuration fragment:

```yaml
auth:
  api: {type: basic, users_file: /run/secrets/readers}
  silences: {type: basic, users_file: /run/secrets/operators}
notifications:
  mode: test
  policy_file: /etc/alertforge/routes.yaml
  suppression_file: /etc/alertforge/suppression.yaml
```

`auth.api` permits reading all silences, including comments and actor names.
Writes never inherit `auth.default`. Set `auth.silences` explicitly to
`basic`, `bearer` or `none` (anonymous writes). Bearer tokens must be
distinct from ingestion tokens. The console sends the same reader credential
for both operations, so include console operators in both policies.
`writable` indicates that a write policy exists, not that a particular
credential will pass it. Omit `suppression_file` to use only manual silences.
Validate configuration and [reload](notifications.md#reload) to apply suppression changes.

## Temporary silences

Use **Silences → New silence** or **Silence by alert name** in an alert's
timeline. Add a source or instance matcher to narrow the scope. All matchers
must match. `=`, `!=`, `=~` and `!~` compare strings or full-string Go
regular expressions. Missing labels equal the empty string. At least one
matcher must reject an empty value. Use `alertforge_source` for the actual
source. Incidents match their own group labels, rule name (`alertname` and
`rule`), `incident_id` and severity, independently of member alerts.

Silences apply from the inclusive start until the exclusive end. The UI
uses UTC. Edits and early expiry require the current revision; a conflict
returns 409. An edit may preserve the original start or choose a future
one. Expired silences are immutable. Each write stores the authenticated
actor, timestamp, matchers and required comment. Natural expiry follows
the clock without a synthetic write.

The [API](../openapi.yaml) accepts JSON with `X-AlertForge-Write: 1` for
`POST /api/v1/silences` and `POST /api/v1/silences/{id}/expire`. Browser
writes must be same-origin. `GET /api/v1/silences` lists up to 500 heads,
prioritizing active and pending entries (200 combined). Append `/{id}`
to read up to 500 revisions, including manual expiry. Native writes allow
1–16 matchers and up to 1024 bytes of comment. Audit records remain in
State independently of History retention.

`POST /api/v2/silences` accepts one nonempty matcher set with a budget of
256 units: `=` and `!=` cost one each, `=~` and `!~` cost eight each.
Both APIs limit JSON requests to 64 KiB, matcher names to 256 bytes,
values to 512 bytes and comments to 1024 bytes. Exceeding the v2 work or
request size budget returns HTTP 413. Use v2 to edit wider sets;
native reads and expiry still work. Upgrade all gossip peers before
creating silences with more than 16 matchers.

## Recurring rules

The [example policy](../../examples/rules/suppression.yaml) inhibits a warning
while a critical subject shares its source, environment, cluster and instance.
An inhibited or silenced source can still inhibit a target. A subject
matching both sides requires a source that does not also match the target.

Simple schedules use an explicit IANA location and local `[start, end)` minutes.
Omit weekdays for every day. Split overnight windows at `24:00`. Skipped
local minutes never match; repeated minutes match on both passes.

- `mute`: any matching open window suppresses delivery.
- `active`: when one or more active rules match the labels, at least one
  window must be open. It cannot override a mute or inhibition.
- `repeat`: set `repeat_interval` for open windows. The shortest matching
  override in a group wins, bounded below by the route's `group_interval`.

### Named calendars

Define Alertmanager `time_intervals` in the suppression file. For example,
mute the billing team during the last two evenings of each quarter and
on New Year's Day:

```yaml
apiVersion: alertforge.io/v1alpha1
kind: SuppressionPolicy
time_intervals:
  - name: billing-maintenance
    time_intervals:
      - months: [march, june, september, december]
        days_of_month: ['-2:-1']
        years: ['2026:2030']
        times:
          - {start_time: '20:00', end_time: '24:00'}
        location: Europe/Berlin
      - months: [1]
        days_of_month: [1]
        location: Europe/Berlin
schedules:
  - name: billing-pause
    matchers: [{name: team, op: '=', value: billing}]
    mode: mute
    time_intervals: [billing-maintenance]
```

In any schedule mode, use a nonempty list of calendar names **instead of**
`location`, `weekdays`, `start` and `end`. Any matching name opens the
schedule. A definition alone has no effect. A child route can also reference
these names in `mute_time_intervals` or `active_time_intervals`. A matching
mute wins over an active window. The legacy top-level `mute_time_intervals`
section in the suppression file shares the same namespace as `time_intervals`.
Names must be nonempty and unique.

`GET /api/v2/alerts/groups` reports route calendars in each member's
`status.mutedBy`: all active interval names if none is open, followed by
matching mute intervals. `muted=false` hides only the muted groups.
`active=false` filters before route calendars are applied. The same alert
can be active on another route, and route calendars do not change its
status in `GET /api/v2/alerts`.

Each calendar matches if any of its entries matches. Within an entry, all
specified fields must match, and values within a field are alternatives.
Omitted fields are unrestricted; `{}` matches all day, every day.

- `weekdays` accepts names and inclusive ranges such as `monday:friday`
  or `friday:monday` (wraps through Sunday).
- `days_of_month` counts from 1 or backwards from -1 (the last day).
  A range ending at 31 stops at month end; day 31 alone skips shorter months.
- `months` accepts names or numbers from 1 to 12. Month and year ranges
  include both ends. Quote ranges containing `:` in YAML.
- `times` uses inclusive `start_time` and exclusive `end_time`. Split
  overnight windows into two entries when the date or weekday changes.
- Each entry uses UTC unless it specifies a `location`. Prefer an IANA
  zone over `Local`, which depends on the server. Calendar checks use the
  local date and clock at the evaluation instant. In Berlin, `02:15` to
  `02:45` never opens on the spring transition day and opens twice in the
  fall. The next check is at the next UTC minute, including across clock
  changes.

## Delivery effects

`GET /api/v1/suppression` exposes the configured policy and reasons by
subject ID at the last planning pass. Muting a routed incident does not
uncover its members. An explicit bypass route still respects suppression.
Muted subjects leave the group without generating a false resolution.
After the last mute ends, a still-firing subject rejoins; a new group
starts its normal wait. Already transmitted messages cannot be recalled.
