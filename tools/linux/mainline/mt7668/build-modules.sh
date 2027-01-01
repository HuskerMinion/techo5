#!/bin/bash
# SPDX-License-Identifier: GPL-2.0-only
# build-modules.sh — build Amazon's GPL MediaTek MT7668 SDIO Wi-Fi driver
# (mt76x8_wlan.ko) out of tree against a built mainline Linux 6.18 LTS kernel
# tree for either 32-bit arm or 64-bit arm64, keeping -Werror enabled.
#
# Bluetooth on the MT7668 combo chip uses mainline Linux's in-tree btmtksdio
# driver, so only the Wi-Fi module is built out of tree on 6.18.
#
#   BOARD=cronos ARCH=arm64 KOUT=/path/to/kout \
#     AMZSRC=/path/to/unpacked/p AMZ_TARBALL=Echo_Show_5_2nd_Gen_src-6.5.7.1-20251112.tar.bz2 \
#     tools/linux/mainline/mt7668/build-modules.sh -o <modules dir> [-t modules.tar.gz] [-s source.tar.xz]
#
# -s writes the module's complete source as it is compiled: Amazon's driver tree with the patches applied
# and the build's .config, and README.TECHO5 naming the tarball it came from, the patches and the script
# (a release publishes it beside a module it ships: the driver is MediaTek's dual BSD/GPL code, the patches
# GPL-2.0). The kernel it builds against is the kernel's own source asset.
#
# Environment:
#   BOARD          checkers (Echo Show 5 1st gen), cronos (Echo Show 5 2nd gen),
#                  crown (Echo Show 8 1st gen), donut (Echo Dot 3rd gen), or
#                  cupcake (Echo Dot 3rd gen clock).
#   ARCH           arm or arm64. If unset, auto-detected from $KOUT/.config
#                  (CONFIG_ARM64=y -> arm64, CONFIG_ARM=y -> arm).
#   KOUT           Built Linux 6.18 kernel output tree containing
#                  include/config/kernel.release and Module.symvers (read-only).
#   AMZSRC         Unpacked p/ tree of Amazon's GPL tarball (containing
#                  vendor/amazon/wlan/mediatek/driver/mt76x8) or the mt76x8
#                  driver directory itself (read-only).
#   AMZ_TARBALL    Tarball filename recorded in the manifest (basename only).
#   WIFI_CONFIG    Optional board config override. Defaults to AMZSRC's
#                  config/<board>.config (checkers.config for cronos) when
#                  present, otherwise mt7668-mainline.config alongside this script.
#   MODULE_NAME    Module basename without .ko (default: mt76x8_wlan).
#   MT76X8_WPA3    1 (default, enables CONFIG_MTK_WPA3_SUPPORT=y and maps
#                  sae_data -> auth_data per Rule 11) or 0.
#   CROSS_COMPILE  Toolchain prefix (defaults to aarch64-linux-gnu- for arm64
#                  and arm-linux-gnueabihf- for arm).
#   JOBS           Parallel make jobs (default: 8).
#   WORK           Scratch build directory (tempdir removed on exit unless
#                  KEEP_WORK=1).
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)

BOARD=${BOARD:-}
ARCH=${ARCH:-}
KOUT=${KOUT:-}
AMZSRC=${AMZSRC:-}
AMZ_TARBALL=${AMZ_TARBALL:-}
WIFI_CONFIG=${WIFI_CONFIG:-}
MODULE_NAME=${MODULE_NAME:-mt76x8_wlan}
MT76X8_WPA3=${MT76X8_WPA3:-1}
CROSS_COMPILE=${CROSS_COMPILE:-}
LLVM=${LLVM:-}
JOBS=${JOBS:-8}
PATCH_DIR=${PATCH_DIR:-$HERE/patches}
CHECK_HARDENING=${CHECK_HARDENING:-$HERE/../check_hardening.py}
WORK=${WORK:-}
KEEP_WORK=${KEEP_WORK:-}

# Nothing from the caller's environment may turn -Werror off.
unset CFLAGS_MODULE KCFLAGS

OUT=
TGZ=
SRCTXZ=
usage() {
	echo "usage: BOARD=<board> [ARCH=arm|arm64] KOUT=<dir> AMZSRC=<dir> AMZ_TARBALL=<name> $0 -o <modules dir> [-t modules.tar.gz] [-s source.tar.xz]" >&2
	exit 1
}
die() {
	echo "mt7668/build-modules: $*" >&2
	exit 1
}

