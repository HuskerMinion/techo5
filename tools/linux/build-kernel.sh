#!/bin/bash
# build-kernel.sh — build the Echo Show 5 kernel (LineageOS 18.1 tree, 4.9.337
# arm64) with Bluetooth added, at the exact commit the LineageOS boot image
# was built from so its vendor modules (mt76x8_wlan.ko, mt76x8_bt.ko; built
# with CONFIG_MODVERSIONS) still load. Run inside WSL/Linux.
#
#   tools/linux/build-kernel.sh [-o Image.gz-dtb]
#
# Environment: KSRC (~/kernel: github.com/amazon-oss/android_kernel_amazon_mt8163,
# branch cronos/lineage-18.1), KCOMMIT (8d928c5176cc — `uname -r` on the device
# is 4.9.337-g<KCOMMIT>; the tree must be checked out there and clean, or
# LOCALVERSION_AUTO changes the release string and the modules refuse to load),
# CROSS_COMPILE (an aarch64 GCC; Arm's 8.3-2019.03 release builds it cleanly:
# developer.arm.com/-/media/Files/downloads/gnu-a/8.3-2019.03/binrel/
# gcc-arm-8.3-2019.03-x86_64-aarch64-linux-gnu.tar.xz, no root needed),
# KOUT (build directory; keep it outside the source tree), DEFCONFIG (cronos_defconfig, the 2nd gen
# Show 5; checkers_defconfig for the 1st gen and crown_defconfig for the Echo Show 8, both of which
# run the same commit with their own device trees; give each a KOUT of its own), PATCHES (a directory
# of *.patch applied for this build and taken out again afterwards whatever happens; the release
# string is then pinned as KPATCHED does, since the vendor modules check it), BASE_PATCHES
# (tools/linux/patches/mt8163, applied the same way to every board before PATCHES; set it empty
# only to build the tree as it is).
#
# Every board gets tools/linux/patches/mt8163: a late SPI interrupt after a timed out transfer no
# longer panics the kernel and the microphones keep reading after a failed transfer (#917).
# The 1st gen Show 5 and the Show 8 also want PATCHES=tools/linux/patches: the microphone pin back
# when a capture stream opens, the camera following the mute latch, the button following a short
# press, and a boot with a plug in the headphone jack (docs/building.md). Their names say checkers;
# the Show 8 has the same mute latch and jack setup.
#
# Afterwards: delete amzn,mic-downmix from the appended device trees the way
# patch-dtb.py does, then build-image.sh KERNEL=<Image.gz-dtb> (see README.md).
set -euo pipefail

KSRC=${KSRC:-$HOME/kernel}
KCOMMIT=${KCOMMIT:-8d928c5176cc}
KOUT=${KOUT:-$HOME/kout}
DEFCONFIG=${DEFCONFIG:-cronos_defconfig}
PATCHES=${PATCHES:-}
BASE_PATCHES=${BASE_PATCHES-$(dirname "$(realpath "$0")")/patches/mt8163}
CROSS_COMPILE=${CROSS_COMPILE:-$HOME/toolchain/gcc-arm-8.3-2019.03-x86_64-aarch64-linux-gnu/bin/aarch64-linux-gnu-}
OUT=
while [ $# -gt 0 ]; do
	case "$1" in
	-o) OUT=$2; shift 2;;
	*) echo "unknown argument: $1" >&2; exit 1;;
	esac
done

# Both are read after the cd into the kernel tree, so a path relative to here is made absolute first.
[ -z "$PATCHES" ] || PATCHES=$(realpath "$PATCHES")
[ -z "$BASE_PATCHES" ] || BASE_PATCHES=$(realpath "$BASE_PATCHES")
[ -z "$OUT" ] || OUT=$(realpath -m "$OUT")

