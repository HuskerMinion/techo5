#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Pack a U-Boot FIT (kernel, device tree, ramdisk) for the Echo Dot 4th Gen (brownie) boot slot.

    mkfit.py --image Image --dtb mt8512-amazon-brownie.dtb --ramdisk initramfs.cpio.xz \
             --epoch 1766000000 --out boot-brownie.fit

mkimage is not needed: this writes a FIT source with the SHA-256 hashes already computed and
compiles it with dtc. Layout follows the stock U-Boot FIT loader of the Echo Dot 4th Gen
(configuration names conf-1 and brownie-mt8512-nand[-<hwrev>][-recovery], default
brownie-mt8512-nand-recovery) and the MT8512 U-Boot memory map (kernel 0x40200000, device tree
0x46000000, ramdisk 0x52000000; U-Boot stages the FIT itself at 0x41000000, so the uncompressed
kernel must end below 0x41000000). Enforces the 0xC1C000 (12,697,600-byte) boot_a/boot_b limit.
"""
import argparse
import gzip
import hashlib
import os
import subprocess
import sys
import tempfile

BOOT_SLOT_LIMIT = 0xC1C000
KERNEL_LOAD = 0x40200000
FDT_LOAD = 0x46000000
RAMDISK_LOAD = 0x52000000
FIT_STAGE = 0x41000000
HWREVS = "proto hvt hvt-doe evt evt-delay dvt dvt-no-delay pvt mp".split()
DEFAULT_CONF = "brownie-mt8512-nand-recovery"
CLOCK_BOARD = "ganache"  # the model with clock: its loader asks for the same names with its own board


def build_conf_names(board="brownie"):
    names = ["conf-1"] if board == "brownie" else []
    names += [board + "-mt8512-nand", board + "-mt8512-nand-recovery"]
    for r in HWREVS:
        names += [
            board + "-mt8512-nand-" + r,
            "%s-mt8512-nand-%s-recovery" % (board, r),
        ]
    return names


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--image", required=True)
    ap.add_argument("--dtb", required=True)
    ap.add_argument("--clock-dtb", help="also the model with clock (ganache): its tree as fdt-2, with its own configuration names")
    ap.add_argument("--ramdisk", required=True)
    ap.add_argument("--epoch", type=int, default=1766000000)
    ap.add_argument("--out", required=True)
    ap.add_argument(
        "--kernel-compression",
        choices=["none", "gzip"],
        default="gzip",
        help="gzip (default): store kernel gzip-compressed (U-Boot decompresses to load address)",
    )
    a = ap.parse_args()

    with open(a.image, "rb") as f:
        kdata = f.read()
    if len(kdata) < 64 or kdata[56:60] != b"ARM\x64":
        sys.exit("%s is not an arm64 Image" % a.image)
    # arm64 Image header: effective image size (incl. BSS) at offset 16
    eff = int.from_bytes(kdata[16:24], "little")
    if KERNEL_LOAD + eff > FIT_STAGE:
        sys.exit(
            "kernel runs to 0x%x, past the FIT staging area at 0x%x"
            % (KERNEL_LOAD + eff, FIT_STAGE)
        )
    print(
        "kernel image_size 0x%x: runs 0x%x..0x%x, 0x%x below the FIT staging area 0x%x"
        % (
            eff,
            KERNEL_LOAD,
            KERNEL_LOAD + eff,
            FIT_STAGE - KERNEL_LOAD - eff,
            FIT_STAGE,
        )
    )

    with tempfile.TemporaryDirectory() as td:
        kpath = a.image
        if a.kernel_compression == "gzip":
            kpath = os.path.join(td, "Image.gz")
            with open(kpath, "wb") as f:
                f.write(gzip.compress(kdata, compresslevel=9, mtime=0))
            print("kernel gzip: %d -> %d bytes" % (len(kdata), os.path.getsize(kpath)))

        def node(name, desc, typ, path, load, extra, comp="none"):
            with open(path, "rb") as f:
                data = f.read()
            h = " ".join("%02x" % b for b in hashlib.sha256(data).digest())
            entry = "" if typ != "kernel" else f"\t\t\tentry = <0x{load:08x}>;\n"
            return f"""
\t\t{name} {{
\t\t\tdescription = "{desc}";
\t\t\tdata = /incbin/("{os.path.abspath(path)}");
\t\t\ttype = "{typ}";
{extra}\t\t\tcompression = "{comp}";
\t\t\tload = <0x{load:08x}>;
{entry}\t\t\thash-1 {{
\t\t\t\talgo = "sha256";
\t\t\t\tvalue = [{h}];
\t\t\t}};
\t\t}};
"""

        karch = '\t\t\tarch = "arm64";\n\t\t\tos = "linux";\n'
        farch = '\t\t\tarch = "arm64";\n'
        confs = ""
        boards = [(n, "fdt-1") for n in build_conf_names()]
        fdt2 = ""
        if a.clock_dtb:
            boards += [(n, "fdt-2") for n in build_conf_names(CLOCK_BOARD)]
            fdt2 = node("fdt-2", "mt8512-amazon-ganache", "flat_dt", a.clock_dtb, FDT_LOAD, farch)
        for n, fdt in boards:
            confs += (
                f"\t\t{n} {{\n"
                f'\t\t\tdescription = "Echo Dot 4 {n}";\n'
                f'\t\t\tkernel = "kernel-1";\n'
                f'\t\t\tfdt = "{fdt}";\n'
                f'\t\t\tramdisk = "ramdisk-1";\n'
                f"\t\t}};\n"
            )
        its = f"""/dts-v1/;

/ {{
\tdescription = "Echo Dot 4th Gen (brownie) Linux 6.18 bench FIT";
\ttimestamp = <{a.epoch}>;
\t#address-cells = <1>;

\timages {{{node("kernel-1", "Linux 6.18 arm64 Image", "kernel", kpath, KERNEL_LOAD, karch, a.kernel_compression)}{node("fdt-1", "mt8512-amazon-brownie", "flat_dt", a.dtb, FDT_LOAD, farch)}{node("ramdisk-1", "TECHO5 bench initramfs", "ramdisk", a.ramdisk, RAMDISK_LOAD, karch)}{fdt2}\t}};

\tconfigurations {{
\t\tdefault = "{DEFAULT_CONF}";
{confs}\t}};
}};
"""
        src = os.path.join(td, "boot.its")
        with open(src, "w", encoding="utf-8") as f:
            f.write(its)
        subprocess.run(["dtc", "-I", "dts", "-O", "dtb", "-q", "-o", a.out, src], check=True)

    size = os.path.getsize(a.out)
    if size > BOOT_SLOT_LIMIT:
        os.unlink(a.out)
        sys.exit(
            "FIT is %d bytes, over the boot_a/boot_b limit 0x%x"
            % (size, BOOT_SLOT_LIMIT)
        )
    print("%s: %d bytes (limit 0x%x = %d)" % (a.out, size, BOOT_SLOT_LIMIT, BOOT_SLOT_LIMIT))


if __name__ == "__main__":
    main()
