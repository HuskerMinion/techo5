#!/bin/bash
# SPDX-License-Identifier: MIT
#
# build.sh: build TECHO5's mainline kernel (linux-6.18.56) for the MediaTek MT8512 Amazon Echo Dot
# 4th Gen ("brownie"): kernel.org tarball + numbered patches/ + dts/ + mt8512.config + the shared
# hardening fragments, then bench/flash initramfs images and U-Boot boot FITs.
# OFF-DEVICE ONLY: nothing here touches a device or flash.
#
# Usage:
#   tools/linux/mt8512/kernel/build.sh
#   UBI_RW=1 tools/linux/mt8512/kernel/build.sh                  # also build -rw/-ram-rw DTBs and RAM-only RW FIT
#   FLASH=1 tools/linux/mt8512/kernel/build.sh                   # also build flash-mode FIT for boot_b
#   FLASH=1 UBI_RW=1 UBI_PROD=1 tools/linux/mt8512/kernel/build.sh
#
# Environment:
#   WORK        work directory (default ~/techo5-mt8512-kbuild)
#   OUT         output directory (default $WORK/out)
#   KTREE       use an already unpacked linux-6.18.56 tree (patching is idempotent)
#   JOBS        parallel make jobs (default: nproc/2)
#   BUSYBOX     static busybox for the initramfs (default: inputs/busybox.static, Alpine armv7)
#   UBI_RW      0/empty (default) or 1: also build mt8512-amazon-brownie-rw.dtb,
#               mt8512-amazon-brownie-ram-rw.dtb (cpu@1 deleted for online=="0" guard),
#               and boot-brownie-rw-RAM-ONLY.fit
#   UBI_PROD    0/empty (default) or 1 (needs FLASH=1): also build boot-brownie-flash-prod.fit, the release flash
#               kernel (2-CPU -rw device tree, t5-ubiattach -DT5_UBI_PROD with live TECHO5 UBI lock self-tests)
#   TECHO5      0/empty (default) or 1 (needs UBI_PROD=1 and TECHO5_SLOTCTL): also build boot-brownie-techo5.fit
#               (/init = initramfs/init-brownie, slot a on userdata + optional slot b on system_b)
#   GO          the Go toolchain, for the TECHO5 ramdisk's t5-sigverify (default: go)
#   T5_RETURN_FLOOR  the oldest 4.9 release the ramdisk may put back from a download, e.g. v1.0.113: the first with the return's
#               other half. Unset: t5-sigverify refuses every downloaded release (a kept 4.9 tree still works)
#   T5_KERNEL_ABI  the kernel ABI number written to /etc/t5-kernel-abi of the TECHO5 ramdisk (default 1, TODO(U12))
#   FLASH       0/empty (default) or 1: also build initramfs-flash.cpio.xz and boot-brownie-flash.fit
#   T5CONF_VOL  UBI volume that holds the config blob (default tee2; or system_b)
#   W           optional Kbuild warning level (e.g. W=1)
#   CROSS_COMPILE   default aarch64-linux-gnu-
set -euo pipefail
umask 022
unset KBUILD_OUTPUT KCONFIG_CONFIG

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../../../.." && pwd)
# shellcheck source=../../mainline/base.sh
. "$REPO/tools/linux/mainline/base.sh"

