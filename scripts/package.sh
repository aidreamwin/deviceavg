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
for platform in linux windows; do
  for arch in amd64 arm64; do
    package=()
    extension=
    if [[ "$platform" == windows ]]; then extension=.exe; fi
    for component in hub runner updater; do
      asset=deviceavg-$component-$platform-$arch$extension
      CGO_ENABLED=0 GOOS=$platform GOARCH=$arch go build -trimpath -buildvcs=false \
        -ldflags "-s -w -X deviceavg/internal/model.Version=$tag -X deviceavg/internal/release.Repository=$repo" \
        -o "dist/$asset" "./cmd/deviceavg-$component"
      package+=("$asset")
    done
    archive=deviceavg-$platform-$arch
    if [[ "$platform" == linux ]]; then
      archive+=.tar.gz
      tar -czf "dist/$archive" -C dist "${package[@]}"
    else
      archive+=.zip
      (cd dist; python -m zipfile -c "$archive" "${package[@]}")
    fi
    assets+=("${package[@]}" "$archive")
  done
done

openssl pkey -in "$key" -pubout -out dist/release-public.pem
public_key=$(openssl base64 -A -in dist/release-public.pem)
read -r updater_amd64 _ < <(sha256sum dist/deviceavg-updater-windows-amd64.exe)
read -r updater_arm64 _ < <(sha256sum dist/deviceavg-updater-windows-arm64.exe)
render_installer() {
  sed -e "s|@DEVICEAVG_REPOSITORY@|$repo|g" \
    -e "s|@DEVICEAVG_TAG@|$tag|g" \
    -e "s|@DEVICEAVG_PUBLIC_KEY@|$public_key|g" \
    -e "s|@DEVICEAVG_UPDATER_AMD64@|$updater_amd64|g" \
    -e "s|@DEVICEAVG_UPDATER_ARM64@|$updater_arm64|g" "scripts/$1" >"dist/$1"
}
render_installer install.sh
render_installer install.ps1

{
  printf 'repository %s\ntag %s\n' "$repo" "$tag"
  (cd dist; sha256sum "${assets[@]}" install.sh install.ps1 release-public.pem)
} >dist/manifest.txt
openssl pkeyutl -sign -inkey "$key" -rawin -in dist/manifest.txt -out dist/manifest.sig
