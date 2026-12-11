#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
#
# release-images.sh — build every Lenovo ThinkSmart View release asset tools/release.ps1 takes,
# from a clean checkout of the release tag, with the CI-attested daemon:
#
#   PREBUILT_DAEMON=<path/to/echod-arm> tools/linux/thinksmart/release-images.sh \
#       --version vX.Y.Z --kernel-dir <kernel/build.sh OUT> --lk2nd-dir <lk2nd/build.sh out> \
#       --bin-src <the release's prebuilt helpers> --out <dir>
#
# Output in --out (the names tools/release.ps1 publishes and tools/install-thinksmart.py downloads):
#   techo5-rootfs-thinksmart-<v>.tar.gz
#   techo5-boot-thinksmart-<v>.img
#   linux-<kver>-techo5-thinksmart-<v>-source.tar.xz
#   techo5-system-thinksmart-<v>.img.gz
#   techo5-lk2nd-thinksmart-<v>.img
#   lk2nd-<tag>-techo5-thinksmart-<v>-source.tar.gz
#   SHA256SUMS
#
# Environment:
#   PREBUILT_DAEMON  CI-attested echod-arm for --version (required; also --prebuilt-daemon)
#   BIN_SRC          the release's prebuilt helpers (ffmpeg, librespot, shairport-sync, tailscaled and
#                    the rest), the same folder the release's other images are built with (also --bin-src)
#   PYTHON           python3 interpreter (default: python3)
#   TECHO5_INPUTS    Alpine minirootfs, packages and models (default: inputs/ in this checkout)
set -euo pipefail
umask 022

HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/../../.." && pwd)

# Overrides for offline tests (tools/test_thinksmart_release.py).
DEPLOY_ROOTFS=${TECHO5_THINKSMART_DEPLOY_ROOTFS:-$ROOT/tools/linux/deploy-rootfs.sh}
MKSTORE=${TECHO5_THINKSMART_MKSTORE:-$HERE/mkstore.sh}
MKIMAGE=${TECHO5_THINKSMART_MKIMAGE:-$HERE/mkimage.sh}
PACK_PY=${TECHO5_THINKSMART_PACK_PY:-$HERE/kernel/pack.py}
BIN_DIR=${TECHO5_THINKSMART_BIN_DIR:-$ROOT/bin}
PYTHON=${PYTHON:-python3}
# Alpine's minirootfs, packages and models (tools/fetch-inputs.py): deploy-rootfs.sh reads TECHO5_INPUTS
# itself, and mkstore.sh is given the same, since a release checkout has no inputs/ of its own.
INPUTS=${TECHO5_INPUTS:-$ROOT/inputs}

usage() {
	cat >&2 <<'EOF'
usage: PREBUILT_DAEMON=<echod-arm> release-images.sh --version vX.Y.Z --kernel-dir <dir> --lk2nd-dir <dir> --bin-src <dir> --out <dir>
EOF
}

die() {
	echo "release-images: $*" >&2
	exit 1
}

say() {
	echo "== $*"
}

VERSION=
KERNEL_DIR=
LK2ND_DIR=
OUT_DIR=
PREBUILT=${PREBUILT_DAEMON:-}
BIN_SRC=${BIN_SRC:-}

while [ $# -gt 0 ]; do
	case "$1" in
	--version)
		[ $# -ge 2 ] || { usage; die "--version needs a value"; }
		VERSION=$2
		shift 2
		;;
	--kernel-dir)
		[ $# -ge 2 ] || { usage; die "--kernel-dir needs a value"; }
		KERNEL_DIR=$2
		shift 2
		;;
	--lk2nd-dir)
		[ $# -ge 2 ] || { usage; die "--lk2nd-dir needs a value"; }
		LK2ND_DIR=$2
		shift 2
		;;
	--out)
		[ $# -ge 2 ] || { usage; die "--out needs a value"; }
		OUT_DIR=$2
		shift 2
		;;
	--bin-src)
		[ $# -ge 2 ] || { usage; die "--bin-src needs a value"; }
		BIN_SRC=$2
		shift 2
		;;
	--prebuilt-daemon)
		[ $# -ge 2 ] || { usage; die "--prebuilt-daemon needs a value"; }
		PREBUILT=$2
		shift 2
		;;
	-h|--help)
		usage
		exit 0
		;;
	*)
		usage
		die "unknown argument: $1"
		;;
	esac
