#!/bin/sh
# build.sh — techo5-vdec, a static armv7 musl (hard-float) helper that runs a unit's own vendor decoder libraries.
#
#   tools/vdec/build.sh [--cross]
#
# Without --cross it builds in an arm32v7 Alpine container (native arm or a machine with binfmt emulation).
# --cross builds on an x86_64 machine with no emulation, as tools/gpu/build.sh --cross does: clang in an
# x86_64 Alpine container against Alpine's armv7 packages unpacked as a sysroot. Output: bin/techo5-vdec-arm and bin/vdec-client-arm (the on-unit test client).
set -eu
ROOT=$(CDPATH= cd -- "$(dirname "$0")/../.." && pwd)
CROSS=
for arg in "$@"; do
	case "$arg" in
	--cross) CROSS=1;;
	*) echo "usage: $0 [--cross]" >&2; exit 1;;
	esac
done
SRCS="main.c decode.c server.c elfload.c shim.c stream.c"
mkdir -p "$ROOT/bin"
if [ -n "$CROSS" ]; then
	docker run --rm --platform linux/amd64 -e SRCS="$SRCS" -v "$ROOT/tools/vdec:/src:ro" -v "$ROOT/bin:/out" docker.io/amd64/alpine:3.24 sh -ec '
		apk add -q --no-cache clang lld llvm >/dev/null
		apk add -q --no-cache --root /sysroot --arch armv7 --initdb --no-scripts --keys-dir /usr/share/apk/keys/armv7 \
			-X https://dl-cdn.alpinelinux.org/alpine/v3.24/main -X https://dl-cdn.alpinelinux.org/alpine/v3.24/community \
			musl-dev gcc linux-headers >/dev/null
		cd /src
		clang --target=armv7-alpine-linux-musleabihf --sysroot=/sysroot -fuse-ld=lld -static -march=armv7-a \
			-mfpu=neon -mfloat-abi=hard -mthumb -O2 -Wall -Wextra -Wno-unused-parameter -Wno-sign-compare \
			-o /tmp/techo5-vdec $SRCS
		clang --target=armv7-alpine-linux-musleabihf --sysroot=/sysroot -fuse-ld=lld -static -march=armv7-a \
			-mfpu=neon -mfloat-abi=hard -mthumb -O2 -Wall -Wextra -o /tmp/vdec-client vdec-client.c stream.c
		llvm-strip /tmp/techo5-vdec /tmp/vdec-client
		cp /tmp/techo5-vdec /out/techo5-vdec-arm
		cp /tmp/vdec-client /out/vdec-client-arm
		ls -l /out/techo5-vdec-arm /out/vdec-client-arm'
	exit 0
fi
docker run --rm --platform linux/arm/v7 -e SRCS="$SRCS" -v "$ROOT/tools/vdec:/src:ro" -v "$ROOT/bin:/out" arm32v7/alpine:3.24 sh -ec '
	apk add -q --no-cache build-base linux-headers >/dev/null
	cd /src
	gcc -static -O2 -Wall -Wextra -Wno-unused-parameter -Wno-sign-compare -o /tmp/techo5-vdec $SRCS
	gcc -static -O2 -Wall -Wextra -o /tmp/vdec-client vdec-client.c stream.c
	strip /tmp/techo5-vdec /tmp/vdec-client
	cp /tmp/techo5-vdec /out/techo5-vdec-arm
	cp /tmp/vdec-client /out/vdec-client-arm
	ls -l /out/techo5-vdec-arm /out/vdec-client-arm'
