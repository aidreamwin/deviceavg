#!/usr/bin/env bash
set -euo pipefail

version=$1
export GH_REPO="$GITHUB_REPOSITORY"
tag=$version
if [[ "$version" == main-* ]]; then tag=latest; fi
[[ $(sed -n '2p' dist/manifest.txt) == "tag $tag" ]]

notes=$(mktemp "$RUNNER_TEMP/deviceavg-notes.XXXXXX")
trap 'rm -f -- "$notes"' EXIT
project="$GITHUB_SERVER_URL/$GITHUB_REPOSITORY"
{
  if [[ "$tag" == latest ]]; then
    printf '跟随 `main` 更新的预发行版 `%s`。\n\n' "$version"
  fi
  printf '[提交](%s/commit/%s) · [构建](%s/actions/runs/%s)\n\n' "$project" "$GITHUB_SHA" "$project" "$GITHUB_RUN_ID"
  printf '## 快速安装\n\n'
  awk '/^### 安装 Hub$/ { include = 1 } /^## 版本更新$/ { include = 0 } include' README.md |
    sed "s|https://github.com/aidreamwin/deviceavg/releases/download/latest/|$project/releases/download/$tag/|g"
} > "$notes"

if [[ "$tag" != latest ]]; then
  if draft=$(gh release view "$tag" --json isDraft --jq .isDraft 2>/dev/null); then
    if [[ "$draft" != true ]]; then
      printf 'Version %s is already published.\n' "$tag"
      exit 0
    fi
  else
    gh release create "$tag" --verify-tag --draft --generate-notes --notes-file "$notes"
  fi
  mapfile -t assets < <(awk 'length($1) == 64 { print "dist/" $2 }' dist/manifest.txt)
  if [[ -f dist/manifest.sig ]]; then assets+=(dist/manifest.sig); fi
  gh release upload "$tag" --clobber "${assets[@]}" dist/manifest.txt
  gh release edit "$tag" --draft=false --latest
  exit 0
fi

repo_api() { gh api "repos/$GITHUB_REPOSITORY/$1" "${@:2}"; }

ensure_current_main() {
  local head
  head=$(repo_api git/ref/heads/main --jq .object.sha)
  if [[ "$head" != "$GITHUB_SHA" ]]; then
    printf 'Skipping %s because main has advanced to %s.\n' "$GITHUB_SHA" "$head"
    exit 0
  fi
}

ensure_current_main
title="Latest main build (${GITHUB_SHA:0:12})"
previous_assets=
if prerelease=$(gh release view latest --json isPrerelease --jq .isPrerelease 2>/dev/null); then
  [[ "$prerelease" == true ]] || { printf 'The latest release must be a prerelease.\n' >&2; exit 1; }
  previous_assets=$(gh release view latest --json assets --jq '.assets[].name')
else
  gh release create latest --draft --prerelease --latest=false --target "$GITHUB_SHA" --title "$title" --notes-file "$notes"
fi

# A downloaded installer can still fetch its version while the aliases change.
mapfile -t payloads < <(awk '$2 ~ /^deviceavg-/ { print "dist/" $2 }' dist/manifest.txt)
payloads+=("dist/manifest-$version.txt")
if [[ -f "dist/manifest-$version.sig" ]]; then payloads+=("dist/manifest-$version.sig"); fi
gh release upload latest --clobber "${payloads[@]}"
ensure_current_main

if [[ -f dist/release-public.pem ]]; then
  gh release upload latest --clobber dist/release-public.pem
elif [[ $'\n'"$previous_assets"$'\n' == *$'\nrelease-public.pem\n'* ]]; then
  gh release delete-asset latest release-public.pem --yes
fi
gh release upload latest --clobber dist/install.sh dist/install.ps1 dist/manifest.txt

# Editing a release target alone does not move an existing tag.
tag_sha=$(repo_api git/matching-refs/tags/latest --jq '.[] | select(.ref == "refs/tags/latest") | .object.sha')
if [[ -z "$tag_sha" ]]; then
  repo_api git/refs -X POST -f ref=refs/tags/latest -f "sha=$GITHUB_SHA" --silent
elif [[ "$tag_sha" != "$GITHUB_SHA" ]]; then
  repo_api git/refs/tags/latest -X PATCH -f "sha=$GITHUB_SHA" -F force=true --silent
fi
gh release edit latest --draft=false --prerelease --latest=false --target "$GITHUB_SHA" --title "$title" --notes-file "$notes"

# Keep payloads for the current and previous main build.
main_version='main-[1-9][0-9]{0,8}\.[1-9][0-9]{0,5}-[0-9a-f]{12}'
previous=$(sed -nE "s/^manifest-($main_version)\.txt$/\1/p" <<< "$previous_assets" |
  awk -v version="$version" '$0 != version' | sort -V | tail -n 1)
while IFS= read -r asset; do
  if [[ "$asset" == deviceavg-* || "$asset" == manifest-main-* ]] &&
    [[ "$asset" =~ -($main_version)(\.exe|\.tar\.gz|\.zip|\.txt|\.sig)?$ ]]; then
    build=${BASH_REMATCH[1]}
    if [[ "$build" != "$version" && "$build" != "$previous" ]]; then
      gh release delete-asset latest "$asset" --yes
    fi
  fi
done <<< "$previous_assets"
