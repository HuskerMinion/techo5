#!/usr/bin/env python3
"""CPU reference for techo5-gpu's MM21 shader (OP_PRESENT_MM21 / OP_MM21_CHECK), pure Python.

De-tiles an MM21 frame (tools/vdec/mm21topng.py's layout), crops it and converts it to RGB 1:1 with
nearest chroma, the same matrix and range as the shader, then compares with what the GPU read back.

  # on the unit (see NOTES-CRONOS-GPU-MM21.md), geometry from frame.mm21.txt, whole picture, BT.709 limited:
  techo5-gpu --mm21 check frame.mm21 1280 736 0 0 1280 720 5 /tmp/gpu.rgba     (flags 1 709 + 4 nearest)
  mm21ref.py frame.mm21 --gpu gpu.rgba --flags 5

  # a linear NV12 frame (OP_NV12_CHECK; `techo5-gpu --nv12 check f.nv12 W H x y w h flags out.rgba`):
  mm21ref.py f.nv12 --nv12 --buf-width W --buf-height H --crop x y w h --flags 5 --gpu gpu.rgba

  # the half-size frame (techo5-vdec --bench-detile 0 frame.mm21 --nv12-out half.nv12 --half): the reference halves
  # the crop itself the same way ((a+b+c+d+2)>>2 on 2x2 luma, on 2x2 Cb and Cr each; size = w/4*2 x h/4*2), checks
  # half.nv12 byte for byte, and converts that for the GPU check (`techo5-gpu --nv12 check half.nv12 OW OH 0 0 OW OH 5 g.rgba`):
  mm21ref.py frame.mm21 --half --compare-nv12 half.nv12 --flags 5 --gpu g.rgba

  mm21ref.py frame.mm21 --flags 5 --out ref.rgba [--png ref.png]   write the reference only
Flags are the helper's: 1 BT.709 (else 601), 2 full range, 4 nearest (the only mode checked here).
Geometry: --buf-width/--buf-height/--crop X Y W H, else frame.mm21.txt (buf_width, buf_height, pic_*).
The shader rounds to nearest; a match is a max error of 1 (float rounding), PSNR above 50 dB.
"""
import argparse
import math
import os
import struct
import sys
import zlib

COEF = {
    True: (1.5748, -0.187324, -0.468124, 1.8556),  # BT.709
    False: (1.402, -0.344136, -0.714136, 1.772),   # BT.601
}


def read_info(path):
    info = {}
    try:
        with open(path) as f:
            for line in f:
                if "=" in line and " " not in line.split("=")[0]:
                    k, v = line.strip().split("=", 1)
                    info[k] = v
    except OSError:
        pass
    return info


