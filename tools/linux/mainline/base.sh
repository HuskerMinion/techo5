#!/bin/bash
# SPDX-License-Identifier: MIT
#
# base.sh: shared constants and build helpers for TECHO5's mainline 6.18 LTS kernel recipes
# (tools/linux/athena/kernel/build.sh and tools/linux/<soc>/kernel/build.sh).
#
# Every board recipe pins the same kernel.org 6.18.y tarball, checks required netfilter options
# for TECHO5's 32-bit armv7 firewall/hotspot/AirPlay userland, and produces a reproducible GPL
# source archive checked against host path or username leaks.

T5_MAINLINE_KVER=6.18.56
T5_MAINLINE_KURL=https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-$T5_MAINLINE_KVER.tar.xz
T5_MAINLINE_KSHA256=4633bbda2ab95eaf2a7af4041236451d6759c72e6946265531af4b3aacefbf89

# Pinned MT7663 Wi-Fi/Bluetooth firmware from linux-firmware (used by athena, brownie and cannoli).
# Shipped as separate files in the boot image's initramfs under MediaTek's license, never linked in.
T5_MT7663_FW_TAG=20260916
T5_MT7663_FW_URL=https://git.kernel.org/pub/scm/linux/kernel/git/firmware/linux-firmware.git/plain
T5_MT7663_FW_FILES="
5e1a65036ccf9f53a6f69d9d8f75a07f546f9a7cec83ca89f24907925c54f079 mediatek/mt7663_n9_rebb.bin
d8b8488f37f65e41ded9a911950afb000d236b36e5aa94ad9650ad0c3a86fd45 mediatek/mt7663_n9_v3.bin
534f2152f9b0f48dfcec9c1727b0bab9a3727a655d76d5ec818cc39a55602336 mediatek/mt7663pr2h.bin
e812442fd631ecbea7d2898c3168cb5780377378a0eed74c14fe8d8057fe547c mediatek/mt7663pr2h_rebb.bin
a90d3f66704d85889945fec5525ea77622549da83aced1aac99828383f8f1805 LICENSES/LICENCE.mediatek
"
T5_MT7663_RAMDISK_FILES="LICENCE.mediatek mediatek/mt7663_n9_rebb.bin mediatek/mt7663_n9_v3.bin mediatek/mt7663pr2h.bin mediatek/mt7663pr2h_rebb.bin"

# Pinned MT7668 Bluetooth ROM patch from linux-firmware (used on mainline btmtksdio boards).
T5_MT7668_BT_FW_TAG=20260916
T5_MT7668_BT_FW_URL=$T5_MT7663_FW_URL

t5_kbuild_fetch() { # t5_kbuild_fetch URL DEST SHA256
	if [ ! -f "$2" ] || ! echo "$3  $2" | sha256sum -c --quiet - 2>/dev/null; then
		mkdir -p "$(dirname "$2")"
		curl -sSfL -o "$2.part" "$1"
		mv "$2.part" "$2"
	fi
	echo "$3  $2" | sha256sum -c --quiet - || { echo "sha256 mismatch: $2" >&2; exit 1; }
}

