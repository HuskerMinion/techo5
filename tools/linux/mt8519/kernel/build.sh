#!/bin/bash
# SPDX-License-Identifier: MIT
#
# build.sh: build TECHO5's mainline kernel (linux-6.18.56) for the MediaTek MT8519 Echo Pop 1st
# gen ("churro"): kernel.org tarball + numbered patches/ + dts/ + mt8519.config + the shared
# hardening fragments, then a bench initramfs and a U-Boot boot FIT for RAM-booting over USB.
# OFF-DEVICE ONLY: nothing here touches a device or flash.
#
# Usage:
#   tools/linux/mt8519/kernel/build.sh
#   UBI_RW=1 tools/linux/mt8519/kernel/build.sh     # also build the -rw device tree (ubi0 writable)
#   FLASH=1 tools/linux/mt8519/kernel/build.sh      # also build the flash-mode FIT for boot_b
#
# Environment:
#   WORK        work directory (default ~/techo5-mt8519-kbuild)
#   OUT         output directory (default $WORK/out)
#   KTREE       use an already unpacked linux-6.18.56 tree (patching is idempotent)
#   JOBS        parallel make jobs (default: nproc/2)
#   BUSYBOX     static busybox for the initramfs (default: inputs/busybox.static, Alpine armv7)
#   UBI_RW      0/empty (default) or 1: also build mt8519-amazon-churro-rw.dtb and boot-churro-rw-RAM-ONLY.fit
#   UBI_PROD    0/empty (default) or 1 (needs FLASH=1): also build boot-churro-flash-prod.fit, the release flash
#               kernel: -rw device tree, t5-ubiattach -DT5_UBI_PROD (read-write attach on a flash boot, then a
#               self-test that the TECHO5 UBI lock refuses writes to tee1 and raw MTD, else no storage)
#               (ubi0 writable). The default outputs can never write NAND: every partition is read-only.
#   TECHO5      0/empty (default) or 1 (needs UBI_PROD=1 and TECHO5_SLOTCTL, techo5-dot's slotctl): also build
#               boot-churro-techo5.fit, whose /init (initramfs/init-churro) boots a TECHO5 slot from the NAND
#               (/data on userdata, slot b on system_b) and falls back to the flash-mode rescue.
#   FLASH       0/empty (default) or 1: also build initramfs-flash.cpio.xz and boot-churro-flash.fit:
#               the same Image and read-only device tree, plus a flash-mode /init that attaches UBI
#               read-only, reads the Wi-Fi/SSH config blob from the volume T5CONF_VOL and starts
#               bench-net and the watchdog by itself (initramfs/t5-flash). Still never writes NAND.
#   T5CONF_VOL  UBI volume that holds the config blob (default tee2; or system_b)
#   W           optional Kbuild warning level (e.g. W=1)
#   CROSS_COMPILE   default aarch64-linux-gnu-
set -euo pipefail
umask 022

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../../../.." && pwd)
# shellcheck source=../../mainline/base.sh
. "$REPO/tools/linux/mainline/base.sh"

