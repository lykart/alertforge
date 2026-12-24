# Alertmanager Companion

Companion observes one cluster without replacing existing receivers.
Use **Sources** or `GET /api/v1/companion` to inspect synchronization,
missing observations, upstream inhibition and read-only silences. Imported
alerts remain searchable. They and incidents containing them are excluded
from native delivery.

```yaml
auth:
  ingest:
    type: bearer
    sources:
      - id: am-demo
        token_file: /run/secrets/webhook
companion:
  source_id: am-demo
  webhook: true
  url: https://alertmanager.example.test
  token_file: /run/secrets/reader
  interval: 30s
```

Configure `auth.api` and `auth.ui` separately. Use the same fresh `am-`
source for all replicas. State reserves it across restarts even after the
adapter is disabled. The outbound bearer token file is optional. No URL
means webhook-only; omit `webhook` for polling only. Both default to off.

Append an integration to an existing Alertmanager receiver, preserving
its other integrations and route tree:

```yaml
webhook_configs:
  - url: https://ingest.example.test/api/v2/alertmanager/webhook
    send_resolved: true
    http_config:
      authorization:
        credentials_file: /run/secrets/webhook
```

Use the ingestion listener. Authenticated webhook principals must match
`source_id`. Explicit anonymous ingestion accepts anonymous webhooks.
The standard v4 payload contains per-member states; the group status never
overrides them. Truncated groups only update included members. Both inputs
ignore `alertforge_origin=alertforge`. Duplicate deliveries do not create
new occurrences.

At startup and after each interval the worker reads all API v2 alerts,
including suppressed and unprocessed alerts, then all silences. Each
response is limited to 8 MiB and 1,000 items. Invalid, partial or failed
reads preserve the previous snapshot and break the missing streak.
The current index is bounded at 10,000 open identities and 16 MiB.
Upstream silence comments and matchers are visible to API readers.

By default only explicit recovery closes an alert with the same start.
For an **unfiltered** upstream endpoint, optionally set `missing_snapshots: 3`
and `missing_grace: 5m` under `companion`. Both thresholds must be met.
An inferred end appears as `expired` with `inferred_end` in Timeline,
and can be restored. A filtering proxy can return a syntactically complete
but misleading array; leave inference off in that case. Short events between
polls and during group waits can be invisible.

Run `task test:companion` for an isolated test against Alertmanager v0.35.1.
