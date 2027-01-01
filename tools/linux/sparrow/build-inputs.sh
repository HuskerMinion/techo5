#!/bin/bash
# build-inputs.sh — the three small static armv7 programs the Smart Clock's store needs beyond athena's
# inputs, built from source into inputs/sparrow/ (mkstore.sh -i):
#
#   tinymix, tinyplay   tinyalsa 1.1.1 (tag 1.1.1, commit below): newer tinyalsa fails with EBADFD on
#                       Lenovo's 4.4 kernel
#   i2cseq              i2cseq.c here: plays the amplifier and microphone tables over I2C
#
#   build-inputs.sh [-i <inputs>] [-w <workdir>]
#
# They are built inside Alpine's armv7 base (the one mkstore.sh uses, with gcc from apk), under
# qemu-user and a user namespace, linked statically against musl: what mkstore.sh already needs
# (qemu-user-static + binfmt for arm, Alpine's static apk, uidmap), no cross compiler. Network for apk
# and for tinyalsa's source (github.com).
set -euo pipefail
umask 022

HERE=$(cd "$(dirname "$0")" && pwd)
INPUTS=$(cd "$HERE/../../.." && pwd)/inputs
WORK=$HOME/techo5-sparrow-inputs
APK=${APK:-$HOME/apk/apk.static}
TINYALSA_URL=https://github.com/tinyalsa/tinyalsa
TINYALSA_COMMIT=df11091086b56e5fb71887f2fa320e1d2ffeff58  # tag 1.1.1
INNER=
while [ $# -gt 0 ]; do
	case "$1" in
	-i) INPUTS=$2; shift 2;;
	-w) WORK=$2; shift 2;;
	--inner) INNER=1; shift;;
	*) echo "build-inputs: unknown argument $1" >&2; exit 1;;
	esac
done
say() { echo "build-inputs: $*"; }
mini=$(ls "$INPUTS"/alpine-minirootfs-*-armv7.tar.gz 2>/dev/null | head -1) || true
[ -n "$mini" ] || { echo "build-inputs: no alpine-minirootfs-*-armv7.tar.gz in $INPUTS (as mkstore.sh)" >&2; exit 1; }

if [ -z "$INNER" ]; then
	[ -e /proc/sys/fs/binfmt_misc/qemu-arm ] || { echo "build-inputs: no qemu-arm binfmt" >&2; exit 1; }
	[ -x "$APK" ] || { echo "build-inputs: no $APK" >&2; exit 1; }
	command -v git >/dev/null || { echo "build-inputs: needs git" >&2; exit 1; }
	rm -rf "$WORK"
	mkdir -p "$WORK/src"
	say "tinyalsa $TINYALSA_COMMIT"
	git -c advice.detachedHead=false clone -q "$TINYALSA_URL" "$WORK/src/tinyalsa"
	git -C "$WORK/src/tinyalsa" checkout -q "$TINYALSA_COMMIT"
	cp "$HERE/i2cseq.c" "$WORK/src/"
	map=--map-auto; command -v newuidmap >/dev/null || map=
	exec unshare -Ur $map bash "$0" --inner -i "$INPUTS" -w "$WORK"
fi

R=$WORK/root
mkdir -p "$R"
tar -xzf "$mini" -C "$R"
cp /etc/resolv.conf "$R/etc/resolv.conf"
say "apk add build-base linux-headers"
"$APK" --root "$R" --arch armv7 --no-cache add build-base linux-headers >/dev/null
mv "$WORK/src" "$R/src"
chroot "$R" /bin/sh -euc '
	cd /src/tinyalsa
	# musl has ssize_t in sys/types.h, which tinyalsa 1.1.1 does not include itself (glibc pulls it in).
	cc="gcc -static -no-pie -O2 -Wall -include sys/types.h -Iinclude"
	$cc -o /src/tinyplay utils/tinyplay.c src/pcm.c src/limits.c
	$cc -o /src/tinymix utils/tinymix.c src/mixer.c
	gcc -static -no-pie -O2 -Wall -o /src/i2cseq /src/i2cseq.c
	strip /src/tinyplay /src/tinymix /src/i2cseq
'
mkdir -p "$INPUTS/sparrow"
for f in tinymix tinyplay i2cseq; do
	install -m 755 "$R/src/$f" "$INPUTS/sparrow/$f"
done
say "done: $(cd "$INPUTS/sparrow" && sha256sum tinymix tinyplay i2cseq | tr '\n' ' ')"
