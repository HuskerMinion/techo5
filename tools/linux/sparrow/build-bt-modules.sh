#!/bin/bash
# build-bt-modules.sh — the Smart Clock's Bluetooth stack as kernel modules, for its stock kernel.
#
#   tools/linux/sparrow/build-bt-modules.sh [--source-tarball OUT.tar.xz]
#
# The clock keeps Lenovo's 4.4.95+ kernel (boot_a), which has no Bluetooth stack: no CONFIG_BT, no
# /dev/vhci. As on the Echo Dot 3 (techo5-dot, tools/linux/build-bt-modules.sh), the stack is built here,
# apart from the kernel, and loaded at boot (t5_bt_stack_modules): bluetooth.ko, hci_vhci.ko and
# rfcomm.ko, left in build/sparrow-bt-modules, where rootfs-from-release.sh takes them. CMAC is in the
# kernel already.
#
# Unlike the Dot's, this kernel checks a version of every symbol a module imports (MODVERSIONS), which
# stands for the types behind it. The kernel source here is Lenovo's published one (201904, a public copy),
# older than the clock's kernel, with one later fix the modules can see (bt-modules/*.patch) and the clock's
# own configuration. The build fails unless each imported symbol has the stock kernel's version
# (bt-modules/stock-symvers.txt, read from boot_a). Don't get past that check another way: a module with
# other structures than the kernel's corrupts its memory.
#
# The Bluetooth code itself is not Lenovo's, which is from 2017: net/bluetooth, include/net/bluetooth and
# hci_vhci.c are the Civil Infrastructure Platform's 4.4 (CIP), kernel.org's still maintained 4.4 tree, taken
# whole, as for both Dot 3s (techo5-dot's build-bt-modules.sh, build-crumpet-bt-modules.sh), with the same three
# small helpers (bt-modules/compat-4.4.95.h). To bring it up to date, name a newer CIP tag and its commit
# here, and the same one there. A symbol it newly imports is not in stock-symvers.txt: the check names it.
#
# Runs in WSL or Linux (x86_64), with gcc-9-aarch64-linux-gnu, bc, bison, flex and python3. CC names
# another compiler, CIP another mirror of that tree (https://gitlab.com/cip-project/cip-kernel/linux-cip.git
# is the project's own); the commit is checked either way.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../../.." && pwd)
SRCTAR=
while [ $# -gt 0 ]; do
	case "$1" in
	--source-tarball) SRCTAR=$(realpath -m "$2"); shift 2;;
	*) echo "unknown argument: $1" >&2; exit 1;;
	esac
done

SOURCE=https://github.com/BotchedRPR/cube-kernel.git
COMMIT=c30552e46c0a2aaa4e997745b0d8b213a98c7f3d
CIP=${CIP:-https://git.kernel.org/pub/scm/linux/kernel/git/cip/linux-cip.git}
CIP_TAG=v4.4.302-cip116
CIP_COMMIT=e5b7cf3a31a3280485ecbd28e460139ce327210e
OUT=$REPO/build/sparrow-bt-modules
VERMAGIC='4.4.95+ SMP preempt mod_unload modversions aarch64'

# Always this directory: the modules' warnings name their sources by the path they were built at.
W=/tmp/techo5-sparrow-kernel
CROSS=aarch64-linux-gnu-
CC=${CC:-${CROSS}gcc-9}
command -v "$CC" >/dev/null || { echo "build-bt-modules: no $CC (gcc-9-aarch64-linux-gnu)" >&2; exit 1; }

mkdir -p "$W"
cd "$W"
if [ "$(git -C src rev-parse -q --verify "$COMMIT^{commit}" 2>/dev/null)" != "$COMMIT" ]; then
	rm -rf src
	git init -q src
	git -C src fetch -q --depth 1 "$SOURCE" "$COMMIT"
fi
git -C src checkout -qf "$COMMIT"
git -C src clean -fdxq
for p in "$HERE"/bt-modules/*.patch; do
	patch -s -d src -p1 < "$p"
done
# The Bluetooth code, all of it CIP's; the Kconfig files stay.
if [ "$(git -C cip rev-parse -q --verify "$CIP_COMMIT^{commit}" 2>/dev/null)" != "$CIP_COMMIT" ]; then
	rm -rf cip
	git init -q cip
	git -C cip fetch -q --depth 1 "$CIP" "refs/tags/$CIP_TAG"
	[ "$(git -C cip rev-parse 'FETCH_HEAD^{commit}')" = "$CIP_COMMIT" ] || { echo "$CIP_TAG is not $CIP_COMMIT" >&2; exit 1; }
fi
find src/net/bluetooth src/include/net/bluetooth -type f ! -name Kconfig -delete
git -C cip archive "$CIP_COMMIT" net/bluetooth include/net/bluetooth drivers/bluetooth/hci_vhci.c |
	tar -x -C src --exclude=Kconfig
# Three small helpers it calls are newer than 4.4.95.
cp "$HERE/bt-modules/compat-4.4.95.h" src/net/bluetooth/techo5-compat.h
for f in hci_sock l2cap_core hidp/core; do
	echo "CFLAGS_${f##*/}.o += -include \$(srctree)/net/bluetooth/techo5-compat.h" >> "src/net/bluetooth/$(dirname "$f")/Makefile"
