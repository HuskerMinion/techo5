#!/bin/sh
# SPDX-License-Identifier: MIT
#
# Shared by the cronos 6.18 release init (sysinit/init) and the trial inits' system mode
# (bench/init on cronos, bench/init-rook on the Echo Spot). Sourced, never run. The caller defines log()
# and, in PID 1's busy loops, beat(). The board is the ramdisk's /board (build.sh writes it): "cronos",
# "checkers" (Echo Show 5 1st gen), "crown" (Echo Show 8 1st gen) or "rook" (Echo Spot). With any other the library defines nothing and
# returns 1 with SL_WHY set: the caller must check the status of ".".
#
# What the full system needs from the initramfs, once the boot slot is safe:
#   - the partitions by GPT name (never by number),
#   - the 6.18 slot pair (/store/slots/618, 618b; sl_choose_slot), checked against the running kernel,
#   - a firmware view in /run/fw (firmware_class path): the unit's MT7668 files from the store, a
#     wifi.cfg without P2P, regulatory.db from the slot, and the mic FPGA program copied from
#     /data/techo5-linux/fw after its SHA-256 matched the pinned one (install-fpga-fw.sh put it
#     there; it is Amazon's and is in no image),
#   - display and audio modules from the slot's module tree, where the kernel has them as modules.
# Wi-Fi (mt76x8_wlan.ko) and Bluetooth (btmtk.ko, btmtksdio.ko, after wlan0) are loaded by the
# rootfs's boot.sh from the same module tree, in that order.
# The Echo Spot (rook) differs: its kernel has no modules (Wi-Fi brcmfmac and Bluetooth hci_bcm are built
# in), its firmware view holds the unit's BCM43569A2 files, its mic FPGA program is the 6-channel v183
# one, and its radios need a nudge once that view is in place (sl_rook_radios).

SL_SLOT_NAME=618
SL_SLOT_DIR=/store/slots/$SL_SLOT_NAME
SL_BOARD=$(head -n 1 /board 2>/dev/null | tr -d '\r \t')
SL_SYS=/sys
# SL_FPGA_HOW is the command that stores the board's program, for the messages.
case "$SL_BOARD" in
rook)
	SL_FPGA_NAME=i2s_to_spi_6ch_v183.bin
	SL_FPGA_LEN=30964
	SL_FPGA_SHA=58d6afad21d97e87f8d996aec9ea6293943ab9135d2f3dba719eebd047d854b8
	SL_FPGA_HOW="install-fpga-fw.sh --board rook"
	SL_ROOTFS_KEY=arm-rook618
	;;
cronos)
	SL_FPGA_NAME=i2s_to_spi_4ch_v208.bin
	SL_FPGA_LEN=30962
	SL_FPGA_SHA=0c07cb13b0656a326edc8023511903c7a7111ca013c94e9594057081afd6408b
	SL_FPGA_HOW=install-fpga-fw.sh
	SL_ROOTFS_KEY=arm-cronos618
	;;
checkers)
	SL_FPGA_NAME=i2s_to_spi_4ch_v193.bin
	SL_FPGA_LEN=30961
	SL_FPGA_SHA=d0afcb0543f09040e75c4176b36adaf3367e060c71d21b3b9de792d5823ee145
	SL_FPGA_HOW="install-fpga-fw.sh --board checkers"
	SL_ROOTFS_KEY=arm-checkers618
	;;
crown)
	# The same program as the Spot's: 6 channels, 4 microphones.
	SL_FPGA_NAME=i2s_to_spi_6ch_v183.bin
	SL_FPGA_LEN=30964
	SL_FPGA_SHA=58d6afad21d97e87f8d996aec9ea6293943ab9135d2f3dba719eebd047d854b8
	SL_FPGA_HOW="install-fpga-fw.sh --board crown"
	SL_ROOTFS_KEY=arm-crown618
	;;
*)
	SL_WHY="unknown board in /board: '${SL_BOARD:-nothing}' (expected cronos, checkers, crown or rook)"
	return 1
	;;
esac
SL_FPGA_DATA=/data/techo5-linux/fw/$SL_FPGA_NAME
SL_FPGA=unknown
SL_WHY=
SL_DISP_MODS="mtk-smi mtk_iommu mtk-mmsys mtk-mutex phy-mtk-mipi-dsi-drv pwm-mtk-disp pwm_bl panel-sitronix-st7701 mediatek-drm"
SL_AUDIO_MODS="snd-soc-mt8163-afe snd-soc-tlv320aic3101 snd-soc-mt8163-amzn-spi snd-soc-mt8163-amzn-show"

