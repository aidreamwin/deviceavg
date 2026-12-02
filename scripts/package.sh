#!/usr/bin/env bash
set -euo pipefail

if (($# != 3)); then
  printf 'Usage: %s OWNER/REPO vX.Y.Z SIGNING_KEY_PEM\n' "$0" >&2
  exit 2
fi
repo=$1
tag=$2
key=$3
[[ "$repo" =~ ^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$ && "$repo" != ./* && "$repo" != ../* && "$repo" != */. && "$repo" != */.. ]]
[[ "$tag" =~ ^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$ ]]
[[ -f "$key" ]]
cd "$(dirname "$0")/.."

mkdir -p dist
assets=()
for arch in amd64 arm64; do
  package=()
  for component in hub runner updater; do
    asset=deviceavg-$component-linux-$arch
    CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -buildvcs=false \
      -ldflags "-s -w -X deviceavg/internal/model.Version=$tag" \
      -o "dist/$asset" "./cmd/deviceavg-$component"
    package+=("$asset")
  done
  archive=deviceavg-linux-$arch.tar.gz
  tar -czf "dist/$archive" -C dist "${package[@]}"
  assets+=("${package[@]}" "$archive")
done

{
  printf 'repository %s\ntag %s\n' "$repo" "$tag"
  (cd dist; sha256sum "${assets[@]}")
} >dist/manifest.txt
openssl pkeyutl -sign -inkey "$key" -rawin -in dist/manifest.txt -out dist/manifest.sig
install -m 0644 scripts/install.sh dist/install.sh
