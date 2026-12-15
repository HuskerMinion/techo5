#!/bin/sh
# test_probe.sh — host test of techo5-vdec under qemu-arm: wrapper self-test (needs no blobs), then, only when the
# private vendor libraries exist on this machine, load all three, resolve every import and run the no-hardware
# capability query. Skips that part otherwise, so CI and clean checkouts never need the blobs.
#
#   tools/vdec/test_probe.sh [libdir]      (default libdir: $VENDOR_LIBDIR)
set -eu
ROOT=$(CDPATH= cd -- "$(dirname "$0")/../.." && pwd)
BIN=$ROOT/bin/techo5-vdec-arm
LIBDIR=${1:-${VENDOR_LIBDIR:-}}
if ! command -v qemu-arm >/dev/null 2>&1; then echo "SKIP: qemu-arm not installed"; exit 0; fi
[ -x "$BIN" ] || { echo "no $BIN: run tools/vdec/build.sh --cross first" >&2; exit 1; }
nice -n 19 qemu-arm "$BIN" --selftest
if [ -z "$LIBDIR" ]; then echo "SKIP probe: no vendor libraries (give their folder or set VENDOR_LIBDIR)"; exit 0; fi
if [ ! -f "$LIBDIR/libvcodecdrv.so" ]; then echo "SKIP probe: no vendor libraries in $LIBDIR"; exit 0; fi
OUT=$(nice -n 19 qemu-arm "$BIN" --libdir "$LIBDIR" --probe --devinfo zero 2>&1) || { echo "$OUT"; echo "FAIL: probe exited non-zero" >&2; exit 1; }
echo "$OUT"
echo "$OUT" | grep -q '^loaded 3 libraries: libmtk_drvb.so libvcodec_utility.so libvcodecdrv.so' || { echo "FAIL: not all 3 libraries loaded" >&2; exit 1; }
echo "$OUT" | grep -q '^trap stubs: 0$' || { echo "FAIL: unresolved imports got trap stubs" >&2; exit 1; }
echo "$OUT" | grep -q 'QueryCapability(3 chip) ret=0 out=19' || { echo "FAIL: chip id is not 19" >&2; exit 1; }
echo "$OUT" | grep -q 'QueryCapability(1 H.264) ret=0: .*max=1920x1088' || { echo "FAIL: H.264 capability query" >&2; exit 1; }
echo "$OUT" | grep -q 'QueryCapability(1 HEVC) ret=0: .*max=1920x1088' || { echo "FAIL: HEVC capability query" >&2; exit 1; }
if echo "$OUT" | grep -q '/dev/Vcodec'; then echo "FAIL: probe touched /dev/Vcodec" >&2; exit 1; fi
echo "PASS"
