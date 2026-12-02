#!/usr/bin/env bash
set -euo pipefail

if (($# < 2 || $# > 3)); then
  printf 'Usage: %s OWNER/REPO VERSION [SIGNING_KEY_PEM]\n' "$0" >&2
  exit 2
fi
repo=$1
version=$2
key=${3:-}
[[ "$repo" =~ ^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$ && "$repo" != ./* && "$repo" != ../* && "$repo" != */. && "$repo" != */.. ]]
tag=$version
suffix=
if [[ "$version" =~ ^main-[1-9][0-9]{0,8}\.[1-9][0-9]{0,5}-[0-9a-f]{12}$ ]]; then
  tag=latest
  suffix=-$version
else
  [[ "$version" =~ ^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$ ]] || {
    printf 'Invalid release version: %s\n' "$version" >&2
    exit 2
  }
fi
[[ -z "$key" || -f "$key" ]]
cd "$(dirname "$0")/.."

mkdir -p dist
stage=$(mktemp -d dist/.build.XXXXXX)
trap 'rm -f -- "$stage"/deviceavg-*; rmdir -- "$stage"' EXIT
assets=()
for platform in linux windows; do
  for arch in amd64 arm64; do
    package=()
    extension=
    if [[ "$platform" == windows ]]; then extension=.exe; fi
    for component in hub runner updater; do
      asset=deviceavg-$component-$platform-$arch$extension
      CGO_ENABLED=0 GOOS=$platform GOARCH=$arch go build -trimpath -buildvcs=false \
        -ldflags "-s -w -X deviceavg/internal/model.Version=$version -X deviceavg/internal/release.Repository=$repo" \
        -o "$stage/$asset" "./cmd/deviceavg-$component"
      package+=("$asset")
    done
    archive=deviceavg-$platform-$arch$suffix
    if [[ "$platform" == linux ]]; then
      archive+=.tar.gz
      tar -czf "$stage/$archive" -C "$stage" "${package[@]}"
    else
      archive+=.zip
      (cd "$stage"; python -m zipfile -c "$archive" "${package[@]}")
    fi
    for binary in "${package[@]}"; do
      asset=${binary%"$extension"}$suffix$extension
      mv -- "$stage/$binary" "dist/$asset"
      assets+=("$asset")
    done
    mv -- "$stage/$archive" "dist/$archive"
    assets+=("$archive")
  done
done

public_key=
rm -f -- dist/release-public.pem "dist/manifest$suffix.sig"
if [[ -n "$key" ]]; then
  openssl pkey -in "$key" -pubout -out dist/release-public.pem
  public_key=$(openssl base64 -A -in dist/release-public.pem)
  assets+=(release-public.pem)
fi
read -r updater_amd64 _ < <(sha256sum "dist/deviceavg-updater-windows-amd64$suffix.exe")
read -r updater_arm64 _ < <(sha256sum "dist/deviceavg-updater-windows-arm64$suffix.exe")
render_installer() {
  sed -e "s|@DEVICEAVG_REPOSITORY@|$repo|g" \
    -e "s|@DEVICEAVG_TAG@|$tag|g" \
    -e "s|@DEVICEAVG_VERSION@|$version|g" \
    -e "s|@DEVICEAVG_PUBLIC_KEY@|$public_key|g" \
    -e "s|@DEVICEAVG_UPDATER_AMD64@|$updater_amd64|g" \
    -e "s|@DEVICEAVG_UPDATER_ARM64@|$updater_arm64|g" "scripts/$1" >"dist/$1"
}
render_installer install.sh
render_installer install.ps1

{
  printf 'repository %s\ntag %s\n' "$repo" "$tag"
  if [[ "$tag" == latest ]]; then printf 'version %s\n' "$version"; fi
  (cd dist; sha256sum "${assets[@]}" install.sh install.ps1)
} >dist/manifest.txt
if [[ -n "$suffix" ]]; then cp -- dist/manifest.txt "dist/manifest$suffix.txt"; fi
if [[ -n "$key" ]]; then
  openssl pkeyutl -sign -inkey "$key" -rawin -in dist/manifest.txt -out "dist/manifest$suffix.sig"
fi
