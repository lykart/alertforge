# AlertForge

AlertForge is a standalone alert management engine for Prometheus-compatible
systems, written in Go. The goal is to turn related alerts into incidents and
let operators test routing and correlation rules against recorded history.

**Status: pre-alpha.** The [alert lifecycle](docs/adr/0005-alert-periods.md)
is implemented as an internal Go package. The binary validates configuration
and serves operational endpoints. Alert ingestion, storage and notifications
are not available yet. Keep your existing notification path in place.

## Quick start with Docker Compose

From the repository root, run:

```sh
docker compose up --build -d
```

Check the service:

```sh
curl -i http://127.0.0.1:9093/healthz
curl -i http://127.0.0.1:9093/readyz
curl -fsS http://127.0.0.1:9093/metrics | grep '^alertforge_build_info'
```

`/healthz` returns 200 while the server is alive. `/readyz` currently checks
the HTTP service only. During shutdown, an accepted readiness request may
return 503, but the server stops accepting new connections immediately.
`/metrics` exposes build information and runtime metrics in Prometheus format.

Use `docker compose logs -f` to follow logs and `docker compose down` to stop.
With [Go Task](https://taskfile.dev/installation/) v3, the shortcuts are
`task up`, `task logs` and `task down`.

Compose publishes only on loopback. If port 9093 is busy, run
`ALERTFORGE_PORT=19093 docker compose up --build -d` and use port 19093
in the checks above. The container runs as a non-root user with a read-only
filesystem. Edit [configs/container.yaml](configs/container.yaml) and run
`docker compose up --build -d` again to change its embedded configuration.

## Run from source

With Go 1.27.5 or later and Go Task v3:

```sh
task build
./bin/alertforge version
./bin/alertforge validate --config alertforge.yaml
./bin/alertforge serve --config alertforge.yaml
```

## Configuration

`serve` and `validate` default to `alertforge.yaml` in the working directory.
The file must contain one YAML document, at most 1 MiB. Non-string keys, unknown fields,
duplicate keys and unsupported versions are rejected.

```yaml
apiVersion: alertforge.io/v1alpha1
kind: Configuration
server:
  listen: "127.0.0.1:9093"
```

Use an IPv4 or bracketed IPv6 address and a port from 1 to 65535.
`:9093` binds all interfaces. These endpoints are unauthenticated.
If another service uses port 9093, copy the example to `alertforge.local.yaml`,
change the port and run `task serve -- --config alertforge.local.yaml`.
Restart to apply changes. SIGINT and SIGTERM allow up to ten seconds to drain
requests.

## Roadmap

1. **Alert History (v0.1):** receive `POST /api/v2/alerts` directly from
   Prometheus or VMAlert, track alert lifetimes, and expose history and
   timelines. Target SQLite by default and PostgreSQL 17+ as an option.
   This release will observe alerts without sending notifications.
2. **Replay and correlation:** evaluate declarative rules against recorded
   observations, then run them live in shadow mode.
3. **Delivery:** add incident routing, suppression and reliable notification
   delivery. Support Alertmanager as an optional integration.

See the [architecture decisions](docs/adr/) and [contributing guide](CONTRIBUTING.md).

## License

[Apache License 2.0](LICENSE).
