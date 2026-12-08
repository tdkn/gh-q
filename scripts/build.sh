#!/usr/bin/env bash
# Replaces the default build of gh-extension-precompile, which also publishes
# Windows binaries. gh-q does not support Windows.
set -euo pipefail

platforms=(
  darwin-amd64
  darwin-arm64
  freebsd-386
  freebsd-amd64
  freebsd-arm64
  linux-386
  linux-amd64
  linux-arm
  linux-arm64
)

for platform in "${platforms[@]}"; do
  GOOS="${platform%-*}" GOARCH="${platform#*-}" CGO_ENABLED=0 \
    go build -trimpath -ldflags="-s -w" -o "dist/${platform}"
done
