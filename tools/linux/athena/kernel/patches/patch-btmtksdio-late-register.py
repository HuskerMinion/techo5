#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0
"""Patch mainline btmtksdio: register the driver 8 s after boot, so Wi-Fi starts the MT7663 alone.

Delegates to tools/linux/mainline/patches/mt7663/patch_mt7663.py (shared across MT7663 boards).
"""
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.normpath(os.path.join(HERE, "..", "..", "..", "mainline", "patches", "mt7663")))
import patch_mt7663  # noqa: E402

if __name__ == "__main__":
    patch_mt7663.patch_btmtksdio_late_register(sys.argv[1])
