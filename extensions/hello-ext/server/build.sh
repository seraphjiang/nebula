#!/usr/bin/env bash
# Builds server/ext.wasm (git-ignored). Run from anywhere. Needs Go with wasip1 support (1.24+).
set -euo pipefail
cd "$(dirname "$0")"
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -trimpath -ldflags="-s -w" -o ext.wasm .
echo "built $(pwd)/ext.wasm"
