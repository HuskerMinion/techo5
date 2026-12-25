#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Pre-flight safety checks on a built Echo Dot 4th Gen (brownie) device tree (DTB) or boot FIT.

    check-dts.py [--rw] [--fit] file.dtb|file.fit

The tree is read node by node with fdtget (not by matching text), so a renamed node, an extra
child, or a changed compatible cannot slip past. Fails (exit 1) unless ALL of these hold:
  1. Root compatible contains "amazon,brownie" and "mediatek,mt8512".
  2. /cpus defines exactly 2 CPU nodes (device_type = "cpu"), both compatible with
     "arm,cortex-a53" and enable-method = "psci".
  3. Exactly one node is compatible with "spi-nand", and its only child is "partitions", whose
     compatible is "fixed-partitions" with #address-cells = #size-cells = 1 (anything else and
     Linux's ofpart parser declines, leaving the whole chip as one writable mtd0).
  4. "partitions" has the exact 8 stock children in order: brhgptlk_0, reserve_0, brhgptlk_1,
     reserve_1, brhgptlk_2, reserve_2, brhgptlk_3 (mtd0..mtd6) and ubi0 (mtd7 at 0x340000, size
     0x1fac0000). No partition child may carry a "compatible" property (e.g. "linux,ubi" would
     auto-attach UBI). Partitions do not overlap and end at 0x1fe00000 (before the 2 MiB factory
     SPI-NAND BBT tail on the 0x20000000 chip).
  5. mtd0..mtd6 carry "read-only", always.
  6. ubi0 carries "read-only" unless --rw is given (the explicit -rw device tree); with --rw
     only ubi0 is writable (it must NOT carry "read-only").
  7. /chosen exists with stdout-path and bootargs, and bootargs contains no "earlycon".
  8. /reserved-memory has an empty "ranges", cell counts equal to the root's (2/2), no status
     other than "okay", and active no-map children covering ATF (0x43000000..0x4302ffff) and the
     BL31 SIP scratch slots in minirdump (0x444f0020..0x444f002f).
  9. The CPU thermal sensor is enabled and /thermal-zones/cpu-thermal reads it and restarts at 102 C.
  10. With --fit: the FIT is at most 0xC1C000 bytes (12,697,600-byte boot_a/boot_b slot);
     /images holds kernel-1, fdt-1, and ramdisk-1; /configurations default is
     "brownie-mt8512-nand-recovery" and includes conf-1 and brownie-mt8512-nand-recovery;
     every configuration uses kernel-1, fdt-1, and ramdisk-1; fdt-1's hash-1 is sha256 and
     matches its data; and the embedded device tree passes checks 1-8.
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
CHOSEN_PROPS = {"stdout-path", "bootargs"}
FIT_IMAGES = ["kernel-1", "fdt-1", "ramdisk-1"]
DEFAULT_CONF = "brownie-mt8512-nand-recovery"
CLOCK_CONF = "ganache-mt8512-nand-recovery"
BBT_TAIL = 0x1FE00000
BOOT_LIMIT = 0xC1C000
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


