#!/bin/bash
# rootfs-from-release.sh — the Smart Display 7's root filesystem made from a release's Show root filesystem
# (arm), while releases carry no ivy one of their own.
#
#   ECHOD=<echod-arm-ivy> rootfs-from-release.sh <rootfs-vX.Y.Z.tar.gz> <out.tar.gz> [-i <inputs>] [-b <modules>]
#
# The display runs the Show's daemon, so the release's arm root filesystem is the display's but for
# overlay/ (etc/techo5/device.conf, T5_BOARD=ivy, which mkstore.sh and slotctl check) laid over it,
# busybox-extras (udhcpd, for the setup hotspot) added with apk, the daemon given in ECHOD where the
# release's does not know this board yet, this tree's boot scripts, slotctl, bootctl and techo5-lib.sh (they
# go together, and a release's may not have the guard its Bluetooth modules load behind), and the sets of
# Bluetooth modules there are in build/ivy-bt-modules (build-bt-modules.sh here, or -b <dir>), one for each of
# Lenovo's kernels, `factory` and `retail`; a display without a set for its kernel runs without Bluetooth.
# Nothing else in it changes. Linux (WSL) with what mkstore.sh needs: qemu-user-static + binfmt for arm,
# Alpine's static apk (inputs/apk.static, tools/fetch-inputs.py), uidmap; network for apk.
set -euo pipefail
umask 022

HERE=$(cd "$(dirname "$0")" && pwd)
INPUTS=$(cd "$HERE/../../.." && pwd)/inputs
BTMODS=$(cd "$HERE/../../.." && pwd)/build/ivy-bt-modules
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
[ ${#args[@]} -eq 2 ] || { sed -n '2,15p' "$0" >&2; exit 1; }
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
# This tree's own scripts over the release's, each with the mode the release gave it.
(cd "$HERE/../rootfs" && find etc/techo5 usr/local/sbin -type f) | while read -r f; do
	[ -e "$R/$f" ] || install -D -m 755 /dev/null "$R/$f"
	sed 's/\r$//' "$HERE/../rootfs/$f" > "$R/$f"
done
for f in slotctl bootctl; do sed 's/\r$//' "$HERE/../$f" > "$R/usr/local/sbin/$f"; done
cp -r "$HERE/overlay/." "$R/"
find "$HERE/overlay" -type f | sed "s|^$HERE/overlay/||" | while read -r f; do sed -i 's/\r$//' "$R/$f"; done
install -m 644 "$HERE/../techo5-lib.sh" "$R/lib/techo5-lib.sh"
sed -i 's/\r$//' "$R/lib/techo5-lib.sh"
# The display's board support (layout/screen/speaker/mic/buttons for ivy) is not in any published release
# yet, so the release's Show daemon cannot detect this unit. Replace it with the locally built ivy-aware
# echod (ECHOD=/path/to/echod-arm-ivy). Everything else in the Show rootfs — ffmpeg, piper, shairport,
# the wake-word models — is reused as built by CI.
if [ -n "${ECHOD:-}" ]; then
	[ -x "$ECHOD" ] || { echo "rootfs-from-release: no echod at $ECHOD" >&2; exit 1; }
	install -m 755 "$ECHOD" "$R/usr/local/bin/techo5"
	say "daemon replaced with $ECHOD ($(sha256sum "$ECHOD" | cut -c1-16))"
fi
for set in factory retail; do
	if [ -s "$BTMODS/$set/bluetooth.ko" ]; then
		install -d -m 755 "$R/lib/modules/4.4.95+/$set/extra"
		install -m 644 "$BTMODS/$set"/{bluetooth,hci_vhci,rfcomm}.ko "$R/lib/modules/4.4.95+/$set/extra/"
		say "Bluetooth modules for the $set firmware from $BTMODS/$set"
	else
		say "no Bluetooth modules in $BTMODS/$set (build-bt-modules.sh): no Bluetooth with the $set firmware"
	fi
done
(cd "$R" && tar --numeric-owner -czf "$OUT" .)
say "done: $OUT"
