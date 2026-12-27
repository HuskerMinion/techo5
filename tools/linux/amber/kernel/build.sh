#!/bin/bash
# SPDX-License-Identifier: MIT
#
# build.sh: build the TECHO5 mainline kernel for the Lenovo Smart Display 8 (SD-8501F, amber,
# APQ8053): the ThinkSmart View's kernel (../../thinksmart/kernel: msm8953-mainline v7.1.3-r0, its
# drivers, patches and configuration) with this board's two patches, the options in amber.config
# and the board's device tree, src/apq8053-lenovo-sd-8501f.dts. Runs on Linux or in WSL. See README.md.
#
#   tools/linux/amber/kernel/build.sh
#
# Output in $OUT: vmlinuz (Image.gz) and apq8053-lenovo-sd-8501f.dtb, which mkstore.sh puts in the
# store's /extlinux for lk2nd (MAINLINE_KERNEL, MAINLINE_DTB), kernel.config, the source tarball,
# and SHA256SUMS. Every driver is built in, there is no initramfs: lk2nd starts the kernel with the
# command line of the store's extlinux.conf (system_a as /, its /init).
#
# Environment:
#   WORK       work directory (default ~/techo5-amber-kbuild): the kernel tree, output
#   OUT        output directory (default $WORK/out)
#   KTREE      use this msm8953-mainline v7.1.3-r0 checkout in place instead of cloning afresh
#              (faster rebuilds); pristine, or prepared by this script or the ThinkSmart's before
#   JOBS       parallel make jobs (default: nproc)
#   SOURCE     0: skip the source tarball (a quick build to try; a release needs it)
#   CROSS_COMPILE         default aarch64-linux-gnu- (built and tested with Ubuntu's GCC 15.2)
#   CROSS_COMPILE_COMPAT  default arm-linux-gnueabihf- (the 32-bit vDSO: the userland is armv7)
#
# Needs: git, tar, xz, make, gcc, bison, flex, bc, perl, python3, patch, cpp, aarch64 and armhf
# cross GCCs, libssl-dev, libelf-dev.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
TS=$(cd "$HERE/../../thinksmart/kernel" && pwd)
WORK=${WORK:-$HOME/techo5-amber-kbuild}
OUT=${OUT:-$WORK/out}
JOBS=${JOBS:-$(nproc)}

KGIT=https://github.com/msm8953-mainline/linux.git
KTAG=v7.1.3-r0
KCOMMIT=7213855948c70fd165356526f1de1c3b6bf4d554
KVER=7.1.3
DTB=apq8053-lenovo-sd-8501f

export ARCH=arm64 CROSS_COMPILE=${CROSS_COMPILE:-aarch64-linux-gnu-}
export CROSS_COMPILE_COMPAT=${CROSS_COMPILE_COMPAT:-arm-linux-gnueabihf-}
export KBUILD_BUILD_USER=techo5 KBUILD_BUILD_HOST=amber-build
# Fixed, so a build is reproducible, but it is what `uname -v` says: bump it whenever the kernel
# changes (a patch, the config, the base tree, the ThinkSmart's part of it). 2026-12-25 12:00 was the
# first built from here.
export KBUILD_BUILD_TIMESTAMP="2026-12-25 12:00:00 UTC" KBUILD_BUILD_VERSION=1
export LC_ALL=C TZ=UTC
MAKE="make -s LOCALVERSION="

mkdir -p "$WORK" "$OUT"
WORK=$(cd "$WORK" && pwd) OUT=$(cd "$OUT" && pwd)

# 1. Kernel source, as the ThinkSmart's build.sh takes it.
if [ -n "${KTREE:-}" ]; then
	KTREE=$(cd "$KTREE" && pwd)
else
	KTREE=$WORK/linux-$KVER
	rm -rf "$KTREE"
	git clone -q --depth 1 --branch "$KTAG" "$KGIT" "$KTREE"
fi
[ "$(git -C "$KTREE" rev-parse HEAD)" = "$KCOMMIT" ] || { echo "$KTREE is not $KTAG ($KCOMMIT)" >&2; exit 1; }