while [ $# -gt 0 ]; do
	case "$1" in
	-o) [ $# -ge 2 ] || usage; OUT=$2; shift 2 ;;
	-t) [ $# -ge 2 ] || usage; TGZ=$2; shift 2 ;;
	-s) [ $# -ge 2 ] || usage; SRCTXZ=$2; shift 2 ;;
	*) echo "unknown argument: $1" >&2; usage ;;
	esac
done
[ -n "$OUT" ] || usage

case "$BOARD" in
checkers | crown) CFG_NAME=$BOARD.config ;;
cronos) CFG_NAME=checkers.config ;;
donut | cupcake) CFG_NAME=mt7668-mainline.config ;;
'') die "BOARD is not set (checkers, cronos, crown, donut, or cupcake)" ;;
*) die "BOARD must be checkers, cronos, crown, donut, or cupcake, not $BOARD" ;;
esac

case "$MT76X8_WPA3" in
0 | 1) ;;
*) die "MT76X8_WPA3 must be 0 or 1, not $MT76X8_WPA3" ;;
esac

case "$MODULE_NAME" in
'' | */* | *[[:space:]]* | *.ko)
	die "MODULE_NAME must be a plain module basename without .ko, not '$MODULE_NAME'"
	;;
esac

[ -n "$KOUT" ] || die "KOUT is not set (the built Linux 6.18 kernel output tree)"
[ -s "$KOUT/include/config/kernel.release" ] || die "$KOUT has no include/config/kernel.release: build the kernel there first"
[ -s "$KOUT/Module.symvers" ] || die "$KOUT has no Module.symvers: run 'make modules' in $KOUT first"

if [ -z "$ARCH" ]; then
	if [ -f "$KOUT/.config" ] && grep -q '^CONFIG_ARM64=y$' "$KOUT/.config"; then
		ARCH=arm64
	elif [ -f "$KOUT/.config" ] && grep -q '^CONFIG_ARM=y$' "$KOUT/.config"; then
		ARCH=arm
	else
		die "ARCH is not set and could not be detected from $KOUT/.config (set ARCH=arm or ARCH=arm64)"
	fi
fi

case "$ARCH" in
arm64)
	: "${CROSS_COMPILE:=aarch64-linux-gnu-}"
	EXPECTED_VERMAGIC_ARCH=aarch64
	;;
arm)
	: "${CROSS_COMPILE:=arm-linux-gnueabihf-}"
	EXPECTED_VERMAGIC_ARCH=ARM
	;;
*)
	die "ARCH must be arm or arm64, not $ARCH"
	;;
esac

WIFI_SUB=vendor/amazon/wlan/mediatek/driver/mt76x8
[ -n "$AMZSRC" ] || die "AMZSRC is not set (Amazon's unpacked GPL tree or mt76x8 directory)"
if [ -d "$AMZSRC/$WIFI_SUB" ]; then
	WIFI_SRC=$AMZSRC/$WIFI_SUB
	SOURCE_REL=$WIFI_SUB
elif [ -f "$AMZSRC/os/linux/gl_init.c" ] && [ -f "$AMZSRC/common/wlan_lib.c" ]; then
	WIFI_SRC=$AMZSRC
	SOURCE_REL=mt76x8
else
	die "$AMZSRC has neither $WIFI_SUB nor an mt76x8 driver tree"
fi

[ -n "$AMZ_TARBALL" ] || die "AMZ_TARBALL is not set (the tarball filename AMZSRC was unpacked from)"
case "$AMZ_TARBALL" in
*/* | *[[:space:]]*) die "AMZ_TARBALL must be the tarball's file name alone, not $AMZ_TARBALL" ;;
esac

if [ -z "$WIFI_CONFIG" ]; then
	if [ -f "$WIFI_SRC/config/$CFG_NAME" ]; then
		WIFI_CONFIG=$WIFI_SRC/config/$CFG_NAME
	else
		WIFI_CONFIG=$HERE/mt7668-mainline.config
	fi
fi
[ -f "$WIFI_CONFIG" ] || die "WIFI_CONFIG $WIFI_CONFIG is not a file"
CFG_USED=$(basename "$WIFI_CONFIG")

