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
Validate configuration and restart to apply file changes.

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

The [API](openapi.yaml) accepts JSON with `X-AlertForge-Write: 1` for
`POST /api/v1/silences` and `POST /api/v1/silences/{id}/expire`. Browser
writes must be same-origin. `GET /api/v1/silences` lists up to 500 heads,
prioritizing active and pending entries (200 combined). Append `/{id}`
to read up to 500 revisions, including manual expiry. Each silence allows
1–16 matchers and up to 1024 bytes of comment. Audit records remain in
State independently of History retention.

## Recurring rules

The [example policy](../examples/rules/suppression.yaml) inhibits a warning
while a critical subject shares its source, environment, cluster and instance.
An inhibited or silenced source can still inhibit a target. A subject
matching both sides requires a source that does not also match the target.

Schedules use an explicit IANA location and local `[start, end)` minutes.
Omit weekdays for every day. Split overnight windows at `24:00`. Skipped
local minutes never match; repeated minutes match on both passes.

- `mute`: any matching open window suppresses delivery.
- `active`: when one or more active rules match the labels, at least one
  window must be open. It cannot override a mute or inhibition.
- `repeat`: set `repeat_interval` for open windows. The shortest matching
  override in a group wins, bounded below by the route's `group_interval`.

`GET /api/v1/suppression` exposes the configured policy and reasons by
subject ID at the last planning pass. Muting a routed incident does not
uncover its members. An explicit bypass route still respects suppression.
Muted subjects leave the group without generating a false resolution.
After the last mute ends, a still-firing subject rejoins; a new group
starts its normal wait. Already transmitted messages cannot be recalled.