def check_dtb(path, rw, single_cpu=False, clock=False):
    if single_cpu and not rw:
        fail("--single-cpu is only valid with --rw")
    t = Tree(path)
    root_compat = t.strings("/", "compatible") or []
    for req in ("amazon,brownie", "mediatek,mt8512"):
        if req not in root_compat:
            fail("root compatible %r does not contain %s" % (root_compat, req))
    # The model with clock has its readout on a second LP5036 at 0x30; the plain Dot 4 has nothing there.
    if clock != ("amazon,ganache" in root_compat):
        fail("root compatible %r: %s" % (root_compat, "not the model with clock" if clock else "the model with clock, not the plain one"))
    readouts = [n for n in t.walk() if "ti,lp5036-frame" in (t.strings(n, "compatible") or [])]
    if [n.rsplit("/", 1)[1] for n in readouts] != (["lp5036@30"] if clock else []):
        fail("clock readout nodes: found %r" % readouts)

    # Cortex-A53 CPUs with PSCI enable-method: 2 CPUs normally, or exact 1 CPU (cpu@0) for RAM-only RW.
    cpu_nodes = [
        "/cpus/" + c
        for c in t.children("/cpus")
        if t.strings("/cpus/" + c, "device_type") == ["cpu"]
    ]
    want_cpus = ["/cpus/cpu@0"] if single_cpu else ["/cpus/cpu@0", "/cpus/cpu@1"]
    if cpu_nodes != want_cpus:
        fail("expected CPU nodes %r under /cpus, found %r" % (want_cpus, cpu_nodes))
    for cn in cpu_nodes:
        if "arm,cortex-a53" not in (t.strings(cn, "compatible") or []):
            fail("%s compatible must contain arm,cortex-a53, found %r" % (cn, t.strings(cn, "compatible")))
        if t.strings(cn, "enable-method") != ["psci"]:
            fail("%s enable-method must be psci, found %r" % (cn, t.strings(cn, "enable-method")))
        cst = t.strings(cn, "status")
        if cst is not None and cst != ["okay"]:
            fail("%s must be enabled (status=%r)" % (cn, cst))
    want_cores = ["core0"] if single_cpu else ["core0", "core1"]
    got_cores = t.children("/cpus/cpu-map/cluster0")
    if got_cores != want_cores:
        fail("expected /cpus/cpu-map/cluster0 children %r, found %r" % (want_cores, got_cores))

    # The CPU temperature: TECHO5 reads the zone named cpu-thermal. Without it Home Assistant shows none.
    therm = [n for n in t.walk() if "mediatek,mt8512-thermal" in (t.strings(n, "compatible") or [])]
    zone = "/thermal-zones/cpu-thermal"
    if len(therm) != 1 or t.strings(therm[0], "status") != ["okay"]:
        fail("expected one enabled mediatek,mt8512-thermal node, found %r" % therm)
    elif t.cells(therm[0], "phandle") is None or t.cells(zone, "thermal-sensors") != t.cells(therm[0], "phandle"):
        fail("%s must read %s" % (zone, therm[0]))
    if t.cells(zone + "/trips/cpu-crit", "temperature") != [102000] or t.strings(zone, "critical-action") != ["reboot"]:
        fail("%s must restart at 102 C" % zone)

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
        fail("partitions compatible must be fixed-partitions, found %r" % t.strings(pn, "compatible"))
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
        fail(
            "NAND partition list differs from the stock layout: %r"
            % [(p[0], hex(p[1]), hex(p[2])) for p in parts]
        )
    prev_end = 0
    for lab, off, size, ro in parts:
        if off < prev_end:
            fail("partition %s overlaps the one before it" % lab)
        prev_end = off + size
        if off + size > BBT_TAIL:
            fail("%s ends at 0x%x, past the BBT tail start 0x%x" % (lab, off + size, BBT_TAIL))
        if lab == "ubi0":
            if not rw and not ro:
                fail("ubi0 is writable; the default stage needs read-only (use the non-rw DTB)")
            if rw and ro:
                fail("--rw given but ubi0 is read-only")
        elif not ro:
            fail("%s is not read-only" % lab)
    if parts and prev_end != BBT_TAIL:
        fail("NAND partitions end at 0x%x, expected 0x%x" % (prev_end, BBT_TAIL))

    # /reserved-memory: must protect ATF (0x43000000..0x4302ffff) and BL31 SIP scratch
    # (0x444f0020..0x444f002f) with active no-map nodes.
    covered_atf = False
    covered_sip = False
    rm = "/reserved-memory"
    if t.props(rm) is None:
        fail("/reserved-memory missing")
    else:
        if "ranges" not in (t.props(rm) or []) or t.raw(rm, "ranges") != b"":
            fail("/reserved-memory must have an empty ranges property")
        if t.cells("/", "#address-cells") != [2] or t.cells("/", "#size-cells") != [2]:
            fail("root #address-cells/#size-cells must be 2/2 (reserved-memory reg is two 64-bit cells)")
        for cc in ("#address-cells", "#size-cells"):
            if t.cells(rm, cc) != t.cells("/", cc):
                fail("/reserved-memory %s must equal the root's" % cc)
        st = t.strings(rm, "status")
        if st is not None and st != ["okay"]:
            fail("%s has status %r (must be absent or okay)" % (rm, st))
        for c in t.children(rm):
            n = rm + "/" + c
            raw = t.raw(n, "reg")
            if raw is None or len(raw) != 16 or "no-map" not in (t.props(n) or []):
                continue
            cst = t.strings(n, "status")
            if cst is not None and cst != ["okay"]:
                continue
            base = int.from_bytes(raw[0:8], "big")
            size = int.from_bytes(raw[8:16], "big")
            if base <= 0x43000000 and 0x4302FFFF < base + size:
                covered_atf = True
            if base <= 0x444F0020 and 0x444F002F < base + size:
                covered_sip = True
    if not covered_atf:
        fail("no no-map reserved-memory child covers ATF 0x43000000..0x4302ffff")
    if not covered_sip:
        fail("no no-map reserved-memory child covers 0x444f0020..0x444f002f (BL31 SIP scratch slots)")

    cp = t.props("/chosen")
    if cp is None:
        fail("/chosen missing")
    else:
        if set(cp) != CHOSEN_PROPS:
            fail("/chosen properties must be %s, found %s" % (sorted(CHOSEN_PROPS), sorted(cp)))
        ba = t.strings("/chosen", "bootargs")
        if not ba:
            fail("/chosen/bootargs missing")
        elif "earlycon" in " ".join(ba):
            fail("bootargs contain earlycon")