def detile(data, bw, bh):
    """Y as bh rows of bw bytes, UV as bh/2 rows of bw bytes (Cb Cr ...)."""
    tx = bw // 16
    y, uv = [], []
    for ty in range(bh // 32):
        base = ty * tx * 512
        for r in range(32):
            y.append(b"".join(data[base + t * 512 + r * 16: base + t * 512 + r * 16 + 16] for t in range(tx)))
    off = bw * bh
    for ty in range(bh // 32):
        base = off + ty * tx * 256
        for r in range(16):
            uv.append(b"".join(data[base + t * 256 + r * 16: base + t * 256 + r * 16 + 16] for t in range(tx)))
    return y, uv


def convert(y, uv, crop, bt709, full):
    cx, cy, cw, ch = crop
    c = COEF[bt709]
    if full:
        ym, yo, cm, co = 1.0, 0.0, 1.0, -128.0 / 255
    else:
        ym, yo, cm, co = 255 / 219, -16 / 219, 255 / 224, -128 / 224
    out = bytearray(cw * ch * 4)
    i = 0
    for j in range(ch):
        sy = cy + j
        yr, uvr = y[sy], uv[sy // 2]
        for x in range(cw):
            sx = cx + x
            l = yr[sx] / 255 * ym + yo
            cb = uvr[sx // 2 * 2] / 255 * cm + co
            cr = uvr[sx // 2 * 2 + 1] / 255 * cm + co
            for k, v in enumerate((l + c[0] * cr, l + c[1] * cb + c[2] * cr, l + c[3] * cb)):
                v = math.floor(min(max(v, 0.0), 1.0) * 255 + 0.5)
                out[i + k] = v
            out[i + 3] = 255
            i += 4
    return out


def halve(y, uv, crop):
    """The crop at half size as NV12 rows: (y rows, uv rows, new crop, the NV12 bytes)."""
    cx, cy, cw, ch = crop
    cx, cy, cw, ch = cx & ~1, cy & ~1, cw & ~1, ch & ~1
    ow, oh = cw // 4 * 2, ch // 4 * 2
    yo = []
    for j in range(oh):
        a, b = y[cy + 2 * j], y[cy + 2 * j + 1]
        yo.append(bytes((a[cx + 2 * i] + a[cx + 2 * i + 1] + b[cx + 2 * i] + b[cx + 2 * i + 1] + 2) >> 2 for i in range(ow)))
    uo = []
    for j in range(oh // 2):
        a, b = uv[cy // 2 + 2 * j], uv[cy // 2 + 2 * j + 1]
        row = bytearray()
        for i in range(ow // 2):
            for c in range(2):
                x = cx + 4 * i + c
                row.append((a[x] + a[x + 2] + b[x] + b[x + 2] + 2) >> 2)
        uo.append(bytes(row))
    return yo, uo, (0, 0, ow, oh), b"".join(yo) + b"".join(uo)


def write_png(path, w, h, rgba):
    def chunk(tag, body):
        return struct.pack(">I", len(body)) + tag + body + struct.pack(">I", zlib.crc32(tag + body) & 0xffffffff)
    raw = b"".join(b"\0" + bytes(rgba[r * w * 4:(r + 1) * w * 4]) for r in range(h))
    with open(path, "wb") as f:
        f.write(b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0)) +
                chunk(b"IDAT", zlib.compress(raw, 6)) + chunk(b"IEND", b""))


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("mm21")
    ap.add_argument("--flags", type=int, default=1, help="helper flags: 1 BT.709, 2 full range (4 nearest)")
    ap.add_argument("--buf-width", type=int)
    ap.add_argument("--buf-height", type=int)
    ap.add_argument("--nv12", action="store_true", help="the file is packed NV12 (Y, then Cb Cr), not MM21")
    ap.add_argument("--half", action="store_true", help="halve the crop (2x2 box averages, see above) before converting")
    ap.add_argument("--compare-nv12", help="with --half: the file the vdec wrote, to compare with the halved NV12 byte for byte")
    ap.add_argument("--crop", type=int, nargs=4, metavar=("X", "Y", "W", "H"))
    ap.add_argument("--gpu", help="the helper's read-back (R, G, B, A bytes) to compare with")
    ap.add_argument("--out", help="write the reference as R, G, B, A bytes")
    ap.add_argument("--png", help="write the reference as a PNG")
    ap.add_argument("--max-error", type=int, default=1, help="largest error that still passes (default 1)")
    a = ap.parse_args()
    info = read_info(a.mm21 + ".txt")
    bw = a.buf_width or int(info.get("buf_width", 0))
    bh = a.buf_height or int(info.get("buf_height", 0))
    if a.crop:
        crop = tuple(a.crop)
    else:
        crop = (0, 0, int(info.get("pic_width", bw)), int(info.get("pic_height", bh)))
    if not bw or not bh or (a.nv12 and (bw % 2 or bh % 2)) or (not a.nv12 and (bw % 16 or bh % 32)):
        sys.exit("need --buf-width/--buf-height (multiples of 16 and 32) or a frame.mm21.txt")
    data = open(a.mm21, "rb").read()
    if len(data) < bw * bh * 3 // 2:
        sys.exit("%s: %d bytes, %d needed" % (a.mm21, len(data), bw * bh * 3 // 2))
    if a.nv12:
        y = [data[r * bw:(r + 1) * bw] for r in range(bh)]
        uv = [data[bw * bh + r * bw: bw * bh + (r + 1) * bw] for r in range(bh // 2)]
    else:
        y, uv = detile(data, bw, bh)
    if a.half:
        y, uv, crop, half_nv12 = halve(y, uv, crop)
        if a.compare_nv12:
            got = open(a.compare_nv12, "rb").read()
            print("%s vs the reference's half (%dx%d): %s" % (a.compare_nv12, crop[2], crop[3],
                  "identical" if got == half_nv12 else "DIFFERENT (%d bytes, want %d)" % (len(got), len(half_nv12))))
            if got != half_nv12:
                return 1
    ref = convert(y, uv, crop, bool(a.flags & 1), bool(a.flags & 2))
    cw, ch = crop[2], crop[3]
    if a.out:
        open(a.out, "wb").write(ref)
    if a.png:
        write_png(a.png, cw, ch, ref)
    if not a.gpu:
        print("reference %dx%d written" % (cw, ch))
        return 0
    gpu = open(a.gpu, "rb").read()
    if len(gpu) != len(ref):
        sys.exit("%s: %d bytes, the reference is %d (%dx%d)" % (a.gpu, len(gpu), len(ref), cw, ch))
    se, mx, bad, first = 0, 0, 0, None
    for i in range(0, len(ref), 4):
        for k in range(3):
            d = abs(ref[i + k] - gpu[i + k])
            se += d * d
            if d > mx:
                mx = d
            if d > a.max_error:
                bad += 1
                if first is None:
                    first = (i // 4 % cw, i // 4 // cw, k, ref[i + k], gpu[i + k])
    mse = se / (cw * ch * 3)
    psnr = float("inf") if mse == 0 else 10 * math.log10(255 * 255 / mse)
    print("%dx%d: max error %d, PSNR %.2f dB, %d samples over %d%s" % (
        cw, ch, mx, psnr, bad, a.max_error, "" if first is None else " (first at x=%d y=%d chan %d: ref %d gpu %d)" % first))
    ok = mx <= a.max_error
    print("PASS" if ok else "FAIL")
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
