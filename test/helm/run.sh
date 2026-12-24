#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
chart=deploy/helm/alertforge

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
    if manifest=$(helm template demo "$chart" --set "$1" 2>&1); then
        echo "Unexpected success: $1" >&2
        exit 1
    fi
    contains "$2"
}

helm lint --strict "$chart"
render
contains 'kind: PersistentVolumeClaim'
contains 'helm.sh/resource-policy: keep'
contains 'claimName: "af-demo"'
contains 'type: Recreate'
contains 'replicas: 1'
contains 'mountPath: /data'
contains 'type: ClusterIP'
contains 'readOnlyRootFilesystem: true'
contains 'automountServiceAccountToken: false'
contains 'path: /readyz'
contains 'path: /healthz'
excludes 'prometheus.io/scrape'

render --set storage.sqlite.existingClaim=restored,existingSecret=custom
contains 'claimName: "restored"'
contains 'secretName: "custom"'
excludes 'kind: PersistentVolumeClaim'

pg=storage.driver=postgres,replicaCount=3,existingSecret=runtime,monitoring.podAnnotations=true
helm lint --strict "$chart" --set "$pg"
render --set "$pg"
contains 'replicas: 3'
contains 'secretName: "runtime"'
contains '/run/secrets/alertforge.yaml'
contains 'prometheus.io/path: "/metrics"'
excludes 'kind: Secret'
excludes 'kind: PersistentVolumeClaim'
excludes 'mountPath: /data'
excludes 'migrate'
excludes 'initContainers:'

reject replicaCount=2 'sqlite requires replicaCount=1'
reject storage.driver=postgres 'postgres requires existingSecret'
reject storage.driver=unknown 'storage.driver must be sqlite or postgres'
reject "$pg,replicaCount=0" 'replicaCount must be a positive integer'
