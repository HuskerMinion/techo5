#!/bin/bash
# SPDX-License-Identifier: MIT
#
# build.sh: build TECHO5's mainline kernel (linux-6.18.56) for MediaTek MT8163
# boards ("rook" Echo Spot 1st gen, "cronos" Echo Show 5 2nd gen, "crown" Echo
# Show 8 1st gen, and "checkers" Echo Show 5 1st gen) from the kernel.org
# tarball, the numbered patches in patches/, the device trees in dts/,
# kernel/configs/hardening.config, and mt8163.config (+ mt8163-show.config on
# Show boards), verify the per-board hardening baseline, pack Android boot
# images (v0), optionally build Stage M0's out-of-tree MT7668 Wi-Fi module
# (mt76x8_wlan.ko) on Show boards, package the GPL source tarball, and prove
# byte-for-byte reproducibility by rebuilding from the source tarball alone.
#
# Usage:
#   tools/linux/mt8163/kernel/build.sh
#   BOARD=cronos LLVM=1 BENCH=1 tools/linux/mt8163/kernel/build.sh
#
# Environment:
#   BOARD           target MT8163 board: rook (default), cronos, crown, or checkers
#   WORK            work directory (default ~/techo5-mt8163-kbuild-$BOARD)
#   OUT             output directory (default $WORK/out)
#   KTREE           use an already unpacked linux-6.18.56 tree (pristine or previously set up
#                   by this script; patching is idempotent)
#   JOBS            parallel make jobs (default: nproc)
#   BENCH           0/empty (default) or 1: when 1, also pack boot-$BOARD-bench.img with
#                   bench/init and busybox (one-shot trial initramfs). On Show boards this is a
#                   first-boot trial image with its own kernel (mt8163-trial-show.config: no
#                   sound), its own MT7668 module and trial DTBs (eMMC at 52 MHz high speed)
#   SYSTEM          0/empty (default) or 1 (requires BENCH=1): the bench/trial ramdisk also
#                   carries /system-mode and /lib/sysinit-lib.sh, so after the restore-first the trial
#                   boots the FULL system from /store/slots/618 (bench/init, system mode); the image is
#                   boot-$BOARD-bench-system.img. On the Echo Spot (BOARD=rook) it is the release kernel
#                   with bench/init-rook in system mode (no restore-first: the Spot's trial runs from
#                   recovery), /board, and no FPGA bitstream (the unit's own copy in /data is used).
#                   BOARD=cronos, checkers, crown and rook release images always carry the real release init
#                   (sysinit/init) instead of an empty ramdisk.
#   SPEAKER_TRIAL   0/empty (default) or 1 (requires BENCH=1, BOARD=cronos, checkers or crown): also
#                   pack boot-cronos-bench-speaker.img, the speaker trial S1 (NOTES-CRONOS-SPEAKER.md):
#                   the trial DTBs keep /sound amzn,dac-codec (pack.py --trial-speaker), the ramdisk
#                   carries /speaker-trial and the MAX98396 module at /lib/speaker (outside the modules
#                   tree, loaded only by bench/init's insmod, which sets the amplifier to its minimum
#                   first). With SYSTEM=1 the system image carries the same (speaker trial S3): its init
#                   sets the amplifier to its minimum, read back, and starts the system only if that holds,
#                   so the daemon never meets the amplifier at its power-on defaults.
#                   That is cronos, around the MAX98396. checkers and crown (RT5616 codec, amplifier on GPIO35): only
#                   boot-$BOARD-bench-speaker.img, whose /lib/speaker holds the codec's modules, a read-only
#                   probe module, speaker-check and its tone (bench/speaker); its system image stays capture only.
#   BUSYBOX         static busybox for BENCH=1 (default: inputs/busybox.static, Alpine armv7)
#   AMZSRC          optional Amazon unpacked p/ tree for BOARD=cronos MT7668 mt76x8_wlan.ko build
#   AMZ_TARBALL     Amazon GPL tarball basename recorded in the MT7668 module manifest
#   VERIFY_REBUILD  when 1 (default), rebuild from the generated source tarball alone and
#                   compare SHA-256 hashes; set to 0 only to skip the second compile locally
#   SCREEN_TRIAL    0/empty (default) or 1 (requires BENCH=1, BOARD=rook): also build
#                   boot-rook-bench-screen.img, the bench image with a kernel of its own: the release
#                   configuration plus the pin report and the display start recorder, with the full DSI reset and
#                   the late display mutex switchable at run time (patches 0120, 0133-0135, 0140). These patches
#                   are in the whole tree of such a build, so its boot-rook.img and source are renamed to
#                   not-for-release-*, and check-source.py refuses that source.
#   DIAG            0/empty (default) or 1 (requires BENCH=1): also build boot-$BOARD-bench-diag.img,
#                   which compiles out mediatek-drm and the panel driver so the bootloader's lit
#                   scanout stays untouched and a pinned banner + text console are painted on it
#   LLVM            0/empty (default GCC build) or 1 (Clang + LLD 21.1.8 build with CONFIG_CFI
#                   and CONFIG_KSTACK_ERASE promoted from WAIVED to PASS)
#   W               optional Kbuild warning level (e.g. W=1)
#   DISTCC          0/empty (default) or 1 (requires LLVM=1): compile the kernel's C files on the
#                   hosts in DISTCC_HOSTS (required, e.g. "@buildhost/32", distcc over SSH) through
#                   distcc-clang; preprocessing, linking, host tools and the MT7668 module (Amazon
#                   source) stay on this machine. DISTCC_JOBS sets make -j (default 48).
#   CROSS_COMPILE   default aarch64-linux-gnu-
set -euo pipefail
umask 022

BOARD=${BOARD:-rook}
case "$BOARD" in
rook|cronos|crown|checkers) ;;
*)
	echo "invalid BOARD=${BOARD} (expected rook, cronos, crown, or checkers)" >&2
	exit 2
	;;
esac

case "${BENCH:-0}" in
""|0|1) ;;
*)
	echo "invalid BENCH=${BENCH} (expected empty, 0, or 1)" >&2
	exit 2
	;;
esac

case "${DIAG:-0}" in
""|0) ;;
1)
	if [ "${BENCH:-0}" != 1 ]; then
		echo "DIAG=1 requires BENCH=1" >&2
		exit 2
	fi
	;;
*)
	echo "invalid DIAG=${DIAG} (expected empty, 0, or 1)" >&2
	exit 2
	;;
esac

case "${SCREEN_TRIAL:-0}" in
0) ;;
1)
	if [ "${BENCH:-0}" != 1 ] || [ "$BOARD" != rook ] || [ "${DIAG:-0}" = 1 ]; then
		echo "SCREEN_TRIAL=1 requires BENCH=1 and BOARD=rook, without DIAG=1" >&2
		exit 2
	fi
	;;
*)
	echo "invalid SCREEN_TRIAL=${SCREEN_TRIAL} (expected empty, 0, or 1)" >&2
	exit 2
	;;
esac
case "${SPEAKER_TRIAL:-0}" in
""|0) ;;
1)
	if [ "${BENCH:-0}" != 1 ] || { [ "$BOARD" != cronos ] && [ "$BOARD" != checkers ] && [ "$BOARD" != crown ]; }; then
		echo "SPEAKER_TRIAL=1 requires BENCH=1 and BOARD=cronos, checkers or crown" >&2
		exit 2
	fi
	;;
*)
	echo "invalid SPEAKER_TRIAL=${SPEAKER_TRIAL} (expected empty, 0, or 1)" >&2
	exit 2
	;;
esac

case "${SYSTEM:-0}" in
""|0) ;;
1)
	if [ "${BENCH:-0}" != 1 ]; then
		echo "SYSTEM=1 requires BENCH=1" >&2
		exit 2
	fi
	;;
*)
	echo "invalid SYSTEM=${SYSTEM} (expected empty, 0, or 1)" >&2
	exit 2
	;;
esac

case "${LLVM:-0}" in
""|0|1) ;;
*)
	echo "invalid LLVM=${LLVM} (expected empty, 0, or 1)" >&2
	exit 2
	;;
esac
USE_LLVM=0
if [ "${LLVM:-0}" = 1 ]; then
	USE_LLVM=1
fi

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../../../.." && pwd)
if [ "$USE_LLVM" = 1 ]; then
	WORK=${WORK:-$HOME/techo5-mt8163-$BOARD-llvm-kbuild}
	BASELINE=$HERE/hardening-baseline-$BOARD-llvm.json
elif [ "$BOARD" = rook ]; then
	WORK=${WORK:-$HOME/techo5-mt8163-kbuild}
	BASELINE=$HERE/hardening-baseline-$BOARD.json
else
	WORK=${WORK:-$HOME/techo5-mt8163-$BOARD-kbuild}
	BASELINE=$HERE/hardening-baseline-$BOARD.json
fi
OUT=${OUT:-$WORK/out}
JOBS=${JOBS:-$(nproc)}
BUSYBOX=${BUSYBOX:-$REPO/inputs/busybox.static}
VERIFY_REBUILD=${VERIFY_REBUILD:-1}
REPORT_NAME=hardening-report-$BOARD.txt

CRONOS_DTBS=(
	mt8163-amazon-cronos-proto.dtb
	mt8163-amazon-cronos-hvt.dtb
	mt8163-amazon-cronos-evt.dtb
	mt8163-amazon-cronos-dvt.dtb
	mt8163-amazon-cronos-v3.1.dtb
	mt8163-amazon-cronos-v3.2.dtb
	mt8163-amazon-cronos-v3.3.dtb
	mt8163-amazon-cronos.dtb
	mt8163-amazon-cronos-v4.1.dtb
	mt8163-amazon-cronos-v4.2.dtb
	mt8163-amazon-cronos-v4.3.dtb
)