# 2. The ThinkSmart's two drivers the tree does not have (built in, as its configuration asks for
# them), with their Kconfig and Makefile entries.
C=$KTREE/sound/soc/codecs
cp "$TS"/src/tas5782m.c "$TS"/src/tas5782m.h "$TS"/src/tas5782m_priv.h "$TS"/src/tas5782m_tables.c "$C/"
grep -q SND_SOC_TAS5782M "$C/Makefile" ||
	printf 'snd-soc-tas5782m-y := tas5782m.o tas5782m_tables.o\nobj-$(CONFIG_SND_SOC_TAS5782M) += snd-soc-tas5782m.o\n' >> "$C/Makefile"
M=$KTREE/drivers/media/i2c
cp "$TS/src/s5kc505a.c" "$M/"
grep -q VIDEO_S5KC505A "$M/Makefile" || echo 'obj-$(CONFIG_VIDEO_S5KC505A) += s5kc505a.o' >> "$M/Makefile"
python3 - "$C/Kconfig" "$M/Kconfig" <<'PY'
import sys
def insert(path, sym, entry, before):
    s = open(path).read()
    if "config " + sym + "\n" in s:
        return
    i = s.index("config " + before + "\n")
    open(path, "w").write(s[:i] + entry + s[i:])
insert(sys.argv[1], "SND_SOC_TAS5782M",
       'config SND_SOC_TAS5782M\n\ttristate "Texas Instruments TAS5782M speaker amplifier"\n'
       '\tdepends on I2C\n\tselect REGMAP_I2C\n\n', "SND_SOC_TAS571X")
insert(sys.argv[2], "VIDEO_S5KC505A",
       'config VIDEO_S5KC505A\n\ttristate "Samsung S5KC505A sensor support"\n\tselect V4L2_CCI_I2C\n'
       '\thelp\n\t  The Lenovo ThinkSmart View\'s front camera.\n\n', "VIDEO_S5K5BAF")
PY