# sl_part_by_name NAME: the /dev node of the one partition whose GPT name is NAME (nothing if none or several).
sl_part_by_name() {
	sl_n=0
	sl_dev=""
	for sl_ue in /sys/class/block/mmcblk*p*/uevent; do
		[ -r "$sl_ue" ] || continue
		if grep -qx "PARTNAME=$1" "$sl_ue" 2>/dev/null; then
			sl_d=${sl_ue%/uevent}
			sl_dev=/dev/${sl_d##*/}
			sl_n=$((sl_n + 1))
		fi
	done
	[ "$sl_n" = 1 ] && echo "$sl_dev"
	return 0
}

# The 6.18 rootfs pair: /store/slots/618 and /store/slots/618b, /store/active618 naming the one to boot
# (absent or anything else: 618), /store/slots/<x>.state = good | trial <tries left> | bad, as slotctl
# keeps them (tools/linux/slotctl). The init only READS them: a try is taken by boot.sh (slotctl next),
# which also marks the slot this chooser skipped bad. A slot with no tries left or marked bad is
# skipped for the other one when that is good and passes the kernel check; a slot that never reaches
# boot.sh takes no try, so the init also falls back, in the same boot, from one that fails the check.

# sl_state SLOT: the slot's state: good, bad, "trial <n>" or none (absent or anything else).
sl_state() {
	sl_s=$(head -n 1 "/store/slots/$1.state" 2>/dev/null | tr -d '\r')
	case "$sl_s" in
	good|bad) echo "$sl_s" ;;
	trial\ [0-9]|trial\ [0-9][0-9]) echo "$sl_s" ;;
	*) echo none ;;
	esac
}

# sl_may_boot SLOT: the state lets the slot boot: good, or a trial with a try left.
sl_may_boot() {
	sl_st=$(sl_state "$1")
	case "$sl_st" in
	good) return 0 ;;
	trial*) [ "${sl_st#trial }" -gt 0 ] ;;
	*) return 1 ;;
	esac
}

# sl_choose_slot: sets SL_SLOT_NAME and SL_SLOT_DIR to the slot to boot, SL_CHOICE to why; returns 1
# (SL_WHY says why) when none can. Order: the active slot if its state lets it boot and it passes
# sl_slot_check, else the other one on the same terms; and last, a slot whose tries ran out ("trial 0",
# intact) that passes the check, so boot.sh runs in it: it is the only one a new kernel matches, and the
# kernel package's rollback (techo5 tools kernel boot) needs userspace to put the old kernel back.
# A slot marked bad is never the last resort.
sl_choose_slot() {
	sl_act=$(head -n 1 /store/active618 2>/dev/null | tr -d ' \r\t')
	case "$sl_act" in 618|618b) ;; *) sl_act=618 ;; esac
	if [ "$sl_act" = 618 ]; then sl_oth=618b; else sl_oth=618; fi
	SL_CHOICE=""
	SL_WHY=""
	for sl_c in "$sl_act" "$sl_oth"; do
		if ! sl_may_boot "$sl_c"; then
			SL_CHOICE="$SL_CHOICE; $sl_c is $(sl_state "$sl_c")"
			continue
		fi
		if sl_slot_check "/store/slots/$sl_c"; then
			SL_SLOT_NAME=$sl_c
			SL_SLOT_DIR=/store/slots/$sl_c
			[ "$sl_c" = "$sl_act" ] || SL_CHOICE="$SL_CHOICE; falling back to $sl_c"
			return 0
		fi
		SL_CHOICE="$SL_CHOICE; $sl_c: $SL_WHY"
	done
	for sl_c in "$sl_act" "$sl_oth"; do
		[ "$(sl_state "$sl_c")" = "trial 0" ] && sl_slot_check "/store/slots/$sl_c" || continue
		SL_SLOT_NAME=$sl_c
		SL_SLOT_DIR=/store/slots/$sl_c
		SL_CHOICE="$SL_CHOICE; no slot with tries left matches this kernel: $sl_c, so that boot.sh can put the kernel back"
		return 0
	done
	SL_WHY="no 6.18 slot can boot$SL_CHOICE"
	return 1
}

# sl_fpga_ok FILE: the file has the pinned length and SHA-256.
sl_fpga_ok() {
	[ -f "$1" ] || return 1
	[ "$(wc -c < "$1" 2>/dev/null | tr -d ' ')" = "$SL_FPGA_LEN" ] || return 1
	[ "$(sha256sum < "$1" 2>/dev/null | cut -d' ' -f1)" = "$SL_FPGA_SHA" ]
}