CROWN_DTBS=(
	mt8163-amazon-crown-proto.dtb
	mt8163-amazon-crown-evt.dtb
	mt8163-amazon-crown-evt-1.1.dtb
	mt8163-amazon-crown-dvt.dtb
	mt8163-amazon-crown.dtb
)

CHECKERS_DTBS=(
	mt8163-amazon-checkers-proto.dtb
	mt8163-amazon-checkers-hvt.dtb
	mt8163-amazon-checkers-evt.dtb
	mt8163-amazon-checkers-dvt.dtb
	mt8163-amazon-checkers.dtb
)

KVER=6.18.56
KVER_MAJ=${KVER%%.*}
KVER_REST=${KVER#*.}
KVER_MIN=${KVER_REST%%.*}
KVER_SUB=${KVER##*.}
KURL=https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-$KVER.tar.xz
KSHA256=4633bbda2ab95eaf2a7af4041236451d6759c72e6946265531af4b3aacefbf89

export ARCH=arm64 CROSS_COMPILE=${CROSS_COMPILE:-aarch64-linux-gnu-}
MAKE_ARGS=()
if [ "$USE_LLVM" = 1 ]; then
	export LLVM=1
	MAKE_ARGS+=(LLVM=1)
else
	unset LLVM || true
fi
if [ "$USE_LLVM" = 1 ]; then
	STRIP_KO=(llvm-strip --strip-debug)
else
	STRIP_KO=("${CROSS_COMPILE}strip" --strip-debug)
fi
if [ -n "${W:-}" ]; then
	MAKE_ARGS+=("W=$W")
fi
if [ "${DISTCC:-0}" = 1 ]; then
	[ "$USE_LLVM" = 1 ] || { echo "DISTCC=1 requires LLVM=1" >&2; exit 1; }
	command -v distcc >/dev/null || { echo "DISTCC=1: distcc is not installed" >&2; exit 1; }
	[ -n "${DISTCC_HOSTS:-}" ] || { echo "DISTCC=1: set DISTCC_HOSTS (e.g. @buildhost/32)" >&2; exit 1; }
	export DISTCC_HOSTS
	export DISTCC_SSH=${DISTCC_SSH:-$HERE/distcc-ssh}
	# Only the kernel's own compiles go through distcc; build-modules.sh (Amazon's MT7668
	# source) gets no CC override and compiles locally.
	MAKE_ARGS+=("CC=$HERE/distcc-clang")
	JOBS=${DISTCC_JOBS:-48}
fi
export KBUILD_BUILD_USER=techo5 KBUILD_BUILD_HOST=mt8163-build
# Fixed timestamp for reproducible builds; bump whenever patches, DTS, or config change.
export KBUILD_BUILD_TIMESTAMP="2026-12-12 10:00:00 UTC"
# The "#N" of /proc/version and `uname -v` is a build id: a number made from a hash of what the kernel is
# built from (source tarball hash, board, compiler family, every patch, the FINAL .config
# (every fragment merged, whichever variant this is) and, for the cronos, checkers and crown Wi-Fi module, the
# Amazon MT7668 source tree), so it is the same for the same inputs and differs exactly when the kernel or its modules
# do. Two 6.18 builds share the release string and CONFIG_MODVERSIONS is off, so this is what tells a slot's
# modules which kernel they belong to (etc/techo5/kernel-build, checked by the release init, the updater and
# deploy-rootfs.sh). The device trees are not in it: they change only the DTBs, never the kernel or its
# modules, and every board's trees are here, so a change to one board's tree would otherwise give every
# board's kernel a new id and part its modules from it. 1 is the old fixed value of kernels built before
# this; ids start at 1000. The id is also
# written into the source tarball (techo5-kernel-build), which rebuild-from-source.sh uses: the tarball has
# neither the patches nor the Amazon source to hash.
kernel_build_id() { # <final .config>
	local h amz=${AMZSRC:-}
	[ -n "$amz" ] || amz=$REPO/build/refs/amz-mt7668/p
	h=$({
		echo "$KSHA256 $BOARD llvm=$USE_LLVM"
		cat "${PATCHES[@]}" "$1"
		if { [ "$BOARD" = cronos ] || [ "$BOARD" = checkers ] || [ "$BOARD" = crown ]; } && [ -d "$amz" ]; then
			(cd "$amz" && find . -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum)
		fi
	} | sha256sum | cut -c1-8)
	echo $((16#$h % 4000000000 + 1000))
}
# Set again, from the final .config, before every kernel compile; 1 until a configuration exists.
export KBUILD_BUILD_VERSION=1
export LC_ALL=C TZ=UTC PYTHONDONTWRITEBYTECODE=1
EPOCH=$(date -u -d "${KBUILD_BUILD_TIMESTAMP% UTC}" +%s)
export SOURCE_DATE_EPOCH="$EPOCH"

mkdir -p "$WORK/cache" "$OUT"
WORK=$(cd "$WORK" && pwd)
OUT=$(cd "$OUT" && pwd)
CACHE=$WORK/cache

fetch() {
	local url=$1 dest=$2 sum=$3 cand
	if [ -f "$dest" ] && ! echo "$sum  $dest" | sha256sum -c --quiet - 2>/dev/null; then
		rm -f "$dest"
	fi
	if [ ! -f "$dest" ]; then
		for cand in "$REPO/linux-$KVER.tar.xz" "$REPO/../techo5/linux-$KVER.tar.xz"; do
			if [ -f "$cand" ] && echo "$sum  $cand" | sha256sum -c --quiet - 2>/dev/null; then
				cp "$cand" "$dest.part"
				mv "$dest.part" "$dest"
				break
			fi
		done
	fi
	if [ ! -f "$dest" ]; then
		curl -fL --retry 3 -o "$dest.part" "$url"
		mv "$dest.part" "$dest"
	fi
	echo "$sum  $dest" | sha256sum -c --quiet -
}

cpio_gz() {
	local dir=$1 out=$2
	find "$dir" -type d -exec chmod 0755 {} +
	find "$dir" -exec touch -h -d "@$EPOCH" {} +
	(
		cd "$dir"
		find . | LC_ALL=C sort | cpio --quiet -o -H newc --reproducible -R 0:0
	) | gzip -n -9 > "$out"
}

busybox_in() {
	local dest=$1
	[ -f "$BUSYBOX" ] || { echo "missing static busybox at $BUSYBOX (set BUSYBOX=...)" >&2; exit 1; }
	cp "$BUSYBOX" "$dest/bin/busybox"
	chmod 0755 "$dest/bin/busybox"
	cat > "$dest/SOURCES" <<'EOF'
This MT8163 mainline trial initramfs contains busybox (GPL-2.0-only, static
Alpine Linux armv7 build) and, on Echo Show trial builds, mt76x8_wlan.ko
(GPL-2.0, built from Amazon's MT7668 source via tools/linux/mainline/mt7668/).
Exact sources and TECHO5 build scripts are at https://github.com/HuskerMinion/TECHO5.
EOF
	chmod 0644 "$dest/SOURCES"
}

# system_release_ramdisk DIR: the release initramfs of cronos, checkers, crown and rook: busybox, sysinit/init, the shared
# library and the board name. No modules (the slot carries them), no firmware, no keys, no shell.
system_release_ramdisk() {
	local B=$1
	mkdir -p -m 0755 "$B/bin" "$B/lib" "$B/dev" "$B/proc" "$B/sys" "$B/run" "$B/tmp" "$B/store" "$B/data" "$B/newroot"
	busybox_in "$B"
	sed 's/\r$//' "$HERE/sysinit/init" > "$B/init" && chmod 0755 "$B/init"
	sed 's/\r$//' "$HERE/sysinit/sysinit-lib.sh" > "$B/lib/sysinit-lib.sh" && chmod 0644 "$B/lib/sysinit-lib.sh"
	printf '%s\n' "$BOARD" > "$B/board"
	chmod 0644 "$B/board"
}

# 1. Kernel source
if [ -n "${KTREE:-}" ]; then
	KTREE=$(cd "$KTREE" && pwd)
	if ! grep -q "^VERSION = ${KVER_MAJ}$" "$KTREE/Makefile" ||
		! grep -q "^PATCHLEVEL = ${KVER_MIN}$" "$KTREE/Makefile" ||
		! grep -q "^SUBLEVEL = ${KVER_SUB}$" "$KTREE/Makefile" ||
		! grep -q "^EXTRAVERSION =$" "$KTREE/Makefile"; then
		echo "$KTREE is not vanilla linux-$KVER" >&2
		exit 1
	fi
else
	fetch "$KURL" "$CACHE/linux-$KVER.tar.xz" "$KSHA256"
	KTREE=$WORK/linux-$KVER
	rm -rf "$KTREE"
	tar -C "$WORK" -xJf "$CACHE/linux-$KVER.tar.xz"
fi

# 2. Apply numbered patches (idempotent via patch-stack stamp when reusing KTREE) and copy DTS files
PATCHES=("$HERE"/patches/00*.patch "$HERE"/patches/0100-*.patch)
if [ "$BOARD" = rook ]; then
	PATCHES+=("$HERE"/patches/011*.patch)
fi
if [ "$BOARD" = rook ] && [ "${DIAG:-0}" = 1 ]; then
	# The pin report (off unless mt8163-diag-rook.config turns it on). Only a DIAG=1 build has it, so a release
	# build's patches and build id are unchanged.
	PATCHES+=("$HERE"/patches/012*.patch)
fi
# Trial code of checkers and crown (the pin report, the FPGA reload, the display start recorder): never in the release tree or
# its source. Step 9 patches it in after both are made, right before the trial kernel.
TRIAL_PATCHES_LATE=()
if [ "$BOARD" = checkers ]; then
	# The RT5616's line-out as Amazon's 4.9 sets it up here (amzn,differential-lineout on the codec node), the
	# microphones after a muted start, and the display's mutex and DSI reset.
	PATCHES+=("$HERE"/patches/013[0134]-*.patch)
	TRIAL_PATCHES_LATE=("$HERE"/patches/0120-*.patch "$HERE"/patches/0132-*.patch "$HERE"/patches/0135-*.patch)
fi
if [ "$BOARD" = crown ]; then
	# The microphones after a muted start (the same latch and enable line, GPIO 46, as checkers), and the display's
	# mutex and DSI reset, which are in the MT8163's display driver whatever the panel. The touch axes. And the
	# RT5616's GPIO1, high while the line-out plays (amzn,lineout-amp-gpio1 on the codec node).
	# The panel supply's tablet mode (ti,tablet-mode on the TPS65132 node), and the full DSI porches for the panels
	# with a continuous clock (st_inx, st_proto_inx, st_boe). And the display left on at a restart.
	PATCHES+=("$HERE"/patches/013[1346789]-*.patch "$HERE"/patches/0141-*.patch)
	TRIAL_PATCHES_LATE=("$HERE"/patches/0120-*.patch "$HERE"/patches/0132-*.patch "$HERE"/patches/0135-*.patch)
fi
if [ "$BOARD" = rook ] && [ "${SCREEN_TRIAL:-0}" = 1 ]; then
	PATCHES+=("$HERE"/patches/012*.patch "$HERE"/patches/013[345]-*.patch "$HERE"/patches/0140-*.patch)
fi
PATCH_STAMP=$(sha256sum "${PATCHES[@]}" | sha256sum | awk '{print $1}')
# A tree used again after a trial kernel: take its trial patches out first, the last one first.
if [ -f "$KTREE/.techo5-trial-patches-stamp" ]; then
	[ "${#TRIAL_PATCHES_LATE[@]}" -gt 0 ] &&
		[ "$(cat "$KTREE/.techo5-trial-patches-stamp")" = "$(sha256sum "${TRIAL_PATCHES_LATE[@]}" | sha256sum | awk '{print $1}')" ] ||
		{ echo "$KTREE carries other trial patches: unpack it again" >&2; exit 1; }
	for ((i = ${#TRIAL_PATCHES_LATE[@]} - 1; i >= 0; i--)); do
		patch -d "$KTREE" -p1 -R --batch --fuzz=0 --no-backup-if-mismatch -s < "${TRIAL_PATCHES_LATE[i]}"
	done
	rm -f "$KTREE/.techo5-trial-patches-stamp"
fi
if [ ! -f "$KTREE/.techo5-patches-stamp" ] || [ "$(cat "$KTREE/.techo5-patches-stamp")" != "$PATCH_STAMP" ]; then
	for p in "${PATCHES[@]}"; do
		patch -d "$KTREE" -p1 --forward --batch --fuzz=0 --no-backup-if-mismatch -s < "$p"
	done
	printf '%s\n' "$PATCH_STAMP" > "$KTREE/.techo5-patches-stamp"
fi

cp "$HERE"/dts/*.dtsi "$HERE"/dts/*.dts "$KTREE/arch/arm64/boot/dts/mediatek/"

# 3. Configuration: arm64 defconfig + kernel/configs/hardening.config + mt8163.config
# (+ mt8163-show.config on Show boards, + mt8163-cronos.config, mt8163-checkers.config or mt8163-crown.config), verifying every line stuck and checking baseline.
cd "$KTREE"
export KCFLAGS="-ffile-prefix-map=$KTREE=. -fdebug-prefix-map=$KTREE=. -fmacro-prefix-map=$KTREE=."
export KAFLAGS="-ffile-prefix-map=$KTREE=. -fdebug-prefix-map=$KTREE=. -fmacro-prefix-map=$KTREE=."
make -s "${MAKE_ARGS[@]}" defconfig
# Disable unused arm64 defconfig =m drivers before merging board fragments so
# olddefconfig neither promotes 650+ unrelated modules to =y nor builds unused .ko files.
sed -i 's/^\(CONFIG_[A-Za-z0-9_]*\)=m$/# \1 is not set/' .config

FRAGMENTS=("$HERE/mt8163.config")
if [ "$BOARD" != rook ]; then
	FRAGMENTS+=("$HERE/mt8163-show.config")
else
	FRAGMENTS+=("$HERE/mt8163-rook.config")
fi
if [ "$BOARD" = cronos ]; then
	FRAGMENTS+=("$HERE/mt8163-cronos.config")
elif [ "$BOARD" = checkers ]; then
	FRAGMENTS+=("$HERE/mt8163-checkers.config")
elif [ "$BOARD" = crown ]; then
	FRAGMENTS+=("$HERE/mt8163-crown.config")
fi
if [ "$USE_LLVM" = 1 ]; then
	FRAGMENTS+=("$HERE/mt8163-llvm.config")
fi
scripts/kconfig/merge_config.sh -m .config kernel/configs/hardening.config "${FRAGMENTS[@]}" >/dev/null
make -s "${MAKE_ARGS[@]}" olddefconfig

# Verify every symbol in the effective merged board fragment(s) stuck.
python3 - .config "${FRAGMENTS[@]}" <<'PY'
import re, sys
cfg_text = open(sys.argv[1], encoding="utf-8").read()
want = {}
for frag in sys.argv[2:]:
    for raw in open(frag, encoding="utf-8"):
        l = raw.strip()
        m_off = re.match(r"^# (CONFIG_[A-Za-z0-9_]+) is not set$", l)
        if m_off:
            want[m_off.group(1)] = None
        elif l.startswith("CONFIG_") and "=" in l:
            k, _ = l.split("=", 1)
            want[k] = l
bad = 0
for sym, expected_line in want.items():
    if expected_line is None:
        if re.search(rf"^{re.escape(sym)}=", cfg_text, re.M):
            print(f"not off: {sym}", file=sys.stderr)
            bad = 1
    else:
        if not re.search(rf"^{re.escape(expected_line)}$", cfg_text, re.M):
            print(f"did not stick: {expected_line}", file=sys.stderr)
            bad = 1
sys.exit(bad)
PY

cp .config "$OUT/kernel.config"
# Assigned before the export: `export V=$(f)` hides a failing f under set -e, and an empty id would
# fall back to "#1" and write empty id files.
RELEASE_KBUILD_ID=$(kernel_build_id "$OUT/kernel.config")
case "$RELEASE_KBUILD_ID" in ''|*[!0-9]*) echo "kernel build id is '$RELEASE_KBUILD_ID', not a number" >&2; exit 1 ;; esac
export KBUILD_BUILD_VERSION=$RELEASE_KBUILD_ID
python3 "$HERE/check-hardening.py" \
	--baseline "$BASELINE" \
	--report "$OUT/$REPORT_NAME" \
	"$OUT/kernel.config"

# 4. Build Image.gz, board DTB(s) (and modules/Module.symvers on Shows), and check host paths
if [ "$BOARD" = rook ]; then
	DTB_OUT=$OUT/mt8163-amazon-rook.dtb
	# LK selects by /version. The unsuffixed tree is retail HVT.
	rook_dtbs=(mediatek/mt8163-amazon-rook{,-evt,-dvt,-pvt,-proto}.dtb)
	nice -n 10 make -s "${MAKE_ARGS[@]}" -j"$JOBS" Image.gz "${rook_dtbs[@]}"
	cat "${rook_dtbs[@]/#/arch/arm64/boot/dts/}" > "$DTB_OUT"
	EXTRA_SUM_FILES=()
else
	case "$BOARD" in
	cronos)   BOARD_DTBS=("${CRONOS_DTBS[@]}") ;;
	crown)    BOARD_DTBS=("${CROWN_DTBS[@]}") ;;
	checkers) BOARD_DTBS=("${CHECKERS_DTBS[@]}") ;;
	esac
	DTB_OUT=$OUT/mt8163-amazon-$BOARD.dtb
	DTB_TARGETS=()
	for d in "${BOARD_DTBS[@]}"; do
		DTB_TARGETS+=("mediatek/$d")
	done
	nice -n 10 make -s "${MAKE_ARGS[@]}" -j"$JOBS" Image.gz modules "${DTB_TARGETS[@]}"
	: > "$DTB_OUT"
	for d in "${BOARD_DTBS[@]}"; do
		cp "arch/arm64/boot/dts/mediatek/$d" "$OUT/$d.single"
		cat "$OUT/$d.single" >> "$DTB_OUT"
		rm -f "$OUT/$d.single"
	done
	EXTRA_SUM_FILES=()

	# Build Stage M0 out-of-tree MT7668 SDIO Wi-Fi module when Amazon GPL source is available.
	EFF_AMZSRC=${AMZSRC:-}
	if [ -z "$EFF_AMZSRC" ] && [ -d "$REPO/build/refs/amz-mt7668/p" ]; then
		EFF_AMZSRC=$REPO/build/refs/amz-mt7668/p
	fi
	if [ -n "$EFF_AMZSRC" ]; then
		AMZ_TARBALL=${AMZ_TARBALL:-Echo_Show_5_2nd_Gen_src-6.5.7.1-20251112.tar.bz2}
		# cronos, checkers and crown ship the module in their 6.18 rootfs: its complete source (the patched driver tree as compiled)
		# goes beside it, for the release to publish (cronos: release.ps1 -Cronos618WifiSource).
		WIFI_SRC_ARGS=()
		case "$BOARD" in cronos|checkers|crown) WIFI_SRC_ARGS=(-s "$OUT/mt76x8_wlan-$BOARD-source.tar.xz") ;; esac
		BOARD="$BOARD" ARCH=arm64 LLVM="$USE_LLVM" KOUT="$KTREE" AMZSRC="$EFF_AMZSRC" AMZ_TARBALL="$AMZ_TARBALL" \
			JOBS="$JOBS" "$REPO/tools/linux/mainline/mt7668/build-modules.sh" \
			-o "$OUT/modules" -t "$OUT/modules-$BOARD.tar.gz" "${WIFI_SRC_ARGS[@]}"
		EXTRA_SUM_FILES+=("modules-$BOARD.tar.gz")
		case "$BOARD" in cronos|checkers|crown) EXTRA_SUM_FILES+=("mt76x8_wlan-$BOARD-source.tar.xz") ;; esac
	fi
fi

KREL=$(cat include/config/kernel.release)

# rook: the kernel has no modules, so the 6.18 root filesystem (tools/linux/rook618) learns which kernel it
# is for from this small tarball instead: etc/techo5/kernel-release and etc/techo5/kernel-build, the same two
# files the cronos module tarball carries (mkrootfs.sh keeps them; the 6.18 init checks them).
if [ "$BOARD" = rook ]; then
	RKID=$WORK/rootfs-kernelid
	rm -rf "$RKID" && mkdir -p -m 0755 "$RKID/etc/techo5"
	echo "$KREL" > "$RKID/etc/techo5/kernel-release"
	echo "$RELEASE_KBUILD_ID" > "$RKID/etc/techo5/kernel-build"
	chmod 0644 "$RKID/etc/techo5/kernel-release" "$RKID/etc/techo5/kernel-build"
	LC_ALL=C tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="$KBUILD_BUILD_TIMESTAMP" \
		--format=gnu -cf - -C "$RKID" etc | gzip -n -9 > "$OUT/rootfs-kernelid-rook.tar.gz"
	EXTRA_SUM_FILES+=("rootfs-kernelid-rook.tar.gz")
	rm -rf "$RKID"
fi

# cronos, checkers and crown: the module tree of the 6.18 root filesystem (tools/linux/cronos618 for cronos): the Wi-Fi driver (Stage M0)
# and the Bluetooth modules (btmtk.ko, then btmtksdio.ko, loaded after wlan0), debug sections off.
# mkrootfs.sh runs depmod over it. Display, sound and everything else are built in on the release kernel.
if { [ "$BOARD" = cronos ] || [ "$BOARD" = checkers ] || [ "$BOARD" = crown ]; } && [ -n "${EFF_AMZSRC:-}" ]; then
	RMOD=$WORK/rootfs-modules
	rm -rf "$RMOD" && mkdir -p -m 0755 "$RMOD/lib/modules/$KREL/extra" "$RMOD/etc/techo5"
	# The kernel's build id travels with its modules into the rootfs (mkrootfs.sh keeps it).
	echo "$RELEASE_KBUILD_ID" > "$RMOD/etc/techo5/kernel-build"
	chmod 0644 "$RMOD/etc/techo5/kernel-build"
	rko=
	for ko_rel in "lib/modules/$KREL/extra/$BOARD/mt76x8_wlan.ko" "lib/modules/$KREL/extra/mt76x8_wlan.ko"; do
		[ -f "$OUT/modules/$ko_rel" ] && { rko=$OUT/modules/$ko_rel; break; }
	done
	[ -n "$rko" ] || { echo "no mt76x8_wlan.ko for $KREL in $OUT/modules" >&2; exit 1; }
	cp "$rko" "$RMOD/lib/modules/$KREL/extra/mt76x8_wlan.ko"
	for f in btmtk btmtksdio; do
		[ -f "drivers/bluetooth/$f.ko" ] || { echo "drivers/bluetooth/$f.ko was not built (CONFIG_BT_MTKSDIO=m)" >&2; exit 1; }
		"${STRIP_KO[@]}" -o "$RMOD/lib/modules/$KREL/extra/$f.ko" "drivers/bluetooth/$f.ko"
	done
	# The raw /dev/Vcodec video decoder device (CONFIG_VIDEO_MEDIATEK_MT8163_VCODEC_LEGACY=m)
	vko=drivers/media/platform/mediatek/vcodec-legacy/mtk-vcodec-legacy.ko
	[ -f "$vko" ] || { echo "$vko was not built (CONFIG_VIDEO_MEDIATEK_MT8163_VCODEC_LEGACY=m)" >&2; exit 1; }
	"${STRIP_KO[@]}" -o "$RMOD/lib/modules/$KREL/extra/mtk-vcodec-legacy.ko" "$vko"
	# checkers: the JPEG encoder (CONFIG_VIDEO_MEDIATEK_JPEG=m), the H.264 encoder
	# (CONFIG_VIDEO_MEDIATEK_MT8163_VENC=m) and what they depend on
	if [ "$BOARD" = checkers ]; then
		for f in v4l2-core/v4l2-mem2mem platform/mediatek/jpeg/mtk-jpeg-enc-hw \
			platform/mediatek/jpeg/mtk-jpeg-dec-hw platform/mediatek/jpeg/mtk_jpeg \
			platform/mediatek/venc-mt8163/mt8163-vcodec-enc; do
			[ -f "drivers/media/$f.ko" ] || { echo "drivers/media/$f.ko was not built (see mt8163-checkers.config)" >&2; exit 1; }
			"${STRIP_KO[@]}" -o "$RMOD/lib/modules/$KREL/extra/${f##*/}.ko" "drivers/media/$f.ko"
		done
	fi
	chmod 0644 "$RMOD/lib/modules/$KREL/extra/"*.ko
	# The Wi-Fi module's notice: MediaTek's license header (dual GPL-2.0 / BSD, whose BSD side asks for the
	# notice with a binary) and README.TECHO5 from its source tarball, which says where its source is.
	WSRC=$OUT/mt76x8_wlan-$BOARD-source.tar.xz
	[ -f "$WSRC" ] || { echo "no $WSRC: build-modules.sh -s writes it" >&2; exit 1; }
	L=$RMOD/usr/share/licenses/mt76x8_wlan
	mkdir -p "$L"
	tar -xJOf "$WSRC" "mt76x8_wlan-$BOARD-source/README.TECHO5" > "$L/README.TECHO5"
	tar -xJOf "$WSRC" "mt76x8_wlan-$BOARD-source/driver/os/linux/gl_init.c" |
		awk 'done{next} /^\/\*/{on=1} on{print} on&&/\*\//{done=1}' > "$L/LICENSE"
	grep -q 'BSD LICENSE' "$L/LICENSE" && grep -q 'GNU General Public License' "$L/LICENSE" ||
		{ echo "the MT7668 driver's license header (os/linux/gl_init.c) is not the dual GPL-2.0/BSD one" >&2; exit 1; }
	chmod 0644 "$L/README.TECHO5" "$L/LICENSE"
	find "$RMOD" -type d -exec chmod 0755 {} +
	LC_ALL=C tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="$KBUILD_BUILD_TIMESTAMP" \
		--format=gnu -cf - -C "$RMOD" etc lib usr | gzip -n -9 > "$OUT/rootfs-modules-$BOARD.tar.gz"
	EXTRA_SUM_FILES+=("rootfs-modules-$BOARD.tar.gz")
	rm -rf "$RMOD"
fi
cp arch/arm64/boot/Image "$OUT/Image"
cp arch/arm64/boot/Image.gz "$OUT/Image.gz"
cat "$OUT/Image.gz" "$DTB_OUT" > "$OUT/Image.gz-dtb"

esc() { printf '%s' "$1" | sed 's/[][\.*^$+?(){}|]/\\&/g'; }
bin_pat="/home/|$(esc "$WORK")|$(esc "$KTREE")"
if grep -aqE "$bin_pat" "$OUT/Image"; then
	echo "FAIL: $OUT/Image contains host build path strings" >&2
	exit 1
fi

# 5. Pack default release boot image (empty ramdisk, no bench debug flags)
BOOT_IMG=boot-$BOARD.img
BENCH_IMG=boot-$BOARD-bench.img
R=$WORK/ramdisk
rm -rf "$R" && mkdir -p -m 0755 "$R"
CHECK_REL=()
if [ "$BOARD" = cronos ] || [ "$BOARD" = checkers ] || [ "$BOARD" = crown ] || [ "$BOARD" = rook ]; then
	# cronos, checkers, crown and rook: the real release init (sysinit/init) boots the full system from the 6.18 slot pair
	# (/store/slots/618, 618b). Everything else stays an empty ramdisk, and such an image must not be flashed.
	system_release_ramdisk "$R"
	CHECK_REL=(--system)
fi
cpio_gz "$R" "$OUT/ramdisk.cpio.gz"
python3 "$HERE/pack.py" --board "$BOARD" "$OUT/Image.gz" "$DTB_OUT" "$OUT/ramdisk.cpio.gz" \
	"$OUT/$BOOT_IMG"
python3 "$HERE/check-boot.py" --board "$BOARD" "${CHECK_REL[@]}" --baseline "$BASELINE" "$OUT/$BOOT_IMG"
IMAGES="$BOOT_IMG"

# 6. Optional bench/trial image (one-shot trial initramfs with Wi-Fi + SSH + fallback).
# No image carries earlycon: the 8250 earlycon faults on the MT6577 UART (reg-shift 2) inside
# parse_early_param() and stalled the Spot's second try (check-boot.py rejects it everywhere).
#
# Stock LK overflows its command line buffers when the header command line is too long and
# then hangs before the kernel starts (the Spot's try 5). pack.py refuses more than 268
# characters on rook and 150 on the Show boards; check-boot.py checks the packed image.
# The rook lines are the Spot's (220 and 244 characters with pack.CMDLINE).
BENCH_CMDLINE="loglevel=7 cpufreq.off=1 rdinit=/init watchdog.open_timeout=90 mtk_wdt.nowayout=1"
DIAG_CMDLINE="mt8163_earlyfb cpufreq.off=1 loglevel=8 panic=30 rdinit=/init watchdog.open_timeout=90 mtk_wdt.nowayout=1"
PACK_TRIAL=()
PACK_FULL=()
if [ "$BOARD" != rook ]; then
	# Show first-boot trial images: the CPU stays at the bootloader's operating point
	# (cpufreq.off=1) and the eMMC host is capped at 52 MHz high speed (pack.py --trial-dt).
	# The command line starts from pack.TRIAL_CMDLINE (--trial-cmdline) and is kept to 130
	# and 146 characters: the watchdog rules are in mt8163-trial-show.config
	# (CONFIG_WATCHDOG_NOWAYOUT, CONFIG_WATCHDOG_OPEN_TIMEOUT=90), the RCU-stall sysctl is
	# set by bench/init, loglevel 7 is the kernel's default, and Bluetooth is a module the
	# init loads after Wi-Fi (no btmtksdio.late_register word).
	BENCH_CMDLINE="panic=5 rdinit=/init cpufreq.off=1"
	DIAG_CMDLINE="mt8163_earlyfb panic=30 rdinit=/init cpufreq.off=1"
	PACK_TRIAL=(--trial-dt --trial-cmdline)
fi
# CPUFREQ_TRIAL=1: the bench image runs the cpufreq governor (no cpufreq.off=1). On the Show boards
# it stays inside the trial-DT OPP cap (pack.TRIAL_CPU_MAX_HZ); check-boot.py --cpufreq-trial checks it.
# On the Spot the bench image carries the release DTBs, so Amazon's whole table up to 1.3 GHz, which
# the Spot's own 4.9 runs every day; its Vproc (SYM827 VSEL1, GPIO34 hogged) was checked on the unit in
# trial 16 first, and /run/cpufreq-check steps the speeds by hand. The diag image keeps cpufreq.off=1.
CHECK_BENCH_EXTRA=()
if [ "${CPUFREQ_TRIAL:-0}" = 1 ]; then
	BENCH_CMDLINE="${BENCH_CMDLINE/ cpufreq.off=1/}"
	case " $BENCH_CMDLINE " in *" cpufreq.off="*) echo "CPUFREQ_TRIAL: cpufreq.off still set" >&2; exit 1 ;; esac
	CHECK_BENCH_EXTRA=(--cpufreq-trial)
fi
# CPUFREQ_FULL=1 (cronos, checkers or crown, with CPUFREQ_TRIAL=1): the trial DTs keep Amazon's whole OPP table up to 1.3 GHz
# (pack.py --trial-cpu-full) for the one trial that measures 1.216 and 1.3 GHz under load; check-boot.py
# --cpufreq-full refuses anything above 1.3 GHz and a table that does not reach it.
if [ "${CPUFREQ_FULL:-0}" = 1 ]; then
	{ [ "$BOARD" = cronos ] || [ "$BOARD" = checkers ] || [ "$BOARD" = crown ]; } && [ "${CPUFREQ_TRIAL:-0}" = 1 ] ||
		{ echo "CPUFREQ_FULL=1 needs BOARD=cronos, checkers or crown, and CPUFREQ_TRIAL=1" >&2; exit 1; }
	PACK_FULL=(--trial-cpu-full)
	CHECK_BENCH_EXTRA+=(--cpufreq-full)
fi

# bench_ramdisk MODULES_DIR OUT.cpio.gz [system]: bench/init + busybox (+ the MT7668 module built
# against the very kernel the image carries, on Show boards).
bench_ramdisk() {
	local moddir=$1 out=$2 B=$WORK/bench ko_rel found=0
	rm -rf "$B"
	mkdir -p -m 0755 "$B/bin" "$B/dev" "$B/proc" "$B/sys" "$B/run" "$B/tmp" "$B/store" "$B/rootfs" "$B/data"
	busybox_in "$B"
	if [ "$BOARD" != rook ] && [ -n "$moddir" ]; then
		for ko_rel in "lib/modules/$KREL/extra/$BOARD/mt76x8_wlan.ko" "lib/modules/$KREL/extra/mt76x8_wlan.ko"; do
			if [ -f "$moddir/$ko_rel" ]; then
				mkdir -p -m 0755 "$B/$(dirname "$ko_rel")"
				cp "$moddir/$ko_rel" "$B/$ko_rel"
				chmod 0644 "$B/$ko_rel"
				found=1
				break
			fi
		done
		[ "$found" = 1 ] || echo "note: no mt76x8_wlan.ko for $KREL in $moddir; the trial will restore and return without Wi-Fi" >&2
		# Bluetooth (MT7668 SDIO function 2) is a module in the trial kernels so that the
		# init can load it after Wi-Fi is up and the firmware view is in place.
		# btmtk.ko is its helper (CONFIG_BT_MTK follows BT_MTKSDIO to =m) and goes in first.
		if [ -f "$moddir/lib/modules/$KREL/extra/btmtk.ko" ] && [ -f "$moddir/lib/modules/$KREL/extra/btmtksdio.ko" ]; then
			for ko_rel in "lib/modules/$KREL/extra/btmtk.ko" "lib/modules/$KREL/extra/btmtksdio.ko"; do
				mkdir -p -m 0755 "$B/$(dirname "$ko_rel")"
				cp "$moddir/$ko_rel" "$B/$ko_rel"
				chmod 0644 "$B/$ko_rel"
			done
		else
			echo "note: no btmtk.ko + btmtksdio.ko for $KREL in $moddir; the trial runs without Bluetooth" >&2
		fi
	fi
	if [ -n "$moddir" ] && [ -f "$moddir/lib/modules/$KREL/modules.dep" ]; then
		mkdir -p -m 0755 "$B/lib/modules/$KREL"
		cp -a "$moddir/lib/modules/$KREL/kernel" "$B/lib/modules/$KREL/"
		cp "$moddir/lib/modules/$KREL/modules.dep" "$moddir/lib/modules/$KREL/modules.alias" \
			"$moddir/lib/modules/$KREL/modules.builtin" "$B/lib/modules/$KREL/"
	fi
	if [ "$BOARD" = rook ]; then
		sed 's/\r$//' "$HERE/bench/init-rook" > "$B/init" && chmod 0755 "$B/init"
	fi
	# Try 12: the microphone FPGA bitstream, which the 4.9 kernel has built in and which is on no
	# partition. Amazon's GPL source release carries it (Echo Spot 3.18 and Echo Show 8 4.9 trees,
	# the same file). The init puts it in /run/fw for the kernel's firmware lookup. Bench image only:
	# the system image uses the unit's own copy in /data (install-fpga-fw.sh --board rook, sysinit-lib.sh).
	if [ "$BOARD" = rook ] && [ "${3:-}" != system ]; then
		: "${FPGA_FW_FILE:?set FPGA_FW_FILE to firmware/i2s_to_spi_6ch_v183.bin of the Spot GPL tree}"
		FPGA_FW_SHA256=58d6afad21d97e87f8d996aec9ea6293943ab9135d2f3dba719eebd047d854b8
		[ -f "$FPGA_FW_FILE" ] || { echo "missing FPGA bitstream $FPGA_FW_FILE (set FPGA_FW_FILE=...)" >&2; exit 1; }
		[ "$(sha256sum "$FPGA_FW_FILE" | cut -d' ' -f1)" = "$FPGA_FW_SHA256" ] ||
			{ echo "FPGA bitstream $FPGA_FW_FILE is not i2s_to_spi_6ch_v183.bin ($FPGA_FW_SHA256)" >&2; exit 1; }
		mkdir -p -m 0755 "$B/lib/techo5-fw"
		cp "$FPGA_FW_FILE" "$B/lib/techo5-fw/i2s_to_spi_6ch_v183.bin"
		chmod 0644 "$B/lib/techo5-fw/i2s_to_spi_6ch_v183.bin"
	fi
	if [ "$BOARD" != rook ]; then
		sed 's/\r$//' "$HERE/bench/init" > "$B/init" && chmod 0755 "$B/init"
	fi
	if [ "${SYSTEM:-0}" = 1 ] && [ "${3:-}" = system ]; then
		mkdir -p -m 0755 "$B/lib"
		sed 's/\r$//' "$HERE/sysinit/sysinit-lib.sh" > "$B/lib/sysinit-lib.sh" && chmod 0644 "$B/lib/sysinit-lib.sh"
		printf '%s\n' "full system from /store/slots/618" > "$B/system-mode"
		chmod 0644 "$B/system-mode"
	fi
	if [ "$BOARD" = cronos ] && [ "${SPEAKER_TRIAL:-0}" = 1 ] && { [ "${3:-}" = speaker ] || [ "${3:-}" = system ]; }; then
		mkdir -p -m 0755 "$B/lib/speaker"
		cp "$OUT/speaker-amp/snd-soc-max98396.ko" "$B/lib/speaker/snd-soc-max98396.ko"
		chmod 0644 "$B/lib/speaker/snd-soc-max98396.ko"
		printf '%s\n' "speaker trial: amplifier at its minimum, read back, before any playback" > "$B/speaker-trial"
		chmod 0644 "$B/speaker-trial"
	fi
	if [ "$BOARD" != cronos ] && [ "${SPEAKER_TRIAL:-0}" = 1 ] && [ "${3:-}" = speaker ]; then
		mkdir -p -m 0755 "$B/lib/speaker"
		cp "$OUT/speaker-amp/snd-soc-rl6231.ko" "$OUT/speaker-amp/snd-soc-rt5616.ko" \
			"$OUT/speaker-amp/techo5-spk-probe.ko" "$B/lib/speaker/"
		sed 's/\r$//' "$HERE/bench/speaker/speaker-check" > "$B/lib/speaker/speaker-check"
		python3 "$HERE/bench/speaker/make-tone.py" "$B/lib/speaker/speaker-tone.raw"
		(cd "$B/lib/speaker" && sha256sum speaker-tone.raw > speaker-tone.sha256)
		chmod 0644 "$B/lib/speaker/"*
		printf '%s\n' "speaker trial: amplifier off and every level at its minimum, read back, before any playback" > "$B/speaker-trial"
		chmod 0644 "$B/speaker-trial"
	fi
	# A Show ramdisk names its board, so the init's safety behavior (restore first, hold) does not
	# depend on the device tree at run time. The Spot's bench ramdisk has no /board; its system-mode
	# ramdisk has one (the library picks the Spot's FPGA pin and slot key by it).
	if [ "$BOARD" != rook ] || [ "${3:-}" = system ]; then
		printf '%s\n' "$BOARD" > "$B/board"
		chmod 0644 "$B/board"
	fi
	cpio_gz "$B" "$out"
}

# build_variant NAME FRAGMENT...: configure the tree as the release configuration plus the
# given fragments, check that every fragment line stuck and that the hardening baseline
# still holds, then build Image.gz (and, on Show boards, the modules and the MT7668 module
# against this kernel). Leaves $OUT/Image-NAME, Image-NAME.gz, kernel-NAME.config,
# hardening-report-$BOARD-NAME.txt and $OUT/modules-NAME.
build_variant() {
	local name=$1 f l sym bad=0
	shift
	cd "$KTREE"
	make -s "${MAKE_ARGS[@]}" defconfig
	sed -i 's/^\(CONFIG_[A-Za-z0-9_]*\)=m$/# \1 is not set/' .config
	scripts/kconfig/merge_config.sh -m .config kernel/configs/hardening.config "${FRAGMENTS[@]}" "$@" >/dev/null
	make -s "${MAKE_ARGS[@]}" olddefconfig
	# Each line must hold in the result, unless a later fragment of this variant sets the same
	# symbol (merge_config.sh applies them in order: e.g. the bench image's audio fragment turns
	# on the sound core that mt8163-trial-show.config turns off).
	local i=0 later
	for f in "$@"; do
		i=$((i + 1))
		later=$(printf '%s\n' "${@:$((i + 1))}")
		while IFS= read -r l || [ -n "$l" ]; do
			case "$l" in
			"# CONFIG_"*" is not set")
				sym=${l#\# }; sym=${sym% is not set}
				;;
			CONFIG_*)
				sym=${l%%=*}
				;;
			*) continue ;;
			esac
			if [ -n "$later" ] && grep -qE "^(# )?$sym[= ]" $later 2>/dev/null; then
				continue
			fi
			case "$l" in
			"# CONFIG_"*)
				if grep -q "^$sym=" .config; then echo "$name: not off: $sym" >&2; bad=1; fi
				;;
			*)
				grep -qx "$l" .config || { echo "$name: did not stick: $l" >&2; bad=1; }
				;;
			esac
		done < "$f"
	done
	[ "$bad" = 0 ] || exit 1

	cp .config "$OUT/kernel-$name.config"
	kid=$(kernel_build_id "$OUT/kernel-$name.config")
	case "$kid" in ''|*[!0-9]*) echo "kernel build id for $name is '$kid', not a number" >&2; exit 1 ;; esac
	export KBUILD_BUILD_VERSION=$kid
	python3 "$HERE/check-hardening.py" \
		--baseline "$BASELINE" \
		--report "$OUT/hardening-report-$BOARD-$name.txt" \
		"$OUT/kernel-$name.config"

	if [ "$BOARD" = rook ]; then
		nice -n 10 make -s "${MAKE_ARGS[@]}" -j"$JOBS" Image.gz
	else
		nice -n 10 make -s "${MAKE_ARGS[@]}" -j"$JOBS" Image.gz modules
	fi
	KREL=$(cat include/config/kernel.release)
	cp arch/arm64/boot/Image "$OUT/Image-$name"
	cp arch/arm64/boot/Image.gz "$OUT/Image-$name.gz"
	if grep -aqE "$bin_pat" "$OUT/Image-$name"; then
		echo "FAIL: $OUT/Image-$name contains host build path strings" >&2
		exit 1
	fi
	rm -rf "$OUT/modules-$name"
	if [ "$BOARD" != rook ] && [ -n "${EFF_AMZSRC:-}" ]; then
		BOARD="$BOARD" ARCH=arm64 LLVM="$USE_LLVM" KOUT="$KTREE" AMZSRC="$EFF_AMZSRC" AMZ_TARBALL="$AMZ_TARBALL" \
			JOBS="$JOBS" TRIAL_PATCHES=1 nice -n 10 "$REPO/tools/linux/mainline/mt7668/build-modules.sh" \
			-o "$OUT/modules-$name"
	fi
	if [ "$BOARD" != rook ] && [ -f drivers/bluetooth/btmtksdio.ko ] && [ -f drivers/bluetooth/btmtk.ko ]; then
		# CONFIG_BT_MTKSDIO=m and with it CONFIG_BT_MTK=m (trial kernels): next to the Wi-Fi
		# module, debug sections off.
		mkdir -p -m 0755 "$OUT/modules-$name/lib/modules/$KREL/extra"
		for f in btmtk btmtksdio; do
			"${STRIP_KO[@]}" -o "$OUT/modules-$name/lib/modules/$KREL/extra/$f.ko" \
				"drivers/bluetooth/$f.ko"
		done
	fi
	if [ "$BOARD" != rook ] && grep -q '^CONFIG_DRM_MEDIATEK=m$' .config; then
		# Display chain as modules (trial kernel): every module except the GPU and the camera
		# ISP, stripped, with modules.dep for busybox modprobe, under lib/modules/$KREL/kernel.
		local mtmp
		mtmp=$(mktemp -d)
		make -s "${MAKE_ARGS[@]}" INSTALL_MOD_PATH="$mtmp" INSTALL_MOD_STRIP=1 \
			DEPMOD=/sbin/depmod modules_install
		find "$mtmp/lib/modules/$KREL/kernel" -name 'panfrost.ko*' -delete
		# The speaker trial keeps one copy of the MAX98396 module aside, for its own ramdisk only.
		# On checkers and crown, the RT5616's two modules and the probe module built against this kernel.
		if [ "${SPEAKER_TRIAL:-0}" = 1 ] && [ "$name" = trial ] && [ "$BOARD" != cronos ]; then
			rm -rf "$OUT/speaker-amp" "$WORK/spk-probe" && mkdir -p "$OUT/speaker-amp"
			find "$mtmp/lib/modules/$KREL/kernel" \( -name 'snd-soc-rt5616.ko' -o -name 'snd-soc-rl6231.ko' \) \
				-exec cp {} "$OUT/speaker-amp/" \;
			cp -r "$HERE/bench/speaker/probe" "$WORK/spk-probe"
			make -s "${MAKE_ARGS[@]}" M="$WORK/spk-probe" modules
			"${STRIP_KO[@]}" -o "$OUT/speaker-amp/techo5-spk-probe.ko" "$WORK/spk-probe/techo5-spk-probe.ko"
			for f in snd-soc-rl6231 snd-soc-rt5616 techo5-spk-probe; do
				[ -f "$OUT/speaker-amp/$f.ko" ] || { echo "SPEAKER_TRIAL: no $f.ko" >&2; exit 1; }
			done
		elif [ "${SPEAKER_TRIAL:-0}" = 1 ] && [ "$name" = trial ]; then
			mkdir -p "$OUT/speaker-amp"
			find "$mtmp/lib/modules/$KREL/kernel" -name 'snd-soc-max98396.ko' -exec cp {} "$OUT/speaker-amp/" \;
			[ -f "$OUT/speaker-amp/snd-soc-max98396.ko" ] || { echo "SPEAKER_TRIAL: no snd-soc-max98396.ko" >&2; exit 1; }
		fi
		# No speaker codec or amplifier driver in a trial ramdisk: nothing can configure or
		# enable the amplifier (the trial DT has no amzn,dac-codec either, pack.py --trial-dt).
		find "$mtmp/lib/modules/$KREL/kernel" \( -name 'snd-soc-max98396.ko*' -o -name 'snd-soc-tas5805m.ko*' \
			-o -name 'snd-soc-rt5616.ko*' -o -name 'snd-soc-rl6231.ko*' \) -delete
		# The camera ISP modules stay out of the ramdisk, except on the Shows: their
		# bench/init camera probe (read-only, no streaming) loads SENINF, the board's sensor
		# (cronos OV02B10, checkers and crown OV9734) and the CAM driver.
		if [ "$BOARD" = checkers ] || [ "$BOARD" = crown ]; then
			find "$mtmp/lib/modules/$KREL/kernel" -name 'ov02b10.ko*' -delete
		elif [ "$BOARD" != cronos ]; then
			find "$mtmp/lib/modules/$KREL/kernel" \( -name '*mt8163*cam*.ko*' -o -name 'mt8163_seninf.ko*' \
				-o -name 'mtk_isp*.ko*' -o -name 'ov02b10.ko*' -o -name 'ov9734.ko*' \) -delete
		else
			find "$mtmp/lib/modules/$KREL/kernel" -name 'ov9734.ko*' -delete
		fi
		/sbin/depmod -b "$mtmp" "$KREL"
		mkdir -p -m 0755 "$OUT/modules-$name/lib/modules/$KREL"
		cp -a "$mtmp/lib/modules/$KREL/kernel" "$OUT/modules-$name/lib/modules/$KREL/"
		cp "$mtmp/lib/modules/$KREL/modules.dep" "$mtmp/lib/modules/$KREL/modules.alias" \
			"$mtmp/lib/modules/$KREL/modules.builtin" "$OUT/modules-$name/lib/modules/$KREL/"
		rm -rf "$mtmp"
	fi
	EXTRA_SUM_FILES+=("Image-$name" "Image-$name.gz" "kernel-$name.config" "hardening-report-$BOARD-$name.txt")
}

if [ "${BENCH:-0}" = 1 ] && [ "$BOARD" = rook ]; then
	# Echo Spot: the bench image is the release kernel with the trial initramfs (it boots
	# one-shot from the recovery slot, boot stays untouched).
	bench_ramdisk "" "$OUT/bench.cpio.gz"
	python3 "$HERE/pack.py" --board "$BOARD" \
		--cmdline-append "$BENCH_CMDLINE" \
		"$OUT/Image.gz" "$DTB_OUT" "$OUT/bench.cpio.gz" \
		"$OUT/$BENCH_IMG"
	python3 "$HERE/check-boot.py" --bench --board "$BOARD" --baseline "$BASELINE" "${CHECK_BENCH_EXTRA[@]}" \
		--kernel-of "$OUT/$BOOT_IMG" "$OUT/$BENCH_IMG"
	IMAGES="$IMAGES $BENCH_IMG"
	if [ "${SYSTEM:-0}" = 1 ]; then
		# Stage S5: the same release kernel, DTBs and command line, with bench/init-rook in system mode:
		# the full TECHO5 system from /store/slots/618, supervised, one-shot from recovery as every trial.
		SYSTEM_IMG=boot-$BOARD-bench-system.img
		bench_ramdisk "" "$OUT/bench-system.cpio.gz" system
		python3 "$HERE/pack.py" --board "$BOARD" \
			--cmdline-append "$BENCH_CMDLINE" \
			"$OUT/Image.gz" "$DTB_OUT" "$OUT/bench-system.cpio.gz" \
			"$OUT/$SYSTEM_IMG"
		python3 "$HERE/check-boot.py" --bench --system --board "$BOARD" --baseline "$BASELINE" "${CHECK_BENCH_EXTRA[@]}" \
			--kernel-of "$OUT/$BOOT_IMG" "$OUT/$SYSTEM_IMG"
		IMAGES="$IMAGES $SYSTEM_IMG"
	fi
fi

# 7. Reproducible GPL source tarball
SRCNAME=linux-$KVER-techo5-mt8163
SRCTAR=$OUT/$SRCNAME-source.tar.xz
PKG=$WORK/source-pkg
rm -rf "$PKG" && mkdir -p "$PKG"
cp -a "$KTREE" "$PKG/$SRCNAME"
rm -rf "$PKG/$SRCNAME/.git" "$PKG/$SRCNAME/.techo5-patches-stamp"
make -s "${MAKE_ARGS[@]}" -C "$PKG/$SRCNAME" distclean
rm -f "$PKG/$SRCNAME"/arch/arm64/boot/Image "$PKG/$SRCNAME"/arch/arm64/boot/Image.gz
cp "$OUT/kernel.config" "$PKG/$SRCNAME/techo5-mt8163.config"
echo "$RELEASE_KBUILD_ID" > "$PKG/$SRCNAME/techo5-kernel-build"
tar -C "$PKG" --sort=name --mtime="$KBUILD_BUILD_TIMESTAMP" --owner=0 --group=0 --numeric-owner \
	--mode='go-w,a+rX' --format=gnu -cf - "$SRCNAME" | xz -T0 -6 > "$SRCTAR.part"
mv "$SRCTAR.part" "$SRCTAR"

# Check for host path/username leaks relative to kernel.org's upstream tarball
fetch "$KURL" "$CACHE/linux-$KVER.tar.xz" "$KSHA256"
pat="/home/|relbuild|$(esc "$WORK")|$(esc "$KTREE")"
for n in "$(id -un)" "${USER:-}" "${SUDO_USER:-}"; do
	case "$n" in ""|root|techo5) ;; *) pat="$pat|/home/$(esc "$n")|/users/$(esc "$n")" ;; esac
