#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Pack a U-Boot FIT (kernel, device tree, ramdisk) for the Echo Pop (churro) boot_a slot.

    mkfit.py --image Image --dtb mt8519-amazon-churro.dtb --ramdisk initramfs.cpio.gz \
             --epoch 1765000000 --out boot-churro.fit

mkimage is not needed: this writes a FIT source with the SHA-256 hashes already computed and
compiles it with dtc. Layout follows the stock U-Boot FIT loader of the Echo Pop (configuration
names conf-1 and churro-<hwrev>[-recovery]) and the load addresses of the reference port
(kernel 0x40200000, device tree 0x46000000, ramdisk 0x52000000; U-Boot stages the FIT itself at
0x41000000, so the uncompressed kernel must end below that).
"""
import argparse
import gzip
import hashlib
import os
import subprocess
import sys
import tempfile

BOOT_SLOT_LIMIT = 0xD0B000
KERNEL_LOAD = 0x40200000
FDT_LOAD = 0x46000000
RAMDISK_LOAD = 0x52000000
FIT_STAGE = 0x41000000
HWREVS = "proto hvt hvt-doe1 hvt-doe2 evt evt-1.1 dvt dvt-doe pvt pvt-doe".split()
DEFAULT_CONF = "churro-pvt"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--image", required=True)
    ap.add_argument("--dtb", required=True)
    ap.add_argument("--ramdisk", required=True)
    ap.add_argument("--epoch", type=int, default=1765000000)
    ap.add_argument("--out", required=True)
    ap.add_argument("--kernel-compression", choices=["none", "gzip"], default="none",
                    help="gzip: store the kernel gzip-compressed (U-Boot decompresses it to the load address)")
    a = ap.parse_args()

    kdata = open(a.image, "rb").read()
    # arm64 Image header: effective image size (incl. BSS) at offset 16
    eff = int.from_bytes(kdata[16:24], "little")
    if kdata[56:60] != b"ARM\x64":
        sys.exit("%s is not an arm64 Image" % a.image)
    if KERNEL_LOAD + eff > FIT_STAGE:
        sys.exit("kernel runs to 0x%x, past the FIT staging area at 0x%x" % (KERNEL_LOAD + eff, FIT_STAGE))
    print("kernel image_size 0x%x: runs 0x%x..0x%x, 0x%x below the FIT staging area 0x%x"
          % (eff, KERNEL_LOAD, KERNEL_LOAD + eff, FIT_STAGE - KERNEL_LOAD - eff, FIT_STAGE))

    kpath = a.image
    if a.kernel_compression == "gzip":
        kpath = a.out + ".Image.gz"
        with open(kpath, "wb") as f:
            f.write(gzip.compress(kdata, compresslevel=9, mtime=0))
        print("kernel gzip: %d -> %d bytes" % (len(kdata), os.path.getsize(kpath)))

    def node(name, desc, typ, path, load, extra, comp="none"):
        data = open(path, "rb").read()
        h = ", ".join("0x%02x" % b for b in hashlib.sha256(data).digest())
        return f"""
\t\t{name} {{
\t\t\tdescription = "{desc}";
\t\t\tdata = /incbin/("{os.path.abspath(path)}");
\t\t\ttype = "{typ}";
{extra}\t\t\tcompression = "{comp}";
\t\t\tload = <0x{load:08x}>;
{'' if typ != 'kernel' else f"\t\t\tentry = <0x{load:08x}>;\n"}\t\t\thash-1 {{
\t\t\t\talgo = "sha256";
\t\t\t\tvalue = [{h.replace('0x','').replace(', ',' ')}];
\t\t\t}};
\t\t}};
"""
    karch = '\t\t\tarch = "arm64";\n\t\t\tos = "linux";\n'
    farch = '\t\t\tarch = "arm64";\n'
    confs = ""
    names = ["conf-1"]
    for r in HWREVS:
        names += ["churro-" + r, "churro-%s-recovery" % r]
    for n in names:
        confs += f'\t\t{n} {{\n\t\t\tdescription = "Echo Pop {n}";\n\t\t\tkernel = "kernel-1";\n\t\t\tfdt = "fdt-1";\n\t\t\tramdisk = "ramdisk-1";\n\t\t}};\n'
    its = f"""/dts-v1/;

/ {{
\tdescription = "Echo Pop (churro) Linux 6.18 RAM-boot bench FIT";
\ttimestamp = <{a.epoch}>;
\t#address-cells = <1>;

\timages {{{node("kernel-1", "Linux 6.18 arm64 Image", "kernel", kpath, KERNEL_LOAD, karch, a.kernel_compression)}{node("fdt-1", "mt8519-amazon-churro", "flat_dt", a.dtb, FDT_LOAD, farch)}{node("ramdisk-1", "TECHO5 bench initramfs", "ramdisk", a.ramdisk, RAMDISK_LOAD, karch)}\t}};

\tconfigurations {{
\t\tdefault = "{DEFAULT_CONF}";
{confs}\t}};
}};
"""
    with tempfile.TemporaryDirectory() as td:
        src = os.path.join(td, "boot.its")
        open(src, "w").write(its)
        subprocess.run(["dtc", "-I", "dts", "-O", "dtb", "-q", "-o", a.out, src], check=True)
    size = os.path.getsize(a.out)
    if size > BOOT_SLOT_LIMIT:
        os.unlink(a.out)
        sys.exit("FIT is %d bytes, over the boot_a limit 0x%x" % (size, BOOT_SLOT_LIMIT))
    print("%s: %d bytes (limit %d)" % (a.out, size, BOOT_SLOT_LIMIT))


if __name__ == "__main__":
    main()
