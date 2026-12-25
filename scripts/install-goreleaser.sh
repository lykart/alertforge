#!/usr/bin/env bash
set -euo pipefail

dir=$(mktemp -d "$RUNNER_TEMP/goreleaser.XXXXXX")
cd "$dir"
file=goreleaser_Linux_x86_64.tar.gz
curl -fsSL --retry 3 "https://github.com/goreleaser/goreleaser/releases/download/v2.20.7/$file" -o "$file"
echo "64e922d54505a8ac65e01b8d494833092c28310c49f4601a41a9d5bc7cda8553  $file" | sha256sum -c -
tar xzf "$file" goreleaser
echo "$dir" >> "$GITHUB_PATH"
