#!/bin/bash
# build-bt-modules.sh — the Smart Display 7's Bluetooth stack as kernel modules, for its stock kernel.
#
#   build-bt-modules.sh <Kernel_image.tar.gz> <stock boot_a image> <unit files> [<outdir>]
#
# As the Smart Clock's (../sparrow/build-bt-modules.sh, which says why it is done this way): Lenovo's kernel has
# no Bluetooth stack, so bluetooth.ko, hci_vhci.ko and rfcomm.ko are built apart from it, the Bluetooth code
# being CIP's 4.4. The clock's modules do not fit here and these do not fit the clock: the symbols' versions
# differ, and that check is never to be got past.
#
# The factory and the retail firmware's kernels have other versions for most symbols, so each needs a set of
# its own. Lenovo's source is the factory one's; for the retail one a field is put back (below). Which kernel this builds for is read from the boot image given, and the set goes into a
# directory of its own, `factory` or `retail`; an image can hold both, and the installer picks the one that
# fits. Run it once for each, with files from the same firmware.
#
# What is not in this repository, and has to be given:
#
#   <Kernel_image.tar.gz>  Lenovo's published kernel source for the CD-17302F, from its open source bundle
#                          (CD-17302F_opensource_15.42.1), with ivy_kernel_OSC.tar.gz inside it
#   <stock boot_a image>   the unit's own, as read before anything is written: the kernel's configuration and
#                          the symbols' versions are read from it (kernel-info.py)
#   <unit files>           unit-files.sh's output: Lenovo's two modules for this kernel, to check that against,
#                          and which firmware it is. Files from the other firmware are refused.
#   <outdir>               where the set's directory goes: build/ivy-bt-modules
#
# Runs in WSL or Linux (x86_64), with gcc-aarch64-linux-gnu, bc, bison, flex and python3. The modules on the
# display were built with Ubuntu's gcc 15.2.0-16ubuntu1; CC names another. With that compiler and the same W
# (the modules' warnings name their sources by path) this script gave the display's modules again, every byte
# but the 20 of the build ID, which covers the debug information stripped from them. CIP names another mirror
# of that tree, or a local clone; the commit is checked either way.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../../.." && pwd)
CLOCK=$HERE/../sparrow
[ $# -eq 3 ] || [ $# -eq 4 ] || { sed -n '2,30p' "$0" >&2; exit 1; }
SRC=$(realpath "$1") BOOT=$(realpath "$2") UNIT=$(realpath "$3")
SET=$(cat "$UNIT/modules/bt-set" 2>/dev/null || true)
case "$SET" in factory | retail) ;; *) echo "build-bt-modules: $UNIT does not say which firmware it is from: make it again with unit-files.sh" >&2; exit 1 ;; esac
OUT=$(realpath -m "${4:-$REPO/build/ivy-bt-modules}")/$SET

