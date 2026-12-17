#!/usr/bin/env bash
# Builds the Go WebAssembly module and copies Go's JS support file next to it,
# then says how it built the module and how big it is, raw and gzipped. CI's
# worker-size workflow records those two lines.
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p build
export GOOS=js GOARCH=wasm
flags=(-trimpath -ldflags="-s -w")
source="$(go env GOROOT)/lib/wasm/wasm_exec.js"
tmp="$(mktemp build/.wasm_exec.js.XXXXXX)"
trap 'rm -f -- "$tmp"' EXIT
cat -- "$source" > "$tmp"
chmod 0644 "$tmp"
go build "${flags[@]}" -o build/app.wasm .
mv -f -- "$tmp" build/wasm_exec.js
raw=$(wc -c < build/app.wasm | tr -d ' ')
gz=$(gzip -9 -c build/app.wasm | wc -c | tr -d ' ')
echo "build/app.wasm: GOOS=$GOOS GOARCH=$GOARCH go build$(printf ' %q' "${flags[@]}") ($(go env GOVERSION))"
echo "build/app.wasm: $raw bytes ($gz bytes gzipped)"