# sl_kernel_build_fits ROOT: the slot's modules are for this very kernel build, not only its release string
# (two builds share it, and CONFIG_MODVERSIONS is off, so a module of the other build would load and
# misbehave). The kernel's build id is the "#N" of `uname -v` (tools/linux/mt8163/kernel/build.sh: a hash of
# the kernel's inputs); the slot records it in etc/techo5/kernel-build. A slot without the file predates
# build ids and fits only a kernel that has none (the old fixed "#1", or no readable id). Sets SL_WHY.
sl_kernel_build_fits() {
	sl_kb=$(uname -v 2>/dev/null | sed -n 's/^#\([0-9][0-9]*\)[^0-9].*/\1/p;s/^#\([0-9][0-9]*\)$/\1/p' | head -n 1)
	if [ -f "$1/etc/techo5/kernel-build" ]; then
		sl_sb=$(head -n 1 "$1/etc/techo5/kernel-build" | tr -d ' \r\t')
		[ "$sl_sb" = "$sl_kb" ] && return 0
		SL_WHY="slot is for kernel build #${sl_sb:-?} and this kernel is #${sl_kb:-?}"
		return 1
	fi
	case "$sl_kb" in ""|1) return 0 ;; esac
	SL_WHY="slot predates kernel build ids and this kernel is build #$sl_kb"
	return 1
}

# sl_slot_check ROOT: the third slot is a 6.18 root for THIS kernel. Sets SL_WHY on failure.
# The key is the board's (arm-cronos618, arm-checkers618, arm-crown618, or arm-rook618 on the Spot). The Spot's kernel has no modules,
# so its slot has no module tree to check; the build id check (sl_kernel_build_fits) holds on both.
sl_slot_check() {
	sl_r=$1
	[ -d "$sl_r" ] || { SL_WHY="no $sl_r"; return 1; }
	{ [ -x "$sl_r/sbin/init" ] || [ -L "$sl_r/sbin/init" ]; } || { SL_WHY="slot has no /sbin/init"; return 1; }
	[ "$(cat "$sl_r/etc/techo5/kernel-release" 2>/dev/null)" = "$(uname -r)" ] ||
		{ SL_WHY="slot is not for kernel $(uname -r) (kernel-release: $(cat "$sl_r/etc/techo5/kernel-release" 2>/dev/null))"; return 1; }
	grep -qx "T5_ROOTFS_KEY=$SL_ROOTFS_KEY" "$sl_r/etc/techo5/device.conf" 2>/dev/null ||
		{ SL_WHY="slot is not an $SL_ROOTFS_KEY root"; return 1; }
	sl_kernel_build_fits "$sl_r" || return 1
	[ "$SL_BOARD" = rook ] && return 0
	[ -f "$sl_r/lib/modules/$(uname -r)/extra/mt76x8_wlan.ko" ] || { SL_WHY="slot has no mt76x8_wlan.ko for $(uname -r)"; return 1; }
	[ -f "$sl_r/lib/modules/$(uname -r)/modules.dep" ] || { SL_WHY="slot has no modules.dep for $(uname -r)"; return 1; }
	return 0
}

