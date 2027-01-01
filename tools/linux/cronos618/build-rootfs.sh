#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
#
# Build the root filesystem of the Echo Show 5 2nd gen (cronos) for TECHO5's Linux 6.18 kernel.
#
#   MODULES_TGZ=<out>/rootfs-modules-cronos.tar.gz KERNEL_IMAGE=<out>/boot-cronos.img \
#       tools/linux/cronos618/build-rootfs.sh [--version vX.Y.Z] OUT.tar.gz
#
# It is tools/linux/deploy-rootfs.sh with this directory's overlay (device.conf: board cronos618, update
# key arm-cronos618, Bluetooth as modules after Wi-Fi; mdev rules for /dev/dri, V4L2 and sound) and the
# kernel's module tree, which mkrootfs.sh indexes (depmod) and records in etc/techo5/kernel-release. The
# regulatory database comes from Alpine's wireless-regdb, its ISC license beside it.
#
# KERNEL_IMAGE is the release boot image of the same build as MODULES_TGZ (boot-cronos.img). It goes into the
# rootfs as usr/share/techo5/kernel/boot-cronos.img with its .sha256, and an update of a unit already on 6.18
# writes it to the boot partition together with the slot (echod/internal/update/kernel, Prepare): the
# modules in the slot fit only that kernel. Required (build-rootfs.sh refuses without it) unless
# ALLOW_NO_KERNEL=1, for a rootfs that only a unit with the same kernel may take.
#
# The result is for the 6.18 pair of a store, /store/slots/618 and 618b, which only the 6.18 init mounts; it never
# goes into a 4.9 slot (slotctl checks T5_BOARD, and the init checks the key and the kernel release).
# The mic FPGA program is not in it, or in any image: install-fpga-fw.sh puts the unit's own in /data.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
VERSION_ARGS=()
if [ "${1:-}" = --version ]; then
	VERSION_ARGS=(--version "$2")
	shift 2
fi
[ $# -eq 1 ] || { echo "usage: MODULES_TGZ=... KERNEL_IMAGE=... $0 [--version vX.Y.Z] OUT.tar.gz" >&2; exit 2; }
[ -n "${KERNEL_IMAGE:-}" ] || [ "${ALLOW_NO_KERNEL:-}" = 1 ] ||
	{ echo "KERNEL_IMAGE=<out>/boot-cronos.img is needed (or ALLOW_NO_KERNEL=1 for a rootfs that updates a unit with the same kernel only)" >&2; exit 2; }
export DEVICE_OVERLAY=$HERE/overlay
exec "$HERE/../deploy-rootfs.sh" --out "$1" "${VERSION_ARGS[@]}"
