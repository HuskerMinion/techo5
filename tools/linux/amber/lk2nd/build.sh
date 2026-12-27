#!/bin/bash
# SPDX-License-Identifier: MIT
#
# build.sh: build the lk2nd that goes into a Lenovo Smart Display 8's boot_a, from lk2nd 23.1 with
# the patches here: the board's device tree, its panel and the power the panel needs, TECHO5's logo,
# the running panel handed over to the kernel, ramoops for every kernel, and ext4 extents in LK's
# ext2 reader, so that it starts the mainline kernel from extlinux.conf on the store (system_a).
# Runs on Linux or in WSL.
#
#   tools/linux/amber/lk2nd/build.sh
#   python3 tools/linux/amber/lk2nd/pack.py $OUT/lk2nd-amber.img <the unit's boot_a> <its vbmeta_a> boot_a.img
#
# Unlike the ThinkSmart View's, this lk2nd is unsigned and starts from the stock bootloader's slot
# (aboot, Android Things' A/B): aboot only needs an Android boot image of the size vbmeta_a records for
# boot, which pack.py makes with the unit's own stock boot image after lk2nd (lk2nd boots that when
# the store has no extlinux.conf). The patches change msm8953's display code for this board alone:
# the image is for the Smart Display 8 only.
#
# Output in $OUT: lk2nd-amber.img, lk2nd-23.1-amber-source.tar.gz (the patched tree it was built from,
# for the GPL parts in it) and SHA256SUMS. Reproducible with the same compiler (Debian trixie's
# gcc-arm-none-eabi 14.2.1) and the same tree path.
#
# Environment:
#   WORK            work directory (default ~/techo5-amber-lk2nd): the lk2nd tree
#   OUT             output directory (default $WORK/out)
#   JOBS            parallel make jobs (default: nproc)
#   TOOLCHAIN_PREFIX  default arm-none-eabi-
#   FORCE_FASTBOOT  1: stop in lk2nd's fastboot menu at every boot (bring-up; lk2nd-amber-forcefb.img)
#   NOSPLASH        1: turn the panel off before the kernel instead of handing it over
#   LK2ND_VERSION   the version lk2nd reports (default 23.1-techo5-amber; git describe would say
#                   "23.1-dirty" for the patched tree)
#
# Needs: git, make, python3 with Pillow (the logo), an arm-none-eabi GCC with newlib (Debian/Ubuntu:
# gcc-arm-none-eabi libnewlib-arm-none-eabi), device-tree-compiler.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../../../.." && pwd)
WORK=${WORK:-$HOME/techo5-amber-lk2nd}
OUT=${OUT:-$WORK/out}
JOBS=${JOBS:-$(nproc)}
TOOLCHAIN_PREFIX=${TOOLCHAIN_PREFIX:-arm-none-eabi-}
FORCE_FASTBOOT=${FORCE_FASTBOOT:-0}
NOSPLASH=${NOSPLASH:-0}
LK2ND_VERSION=${LK2ND_VERSION:-23.1-techo5-amber}

LGIT=https://github.com/msm8916-mainline/lk2nd.git
LTAG=23.1
LCOMMIT=e9c8b21

command -v "${TOOLCHAIN_PREFIX}gcc" >/dev/null ||
	{ echo "build.sh: ${TOOLCHAIN_PREFIX}gcc not found (Debian/Ubuntu: apt install gcc-arm-none-eabi libnewlib-arm-none-eabi)" >&2; exit 1; }
case $TOOLCHAIN_PREFIX in
*linux-gnueabihf*) echo "build.sh: build lk2nd with a bare-metal GCC (arm-none-eabi-)" >&2; exit 1;;
esac
python3 -c 'import PIL' 2>/dev/null || { echo "build.sh: python3 needs Pillow for the logo" >&2; exit 1; }

mkdir -p "$WORK" "$OUT"
WORK=$(cd "$WORK" && pwd) OUT=$(cd "$OUT" && pwd)

# 1. lk2nd 23.1, back to the tag and clean, so the patches always go onto the release.
SRC=$WORK/lk2nd-$LTAG
if [ ! -d "$SRC/.git" ]; then
	rm -rf "$SRC"
	git -c advice.detachedHead=false clone -q --depth 1 --branch "$LTAG" "$LGIT" "$SRC"
fi
got=$(git -C "$SRC" rev-parse HEAD)
case $got in
"$LCOMMIT"*) ;;
*) echo "build.sh: $SRC is at $got, not lk2nd $LTAG ($LCOMMIT)" >&2; exit 1;;
esac
git -C "$SRC" reset -q --hard
git -C "$SRC" clean -qfdx

# 2. The patches, then the logo they paint, made from the repository's.
for p in "$HERE"/patches/*.patch; do
	git -C "$SRC" apply --whitespace=nowarn "$p"
	echo "applied $(basename "$p")"
done
L=$SRC/lk2nd/display/amber-logo
python3 "$HERE/../mklogo.py" "$REPO/logo/TECHO5_logo.png" "$WORK/logo.bin"
python3 "$L/mklogo-lk.py" "$WORK/logo.bin" "$L/logo_data.h"

# 3. Build
cd "$SRC"
make -j"$JOBS" TOOLCHAIN_PREFIX="$TOOLCHAIN_PREFIX" SIGN_BOOTIMG=0 LK2ND_QCDTBS= \
	LK2ND_DISPLAY=boyi_hx83100a_800p_video LK2ND_AMBER_LOGO=1 \
	LK2ND_FORCE_FASTBOOT="$FORCE_FASTBOOT" LK2ND_AMBER_NOSPLASH="$NOSPLASH" LK2ND_VERSION="$LK2ND_VERSION" \
	lk2nd-msm8953 >"$WORK/build.log" 2>&1 ||
	{ tail -20 "$WORK/build.log" >&2; echo "build.sh: make failed; the whole log is $WORK/build.log" >&2; exit 1; }

name=lk2nd-amber
[ "$FORCE_FASTBOOT" = 1 ] && name=$name-forcefb
[ "$NOSPLASH" = 1 ] && name=$name-nosplash
cp build-lk2nd-msm8953/lk2nd.img "$OUT/$name.img"
git ls-files -z --cached --others --exclude-standard --exclude=build-lk2nd-msm8953 |
	tar --null -T - --sort=name --mtime="2026-12-25 12:00:00 UTC" --owner=0 --group=0 --numeric-owner \
		--transform="s|^|lk2nd-$LTAG-amber/|" -cf - | gzip -n >"$OUT/lk2nd-$LTAG-amber-source.tar.gz"
cd "$OUT"
sha256sum "$name.img" "lk2nd-$LTAG-amber-source.tar.gz" >SHA256SUMS
cat SHA256SUMS
