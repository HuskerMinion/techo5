#!/usr/bin/env python3
"""De-tile an MM21 frame dump from techo5-vdec into a PNG on the host (pure Python, no numpy).

MM21 (MediaTek 16x32 block mode): the Y plane is a raster of tiles, each 16 bytes wide and 32 rows tall
(512 bytes, rows stored one after the other); the UV plane follows at y_size and is NV12 (Cb, Cr interleaved)
in tiles 16 bytes wide and 16 rows tall (one tile covers the same area as a Y tile).

  mm21topng.py frame.mm21 out.png            geometry from frame.mm21.txt
  mm21topng.py frame.mm21 out.png --width 1280 --height 720 --buf-width 1280 --buf-height 736
  add --gray for the Y plane only.
"""
import argparse
import struct
import sys
import zlib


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


def detile_y(data, bw, bh):
    """Return the Y plane as a list of bw-byte rows, bh rows."""
    tiles_x = bw // 16
    rows = []
    for ty in range(bh // 32):
        base = ty * tiles_x * 512
        for r in range(32):
            off = base + r * 16
            rows.append(b"".join(data[off + tx * 512: off + tx * 512 + 16] for tx in range(tiles_x)))
    return rows


def detile_uv(data, uv_off, bw, bh):
    """Return the UV plane as bh/2 rows of bw bytes (Cb Cr Cb Cr ...)."""
    tiles_x = bw // 16
    rows = []
    for ty in range(bh // 32):
        base = uv_off + ty * tiles_x * 256
        for r in range(16):
            off = base + r * 16
            rows.append(b"".join(data[off + tx * 256: off + tx * 256 + 16] for tx in range(tiles_x)))
    return rows


def clamp(v):
    return 0 if v < 0 else 255 if v > 255 else int(v)


def png(path, width, height, rows, channels):
    def chunk(tag, body):
        return struct.pack(">I", len(body)) + tag + body + struct.pack(">I", zlib.crc32(tag + body) & 0xffffffff)
    raw = b"".join(b"\0" + r for r in rows)
    ctype = 0 if channels == 1 else 2
    with open(path, "wb") as f:
        f.write(b"\x89PNG\r\n\x1a\n")
        f.write(chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, ctype, 0, 0, 0)))
        f.write(chunk(b"IDAT", zlib.compress(raw, 6)))
        f.write(chunk(b"IEND", b""))


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("mm21")
    ap.add_argument("png")
    ap.add_argument("--info", help="geometry file (default: <mm21>.txt)")
    ap.add_argument("--width", type=int)
    ap.add_argument("--height", type=int)
    ap.add_argument("--buf-width", type=int)
    ap.add_argument("--buf-height", type=int)
    ap.add_argument("--gray", action="store_true")
    a = ap.parse_args()
    info = read_info(a.info or a.mm21 + ".txt")
    g = lambda opt, key: opt if opt else int(info[key]) if key in info else 0
    w, h = g(a.width, "pic_width"), g(a.height, "pic_height")
    bw, bh = g(a.buf_width, "buf_width") or (w + 15) // 16 * 16, g(a.buf_height, "buf_height") or (h + 31) // 32 * 32
    if not w or not h:
        sys.exit("need --width and --height (or a .txt next to the dump)")
    if bw % 16 or bh % 32:
        sys.exit("buffer size must be a multiple of 16x32 (got %dx%d)" % (bw, bh))
    data = open(a.mm21, "rb").read()
    y_size = (bw * bh + 511) // 512 * 512
    need = y_size + bw * bh // 2
    if len(data) < need:
        sys.exit("dump is %d bytes, geometry needs %d" % (len(data), need))
    yrows = detile_y(data, bw, bh)
    if a.gray:
        png(a.png, w, h, [r[:w] for r in yrows[:h]], 1)
        return
    uvrows = detile_uv(data, y_size, bw, bh)
    out = []
    for y in range(h):
        yr, uv = yrows[y], uvrows[y // 2]
        line = bytearray(3 * w)
        for x in range(w):
            c = yr[x] - 16
            d = uv[(x // 2) * 2] - 128
            e = uv[(x // 2) * 2 + 1] - 128
            c *= 1.164
            i = 3 * x
            line[i] = clamp(c + 1.596 * e)
            line[i + 1] = clamp(c - 0.392 * d - 0.813 * e)
            line[i + 2] = clamp(c + 2.017 * d)
        out.append(bytes(line))
    png(a.png, w, h, out, 3)


if __name__ == "__main__":
    main()
