# Rehearse an Alertmanager migration

Use the bundled `alertmanager.yaml` to try the importer without connecting
to a monitoring system. Run the following from the repository root or
an extracted archive with `alertforge` on `PATH`. The output directory must
not already exist.

```sh
alertforge import-alertmanager --file examples/migration/alertmanager.yaml \
  --output examples/migration/output
cd examples/migration/output
alertforge validate --config alertforge.yaml
alertforge validate --config alertforge.live.yaml
alertforge trace-routes --policy routing.yaml --suppression suppression.yaml --check
alertforge serve --config alertforge.yaml
```

In another terminal:

```sh
base=http://127.0.0.1:9093
curl -i -H 'Content-Type: application/json' "$base/api/v2/alerts" -d '[
  {"labels":{"cluster":"example","alertname":"HighLatency","severity":"warning"}},
  {"labels":{"cluster":"example","alertname":"HighLatency","severity":"critical"}}
]'
curl -fsS "$base/api/v2/alerts/groups"
```

Expect HTTP 200. The critical alert routes to `oncall` and inhibits the
warning for the same cluster and alert name. The default shadow process
records decisions without calling either webhook. Stop it with Ctrl-C.

The live configuration uses a separate database and sends real requests.
The example points to two loopback paths; it does not start a receiver.
Before importing your own files, review [access, credentials and cutover](../../docs/guides/import.md).
Generated output can contain private credentials. Never commit it.