def check_fit(path, rw, single_cpu=False, clock=False):
    if os.path.getsize(path) > BOOT_LIMIT:
        fail("FIT is %d bytes, over the boot_a/boot_b limit 0x%x" % (os.path.getsize(path), BOOT_LIMIT))
    t = Tree(path)
    images = FIT_IMAGES + (["fdt-2"] if clock else [])
    if t.children("/images") != images:
        fail("/images must hold %r, found %r" % (images, t.children("/images")))
    if t.strings("/configurations", "default") != [DEFAULT_CONF]:
        fail(
            "/configurations default must be %s, found %r"
            % (DEFAULT_CONF, t.strings("/configurations", "default"))
        )
    confs = t.children("/configurations")
    if not confs:
        fail("no FIT configurations")
    for req_conf in ("conf-1", DEFAULT_CONF) + ((CLOCK_CONF,) if clock else ()):
        if req_conf not in confs:
            fail("missing required FIT configuration %s" % req_conf)
    for c in confs:
        node = "/configurations/" + c
        fdt = "fdt-2" if c.startswith("ganache-") else "fdt-1"
        for prop, want in (("kernel", "kernel-1"), ("fdt", fdt), ("ramdisk", "ramdisk-1")):
            if t.strings(node, prop) != [want]:
                fail("configuration %s: %s must be %s, found %r" % (c, prop, want, t.strings(node, prop)))
    for name in ("fdt-1", "fdt-2") if clock else ("fdt-1",):
        if t.strings("/images/%s/hash-1" % name, "algo") != ["sha256"]:
            fail("%s hash-1 algo must be sha256" % name)
        dtb = t.raw("/images/" + name, "data")
        h = t.raw("/images/%s/hash-1" % name, "value")
        if dtb is None or h is None:
            fail("/images/%s data or hash-1 value missing" % name)
            continue
        if hashlib.sha256(dtb).digest() != h:
            fail("%s hash-1 does not match its data" % name)
        with tempfile.NamedTemporaryFile(suffix=".dtb") as f:
            f.write(dtb)
            f.flush()
            check_dtb(f.name, rw, single_cpu, name == "fdt-2")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--rw", action="store_true", help="the explicit -rw device tree: ubi0 may be writable")
    ap.add_argument("--single-cpu", action="store_true", help="the RAM-only -ram-rw device tree: exact 1 CPU (cpu@0)")
    ap.add_argument("--fit", action="store_true", help="the file is a boot FIT")
    ap.add_argument("--clock", action="store_true", help="the model with clock (ganache); with --fit: both models in one FIT")
    ap.add_argument("file")
    a = ap.parse_args()
    if a.fit:
        check_fit(a.file, a.rw, a.single_cpu, a.clock)
    else:
        check_dtb(a.file, a.rw, a.single_cpu, a.clock)
    if errors:
        for e in errors:
            print("FAIL:", e, file=sys.stderr)
        sys.exit(1)
    tags = []
    if a.rw:
        tags.append("rw")
    if a.single_cpu:
        tags.append("1cpu")
    if a.clock:
        tags.append("clock")
    suffix = (", " + ", ".join(tags)) if tags else ""
    print("check-dts: OK (%s%s)" % (a.file, suffix))


if __name__ == "__main__":
    main()
