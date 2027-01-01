#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Check an athena boot image made by pack.py (build.sh runs this on its output).

    check-boot.py [--filled] boot.img

Delegates common Android boot header, kernel/DTB and firmware-ramdisk checks to
tools/linux/mainline/bootimg.py, then verifies that athena's DSP tuning slot magic occurs exactly
once in the whole image (inside the DTB) and is valid and empty (or holds valid data with --filled).
"""
import os
import struct
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
sys.path.insert(0, os.path.normpath(os.path.join(HERE, "..", "..", "mainline")))
import bootimg  # noqa: E402
import dsp_slot  # noqa: E402
import pack  # noqa: E402

FDT_MAGIC = bootimg.FDT_MAGIC
gunzip_all = bootimg.gunzip_all
cpio_entries = bootimg.cpio_entries

# What the ramdisk must hold (build.sh's RAMDISK_FILES), under lib/firmware
RAMDISK_FILES = {
    "LICENCE.mediatek",
    "mediatek/mt7663_n9_rebb.bin",
    "mediatek/mt7663_n9_v3.bin",
    "mediatek/mt7663pr2h.bin",
    "mediatek/mt7663pr2h_rebb.bin",
}


def check(img, filled=False):
    errors, info = bootimg.check_boot_image(
        img,
        kernel_addr=pack.KERNEL_ADDR,
        ramdisk_addr=pack.RAMDISK_ADDR,
        second_addr=pack.SECOND_ADDR,
        tags_addr=pack.TAGS_ADDR,
        page_size=pack.PAGE_SIZE,
        header_version=pack.HEADER_VERSION,
        os_version=pack.OS_VERSION,
        board_name=pack.BOARD_NAME,
        cmdline=pack.CMDLINE,
        extra_cmdline=pack.EXTRA_CMDLINE,
        partition_size=pack.BOOT_PARTITION_SIZE,
        arch="arm64",
        mtk_kernel_hdr=False,
        ramdisk_files=RAMDISK_FILES)
    if info is None:
        return errors, None

    if len(info["dtbs"]) > 1:
        errors.append("FDT totalsize does not match")
    if dsp_slot.MAGIC in info["vmlinux"]:
        errors.append("slot magic found in the decompressed kernel")
    if info["cpio"] and dsp_slot.MAGIC in info["cpio"]:
        errors.append("slot magic found in the ramdisk")

    count = img.count(dsp_slot.MAGIC)
    if count != 1:
        errors.append("slot magic found %d times in the image, expected once" % count)

    data = None
    try:
        off, slot = dsp_slot.find_slot(img)
        if not (off >= info["dtb_offset"] and off + dsp_slot.SLOT_SIZE <= info["dtb_end"]):
            errors.append("slot is not inside the DTB")
        data = dsp_slot.parse_slot(slot)
        if not (filled or not data):
            errors.append("slot is not empty (N=%d)" % len(data))
    except ValueError as e:
        errors.append("slot: %s" % e)
    return errors, data


def main(argv):
    args = argv[1:]
    filled = "--filled" in args
    args = [a for a in args if a != "--filled"]
    if len(args) != 1:
        print("usage: check-boot.py [--filled] boot.img", file=sys.stderr)
        return 2
    with open(args[0], "rb") as f:
        img = f.read()
    errors, data = check(img, filled)
    for e in errors:
        print("FAIL:", e)
    if errors:
        return 1
    print("OK: %s, %d bytes, header v%d, ramdisk %d bytes, slot %s" % (
        args[0], len(img), pack.HEADER_VERSION, struct.unpack_from("<I", img, 16)[0],
        "empty" if not data else "holds %d bytes" % len(data)))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
