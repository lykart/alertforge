#!/usr/bin/env bash
set -euo pipefail

image=$1
version=$2
revision=$3
work=$4
arches=(amd64 arm64)
sources=()
for arch in "${arches[@]}"; do
    archive="alertforge_${version}_image_linux_${arch}.tar.gz"
    awk -v file="$archive" '$2 == file { print }' checksums.txt | sha256sum -c -
    docker load -i "$archive"
    ref="$image:$version-$arch"
    docker tag "alertforge:$version" "$ref"
    docker image inspect "$ref" | jq -e --arg arch "$arch" --arg rev "$revision" --arg version "$version" '
        .[0] | .Os == "linux" and .Architecture == $arch and .Config.User == "65532:65532"
        and .Config.Labels["org.opencontainers.image.revision"] == $rev
        and .Config.Labels["org.opencontainers.image.version"] == $version' >/dev/null
done

for arch in "${arches[@]}"; do
    ref="$image:$version-$arch"
    docker push "$ref" | tee "$work/$arch.log"
    digest=$(awk '$2 == "digest:" {print $3}' "$work/$arch.log")
    [[ "$digest" =~ ^sha256:[a-f0-9]{64}$ ]]
    docker pull --platform "linux/$arch" "$image@$digest"
    [[ "$(docker image inspect -f '{{.Id}}' "$ref")" == "$(docker image inspect -f '{{.Id}}' "$image@$digest")" ]]
    sources+=("$image@$digest")
done

docker buildx imagetools create --metadata-file "$work/index.json" -t "$image:$version" "${sources[@]}"
digest=$(jq -er '."containerimage.descriptor".digest' "$work/index.json")
[[ "$digest" =~ ^sha256:[a-f0-9]{64}$ ]]
docker buildx imagetools inspect --raw "$image@$digest" > "$work/manifest.json"
docker buildx imagetools inspect --raw "$image:$version" | cmp - "$work/manifest.json"
jq -e '.manifests | length == 2' "$work/manifest.json" >/dev/null
for i in "${!arches[@]}"; do
    arch=${arches[$i]}
    child=$(jq -er --arg arch "$arch" '.manifests[] |
        select(.platform.os == "linux" and .platform.architecture == $arch) | .digest' "$work/manifest.json")
    [[ "$image@$child" == "${sources[$i]}" ]]
    printf "linux/%s: \`%s@%s\`\n\n" "$arch" "$image" "$child" >> "$work/platforms.txt"
done
echo "$digest" > "$work/index.digest"
