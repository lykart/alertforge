# AlertForge Helm chart

The default release runs one SQLite writer with a retained 2 GiB PVC.
Ingest, API reads and the UI are disabled until configured. The source
chart uses `alertforge:<appVersion>`; override `image.repository` and
`image.tag` with a verified image. The published chart pins its release image.

Resource names default to `alertforge` regardless of the Helm release name.
Use `fullnameOverride` for additional releases in the same namespace. When
upgrading an older release, set it to the previous name (e.g. `af-rc`) to
keep the existing Service and PVC. Use a single Service-compatible DNS label
(1–63 lowercase letters, digits or hyphens, starting with a letter and
ending with a letter or digit). Selectors still use the Helm release name.

```sh
helm lint --strict .
helm template demo . -f my-values.yaml
```

For a shared PostgreSQL 17+ primary, prepare a Secret containing the
`postgres-dsn` file and use:

```yaml
replicaCount: 2
existingSecret: af-runtime-v1
config:
  storage:
    state: {driver: postgres, dsn_file: /run/secrets/postgres-dsn}
topologySpread: {enabled: true}
podDisruptionBudget: {enabled: true, minAvailable: 1}
```

`config` becomes `/etc/alertforge/alertforge.yaml`. `configFiles` adds
plain files there. Both are visible in the ConfigMap and Helm history.
Use `existingSecret` for files in `/run/secrets` or mount a CSI volume.
Changing the ConfigMap triggers a rollout; version external secrets separately.

See `values.yaml` for defaults and `values.schema.json` for supported types.
The repository includes `docs/guides/helm.md` and layered profiles under
`examples/production/kubernetes/`.
