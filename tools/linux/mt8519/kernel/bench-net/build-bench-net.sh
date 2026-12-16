#!/bin/bash
# SPDX-License-Identifier: MIT
#
# build-bench-net.sh: build static aarch64 dropbear (one multi-call binary with dropbearkey) and wpa_supplicant for the Echo Pop (churro) RAM-boot bench initramfs, inside an arm64 Alpine container.
# OFF-DEVICE ONLY. Called by build.sh; can be run alone.
#
# Usage: build-bench-net.sh OUTDIR [CACHEDIR]
#   OUTDIR gets dropbearmulti, wpa_supplicant (stripped, static, aarch64).
# Environment: JOBS (default 2: the container runs under qemu binfmt and is slow).
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
OUTDIR=$(mkdir -p "$1" && cd "$1" && pwd)
CACHE=${2:-$HOME/techo5-mt8519-kbuild/cache}
mkdir -p "$CACHE"
CACHE=$(cd "$CACHE" && pwd)
JOBS=${JOBS:-2}
# alpine:3.24 (multi-arch index), pinned by digest; --platform linux/arm64 selects the arm64 image.
ALPINE_IMAGE=alpine@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

DROPBEAR=dropbear-2026.95.tar.bz2
DROPBEAR_URL=https://matt.ucc.asn.au/dropbear/releases/$DROPBEAR
DROPBEAR_SHA256=931b8ed5e8f5493951af656bf0e52164e7cc49a073f8942fabb580472680ad36
WPA=wpa_supplicant-2.11.tar.gz
WPA_URL=https://w1.fi/releases/$WPA
WPA_SHA256=912ea06f74e30a8e36fbb68064d6cdff218d8d591db0fc5d75dee6c81ac7fc0a

fetch() { # name url sha256
	if [ ! -f "$CACHE/$1" ] || ! echo "$3  $CACHE/$1" | sha256sum -c --quiet - 2>/dev/null; then
		curl -fsSL -o "$CACHE/$1.part" "$2"
		mv "$CACHE/$1.part" "$CACHE/$1"
	fi
	echo "$3  $CACHE/$1" | sha256sum -c --quiet - || { echo "build-bench-net: SHA-256 mismatch for $1" >&2; exit 1; }
}
fetch "$DROPBEAR" "$DROPBEAR_URL" "$DROPBEAR_SHA256"
fetch "$WPA" "$WPA_URL" "$WPA_SHA256"

if [ -x "$OUTDIR/dropbearmulti" ] && [ -x "$OUTDIR/wpa_supplicant" ] &&
	[ -f "$OUTDIR/.stamp" ] &&
	[ "$(cat "$OUTDIR/.stamp")" = "$({ cat "$HERE/wpa.config" "$HERE/dropbear-localoptions.h" "$HERE/build-bench-net.sh"; echo "$DROPBEAR_SHA256$WPA_SHA256"; } | sha256sum | cut -c1-64)" ]; then
	echo "build-bench-net: up to date"
	exit 0
fi

W=$(mktemp -d "$CACHE/bench-net.XXXXXX")
trap 'rm -rf "$W"' EXIT
cp "$CACHE/$DROPBEAR" "$CACHE/$WPA" "$HERE/wpa.config" "$HERE/dropbear-localoptions.h" "$W/"
cat > "$W/inner.sh" <<'INNER'
set -eu
apk add --no-cache build-base linux-headers pkgconf libnl3-dev libnl3-static bzip2 tar >/dev/null
cd /w
export SOURCE_DATE_EPOCH=1765879200 LC_ALL=C
tar xjf dropbear-*.tar.bz2
tar xzf wpa_supplicant-*.tar.gz
# --- dropbear: static, no zlib, no PAM, bundled libtomcrypt/libtommath
cd /w/dropbear-*/
cp /w/dropbear-localoptions.h localoptions.h
CFLAGS="-Os -ffunction-sections -fdata-sections -fno-pie" LDFLAGS="-Wl,--gc-sections -no-pie" ./configure --enable-static --disable-zlib --disable-pam --disable-lastlog --disable-utmp \
	--disable-utmpx --disable-wtmp --disable-wtmpx --disable-pututline --disable-pututxline \
	--enable-bundled-libtom >/dev/null
# One multi-call binary (dropbear + dropbearkey share all the crypto): saves about 100 KB compressed.
make -j"$JOBS" PROGRAMS="dropbear dropbearkey" MULTI=1 STATIC=1 >/dev/null
strip dropbearmulti
cp dropbearmulti /out/
# --- wpa_supplicant: nl80211, internal TLS/crypto, static libnl
cd /w/wpa_supplicant-*/wpa_supplicant
cp /w/wpa.config .config
{
	echo "CFLAGS += -Os -ffunction-sections -fdata-sections -fno-pie -pipe $(pkg-config --cflags libnl-3.0 libnl-genl-3.0)"
	echo "LDFLAGS += -static -no-pie -Wl,--gc-sections"
	echo "LIBS += $(pkg-config --static --libs libnl-3.0 libnl-genl-3.0) -lm"
} >> .config
make -j"$JOBS" wpa_supplicant >/dev/null
strip wpa_supplicant
cp wpa_supplicant /out/
chown -R "$OWNER" /w /out
INNER
CNAME=churro-benchnet-$$
trap 'docker kill "$CNAME" >/dev/null 2>&1 || true; rm -rf "$W"' EXIT
docker run --rm --name "$CNAME" --platform linux/arm64 -e JOBS="$JOBS" -e OWNER="$(id -u):$(id -g)" -v "$W:/w" -v "$OUTDIR:/out" "$ALPINE_IMAGE" sh /w/inner.sh
chmod 0755 "$OUTDIR/dropbearmulti" "$OUTDIR/wpa_supplicant"
{ cat "$HERE/wpa.config" "$HERE/dropbear-localoptions.h" "$HERE/build-bench-net.sh"; echo "$DROPBEAR_SHA256$WPA_SHA256"; } | sha256sum | cut -c1-64 > "$OUTDIR/.stamp"
ls -l "$OUTDIR"