# sl_stage_fw SLOT_ROOT: build /run/fw and point firmware_class at it. Needs /store (and /data, read
# only is fine) mounted. Sets SL_FPGA to ok, missing or bad. Returns 1 when the Wi-Fi files (MT7668, or the
# Spot's BCM43569A2) are not in the store (no Wi-Fi without them); the caller decides what that means.
sl_stage_fw() {
	sl_slot=$1
	sl_fwdir=""
	if [ "$SL_BOARD" = rook ]; then
		sl_rook_fw
	else
		for sl_d in /store/vendor/firmware /store/slots/a/vendor/firmware /store/slots/b/vendor/firmware /store/system/vendor/firmware; do
			if [ -f "$sl_d/WIFI_RAM_CODE_MT7668.bin" ]; then
				sl_fwdir=$sl_d
				break
			fi
		done
	fi
	mkdir -p -m 0755 /run/fw /run/fw/mediatek
	if [ -n "$sl_fwdir" ] && [ "$SL_BOARD" != rook ]; then
		for sl_f in "$sl_fwdir"/*; do
			[ -e "$sl_f" ] || continue
			sl_b=${sl_f##*/}
			[ "$sl_b" = wifi.cfg ] && continue
			ln -sf "$sl_f" "/run/fw/$sl_b" 2>/dev/null
		done
		if [ -d "$sl_fwdir/mediatek" ]; then
			for sl_f in "$sl_fwdir/mediatek"/*; do
				[ -e "$sl_f" ] || continue
				ln -sf "$sl_f" "/run/fw/mediatek/${sl_f##*/}" 2>/dev/null
			done
		fi
		{
			[ -f "$sl_fwdir/wifi.cfg" ] && { grep -v '^RegP2pIfAtProbe' "$sl_fwdir/wifi.cfg" 2>/dev/null || true; }
			echo "RegP2pIfAtProbe 0"
		} > /run/fw/wifi.cfg
		chmod 0644 /run/fw/wifi.cfg
	fi
	# The wireless regulatory database (ISC licensed, linux-firmware) comes with the slot.
	for sl_f in regulatory.db regulatory.db.p7s; do
		[ -f "$sl_slot/lib/firmware/$sl_f" ] && ln -sf "$sl_slot/lib/firmware/$sl_f" "/run/fw/$sl_f"
	done
	# The mic FPGA program: copied (not linked), after its hash matched, so a later change to /data
	# cannot swap it under the driver.
	if [ -f "$SL_FPGA_DATA" ]; then
		if sl_fpga_ok "$SL_FPGA_DATA" && cp "$SL_FPGA_DATA" "/run/fw/$SL_FPGA_NAME.part" &&
			sl_fpga_ok "/run/fw/$SL_FPGA_NAME.part" && mv -f "/run/fw/$SL_FPGA_NAME.part" "/run/fw/$SL_FPGA_NAME"; then
			SL_FPGA=ok
		else
			rm -f "/run/fw/$SL_FPGA_NAME.part"
			SL_FPGA=bad
		fi
	else
		SL_FPGA=missing
	fi
	printf '%s' /run/fw > /sys/module/firmware_class/parameters/path 2>/dev/null
	log "firmware view /run/fw from ${sl_fwdir:-NOWHERE}; fpga program: $SL_FPGA; regulatory.db: $([ -e /run/fw/regulatory.db ] && echo yes || echo no)"
	[ -n "$sl_fwdir" ]
}

# sl_rook_fw: the Spot's part of sl_stage_fw. Finds the unit's BCM43569A2 files (the Wi-Fi firmware and
# NVRAM brcmfmac asks for, kernel patch 0014, and the Bluetooth .hcd patch hci_bcm asks for) in the store,
# read-only, where the 4.9 system keeps them, and links every file of that directory (and of its brcm/,
# if any) into /run/fw. The directory is the first with bcm43569a2-firmware.bin (also in brcm/) or, as the
# bench trial accepts, brcm/brcmfmac43569.bin. No wifi.cfg: that is the MT7668's. Sets sl_fwdir (empty when
# none is found).
sl_rook_fw() {
	for sl_d in /store/vendor/firmware /store/slots/a/vendor/firmware /store/slots/b/vendor/firmware /store/system/vendor/firmware; do
		if [ -f "$sl_d/bcm43569a2-firmware.bin" ] || [ -f "$sl_d/brcm/bcm43569a2-firmware.bin" ] ||
			[ -f "$sl_d/brcm/brcmfmac43569.bin" ]; then
			sl_fwdir=$sl_d
			break
		fi
	done
	mkdir -p -m 0755 /run/fw
	[ -n "$sl_fwdir" ] || return 0
	for sl_f in "$sl_fwdir"/*; do
		[ -f "$sl_f" ] || continue
		ln -sf "$sl_f" "/run/fw/${sl_f##*/}" 2>/dev/null
	done
	if [ -d "$sl_fwdir/brcm" ]; then
		mkdir -p -m 0755 /run/fw/brcm
		for sl_f in "$sl_fwdir/brcm"/*; do
			[ -f "$sl_f" ] || continue
			ln -sf "$sl_f" "/run/fw/brcm/${sl_f##*/}" 2>/dev/null
		done
	fi
	return 0
}

