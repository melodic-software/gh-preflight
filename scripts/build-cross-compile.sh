#!/usr/bin/env bash
set -euo pipefail

mkdir -p dist
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os="${target%/*}"
  arch="${target#*/}"
  ext=""
  if [[ "$os" == "windows" ]]; then
    ext=".exe"
  fi
  echo "Building ${os}/${arch}..."
  GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "dist/gh-preflight-${os}-${arch}${ext}" ./cmd/gh-preflight
done
