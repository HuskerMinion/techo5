#!/bin/sh
# test-nv12-variant.sh - host test of the NV12 shader's clamp variant (needs EGL/GLES/gbm/drm dev files and any GLES2
# driver, llvmpipe will do): the clamp is compiled only when the crop is less than the whole frame, the cropped case does not
# bleed the chroma outside it, and a whole-frame crop still matches the CPU reference.
#   tools/gpu/test-nv12-variant.sh
set -eu
D=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
pkg-config --exists egl glesv2 gbm libdrm 2>/dev/null || { echo "SKIP: no EGL/GLES dev files"; exit 0; }
cc -O2 -w -o "$T/gpu" "$D/techo5-gpu.c" $(pkg-config --cflags --libs egl glesv2 gbm libdrm) -lm
dd if=/dev/zero of="$T/fb" bs=1M count=4 2>/dev/null
export TECHO5_GPU_FB_TEST="480x960:$T/fb"
python3 - "$T" <<'PY'
import sys, random
t = sys.argv[1]
w = h = 64
y = bytes([100]) * (w * h)
uv = bytearray()
for r in range(h // 2):
    for c in range(w // 2):
        uv += bytes([128, 128] if 4 <= r < 28 and 4 <= c < 28 else [0, 0])   # chroma 0 outside the 8,8,48,48 crop
open(t + "/pad.nv12", "wb").write(y + bytes(uv))
random.seed(3)
open(t + "/rnd.nv12", "wb").write(bytes(random.getrandbits(8) for _ in range(48 * 32 * 3 // 2)))
PY
out=$("$T/gpu" --nv12 bench "$T/rnd.nv12" 48 32 0 0 48 32 1 48 32 0 1 2>&1)
echo "$out" | grep -q "nv12 clamp: no" || { echo "FAIL: whole-frame crop compiled the clamp: $out" >&2; exit 1; }
out=$("$T/gpu" --nv12 bench "$T/pad.nv12" 64 64 8 8 48 48 1 48 48 0 1 "$T/p.rgba" 2>&1)
echo "$out" | grep -q "nv12 clamp: yes" || { echo "FAIL: cropped frame did not get the clamp: $out" >&2; exit 1; }
python3 - "$T/p.rgba" <<'PY'
import sys
d = open(sys.argv[1], "rb").read()
spread = max(max(d[i:i + 3]) - min(d[i:i + 3]) for i in range(0, len(d), 4))
sys.exit("FAIL: chroma bled past the crop (spread %d)" % spread if spread else 0)
PY
"$T/gpu" --nv12 check "$T/rnd.nv12" 48 32 0 0 48 32 2 "$T/r.rgba" >/dev/null 2>&1
python3 "$D/mm21ref.py" "$T/rnd.nv12" --nv12 --buf-width 48 --buf-height 32 --crop 0 0 48 32 --flags 2 --gpu "$T/r.rgba" | tail -1 | grep -q PASS ||
	{ echo "FAIL: whole-frame check differs from the reference" >&2; exit 1; }
echo PASS
