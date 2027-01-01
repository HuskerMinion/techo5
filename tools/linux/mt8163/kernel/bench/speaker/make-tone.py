#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""The one tone of the checkers and crown speaker trials (speaker-check): 1 kHz, -20 dBFS peak, 1 second with 20 ms
fades, between 2 s of silence (the amplifier goes on inside it) and 0.7 s (it goes off inside that).

    make-tone.py OUT.raw        48 kHz, S16_LE, 2 channels, the same on both; check-boot.py compares it
"""
import math
import struct
import sys

RATE = 48000
LEAD, TONE, TAIL, FADE = 96000, 48000, 33600, 960
PEAK = 3276  # -20.0 dBFS


def tone() -> bytes:
    out = bytearray(4 * LEAD)
    for i in range(TONE):
        g = min(1.0, i / FADE, (TONE - 1 - i) / FADE)
        v = round(PEAK * (0.5 - 0.5 * math.cos(math.pi * g)) * math.sin(2 * math.pi * (i % 48) / 48))
        out += struct.pack("<hh", v, v)
    return bytes(out + bytes(4 * TAIL))


if __name__ == "__main__":
    with open(sys.argv[1], "wb") as f:
        f.write(tone())