WORK=${WORK:-$HOME/techo5-mt8512-kbuild}
OUT=${OUT:-$WORK/out}
JOBS=${JOBS:-$(( $(nproc) / 2 ))}
[ "$JOBS" -ge 1 ] || JOBS=1
UBI_RW=${UBI_RW:-0}
UBI_PROD=${UBI_PROD:-0}
KCOMP=${KCOMP:-gzip}
case "$KCOMP" in none|gzip) ;; *) echo "invalid KCOMP=$KCOMP" >&2; exit 2 ;; esac
FLASH=${FLASH:-0}
T5CONF_VOL=${T5CONF_VOL:-tee2}
TECHO5=${TECHO5:-0}
TECHO5_SLOTCTL=${TECHO5_SLOTCTL:-}
T5_KERNEL_ABI=${T5_KERNEL_ABI:-1}
case "$T5_KERNEL_ABI" in ''|*[!0-9]*) echo "T5_KERNEL_ABI must be a number" >&2; exit 1;; esac
BUSYBOX=${BUSYBOX:-$REPO/inputs/busybox.static}
[ -f "$BUSYBOX" ] || BUSYBOX=$REPO/../techo5/inputs/busybox.static
case "$UBI_RW" in ""|0|1) ;; *) echo "invalid UBI_RW=$UBI_RW" >&2; exit 2 ;; esac
case "$UBI_PROD" in ""|0|1) ;; *) echo "invalid UBI_PROD=$UBI_PROD" >&2; exit 2 ;; esac
[ "$UBI_PROD" != 1 ] || [ "$FLASH" = 1 ] || { echo "UBI_PROD=1 needs FLASH=1" >&2; exit 2; }
case "$FLASH" in ""|0|1) ;; *) echo "invalid FLASH=$FLASH" >&2; exit 2 ;; esac
case "$T5CONF_VOL" in tee2|system_b) ;; *) echo "invalid T5CONF_VOL=$T5CONF_VOL (tee2 or system_b)" >&2; exit 2 ;; esac
case "$TECHO5" in ""|0|1) ;; *) echo "invalid TECHO5=$TECHO5" >&2; exit 2 ;; esac
[ "$TECHO5" != 1 ] || [ "$T5CONF_VOL" = tee2 ] || { echo "TECHO5=1 needs T5CONF_VOL=tee2 (system_b is slot b)" >&2; exit 2; }

# Brownie boot_a/boot_b volume ceiling: 50 LEBs * 0x3E000 (253,952 bytes) = 0xC1C000 (12,697,600 bytes).
BOOT_SLOT_LIMIT=$(( 0xC1C000 ))

KVER=$T5_MAINLINE_KVER
KSHA256=$T5_MAINLINE_KSHA256
export ARCH=arm64 CROSS_COMPILE=${CROSS_COMPILE:-aarch64-linux-gnu-}
MAKE_ARGS=()
[ -z "${W:-}" ] || MAKE_ARGS+=("W=$W")
export KBUILD_BUILD_USER=techo5 KBUILD_BUILD_HOST=mt8512-build
export KBUILD_BUILD_TIMESTAMP="2026-12-18 00:00:00 UTC"
export KBUILD_BUILD_VERSION=1
export LC_ALL=C TZ=UTC PYTHONDONTWRITEBYTECODE=1
EPOCH=$(date -u -d "${KBUILD_BUILD_TIMESTAMP% UTC}" +%s)
export SOURCE_DATE_EPOCH="$EPOCH"

mkdir -p "$WORK/cache" "$OUT"
WORK=$(cd "$WORK" && pwd)
OUT=$(cd "$OUT" && pwd)
CACHE=$WORK/cache

# 1. Kernel source: pinned linux-6.18.56 tarball
KTREE_EXTERNAL=${KTREE:+1}
if [ -z "${KTREE:-}" ]; then
	for cand in "$REPO/linux-$KVER.tar.xz" "$REPO/../techo5/linux-$KVER.tar.xz"; do
		if [ ! -f "$CACHE/linux-$KVER.tar.xz" ] && [ -f "$cand" ] &&
			echo "$KSHA256  $cand" | sha256sum -c --quiet - 2>/dev/null; then
			cp "$cand" "$CACHE/linux-$KVER.tar.xz"
		fi
	done
fi
t5_kbuild_prepare_tree "$WORK" "$CACHE" "$KVER" "$T5_MAINLINE_KURL" "$KSHA256"
if [ -n "$KTREE_EXTERNAL" ] && ! grep -q '^EXTRAVERSION =$' "$KTREE/Makefile"; then
	echo "$KTREE is not an unmodified EXTRAVERSION linux-$KVER tree" >&2
	exit 1
fi
grep -q '^EXTRAVERSION =$' "$KTREE/Makefile" || { echo "$KTREE/Makefile has non-empty EXTRAVERSION" >&2; exit 1; }

