#!/bin/sh
# build.sh — techo5-h264, the camera stream's H.264 encoder, in an Alpine container of the root
# filesystem's architecture, linked statically against Cisco's openh264 (its NEON code included), so the
# root filesystem needs no library for it. openh264 is built in the container, unmodified, from its
# release tarball, checked against the sha512 below.
#
#   tools/h264/build.sh [arm|arm64|amd64]
#
# arm (the default) is the armv7 userspace every image runs; arm64 is for a 64-bit root filesystem; amd64
# is for running the camstream tests against a real encoder on a PC (TECHO5_H264=bin/techo5-h264-amd64).
# Docker or Podman; on another machine than the target, the target's QEMU user emulation (binfmt) has to
# be installed. Output: bin/techo5-h264-<arch> (deploy-rootfs.sh stages it as mkrootfs.sh's
# bin/techo5-h264).
#
# A note on H.264's patents: Cisco pays the MPEG LA royalty only for the openh264 binaries it hands out
# itself. This one is built from source, as Alpine's and Debian's packages are.
set -eu
ROOT=$(CDPATH= cd -- "$(dirname "$0")/../.." && pwd)
ARCH=${1:-arm}
case "$ARCH" in
arm) PLATFORM=linux/arm/v7 IMAGE=docker.io/arm32v7/alpine:3.24 OHARCH=arm ASM=Yes;;
arm64) PLATFORM=linux/arm64 IMAGE=docker.io/arm64v8/alpine:3.24 OHARCH=arm64 ASM=Yes;;
amd64) PLATFORM=linux/amd64 IMAGE=docker.io/library/alpine:3.24 OHARCH=x86_64 ASM=No;;
*) echo "usage: $0 [arm|arm64|amd64]" >&2; exit 1;;
esac
RUN=docker
command -v docker >/dev/null 2>&1 || RUN=podman
VERSION=2.6.0
SHA512=26a03acde7153a6b40b99f00641772433a244c72a3cc4bca6d903cf3b770174d028369a2fb73b2f0774e1124db0e269758eed6d88975347a815e0366c820d247
mkdir -p "$ROOT/bin"
"$RUN" run --rm --platform "$PLATFORM" -e VERSION="$VERSION" -e SHA512="$SHA512" -e ARCH="$ARCH" \
	-e OHARCH="$OHARCH" -e ASM="$ASM" \
	-v "$ROOT/tools/h264:/src:ro,z" -v "$ROOT/bin:/out:z" "$IMAGE" sh -ec '
	apk add -q --no-cache build-base curl >/dev/null
	cd /tmp
	curl -fsSL -o "openh264-$VERSION.tar.gz" "https://github.com/cisco/openh264/archive/refs/tags/v$VERSION.tar.gz"
	echo "$SHA512  openh264-$VERSION.tar.gz" | sha512sum -c -
	tar -xzf "openh264-$VERSION.tar.gz"
	cd "openh264-$VERSION"
	make -j"$(nproc)" OS=linux ARCH="$OHARCH" USE_ASM="$ASM" BUILDTYPE=Release PREFIX=/opt/oh \
		libopenh264.a >/tmp/build.log 2>&1 || { tail -25 /tmp/build.log; exit 1; }
	make OS=linux ARCH="$OHARCH" USE_ASM="$ASM" PREFIX=/opt/oh install-headers >/dev/null
	# Without its NEON code the encoder takes about twice the time on the Show: refuse a build that lost it.
	if [ "$ASM" = Yes ]; then
		grep -q -e HAVE_NEON -e HAVE_NEON_AARCH64 /tmp/build.log || { echo "openh264 was built without its NEON code" >&2; exit 1; }
	fi
	g++ -O2 -Wall -Wextra -static -x c -std=c11 -I/opt/oh/include -c -o /tmp/techo5-h264.o /src/techo5-h264.c
	g++ -static -o /tmp/techo5-h264 /tmp/techo5-h264.o libopenh264.a -lpthread
	strip /tmp/techo5-h264
	cp /tmp/techo5-h264 "/out/techo5-h264-$ARCH"
	ls -l "/out/techo5-h264-$ARCH"'