# 3. The patches: the ThinkSmart's in order (the board's device tree with its front camera, which
# this board's builds on), then this board's. Noted in the tree's .git as the ThinkSmart's build.sh
# notes them, so a tree prepared by either is not patched twice.
STAMP=$KTREE/.git/techo5-patches
touch "$STAMP"
for p in "$TS"/patches/*.patch "$HERE"/patches/*.patch; do
	sum=$(sha256sum "$p" | cut -d' ' -f1)
	if grep -qx "$sum" "$STAMP"; then
		echo "already applied: $(basename "$p")"
		continue
	fi
	if patch -d "$KTREE" -p1 -R --dry-run -s -f --fuzz=0 < "$p" >/dev/null 2>&1; then
		echo "already applied: $(basename "$p")"
	else
		patch -d "$KTREE" -p1 -N -s --fuzz=0 --no-backup-if-mismatch -r - < "$p"
		echo "applied $(basename "$p")"
	fi
	echo "$sum" >> "$STAMP"
done

# 4. The board's device tree, beside the ThinkSmart's, which it includes.
Q=$KTREE/arch/arm64/boot/dts/qcom
cp "$HERE/src/$DTB.dts" "$Q/"
grep -q "$DTB.dtb" "$Q/Makefile" ||
	sed -i "s|^dtb-\$(CONFIG_ARCH_QCOM)\t+= apq8053-lenovo-cd-18781y.dtb$|&\ndtb-\$(CONFIG_ARCH_QCOM)\t+= $DTB.dtb|" "$Q/Makefile"
grep -q "$DTB.dtb" "$Q/Makefile" || { echo "could not add $DTB.dtb to $Q/Makefile" >&2; exit 1; }

# 5. Configuration: the ThinkSmart's, and amber.config over it.
cd "$KTREE"
export KCFLAGS="-fdebug-prefix-map=$KTREE=." KAFLAGS="-fdebug-prefix-map=$KTREE=."
scripts/kconfig/merge_config.sh -m -O . "$TS/thinksmart_defconfig" "$HERE/amber.config" >/dev/null
$MAKE olddefconfig
grep -q '=m$' .config && { echo "config check failed: modules in the configuration" >&2; exit 1; }
# The ThinkSmart's boot chain and board drivers (its build.sh checks the same), and this board's.
for want in 'CONFIG_LOCALVERSION="-techo5-amber"' '# CONFIG_LOCALVERSION_AUTO is not set' \
		'# CONFIG_MODULES is not set' \
		'CONFIG_MMC_SDHCI_MSM=y' 'CONFIG_MMC_BLOCK=y' 'CONFIG_EFI_PARTITION=y' 'CONFIG_EXT4_FS=y' \
		'CONFIG_DEVTMPFS_MOUNT=y' 'CONFIG_BINFMT_SCRIPT=y' 'CONFIG_COMPAT=y' \
		'CONFIG_VIDEO_QCOM_CAMSS=y' 'CONFIG_VCNL4000=y' 'CONFIG_ATH10K_SDIO=y' 'CONFIG_BT_HCIUART_QCA=y' \
		'CONFIG_BT_HIDP=y' 'CONFIG_UHID=y' 'CONFIG_HID_NINTENDO=y' \
		'CONFIG_SND_SOC_TAS5805M=y' 'CONFIG_VIDEO_OV5693=y' 'CONFIG_QCOM_WDT=y' 'CONFIG_WATCHDOG_SYSFS=y' \
		'CONFIG_NETFILTER_XTABLES_COMPAT=y' 'CONFIG_IP_NF_IPTABLES_LEGACY=y' 'CONFIG_IP6_NF_IPTABLES_LEGACY=y' \
		'CONFIG_NETFILTER_XT_MATCH_OWNER=y' 'CONFIG_NETFILTER_XT_MATCH_RECENT=y' 'CONFIG_TUN=y'; do
	grep -qxF "$want" .config || { echo "config check failed: $want" >&2; exit 1; }
done

# 6. Build
$MAKE -j"$JOBS" Image.gz "qcom/$DTB.dtb"
release=$(cat include/config/kernel.release)
[ "$release" = "$KVER-techo5-amber" ] || { echo "release is $release" >&2; exit 1; }
cp arch/arm64/boot/Image.gz "$OUT/vmlinuz"
cp "arch/arm64/boot/dts/qcom/$DTB.dtb" "$OUT/$DTB.dtb"
cp .config "$OUT/kernel.config"
# The kernel's whole size in memory stays under the 32 MiB the ThinkSmart's pack.py allows for
# lk2nd's extlinux loader (23.1, this board's, allows more; kept the same).
python3 - "$TS" "$OUT/vmlinuz" <<'PY'
import sys
sys.path.insert(0, sys.argv[1])
import pack
n = pack.image_size(open(sys.argv[2], "rb").read())
if n > pack.KERNEL_MAX:
    sys.exit("the kernel takes %d bytes in memory, over %d" % (n, pack.KERNEL_MAX))
PY
FILES="vmlinuz $DTB.dtb kernel.config"

# 7. The source, for the GPL, as the ThinkSmart's build.sh makes it.
SRCNAME=linux-$KVER-techo5-amber
if [ "${SOURCE:-1}" != 0 ]; then
	SRCTAR=$OUT/$SRCNAME-source.tar.xz
	PKG=$WORK/source-pkg
	rm -rf "$PKG" && mkdir -p "$PKG"
	git -C "$KTREE" ls-files -z --cached --others --exclude-standard |
		(cd "$KTREE" && tar --null -T - -cf -) | tar -C "$PKG" --one-top-level="$SRCNAME" -xf -
	cp "$OUT/kernel.config" "$PKG/$SRCNAME/techo5-amber.config"
	tar -C "$PKG" --sort=name --mtime="$KBUILD_BUILD_TIMESTAMP" --owner=0 --group=0 --numeric-owner \
		--mode='go-w,a+rX' --format=gnu -cf - "$SRCNAME" | xz -T1 -6 > "$SRCTAR.part"
	mv "$SRCTAR.part" "$SRCTAR"
	rm -rf "$PKG"
	FILES="$FILES $SRCNAME-source.tar.xz"
fi

cd "$OUT" && sha256sum $FILES > SHA256SUMS && cat SHA256SUMS
