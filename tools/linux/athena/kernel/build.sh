#!/bin/bash
# SPDX-License-Identifier: MIT
#
# build.sh: build the TECHO5 mainline kernel for the Echo Show 8 2nd gen (athena, MT8183) from
# the kernel.org linux-6.18.56 tarball and the patches here, and pack it into a boot image with
# the MT7663 firmware in its ramdisk. Runs on Linux or in WSL. See README.md.
#
#   tools/linux/athena/kernel/build.sh
#
# Environment:
#   WORK       work directory (default ~/techo5-athena-kbuild): downloads, the kernel tree, output
#   OUT        output directory (default $WORK/out)
#   KTREE      use this unpacked linux-6.18.56 tree in place instead of unpacking the tarball
#              afresh (faster rebuilds). It must be pristine or patched by this script before:
#              every step below is idempotent.
#   JOBS       parallel make jobs (default: nproc)
#   CROSS_COMPILE  default aarch64-linux-gnu- (built and tested with Ubuntu 24.04's GCC 13.3)
#
# Needs: curl, sha256sum, tar, xz, make, gcc, bison, flex, bc, perl, python3, patch, an aarch64
# cross GCC, libssl-dev, libelf-dev.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=../../mainline/base.sh
. "$HERE/../../mainline/base.sh"

WORK=${WORK:-$HOME/techo5-athena-kbuild}
OUT=${OUT:-$WORK/out}
JOBS=${JOBS:-$(nproc)}

KVER=$T5_MAINLINE_KVER
KURL=$T5_MAINLINE_KURL
KSHA256=$T5_MAINLINE_KSHA256
FW_TAG=$T5_MT7663_FW_TAG
FW_URL=$T5_MT7663_FW_URL
FW_FILES=$T5_MT7663_FW_FILES
RAMDISK_FILES=$T5_MT7663_RAMDISK_FILES

export ARCH=arm64 CROSS_COMPILE=${CROSS_COMPILE:-aarch64-linux-gnu-}
export KBUILD_BUILD_USER=techo5 KBUILD_BUILD_HOST=athena-build
# Fixed, so a build is reproducible, but it is what `uname -v` says: bump it whenever the kernel
# changes (a patch, the config, the kernel.org version), or a unit cannot tell the new kernel from
# the one before. 2026-10-15 was v1.2.16 to v1.2.18's, 2026-10-16 v1.2.19 to v1.2.23's, 2026-10-19
# v1.2.24's, 2026-10-20 12:00 the echo reference and panic on an RCU stall, 2026-10-23 12:00 the
# 0x35 panel on Amazon's DSI link (#187), 2026-10-26 12:00 the GPU on panfrost (#306), 2026-10-26
# 18:00 the JPEG encoder, 2026-11-29 12:00 nat, mangle and the mac match for the sign-in hotspot,
# 2026-12-02 12:00 BT_HIDP, UHID and HID_NINTENDO for Bluetooth game controllers, 2026-12-02 21:00
# USB_CONFIGFS_F_HID (#838).
export KBUILD_BUILD_TIMESTAMP="2026-12-02 21:00:00 UTC" KBUILD_BUILD_VERSION=1
export LC_ALL=C TZ=UTC

mkdir -p "$WORK/cache" "$OUT"
WORK=$(cd "$WORK" && pwd) OUT=$(cd "$OUT" && pwd)
CACHE=$WORK/cache

# 1. Kernel source
t5_kbuild_prepare_tree "$WORK" "$CACHE" "$KVER" "$KURL" "$KSHA256"

# 2. Firmware, staged as it goes in the ramdisk
STAGE=$WORK/ramdisk-firmware
t5_kbuild_stage_firmware "$CACHE" "$FW_TAG" "$FW_URL" "$FW_FILES" "$RAMDISK_FILES" "$STAGE"

# 3. Board files, then the patches in order
DTSDIR=$KTREE/arch/arm64/boot/dts/mediatek
cp "$HERE/dts/mt8183-amazon-athena.dts" "$DTSDIR/"
python3 "$HERE/dsp_slot.py" empty "$DTSDIR/mt8183-amazon-athena-dsp-slot.bin"
cp "$HERE/src/mt8183-athena.c" "$KTREE/sound/soc/mediatek/mt8183/"

P=$HERE/patches
if ! grep -q "leave cache-only mode before the clocks are enabled" \
		"$KTREE/sound/soc/mediatek/mt8183/mt8183-afe-pcm.c"; then
	patch -d "$KTREE" -p1 -N -s --no-backup-if-mismatch \
		-i "$P/0001-mt8183-afe-leave-cache-only-before-enabling-clocks.patch"
