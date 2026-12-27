#!/bin/bash
# unit-files.sh — the Lenovo files one Smart Display 8 needs, for the store's /lenovo (mkstore.sh -u).
# Nothing here is ever in a TECHO5 release: Lenovo's configuration and tuning are the unit's, not ours
# to publish, as the other Shows' vendor trees are.
#
#   unit-files.sh <system image> <amplifier registers.bin> <outdir>
#
# <system image> is an Android system_a or system_b of the unit (stock, or a backup read off it before
# anything was written): the GPU's firmware comes from it. <amplifier registers.bin> is the TAS5825M's
# setup table as (register, value) byte pairs, taken from Lenovo's OEM app on the unit's stock oem
# partition (amp-table.py). Needs debugfs (e2fsprogs). Writes:
#
#   <outdir>/amp-registers.bin    the amplifier table, which the kernel's TAS5805M driver loads
#   <outdir>/gpu/                 the Adreno 506's firmware (a530_pm4.fw, a530_pfp.fw, a530v3_gpmu.fw2,
#                                 a506_zap.mdt, .b00-.b02), for the msm driver
#
# The Wi-Fi, audio DSP and Bluetooth firmware stays on modem_a and bluetooth_a, which /init mounts
# read-only as they are.
set -euo pipefail
[ $# -eq 3 ] || { sed -n '2,17p' "$0" >&2; exit 1; }
SYS=$1 AMP=$2 OUT=$3
say() { echo "unit-files: $*"; }
mkdir -p "$OUT"

n=$(wc -c < "$AMP")
[ "$n" -gt 1000 ] && [ $((n % 2)) -eq 0 ] || { echo "unit-files: $AMP is not a register table ($n bytes)" >&2; exit 1; }
install -m 644 "$AMP" "$OUT/amp-registers.bin"
say "amplifier table: $((n / 2)) writes"

# The GPU's firmware (Qualcomm's, signed for this SoC: the zap shader is checked by TrustZone), from
# the image's /etc/firmware, where Android's kgsl took it.
mkdir -p "$OUT/gpu"
for f in a530_pm4.fw a530_pfp.fw a530v3_gpmu.fw2 a506_zap.mdt a506_zap.b00 a506_zap.b01 a506_zap.b02; do
	for root in /system /; do
		debugfs -R "dump $root/etc/firmware/$f $OUT/gpu/$f" "$SYS" >/dev/null 2>&1
		[ -s "$OUT/gpu/$f" ] && break
	done
	[ -s "$OUT/gpu/$f" ] || { echo "unit-files: no $f in $SYS" >&2; exit 1; }
done
say "GPU firmware: $(ls "$OUT/gpu" | wc -l) files"
say "done: $OUT"
