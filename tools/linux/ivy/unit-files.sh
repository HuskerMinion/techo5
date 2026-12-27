#!/bin/bash
# unit-files.sh — the Lenovo files one Smart Display 7 needs, taken from its own stock partitions, for the
# store's /lenovo (mkstore.sh -u). Nothing here is ever in a TECHO5 release: Lenovo's driver, firmware
# and test app are the unit's, not ours to publish, as the other Shows' vendor trees are.
#
#   unit-files.sh <stock system_a image> <outdir>
#
# The image is the unit's own partition as read off it before anything is written (a backup works the
# same). It has to be stock system_a, the system built with the kernel in boot_a, which TECHO5 keeps.
# Needs debugfs (e2fsprogs) and python3. Writes:
#
#   <outdir>/modules/wlan_drv_gen4_mt7668.ko   the MT7668 Wi-Fi driver for Lenovo's 4.4.95 kernel
#   <outdir>/modules/btmtksdio.ko              its Bluetooth half, when the system has it
#   <outdir>/mic_init.bin                      the microphone converter's table (factory-tables.py,
#                                              from Lenovo's factory test app)
#   <outdir>/amp_hiz.bin, amp_init.bin         the speaker amplifier's two, from the same app
#
# The Wi-Fi firmware and the audio route stay on vendor_a, which /init mounts read-only as it is.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
[ $# -eq 2 ] || { sed -n '2,20p' "$0" >&2; exit 1; }
SYS=$1 OUT=$2
say() { echo "unit-files: $*"; }
mkdir -p "$OUT/modules"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

ko=/system/lib/modules/4.4.95+/kernel/drivers/misc/mediatek/connectivity/wlan/gen4-mt7668/wlan_drv_gen4_mt7668.ko
debugfs -R "dump $ko $OUT/modules/wlan_drv_gen4_mt7668.ko" "$SYS" >/dev/null 2>&1
[ -s "$OUT/modules/wlan_drv_gen4_mt7668.ko" ] || { echo "unit-files: no MT7668 driver in $SYS ($ko)" >&2; exit 1; }
grep -qa 'vermagic=4.4.95+ ' "$OUT/modules/wlan_drv_gen4_mt7668.ko" ||
	{ echo "unit-files: the driver in $SYS is not for the 4.4.95+ kernel" >&2; exit 1; }
say "Wi-Fi driver: $(wc -c < "$OUT/modules/wlan_drv_gen4_mt7668.ko") bytes"

bt=/system/lib/modules/4.4.95+/kernel/drivers/misc/mediatek/connectivity/bt/mt76xx/sdio/btmtksdio.ko
debugfs -R "dump $bt $OUT/modules/btmtksdio.ko" "$SYS" >/dev/null 2>&1
if grep -qa 'vermagic=4.4.95+ ' "$OUT/modules/btmtksdio.ko" 2>/dev/null; then
	say "Bluetooth driver: $(wc -c < "$OUT/modules/btmtksdio.ko") bytes"
else
	rm -f "$OUT/modules/btmtksdio.ko"
	say "no Bluetooth driver for the 4.4.95+ kernel in $SYS: no Bluetooth"
fi

vdex=/system/app/FactoryKit-debug/oat/arm/FactoryKit-debug.vdex
debugfs -R "dump $vdex $work/factory.vdex" "$SYS" >/dev/null 2>&1
[ -s "$work/factory.vdex" ] || { echo "unit-files: no factory test app in $SYS ($vdex)" >&2; exit 1; }
python3 "$HERE/factory-tables.py" "$work/factory.vdex" "$OUT" | sed 's/^/unit-files: /'
say "done: $OUT"
