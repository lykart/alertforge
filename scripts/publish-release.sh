#!/usr/bin/env bash
set -euo pipefail

[[ "$GITHUB_EVENT_NAME" == workflow_dispatch && "$GITHUB_REPOSITORY" == lykart/alertforge ]]
tag=$GITHUB_REF_NAME
[[ "$GITHUB_REF" == "refs/tags/$tag" && "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?$ ]]
version=${tag#v}
image=ghcr.io/lykart/alertforge
charts=ghcr.io/lykart/charts
chart=alertforge-$version.tgz
dist=$PWD/dist/$tag
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export DOCKER_CONFIG="$work/docker"
export HELM_REGISTRY_CONFIG="$DOCKER_CONFIG/config.json"

verify_tag() {
    [[ "$(gh api "repos/$GITHUB_REPOSITORY/commits/refs/tags/$tag" --jq .sha)" == "$GITHUB_SHA" ]]
}

require_unused() {
    local result
    if result=$(docker buildx imagetools inspect "$1" 2>&1); then
        echo "Refusing to overwrite $1" >&2
        exit 1
    fi
    [[ "$result" == *"$1: not found"* || "$result" == *"MANIFEST_UNKNOWN"* ]] || {
        echo "$result" >&2
        exit 1
    }
}

cp -R deploy/helm/alertforge "$work/chart"
cd "$dist"
sha256sum --strict -c checksums.txt
docker load -i "alertforge_${version}_image_linux_amd64.tar.gz"
image_id=$(docker image inspect -f '{{.Id}}' "alertforge:$version")
docker tag "$image_id" "$image:$version"
echo "$GH_TOKEN" | docker login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
export GH_REPO="$GITHUB_REPOSITORY"
verify_tag
releases=$(gh api --paginate "repos/$GH_REPO/releases" --jq '.[].tag_name')
if grep -Fxq "$tag" <<< "$releases"; then
    echo "Release already exists: $tag" >&2
    exit 1
fi
require_unused "$image:$version"
require_unused "$charts/alertforge:$version"

docker push "$image:$version" | tee "$work/image.log"
digest=$(awk '$2 == "digest:" {print $3}' "$work/image.log")
[[ "$digest" =~ ^sha256:[a-f0-9]{64}$ ]]
docker pull "$image@$digest"
[[ "$(docker image inspect -f '{{.Id}}' "$image@$digest")" == "$image_id" ]]

sed -i -e "s|^  repository: alertforge$|  repository: $image|" \
       -e "s|^  tag: \"\"$|  tag: \"$version@$digest\"|" \
       -e 's/^  pullPolicy: Never$/  pullPolicy: IfNotPresent/' "$work/chart/values.yaml"
helm package "$work/chart" --version "$version" --app-version "$version"
helm lint --strict "$chart"
helm template demo "$chart" > "$work/rendered.yaml"
grep -F "image: \"$image:$version@$digest\"" "$work/rendered.yaml"
grep -F 'imagePullPolicy: IfNotPresent' "$work/rendered.yaml"
helm push "$chart" "oci://$charts" 2>&1 | tee "$work/chart.log"
chart_digest=$(awk '$1 == "Digest:" {print $2}' "$work/chart.log")
[[ "$chart_digest" =~ ^sha256:[a-f0-9]{64}$ ]]
helm pull "oci://$charts/alertforge@$chart_digest" --destination "$work"
cmp "$chart" "$work"/*.tgz

printf "Commit: %s\n\nImage (linux/amd64): \`%s@%s\`\n\nHelm: \`oci://%s/alertforge@%s\`\n" \
    "$GITHUB_SHA" "$image" "$digest" "$charts" "$chart_digest" | tee digests.txt >> "$GITHUB_STEP_SUMMARY"
sha256sum "$chart" digests.txt >> checksums.txt
verify_tag
flags=()
if [[ "$version" == *-rc.* ]]; then
    flags+=(--prerelease --latest=false)
fi
gh release create "$tag" --verify-tag --title "AlertForge $tag" --notes-file digests.txt \
    "${flags[@]}" alertforge_*.tar.gz "$chart" checksums.txt digests.txt
