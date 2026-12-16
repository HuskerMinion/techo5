#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Pre-flight safety checks on a built Echo Pop (churro) device tree (DTB) or boot FIT.

    check-dts.py [--rw] [--fit] file.dtb|file.fit

Fails (exit 1) unless ALL of these hold:
  1. The root compatible contains "amazon,churro".
  2. The SPI-NAND has exactly the eight partitions of the stock layout, in this order, with these
     exact offsets and sizes: brhgptlk_0, reserve_0, brhgptlk_1, reserve_1, brhgptlk_2, reserve_2,
     brhgptlk_3 (mtd0..mtd6) and ubi0 (mtd7 at 0x340000, size 0x1fac0000).
  3. Partitions do not overlap and ubi0 ends at or before 0x1fe00000, the start of the factory
     SPI-NAND bad-block-table tail (the chip is 0x20000000 bytes).
  4. mtd0..mtd6 (brhgptlk_*, reserve_*) carry the "read-only" property, always.
  5. ubi0 carries "read-only" too, unless --rw is given (the explicit -rw device tree).
  6. Exactly one spi-nand flash node exists (so no second, unchecked partition table).
  7. /chosen/bootargs contains no "earlycon".
  8. /chosen/echo64,install-mode is a 32-bit 0 (echo64's flasher refuses a boot FIT without it).
  9. With --fit: /images/fdt-1 exists, its hash-1 sha256 value matches, the FIT is at most 0xD0B000
     bytes (boot_a slot) and the embedded device tree passes checks 1-8.
"""
import argparse
import hashlib
import re
import subprocess
import sys

EXPECTED = [
    ("brhgptlk_0", 0x00000000, 0x00040000, True),
    ("reserve_0", 0x00040000, 0x000C0000, True),
    ("brhgptlk_1", 0x00100000, 0x00040000, True),
    ("reserve_1", 0x00140000, 0x000C0000, True),
    ("brhgptlk_2", 0x00200000, 0x00040000, True),
    ("reserve_2", 0x00240000, 0x000C0000, True),
    ("brhgptlk_3", 0x00300000, 0x00040000, True),
    ("ubi0", 0x00340000, 0x1FAC0000, None),  # None: read-only unless --rw
]
BBT_TAIL = 0x1FE00000
BOOT_LIMIT = 0xD0B000
errors = []


def fail(msg):
    errors.append(msg)


def dts_of(dtb_bytes):
    p = subprocess.run(["dtc", "-I", "dtb", "-O", "dts", "-q"], input=dtb_bytes, capture_output=True)
    if p.returncode != 0:
        sys.exit("dtc could not decode the device tree: " + p.stderr.decode())
    return p.stdout.decode()


def block(text, start):
    """Return the text between the braces that open at or after index start."""
    i = text.index("{", start)
    depth = 0
    for j in range(i, len(text)):
        if text[j] == "{":
            depth += 1
        elif text[j] == "}":
            depth -= 1
            if depth == 0:
                return text[i + 1:j]
    raise ValueError("unbalanced braces")


def check_dtb(dtb, rw):
    t = dts_of(dtb)
    m = re.search(r'^\tcompatible = ([^;]*);', t, re.M)
    if not m or '"amazon,churro"' not in m.group(1):
        fail("root compatible does not contain amazon,churro")
    # partitions
    parts = []
    for pm in re.finditer(r'\bpartitions\s*\{', t):
        body = block(t, pm.start())
        for nm in re.finditer(r'\n\t*[A-Za-z0-9_-]+@[0-9a-f]+\s*\{', body):
            nb = block(body, nm.start())
            lab = re.search(r'label = "([^"]*)"', nb)
            reg = re.search(r'reg = <(0x[0-9a-f]+) (0x[0-9a-f]+)>', nb)
            if not lab or not reg:
                fail("partition without label/reg: " + nm.group(0).strip())
                continue
            parts.append((lab.group(1), int(reg.group(1), 16), int(reg.group(2), 16),
                          bool(re.search(r'^\s*read-only;', nb, re.M))))
    if [p[:3] for p in parts] != [e[:3] for e in EXPECTED]:
        fail("NAND partition list differs from the stock layout: %r" % [(p[0], hex(p[1]), hex(p[2])) for p in parts])
    prev_end = 0
    for lab, off, size, ro in parts:
        if off < prev_end:
            fail("partition %s overlaps the one before it" % lab)
        prev_end = off + size
        if lab == "ubi0":
            if off + size > BBT_TAIL:
                fail("ubi0 ends at 0x%x, past the BBT tail start 0x%x" % (off + size, BBT_TAIL))
            if not rw and not ro:
                fail("ubi0 is writable; the first RAM-boot stage needs read-only (use the non-rw DTB)")
            if rw and ro:
                fail("--rw given but ubi0 is read-only")
        elif not ro:
            fail("%s is not read-only" % lab)
    # exactly one SPI-NAND flash node
    if len(re.findall(r'compatible = "spi-nand"', t)) != 1:
        fail("expected exactly one spi-nand flash node")
    cm = re.search(r'bootargs = "([^"]*)"', t)
    if not cm:
        fail("/chosen/bootargs missing")
    elif "earlycon" in cm.group(1):
        fail("bootargs contain earlycon")
    if not re.search(r'echo64,install-mode = <0x0+>;', t):
        fail("/chosen/echo64,install-mode = <0> missing")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--rw", action="store_true", help="the explicit -rw device tree: ubi0 may be writable")
    ap.add_argument("--fit", action="store_true", help="the file is a boot FIT")
    ap.add_argument("file")
    a = ap.parse_args()
    data = open(a.file, "rb").read()
    if a.fit:
        if len(data) > BOOT_LIMIT:
            fail("FIT is %d bytes, over the boot_a limit 0x%x" % (len(data), BOOT_LIMIT))
        t = dts_of(data)
        # dtc -O dts prints the data as bytes; find fdt-1 via fdtget instead
        def get(prop, node):
            p = subprocess.run(["fdtget", "-t", "bx", a.file, node, prop], capture_output=True, text=True)
            return p.stdout.split() if p.returncode == 0 else None
        d = get("data", "/images/fdt-1")
        h = get("value", "/images/fdt-1/hash-1")
        if d is None or h is None:
            fail("/images/fdt-1 data or hash-1 value missing")
        else:
            dtb = bytes(int(x, 16) for x in d)
            if hashlib.sha256(dtb).digest() != bytes(int(x, 16) for x in h):
                fail("fdt-1 hash-1 does not match its data")
            check_dtb(dtb, a.rw)
    else:
        check_dtb(data, a.rw)
    if errors:
        for e in errors:
            print("FAIL:", e, file=sys.stderr)
        sys.exit(1)
    print("check-dts: OK (%s%s)" % (a.file, ", rw" if a.rw else ""))


if __name__ == "__main__":
    main()
