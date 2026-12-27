#!/usr/bin/env python3
"""mklogo.py: the boot logo /init paints on the Lenovo Smart Display 8 before the daemon starts.

    python3 mklogo.py logo.png out.bin

The stock bootloader paints nothing, so without this the screen stays black for the first half
minute. The logo goes on the landscape canvas the daemon draws on (1280 by 800, the logo's own
background around it), and is laid onto the panel's 800 by 1280 rows as the daemon lays its frames
(hardware/screen: a quarter turn, then turned over): panel row r, column c is canvas x 1279-r, y c.

out.bin, little-endian: "T5LOGO1\\0", panel width and height (u16), the background (r, g, b, 0),
then the logo's box on the panel (x, y, w, h, u16) and its pixels, r g b, row by row. fblogo.c
reads it.
"""
import struct
import sys

from PIL import Image

PANEL_W, PANEL_H = 800, 1280
CANVAS_W, CANVAS_H = PANEL_H, PANEL_W
LOGO_H = 380  # of the canvas's 800 rows

src = Image.open(sys.argv[1]).convert("RGB")
bg = src.getpixel((2, 2))
logo = src.resize((round(src.width * LOGO_H / src.height), LOGO_H), Image.LANCZOS)
lx, ly = (CANVAS_W - logo.width) // 2, (CANVAS_H - logo.height) // 2

# The logo's box, turned as the canvas is: canvas (x, y) lands on panel (c = y, r = 1279 - x).
panel = logo.transpose(Image.Transpose.TRANSPOSE).transpose(Image.Transpose.FLIP_TOP_BOTTOM)
px, py = ly, CANVAS_W - 1 - (lx + logo.width - 1)
with open(sys.argv[2], "wb") as f:
    f.write(b"T5LOGO1\0" + struct.pack("<HH4B4H", PANEL_W, PANEL_H, *bg, 0, px, py, panel.width, panel.height))
    f.write(panel.tobytes())
