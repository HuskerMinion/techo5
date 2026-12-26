#!/usr/bin/env bash
# build-exec.sh OUT - build vendorwake-exec (echod/cmd/vendorwake-exec), static armv7, for size.
# Used by build.sh here (the Dots) and tools/linux/deploy-rootfs.sh (the Shows). GO names the go command.
#
# The go build flags are in exec-flags.txt, one a line; techo5-dot's tools/release-dot.ps1 reads them there
# too. -l turns inlining off, which saves about 0.5 MB. The packages that unpack Fire OS files keep it:
# without it brotli, xz and zstd took two to four times as long. The last matching -gcflags wins.
set -euo pipefail
OUT=${1:?usage: build-exec.sh OUT}
case $OUT in /*) ;; *) OUT=$PWD/$OUT ;; esac
cd "$(dirname "$0")"
flags=() # no mapfile: macOS has bash 3.2
while IFS= read -r f; do [ -z "$f" ] || flags+=("$f"); done < <(tr -d '\r' < exec-flags.txt)
[ "${#flags[@]}" -gt 1 ] || { echo "no flags in tools/vendorwake/exec-flags.txt" >&2; exit 1; }
cd ../../echod
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 "${GO:-go}" build -trimpath -ldflags "-s -w" "${flags[@]}" -o "$OUT" ./cmd/vendorwake-exec
