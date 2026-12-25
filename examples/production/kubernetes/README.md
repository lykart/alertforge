# Kubernetes deployment profiles

Run from this directory. Start with [values.yaml](values.yaml) for Basic
UI/API access and independent Bearer tokens for ingest and metrics. Add one
storage profile, then optional overlays in order. Later files override earlier
ones. Storage profiles alone do not enable ingest or the UI.

| Storage profile | Replicas | Required storage |
|---|---:|---|
| [SQLite](values-sqlite.yaml) | 1 | Retained PVC or existing claim |
| [Hybrid](values-hybrid.yaml) | 1 | PVC plus `history-dsn` |
| [PostgreSQL single](values-postgres-single.yaml) | 1 | `postgres-dsn` |
| [PostgreSQL HA](values-postgres-ha.yaml) | 3 | Shared `postgres-dsn`, spread and disruption budget |

Use an external PostgreSQL 17+ primary. Prepare `af-runtime-v1` in the
target namespace with the relevant DSN, `users.yaml` (username to bcrypt
hash map), `ingest-token` and `metrics-token`. Use independent random tokens.
For [Vault CSI](values-vault-csi.yaml), apply that overlay last and provide
the same files through an existing SecretProviderClass and service account.

| Optional overlay | Behavior |
|---|---|
| [Shadow](values-shadow.yaml) | Plan notifications without delivery. |
| [Test](values-test.yaml) | Add after shadow to exercise the local sink. |
| [Live](values-live.yaml) | Use instead of shadow. Mount [routes.yaml](routes.yaml), [receivers.yaml](receivers.yaml), `telegram-token` and `telegram-chat` with the runtime files. Set the real external URL. |
| [Companion](values-companion.yaml) | Poll an existing Alertmanager using `companion-token`. Replace the URL. |
| [Gateway](values-gateway.yaml) | Add after common and shadow values. Replace the URL and provide `gateway-token`. **Forwards real alerts even in shadow.** |

## Render and install

Set `IMAGE` and `TAG` to a verified repository and immutable tag with digest.
Check the namespace, context, access to the primary, credentials and resource
limits before installing. This example starts without external delivery.

```sh
chart=../../../deploy/helm/alertforge
set -- -f values.yaml -f values-postgres-ha.yaml -f values-shadow.yaml \
  --set-string image.repository="${IMAGE:?}" --set-string image.tag="${TAG:?}"
helm lint --strict "$chart" "$@"
helm template shared "$chart" -n alerts "$@"
helm install shared "$chart" -n alerts "$@" --wait
kubectl -n alerts rollout status deployment/alertforge
kubectl -n alerts get pods -l app.kubernetes.io/instance=shared -o wide
```

Verify readiness and metrics on every pod, one leader and a synthetic
alert's timeline and shadow plan. Check failover before routing real traffic.
See the [Helm guide](../../../docs/guides/helm.md) for upgrades and recovery.

[Full reference](values-full.yaml) is standalone. Replace the example image,
registry credentials, TLS host, CA ConfigMap and Secret names. It assumes
an installed monitoring operator. To simulate Prometheus discovery offline:

```sh
helm template shared "$chart" -f values-full.yaml \
  --api-versions monitoring.coreos.com/v1/ServiceMonitor
```