# Set KTREE: validate an existing unpacked tree when KTREE is set, or fetch and unpack the pinned
# kernel.org tarball under WORK/linux-<kver>.
t5_kbuild_prepare_tree() { # t5_kbuild_prepare_tree WORK CACHE [KVER KURL KSHA256]
	local work=$1 cache=$2
	local kver=${3:-$T5_MAINLINE_KVER}
	local kurl=${4:-$T5_MAINLINE_KURL}
	local ksha=${5:-$T5_MAINLINE_KSHA256}
	local ver=${kver%%.*} rest=${kver#*.}
	local patchlevel=${rest%%.*} sublevel=${kver##*.}
	if [ -n "${KTREE:-}" ]; then
		KTREE=$(cd "$KTREE" && pwd)
		if ! grep -q "^VERSION = $ver$" "$KTREE/Makefile" ||
		   ! grep -q "^PATCHLEVEL = $patchlevel$" "$KTREE/Makefile" ||
		   ! grep -q "^SUBLEVEL = $sublevel$" "$KTREE/Makefile"; then
			echo "$KTREE is not linux-$kver" >&2
			exit 1
		fi
	else
		t5_kbuild_fetch "$kurl" "$cache/linux-$kver.tar.xz" "$ksha"
		KTREE=$work/linux-$kver
		rm -rf "$KTREE"
		tar -C "$work" -xJf "$cache/linux-$kver.tar.xz"
	fi
}

# Stage firmware files from linux-firmware into STAGE as they appear under lib/firmware in the
# initramfs (LICENSES/LICENCE.mediatek is placed at STAGE/LICENCE.mediatek).
t5_kbuild_stage_firmware() { # t5_kbuild_stage_firmware CACHE FW_TAG FW_URL FW_FILES RAMDISK_FILES STAGE
	local cache=$1 fw_tag=$2 fw_url=$3 fw_files=$4 ramdisk_files=$5 stage=$6
	local fwdir=$cache/linux-firmware-$fw_tag sha path f
	echo "$fw_files" | while read -r sha path; do
		if [ -n "$path" ]; then
			t5_kbuild_fetch "$fw_url/$path?h=$fw_tag" "$fwdir/$path" "$sha"
		fi
	done
	rm -rf "$stage"
	if [ -f "$fwdir/LICENSES/LICENCE.mediatek" ]; then
		install -D -m 644 "$fwdir/LICENSES/LICENCE.mediatek" "$stage/LICENCE.mediatek"
	fi
	for f in $ramdisk_files; do
		[ "$f" = LICENCE.mediatek ] || install -D -m 644 "$fwdir/$f" "$stage/$f"
	done
}

# Strip the build tree's path from debug info so the linker build-id inside the kernel image does
# not depend on where it was built.
t5_kbuild_export_prefix_map() { # t5_kbuild_export_prefix_map KTREE
	export KCFLAGS="-ffile-prefix-map=$1=. -fdebug-prefix-map=$1=. -fmacro-prefix-map=$1=."
	export KAFLAGS="-ffile-prefix-map=$1=. -fdebug-prefix-map=$1=. -fmacro-prefix-map=$1=."
}

t5_kbuild_check_configs() { # t5_kbuild_check_configs CONFIG_FILE WANT...
	local cfg=$1 want
	shift
	for want in "$@"; do
		grep -qxF "$want" "$cfg" || { echo "config check failed: $want" >&2; exit 1; }
	done
}

# Check the built-in netfilter/iptables options required by TECHO5's Wi-Fi firewall
# (techo5-firewall), video decoder fence, sign-in hotspot (nat/mangle/mac), and AirPlay 2 (recent).
# On 64-bit kernels, 32-bit armv7 iptables requires CONFIG_COMPAT and CONFIG_NETFILTER_XTABLES_COMPAT.
t5_kbuild_check_netfilter() { # t5_kbuild_check_netfilter CONFIG_FILE [ARCH]
	local cfg=$1 arch=${2:-${ARCH:-arm64}}
	t5_kbuild_check_configs "$cfg" \
		'CONFIG_NETFILTER=y' 'CONFIG_NETFILTER_XTABLES=y' 'CONFIG_NETFILTER_XTABLES_LEGACY=y' \
		'CONFIG_NF_CONNTRACK=y' 'CONFIG_NETFILTER_XT_MATCH_STATE=y' 'CONFIG_NETFILTER_XT_MATCH_CONNTRACK=y' \
		'CONFIG_NETFILTER_XT_MATCH_OWNER=y' 'CONFIG_NETFILTER_XT_MATCH_RECENT=y' \
		'CONFIG_IP_NF_IPTABLES=y' 'CONFIG_IP_NF_IPTABLES_LEGACY=y' \
		'CONFIG_IP_NF_FILTER=y' 'CONFIG_IP_NF_TARGET_REJECT=y' \
		'CONFIG_IP6_NF_IPTABLES=y' 'CONFIG_IP6_NF_IPTABLES_LEGACY=y' \
		'CONFIG_IP6_NF_FILTER=y' 'CONFIG_IP6_NF_TARGET_REJECT=y' \
		'CONFIG_NF_NAT=y' 'CONFIG_IP_NF_NAT=y' 'CONFIG_IP_NF_TARGET_MASQUERADE=y' \
		'CONFIG_IP_NF_MANGLE=y' 'CONFIG_NETFILTER_XT_MATCH_MAC=y'
	if [ "$arch" = arm64 ]; then
		t5_kbuild_check_configs "$cfg" \
			'CONFIG_COMPAT=y' 'CONFIG_NETFILTER_XTABLES_COMPAT=y'
	fi
}

# Verify a built kernel .config against a recorded hardening & eMMC-protection baseline JSON
# (Rules 11 and 12) and emit the per-board hardening report alongside the built boot image.
t5_kbuild_check_hardening() { # t5_kbuild_check_hardening CONFIG_FILE BASELINE_JSON REPORT_OUT [EXTRA_ARGS...]
	local cfg=$1 baseline=$2 report=$3
	shift 3
	local mainline_dir
	mainline_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
	python3 -B "$mainline_dir/check_hardening.py" \
		--baseline "$baseline" \
		--report "$report" \
		"$@" \
		"$cfg"
}

# Generate the attested release-asset per-board kernel hardening report (comparing .config or
# boot-<board>.img against kernel/configs/hardening.config, kernel-hardening-checker reference
# controls, and the recorded per-board baseline JSON) and optionally record it in SHA256SUMS.
t5_kbuild_hardening_report() { # t5_kbuild_hardening_report INPUT BASELINE_JSON REPORT_OUT [EXTRA_ARGS...]
	local input=$1 baseline=$2 report=$3
	shift 3
	local mainline_dir
	mainline_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
	python3 -B "$mainline_dir/hardening_report.py" \
		--baseline "$baseline" \
		--output "$report" \
		"$@" \
		"$input"
}

# Unpack the generated GPL *-source.tar.xz archive into an isolated directory, rebuild from that
# archive alone, and compare SHA-256 hashes against OUT (Rule 11 reproducibility proof).
t5_kbuild_verify_source_rebuild() { # t5_kbuild_verify_source_rebuild ARGS...
	local mainline_dir
	mainline_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
	bash "$mainline_dir/verify_source_rebuild.sh" "$@"
}

# Pack the whole patched kernel tree for the GPL offer, with OUT/kernel.config stored inside as
# CONFIG_NAME (e.g. techo5-athena.config), reproducibly, and verify no build-host paths or user
# names leaked into the archive compared to kernel.org's upstream tarball.
t5_kbuild_pack_source() { # t5_kbuild_pack_source KTREE WORK CACHE OUT SRCNAME CONFIG_NAME [KVER KURL KSHA256]
	local ktree=$1 work=$2 cache=$3 out=$4 srcname=$5 cfgname=$6
	local kver=${7:-$T5_MAINLINE_KVER}
	local kurl=${8:-$T5_MAINLINE_KURL}
	local ksha=${9:-$T5_MAINLINE_KSHA256}
	local srctar=$out/$srcname-source.tar.xz
	local pkg=$work/source-pkg
	rm -rf "$pkg" && mkdir -p "$pkg"
	cp -a "$ktree" "$pkg/$srcname"
	make -s ${LLVM:+LLVM="$LLVM"} -C "$pkg/$srcname" distclean
	# distclean leaves kernel images behind (seen in v1.2.16's source tarball).
	rm -f "$pkg/$srcname"/arch/arm64/boot/Image "$pkg/$srcname"/arch/arm64/boot/Image.gz \
		"$pkg/$srcname"/arch/arm/boot/Image "$pkg/$srcname"/arch/arm/boot/zImage
	cp "$out/kernel.config" "$pkg/$srcname/$cfgname"
	tar -C "$pkg" --sort=name --mtime="$KBUILD_BUILD_TIMESTAMP" --owner=0 --group=0 --numeric-owner \
		--mode='go-w,a+rX' --format=gnu -cf - "$srcname" | xz -T1 -6 > "$srctar.part"
	mv "$srctar.part" "$srctar"

	# Ensure the upstream tarball is present when KTREE was used in place, then verify no path or
	# user name of the build host appears beyond what kernel.org's tarball already contains.
	t5_kbuild_fetch "$kurl" "$cache/linux-$kver.tar.xz" "$ksha"
	local pat n ours theirs names
	_t5_esc() { printf '%s' "$1" | sed 's/[][\.*^$+?(){}|]/\\&/g'; }
	pat="/home/|relbuild|$(_t5_esc "$work")|$(_t5_esc "$ktree")"
	for n in "$(id -un)" "${USER:-}" "${SUDO_USER:-}"; do
		case "$n" in ""|root|techo5) ;; *) pat="$pat|\b$(_t5_esc "$n")\b";; esac
	done
	_t5_count() { grep -aoiE "$pat" | tr 'A-Z' 'a-z' | sort | uniq -c; }
	ours=$(tar -xJOf "$srctar" | _t5_count || true)
	theirs=$(tar -xJOf "$cache/linux-$kver.tar.xz" | _t5_count || true)
	names=$(tar -tJf "$srctar" | grep -iE "$pat" || true)
	if [ -n "$names" ] || [ "$ours" != "$theirs" ]; then
		echo "$srctar carries something of this computer:" >&2
		echo "  kernel.org's: $theirs" >&2
		echo "  ours: $ours" >&2
		[ -z "$names" ] || echo "  in names: $(echo "$names" | head -5)" >&2
		exit 1
	fi
	rm -rf "$pkg"
}