fi
python3 "$P/patch-kbuild.py" "$KTREE"
python3 "$P/patch-afe-di2.py" "$KTREE"
python3 "$P/patch-afe-awb-dl1.py" "$KTREE"
python3 "$P/patch-usb-force-vbus.py" "$KTREE"
python3 "$P/patch-tcs3400.py" "$KTREE"
python3 "$P/patch-btmtksdio-bdaddr.py" "$KTREE"
python3 "$P/patch-btmtksdio-p192.py" "$KTREE"
python3 "$P/patch-btmtksdio-late-register.py" "$KTREE"
python3 "$P/patch-mt7663s-firmware-hold.py" "$KTREE"
python3 "$P/patch-display.py" "$KTREE"
python3 "$P/patch-tas5805m-dsp-slot.py" "$KTREE"
python3 "$P/patch-cci-sram.py" "$KTREE"
python3 "$P/patch-thermal-devinfo.py" "$KTREE"
python3 "$P/patch-camera.py" "$KTREE"
python3 "$P/patch-jpeg-enc-stall.py" "$KTREE"

# 4. Configuration
cd "$KTREE"
t5_kbuild_export_prefix_map "$KTREE"
cp "$HERE/athena_defconfig" .config
make -s olddefconfig
t5_kbuild_check_configs .config \
	'CONFIG_SND_SOC_MT8183_ATHENA=y' 'CONFIG_SND_SOC_TAS5805M=y' 'CONFIG_CRYPTO_LIB_SHA256=y' \
	'# CONFIG_FRAMEBUFFER_CONSOLE is not set' 'CONFIG_QFMT_V2=y' 'CONFIG_TCS3472=y' \
	'CONFIG_BT_MTKSDIO=y' 'CONFIG_MT7663S=y' 'CONFIG_DRM_MEDIATEK=y' \
	'CONFIG_DRM_PANEL_ILITEK_ILI9881C=y' 'CONFIG_DRM_PANEL_JADARD_JD9365DA_H3=y' 'CONFIG_MTK_IOMMU=y' 'CONFIG_DRM_FBDEV_EMULATION=y' \
	'CONFIG_EXTRA_FIRMWARE=""' 'CONFIG_BLK_DEV_INITRD=y' 'CONFIG_RD_GZIP=y' \
	'CONFIG_INITRAMFS_SOURCE=""' 'CONFIG_LOCALVERSION="-techo5-athena"' \
	'CONFIG_ARM_MEDIATEK_CPUFREQ=y' 'CONFIG_ARM_MEDIATEK_CCI_DEVFREQ=y' 'CONFIG_MTK_SOC_THERMAL=y' \
	'CONFIG_THERMAL_DEFAULT_GOV_POWER_ALLOCATOR=y' 'CONFIG_MEDIA_SUPPORT=y' 'CONFIG_VIDEO_DEV=y' \
	'CONFIG_MTK_SENINF30=y' 'CONFIG_MTK_CAMSV=y' 'CONFIG_PHY_MTK_MIPI_CSI_0_5=y' 'CONFIG_VIDEO_OV13855=y' \
	'CONFIG_DRM_PANFROST=y' 'CONFIG_PM_DEVFREQ=y' 'CONFIG_DEVFREQ_GOV_SIMPLE_ONDEMAND=y' 'CONFIG_DEVFREQ_THERMAL=y' \
	'CONFIG_VIDEO_MEDIATEK_JPEG=y' 'CONFIG_BT_HIDP=y' 'CONFIG_UHID=y' 'CONFIG_HID_NINTENDO=y' 'CONFIG_NINTENDO_FF=y' \
	'CONFIG_USB_CONFIGFS_F_HID=y'
t5_kbuild_check_netfilter .config "$ARCH"

# 5. Build
make -s -j"$JOBS" Image.gz mediatek/mt8183-amazon-athena.dtb
cp arch/arm64/boot/Image.gz "$OUT/Image.gz"
cp "$DTSDIR/mt8183-amazon-athena.dtb" "$OUT/athena.dtb"
cp .config "$OUT/kernel.config"

# 6. Ramdisk and boot image
python3 "$HERE/mkfwcpio.py" "$STAGE" "$OUT/ramdisk.cpio.gz" $RAMDISK_FILES
python3 "$HERE/pack.py" "$OUT/Image.gz" "$OUT/athena.dtb" "$OUT/ramdisk.cpio.gz" "$OUT/boot-athena.img"
python3 "$HERE/check-boot.py" "$OUT/boot-athena.img"

# 7. The source, for the GPL
SRCNAME=linux-$KVER-techo5-athena
SRCTAR=$OUT/$SRCNAME-source.tar.xz
t5_kbuild_pack_source "$KTREE" "$WORK" "$CACHE" "$OUT" "$SRCNAME" techo5-athena.config "$KVER" "$KURL" "$KSHA256"
python3 "$HERE/check-source.py" --config "$OUT/kernel.config" "$SRCTAR" "$OUT/boot-athena.img"

cd "$OUT" && sha256sum boot-athena.img Image.gz athena.dtb ramdisk.cpio.gz kernel.config "$SRCNAME-source.tar.xz" > SHA256SUMS && cat SHA256SUMS