done
count() { grep -aoiE "$pat" | tr 'A-Z' 'a-z' | sort | uniq -c; }
ours=$(tar -xJOf "$SRCTAR" | count || true)
theirs=$(tar -xJOf "$CACHE/linux-$KVER.tar.xz" | count || true)
names=$(tar -tJf "$SRCTAR" | grep -iE "$pat" || true)
if [ -n "$names" ] || [ "$ours" != "$theirs" ]; then
	echo "$SRCTAR carries host-specific strings:" >&2
	echo "  kernel.org's: $theirs" >&2
	echo "  ours: $ours" >&2
	[ -z "$names" ] || echo "  in names: $(echo "$names" | head -5)" >&2
	exit 1
fi

# A diagnostic or screen trial tree carries trial code: check-source.py refuses it for a release.
TRIAL_TREE=()
if [ "$BOARD" = rook ] && { [ "${DIAG:-0}" = 1 ] || [ "${SCREEN_TRIAL:-0}" = 1 ]; }; then
	TRIAL_TREE=(--trial)
fi
for img in $IMAGES; do
	python3 "$HERE/check-source.py" "${TRIAL_TREE[@]}" \
		--config "$OUT/kernel.config" \
		--baseline "$BASELINE" \
		"$SRCTAR" "$OUT/$img"
