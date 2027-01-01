#!/bin/bash
# SPDX-License-Identifier: MIT
#
# rebuild-from-source.sh: prove that the published GPL source tarball alone
# (without kernel.org tarball, patches/, dts/, or mt8163*.config) rebuilds to
# byte-identical kernel, DTB(s), and release boot-$BOARD.img artifacts.
#
# Usage:
#   [BOARD=rook|cronos|crown|checkers] [LLVM=0|1] tools/linux/mt8163/kernel/rebuild-from-source.sh \
#       [--work DIR] [--timestamp TS] linux-6.18.56-techo5-mt8163-source.tar.xz OUT_DIR
set -euo pipefail
umask 022

BOARD=${BOARD:-rook}
case "$BOARD" in
rook|cronos|crown|checkers) ;;
*)
	echo "invalid BOARD=${BOARD} (expected rook, cronos, crown, or checkers)" >&2
	exit 2
	;;
esac

case "${LLVM:-}" in
""|0|1) ;;
*)
	echo "invalid LLVM=${LLVM} (expected empty, 0, or 1)" >&2
	exit 2
	;;
esac

CRONOS_DTBS=(
	mt8163-amazon-cronos-proto.dtb
	mt8163-amazon-cronos-hvt.dtb
	mt8163-amazon-cronos-evt.dtb
	mt8163-amazon-cronos-dvt.dtb
	mt8163-amazon-cronos-v3.1.dtb
	mt8163-amazon-cronos-v3.2.dtb
	mt8163-amazon-cronos-v3.3.dtb
	mt8163-amazon-cronos.dtb
	mt8163-amazon-cronos-v4.1.dtb
	mt8163-amazon-cronos-v4.2.dtb
	mt8163-amazon-cronos-v4.3.dtb
)

CROWN_DTBS=(
	mt8163-amazon-crown-proto.dtb
	mt8163-amazon-crown-evt.dtb
	mt8163-amazon-crown-evt-1.1.dtb
	mt8163-amazon-crown-dvt.dtb
	mt8163-amazon-crown.dtb
)

CHECKERS_DTBS=(
	mt8163-amazon-checkers-proto.dtb
	mt8163-amazon-checkers-hvt.dtb
	mt8163-amazon-checkers-evt.dtb
	mt8163-amazon-checkers-dvt.dtb
	mt8163-amazon-checkers.dtb
)

HERE=$(cd "$(dirname "$0")" && pwd)
RWORK_PARENT=""
STAMP=""

while [ $# -gt 0 ]; do
	case "$1" in
	--work) RWORK_PARENT=$2; shift 2 ;;
	--timestamp) STAMP=$2; shift 2 ;;
	--) shift; break ;;
	-*) echo "unknown flag: $1" >&2; exit 2 ;;
	*) break ;;
	esac
done

if [ $# -ne 2 ]; then
	echo "usage: rebuild-from-source.sh [--work DIR] [--timestamp TS] source.tar.xz OUT_DIR" >&2
	exit 2
fi

SRCTAR=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
ORIG_OUT=$(cd "$2" && pwd)
JOBS=${JOBS:-$(nproc)}

if [ -z "$RWORK_PARENT" ]; then
	RWORK=$(mktemp -d "${TMPDIR:-/tmp}/techo5-mt8163-src-rebuild.XXXXXX")
else
	mkdir -p "$RWORK_PARENT"
	RWORK_PARENT=$(cd "$RWORK_PARENT" && pwd)
	RWORK=$(mktemp -d "$RWORK_PARENT/run.XXXXXX")
fi

cleanup() {
	if [ "${KEEP_REBUILD_WORK:-0}" = 0 ] && [ -n "${RWORK:-}" ]; then
		rm -rf "$RWORK"
	fi
}
trap cleanup EXIT

export LC_ALL=C TZ=UTC PYTHONDONTWRITEBYTECODE=1

# Unpack ONLY the generated GPL source tarball in an isolated directory path.
UNPACK=$RWORK/from-tarball-alone
ROUT=$RWORK/out
mkdir -p "$UNPACK" "$ROUT"
tar -C "$UNPACK" -xJf "$SRCTAR"
RTREE=$(find "$UNPACK" -mindepth 1 -maxdepth 1 -type d | head -n 1)
[ -n "$RTREE" ] && [ -f "$RTREE/techo5-mt8163.config" ] || {
	echo "FAIL: unpacked source tarball missing techo5-mt8163.config" >&2
	exit 1
}

if [ -z "$STAMP" ]; then
	EPOCH=$(stat -c %Y "$RTREE/techo5-mt8163.config")
	STAMP=$(date -u -d "@$EPOCH" "+%Y-%m-%d %H:%M:%S UTC")
else
	EPOCH=$(date -u -d "${STAMP% UTC}" +%s)
fi

export ARCH=arm64 CROSS_COMPILE=${CROSS_COMPILE:-aarch64-linux-gnu-}
USE_LLVM=0
if [ "${LLVM:-}" = 1 ]; then
	USE_LLVM=1
elif [ -z "${LLVM:-}" ] && grep -q '^CONFIG_CC_IS_CLANG=y$' "$RTREE/techo5-mt8163.config"; then
	USE_LLVM=1
fi
MAKE_ARGS=()
if [ "$USE_LLVM" = 1 ]; then
	export LLVM=1
	MAKE_ARGS+=(LLVM=1)
else
	unset LLVM || true
fi
export KBUILD_BUILD_USER=techo5 KBUILD_BUILD_HOST=mt8163-build
# The build id (the "#N" of uname -v) the main build recorded in the tarball; tarballs from before ids
# carry none and were built with 1.
KBID=1
if [ -f "$RTREE/techo5-kernel-build" ]; then
	KBID=$(head -n 1 "$RTREE/techo5-kernel-build" | tr -d ' \r\t')
	case "$KBID" in ''|*[!0-9]*) echo "FAIL: techo5-kernel-build is not a build id" >&2; exit 1 ;; esac
