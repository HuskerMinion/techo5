#!/bin/sh
# techo5-thread.sh - bring up the Qorvo GP712 802.15.4 radio (Thread/Zigbee) on the
# Alpine system. The GP712 sits on SPI (DT node /spi@1100a000/spi@0, qorvo,gp712); its
# host-MAC driver is a set of out-of-tree GPL modules shipped in Fire OS (system_a). The
# kernel is Amazon's own (4.9.77+), so the modules insmod directly, as the audio DSP HAL
# does. This leaves the radio ready at /dev/gp (+ /dev/gpK7C); the Thread border router
# (otbr-agent + Amazon's matched ot-rcp) is a separate, later step.
#
# Best-effort: never blocks or fails the boot (exits 0).

MODDIR=/lib/modules/$(uname -r)
SYSA=/dev/mmcblk0p13
# The four modules, in dependency load order.
MODS="gp712_osal gp712_osaloem gp712_regaccess gp712_mac"

log() { echo "techo5-thread: $*" > /dev/kmsg 2>/dev/null; echo "techo5-thread: $*"; }

# Already up? Nothing to do.
if [ -c /dev/gp ] && grep -q GP712 /proc/modules 2>/dev/null; then
	log "GP712 radio already up"
	exit 0
fi

# Adopt the modules from Fire OS (system_a) if they are not already on the module path.
# They are Amazon's/Qorvo's and are never shipped in the repo.
missing=0
for m in $MODS; do [ -f "$MODDIR/$m.ko" ] || missing=1; done
if [ "$missing" = 1 ]; then
	log "adopting GP712 modules from system_a"
	mkdir -p "$MODDIR" /mnt/sysa
	mount -t ext4 -o ro "$SYSA" /mnt/sysa 2>/dev/null || mount -o ro "$SYSA" /mnt/sysa 2>/dev/null
	for m in $MODS; do cp -f "/mnt/sysa/system/lib/modules/$m.ko" "$MODDIR/" 2>/dev/null || true; done
	umount /mnt/sysa 2>/dev/null || true
fi

# Load them in order (skip any already loaded).
for m in $MODS; do
	[ -f "$MODDIR/$m.ko" ] || { log "missing $m.ko; radio not started"; exit 0; }
	insmod "$MODDIR/$m.ko" 2>/dev/null || true
done

# The driver registers char devices with dynamically-allocated majors (alloc_chrdev_region),
# and Alpine's busybox mdev does not auto-create the nodes, so read the majors back from
# /proc/devices and mknod by hand: name "GP" -> /dev/gp (MAC), name "gp" -> /dev/gpK7C (RAD).
major_for() { awk -v n="$1" '$2==n {print $1; exit}' /proc/devices; }
gpmaj=$(major_for GP)
radmaj=$(major_for gp)
[ -n "$gpmaj" ]  && { rm -f /dev/gp;    mknod /dev/gp    c "$gpmaj"  0; }
[ -n "$radmaj" ] && { rm -f /dev/gpK7C; mknod /dev/gpK7C c "$radmaj" 0; }

if [ -c /dev/gp ]; then
	log "GP712 radio up: /dev/gp c $gpmaj,0  /dev/gpK7C c $radmaj,0  ($(grep -m1 'GP RAD' /dev/kmsg 2>/dev/null))"
else
	log "warning: GP712 loaded but /dev/gp not created (major GP=$gpmaj)"
fi
exit 0