done
rm -rf "$PKG"

# 8. Rebuild from the generated source tarball alone and verify byte-identical hashes
if [ "$VERIFY_REBUILD" != 0 ]; then
	BOARD="$BOARD" LLVM="$USE_LLVM" bash "$HERE/rebuild-from-source.sh" \
		--work "$WORK/source-rebuild" \
		"$SRCTAR" "$OUT"
fi

# 9. Show first-boot trial image (BENCH=1, Show boards): the trial lives in boot (p9) there, so
# it gets its own kernel (release configuration + mt8163-trial-show.config: no sound core, so
# no amplifier line can be driven and nothing can play), its own MT7668 module, and trial DTBs
# (eMMC capped at 52 MHz high speed). Built after the source tarball and its rebuild proof, so
# the release artifacts above are exactly what the tarball reproduces.
TRIAL_FRAGS=()
if [ "$BOARD" != rook ]; then
	TRIAL_FRAGS=("$HERE/mt8163-trial-show.config")
fi
if [ "$BOARD" = checkers ]; then
	TRIAL_FRAGS+=("$HERE/mt8163-trial-checkers.config")
elif [ "$BOARD" = crown ]; then
	TRIAL_FRAGS+=("$HERE/mt8163-trial-crown.config")
fi
# trial_rootfs_modules SYSTEM_IMG OUT.tar.gz: the module tree of a rootfs slot for the one-shot full-system
# run (checkers and crown), as rootfs-modules-<board>.tar.gz but from the trial kernel in SYSTEM_IMG, with its build
# id, so that slot fits that kernel and no other. Run while KTREE holds the trial build. It carries no boot
# image: build the slot with MODULES_TGZ=<this> ALLOW_NO_KERNEL=1 tools/linux/<board>618/build-rootfs.sh.
# Never published.
trial_rootfs_modules() {
	local R=$WORK/rootfs-modules-trial x=lib/modules/$KREL/extra id f ko rko=
	id=$(python3 "$HERE/kernel-build-id.py" "$1")
	case "$id" in ''|*[!0-9]*) echo "no kernel build id in $1" >&2; return 1 ;; esac
	[ "$id" != "$RELEASE_KBUILD_ID" ] || { echo "the trial kernel has the release kernel's build id $id" >&2; return 1; }
	rm -rf "$R" && mkdir -p -m 0755 "$R/$x" "$R/etc/techo5"
	echo "$id" > "$R/etc/techo5/kernel-build"
	for ko in "$OUT/modules-trial/$x/$BOARD/mt76x8_wlan.ko" "$OUT/modules-trial/$x/mt76x8_wlan.ko"; do
		[ -f "$ko" ] && { rko=$ko; break; }
	done
	[ -n "$rko" ] || { echo "no mt76x8_wlan.ko of the trial kernel in $OUT/modules-trial" >&2; return 1; }
	cp "$rko" "$R/$x/mt76x8_wlan.ko"
	for f in btmtk btmtksdio; do
		cp "$OUT/modules-trial/$x/$f.ko" "$R/$x/$f.ko"
	done
	f=drivers/media/platform/mediatek/vcodec-legacy/mtk-vcodec-legacy.ko
	[ -f "$f" ] || { echo "$f was not built (CONFIG_VIDEO_MEDIATEK_MT8163_VCODEC_LEGACY=m)" >&2; return 1; }
	"${STRIP_KO[@]}" -o "$R/$x/mtk-vcodec-legacy.ko" "$f"
	if [ "$BOARD" = checkers ]; then # as in the release's modules, above
		for f in v4l2-core/v4l2-mem2mem platform/mediatek/jpeg/mtk-jpeg-enc-hw \
			platform/mediatek/jpeg/mtk-jpeg-dec-hw platform/mediatek/jpeg/mtk_jpeg; do
			[ -f "drivers/media/$f.ko" ] || { echo "drivers/media/$f.ko was not built (CONFIG_VIDEO_MEDIATEK_JPEG=m)" >&2; return 1; }
			"${STRIP_KO[@]}" -o "$R/$x/${f##*/}.ko" "drivers/media/$f.ko"
		done
	fi
	find "$R" -type d -exec chmod 0755 {} +
	chmod 0644 "$R/etc/techo5/kernel-build" "$R/$x/"*.ko
	LC_ALL=C tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="$KBUILD_BUILD_TIMESTAMP" \
		--format=gnu -cf - -C "$R" etc lib | gzip -n -9 > "$2"
	rm -rf "$R"
}