cd "$KSRC"
set --
for dir in "$BASE_PATCHES" "$PATCHES"; do
	[ -n "$dir" ] || continue
	set -- "$@" "$dir"/*.patch
	[ -e "${!#}" ] || { echo "no patches in $dir" >&2; exit 1; }
done
if [ $# -gt 0 ]; then
	[ -z "$(git status --porcelain)" ] || { echo "kernel tree is not clean; patches need a clean tree" >&2; exit 1; }
	# Out again however this ends, so the tree is never left carrying them.
	trap 'cd "$KSRC" && rm -f .scmversion && git checkout -- . && echo "patches removed"' EXIT
	# A patched tree is a dirty tree, and scripts/setlocalversion marks one with a trailing "+".
	# The vendor modules are built against the release string and refuse to load against anything
	# else, so an empty .scmversion takes the mark off and KPATCHED pins the rest of the string.
	: > .scmversion
	for p in "$@"; do
		git apply --check "$p" || { echo "patch does not apply: $p" >&2; exit 1; }
		git apply "$p"
		echo "applied $(basename "$p")"
	done
	KPATCHED=1
fi
# KPATCHED=1 allows a tree with local changes (the camera sensor patches on a branch): the
# release string is then pinned by hand to what the vendor modules were built against.
head=$(git rev-parse --short=12 HEAD)
if [ -z "${KPATCHED:-}" ]; then
	case "$head" in "$KCOMMIT"*) ;; *) echo "kernel tree is at $head, not $KCOMMIT (set KPATCHED=1 for a patched branch)" >&2; exit 1;; esac
	if [ -n "$(git status --porcelain)" ]; then
		echo "kernel tree is not clean (LOCALVERSION would get -dirty):" >&2
		git status --short >&2
		exit 1
	fi
fi
# The kernel records who built it and on what machine (uname -v, the boot log); keep the builder's
# account and host name out of an image that may be published. Module loading is unaffected: the
# vendor modules check the release string and symbol versions, not this.
export KBUILD_BUILD_USER=${KBUILD_BUILD_USER:-techo5} KBUILD_BUILD_HOST=${KBUILD_BUILD_HOST:-techo5}
export TZ=UTC # the build date in the version string, without the builder's zone
export ARCH=arm64 CROSS_COMPILE
mkdir -p "$KOUT"
make -s O="$KOUT" "$DEFCONFIG"
# Bluetooth core + BR/EDR + LE, RFCOMM (serial profiles), HIDP + UHID +
# Nintendo and Sony controllers (Bluetooth gamepads; on 4.9 hid-generic will
# not take a DualShock 4, so without HID_SONY one gets no input node), the
# virtual HCI driver btbridge feeds, and HCI UART/H4 as the alternative transport.
scripts/config --file "$KOUT/.config" \
	-e BT -e BT_BREDR -e BT_LE -e BT_RFCOMM -e BT_RFCOMM_TTY -e BT_HIDP \
	-e UHID -e HID_NINTENDO -e INPUT_FF_MEMLESS -e HID_SONY -e SONY_FF \
	-e BT_HCIVHCI -e BT_HCIUART -e BT_HCIUART_H4 -d BT_DEBUGFS
if [ -n "${KPATCHED:-}" ]; then
	scripts/config --file "$KOUT/.config" -d LOCALVERSION_AUTO --set-str LOCALVERSION "-g$KCOMMIT"
fi
make -s O="$KOUT" olddefconfig
for want in CONFIG_BT=y CONFIG_BT_BREDR=y CONFIG_BT_LE=y CONFIG_BT_RFCOMM=y CONFIG_BT_RFCOMM_TTY=y \
		CONFIG_BT_HIDP=y CONFIG_UHID=y CONFIG_HID_NINTENDO=y CONFIG_INPUT_FF_MEMLESS=y CONFIG_HID_SONY=y \
		CONFIG_SONY_FF=y CONFIG_BT_HCIVHCI=y; do
	grep -qxF "$want" "$KOUT/.config" || { echo "config check failed: $want" >&2; exit 1; }
done
echo "config ok: BT, BT_HIDP, UHID, HID_NINTENDO, HID_SONY, BT_HCIVHCI"
make -j"$(nproc)" O="$KOUT" Image.gz-dtb
echo "release: $(cat "$KOUT/include/config/kernel.release")"
ls -la "$KOUT/arch/arm64/boot/Image.gz-dtb"
if [ -n "$OUT" ]; then
	cp "$KOUT/arch/arm64/boot/Image.gz-dtb" "$OUT"
	echo "copied to $OUT"
fi