done

[ -n "$VERSION" ] || { usage; die "--version is required"; }
[ -n "$KERNEL_DIR" ] || { usage; die "--kernel-dir is required"; }
[ -n "$LK2ND_DIR" ] || { usage; die "--lk2nd-dir is required"; }
[ -n "$OUT_DIR" ] || { usage; die "--out is required"; }
[ -n "$PREBUILT" ] || { usage; die "PREBUILT_DAEMON is not set: pass the CI-attested echod-arm for $VERSION"; }
[ -n "$BIN_SRC" ] || { usage; die "--bin-src is required: the release's prebuilt helpers (BIN_SRC)"; }
[ -d "$BIN_SRC" ] || die "--bin-src not found: $BIN_SRC"

# Match tools/release.ps1's ValidatePattern('^v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$').
if [[ ! "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]]; then
	die "invalid --version '$VERSION': expected vX.Y.Z (or vX.Y.Z-suffix)"
fi

[ -d "$KERNEL_DIR" ] || die "--kernel-dir not found: $KERNEL_DIR"
[ -d "$LK2ND_DIR" ] || die "--lk2nd-dir not found: $LK2ND_DIR"
[ -s "$PREBUILT" ] || die "PREBUILT_DAEMON not found or empty: $PREBUILT"

KERNEL_DIR=$(cd "$KERNEL_DIR" && pwd)
LK2ND_DIR=$(cd "$LK2ND_DIR" && pwd)
PREBUILT_DIR=$(cd "$(dirname "$PREBUILT")" && pwd)
PREBUILT="${PREBUILT_DIR%/}/$(basename -- "$PREBUILT")"

if [ -e "$OUT_DIR" ]; then
	[ -d "$OUT_DIR" ] || die "--out exists and is not a directory: $OUT_DIR"
	OUT_EXISTING=$(cd "$OUT_DIR" && pwd)
	[ "$OUT_EXISTING" != "$KERNEL_DIR" ] || die "--out must not be the same directory as --kernel-dir"
	[ "$OUT_EXISTING" != "$LK2ND_DIR" ] || die "--out must not be the same directory as --lk2nd-dir"
fi

# Refuse a dirty tree or a checkout that is not at the exact release tag.
if ! git_status=$(git -C "$ROOT" status --porcelain); then
	die "git status failed in $ROOT"
fi
if [ -n "$git_status" ]; then
	die "working tree is dirty: build release images from a clean checkout of tag $VERSION"
fi
head_rev=$(git -C "$ROOT" rev-parse --verify HEAD 2>/dev/null) || die "could not read HEAD in $ROOT"
tag_rev=$(git -C "$ROOT" rev-parse --verify "refs/tags/$VERSION^{commit}" 2>/dev/null) || die "tag $VERSION does not exist in $ROOT"
if [ "$head_rev" != "$tag_rev" ]; then
	die "checkout ($head_rev) is not at tag $VERSION ($tag_rev): check out $VERSION first"
fi

# Check kernel/build.sh outputs.
for f in boot-thinksmart.img vmlinuz apq8053-lenovo-cd-18781y.dtb kernel.config; do
	[ -s "$KERNEL_DIR/$f" ] || die "$KERNEL_DIR is missing $f (from kernel/build.sh)"
done
shopt -s nullglob
ksrcs=("$KERNEL_DIR"/linux-*-techo5-thinksmart-source.tar.xz)
shopt -u nullglob
if [ "${#ksrcs[@]}" -ne 1 ]; then
	die "expected one linux-<kver>-techo5-thinksmart-source.tar.xz in $KERNEL_DIR, found ${#ksrcs[@]}"
fi
KSRC=${ksrcs[0]}
[ -s "$KSRC" ] || die "kernel source tarball is empty: $KSRC"
ksrc_base=$(basename -- "$KSRC")
if [[ ! "$ksrc_base" =~ ^linux-([0-9]+\.[0-9]+\.[0-9]+)-techo5-thinksmart-source\.tar\.xz$ ]]; then
	die "unexpected kernel source name: $ksrc_base"
fi
KVER=${BASH_REMATCH[1]}
BOOT_IMG="$KERNEL_DIR/boot-thinksmart.img"

# Check lk2nd/build.sh outputs.
LK2ND_IMG="$LK2ND_DIR/lk2nd-thinksmart.img"
[ -s "$LK2ND_IMG" ] || die "$LK2ND_DIR is missing lk2nd-thinksmart.img (from lk2nd/build.sh)"
shopt -s nullglob
lsrcs=("$LK2ND_DIR"/lk2nd-*-source.tar.gz)
shopt -u nullglob
if [ "${#lsrcs[@]}" -ne 1 ]; then
	die "expected one lk2nd-<tag>-source.tar.gz in $LK2ND_DIR, found ${#lsrcs[@]}"
fi
LSRC=${lsrcs[0]}
[ -s "$LSRC" ] || die "lk2nd source tarball is empty: $LSRC"
lsrc_base=$(basename -- "$LSRC")
if [[ ! "$lsrc_base" =~ ^lk2nd-([0-9]+(\.[0-9]+)*)-source\.tar\.gz$ ]]; then
	die "unexpected lk2nd source name: $lsrc_base"
fi
LK2ND_TAG=${BASH_REMATCH[1]}

say "checking $BOOT_IMG"
"$PYTHON" "$PACK_PY" check "$BOOT_IMG" || die "$BOOT_IMG failed kernel/pack.py check"

# Names published by tools/release.ps1 and downloaded by tools/install-thinksmart.py.
ROOTFS_NAME="techo5-rootfs-thinksmart-$VERSION.tar.gz"
BOOT_NAME="techo5-boot-thinksmart-$VERSION.img"
KSRC_NAME="linux-$KVER-techo5-thinksmart-$VERSION-source.tar.xz"
SYSTEM_NAME="techo5-system-thinksmart-$VERSION.img.gz"
LK2ND_NAME="techo5-lk2nd-thinksmart-$VERSION.img"
LSRC_NAME="lk2nd-$LK2ND_TAG-techo5-thinksmart-$VERSION-source.tar.gz"

# The work goes beside the output, on disk: Alpine's apk refuses to install the packaged
# wpa_supplicant into a root on tmpfs ("would be lost on next reboot"), and /tmp is often tmpfs.
mkdir -p -- "$OUT_DIR"
WORK=$(mktemp -d "$(cd "$OUT_DIR" && pwd)/.thinksmart-work.XXXXXX")
trap 'rm -rf -- "$WORK"' EXIT

# The builds run with a home of their own holding only Alpine's static apk, as the release's other
# images are built: whatever else is in the builder's home (an apk
# cache, other builds) stays out of the image. gh keeps its own login for the attestation check.
APK_STATIC=${APK_STATIC:-$HOME/apk/apk.static}
[ -x "$APK_STATIC" ] || die "Alpine's static apk not found at $APK_STATIC (tools/fetch-inputs.py fetches it)"
# Absolute, as the link below is read from inside the work home.
APK_STATIC=$(realpath -- "$APK_STATIC")
export GH_CONFIG_DIR=${GH_CONFIG_DIR:-${XDG_CONFIG_HOME:-$HOME/.config}/gh}
mkdir -p "$WORK/home/apk"
ln -s "$APK_STATIC" "$WORK/home/apk/apk.static"
export HOME="$WORK/home"

# The release's helpers into bin/ (git-ignored), as the release build does for the other images;
# deploy-rootfs.sh takes from it what this board carries. bin/ must hold nothing but the release's:
# deploy-rootfs.sh ships an optional helper whenever one is there, so a development build left in
# bin/ would go into the image unseen (the clean-tree check does not see git-ignored files).
mkdir -p -- "$BIN_DIR"
for f in "$BIN_DIR"/* "$BIN_DIR"/.[!.]*; do
	[ -e "$f" ] || continue
	[ -e "$BIN_SRC/$(basename -- "$f")" ] || die "$f is not one of the release's helpers ($BIN_SRC): move it out of bin/ first, or it could go into the image (a build leaves its own files in bin/: run each release build in a fresh checkout of the tag)"
done
cp -- "$BIN_SRC"/* "$BIN_DIR/"

say "building ThinkSmart rootfs ($VERSION)"
HOST= \
PREBUILT_DAEMON="$PREBUILT" \
DEVICE_OVERLAY="$ROOT/tools/linux/thinksmart/overlay" \
KERNEL_IMAGE="$BOOT_IMG" \
TECHO5_BUILD_DIR="$WORK/rootfs-build" \
TZ_NAME=UTC \
BUILD_TAGS= \
EXTRA_PACKAGES= \
VENDOR_TGZ= \
	bash "$DEPLOY_ROOTFS" --out "$WORK/rootfs.tar.gz" --version "$VERSION"
[ -s "$WORK/rootfs.tar.gz" ] || die "deploy-rootfs.sh did not produce a rootfs tarball"

say "building ThinkSmart store (2048 MiB, no SSH keys, no unit firmware)"
bash "$MKSTORE" -r "$WORK/rootfs.tar.gz" -k none -S 2048 -i "$INPUTS" -w "$WORK/store-work" -o "$WORK/store.img"
[ -s "$WORK/store.img" ] || die "mkstore.sh did not produce a store image"

say "building ThinkSmart system image"
bash "$MKIMAGE" -K "$KERNEL_DIR" -s "$WORK/store.img" -w "$WORK/image-work" -o "$WORK/system.img"
[ -s "$WORK/system.img" ] || die "mkimage.sh did not produce a system image"

say "compressing $SYSTEM_NAME"
gzip -n -c "$WORK/system.img" > "$WORK/$SYSTEM_NAME"
[ -s "$WORK/$SYSTEM_NAME" ] || die "gzip did not produce $SYSTEM_NAME"

mkdir -p -- "$OUT_DIR"
OUT_ABS=$(cd "$OUT_DIR" && pwd)
[ "$OUT_ABS" != "$KERNEL_DIR" ] || die "--out must not be the same directory as --kernel-dir"
[ "$OUT_ABS" != "$LK2ND_DIR" ] || die "--out must not be the same directory as --lk2nd-dir"

say "writing release assets to $OUT_DIR"
cp -- "$WORK/rootfs.tar.gz" "$OUT_ABS/$ROOTFS_NAME"
cp -- "$BOOT_IMG" "$OUT_ABS/$BOOT_NAME"
# Beside the boot image, so release.ps1's check-source.py also ties the source to build.sh's own
# configuration (it looks for kernel.config next to -ThinkSmartBoot). Not a release asset.
cp -- "$KERNEL_DIR/kernel.config" "$OUT_ABS/kernel.config"
cp -- "$KSRC" "$OUT_ABS/$KSRC_NAME"
cp -- "$WORK/$SYSTEM_NAME" "$OUT_ABS/$SYSTEM_NAME"
cp -- "$LK2ND_IMG" "$OUT_ABS/$LK2ND_NAME"
cp -- "$LSRC" "$OUT_ABS/$LSRC_NAME"

(
	cd "$OUT_ABS"
	sha256sum \
		"$ROOTFS_NAME" \
		"$BOOT_NAME" \
		"$KSRC_NAME" \
		"$SYSTEM_NAME" \
		"$LK2ND_NAME" \
		"$LSRC_NAME" > SHA256SUMS
)

cat -- "$OUT_ABS/SHA256SUMS"

OUT_SHOW=${OUT_DIR%/}
printf '\nPaste into tools/release.ps1:\n'
printf '  -ThinkSmartRootfs "%s/%s" `\n' "$OUT_SHOW" "$ROOTFS_NAME"
printf '  -ThinkSmartBoot "%s/%s" `\n' "$OUT_SHOW" "$BOOT_NAME"
printf '  -ThinkSmartKernelSource "%s/%s" `\n' "$OUT_SHOW" "$KSRC_NAME"
printf '  -ThinkSmartSystem "%s/%s" `\n' "$OUT_SHOW" "$SYSTEM_NAME"
printf '  -ThinkSmartLk2nd "%s/%s" `\n' "$OUT_SHOW" "$LK2ND_NAME"
printf '  -ThinkSmartLk2ndSource "%s/%s"\n' "$OUT_SHOW" "$LSRC_NAME"