if [ "${BENCH:-0}" = 1 ] && [ "$BOARD" != rook ]; then
	TRIAL_DISP_FRAGS=()
	[ "$BOARD" != rook ] && TRIAL_DISP_FRAGS=("$HERE/mt8163-trial-display-show.config" \
		"$HERE/mt8163-trial-audio-show.config" "$HERE/mt8163-trial-camera-show.config")
	if [ "${#TRIAL_PATCHES_LATE[@]}" -gt 0 ]; then
		# The stamp first: a tree cut off in the middle is refused above, not taken for a clean one.
		sha256sum "${TRIAL_PATCHES_LATE[@]}" | sha256sum | awk '{print $1}' > "$KTREE/.techo5-trial-patches-stamp"
		for p in "${TRIAL_PATCHES_LATE[@]}"; do
			patch -d "$KTREE" -p1 --forward --batch --fuzz=0 --no-backup-if-mismatch -s < "$p"
		done
		PATCHES+=("${TRIAL_PATCHES_LATE[@]}")	# the trial kernel's build id counts them
	fi
	build_variant trial "${TRIAL_FRAGS[@]}" "${TRIAL_DISP_FRAGS[@]}"
	bench_ramdisk "$OUT/modules-trial" "$OUT/bench.cpio.gz"
	python3 "$HERE/pack.py" --board "$BOARD" "${PACK_TRIAL[@]}" "${PACK_FULL[@]}" \
		--cmdline-append "$BENCH_CMDLINE" \
		"$OUT/Image-trial.gz" "$DTB_OUT" "$OUT/bench.cpio.gz" "$OUT/$BENCH_IMG"
	python3 "$HERE/check-boot.py" --bench --board "$BOARD" --baseline "$BASELINE" "${CHECK_BENCH_EXTRA[@]}" \
		"$OUT/$BENCH_IMG"
	IMAGES="$IMAGES $BENCH_IMG"
	if [ "${SYSTEM:-0}" = 1 ]; then
		# The same trial kernel and DTBs, with system mode in the ramdisk: after the restore-first
		# it boots the full system from /store/slots/618, for the reviewed Stage S1 trial.
		SYSTEM_IMG=boot-$BOARD-bench-system.img
		bench_ramdisk "$OUT/modules-trial" "$OUT/bench-system.cpio.gz" system
		SPK_CHECK=()
		SPK_PACK=()
		if [ "${SPEAKER_TRIAL:-0}" = 1 ] && [ "$BOARD" = cronos ]; then
			SPK_CHECK=(--speaker-trial)
			SPK_PACK=(--trial-speaker)
		fi
		python3 "$HERE/pack.py" --board "$BOARD" "${PACK_TRIAL[@]}" "${PACK_FULL[@]}" "${SPK_PACK[@]}" \
			--cmdline-append "$BENCH_CMDLINE" \
			"$OUT/Image-trial.gz" "$DTB_OUT" "$OUT/bench-system.cpio.gz" "$OUT/$SYSTEM_IMG"
		python3 "$HERE/check-boot.py" --bench --system "${SPK_CHECK[@]}" --board "$BOARD" --baseline "$BASELINE" \
			"${CHECK_BENCH_EXTRA[@]}" "$OUT/$SYSTEM_IMG"
		IMAGES="$IMAGES $SYSTEM_IMG"
		if { [ "$BOARD" = checkers ] || [ "$BOARD" = crown ]; } && [ -n "${EFF_AMZSRC:-}" ]; then
			trial_rootfs_modules "$OUT/$SYSTEM_IMG" "$OUT/rootfs-modules-$BOARD-trial.tar.gz"
			EXTRA_SUM_FILES+=("rootfs-modules-$BOARD-trial.tar.gz")
		fi
	fi
	if [ "${SPEAKER_TRIAL:-0}" = 1 ]; then
		# The same trial kernel, DTBs that keep the speaker codec, and the codec's module(s) for the
		# init's explicit load; bench mode only (no /system-mode in this ramdisk).
		SPEAKER_IMG=boot-$BOARD-bench-speaker.img
		bench_ramdisk "$OUT/modules-trial" "$OUT/bench-speaker.cpio.gz" speaker
		python3 "$HERE/pack.py" --board "$BOARD" "${PACK_TRIAL[@]}" "${PACK_FULL[@]}" --trial-speaker \
			--cmdline-append "$BENCH_CMDLINE" \
			"$OUT/Image-trial.gz" "$DTB_OUT" "$OUT/bench-speaker.cpio.gz" "$OUT/$SPEAKER_IMG"
		python3 "$HERE/check-boot.py" --bench --speaker-trial --board "$BOARD" --baseline "$BASELINE" \
			"${CHECK_BENCH_EXTRA[@]}" "$OUT/$SPEAKER_IMG"
		IMAGES="$IMAGES $SPEAKER_IMG"
	fi