WORK=${WORK:-$HOME/techo5-mt8519-kbuild}
OUT=${OUT:-$WORK/out}
JOBS=${JOBS:-$(( $(nproc) / 2 ))}
UBI_RW=${UBI_RW:-0}
UBI_PROD=${UBI_PROD:-0}
# Kernel compression inside the FITs (gzip: U-Boot decompresses it; RAM-booted 12-17, frees ~7 MB of boot_b)
KCOMP=${KCOMP:-gzip}
case "$KCOMP" in none|gzip) ;; *) echo "invalid KCOMP=$KCOMP" >&2; exit 2 ;; esac
FLASH=${FLASH:-0}
T5CONF_VOL=${T5CONF_VOL:-tee2}
TECHO5=${TECHO5:-0}
TECHO5_SLOTCTL=${TECHO5_SLOTCTL:-}
BUSYBOX=${BUSYBOX:-$REPO/inputs/busybox.static}
[ -f "$BUSYBOX" ] || BUSYBOX=/srv/dev/repos/techo5/inputs/busybox.static
case "$UBI_RW" in ""|0|1) ;; *) echo "invalid UBI_RW=$UBI_RW" >&2; exit 2 ;; esac
case "$UBI_PROD" in ""|0|1) ;; *) echo "invalid UBI_PROD=$UBI_PROD" >&2; exit 2 ;; esac
[ "$UBI_PROD" != 1 ] || [ "$FLASH" = 1 ] || { echo "UBI_PROD=1 needs FLASH=1" >&2; exit 2; }
case "$FLASH" in ""|0|1) ;; *) echo "invalid FLASH=$FLASH" >&2; exit 2 ;; esac
case "$T5CONF_VOL" in tee2|system_b) ;; *) echo "invalid T5CONF_VOL=$T5CONF_VOL (tee2 or system_b)" >&2; exit 2 ;; esac
case "$TECHO5" in ""|0|1) ;; *) echo "invalid TECHO5=$TECHO5" >&2; exit 2 ;; esac
# The TECHO5 layout makes system_b slot b (emptied at install), so its config blob can only be tee2's.
[ "$TECHO5" != 1 ] || [ "$T5CONF_VOL" = tee2 ] || { echo "TECHO5=1 needs T5CONF_VOL=tee2 (system_b is slot b)" >&2; exit 2; }

KVER=$T5_MAINLINE_KVER
KSHA256=$T5_MAINLINE_KSHA256
export ARCH=arm64 CROSS_COMPILE=${CROSS_COMPILE:-aarch64-linux-gnu-}
MAKE_ARGS=()
[ -z "${W:-}" ] || MAKE_ARGS+=("W=$W")
export KBUILD_BUILD_USER=techo5 KBUILD_BUILD_HOST=mt8519-build
export KBUILD_BUILD_TIMESTAMP="2026-12-16 10:00:00 UTC"
export KBUILD_BUILD_VERSION=1
export LC_ALL=C TZ=UTC PYTHONDONTWRITEBYTECODE=1
EPOCH=$(date -u -d "${KBUILD_BUILD_TIMESTAMP% UTC}" +%s)
export SOURCE_DATE_EPOCH="$EPOCH"

mkdir -p "$WORK/cache" "$OUT"
WORK=$(cd "$WORK" && pwd)
OUT=$(cd "$OUT" && pwd)
CACHE=$WORK/cache

# 1. Kernel source: the pinned linux-6.18.56 tarball (same hash the other mainline recipes use)
if [ -z "${KTREE:-}" ]; then
	for cand in "$REPO/linux-$KVER.tar.xz" "$REPO/../techo5/linux-$KVER.tar.xz" /srv/dev/repos/techo5/linux-$KVER.tar.xz; do
		if [ ! -f "$CACHE/linux-$KVER.tar.xz" ] && [ -f "$cand" ] &&
			echo "$KSHA256  $cand" | sha256sum -c --quiet - 2>/dev/null; then
			cp "$cand" "$CACHE/linux-$KVER.tar.xz"
		fi
	done
fi
t5_kbuild_prepare_tree "$WORK" "$CACHE" "$KVER" "$T5_MAINLINE_KURL" "$KSHA256"