# 2. Patches (idempotent through a stamp) and device trees
PATCH_STAMP=$(cat "$HERE"/patches/*.patch | sha256sum | awk '{print $1}')
STAMP_FILE=$KTREE/.techo5-patches-stamp
if [ ! -f "$STAMP_FILE" ] || [ "$(cat "$STAMP_FILE")" != "$PATCH_STAMP" ]; then
	for p in "$HERE"/patches/*.patch; do
		patch -d "$KTREE" -p1 --forward --batch --fuzz=0 --no-backup-if-mismatch -s < "$p"
	done
	printf '%s\n' "$PATCH_STAMP" > "$STAMP_FILE"
fi
cp "$HERE"/dts/*.dtsi "$HERE"/dts/*.dts "$KTREE/arch/arm64/boot/dts/mediatek/"

# 3. Configuration: arm64 allnoconfig + upstream hardening.config + TECHO5 hardening + mt8512.config
cd "$KTREE"
export KCFLAGS="-ffile-prefix-map=$KTREE=. -fdebug-prefix-map=$KTREE=. -fmacro-prefix-map=$KTREE=."
export KAFLAGS="$KCFLAGS"
FRAG=$WORK/all.frag
cat kernel/configs/hardening.config "$REPO/tools/linux/mainline/hardening.config" "$HERE/mt8512.config" > "$FRAG"
if ! make -s "${MAKE_ARGS[@]}" allnoconfig KCONFIG_ALLCONFIG="$FRAG" > "$WORK/allnoconfig.log" 2>&1; then
	cat "$WORK/allnoconfig.log" >&2
	exit 1
fi
grep -v 'override: reassigning' "$WORK/allnoconfig.log" || true
make -s "${MAKE_ARGS[@]}" olddefconfig

# Every symbol in mt8512.config must have stuck, and zero loadable modules (=m) may exist.
python3 - .config "$HERE/mt8512.config" <<'PY'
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
mods = re.findall(r"^(CONFIG_[A-Za-z0-9_]+=m)$", cfg, re.M)
if mods:
    print("unexpected =m symbols:", ", ".join(mods), file=sys.stderr); bad = 1
if re.search(r"^CONFIG_MODULES=", cfg, re.M):
    print("CONFIG_MODULES must not be enabled", file=sys.stderr); bad = 1
sys.exit(bad)
PY

# Safety-critical and MT8512 SoC options verified explicitly on the final .config:
for sym in \
	CONFIG_COMMON_CLK_MT8512 \
	CONFIG_PINCTRL_MT8512 \
	CONFIG_REGULATOR_MT6395 \
	CONFIG_MTK_SOC_THERMAL \
	CONFIG_PM_GENERIC_DOMAINS \
	CONFIG_MTK_SCPSYS_PM_DOMAINS \
	CONFIG_SND_SOC_MT8512 \
	CONFIG_SND_SOC_MT8512_CODEC \
	CONFIG_SND_SOC_MT8512_BROWNIE \
	CONFIG_PANIC_ON_OOPS \
	CONFIG_PSTORE \
	CONFIG_PSTORE_CONSOLE \
	CONFIG_PSTORE_PMSG \
	CONFIG_PSTORE_RAM \
	CONFIG_SQUASHFS_ZLIB \
	CONFIG_SQUASHFS_LZ4 \
	CONFIG_SQUASHFS_XZ \
	CONFIG_SQUASHFS_ZSTD \
	CONFIG_BLK_DEV_LOOP \
	CONFIG_TMPFS_XATTR \
	CONFIG_MTD_OF_PARTS \
	CONFIG_MTD_UBI_TECHO5_LOCK_VTBL \
	CONFIG_RD_XZ \
	CONFIG_POSIX_TIMERS \
	CONFIG_COMPAT_32BIT_TIME \
	CONFIG_NETFILTER_XTABLES_COMPAT \
	CONFIG_UNIX98_PTYS \
	CONFIG_WATCHDOG_HANDLE_BOOT_ENABLED; do
	grep -qx "$sym=y" .config || { echo "build.sh: $sym must be =y in the final config" >&2; exit 1; }
done
grep -qx 'CONFIG_MTD_UBI_TECHO5_WRITABLE="userdata,system_b,boot_b"' .config || {
	echo "build.sh: CONFIG_MTD_UBI_TECHO5_WRITABLE did not stick" >&2
	exit 1
}
# R7 kernel safety asserts on the final .config (soak build: WL threshold 65536, no fastmap, BEB limit 20)
grep -qx 'CONFIG_MTD_UBI_WL_THRESHOLD=65536' .config || { echo "build.sh: CONFIG_MTD_UBI_WL_THRESHOLD must be 65536" >&2; exit 1; }
grep -qx 'CONFIG_MTD_UBI_BEB_LIMIT=20' .config || { echo "build.sh: CONFIG_MTD_UBI_BEB_LIMIT must be 20" >&2; exit 1; }
! grep -q '^CONFIG_MTD_UBI_FASTMAP=' .config || { echo "build.sh: CONFIG_MTD_UBI_FASTMAP must not be set" >&2; exit 1; }
# patch 0028 is applied in THIS tree: the MX35LF4G24AD entry (not the -Z4I8 one) has no PROG_PLANE_SELECT bit
python3 - drivers/mtd/nand/spi/macronix.c <<'PY' || { echo "build.sh: patch 0028 is not applied in the kernel tree" >&2; exit 1; }
import re, sys
s = open(sys.argv[1], encoding="utf-8").read()
i = s.index('SPINAND_INFO("MX35LF4G24AD",')
j = s.index('SPINAND_INFO(', i + 10)
entry = re.sub(r"/\*.*?\*/", "", s[i:j], flags=re.S)
sys.exit(1 if "SPINAND_HAS_PROG_PLANE_SELECT_BIT" in entry else 0)
PY
[ -f drivers/mtd/t5safety.c ] || { echo "build.sh: patch 0029 is not applied" >&2; exit 1; }
cp .config "$OUT/kernel.config"

KBUILD_ID=$({ echo "$KSHA256"; cat "$HERE"/patches/*.patch "$OUT/kernel.config"; } | sha256sum | cut -c1-8)
export KBUILD_BUILD_VERSION=$(( 16#$KBUILD_ID % 4000000000 + 1000 ))
python3 "$REPO/tools/linux/mainline/check_hardening.py" \
	--baseline "$HERE/hardening-baseline-brownie.json" \
	--upstream-hardening "$REPO/tools/linux/mainline/upstream-hardening-6.18.config" \
	--readme "$HERE/README.md" \
	--report "$OUT/hardening-report-brownie.txt" \
	"$OUT/kernel.config"

# 4. Kernel and device trees
# The model with clock (ganache) has its own trees; each FIT carries both and the loader picks by board name
DTBS=(mt8512-amazon-brownie.dtb mt8512-amazon-ganache.dtb)
{ [ "$UBI_RW" != 1 ] && [ "$UBI_PROD" != 1 ]; } || DTBS+=(mt8512-amazon-brownie-rw.dtb mt8512-amazon-ganache-rw.dtb)
[ "$UBI_RW" != 1 ] || DTBS+=(mt8512-amazon-brownie-ram-rw.dtb mt8512-amazon-ganache-ram-rw.dtb)
DT_TARGETS=()
for d in "${DTBS[@]}"; do DT_TARGETS+=("mediatek/$d"); done
nice -n 10 make -s "${MAKE_ARGS[@]}" -j"$JOBS" Image "${DT_TARGETS[@]}"
cp arch/arm64/boot/Image "$OUT/Image"
# R7: no DIAG code in the built kernel, and the 0029-0032 safety symbols are in it
if grep -E -q 't5_ladder|t5lg|t5nw|nandwt' System.map || LC_ALL=C grep -a -E -q 't5_ladder|t5lg|t5nw|nandwt' vmlinux; then
	echo "build.sh: DIAG symbols (t5_ladder, t5lg, t5nw, nandwt) found in the built kernel" >&2
	exit 1
fi
for sym in t5safety_fatal t5safety_is_fatal t5safety_set_bbt_loaded t5safety_bbt_loaded t5safety_count techo5_vol_protected; do
	grep -q " $sym\$" System.map || { echo "build.sh: 0029 symbol $sym missing from System.map" >&2; exit 1; }
done
for d in "${DTBS[@]}"; do cp "arch/arm64/boot/dts/mediatek/$d" "$OUT/$d"; done
make -s "${MAKE_ARGS[@]}" kernelrelease > /dev/null

esc() { printf '%s' "$1" | sed 's/[][\.*^$+?(){}|]/\\&/g'; }
bin_pat="/home/|$(esc "$WORK")|$(esc "$KTREE")"
if grep -aoE "$bin_pat" "$OUT/Image" | head -n 5 | grep -q .; then
	echo "FAIL: $OUT/Image contains host build path strings" >&2
	exit 1
fi

# 5. Device tree safety checks (fail the build on any violation)
python3 "$HERE/check-dts.py" "$OUT/mt8512-amazon-brownie.dtb"
python3 "$HERE/check-dts.py" --clock "$OUT/mt8512-amazon-ganache.dtb"
if [ "$UBI_RW" = 1 ] || [ "$UBI_PROD" = 1 ]; then
	python3 "$HERE/check-dts.py" --rw "$OUT/mt8512-amazon-brownie-rw.dtb"
	python3 "$HERE/check-dts.py" --clock --rw "$OUT/mt8512-amazon-ganache-rw.dtb"
fi
if [ "$UBI_RW" = 1 ]; then
	python3 "$HERE/check-dts.py" --rw --single-cpu "$OUT/mt8512-amazon-brownie-ram-rw.dtb"
	python3 "$HERE/check-dts.py" --clock --rw --single-cpu "$OUT/mt8512-amazon-ganache-ram-rw.dtb"
fi

# 6. Initramfs: syntax check, BusyBox applet check, MT7663 firmware + bench init. No keys, no credentials.
cpio_xz() {
	local dir=$1 out=$2
	find "$dir" -type d ! -path "$dir/root" ! -path "$dir/root/*" -exec chmod 0755 {} +
	find "$dir" -exec touch -h -d "@$EPOCH" {} +
	( cd "$dir"; find . | LC_ALL=C sort | cpio --quiet -o -H newc --reproducible -R 0:0 ) | xz --check=crc32 --lzma2=preset=9e,dict=8MiB -T1 > "$out"
}
[ -f "$BUSYBOX" ] || { echo "missing static busybox (set BUSYBOX=...)" >&2; exit 1; }

INITRAMFS_SCRIPTS=(
	"$HERE/initramfs/init"
	"$HERE/initramfs/init-flash"
	"$HERE/initramfs/init-brownie"
	"$HERE/initramfs/t5-flash"
	"$HERE/initramfs/bench-net"
	"$HERE/initramfs/udhcpc.script"
)
for sc in "${INITRAMFS_SCRIPTS[@]}"; do
	sh -n "$sc"
	if command -v qemu-arm >/dev/null 2>&1; then
		qemu-arm "$BUSYBOX" sh -n "$sc"
	fi
done

python3 - "$BUSYBOX" "${INITRAMFS_SCRIPTS[@]}" <<'PY'
import re, shutil, subprocess, sys

bb_path = sys.argv[1]
scripts = sys.argv[2:]

qemu = shutil.which("qemu-arm")
if qemu:
    out = subprocess.check_output([qemu, bb_path, "--list"], text=True)
    applets = {line.strip() for line in out.splitlines() if line.strip()}
    method = "qemu-arm --list"
else:
    data = open(bb_path, "rb").read()
    idx = data.find(b"[\x00[[\x00")
    if idx < 0:
        sys.exit(f"FAIL: qemu-arm not found and applet table not located in {bb_path}")
    end = data.find(b"\x00\x00", idx)
    if end < 0:
        sys.exit(f"FAIL: malformed applet table in {bb_path}")
    applets = {s.decode("ascii", errors="strict") for s in data[idx:end].split(b"\x00") if s}
    method = "ELF .rodata applet_names"

if len(applets) < 50:
    sys.exit(f"FAIL: suspiciously small BusyBox applet list ({len(applets)} via {method})")

required = {
    "[", "awk", "basename", "cat", "chmod", "cp", "cut", "dd", "dmesg", "grep",
    "head", "hostname", "ip", "kill", "ls", "mkdir", "mktemp", "mount", "mv",
    "pidof", "printf", "readlink", "reboot", "rm", "sed", "setsid", "sh",
    "sha256sum", "sleep", "switch_root", "sync", "tail", "tar", "tr", "udhcpc",
    "umount", "uname", "wc",
}

for sc in scripts:
    for lineno, raw in enumerate(open(sc, encoding="utf-8"), 1):
        code = raw.split("#", 1)[0]
        if re.search(r"\bcttyhack\b", code):
            sys.exit(f"FAIL: {sc}:{lineno} references cttyhack (absent from {bb_path})")
        for m in re.finditer(r"(?:/bin/busybox|\$BB)\s+([a-z0-9_\[\]-]+)", code):
            app = m.group(1)
            if not app.startswith("-"):
                required.add(app)

missing = sorted(required - applets)
if missing:
    sys.exit(f"FAIL: {bb_path} lacks required initramfs applets: {', '.join(missing)}")
print(f"busybox applet check: OK ({len(required)} required applets present in {len(applets)}-applet binary via {method})")
PY

R=$WORK/ramdisk
rm -rf "$R"
mkdir -p -m 0755 "$R/bin" "$R/sbin" "$R/dev" "$R/proc" "$R/sys" "$R/tmp" "$R/run" "$R/lib/firmware"
cp "$BUSYBOX" "$R/bin/busybox" && chmod 0755 "$R/bin/busybox"
sed 's/\r$//' "$HERE/initramfs/init" > "$R/init" && chmod 0755 "$R/init"
cp "$HERE/initramfs/SOURCES" "$R/SOURCES" && chmod 0644 "$R/SOURCES"

# Reuse shared MT8519 bench-net static aarch64 dropbearmulti + wpa_supplicant builder so pre-seeded
# bench-net-bin/.stamp hashes match byte-for-byte in offline builds.
NETBIN=$WORK/bench-net-bin
"$REPO/tools/linux/mt8519/kernel/bench-net/build-bench-net.sh" "$NETBIN" "$CACHE"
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
t5_kbuild_stage_firmware "$CACHE" "$T5_MT7663_FW_TAG" "$T5_MT7663_FW_URL" "$T5_MT7663_FW_FILES" \
	"LICENCE.mediatek mediatek/mt7663_n9_v3.bin mediatek/mt7663pr2h.bin" "$FWSTAGE"
( cd "$FWSTAGE" && find . -type f | while read -r f; do install -D -m 0644 "$f" "$R/lib/firmware/${f#./}"; done )
cpio_xz "$R" "$OUT/initramfs.cpio.xz"
if [ "$UBI_RW" = 1 ]; then
	RRW=$WORK/ramdisk-rw
	rm -rf "$RRW"
	cp -a "$R" "$RRW"
	printf '1\n' > "$RRW/etc/t5-ubi-rw" && chmod 0644 "$RRW/etc/t5-ubi-rw"
	cpio_xz "$RRW" "$OUT/initramfs-rw.cpio.xz"
fi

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
		[ "$UBI_PROD" = 1 ] || { echo "TECHO5=1 needs UBI_PROD=1" >&2; exit 1; }
		[ -f "$TECHO5_SLOTCTL" ] || { echo "TECHO5=1: set TECHO5_SLOTCTL to techo5-dot's tools/linux/rootfs/usr/local/sbin/slotctl" >&2; exit 1; }
		RFT=$WORK/ramdisk-techo5
		rm -rf "$RFT"
		cp -a "$RFP" "$RFT"
		mv "$RFT/init" "$RFT/init.rescue"
		sed 's/\r$//' "$HERE/initramfs/init-brownie" > "$RFT/init" && chmod 0755 "$RFT/init"
		# the boot_b writer is t5-ubiattach under another name (it picks its mode from argv[0])
		ln -sf t5-ubiattach "$RFT/sbin/t5-ubiwrite"
		sed 's/\r$//' "$TECHO5_SLOTCTL" > "$RFT/sbin/slotctl" && chmod 0755 "$RFT/sbin/slotctl"
		# checks a downloaded 4.9 system before slot a is emptied (init-brownie, rp_auth_signed)
		case "${T5_RETURN_FLOOR:-}" in
		'') echo "note: T5_RETURN_FLOOR is not set: this ramdisk refuses a downloaded way back" >&2;;
		*) printf '%s\n' "$T5_RETURN_FLOOR" | grep -Eqx 'v[0-9]+\.[0-9]+\.[0-9]+' || { echo "T5_RETURN_FLOOR must read like v1.0.113" >&2; exit 1; };;
		esac
		(cd "$REPO/echod" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 "${GO:-go}" build -trimpath -buildvcs=false \
			-ldflags "-s -w -buildid= -X main.floor=${T5_RETURN_FLOOR:-}" -o "$RFT/sbin/t5-sigverify" ./cmd/t5-sigverify)
		mkdir -p "$RFT/data" "$RFT/newroot"
		# The kernel ABI number the init's identity check and slotctl compare with a slot's minimum (design 6.2).
		# TODO(U12): no source of truth exists yet (the kernel-update tool owns the ABI rule); until then it is this
		# variable, and it must be raised with the kernel change that raises the ABI.
		printf 'T5_KERNEL_ABI=%s\n' "$T5_KERNEL_ABI" > "$RFT/etc/t5-kernel-abi"
		cpio_xz "$RFT" "$OUT/initramfs-techo5.cpio.xz"
	fi
fi

# 7. Boot FITs (mkfit.py enforces Image end <= 0x41000000 and FIT size <= 0xC1C000)
check_fit_margin() {
	local fit=$1 sz margin
	sz=$(stat -c %s "$fit")
	margin=$(( BOOT_SLOT_LIMIT - sz ))
	printf '%s: %d bytes (boot_b 0xC1C000 margin: %d bytes / %d KiB)\n' \
		"$(basename "$fit")" "$sz" "$margin" "$(( margin / 1024 ))"
	if [ "$margin" -lt 0 ]; then
		echo "FAIL: $(basename "$fit") exceeds 0xC1C000 boot_b limit by $((-margin)) bytes" >&2
		exit 1
	fi
	[ "$margin" -ge 4096 ] || echo "WARNING: $(basename "$fit") boot_b margin under 4 KiB" >&2
}

python3 "$HERE/mkfit.py" --kernel-compression "$KCOMP" --image "$OUT/Image" --dtb "$OUT/mt8512-amazon-brownie.dtb" --clock-dtb "$OUT/mt8512-amazon-ganache.dtb" \
	--ramdisk "$OUT/initramfs.cpio.xz" --epoch "$EPOCH" --out "$OUT/boot-brownie.fit"
python3 "$HERE/check-dts.py" --clock --fit "$OUT/boot-brownie.fit"
check_fit_margin "$OUT/boot-brownie.fit"

if [ "$UBI_RW" = 1 ]; then
	python3 "$HERE/mkfit.py" --kernel-compression "$KCOMP" --image "$OUT/Image" --dtb "$OUT/mt8512-amazon-brownie-ram-rw.dtb" --clock-dtb "$OUT/mt8512-amazon-ganache-ram-rw.dtb" \
		--ramdisk "$OUT/initramfs-rw.cpio.xz" --epoch "$EPOCH" --out "$OUT/boot-brownie-rw-RAM-ONLY.fit"
	python3 "$HERE/check-dts.py" --rw --single-cpu --clock --fit "$OUT/boot-brownie-rw-RAM-ONLY.fit"
	check_fit_margin "$OUT/boot-brownie-rw-RAM-ONLY.fit"
fi
if [ "$FLASH" = 1 ]; then
	python3 "$HERE/mkfit.py" --kernel-compression "$KCOMP" --image "$OUT/Image" --dtb "$OUT/mt8512-amazon-brownie.dtb" --clock-dtb "$OUT/mt8512-amazon-ganache.dtb" \
		--ramdisk "$OUT/initramfs-flash.cpio.xz" --epoch "$EPOCH" --out "$OUT/boot-brownie-flash.fit"
	python3 "$HERE/check-dts.py" --clock --fit "$OUT/boot-brownie-flash.fit"
	check_fit_margin "$OUT/boot-brownie-flash.fit"
	if [ "$UBI_RW" = 1 ]; then
		python3 "$HERE/mkfit.py" --kernel-compression "$KCOMP" --image "$OUT/Image" --dtb "$OUT/mt8512-amazon-brownie-ram-rw.dtb" --clock-dtb "$OUT/mt8512-amazon-ganache-ram-rw.dtb" \
			--ramdisk "$OUT/initramfs-flash-rw.cpio.xz" --epoch "$EPOCH" --out "$OUT/boot-brownie-flash-rw-RAM-ONLY.fit"
		python3 "$HERE/check-dts.py" --rw --single-cpu --clock --fit "$OUT/boot-brownie-flash-rw-RAM-ONLY.fit"
		check_fit_margin "$OUT/boot-brownie-flash-rw-RAM-ONLY.fit"
	fi
	if [ "$UBI_PROD" = 1 ]; then
		python3 "$HERE/mkfit.py" --kernel-compression "$KCOMP" --image "$OUT/Image" --dtb "$OUT/mt8512-amazon-brownie-rw.dtb" --clock-dtb "$OUT/mt8512-amazon-ganache-rw.dtb" \
			--ramdisk "$OUT/initramfs-flash-prod.cpio.xz" --epoch "$EPOCH" --out "$OUT/boot-brownie-flash-prod.fit"
		python3 "$HERE/check-dts.py" --rw --clock --fit "$OUT/boot-brownie-flash-prod.fit"
		check_fit_margin "$OUT/boot-brownie-flash-prod.fit"
	fi
	if [ "$TECHO5" = 1 ]; then
		python3 "$HERE/mkfit.py" --kernel-compression "$KCOMP" --image "$OUT/Image" --dtb "$OUT/mt8512-amazon-brownie-rw.dtb" --clock-dtb "$OUT/mt8512-amazon-ganache-rw.dtb" \
			--ramdisk "$OUT/initramfs-techo5.cpio.xz" --epoch "$EPOCH" --out "$OUT/boot-brownie-techo5.fit"
		python3 "$HERE/check-dts.py" --rw --clock --fit "$OUT/boot-brownie-techo5.fit"
		check_fit_margin "$OUT/boot-brownie-techo5.fit"
	fi
fi

# 8. Reproducible GPL source tarball (verified free of host paths, stamp files, and build artifacts)
# Run t5_kbuild_pack_source standalone (never on the LHS of ||) so set -e stays active inside base.sh.
SRCNAME=linux-$KVER-techo5-mt8512
SAVED_STAMP=
restore_stamp() {
	[ -z "${SAVED_STAMP:-}" ] || printf '%s\n' "$SAVED_STAMP" > "$STAMP_FILE"
}
if [ -f "$STAMP_FILE" ]; then
	SAVED_STAMP=$(cat "$STAMP_FILE")
	trap restore_stamp EXIT
	rm -f "$STAMP_FILE"
fi
t5_kbuild_pack_source "$KTREE" "$WORK" "$CACHE" "$OUT" "$SRCNAME" "techo5-mt8512.config" "$KVER" "$T5_MAINLINE_KURL" "$KSHA256"
restore_stamp
SAVED_STAMP=
trap - EXIT
if [ "$(tar -tJf "$OUT/$SRCNAME-source.tar.xz" | { grep -c 'techo5-patches-stamp' || true; })" -ne 0 ]; then
	echo "FAIL: $OUT/$SRCNAME-source.tar.xz contains .techo5-patches-stamp" >&2
	exit 1
fi

# Final hardening & output-directory host-path scan
python3 "$REPO/tools/linux/mainline/check_hardening.py" \
	--baseline "$HERE/hardening-baseline-brownie.json" \
	--upstream-hardening "$REPO/tools/linux/mainline/upstream-hardening-6.18.config" \
	--readme "$HERE/README.md" \
	--scan-dir "$OUT" \
	--report "$OUT/hardening-report-brownie.txt" \
	"$OUT/kernel.config"

cd "$OUT"
FILES=(Image mt8512-amazon-brownie.dtb mt8512-amazon-ganache.dtb initramfs.cpio.xz boot-brownie.fit kernel.config hardening-report-brownie.txt "$SRCNAME-source.tar.xz")
[ "$UBI_RW" != 1 ] || FILES+=(mt8512-amazon-brownie-rw.dtb mt8512-amazon-ganache-rw.dtb mt8512-amazon-brownie-ram-rw.dtb mt8512-amazon-ganache-ram-rw.dtb initramfs-rw.cpio.xz boot-brownie-rw-RAM-ONLY.fit)
[ "$UBI_RW" != 1 ] || [ "$FLASH" != 1 ] || FILES+=(initramfs-flash-rw.cpio.xz boot-brownie-flash-rw-RAM-ONLY.fit)
[ "$UBI_PROD" != 1 ] || { [ "$UBI_RW" = 1 ] || FILES+=(mt8512-amazon-brownie-rw.dtb mt8512-amazon-ganache-rw.dtb); FILES+=(initramfs-flash-prod.cpio.xz boot-brownie-flash-prod.fit); }
[ "$FLASH" != 1 ] || FILES+=(initramfs-flash.cpio.xz boot-brownie-flash.fit)
[ "$TECHO5" != 1 ] || FILES+=(initramfs-techo5.cpio.xz boot-brownie-techo5.fit)
sha256sum "${FILES[@]}" > SHA256SUMS
cat SHA256SUMS
