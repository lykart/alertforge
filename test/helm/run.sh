#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
chart=deploy/helm/alertforge
examples=examples/production/kubernetes
vm=operator.victoriametrics.com/v1beta1/VMServiceScrape
prom=monitoring.coreos.com/v1/ServiceMonitor

render() {
    manifest=$(helm template demo "$chart" "$@")
}

contains() {
    printf '%s\n' "$manifest" | grep -Fq -- "$1" || {
        echo "Missing: $1" >&2
        exit 1
    }
}

excludes() {
    if printf '%s\n' "$manifest" | grep -Fq -- "$1"; then
        echo "Unexpected: $1" >&2
        exit 1
    fi
}

reject() {
    expected=$1
    shift
    if manifest=$(helm template demo "$chart" "$@" 2>&1); then
        echo "Unexpected success: $*" >&2
        exit 1
    fi
    contains "$expected"
}

checksum() {
    printf '%s\n' "$manifest" | awk '/checksum\/config:/ {print $2}'
}

helm lint --strict "$chart"
check_names() {
    release=$1
    expected=$2
    shift 2
    for template in deployment service configmap; do
        manifest=$(helm template "$release" "$chart" --show-only "templates/$template.yaml" "$@")
        contains "  name: $expected"
        contains "app.kubernetes.io/instance: \"$release\""
    done
}
check_names rc alertforge
check_names alertforge alertforge
check_names alertforge alertforge --set fullnameOverride=alertforge
check_names rc af-rc --set fullnameOverride=af-rc
reject 'schema' --set-string fullnameOverride=bad_name
reject 'schema' --set-string fullnameOverride=alertforge-
reject 'schema' --set-string "fullnameOverride=$(printf 'a%063d' 0)"

render
contains 'kind: PersistentVolumeClaim'
contains 'helm.sh/resource-policy: keep'
contains 'claimName: "alertforge"'
contains 'type: Recreate'
contains 'path: /data/alertforge.db'
contains 'type: ClusterIP'
contains 'readOnlyRootFilesystem: true'
contains 'automountServiceAccountToken: false'
contains 'path: /readyz'
contains 'path: /healthz'
contains 'startupProbe:'
contains 'kind: ConfigMap'
contains '/etc/alertforge/alertforge.yaml'
excludes 'kind: Secret'
excludes 'kind: Ingress'
excludes 'kind: Job'
initial=$(checksum)
test -n "$initial"

render -f "$examples/values-sqlite.yaml" --set persistence.existingClaim=restored
contains 'claimName: "restored"'
excludes 'kind: PersistentVolumeClaim'
render -f "$examples/values-hybrid.yaml"
contains 'kind: PersistentVolumeClaim'
contains 'dsn_file: /run/secrets/history-dsn'
contains 'type: Recreate'

single="$examples/values-postgres-single.yaml"
ha="$examples/values-postgres-ha.yaml"
render -f "$single" --set config.storage.state.auto_migrate=false
contains 'replicas: 1'
contains 'auto_migrate: false'
excludes 'kind: PersistentVolumeClaim'
excludes 'kind: PodDisruptionBudget'
excludes 'mountPath: /data'
excludes 'kind: Job'
test "$initial" != "$(checksum)"

helm lint --strict "$chart" -f "$examples/values.yaml" -f "$ha" -f "$examples/values-shadow.yaml"
render -f "$examples/values.yaml" -f "$ha" -f "$examples/values-shadow.yaml"
contains 'replicas: 3'
contains 'mode: shadow'
contains 'secretName: "af-runtime-v1"'
contains 'topologySpreadConstraints:'
contains 'kind: PodDisruptionBudget'
excludes 'kind: PersistentVolumeClaim'
excludes 'kind: Job'
shadow=$(checksum)
render --is-upgrade -f "$examples/values.yaml" -f "$ha" -f "$examples/values-shadow.yaml" --set-string 'configFiles.routes\.yaml=updated'
test "$shadow" != "$(checksum)"
render -f "$ha" -f "$examples/values-vault-csi.yaml"
contains 'serviceAccountName: "alertforge-reader"'
contains 'driver: secrets-store.csi.k8s.io'
excludes 'secretName: "af-runtime-v1"'
render -f "$examples/values-shadow.yaml" -f "$examples/values-test.yaml"
contains 'mode: test'
render -f "$examples/values-live.yaml"
contains 'mode: live'
render -f "$examples/values-companion.yaml"
contains 'source_id: am-default'
render -f "$examples/values.yaml" -f "$examples/values-shadow.yaml" -f "$examples/values-gateway.yaml"
contains 'gateway:'

full="$examples/values-full.yaml"
render -f "$full" --api-versions "$prom"
contains 'kind: Ingress'
contains 'path: "/alerts"'
contains 'kind: ServiceAccount'
contains 'kind: ServiceMonitor'
contains 'port: internal'
contains 'internal_listen: :9094'
contains 'path: /metrics'
contains 'name: "af-scrape-v1"'
excludes 'kind: VMServiceScrape'
render -f "$full" --api-versions "$vm" --api-versions "$prom"
contains 'kind: VMServiceScrape'
excludes 'kind: ServiceMonitor'
render -f "$full" --api-versions "$vm" --api-versions "$prom" --set metrics.provider=prometheus
contains 'kind: ServiceMonitor'
render --set config.server.route_prefix=/af,metrics.enabled=true --api-versions "$vm"
contains 'path: /af/readyz'
contains 'path: /af/metrics'

reject 'sqlite requires replicaCount=1' --set replicaCount=2
reject 'sqlite requires replicaCount=1' -f "$examples/values-hybrid.yaml" --set replicaCount=2
reject 'requires a DSN' -f "$single" --set-string existingSecret=
reject 'requires a DSN' -f "$single" --set config.storage.state.dsn_file=/unmounted/pg
reject 'requires the selected' --set metrics.enabled=true
reject 'requires the selected' --api-versions "$vm" --set metrics.enabled=true,metrics.provider=prometheus
reject 'must be less than replicaCount' --set podDisruptionBudget.enabled=true
reject 'internal port requires' -f "$full" --api-versions "$vm" --set service.type=LoadBalancer
reject 'duplicate or reserved' --set 'extraVolumes[0].name=extra,extraVolumeMounts[0].name=extra,extraVolumeMounts[0].mountPath=/data'
reject 'schema' --set-string metrics.enabled=false
reject 'schema' --set replicaCount=0
reject 'schema' --set storage.driver=postgres
reject 'schema' --set migrations.enabled=true
reject 'schema' --set config.storage.state.driver=postgres
reject 'schema' --set config.server.alertmanager_ingets=true
reject 'schema' --set config.server.route_prefix=/alerts/
reject 'clean absolute path' --set config.server.route_prefix=/alerts/../admin
reject 'schema' --set config.auth.ingest.type=baerer
reject 'schema' --set config.auth.api.type=bearer
reject 'schema' -f "$examples/values.yaml" --set 'config.auth.ingest.sources[0].id=sender,config.auth.ingest.sources[0].token_flie=/run/secrets/token'
reject 'schema' -f "$examples/values-shadow.yaml" --set config.notifications.external_url=https://alerts.example.test
reject 'schema' --set-string 'configFiles.alertforge\.yaml=overwrite'