fi

# The Spot's screen trial image (SCREEN_TRIAL=1): the bench ramdisk and command line, a kernel that records.
# Its configuration differs from the release one only by the pin report, so it is held to the same baseline.
if [ "${SCREEN_TRIAL:-0}" = 1 ]; then
	build_variant screen "$HERE/mt8163-trial-screen-rook.config"
	SCREEN_IMG=boot-$BOARD-bench-screen.img
	python3 "$HERE/pack.py" --board "$BOARD" --cmdline-append "$BENCH_CMDLINE" \
		"$OUT/Image-screen.gz" "$DTB_OUT" "$OUT/bench.cpio.gz" "$OUT/$SCREEN_IMG"
	python3 "$HERE/check-boot.py" --bench --board "$BOARD" --baseline "$BASELINE" "${CHECK_BENCH_EXTRA[@]}" "$OUT/$SCREEN_IMG"
	IMAGES="$IMAGES $SCREEN_IMG"
fi

# 10. Optional screen-diagnostic bench image (DIAG=1): compiles out mediatek-drm, the panel driver,
# the DSI PHY, display PWM/backlight and M4U/SMI so the bootloader's lit scanout stays untouched,
# and enables mt8163_lk_earlyfb (stage banner, the kernel log as a real console on the scanout,
# heartbeat, watchdog and stage pills; no fbcon, no console=tty0). Rook alone enables debugfs in this variant. Same
# boot image checks; on Show boards it also carries the trial fragment and trial DTBs.
if [ "${DIAG:-0}" = 1 ]; then
	DIAG_FRAGS=("${TRIAL_FRAGS[@]}" "$HERE/mt8163-diag.config")
	DIAG_BASELINE=$BASELINE
	if [ "$BOARD" != rook ]; then
		DIAG_FRAGS+=("$HERE/mt8163-diag-show.config")
	else
		DIAG_FRAGS+=("$HERE/mt8163-diag-rook.config")
		# The diag image alone has debugfs (GPIO, pin and UART register dumps over SSH): its
		# baseline is the release one with that single rule waived. The release image is
		# checked against the unchanged baseline above.
		DIAG_BASELINE=$OUT/hardening-baseline-diag.json
		python3 - "$BASELINE" "$DIAG_BASELINE" <<'PYEOF'