fi
export KBUILD_BUILD_TIMESTAMP="$STAMP" KBUILD_BUILD_VERSION="$KBID"
export SOURCE_DATE_EPOCH="$EPOCH"

cd "$RTREE"
cp techo5-mt8163.config .config
export KCFLAGS="-ffile-prefix-map=$RTREE=. -fdebug-prefix-map=$RTREE=. -fmacro-prefix-map=$RTREE=."
export KAFLAGS="-ffile-prefix-map=$RTREE=. -fdebug-prefix-map=$RTREE=. -fmacro-prefix-map=$RTREE=."
make -s "${MAKE_ARGS[@]}" olddefconfig
cmp -s .config techo5-mt8163.config || {
	echo "FAIL: make olddefconfig altered techo5-mt8163.config" >&2
	diff -u techo5-mt8163.config .config >&2 || true
	exit 1
}

if [ "$BOARD" = rook ]; then
	DTB_NAME=mt8163-amazon-rook.dtb
	# LK selects by /version. The unsuffixed tree is retail HVT.
	rook_dtbs=(mediatek/mt8163-amazon-rook{,-evt,-dvt,-pvt,-proto}.dtb)
	nice -n 10 make -s "${MAKE_ARGS[@]}" -j"$JOBS" Image.gz "${rook_dtbs[@]}"
	cat "${rook_dtbs[@]/#/arch/arm64/boot/dts/}" > "$ROUT/$DTB_NAME"
else
	case "$BOARD" in
	cronos)   BOARD_DTBS=("${CRONOS_DTBS[@]}") ;;
	crown)    BOARD_DTBS=("${CROWN_DTBS[@]}") ;;
	checkers) BOARD_DTBS=("${CHECKERS_DTBS[@]}") ;;
	esac
	DTB_NAME=mt8163-amazon-$BOARD.dtb
	DTB_TARGETS=()
	for d in "${BOARD_DTBS[@]}"; do
		DTB_TARGETS+=("mediatek/$d")
	done
	nice -n 10 make -s "${MAKE_ARGS[@]}" -j"$JOBS" Image.gz modules "${DTB_TARGETS[@]}"
	: > "$ROUT/$DTB_NAME"
	for d in "${BOARD_DTBS[@]}"; do
		cat "arch/arm64/boot/dts/mediatek/$d" >> "$ROUT/$DTB_NAME"
	done
fi

BOOT_IMG=boot-$BOARD.img
cp arch/arm64/boot/Image "$ROUT/Image"
cp arch/arm64/boot/Image.gz "$ROUT/Image.gz"
cat "$ROUT/Image.gz" "$ROUT/$DTB_NAME" > "$ROUT/Image.gz-dtb"
cp .config "$ROUT/kernel.config"

# Pack the empty release ramdisk identically to build.sh to verify boot-$BOARD.img byte-for-byte.
# The cronos, checkers, crown and rook release ramdisk is the init, its library and busybox (not part of the kernel source
# tarball): the ramdisk of the original build is reused as it is, and the image check below still
# proves that the rebuilt kernel and DTBs produce the same boot image with it.
if [ "$BOARD" = cronos ] || [ "$BOARD" = checkers ] || [ "$BOARD" = crown ] || [ "$BOARD" = rook ]; then
	[ -f "$ORIG_OUT/ramdisk.cpio.gz" ] || { echo "no $ORIG_OUT/ramdisk.cpio.gz (the $BOARD release ramdisk)" >&2; exit 1; }
	cp "$ORIG_OUT/ramdisk.cpio.gz" "$ROUT/ramdisk.cpio.gz"
else
RRD=$RWORK/ramdisk
mkdir -p -m 0755 "$RRD"
chmod 0755 "$RRD"
touch -h -d "@$EPOCH" "$RRD"
(
	cd "$RRD"
	find . | LC_ALL=C sort | cpio --quiet -o -H newc --reproducible -R 0:0
) | gzip -n -9 > "$ROUT/ramdisk.cpio.gz"
fi
python3 "$HERE/pack.py" --board "$BOARD" "$ROUT/Image.gz" "$ROUT/$DTB_NAME" \
	"$ROUT/ramdisk.cpio.gz" "$ROUT/$BOOT_IMG" >/dev/null

bad=0
for f in kernel.config "$DTB_NAME" Image Image.gz Image.gz-dtb "$BOOT_IMG"; do
	h1=$(sha256sum "$ORIG_OUT/$f" | awk '{print $1}')
	h2=$(sha256sum "$ROUT/$f" | awk '{print $1}')
	if [ "$h1" != "$h2" ]; then
		echo "FAIL: source-tarball rebuild hash mismatch on $f: built=$h1 rebuilt=$h2" >&2
		bad=1
	fi
done
[ "$bad" = 0 ] || exit 1
echo "OK: source tarball $(basename "$SRCTAR") rebuilt byte-identically (Image, Image.gz, $DTB_NAME, $BOOT_IMG)"
