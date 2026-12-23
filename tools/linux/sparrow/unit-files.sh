#!/bin/bash
# unit-files.sh — the Lenovo files one Smart Clock needs, taken from its own stock partitions, for the
# store's /lenovo (mkstore.sh -u). Nothing here is ever in a TECHO5 release: Lenovo's driver, firmware
# and OEM app are the unit's, not ours to publish, as the other Shows' vendor trees are.
#
#   unit-files.sh <stock system_a image> <oem_a image> <outdir>
#
# The images are the unit's own partitions as read off it before anything is written (the installer
# reads them first; a backup works the same). The driver has to come from stock system_a, the system
# built with the kernel in boot_a, which TECHO5 keeps: system_b holds a driver of another build (on
# the unit this was written on, 1,543 bytes differ) and is not taken. oem_a holds Lenovo's OEM app.
# Needs debugfs (e2fsprogs) and python3. Writes:
#
#   <outdir>/modules/wlan_drv_gen4_mt7668.ko   the MT7668 Wi-Fi driver for Lenovo's 4.4.95 kernel
#   <outdir>/modules/btmtksdio.ko              its Bluetooth half, when the system has it
#   <outdir>/amp_hiz.bin, amp_init.bin, mic_init.bin   the amplifier and microphone ADC tables
#                                                (oem-tables.py, from the OEM app)
#   <outdir>/silence.wav                         8 s of silence: the amplifier wants I2S clocks running
#                                                while its tables go in
#
# The Wi-Fi firmware and the audio route stay on vendor_a, which /init mounts read-only as it is.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
[ $# -eq 3 ] || { sed -n '2,22p' "$0" >&2; exit 1; }
SYS=$1 OEM=$2 OUT=$3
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

apk=/app/com.google.android.things.sparrow.oem/app.apk
debugfs -R "dump $apk $work/oem.apk" "$OEM" >/dev/null 2>&1
[ -s "$work/oem.apk" ] || { echo "unit-files: no OEM app in $OEM ($apk)" >&2; exit 1; }
python3 "$HERE/oem-tables.py" "$work/oem.apk" "$OUT" | sed 's/^/unit-files: /'

python3 - "$OUT/silence.wav" <<'PY'
import sys, wave
w = wave.open(sys.argv[1], "wb")
w.setnchannels(2); w.setsampwidth(2); w.setframerate(48000)
w.writeframes(bytes(48000 * 4 * 8))
w.close()
PY
say "done: $OUT"