done
# BlueBorne's fix (CVE-2017-1000251), as a check that the new code is what gets built.
grep -q 'endptr - ptr' src/net/bluetooth/l2cap_core.c || { echo "the Bluetooth code is not CIP's" >&2; exit 1; }
# The kernel's version is 4.4.95+, and a module's must match. .scmversion gives the plus to a tree from
# the source tarball too, which has no git.
echo "+" > src/.scmversion

rm -rf out
mkdir out
mk() { make -C src O=../out ARCH=arm64 CROSS_COMPILE="$CROSS" CC="$CC" HOSTCFLAGS=-fcommon KCFLAGS="${KCFLAGS--w}" "$@"; }
mk mt8167s_som_defconfig >/dev/null
# From the defconfig to what the clock's kernel was built with (its /proc/config.gz), but for the
# touchscreen drivers whose firmware is not in the source. Then the Bluetooth stack.
bash src/scripts/config --file out/.config \
	-e MEMCG -e MEMCG_SWAP -e MEMCG_SWAP_ENABLED \
	-e NAMESPACES -e UTS_NS -e PID_NS -e NET_NS -d IPC_NS -d USER_NS \
	-e CC_STACKPROTECTOR_STRONG -d CC_STACKPROTECTOR_NONE -d COMPAT_BRK \
	--set-val DEFAULT_MMAP_MIN_ADDR 32768 -e ZONE_MOVABLE_CMA -e ARM64_SW_TTBR0_PAN \
	-e RANDOMIZE_BASE -e RANDOMIZE_MODULE_REGION_FULL -d LEGACY_PTYS --set-val PANIC_TIMEOUT -1 \
	-e STRICT_DEVMEM -e DEBUG_RODATA -e DEBUG_CREDENTIALS -e SECURITY_PERF_EVENTS_RESTRICT \
	-d TOUCHSCREEN_MTK_FOCALTECH_TS -d TOUCHSCREEN_MTK_GT9157 -d TOUCHSCREEN_MTK_GSL2338 \
	-e TOUCHSCREEN_MTK_GT9XX -e TOUCHSCREEN_MTK_FT6336 \
	--set-str GTP_FIRMWARE firmware0 --set-str GTP_CONFIG config0 -e GTP_CREATE_WR_NODE \
	-d GTP_HAVE_TOUCH_KEY -d GTP_HOTKNOT -d GTP_USE_PINCTRL \
	-d USB_G_ANDROID -e USB_ACM -e USB_SERIAL_CP210X -e USB_SERIAL_FTDI_SIO -e USB_SERIAL_PL2303 \
	-e USB_CONFIGFS -e USB_CONFIGFS_F_FS -e USB_CONFIGFS_F_MTP -e USB_CONFIGFS_F_PTP \
	-e USB_CONFIGFS_F_ACC -e USB_CONFIGFS_F_AUDIO_SRC -e USB_CONFIGFS_UEVENT -e USB_CONFIGFS_F_MIDI
mk olddefconfig >/dev/null
bash src/scripts/config --file out/.config \
	-m BT -e BT_BREDR -e BT_LE -m BT_HCIVHCI -m BT_RFCOMM -e BT_RFCOMM_TTY -m BT_BNEP -m BT_HIDP
mk olddefconfig >/dev/null

if [ -n "$SRCTAR" ]; then
	mkdir src/techo5
	cp out/.config src/techo5/bt-modules.config
	cp -r "$HERE/build-bt-modules.sh" "$HERE/check-modules.py" "$HERE/bt-modules" src/techo5/
	echo "net/bluetooth, include/net/bluetooth and drivers/bluetooth/hci_vhci.c: $CIP $CIP_TAG ($CIP_COMMIT)" > src/techo5/bluetooth-from-cip.txt
	XZ_OPT=-T0 tar -C "$W" --exclude=.git --owner=0 --group=0 --numeric-owner -cJf "$SRCTAR" src
	rm -r src/techo5
	ls -l "$SRCTAR"
fi

# The Bluetooth code first by itself, with the compiler's warnings and errors: -w, for the noise of the rest
# of this tree with a newer gcc, would let a call to a function this kernel does not have through.
KCFLAGS='' mk -j"$(nproc)" net/bluetooth/ drivers/bluetooth/hci_vhci.o > bluetooth.log 2>&1 || { tail -n 30 bluetooth.log >&2; exit 1; }
# The whole kernel: the symbols' versions come from building what exports them.
mk -j"$(nproc)" vmlinux modules > build.log 2>&1 || { tail -n 30 build.log >&2; exit 1; }

rm -rf modules
mkdir modules
for m in net/bluetooth/bluetooth.ko drivers/bluetooth/hci_vhci.ko net/bluetooth/rfcomm/rfcomm.ko; do
	cp "out/$m" modules/
	"${CROSS}strip" --strip-debug "modules/${m##*/}"
done
python3 "$HERE/check-modules.py" "$HERE/bt-modules/stock-symvers.txt" "$VERMAGIC" modules/*.ko
mkdir -p "$OUT"
cp modules/*.ko "$OUT/"
ls -l "$OUT"
