# AlertForge

**Record Prometheus alerts, group them into incidents, and test rule changes against the same history.**

AlertForge runs as a single Go binary with an embedded web console. Send alerts
directly from Prometheus or VMAlert, or observe an existing Alertmanager.
Start with SQLite and leave notification delivery off while you investigate.

[Quick start](#quick-start) · [Documentation](docs/README.md) · [Production examples](examples/production/) · [API](docs/openapi.yaml) · [Roadmap](docs/roadmap.md)

![Overview showing 24 hours of alert openings, active alerts by severity, and recent transitions](docs/images/overview.png)

**Browser demo:** choose **Try the demo** on the project website, or run
`task website:dev` and open `/alertforge/demo/` on the local site. Expand
the payments group in Correlation, follow its incident, then try changing
`oncall` in Rule comparison. The demo uses synthetic data, sends no
notifications and resets on reload.

## Quick start

From an [extracted archive](docs/guides/install.md), run `./alertforge serve`.
The bundled `alertforge.yaml` enables the console, read API and ingestion on
loopback without a login. SQLite starts automatically. Open
[AlertForge](http://127.0.0.1:9093/) and send the sample below.

From a source checkout, run `task serve` or start the Docker Compose demo:

```sh
ALERTFORGE_PROFILE=dev docker compose up --build -d
```

The `dev` profile enables anonymous access on the loopback port. Once
`/readyz` returns HTTP 200, send a sample alert:

```sh
curl -fsS -i http://127.0.0.1:9093/readyz
curl -fsS -i http://127.0.0.1:9093/api/v2/alerts \
  -H 'Content-Type: application/json' \
  -d '[{
    "labels": {
      "alertname": "HighRequestLatency",
      "service": "checkout",
      "instance": "checkout-01",
      "severity": "critical"
    },
    "annotations": {"summary": "Checkout latency exceeds two seconds"}
  }]'
```

Open [Overview in dark mode](http://127.0.0.1:9093/ui/overview?theme=dark) and select
**HighRequestLatency** under **Recent transitions** to inspect its timeline.
In [Replay](http://127.0.0.1:9093/ui/replay), select **Run simulation** and
step through the recording. The screenshots use a larger synthetic dataset
with incident tracking and shadow routing enabled. The quick start leaves
both features off; use **Compare examples** to try their policies locally.

Stop the binary with Ctrl+C or Compose with `docker compose down`. History
persists in `data/alertforge.db` or the Compose demo volume, respectively.
Compare the [minimal configuration](alertforge.yaml) with the
[complete annotated example](examples/alertforge.full.yaml). The latter runs locally
with anonymous access and shadow delivery. See [storage profiles](docs/reference/configuration.md#local-storage-profiles)
or [run from source](docs/reference/configuration.md#run-from-source).

## From alerts to incidents

Three alerts fire in the payments service: slow queries, a rising error rate,
and high request latency. Should they open one incident? Group by service and
region, require two matching alerts, and set how long the group must stay
healthy before it resolves.

Expand an incident to see which alerts counted, when the threshold was met,
and why the severity changed. [Track incidents](docs/reference/configuration.md#incident-tracking)
without paging anyone, or [route them to receivers](docs/reference/routing.md#cel-selection).
The [Telegram example](examples/notifications/README.md#incidents) links
each notification to the incident and its decision history.

![A payments incident with three member alerts and the decisions that moved it from pending to active](docs/images/incidents.png)

## Replay an incident before changing the rules

Select a time window and narrow it by source or labels. Step through recorded
transitions in observation order, then choose **Compare rules on this window**
to see which rule and receiver matches a proposed change adds or removes.
Replay leaves live alerts untouched and sends no notifications.

Correlation shows live groups and their open incidents. Routing explains
which routes match and when each receiver would be notified. Select
**Edit and compare** to open [Rule comparison](docs/reference/comparison.md) and
edit a copy to see which receivers would gain or lose alerts, when messages
would be planned and how group membership would change. Simulations never
replace the server configuration.

![Dark-mode replay at step five of seven, filtered to Prometheus alerts in the us-east region](docs/images/replay.png)

Explore the console: [Correlation](docs/images/correlation.png) ·
[Routing](docs/images/routing.png) · [Rule comparison](docs/images/comparison.png).

Compare CEL rule sets from the CLI with the [example rule sets](examples/rules/).
See [historical replay](docs/reference/configuration.md#historical-replay),
[rule comparison](docs/reference/comparison.md), and [routing traces](docs/reference/routing.md).

## Fit AlertForge into your stack

| Goal | Start here |
| --- | --- |
| Migrate an existing Alertmanager configuration | [Try the importer](examples/migration/README.md) locally in shadow mode before switching senders. |
| Keep Alertmanager in charge of delivery | [Companion](docs/guides/companion.md) records grouped webhooks and reconciles state through the API. |
| Forward selected alerts or incidents to Alertmanager | [Gateway](docs/guides/gateway.md) publishes, renews, and resolves alerts independently of native delivery. |
| Deliver notifications directly | [Native delivery](docs/reference/notifications.md) supports the 18 receiver types in Alertmanager v0.35.1, with [silences, inhibition, and schedules](docs/reference/suppression.md). |
| Start with PostgreSQL 17+ | `task up:postgres` and `task up:hybrid` start storage-only profiles. The schema initializes automatically. [Enable UI, reads and ingestion](docs/reference/configuration.md#local-storage-profiles) for a local trial or configure [access policies](docs/reference/configuration.md#access-policies). |
| Run multiple instances | Choose [shared PostgreSQL](docs/guides/ha.md) or [autonomous SQLite replicas](docs/guides/gossip.md). |
| Deploy on your own infrastructure | Review the [production examples](examples/production/), [installation guide](docs/guides/install.md), [Helm guide](docs/guides/helm.md), and [access policies](docs/reference/configuration.md#access-policies). |

**[Download v0.1.0](https://github.com/lykart/alertforge/releases/tag/v0.1.0)** · Check [Alertmanager compatibility](docs/reference/alertmanager-compatibility.md)
and [release checks](docs/release-gates.md) for tested workflows and known gaps.

[Configuration and operations](docs/reference/configuration.md) · [Architecture decisions](docs/adr/) · [Contributing](CONTRIBUTING.md) · [Apache 2.0](LICENSE)
