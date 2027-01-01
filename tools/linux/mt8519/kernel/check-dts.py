#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Pre-flight safety checks on a built Echo Pop (churro) device tree (DTB) or boot FIT.

    check-dts.py [--rw] [--fit] file.dtb|file.fit

The tree is read node by node with fdtget (not by matching text), so a renamed node, an extra
child or a changed compatible cannot slip past. Fails (exit 1) unless ALL of these hold:
  1. The root compatible contains "amazon,churro".
  2. Exactly one node is compatible with "spi-nand", and its only child is "partitions", whose
     compatible is exactly "fixed-partitions" with #address-cells = #size-cells = 1 (anything else
     and Linux's ofpart parser declines, leaving the whole chip as one writable mtd0).
  3. "partitions" has exactly the eight children of the stock layout, in this order, with these exact
     labels, offsets and sizes: brhgptlk_0, reserve_0, brhgptlk_1, reserve_1, brhgptlk_2, reserve_2,
     brhgptlk_3 (mtd0..mtd6) and ubi0 (mtd7 at 0x340000, size 0x1fac0000). Every child counts,
     whatever its node name.
     No partition child may carry a "compatible" property (a "linux,ubi" one makes the kernel attach
     UBI by itself). #address-cells, #size-cells and every reg are whole 32-bit cells (length % 4 = 0).
  4. Partitions do not overlap and no partition ends past 0x1fe00000, the start of the factory
     SPI-NAND bad-block-table tail (the chip is 0x20000000 bytes).
  5. mtd0..mtd6 carry "read-only", always.
  6. ubi0 carries "read-only" too, unless --rw is given (the explicit -rw device tree); with --rw it
     must not.
  7. /chosen exists and has exactly the properties stdout-path, bootargs and echo64,install-mode;
     bootargs contains no "earlycon"; echo64,install-mode is a 32-bit 0 (echo64's flasher refuses a
     boot FIT without it).
  8. /reserved-memory has an empty "ranges", cell counts equal to the root's (2/2) and no status other
     than "okay"; one of its children, itself with no status other than "okay", has "no-map" and covers
     0x444f0020..0x444f002f (patch 0007's scratch slots).
  9. With --fit: the FIT is at most 0xD0B000 bytes (boot_a slot); /images holds exactly kernel-1,
     fdt-1 and ramdisk-1; every configuration uses fdt-1, kernel-1 and ramdisk-1; fdt-1's hash-1 is
     algo "sha256" and matches its data; and the embedded device tree passes checks 1-8.
"""
import argparse
import hashlib
import os
import subprocess
import sys
import tempfile

EXPECTED = [
    ("brhgptlk_0", 0x00000000, 0x00040000),
    ("reserve_0", 0x00040000, 0x000C0000),
    ("brhgptlk_1", 0x00100000, 0x00040000),
    ("reserve_1", 0x00140000, 0x000C0000),
    ("brhgptlk_2", 0x00200000, 0x00040000),
    ("reserve_2", 0x00240000, 0x000C0000),
    ("brhgptlk_3", 0x00300000, 0x00040000),
    ("ubi0", 0x00340000, 0x1FAC0000),
]
CHOSEN_PROPS = {"stdout-path", "bootargs", "echo64,install-mode"}
FIT_IMAGES = ["kernel-1", "fdt-1", "ramdisk-1"]
BBT_TAIL = 0x1FE00000
BOOT_LIMIT = 0xD0B000
errors = []


def fail(msg):
    errors.append(msg)


class Tree:
    """Read-only access to a flattened device tree file through fdtget."""

    def __init__(self, path):
        self.path = path

    def _run(self, *args):
        p = subprocess.run(["fdtget", *args], capture_output=True, text=True)
        return p.stdout if p.returncode == 0 else None

    def children(self, node):
        out = self._run("-l", self.path, node)
        return [] if out is None else out.split()

    def props(self, node):
        out = self._run("-p", self.path, node)
        return None if out is None else out.split()

    def strings(self, node, prop):
        """A string-list property as a list, or None."""
        out = self._run("-t", "bx", self.path, node, prop)
        if out is None:
            return None
        raw = bytes(int(x, 16) for x in out.split())
        return [s.decode(errors="replace") for s in raw.split(b"\0") if s]

    def cells(self, node, prop):
        """32-bit cells; None if the property is missing or its length is not a multiple of 4."""
        raw = self.raw(node, prop)
        if raw is None or len(raw) % 4:
            return None
        out = self._run("-t", "lu", self.path, node, prop)
        return None if out is None else [int(x) for x in out.split()]

    def raw(self, node, prop):
        out = self._run("-t", "bx", self.path, node, prop)
        return None if out is None else bytes(int(x, 16) for x in out.split())

    def walk(self, node="/"):
        yield node
        for c in self.children(node):
            yield from self.walk(node.rstrip("/") + "/" + c)


def check_dtb(path, rw):
    t = Tree(path)
    if "amazon,churro" not in (t.strings("/", "compatible") or []):
        fail("root compatible does not contain amazon,churro")

    nands = [n for n in t.walk() if "spi-nand" in (t.strings(n, "compatible") or [])]
    if len(nands) != 1:
        fail("expected exactly one spi-nand flash node, found %d" % len(nands))
        return
    nand = nands[0]
    if t.children(nand) != ["partitions"]:
        fail("the spi-nand node's children must be exactly [partitions], found %r" % t.children(nand))
        return
    pn = nand + "/partitions"
    if t.strings(pn, "compatible") != ["fixed-partitions"]:
        fail("partitions compatible must be exactly fixed-partitions, found %r" % t.strings(pn, "compatible"))
    if t.cells(pn, "#address-cells") != [1] or t.cells(pn, "#size-cells") != [1]:
        fail("partitions must have #address-cells = #size-cells = 1")

    parts = []
    for c in t.children(pn):
        node = pn + "/" + c
        lab = t.strings(node, "label")
        reg = t.cells(node, "reg")
        if not lab or len(lab) != 1 or reg is None or len(reg) != 2:
            fail("partition %s without a single label and a 2-cell reg" % c)
            continue
        if "compatible" in (t.props(node) or []):
            fail("partition %s has a compatible property (e.g. linux,ubi would auto-attach UBI)" % c)
        parts.append((lab[0], reg[0], reg[1], "read-only" in (t.props(node) or [])))
    if [p[:3] for p in parts] != EXPECTED:
        fail("NAND partition list differs from the stock layout: %r" % [(p[0], hex(p[1]), hex(p[2])) for p in parts])
    prev_end = 0
    for lab, off, size, ro in parts:
        if off < prev_end:
            fail("partition %s overlaps the one before it" % lab)
        prev_end = off + size
        if off + size > BBT_TAIL:
            fail("%s ends at 0x%x, past the BBT tail start 0x%x" % (lab, off + size, BBT_TAIL))
        if lab == "ubi0":
            if not rw and not ro:
                fail("ubi0 is writable; the first RAM-boot stage needs read-only (use the non-rw DTB)")
            if rw and ro:
                fail("--rw given but ubi0 is read-only")
        elif not ro:
            fail("%s is not read-only" % lab)

    # The 0007 patch keeps the BL31 SIP return value in 0x444f0020..0x444f002f: that RAM must be
    # a no-map reserved-memory child, or the kernel could hand it out.
    covered = False
    rm = "/reserved-memory"
    if t.props(rm) is None:
        fail("/reserved-memory missing")
    else:
        # Linux ignores a reservation that is disabled, or a /reserved-memory without ranges or
        # with different cell counts than the root (of_reserved_mem.c).
        if "ranges" not in (t.props(rm) or []) or t.raw(rm, "ranges") != b"":
            fail("/reserved-memory must have an empty ranges property")
        if t.cells("/", "#address-cells") != [2] or t.cells("/", "#size-cells") != [2]:
            fail("root #address-cells/#size-cells must be 2/2 (reserved-memory reg is two 64-bit cells)")
        for cc in ("#address-cells", "#size-cells"):
            if t.cells(rm, cc) != t.cells("/", cc):
                fail("/reserved-memory %s must equal the root's" % cc)
        for node in (rm, ):
            st = t.strings(node, "status")
            if st is not None and st != ["okay"]:
                fail("%s has status %r (must be absent or okay)" % (node, st))
        for c in t.children(rm):
            n = rm + "/" + c
            raw = t.raw(n, "reg")
            if raw is None or len(raw) != 16 or "no-map" not in (t.props(n) or []):
                continue
            st = t.strings(n, "status")
            if st is not None and st != ["okay"]:
                continue
            base = int.from_bytes(raw[0:8], "big")
            size = int.from_bytes(raw[8:16], "big")
            if base <= 0x444F0020 and 0x444F002F < base + size:
                covered = True
    if not covered:
        fail("no no-map reserved-memory child covers 0x444f0020..0x444f002f (BL31 SIP scratch slots)")

    cp = t.props("/chosen")
    if cp is None:
        fail("/chosen missing")
    else:
        if set(cp) != CHOSEN_PROPS:
            fail("/chosen properties must be exactly %s, found %s" % (sorted(CHOSEN_PROPS), sorted(cp)))
        ba = t.strings("/chosen", "bootargs")
        if not ba:
            fail("/chosen/bootargs missing")
        elif "earlycon" in " ".join(ba):
            fail("bootargs contain earlycon")
        if t.raw("/chosen", "echo64,install-mode") != b"\0\0\0\0":
            fail("/chosen/echo64,install-mode must be a 32-bit 0")


def check_fit(path, rw):
    if os.path.getsize(path) > BOOT_LIMIT:
        fail("FIT is %d bytes, over the boot_a limit 0x%x" % (os.path.getsize(path), BOOT_LIMIT))
    t = Tree(path)
    if t.children("/images") != FIT_IMAGES:
        fail("/images must hold exactly %r, found %r" % (FIT_IMAGES, t.children("/images")))
    confs = t.children("/configurations")
    if not confs:
        fail("no FIT configurations")
    for c in confs:
        node = "/configurations/" + c
        for prop, want in (("kernel", "kernel-1"), ("fdt", "fdt-1"), ("ramdisk", "ramdisk-1")):
            if t.strings(node, prop) != [want]:
                fail("configuration %s: %s must be %s, found %r" % (c, prop, want, t.strings(node, prop)))
    if t.strings("/images/fdt-1/hash-1", "algo") != ["sha256"]:
        fail("fdt-1 hash-1 algo must be sha256")
    dtb = t.raw("/images/fdt-1", "data")
    h = t.raw("/images/fdt-1/hash-1", "value")
    if dtb is None or h is None:
        fail("/images/fdt-1 data or hash-1 value missing")
        return
    if hashlib.sha256(dtb).digest() != h:
        fail("fdt-1 hash-1 does not match its data")
    with tempfile.NamedTemporaryFile(suffix=".dtb") as f:
        f.write(dtb)
        f.flush()
        check_dtb(f.name, rw)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--rw", action="store_true", help="the explicit -rw device tree: ubi0 may be writable")
    ap.add_argument("--fit", action="store_true", help="the file is a boot FIT")
    ap.add_argument("file")
    a = ap.parse_args()
    if a.fit:
        check_fit(a.file, a.rw)
    else:
        check_dtb(a.file, a.rw)
    if errors:
        for e in errors:
            print("FAIL:", e, file=sys.stderr)
        sys.exit(1)
    print("check-dts: OK (%s%s)" % (a.file, ", rw" if a.rw else ""))


if __name__ == "__main__":
    main()
