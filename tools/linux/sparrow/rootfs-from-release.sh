#!/bin/bash
# rootfs-from-release.sh — the Smart Clock's root filesystem made from a release's Show root filesystem
# (arm), for an install on the owner's computer (tools/install-sparrow.py) while releases carry no
# sparrow one of their own.
#
#   rootfs-from-release.sh <rootfs-vX.Y.Z.tar.gz> <out.tar.gz> [-i <inputs>] [-b <modules>]
#
# The clock runs the Show's daemon (its board comes from the device tree), so the release's arm root
# filesystem is the clock's but for what deploy-rootfs.sh adds with DEVICE_OVERLAY=tools/linux/sparrow/overlay
# EXTRA_PACKAGES=busybox-extras: overlay/ (etc/techo5/device.conf, T5_BOARD=sparrow, which mkstore.sh
# and slotctl check) laid over it, busybox-extras (udhcpd, for the setup hotspot) added with apk, and the
# Bluetooth modules for the clock's two kernels when build-bt-modules.sh has left them in
# build/sparrow-bt-modules (or -b <dir>); without them the clock runs without Bluetooth.
# Nothing else in it changes. Linux (WSL) with what mkstore.sh needs: qemu-user-static + binfmt for arm,
# Alpine's static apk (inputs/apk.static, tools/fetch-inputs.py), uidmap; network for apk.
set -euo pipefail
umask 022

HERE=$(cd "$(dirname "$0")" && pwd)
INPUTS=$(cd "$HERE/../../.." && pwd)/inputs
BTMODS=$(cd "$HERE/../../.." && pwd)/build/sparrow-bt-modules
INNER=
args=()
while [ $# -gt 0 ]; do
	case "$1" in
	-i) INPUTS=$2; shift 2;;
	-b) BTMODS=$2; shift 2;;
	--inner) INNER=1; shift;;
	*) args+=("$1"); shift;;
	esac
done
[ ${#args[@]} -eq 2 ] || { sed -n '2,16p' "$0" >&2; exit 1; }
SRC=$(cd "$(dirname "${args[0]}")" && pwd)/$(basename "${args[0]}")
OUT=$(cd "$(dirname "${args[1]}")" && pwd)/$(basename "${args[1]}")
APK=${APK:-$INPUTS/apk.static}
say() { echo "rootfs-from-release: $*"; }

if [ -z "$INNER" ]; then
	[ -e /proc/sys/fs/binfmt_misc/qemu-arm ] || { echo "rootfs-from-release: no qemu-arm binfmt" >&2; exit 1; }
	[ -x "$APK" ] || { echo "rootfs-from-release: no $APK (tools/fetch-inputs.py)" >&2; exit 1; }
	map=--map-auto; command -v newuidmap >/dev/null || map=
	exec unshare -Ur $map bash "$0" --inner -i "$INPUTS" -b "$BTMODS" "$SRC" "$OUT"
fi

W=$(mktemp -d)
trap 'rm -rf "$W"' EXIT
R=$W/root
mkdir -p "$R"
tar --numeric-owner -xzf "$SRC" -C "$R"
[ -x "$R/usr/local/bin/techo5" ] && [ -s "$R/etc/techo5-release" ] || { echo "rootfs-from-release: $SRC is not a TECHO5 root filesystem" >&2; exit 1; }
if [ -e "$R/etc/techo5/device.conf" ]; then
	echo "rootfs-from-release: $SRC has a device.conf already: it is a board's, not the Show's" >&2; exit 1
fi
say "from $(cat "$R/etc/techo5-release")"
mv "$R/etc/resolv.conf" "$W/resolv.conf" 2>/dev/null || true
cp /etc/resolv.conf "$R/etc/resolv.conf"
say "apk add busybox-extras"
"$APK" --root "$R" --arch armv7 --no-cache add busybox-extras >/dev/null
rm -f "$R/etc/resolv.conf"
[ -e "$W/resolv.conf" ] || [ -L "$W/resolv.conf" ] && mv "$W/resolv.conf" "$R/etc/resolv.conf"
cp -r "$HERE/overlay/." "$R/"
find "$HERE/overlay" -type f | sed "s|^$HERE/overlay/||" | while read -r f; do sed -i 's/\r$//' "$R/$f"; done
for set in 2020 2021; do # one for each of Lenovo's kernels; device.conf picks
	if [ -s "$BTMODS/$set/bluetooth.ko" ]; then
		install -d -m 755 "$R/lib/modules/4.4.95+/$set/extra"
		install -m 644 "$BTMODS/$set"/{bluetooth,hci_vhci,rfcomm}.ko "$R/lib/modules/4.4.95+/$set/extra/"
		say "Bluetooth modules from $BTMODS/$set"
	else
		say "no Bluetooth modules in $BTMODS/$set (build-bt-modules.sh): no Bluetooth with the $set kernel"
	fi
done
(cd "$R" && tar --numeric-owner -czf "$OUT" .)
say "done: $OUT"
