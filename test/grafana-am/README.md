# Grafana Alertmanager smoke test

Run from the repository root with Node 22+, local Docker (OrbStack or Docker
Desktop with `host.docker.internal` reaching host loopback), and Chromium.
The runner reuses Playwright from `test/ui` if installed. Otherwise install
it locally:

```sh
npm install --prefix test/grafana-am --no-save --package-lock=false playwright@1.66.1
test/grafana-am/node_modules/.bin/playwright install chromium
```

```sh
task build
node test/grafana-am/run.mjs
```

The runner starts `bin/alertforge` with fresh SQLite state, a shadow route
to `sink`, and anonymous silence writes. It provisions the built-in
Prometheus Alertmanager datasource in a disposable `grafana/grafana:13.4.1`
container. Both listeners use random loopback ports. Grafana grants anonymous
Admin access for this exercise. No deployment configuration is needed.

The test seeds one alert directly, then checks the Grafana datasource proxy
and Alerting API. Chromium runs the datasource Test, opens Active notifications,
Notification configuration and Silences, previews a matcher and submits the
silence. With a returned ID, the runner verifies suppression, edits the comment
and expires the silence through Grafana, then checks alert recovery.
Failures produce a nonzero exit code. Missing-ID probes are diagnostic only.

`UI` lines show browser traffic. The datasource Test probes build info and
the Mimir-prefixed status URL before testing `/api/v2/status`. The first
two may return 404; a successful Mimir status probe makes Grafana reject
the Prometheus implementation. Alerting pages use `/api/alertmanager/<uid>`
instead of `/api/datasources/proxy/uid/<uid>`. The Silences page sends
`ruleMetadata=true&accesscontrol=true` and separately requests silenced alerts.

The datasource Test accepts HTTP 200 for status. Grafana Alerting also
parses `config.original`: a receivers-only projection produces HTTP 500
(`no routes provided`). For this fixture, a root `route: {receiver: sink}`
and `receivers: [{name: sink}]` are sufficient. Grafana returns the parsed
configuration under `config` in its own Alerting API.
