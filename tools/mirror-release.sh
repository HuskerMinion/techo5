#!/usr/bin/env bash
# mirror-release.sh: copy a TECHO5 release's files into a folder, to serve on your own network so a
# device kept off the internet can update from it (setup page, Updates, "Update from").
#
# Usage: tools/mirror-release.sh <tag> <dir> [repo]
#   tag   the release's tag, e.g. v1.6.73, or "latest" for the newest normal release
#   dir   the folder to download into (made if missing)
#   repo  owner/name on GitHub (default HuskerMinion/techo5)
#
# Uses `gh release download` when gh is installed and logged in, otherwise uses curl against the releases
# API. Files are downloaded into a temporary folder inside <dir> and moved into place only if the downloads
# succeed. When the release has a SHA256SUMS file, every file listed in it is checked, and the script fails
# if one differs. A file the release's manifest names in another repository's release (the ThinkSmart View's,
# in techo5-lenovo) is downloaded too, and checked against the manifest: a device looks for every file in the
# one folder. The device checks the release signature itself either way; this only catches a bad download
# early.
set -euo pipefail
check() { if command -v sha256sum >/dev/null 2>&1; then sha256sum -c "$@"; else shasum -a 256 -c "$@"; fi; }

if [ $# -lt 2 ] || [ $# -gt 3 ]; then
  sed -n 2,16p "$0" | sed 's/^# \{0,1\}//' >&2
  exit 2
fi
tag=$1
dir=$2
repo=${3:-HuskerMinion/techo5}

if [ "$tag" = latest ]; then
  if command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1; then
    tag=$(gh release view --repo "$repo" --json tagName --jq .tagName)
  else
    command -v curl >/dev/null 2>&1 || { echo "mirror-release: need logged-in gh or curl" >&2; exit 1; }
    url=$(curl -fsSL -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest")
    case $url in
      */releases/tag/*) tag=${url##*/releases/tag/} ;;
      *) echo "mirror-release: no latest release found for $repo" >&2; exit 1 ;;
    esac
  fi
fi

mkdir -p "$dir"
stage=$(mktemp -d "$dir/.partial.XXXXXX")
trap 'rm -rf "$stage"' EXIT


if command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1; then
  gh release download "$tag" --repo "$repo" --dir "$stage" --clobber
else
  command -v curl >/dev/null 2>&1 || { echo "mirror-release: need logged-in gh or curl" >&2; exit 1; }
  api="https://api.github.com/repos/$repo/releases/tags/$tag"
  urls=$(curl -fsSL "$api" | { grep -o '"browser_download_url": *"[^"]*"' || true; } | sed 's/.*"\(https[^"]*\)"$/\1/')
  [ -n "$urls" ] || { echo "mirror-release: no files found for $repo $tag" >&2; exit 1; }
  while IFS= read -r url; do
    echo "downloading ${url##*/}"
    curl -g -fSL --retry 3 -o "$stage/${url##*/}" "$url"
  done <<<"$urls"
fi

if [ -f "$stage/SHA256SUMS" ]; then
  (cd "$stage" && check SHA256SUMS)
else
  echo "mirror-release: this release has no SHA256SUMS; nothing to check the files against" >&2
fi

if [ -f "$stage/manifest.json" ]; then
  # Each file is an object with "url" and then "sha256", as echod/cmd/mkmanifest writes it, one to a line. Both are
  # empty at the top of a list without a build of the default kind (the Dots', the Spot's).
  sed -nE 's/^ *"(url|sha256)": "([^"]*)",?$/\2/p' "$stage/manifest.json" | paste -d ' ' - - |
    { grep '^https://' || true; } | { grep -v "^https://github.com/$repo/releases/download/$tag/" || true; } |
    while read -r url sum; do
      name=${url##*/}
      case $name in ""|.*|*[!A-Za-z0-9._+-]*) echo "mirror-release: not a file name: $name" >&2; exit 1;; esac
      # Already served and correct: no need to fetch it again.
      if printf '%s  %s\n' "$sum" "$dir/$name" | check >/dev/null 2>&1; then continue; fi
      echo "downloading $name from ${url%/*}"
      curl -g -fSL --retry 3 -o "$stage/$name" "$url"
      printf '%s  %s\n' "$sum" "$stage/$name" | check
    done
fi
rm -f "$dir/SHA256SUMS"   # don't leave an older release's list behind
mv -f "$stage"/* "$dir"/
echo "mirror-release: $tag is in $dir"