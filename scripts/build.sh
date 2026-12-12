#!/usr/bin/env bash
# Build release archives for every platform.
# Usage: scripts/build.sh VERSION [GUMROAD_PRODUCT_ID]
set -euo pipefail
version="${1:?version}"
product="${2:-}"
cd "$(dirname "$0")/.."
rm -rf dist && mkdir dist
ld="-s -w -X main.version=${version} -X github.com/perevozchiko/modelflip/internal/license.ProductID=${product}"
for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64; do
  os="${target%/*}"; arch="${target#*/}"
  name="modelflip_${version#v}_${os}_${arch}"
  mkdir -p "dist/$name"
  exe=modelflip; [ "$os" = windows ] && exe=modelflip.exe
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "$ld" -o "dist/$name/$exe" ./cmd/modelflip
  cp README.md LICENSE "dist/$name/"
  if [ "$os" = windows ]; then (cd dist && zip -qr "$name.zip" "$name"); else tar -C dist -czf "dist/$name.tar.gz" "$name"; fi
  rm -rf "dist/$name"
done
(cd dist && sha256sum * > checksums.txt)
ls -la dist
