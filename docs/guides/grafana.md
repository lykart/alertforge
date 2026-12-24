# Grafana integration

Grafana is optional. The demo provisions Prometheus for operational metrics,
Infinity for history and the built-in Alertmanager source for current alerts,
groups, receivers and silences. None requires direct database access.

## Built-in Alertmanager source

Select **Alertmanager** with implementation **Prometheus** and the AlertForge
public origin (no `/api/v2` suffix). Use a dedicated API reader, for example
a custom `Authorization` header with a Bearer credential. Keep forwarding of
Grafana-managed alerts disabled for a read-only connection. Select the
source in Grafana Alerting. The demo UID is `alertforge-am`.

The source reads current State. Configure a RoutingPolicy, even in shadow
mode, to populate receiver groups. With no routing, direct alerts are still
visible through `/api/v2/alerts`, but there are no selected groups.
`/api/v2/status` reports the AlertForge version and public receiver metadata.
For `alertmanager_route`, `config.original` contains the nested routing tree,
resolve timeout, named calendars and inhibition rules. Matchers and route
labels are visible to API readers. For CEL it shows the unconditional
default alert route. Without one, a display-only
`alertforge-no-default` receiver satisfies Grafana's root route requirement.
The projection does not translate conditional CEL routes or integrations.
`cluster.status` refers to AlertForge gossip, not PostgreSQL availability.

The demo reader cannot mutate silences. If granting a Grafana service
identity access to `auth.silences`, also restrict Grafana access to that
data source. Audit attributes the request to the authenticated identity,
not the client-supplied `createdBy` field.

Run `task build` and `task test:grafana-am` for the [isolated browser and
write test](../../test/grafana-am/README.md).

## Local demo

From a source checkout with Compose, Go Task and OpenSSL:

```sh
task up:grafana
task test:grafana
task down:grafana
```

Open [Overview](http://127.0.0.1:3300/d/alertforge-overview/alertforge-overview)
before stopping the demo. The optional test uses Node.js, npm and Chromium.
The first build downloads Grafana 13.4.1 and Infinity 4.1.9. The demo uses
separate volumes, generated reader and sender tokens, and a synthetic VMAlert
rule. It binds Grafana to loopback port 3300 (`GRAFANA_PORT` overrides it)
and AlertForge to loopback port 29093. Stopping preserves database volumes.
The older monitoring example on port 9093 is independent.

The routing panels count distinct subjects selected before suppression and
subjects with suppression reasons in the last locally cached evaluation.
They are independent counts, not a delivery total. Disabled routing reports
zero; an unavailable plan omits both samples. Do not sum replicas.
Active jobs are pending, retrying or sending. The failures indicator stays
on while any failed job is retained, even after the receiver recovers.

The demo allows anonymous Grafana viewers. A viewer with data source query
access can read more than the displayed panels. For a shared installation,
use authenticated Grafana access, restrict data source permissions, and
provide a dedicated `auth.api` Bearer credential. Do not use the sender
token. The reader can see all sources, including labels and annotations.

## Existing Grafana

1. Install `yesoreyeram-infinity-datasource`. Use the
   [data source provisioning file](../../deploy/monitoring/grafana/provisioning/datasources/alertforge.yaml)
   under Grafana's `provisioning/datasources/`. Set `ALERTFORGE_URL` to
   the public listener origin without a trailing slash, `ALERTFORGE_READER_TOKEN`
   to the file contents without a newline, and `PROMETHEUS_URL` to a
   Prometheus-compatible server. Use HTTPS for remote traffic. Keep the
   Infinity host allowlist limited to the reader origin.
2. Scrape `/metrics` under `job_name: alertforge`. Adapt the
   [scrape example](../../deploy/monitoring/scrape.yaml) for your network,
   authentication and internal listener. Use one deployment per dashboard.
3. Import [Overview](../../deploy/monitoring/grafana/dashboards/overview.json).
   If reusing existing data sources, replace `alertforge-metrics` and
   `alertforge-history` with their UIDs. The demo provisions the dashboard
   automatically using a file provider.

## Explore with Infinity

Use JSON, URL, GET, backend JSONata parser and Table format. Paths are
relative to the provisioned URL. Use `data` as the root selector for lists.

| Question | Request | Example fields |
|---|---|---|
| Which occurrences started in range? | `/api/v1/alerts?from=${__timeFrom:date:iso}&to=${__timeTo:date:iso}&limit=20` | `labels.alertname`, `sourceId`, `startsAt`, `status`, `id` |
| Which critical alerts are firing? | `/api/v1/alerts?status=firing&label=severity%3Dcritical` | `labels.instance`, `validUntil` |
| What changed for one occurrence? | `/api/v1/alerts/${occurrence:percentencode}/timeline?limit=20` | `kind`, `observedAt`, `alert.status` |
| Which sources have been seen? | `/api/v1/sources?limit=20` | `id`, `active`, `total`, `lastSeenAt` |
| What transitions were observed? | `/api/v1/replay?from=${__timeFrom:date:iso}&to=${__timeTo:date:iso}` | Use `changes` as root; select `observedAt`, `kind`, `alert.labels.alertname`. Inspect `warnings` before interpreting counts. |
| Is storage healthy? | `/api/v1/system` | Use `[$]` as root; select `ready`, `history.available`, `history.pendingBytes`, `exportLagSeconds` |

For the timeline, define `occurrence` as a single UUID text variable.
The history range filters **start times**, not overlap with the time window.
The source table shows current state independently of the time picker.
The dashboard deliberately shows only the first page of each list. Follow
`nextCursor` as `cursor` with identical filters for subsequent pages; never
use a page length as a total. Use the AlertForge UI for interactive paging.
A history outage returns 503 for occurrence reads; a missing series is not zero.
See [OpenAPI](../openapi.yaml) for limits and response shapes.
