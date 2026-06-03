#!/usr/bin/env bash
set -euo pipefail
ROOT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
mkdir -p "$ROOT_DIR/dist"
GOOS="${GOOS:-linux}"
GOARCH="${GOARCH:-amd64}"
CGO_ENABLED="${CGO_ENABLED:-0}"
export GOOS GOARCH CGO_ENABLED
GOTOOLCHAIN="${GOTOOLCHAIN:-go1.25.11}" go build -buildvcs=false -o "$ROOT_DIR/dist/marketplace-$GOOS-$GOARCH" "$ROOT_DIR/cmd/marketplace"
