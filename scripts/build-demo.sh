#!/usr/bin/env bash
set -euo pipefail
out=website/public/demo
cd backend
GOOS=js GOARCH=wasm go build -tags hashicorpmetrics -trimpath -ldflags='-s -w' -o "../$out/engine.wasm" ./cmd/demo
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" "../$out/"
cd ..
gzip -nc "$out/engine.wasm" > "$out/engine.bin"
rm "$out/engine.wasm"
cp website/demo/worker.js "$out/"
