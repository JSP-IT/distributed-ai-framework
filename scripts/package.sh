#!/usr/bin/env bash
# Builds the archives of a release for every target: scripts/package.sh <folder>. Needs Go 1.27, Node.js 26, tar and zip.
# The same sources and tools give the same archives.
set -euo pipefail
cd "$(dirname "$0")/.."
out="$(realpath -m "${1:?give the folder for the archives}")"
version="$(cat VERSION)"
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
mkdir -p "$out"

(cd dashboard && npm ci --no-audit --no-fund && npm run build && node scripts/check-licenses.mjs --texts "$stage/console.txt")
go run ./scripts/licenses -o "$stage/THIRD-PARTY-LICENSES.txt" "$stage/console.txt"

date="$(git log -1 --format=%ct)"
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  system="${target%/*}" arch="${target#*/}"
  name="distributed-ai-framework_${version}_${system}_${arch}"
  dir="$stage/$name"
  mkdir -p "$dir"
  CGO_ENABLED=0 GOOS="$system" GOARCH="$arch" go build -trimpath -buildvcs=false \
    -ldflags "-s -w -buildid= -X github.com/JSP-IT/distributed-ai-framework/internal/version.Version=$version" \
    -o "$dir/" ./controller/cmd/daf-controller ./agent/cmd/daf-agent ./client/cmd/dafctl
  cp LICENSE NOTICE README.md CHANGELOG.md SECURITY.md "$stage/THIRD-PARTY-LICENSES.txt" "$dir/"
  cp -r docs examples "$dir/"
  rm -rf "$dir/docs/screenshots"
  case "$system" in
    linux) cp -r deployment/systemd deployment/raspberry-pi "$dir/" ;;
    darwin) cp -r deployment/launchd "$dir/" ;;
    windows) cp deployment/windows/*.ps1 "$dir/" ;;
  esac
  find "$dir" -exec touch -d "@$date" {} +
  if [ "$system" = windows ]; then
    (cd "$stage" && find "$name" -type f | LC_ALL=C sort | TZ=UTC zip -X -q "$out/$name.zip" -@)
  else
    tar -C "$stage" --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$date" -cf - "$name" | gzip -n > "$out/$name.tar.gz"
  fi
  echo "$name"
done
(cd "$out" && sha256sum distributed-ai-framework_* > SHA256SUMS && cat SHA256SUMS)