# 2. Patches (idempotent through a stamp) and device trees
PATCH_STAMP=$(cat "$HERE"/patches/*.patch | sha256sum | awk '{print $1}')
if [ ! -f "$KTREE/.techo5-patches-stamp" ] || [ "$(cat "$KTREE/.techo5-patches-stamp")" != "$PATCH_STAMP" ]; then
	for p in "$HERE"/patches/*.patch; do
		patch -d "$KTREE" -p1 --forward --batch --fuzz=0 --no-backup-if-mismatch -s < "$p"
	done
	printf '%s\n' "$PATCH_STAMP" > "$KTREE/.techo5-patches-stamp"
fi
cp "$HERE"/dts/*.dtsi "$HERE"/dts/*.dts "$KTREE/arch/arm64/boot/dts/mediatek/"

# 3. Configuration: arm64 allnoconfig + upstream hardening.config + TECHO5 hardening + mt8519.config
cd "$KTREE"
export KCFLAGS="-ffile-prefix-map=$KTREE=. -fdebug-prefix-map=$KTREE=. -fmacro-prefix-map=$KTREE=."
export KAFLAGS="$KCFLAGS"
FRAG=$WORK/all.frag
cat kernel/configs/hardening.config "$REPO/tools/linux/mainline/hardening.config" "$HERE/mt8519.config" > "$FRAG"
make -s "${MAKE_ARGS[@]}" allnoconfig KCONFIG_ALLCONFIG="$FRAG" 2>&1 | grep -v 'override: reassigning' || true
make -s "${MAKE_ARGS[@]}" olddefconfig

# Every symbol in mt8519.config must have stuck.
python3 - .config "$HERE/mt8519.config" <<'PY'
import re, sys
cfg = open(sys.argv[1], encoding="utf-8").read()
bad = 0
for raw in open(sys.argv[2], encoding="utf-8"):
    l = raw.strip()
    m = re.match(r"^# (CONFIG_[A-Za-z0-9_]+) is not set$", l)
    if m:
        if re.search(rf"^{m.group(1)}=", cfg, re.M):
            print("not off:", m.group(1), file=sys.stderr); bad = 1
    elif l.startswith("CONFIG_") and "=" in l:
        if not re.search(rf"^{re.escape(l)}$", cfg, re.M):
            print("did not stick:", l, file=sys.stderr); bad = 1
sys.exit(bad)
PY
# Safety-critical options, checked by name on the final config even if the fragment changes:
# without MTD_OF_PARTS the read-only partitions are ignored (whole chip writable); without RD_XZ
# the xz initramfs cannot unpack; without UNIX98_PTYS dropbear has no shell; without POSIX_TIMERS and COMPAT_32BIT_TIME the 32-bit
# busybox's sleep returns at once; without WATCHDOG_HANDLE_BOOT_ENABLED a watchdog left running by
# the boot firmware resets the board 31 s in.
for sym in CONFIG_MTD_OF_PARTS CONFIG_RD_XZ CONFIG_POSIX_TIMERS CONFIG_COMPAT_32BIT_TIME CONFIG_UNIX98_PTYS CONFIG_WATCHDOG_HANDLE_BOOT_ENABLED; do
	grep -qx "$sym=y" .config || { echo "build.sh: $sym must be =y in the final config" >&2; exit 1; }
done
cp .config "$OUT/kernel.config"
# Build id: a number made from the source hash, every patch and the final .config.
KBUILD_ID=$({ echo "$KSHA256"; cat "$HERE"/patches/*.patch "$OUT/kernel.config"; } | sha256sum | cut -c1-8)
export KBUILD_BUILD_VERSION=$(( 16#$KBUILD_ID % 4000000000 + 1000 ))
python3 "$REPO/tools/linux/mainline/check_hardening.py" \
	--baseline "$HERE/hardening-baseline-churro.json" \
	--readme "$HERE/README.md" \
	--report "$OUT/hardening-report-churro.txt" \
	"$OUT/kernel.config"

# 4. Kernel and device trees
DTBS=(mt8519-amazon-churro.dtb)
{ [ "$UBI_RW" != 1 ] && [ "$UBI_PROD" != 1 ]; } || DTBS+=(mt8519-amazon-churro-rw.dtb)
DT_TARGETS=()
for d in "${DTBS[@]}"; do DT_TARGETS+=("mediatek/$d"); done
nice -n 10 make -s "${MAKE_ARGS[@]}" -j"$JOBS" Image "${DT_TARGETS[@]}"
cp arch/arm64/boot/Image "$OUT/Image"
for d in "${DTBS[@]}"; do cp "arch/arm64/boot/dts/mediatek/$d" "$OUT/$d"; done
make -s "${MAKE_ARGS[@]}" kernelrelease > /dev/null

esc() { printf '%s' "$1" | sed 's/[][\.*^$+?(){}|]/\\&/g'; }
bin_pat="/home/|$(esc "$WORK")|$(esc "$KTREE")"
if grep -aoE "$bin_pat" "$OUT/Image" | head -n 5 | grep -q .; then
	echo "FAIL: $OUT/Image contains host build path strings" >&2
	exit 1
fi

# 5. Device tree safety checks (fail the build)
python3 "$HERE/check-dts.py" "$OUT/mt8519-amazon-churro.dtb"
{ [ "$UBI_RW" != 1 ] && [ "$UBI_PROD" != 1 ]; } || python3 "$HERE/check-dts.py" --rw "$OUT/mt8519-amazon-churro-rw.dtb"

# 6. Initramfs: busybox + MT7663 firmware (separate files) + bench init. No keys, no credentials.
cpio_xz() {
	local dir=$1 out=$2
	find "$dir" -type d ! -path "$dir/root" ! -path "$dir/root/*" -exec chmod 0755 {} +
	find "$dir" -exec touch -h -d "@$EPOCH" {} +
	( cd "$dir"; find . | LC_ALL=C sort | cpio --quiet -o -H newc --reproducible -R 0:0 ) | xz --check=crc32 --lzma2=preset=9e,dict=8MiB -T1 > "$out"
}
[ -f "$BUSYBOX" ] || { echo "missing static busybox (set BUSYBOX=...)" >&2; exit 1; }
R=$WORK/ramdisk
rm -rf "$R"
mkdir -p -m 0755 "$R/bin" "$R/sbin" "$R/dev" "$R/proc" "$R/sys" "$R/tmp" "$R/run" "$R/lib/firmware"
cp "$BUSYBOX" "$R/bin/busybox" && chmod 0755 "$R/bin/busybox"
sed 's/\r$//' "$HERE/initramfs/init" > "$R/init" && chmod 0755 "$R/init"
cp "$HERE/initramfs/SOURCES" "$R/SOURCES" && chmod 0644 "$R/SOURCES"
# SSH + Wi-Fi bench tools (static aarch64, built in an arm64 Alpine container), started by hand
# with bench-net from the USB shell. No keys, credentials or host keys are in the image.
NETBIN=$WORK/bench-net-bin
"$HERE/bench-net/build-bench-net.sh" "$NETBIN" "$CACHE"
mkdir -p "$R/usr/sbin" "$R/etc" "$R/usr/share/udhcpc" "$R/root"
install -m 0755 "$NETBIN/dropbearmulti" "$R/bin/dropbearmulti"
ln -s dropbearmulti "$R/bin/dropbear"
ln -s dropbearmulti "$R/bin/dropbearkey"
install -m 0755 "$NETBIN/wpa_supplicant" "$R/sbin/wpa_supplicant"
install -m 0755 "$HERE/initramfs/bench-net" "$R/bin/bench-net"
install -m 0755 "$HERE/initramfs/udhcpc.script" "$R/usr/share/udhcpc/default.script"
install -m 0644 "$HERE/initramfs/passwd" "$R/etc/passwd"
install -m 0644 "$HERE/initramfs/group" "$R/etc/group"
install -m 0644 "$HERE/initramfs/shells" "$R/etc/shells"
chmod 0700 "$R/root"
ln -s ../run/resolv.conf "$R/etc/resolv.conf"
FWSTAGE=$WORK/fw-stage
# Only the two firmware files the MT7663 on this board needs (the reference port ships the same two;
# the -rebb variants cost 0.5 MB of the boot slot).
t5_kbuild_stage_firmware "$CACHE" "$T5_MT7663_FW_TAG" "$T5_MT7663_FW_URL" "$T5_MT7663_FW_FILES" \
	"LICENCE.mediatek mediatek/mt7663_n9_v3.bin mediatek/mt7663pr2h.bin" "$FWSTAGE"
( cd "$FWSTAGE" && find . -type f | while read -r f; do install -D -m 0644 "$f" "$R/lib/firmware/${f#./}"; done )
cpio_xz "$R" "$OUT/initramfs.cpio.xz"
# Flash-mode initramfs (FLASH=1): the bench tree plus /init = init-flash (starts t5-flash, then execs the
# unchanged bench init as /init.bench), t5-flash, t5-ubiattach (read-only UBI attach, built with the
# kernel's nolibc: a few KB) and /etc/t5-flash naming the config volume. No secrets in it.
if [ "$FLASH" = 1 ]; then
	"${CROSS_COMPILE}gcc" -Os -static -nostdlib -fno-pie -no-pie -fno-stack-protector \
		-fno-asynchronous-unwind-tables -fno-ident -s -Wl,-z,max-page-size=4096 -Wl,--build-id=none \
		-Wall -Wextra -Werror -include "$KTREE/tools/include/nolibc/nolibc.h" \
		-o "$WORK/t5-ubiattach" "$HERE/initramfs/t5-ubiattach.c" -lgcc
	RF=$WORK/ramdisk-flash
	rm -rf "$RF"
	cp -a "$R" "$RF"
	mv "$RF/init" "$RF/init.bench"
	sed 's/\r$//' "$HERE/initramfs/init-flash" > "$RF/init" && chmod 0755 "$RF/init"
	sed 's/\r$//' "$HERE/initramfs/t5-flash" > "$RF/bin/t5-flash" && chmod 0755 "$RF/bin/t5-flash"
	install -m 0755 "$WORK/t5-ubiattach" "$RF/sbin/t5-ubiattach"
	printf 'T5CONF_VOL=%s\n' "$T5CONF_VOL" > "$RF/etc/t5-flash" && chmod 0644 "$RF/etc/t5-flash"
	cpio_xz "$RF" "$OUT/initramfs-flash.cpio.xz"
	if [ "$UBI_RW" = 1 ]; then
		# Stage 4 RAM-only proof: the same flash-mode tree, but ubi0 attached READ-WRITE (others stay
		# read-only; t5-ubiattach built with -DT5_UBI_RW). Packed only into a FIT named RAM-ONLY.
		"${CROSS_COMPILE}gcc" -Os -static -nostdlib -fno-pie -no-pie -fno-stack-protector \
			-fno-asynchronous-unwind-tables -fno-ident -s -Wl,-z,max-page-size=4096 -Wl,--build-id=none \
			-Wall -Wextra -Werror -DT5_UBI_RW -include "$KTREE/tools/include/nolibc/nolibc.h" \
			-o "$WORK/t5-ubiattach-rw" "$HERE/initramfs/t5-ubiattach.c" -lgcc
		RFW=$WORK/ramdisk-flash-rw
		rm -rf "$RFW"
		cp -a "$RF" "$RFW"
		install -m 0755 "$WORK/t5-ubiattach-rw" "$RFW/sbin/t5-ubiattach"
		printf 'T5CONF_VOL=%s\nT5_WANT_RO=0\n' "$T5CONF_VOL" > "$RFW/etc/t5-flash"
		cpio_xz "$RFW" "$OUT/initramfs-flash-rw.cpio.xz"
	fi
	if [ "$UBI_PROD" = 1 ]; then
		# Release flash kernel: ubi0 attached READ-WRITE on a normal flash boot, guarded by the kernel's
		# TECHO5 UBI lock (patch 0025), which t5-ubiattach -DT5_UBI_PROD proves live before it returns.
		grep -qx 'CONFIG_MTD_UBI_TECHO5_LOCK_VTBL=y' "$OUT/kernel.config" &&
			grep -qx 'CONFIG_MTD_UBI_TECHO5_WRITABLE="userdata,system_b,boot_b"' "$OUT/kernel.config" ||
			{ echo "UBI_PROD=1: the kernel config lacks the TECHO5 UBI lock" >&2; exit 1; }
		"${CROSS_COMPILE}gcc" -Os -static -nostdlib -fno-pie -no-pie -fno-stack-protector \
			-fno-asynchronous-unwind-tables -fno-ident -s -Wl,-z,max-page-size=4096 -Wl,--build-id=none \
			-Wall -Wextra -Werror -DT5_UBI_PROD -include "$KTREE/tools/include/nolibc/nolibc.h" \
			-o "$WORK/t5-ubiattach-prod" "$HERE/initramfs/t5-ubiattach.c" -lgcc
		RFP=$WORK/ramdisk-flash-prod
		rm -rf "$RFP"
		cp -a "$RF" "$RFP"
		install -m 0755 "$WORK/t5-ubiattach-prod" "$RFP/sbin/t5-ubiattach"
		printf 'T5CONF_VOL=%s\nT5_WANT_RO=0\n' "$T5CONF_VOL" > "$RFP/etc/t5-flash"
		cpio_xz "$RFP" "$OUT/initramfs-flash-prod.cpio.xz"
	fi
	if [ "$TECHO5" = 1 ]; then
		# TECHO5 boot FIT (Stage 5): the release ramdisk (UBI_PROD) with /init = init-churro, which boots a
		# TECHO5 slot from the NAND; the flash-mode rescue stays whole as /init.rescue (init-flash, which
		# execs /init.bench). slotctl is techo5-dot's (TECHO5_SLOTCTL), the same script the slots carry.
		[ "$UBI_PROD" = 1 ] || { echo "TECHO5=1 needs UBI_PROD=1" >&2; exit 1; }
		[ -f "$TECHO5_SLOTCTL" ] || { echo "TECHO5=1: set TECHO5_SLOTCTL to techo5-dot's tools/linux/rootfs/usr/local/sbin/slotctl" >&2; exit 1; }
		RFT=$WORK/ramdisk-techo5
		rm -rf "$RFT"
		cp -a "$RFP" "$RFT"
		mv "$RFT/init" "$RFT/init.rescue"
		sed 's/\r$//' "$HERE/initramfs/init-churro" > "$RFT/init" && chmod 0755 "$RFT/init"
		sed 's/\r$//' "$TECHO5_SLOTCTL" > "$RFT/sbin/slotctl" && chmod 0755 "$RFT/sbin/slotctl"
		mkdir -p "$RFT/data" "$RFT/newroot"
		cpio_xz "$RFT" "$OUT/initramfs-techo5.cpio.xz"
	fi
fi

# 7. Boot FIT (own packer; the kernel must end below U-Boot's FIT staging address 0x41000000)
python3 "$HERE/mkfit.py" --kernel-compression "$KCOMP" --image "$OUT/Image" --dtb "$OUT/mt8519-amazon-churro.dtb" \
	--ramdisk "$OUT/initramfs.cpio.xz" --epoch "$EPOCH" --out "$OUT/boot-churro.fit"
python3 "$HERE/check-dts.py" --fit "$OUT/boot-churro.fit"
if [ "$UBI_RW" = 1 ]; then
	python3 "$HERE/mkfit.py" --kernel-compression "$KCOMP" --image "$OUT/Image" --dtb "$OUT/mt8519-amazon-churro-rw.dtb" \
		--ramdisk "$OUT/initramfs.cpio.xz" --epoch "$EPOCH" --out "$OUT/boot-churro-rw-RAM-ONLY.fit"
	python3 "$HERE/check-dts.py" --rw --fit "$OUT/boot-churro-rw-RAM-ONLY.fit"
fi
if [ "$FLASH" = 1 ]; then
	# Same Image and read-only device tree as boot-churro.fit; only the ramdisk differs.
	python3 "$HERE/mkfit.py" --kernel-compression "$KCOMP" --image "$OUT/Image" --dtb "$OUT/mt8519-amazon-churro.dtb" \
		--ramdisk "$OUT/initramfs-flash.cpio.xz" --epoch "$EPOCH" --out "$OUT/boot-churro-flash.fit"
	python3 "$HERE/check-dts.py" --fit "$OUT/boot-churro-flash.fit"
	if [ "$UBI_RW" = 1 ]; then
		python3 "$HERE/mkfit.py" --kernel-compression "$KCOMP" --image "$OUT/Image" --dtb "$OUT/mt8519-amazon-churro-rw.dtb" \
			--ramdisk "$OUT/initramfs-flash-rw.cpio.xz" --epoch "$EPOCH" --out "$OUT/boot-churro-flash-rw-RAM-ONLY.fit"
		python3 "$HERE/check-dts.py" --rw --fit "$OUT/boot-churro-flash-rw-RAM-ONLY.fit"
	fi
	if [ "$UBI_PROD" = 1 ]; then
		python3 "$HERE/mkfit.py" --kernel-compression "$KCOMP" --image "$OUT/Image" --dtb "$OUT/mt8519-amazon-churro-rw.dtb" \
			--ramdisk "$OUT/initramfs-flash-prod.cpio.xz" --epoch "$EPOCH" --out "$OUT/boot-churro-flash-prod.fit"
		python3 "$HERE/check-dts.py" --rw --fit "$OUT/boot-churro-flash-prod.fit"
	fi
	if [ "$TECHO5" = 1 ]; then
		python3 "$HERE/mkfit.py" --kernel-compression "$KCOMP" --image "$OUT/Image" --dtb "$OUT/mt8519-amazon-churro-rw.dtb" \
			--ramdisk "$OUT/initramfs-techo5.cpio.xz" --epoch "$EPOCH" --out "$OUT/boot-churro-techo5.fit"
		python3 "$HERE/check-dts.py" --rw --fit "$OUT/boot-churro-techo5.fit"
		margin=$(( 0xD0B000 - $(stat -c %s "$OUT/boot-churro-techo5.fit") ))
		echo "boot-churro-techo5.fit: boot_b margin $margin bytes"
		[ "$margin" -ge 4096 ] || echo "WARNING: boot_b margin under 4 KiB (TECHO5 FIT)" >&2
	fi
	# Size gate for boot_b: mkfit.py already refuses more than 0xD0B000 (the boot_a/boot_b volume size).
	# Warn early when the margin gets small, so a growing kernel is noticed before it stops fitting.
	margin=$(( 0xD0B000 - $(stat -c %s "$OUT/boot-churro-flash.fit") ))
	echo "boot-churro-flash.fit: boot_b margin $margin bytes"
	[ "$margin" -ge 4096 ] || echo "WARNING: boot_b margin under 4 KiB: next time use the system_b FIT fallback (STAGE3-PLAN)" >&2
	if [ "$UBI_PROD" = 1 ]; then
		margin=$(( 0xD0B000 - $(stat -c %s "$OUT/boot-churro-flash-prod.fit") ))
		echo "boot-churro-flash-prod.fit: boot_b margin $margin bytes"
		[ "$margin" -ge 4096 ] || echo "WARNING: boot_b margin under 4 KiB (prod FIT)" >&2
	fi
fi

# 8. Reproducible GPL source tarball
SRCNAME=linux-$KVER-techo5-mt8519
PKG=$WORK/source-pkg
rm -rf "$PKG" && mkdir -p "$PKG"
cp -a "$KTREE" "$PKG/$SRCNAME"
rm -rf "$PKG/$SRCNAME/.git" "$PKG/$SRCNAME/.techo5-patches-stamp"
make -s "${MAKE_ARGS[@]}" -C "$PKG/$SRCNAME" distclean
cp "$OUT/kernel.config" "$PKG/$SRCNAME/techo5-mt8519.config"
tar -C "$PKG" --sort=name --mtime="$KBUILD_BUILD_TIMESTAMP" --owner=0 --group=0 --numeric-owner \
	--mode='go-w,a+rX' --format=gnu -cf - "$SRCNAME" | xz -T0 -6 > "$OUT/$SRCNAME-source.tar.xz"
rm -rf "$PKG"

cd "$OUT"
FILES=(Image mt8519-amazon-churro.dtb initramfs.cpio.xz boot-churro.fit kernel.config hardening-report-churro.txt "$SRCNAME-source.tar.xz")
[ "$UBI_RW" != 1 ] || FILES+=(mt8519-amazon-churro-rw.dtb boot-churro-rw-RAM-ONLY.fit)
[ "$UBI_RW" != 1 ] || [ "$FLASH" != 1 ] || FILES+=(boot-churro-flash-rw-RAM-ONLY.fit)
[ "$UBI_PROD" != 1 ] || { [ "$UBI_RW" = 1 ] || FILES+=(mt8519-amazon-churro-rw.dtb); FILES+=(initramfs-flash-prod.cpio.xz boot-churro-flash-prod.fit); }
[ "$FLASH" != 1 ] || FILES+=(initramfs-flash.cpio.xz boot-churro-flash.fit)
[ "$TECHO5" != 1 ] || FILES+=(initramfs-techo5.cpio.xz boot-churro-techo5.fit)
sha256sum "${FILES[@]}" > SHA256SUMS
cat SHA256SUMS
