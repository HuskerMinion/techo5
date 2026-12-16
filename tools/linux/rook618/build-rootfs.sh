#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
#
# Build the root filesystem of the Echo Spot 1st gen (rook) for TECHO5's Linux 6.18 kernel.
#
#   KERNEL_ID_TGZ=<out>/rootfs-kernelid-rook.tar.gz KERNEL_IMAGE=<out>/boot-rook.img \
#       tools/linux/rook618/build-rootfs.sh [--version vX.Y.Z] OUT.tar.gz
#
# It is tools/linux/deploy-rootfs.sh with the Spot's daemon (BUILD_TAGS=spot) and this directory's overlay
# (device.conf: board rook618, update key arm-rook618, Wi-Fi and Bluetooth built into the kernel; mdev rules
# for /dev/dri, V4L2 and sound). The kernel has no modules, so instead of a module tree the root carries
# the kernel's id from KERNEL_ID_TGZ (tools/linux/mt8163/kernel/build.sh's rootfs-kernelid-rook.tar.gz):
# etc/techo5/kernel-release and etc/techo5/kernel-build, which the 6.18 init checks against the running
# kernel. The regulatory database comes from Alpine's wireless-regdb, its ISC license beside it.
#
# KERNEL_IMAGE is the release boot image of the same build as KERNEL_ID_TGZ (boot-rook.img, the release init in
# its ramdisk). It goes into the rootfs as usr/share/techo5/kernel/boot-rook.img with its .sha256, and an update
# of a unit already on 6.18 writes it to the boot partition together with the slot: the slot's kernel id fits
# only that kernel. Required (build-rootfs.sh refuses without it) unless ALLOW_NO_KERNEL=1, for a rootfs that only
# a unit with the same kernel may take (the trial's slot, written by a host script).
# The result is for the 6.18 pair (/store/slots/618, 618b) only; it never goes into a 4.9 slot. Build it from the same TECHO5 version
# as the unit's active 4.9 slot: both read and write the same /data. The mic FPGA program is not in it, or in
# any image: install-fpga-fw.sh --board rook puts the unit's own in /data.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
VERSION_ARGS=()
if [ "${1:-}" = --version ]; then
	VERSION_ARGS=(--version "$2")
	shift 2
fi
[ $# -eq 1 ] || { echo "usage: KERNEL_ID_TGZ=... KERNEL_IMAGE=... $0 [--version vX.Y.Z] OUT.tar.gz" >&2; exit 2; }
[ -n "${KERNEL_ID_TGZ:-}" ] || { echo "KERNEL_ID_TGZ=<out>/rootfs-kernelid-rook.tar.gz is needed" >&2; exit 2; }
[ -n "${KERNEL_IMAGE:-}" ] || [ "${ALLOW_NO_KERNEL:-}" = 1 ] ||
	{ echo "KERNEL_IMAGE=<out>/boot-rook.img is needed (or ALLOW_NO_KERNEL=1 for a rootfs that updates a unit with the same kernel only)" >&2; exit 2; }
export BUILD_TAGS=spot
export DEVICE_OVERLAY=$HERE/overlay
exec "$HERE/../deploy-rootfs.sh" --out "$1" "${VERSION_ARGS[@]}"
