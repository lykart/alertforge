# Alertmanager Gateway

Gateway publishes state using `POST /api/v2/alerts`. It is off unless a
`gateway` section is present. Start with a dedicated test receiver and
keep the existing direct path. **Native `shadow` and `test` modes do not
disable Gateway.** Enabling both live delivery and Gateway may notify twice.

```yaml
incidents:
  policy_file: /etc/alertforge/correlation.yaml
  min_members: 2
notifications:
  mode: shadow
  policy_file: /etc/alertforge/routes.yaml
  suppression_file: /etc/alertforge/suppression.yaml
gateway:
  url: https://alertmanager.example.test
  token_file: /run/secrets/publisher
  sources: [monitoring]
  alerts: false
  incidents: true
  interval: 30s
  lease: 2m
```

Choose at least one of `alerts` or `incidents`. Use exact direct source
IDs. The `am-` prefix is excluded. Gateway uses the current members of
groups that have passed their routing wait and been scheduled. Receiver
names do not select Alertmanager receivers. Multiple routes for the same
subject produce one state. Alertmanager handles grouping, repeats and
downstream routing. Use `interval` from 1s to 10m and `lease` from three
intervals to 1h (defaults: 30s and four intervals). The optional token
file is read at startup.

Add a **first** child route to the existing Alertmanager tree. Define
`published` as a receiver that never sends back to AlertForge:

```yaml
routes:
  - receiver: published
    matchers: ['alertforge_origin="alertforge"']
    continue: false
```

Retain the original routes after this child. Gateway sets
`alertforge_origin=alertforge` and `alertforge_source`. Incidents have
their own `incident_id`, group labels, `rule`, `alertname` and `severity`.
If labels change, the old identity is explicitly closed before opening the
new one. [Companion](companion.md) ignores marked inputs even on a
misconfigured return path. Never strip the marker.

Local suppression and route eligibility apply before publication.
Incidents require all members to be active, allowed and unmuted. Incident
publication additionally requires unfiltered GET access to upstream alerts
and silences. A suppressed or unprocessed original with identical labels,
or an active silence matching a member, blocks its synthetic incident.
Incomplete reads abort the cycle. Check upstream routing, inhibition and
maintenance policies for the **new** label sets: rules that depend on
labels absent from an incident cannot be reconstructed from an API snapshot.

The worker renews state in batches of 100, bounded to 4,096 subjects and
8 MiB per desired set. Active identities survive restart in State. Failed
cycles retry on the next interval. Failure beyond the lease can produce
upstream expiry. A target change does not replay old identities to the
new target. See **Notifications** or `GET /api/v1/gateway` for per-process
counters; firing counts include renewals, not end-user deliveries.

## Fallback before cutover

1. Retain the original sender configuration and Alertmanager routes.
   Verify delivery to an independent local receiver with `task test:gateway`.
2. Compare direct and synthetic matches, silences, severity changes and
   recovery. Keep independent monitoring and critical fallback routes.
3. If reverting, restore and test the original sender and receiver paths
   **first**. Removing Gateway alone does not restore direct delivery.
4. Remove `gateway`, validate and restart. Wait out the previous lease,
   verify marked alerts disappear and check for duplicate notifications.