# sl_rook_radios: the Spot's Wi-Fi and Bluetooth, once sl_stage_fw has put firmware_class.path in place.
# Both drivers are built in and probe before any firmware path exists:
#   - brcmfmac finds no firmware and makes no wlan0. Pulsing the wlan rfkill (WL_REG_ON, rfkill-usb-wlan)
#     makes the chip enumerate again on USB, now with the path set (the Spot's bench trials). Only when
#     wlan0 is missing; then up to 20 s for it.
#   - hci_bcm answers without its patch ("patchram not loaded yet"). Binding the serdev device again runs
#     its setup anew, which loads the .hcd (about 5 s). Only when the kernel log says so; the bind runs in
#     the background (PID 1 never waits on the driver), then up to 15 s for "BCM: Bluetooth up".
# Neither is fatal. Sets SL_WLAN (up, missing) and SL_BT (up, rebound-not-up, as-is, no-driver).
sl_rook_radios() {
	SL_WLAN=missing
	if [ ! -e "$SL_SYS/class/net/wlan0" ]; then
		sl_pulsed=""
		for sl_rf in "$SL_SYS"/class/rfkill/rfkill*; do
			[ "$(cat "$sl_rf/type" 2>/dev/null)" = wlan ] || continue
			echo 0 > "$sl_rf/state" 2>/dev/null
			sleep 1
			echo 1 > "$sl_rf/state" 2>/dev/null
			sl_pulsed="$sl_pulsed $(cat "$sl_rf/name" 2>/dev/null)"
		done
		log "radios: no wlan0 yet; pulsed the wlan rfkill:${sl_pulsed:- none found}"
		sl_i=0
		while [ "$sl_i" -lt 40 ] && [ ! -e "$SL_SYS/class/net/wlan0" ]; do
			beat
			sleep 0.5
			sl_i=$((sl_i + 1))
		done
	fi
	[ -e "$SL_SYS/class/net/wlan0" ] && SL_WLAN=up
	log "radios: wlan0 $SL_WLAN"
	SL_BT=as-is
	sl_drv=$SL_SYS/bus/serial/drivers/hci_uart_bcm
	if [ ! -d "$sl_drv" ]; then
		SL_BT=no-driver
	elif dmesg 2>/dev/null | grep -q 'BCM: Bluetooth up:'; then
		SL_BT=up
	elif dmesg 2>/dev/null | grep -q 'patchram not loaded'; then
		sl_sd=""
		for sl_s in "$sl_drv"/serial*; do
			[ -e "$sl_s" ] && sl_sd=${sl_s##*/} && break
		done
		if [ -n "$sl_sd" ]; then
			( echo "$sl_sd" > "$sl_drv/unbind" 2>/dev/null; echo "$sl_sd" > "$sl_drv/bind" 2>/dev/null ) &
			sl_bpid=$!
			SL_BT=rebound-not-up
			sl_i=0
			while [ "$sl_i" -lt 15 ]; do
				beat
				sleep 1
				dmesg 2>/dev/null | grep -q 'BCM: Bluetooth up:' && { SL_BT=up; break; }
				sl_i=$((sl_i + 1))
			done
			# The init kills everything left before switch_root: a rebind still between its unbind and its
			# bind would leave Bluetooth unbound until the next boot. Up to 15 s more for it to finish.
			sl_i=0
			while [ "$sl_i" -lt 15 ] && kill -0 "$sl_bpid" 2>/dev/null; do
				beat
				sleep 1
				sl_i=$((sl_i + 1))
			done
			kill -0 "$sl_bpid" 2>/dev/null && SL_BT=rebind-unfinished
		fi
	fi
	log "radios: bluetooth $SL_BT"
	return 0
}

# sl_load_modules ROOT LIST...: load each listed module that the slot's module tree has, in the given
# order (a module the kernel has built in is not in modules.dep and is skipped). The slot's tree is
# bound over the initramfs's /lib/modules while this runs; ROOT "-" uses the initramfs's own tree.
sl_load_modules() {
	sl_root=$1
	shift
	sl_krel=$(uname -r)
	sl_bound=0
	if [ "$sl_root" != - ]; then
		[ -f "$sl_root/lib/modules/$sl_krel/modules.dep" ] || return 0
		mkdir -p /lib/modules
		mount --bind "$sl_root/lib/modules" /lib/modules 2>/dev/null || { log "modules: cannot bind $sl_root/lib/modules"; return 1; }
		sl_bound=1
	fi
	[ -f "/lib/modules/$sl_krel/modules.dep" ] || return 0
	sl_ok=""
	sl_bad=""
	for sl_m in "$@"; do
		grep -q "/$sl_m\.ko\|/$(echo "$sl_m" | tr - _)\.ko" "/lib/modules/$sl_krel/modules.dep" 2>/dev/null || continue
		if timeout 30 modprobe "$sl_m" >/run/modprobe.log 2>&1; then
			sl_ok="$sl_ok $sl_m"
		else
			sl_bad="$sl_bad $sl_m($(tail -1 /run/modprobe.log 2>/dev/null | cut -c1-60))"
		fi
	done
	[ "$sl_bound" = 1 ] && umount /lib/modules 2>/dev/null
	log "modules loaded:${sl_ok:- none}${sl_bad:+; FAILED:$sl_bad}"
	return 0
}