import json, sys
b = json.load(open(sys.argv[1], encoding="utf-8"))
assert b["expected_results"]["CONFIG_DEBUG_FS"] == "PASS"
b["expected_results"]["CONFIG_DEBUG_FS"] = "WAIVED"
b.setdefault("waivers", {})["CONFIG_DEBUG_FS"] = (
    "screen-diagnostic bench image only: debugfs for GPIO, pin and UART register dumps"
)
json.dump(b, open(sys.argv[2], "w", encoding="utf-8"), indent=2, sort_keys=True)
PYEOF
	fi
	BASELINE=$DIAG_BASELINE build_variant diag "${DIAG_FRAGS[@]}"
	DIAG_RD=$OUT/bench.cpio.gz
	if [ "$BOARD" != rook ]; then
		DIAG_RD=$OUT/bench-diag.cpio.gz
		bench_ramdisk "$OUT/modules-diag" "$DIAG_RD"
	fi
	DIAG_IMG=boot-$BOARD-bench-diag.img
	# The diag image keeps cpufreq.off=1 and the trial cap: never PACK_FULL.
	python3 "$HERE/pack.py" --board "$BOARD" "${PACK_TRIAL[@]}" \
		--cmdline-append "$DIAG_CMDLINE" \
		"$OUT/Image-diag.gz" "$DTB_OUT" "$DIAG_RD" "$OUT/$DIAG_IMG"
	python3 "$HERE/check-boot.py" --bench --board "$BOARD" --baseline "$DIAG_BASELINE" "$OUT/$DIAG_IMG"
	IMAGES="$IMAGES $DIAG_IMG"
fi

# The release image and source of a trial tree have the trial's patches in them: keep neither under the name a
# release takes.
SRC_FILE=$SRCNAME-source.tar.xz
if [ "${#TRIAL_TREE[@]}" -gt 0 ]; then
	mv "$OUT/$BOOT_IMG" "$OUT/not-for-release-$BOOT_IMG"
	mv "$OUT/$SRC_FILE" "$OUT/not-for-release-$SRC_FILE"
	IMAGES="not-for-release-$IMAGES"
	SRC_FILE=not-for-release-$SRC_FILE
fi

cd "$OUT"
sha256sum $IMAGES Image Image.gz Image.gz-dtb "$(basename "$DTB_OUT")" \
	kernel.config "$REPORT_NAME" "${EXTRA_SUM_FILES[@]}" "$SRC_FILE" > SHA256SUMS
cat SHA256SUMS
