#!/bin/bash
# SPDX-License-Identifier: MIT
# verify_source_rebuild.sh — unpack a generated GPL linux-<ver>-techo5-<board>-source.tar.xz
# archive into an isolated scratch directory, rebuild the kernel and DTBs from that archive
# alone with no access to the original build tree, and verify that kernel.config, the built
# kernel image (Image.gz or zImage), and every DTB match the release directory's SHA-256
# hashes byte-for-byte (docs/mainline-plan.md Rule 11 "Provable, not stated").
#
# Usage:
#   tools/linux/mainline/verify_source_rebuild.sh \
#     --source OUT/linux-6.18.56-techo5-athena-source.tar.xz \
#     --out-dir OUT \
#     --board-tag athena \
#     --arch arm64 \
#     --kimage arch/arm64/boot/Image.gz:Image.gz \
#     --dtb arch/arm64/boot/dts/mediatek/mt8183-amazon-athena.dtb:athena.dtb \
#     [--timestamp "2026-11-22 00:00:00 UTC"] \
#     [--build-host techo5] \
#     [--pack-cmd "..."]
set -euo pipefail

SRCTAR=
OUTDIR=
BOARD_TAG=
ARCH=arm64
CROSS_COMPILE=
CROSS_COMPILE_COMPAT=
LLVM=${LLVM:-}
KIMAGE_MAP=
DTB_MAPS=()
TIMESTAMP=${KBUILD_BUILD_TIMESTAMP:-"2026-12-10 00:00:00 UTC"}
BUILD_USER=${KBUILD_BUILD_USER:-techo5}
BUILD_HOST=${KBUILD_BUILD_HOST:-techo5}
BUILD_VERSION=${KBUILD_BUILD_VERSION:-1}
PREFIX_MODE=file
JOBS=${JOBS:-8}
WORK=
KEEP_WORK=${KEEP_WORK:-}

die() {
	echo "verify_source_rebuild: $*" >&2
	exit 1
}

while [ $# -gt 0 ]; do
	case "$1" in
	--source) SRCTAR=$2; shift 2 ;;
	--out-dir) OUTDIR=$2; shift 2 ;;
	--board-tag) BOARD_TAG=$2; shift 2 ;;
	--arch) ARCH=$2; shift 2 ;;
	--cross-compile) CROSS_COMPILE=$2; shift 2 ;;
	--llvm) LLVM=$2; shift 2 ;;
	--kimage) KIMAGE_MAP=$2; shift 2 ;;
	--dtb) DTB_MAPS+=("$2"); shift 2 ;;
	--timestamp) TIMESTAMP=$2; shift 2 ;;
	--build-host) BUILD_HOST=$2; shift 2 ;;
	--prefix-mode) PREFIX_MODE=$2; shift 2 ;;
	--jobs) JOBS=$2; shift 2 ;;
	--work) WORK=$2; shift 2 ;;
	*) die "unknown argument: $1" ;;
	esac
done

[ -n "$SRCTAR" ] && [ -f "$SRCTAR" ] || die "--source <source.tar.xz> is required"
[ -n "$OUTDIR" ] && [ -d "$OUTDIR" ] || die "--out-dir <dir> is required"
[ -n "$BOARD_TAG" ] || die "--board-tag <board> is required"
[ -n "$KIMAGE_MAP" ] || die "--kimage <in_tree_rel:out_name> is required"
[ "${#DTB_MAPS[@]}" -gt 0 ] || die "at least one --dtb <in_tree_rel:out_name> is required"

case "$ARCH" in
arm64)
	: "${CROSS_COMPILE:=aarch64-linux-gnu-}"
	;;
arm)
	: "${CROSS_COMPILE:=arm-linux-gnueabihf-}"
	;;
*)
	die "--arch must be arm or arm64, not $ARCH"
	;;
esac

SRCTAR=$(realpath "$SRCTAR")
OUTDIR=$(realpath "$OUTDIR")
if [ -z "$WORK" ]; then
	WORK=$(mktemp -d "${TMPDIR:-/tmp}/t5-src-rebuild.XXXXXX")
	[ -n "$KEEP_WORK" ] || trap 'rm -rf "$WORK"' EXIT
else
	mkdir -p "$WORK"
	WORK=$(realpath "$WORK")
fi

