#!/bin/bash
# build-tools.sh — the static armv7 tools the amber store's /init uses, into inputs/amber/ (mkstore.sh
# takes them from there): fblogo with the boot logo (mklogo.py) and abmark. Built with zig in an
# alpine:3.21 container, so the host needs only Docker.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../../.." && pwd)
OUT=${1:-$REPO/inputs/amber}
CACHE=${CACHE:-$HOME/.cache/techo5-amber-tools}
mkdir -p "$OUT" "$CACHE"
# The host's own platform: a local alpine:3.21 pulled for another (armv7, for a rootfs) would be taken.
PLATFORM=linux/$(uname -m | sed 's/^x86_64$/amd64/; s/^aarch64$/arm64/')
docker run --rm -i --platform "$PLATFORM" -v "$REPO/tools/linux/amber:/amber:ro" -v "$REPO/logo:/logo:ro" -v "$OUT:/out" -v "$CACHE:/cache" \
	-e HOST_UID="$(id -u)" -e HOST_GID="$(id -g)" alpine:3.21 sh -eu <<'IN'
apk add -q --no-cache zig python3 py3-pillow
export ZIG_GLOBAL_CACHE_DIR=/cache/zig ZIG_LOCAL_CACHE_DIR=/cache/zig-local
CC="zig cc -target arm-linux-musleabihf -mcpu=cortex_a53 -static -Os -s"
$CC -o /out/fblogo /amber/fblogo.c
$CC -o /out/abmark /amber/abmark.c
python3 /amber/mklogo.py /logo/TECHO5_logo.png /out/logo.bin
chown "$HOST_UID:$HOST_GID" /out/* /cache -R
IN
ls -la "$OUT"
