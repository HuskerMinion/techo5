#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0
"""Patch mainline mt7663s: load the MT7663 firmware once at init and hold it for the life of the
kernel, so later requests by the same name are served from memory.

Delegates to tools/linux/mainline/patches/mt7663/patch_mt7663.py (shared across MT7663 boards).
"""
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.normpath(os.path.join(HERE, "..", "..", "..", "mainline", "patches", "mt7663")))
import patch_mt7663  # noqa: E402

if __name__ == "__main__":
    patch_mt7663.patch_mt7663s_firmware_hold(sys.argv[1])