# The same as the clock's: bring them up to date together.
CIP=${CIP:-https://git.kernel.org/pub/scm/linux/kernel/git/cip/linux-cip.git}
CIP_TAG=v4.4.302-cip116
CIP_COMMIT=e5b7cf3a31a3280485ecbd28e460139ce327210e
VERMAGIC='4.4.95+ SMP preempt mod_unload modversions aarch64'
# Not /tmp, which is often kept in memory (WSL's is): this takes several GB.
W=${W:-/var/tmp/techo5-ivy-kernel}
CROSS=aarch64-linux-gnu-
CC=${CC:-${CROSS}gcc}
command -v "$CC" >/dev/null || { echo "build-bt-modules: no $CC (gcc-aarch64-linux-gnu)" >&2; exit 1; }
say() { echo "build-bt-modules: $*"; }

mkdir -p "$W"
cd "$W"
python3 "$HERE/kernel-info.py" "$BOOT" stock "$UNIT"/modules/*.ko

say "for the $SET firmware's kernel"
say "unpacking the kernel source"
rm -rf src unpack out modules
mkdir unpack out modules
tar -xOf "$SRC" --wildcards '*/ivy_kernel_OSC.tar.gz' > unpack/inner.tar
tar --no-same-owner --warning=no-timestamp -xf unpack/inner.tar -C unpack
mv unpack/ivy_kernel_OSC src
rm -r unpack

if [ "$(git -C cip rev-parse -q --verify "$CIP_COMMIT^{commit}" 2>/dev/null)" != "$CIP_COMMIT" ]; then
	rm -rf cip
	git init -q cip
	git -C cip fetch -q --depth 1 "$CIP" "refs/tags/$CIP_TAG"
	[ "$(git -C cip rev-parse 'FETCH_HEAD^{commit}')" = "$CIP_COMMIT" ] || { echo "$CIP_TAG is not $CIP_COMMIT" >&2; exit 1; }
fi
# Lenovo's source gives every symbol the version it has in the factory kernel. The retail kernel was built without
# the fix for CVE-2018-17182, which made this field 64-bit, and with the field as it was before every version is
# the retail kernel's. Nothing moves: padding follows the field in both places, and Bluetooth does not use it.
if [ "$SET" = retail ]; then
	for h in mm_types sched; do
		[ "$(grep -c '^	u64 vmacache_seqnum;' "src/include/linux/$h.h")" = 1 ] || { echo "build-bt-modules: $h.h is not as expected" >&2; exit 1; }
		sed -i 's/^	u64 vmacache_seqnum;/	u32 vmacache_seqnum;/' "src/include/linux/$h.h"
	done
fi
find src/net/bluetooth src/include/net/bluetooth -type f ! -name Kconfig -delete
rm -f src/drivers/bluetooth/hci_vhci.c
git -C cip archive "$CIP_COMMIT" net/bluetooth include/net/bluetooth drivers/bluetooth/hci_vhci.c |
	tar -x --no-same-owner -C src --exclude=Kconfig
cp "$CLOCK/bt-modules/compat-4.4.95.h" src/net/bluetooth/techo5-compat.h
for f in hci_sock l2cap_core hidp/core; do
	echo "CFLAGS_${f##*/}.o += -include \$(srctree)/net/bluetooth/techo5-compat.h" >> "src/net/bluetooth/$(dirname "$f")/Makefile"
done
# BlueBorne's fix (CVE-2017-1000251), as a check that the new code is what gets built.
grep -q 'endptr - ptr' src/net/bluetooth/l2cap_core.c || { echo "the Bluetooth code is not CIP's" >&2; exit 1; }
echo "+" > src/.scmversion

# -fcommon is for the host's tools only: a module built with it is refused by this kernel.
mk() { make -C src O=../out ARCH=arm64 CROSS_COMPILE="$CROSS" CC="$CC" HOSTCFLAGS="-fcommon -std=gnu89 -w -O2" \
	KCFLAGS="${WARN--w} -std=gnu89 -mno-outline-atomics" "$@"; }
cp stock/config out/.config
bash src/scripts/config --file out/.config -e SECTION_MISMATCH_WARN_ONLY \
	-m BT -e BT_BREDR -e BT_LE -m BT_HCIVHCI -m BT_RFCOMM -e BT_RFCOMM_TTY -d BT_BNEP -d BT_HIDP
mk olddefconfig > config.log 2>&1 || { tail -n 30 config.log >&2; exit 1; }

say "building (the whole kernel: the symbols' versions come from building what exports them)"
# The Bluetooth code first by itself, with the compiler's warnings, as the clock's.
WARN='' mk -j"$(nproc)" net/bluetooth/ drivers/bluetooth/hci_vhci.o > bluetooth.log 2>&1 || { tail -n 30 bluetooth.log >&2; exit 1; }
! grep -q 'implicit declaration' bluetooth.log || { grep 'implicit declaration' bluetooth.log >&2; exit 1; }
mk -j"$(nproc)" vmlinux modules > build.log 2>&1 || { tail -n 30 build.log >&2; exit 1; }
for m in net/bluetooth/bluetooth.ko drivers/bluetooth/hci_vhci.ko net/bluetooth/rfcomm/rfcomm.ko; do
	"${CROSS}strip" -g -o "modules/${m##*/}" "out/$m"
done
python3 "$CLOCK/check-modules.py" stock/symvers.txt "$VERMAGIC" modules/*.ko "$UNIT/modules/btmtksdio.ko"
if "${CROSS}nm" modules/*.ko | grep ' C '; then echo "build-bt-modules: common symbols: the kernel refuses these" >&2; exit 1; fi
mkdir -p "$OUT"
cp modules/*.ko "$OUT/"
(cd "$OUT" && sha256sum bluetooth.ko hci_vhci.ko rfcomm.ko)