[ -d "$PATCH_DIR" ] || die "PATCH_DIR $PATCH_DIR is not a directory"
shopt -s nullglob
PATCHES=("$PATCH_DIR"/*.patch)
shopt -u nullglob
[ "${#PATCHES[@]}" -gt 0 ] || die "no *.patch files in $PATCH_DIR"
for _p in "${PATCHES[@]}"; do
	[ ! -L "$_p" ] || die "patch $(basename "$_p") in $PATCH_DIR is a symlink (regular files only)"
	[ -f "$_p" ] || die "patch $(basename "$_p") in $PATCH_DIR is not a regular file"
done

if [ -z "${LLVM:-}" ] && [ -f "$KOUT/.config" ] && grep -q '^CONFIG_CC_IS_CLANG=y$' "$KOUT/.config"; then
	LLVM=1
fi
USE_LLVM=0
if [ -n "${LLVM:-}" ] && [ "${LLVM}" != 0 ]; then
	USE_LLVM=1
fi

if [ "$USE_LLVM" = 1 ]; then
	export LLVM="$LLVM"
	command -v clang >/dev/null || die "no clang compiler installed (LLVM=$LLVM)"
	command -v ld.lld >/dev/null || die "no ld.lld linker installed (LLVM=$LLVM)"
	command -v llvm-strip >/dev/null || die "no llvm-strip installed (LLVM=$LLVM)"
	command -v llvm-objcopy >/dev/null || die "no llvm-objcopy installed (LLVM=$LLVM)"
	STRIP_BIN=llvm-strip
	OBJCOPY_BIN=llvm-objcopy
	MAKE_LLVM_ARGS=("LLVM=$LLVM")
else
	# Linux Kbuild treats any non-empty LLVM (even LLVM=0) as enabling Clang.
	unset LLVM || true
	command -v "${CROSS_COMPILE}gcc" >/dev/null || die "no compiler at ${CROSS_COMPILE}gcc (CROSS_COMPILE)"
	command -v "${CROSS_COMPILE}strip" >/dev/null || die "no strip at ${CROSS_COMPILE}strip (CROSS_COMPILE)"
	command -v "${CROSS_COMPILE}objcopy" >/dev/null || die "no objcopy at ${CROSS_COMPILE}objcopy (CROSS_COMPILE)"
	STRIP_BIN="${CROSS_COMPILE}strip"
	OBJCOPY_BIN="${CROSS_COMPILE}objcopy"
	MAKE_LLVM_ARGS=()
fi
command -v make >/dev/null || die "make is not installed"
command -v patch >/dev/null || die "patch is not installed"

RELEASE=$(cat "$KOUT/include/config/kernel.release")
OUT=$(realpath -m "$OUT")
[ -z "$TGZ" ] || TGZ=$(realpath -m "$TGZ")
KOUT=$(realpath "$KOUT")
KSRC=$KOUT
if [ -e "$KOUT/source" ]; then
	KSRC=$(realpath "$KOUT/source")
elif [ -f "$KOUT/Makefile" ]; then
	_inc=$(sed -n 's/^include \(.*\)\/Makefile$/\1/p' "$KOUT/Makefile" | head -1)
	if [ -n "$_inc" ] && [ -d "$_inc" ]; then
		KSRC=$(realpath "$_inc")
	fi
fi
WIFI_SRC=$(realpath "$WIFI_SRC")
WIFI_CONFIG=$(realpath "$WIFI_CONFIG")
PATCH_DIR=$(realpath "$PATCH_DIR")

if [ -z "$WORK" ]; then
	WORK=$(mktemp -d "${TMPDIR:-/tmp}/mt7668-6.18.XXXXXX")
	[ -n "$KEEP_WORK" ] || trap 'rm -rf "$WORK"' EXIT
fi
WORK=$(realpath -m "$WORK")
W=$WORK/$BOARD-$ARCH-wifi
rm -rf "$W"
mkdir -p "$W"

tree_sha() {
	(cd "$1" && find . -path ./config -prune -o -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum) | sha256sum | cut -d' ' -f1
}
WIFI_SRC_SHA=$(tree_sha "$WIFI_SRC")
CFG_SHA=$(sha256sum "$WIFI_CONFIG" | cut -d' ' -f1)

cp -a "$WIFI_SRC/." "$W/"
chmod -R u+w "$W"
cp "$WIFI_CONFIG" "$W/.config"
chmod u+w "$W/.config"

# Ensure 4.x vendor-only features removed in the mainline port remain off even
# when an unmodified 4.x board config (checkers.config / crown.config) is passed.
cat >> "$W/.config" <<'EOF'

# Mainline 6.18 safety overrides
CONFIG_MTK_COMBO_WIFI_HIF = sdio
CFG_SUPPORT_DEBUG_FS=0
MTK_MET_PROFILING_SUPPORT=no
MTK_MET_TAG_SUPPORT=no
CFG_GET_TEMPURATURE=n
EOF

APPLIED_NAMES=()
APPLIED_HASHES=()
while IFS= read -r -d '' p; do
	pname=$(basename "$p")
	[ ! -L "$p" ] || die "patch $pname in $PATCH_DIR is a symlink (regular files only)"
	[ -f "$p" ] || die "patch $pname in $PATCH_DIR is not a regular file"
	psha=$(sha256sum "$p" | cut -d' ' -f1)
	plog=$WORK/$BOARD-$ARCH-patch-$pname.log
	if ! patch -d "$W" -p1 --forward --batch --fuzz=0 --no-backup-if-mismatch -i "$p" > "$plog" 2>&1; then
		cat "$plog" >&2
		die "patch $pname failed to apply cleanly (Amazon source changed or drifted)"
	fi
	APPLIED_NAMES+=("$pname")
	APPLIED_HASHES+=("$pname:$psha")
done < <(find "$PATCH_DIR" -maxdepth 1 -name '*.patch' -print0 | LC_ALL=C sort -z)

# Trial-only diagnostics (patches-trial/, e.g. 0009's TX resource log line) go into the
# first-boot trial modules only: TRIAL_PATCHES=1 from build.sh's bench and diag variants.
# A release module never carries them.
if [ "${TRIAL_PATCHES:-}" = 1 ]; then
	while IFS= read -r -d '' p; do
		pname=$(basename "$p")
		[ ! -L "$p" ] && [ -f "$p" ] || die "trial patch $pname is not a regular file"
		psha=$(sha256sum "$p" | cut -d' ' -f1)
		plog=$WORK/$BOARD-$ARCH-patch-$pname.log
		if ! patch -d "$W" -p1 --forward --batch --fuzz=0 --no-backup-if-mismatch -i "$p" > "$plog" 2>&1; then
			cat "$plog" >&2
			die "trial patch $pname failed to apply cleanly"
		fi
		APPLIED_NAMES+=("$pname")
		APPLIED_HASHES+=("$pname:$psha")
	done < <(find "$HERE/patches-trial" -maxdepth 1 -name '*.patch' -print0 | LC_ALL=C sort -z)
fi

! grep -rn 'abd123' "$W/os/linux/gl_wext_priv.c" >&2 || die "abd123 left in os/linux/gl_wext_priv.c"

WPA3_TAG=
if [ "$MT76X8_WPA3" = 1 ]; then
	f=$W/os/linux/gl_cfg80211.c
	[ -f "$f" ] && grep -q 'sae_data' "$f" || die "no sae_data in os/linux/gl_cfg80211.c: source has changed"
	sed -i 's/sae_data/auth_data/g' "$f"
	printf '\nCONFIG_MTK_WPA3_SUPPORT=y\n' >> "$W/.config"
	WPA3_TAG=" wpa3-sae"
else
	printf '\nCONFIG_MTK_WPA3_SUPPORT=n\n' >> "$W/.config"
fi
PATCH_SUMMARY="${APPLIED_NAMES[*]}${WPA3_TAG}"
PATCH_HASH_SUMMARY="${APPLIED_HASHES[*]}"

# The source as it is about to be compiled (nothing built in it yet), for -s; packed once the build passed.
SRCSNAP=
if [ -n "$SRCTXZ" ]; then
	SRCSNAP=$WORK/$BOARD-$ARCH-wifi-source/$MODULE_NAME-$BOARD-source
	rm -rf "$(dirname "$SRCSNAP")"
	mkdir -p "$SRCSNAP"
	cp -a "$W/." "$SRCSNAP/driver/"
fi

if [ -f "$CHECK_HARDENING" ]; then
	scan_log=$WORK/$BOARD-$ARCH-hardening-scan.log
	if ! python3 -B "$CHECK_HARDENING" --scan-only --scan-dir "$W" > "$scan_log" 2>&1; then
		cat "$scan_log" >&2
		die "patched driver tree failed world-writable proc/sysfs/module_param scan"
	fi
fi

KSRC_REL=${BOARD}-${ARCH}-ksrc
ln -sfn "$KSRC" "$WORK/$KSRC_REL"
PREFIX_MAPS="-ffile-prefix-map=$W/= -ffile-prefix-map=$KOUT/= -ffile-prefix-map=../$KSRC_REL/="
if [ "$KSRC" != "$KOUT" ]; then
	PREFIX_MAPS="$PREFIX_MAPS -ffile-prefix-map=$KSRC/="
fi

LOG=$WORK/$BOARD-$ARCH-wifi.log
echo "== $BOARD ($ARCH): $MODULE_NAME.ko ($CFG_USED, WPA3=$MT76X8_WPA3, LLVM=$USE_LLVM) against $RELEASE"
if ! nice -n 10 make -C "$KOUT" ARCH="$ARCH" CROSS_COMPILE="$CROSS_COMPILE" "${MAKE_LLVM_ARGS[@]}" -j"$JOBS" \
	M="$W" srctree="../$KSRC_REL" MODULE_NAME="$MODULE_NAME" KCFLAGS="$PREFIX_MAPS" modules > "$LOG" 2>&1; then
	tail -n 50 "$LOG" >&2
	die "build failed (whole log: $LOG; KEEP_WORK=1 keeps it)"
fi
if grep -E '(WARNING: .*(undefined!|has no CRC)|(WARNING|ERROR): modpost:)' "$LOG" >&2; then
	die "modpost reported unresolved or unversioned symbols against $KOUT"
fi

KO=$W/$MODULE_NAME.ko
[ -f "$KO" ] || die "build produced no $MODULE_NAME.ko"

"$STRIP_BIN" --strip-unneeded -o "$KO.stripped" "$KO"
"$OBJCOPY_BIN" -O binary --only-section=.modinfo "$KO.stripped" "$KO.modinfo"
VM=$(tr '\0' '\n' < "$KO.modinfo" | sed -n 's/^vermagic=//p' | head -1)
case "$VM" in
"$RELEASE "*) ;;
*) die "$MODULE_NAME.ko has vermagic '$VM', expected release '$RELEASE'" ;;
esac
case " $VM " in
*" $EXPECTED_VERMAGIC_ARCH"*) ;;
*) die "$MODULE_NAME.ko has vermagic '$VM', expected architecture token '$EXPECTED_VERMAGIC_ARCH' for ARCH=$ARCH" ;;
esac
if grep -aqF -e "$WORK" -e "$KOUT" -e "$KSRC" "$KO.stripped"; then
	die "$MODULE_NAME.ko leaks build machine paths ($WORK, $KOUT, or $KSRC)"
fi
if LC_ALL=C grep -aqE '(^|[^A-Za-z0-9_])(kernel_write|vfs_write)([^A-Za-z0-9_]|$)' "$KO.stripped"; then
	die "$MODULE_NAME.ko imports kernel_write/vfs_write (in-kernel VFS writes are forbidden by Rule 12)"
fi

KHARD=()
if [ -f "$KOUT/.config" ]; then
	for hsym in \
		CONFIG_CFI \
		CONFIG_KSTACK_ERASE \
		CONFIG_STACKPROTECTOR_STRONG \
		CONFIG_FORTIFY_SOURCE \
		CONFIG_HARDENED_USERCOPY \
		CONFIG_STRICT_MODULE_RWX \
		CONFIG_INIT_ON_ALLOC_DEFAULT_ON \
		CONFIG_UBSAN_BOUNDS; do
		if grep -q "^${hsym}=y$" "$KOUT/.config"; then
			KHARD+=("${hsym#CONFIG_}")
		fi
	done
fi
KHARD_SUMMARY=${KHARD[*]:-none}

X=$OUT/lib/modules/$RELEASE/extra/$BOARD
mkdir -p "$X"
install -m 644 "$KO.stripped" "$X/$MODULE_NAME.ko"
MOD_SHA=$(sha256sum "$X/$MODULE_NAME.ko" | cut -d' ' -f1)

{
	echo "module=$MODULE_NAME.ko"
	echo "arch=$ARCH"
	echo "board=$BOARD"
	echo "release=$RELEASE"
	echo "tarball=$AMZ_TARBALL"
	echo "source=$SOURCE_REL"
	echo "source_sha256=$WIFI_SRC_SHA"
	echo "config=$CFG_USED"
	echo "config_sha256=$CFG_SHA"
	echo "wpa3=$MT76X8_WPA3"
	echo "patches=$PATCH_SUMMARY"
	echo "patches_sha256=$PATCH_HASH_SUMMARY"
	echo "kernel_hardening=$KHARD_SUMMARY"
	echo "module_sha256=$MOD_SHA"
} > "$X/$MODULE_NAME.manifest.new"
chmod 644 "$X/$MODULE_NAME.manifest.new"
mv -f "$X/$MODULE_NAME.manifest.new" "$X/$MODULE_NAME.manifest"
echo "$X/$MODULE_NAME.ko: $(stat -c %s "$X/$MODULE_NAME.ko") bytes (vermagic: $VM)"

if [ -n "$SRCTXZ" ]; then
	{
		echo "The complete source of $MODULE_NAME.ko as TECHO5 builds it for $BOARD ($ARCH, Linux $RELEASE)."
		echo
		echo "driver/ is MediaTek's MT7668 Wi-Fi driver from Amazon's GPL source release $AMZ_TARBALL"
		echo "($SOURCE_REL; tree sha256 $WIFI_SRC_SHA before patching), with TECHO5's patches applied"
		echo "and the build's configuration in driver/.config. MediaTek's files carry their own license"
		echo "headers (most are dual GPL-2.0 / BSD); TECHO5's patches are GPL-2.0."
		echo
		echo "patches: $PATCH_SUMMARY"
		echo "patch sha256: $PATCH_HASH_SUMMARY"
		echo "module sha256: $MOD_SHA"
		echo
		echo "Built out of tree against the kernel of the same release (its source is published beside it) by"
		echo "tools/linux/mainline/mt7668/build-modules.sh in https://github.com/HuskerMinion/techo5:"
		echo "make -C <kernel> M=driver modules, with ARCH=$ARCH and LLVM=$USE_LLVM."
	} > "$SRCSNAP/README.TECHO5"
	mkdir -p "$(dirname "$SRCTXZ")"
	_star=$WORK/$BOARD-$ARCH-wifi-source.tar
	rm -f "$_star"
	if ! LC_ALL=C tar --sort=name --owner=0 --group=0 --numeric-owner --mtime=@0 --format=gnu -cf "$_star" -C "$(dirname "$SRCSNAP")" "$(basename "$SRCSNAP")"; then
		rm -f "$_star"
		die "tar failed packing $SRCTXZ"
	fi
	if ! xz -9 -T1 -c "$_star" > "$SRCTXZ.new"; then
		rm -f "$_star" "$SRCTXZ.new"
		die "xz failed packing $SRCTXZ"
	fi
	rm -rf "$_star" "$(dirname "$SRCSNAP")"
	mv -f "$SRCTXZ.new" "$SRCTXZ"
	echo "packed $SRCTXZ"
fi

if [ -n "$TGZ" ]; then
	mkdir -p "$(dirname "$TGZ")"
	find "$OUT/lib" -type d -exec chmod 0755 {} +
	find "$OUT/lib" -type f -exec chmod 0644 {} +
	_tar=$WORK/$BOARD-$ARCH-modules.tar
	rm -f "$_tar"
	if ! LC_ALL=C tar --sort=name --owner=0 --group=0 --numeric-owner --mtime=@0 --format=gnu -cf "$_tar" -C "$OUT" lib; then
		rm -f "$_tar" "$TGZ.new"
		die "tar failed packing $TGZ"
	fi
	if ! gzip -n -c "$_tar" > "$TGZ.new"; then
		rm -f "$TGZ.new" "$_tar"
		die "gzip failed packing $TGZ"
	fi
	rm -f "$_tar"
	mv -f "$TGZ.new" "$TGZ"
	echo "packed $TGZ"
fi