RWORK=$WORK/unpack
ROUT=$WORK/out
rm -rf "$RWORK" "$ROUT"
mkdir -p "$RWORK" "$ROUT"

tar -C "$RWORK" -xJf "$SRCTAR"
TOP=$(find "$RWORK" -mindepth 1 -maxdepth 1 -type d | head -n 1)
[ -n "$TOP" ] || die "no top directory unpacked from $SRCTAR"
CFG_IN_TAR="$TOP/techo5-$BOARD_TAG.config"
[ -f "$CFG_IN_TAR" ] || die "missing techo5-$BOARD_TAG.config inside $SRCTAR"
cp "$CFG_IN_TAR" "$TOP/.config"
if [ "$ARCH" = arm64 ] && [ -z "${CROSS_COMPILE_COMPAT:-}" ] && grep -q '^CONFIG_COMPAT_VDSO=y$' "$CFG_IN_TAR"; then
	CROSS_COMPILE_COMPAT=arm-linux-gnueabihf-
fi
if [ -z "${LLVM:-}" ] && grep -q '^CONFIG_CC_IS_CLANG=y$' "$CFG_IN_TAR"; then
	LLVM=1
fi

KIMG_TREE=${KIMAGE_MAP%%:*}
KIMG_OUT=${KIMAGE_MAP#*:}
MAKE_TARGETS=("${KIMG_TREE##*/}")
for dm in "${DTB_MAPS[@]}"; do
	d_tree=${dm%%:*}
	# arm64 make expects mediatek/foo.dtb; arm make expects foo.dtb or mediatek/foo.dtb
	d_target=${d_tree#arch/"$ARCH"/boot/dts/}
	MAKE_TARGETS+=("$d_target")
done

(
	cd "$TOP"
	export ARCH CROSS_COMPILE
	[ -z "${CROSS_COMPILE_COMPAT:-}" ] || export CROSS_COMPILE_COMPAT
	MAKE_ARGS=()
	if [ -n "${LLVM:-}" ] && [ "${LLVM}" != 0 ]; then
		export LLVM
		MAKE_ARGS+=("LLVM=$LLVM")
	else
		unset LLVM || true
	fi
	export KBUILD_BUILD_USER="$BUILD_USER"
	export KBUILD_BUILD_HOST="$BUILD_HOST"
	export KBUILD_BUILD_TIMESTAMP="$TIMESTAMP"
	export KBUILD_BUILD_VERSION="$BUILD_VERSION"
	export LC_ALL=C TZ=UTC
	if [ "$PREFIX_MODE" = debug ]; then
		export KCFLAGS="-fdebug-prefix-map=$TOP=."
		export KAFLAGS="-fdebug-prefix-map=$TOP=."
	else
		export KCFLAGS="-ffile-prefix-map=$TOP=. -fdebug-prefix-map=$TOP=. -fmacro-prefix-map=$TOP=."
		export KAFLAGS="-ffile-prefix-map=$TOP=. -fdebug-prefix-map=$TOP=. -fmacro-prefix-map=$TOP=."
	fi
	make -s "${MAKE_ARGS[@]}" olddefconfig
	nice -n 10 make -s "${MAKE_ARGS[@]}" -j"$JOBS" "${MAKE_TARGETS[@]}"
)

cp "$TOP/.config" "$ROUT/kernel.config"
cp "$TOP/$KIMG_TREE" "$ROUT/$KIMG_OUT"
COMPARE_LIST=("kernel.config" "$KIMG_OUT")
for dm in "${DTB_MAPS[@]}"; do
	d_tree=${dm%%:*}
	d_out=${dm#*:}
	cp "$TOP/$d_tree" "$ROUT/$d_out"
	COMPARE_LIST+=("$d_out")
done

for artifact in "${COMPARE_LIST[@]}"; do
	[ -f "$OUTDIR/$artifact" ] || die "original artifact $OUTDIR/$artifact not found"
	h1=$(sha256sum "$OUTDIR/$artifact" | cut -d' ' -f1)
	h2=$(sha256sum "$ROUT/$artifact" | cut -d' ' -f1)
	if [ "$h1" != "$h2" ]; then
		die "SHA-256 mismatch on tarball-only rebuild for $artifact: original=$h1 rebuilt=$h2"
	fi
done

echo "OK: tarball-only rebuild of $(basename "$SRCTAR") matched SHA-256 byte-for-byte (${COMPARE_LIST[*]})"
