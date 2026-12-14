#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Pack the athena boot image: Android boot image header v1, kernel = Image.gz with the DTB
appended, ramdisk = the firmware initramfs (mkfwcpio.py), no second stage.

    pack.py Image.gz athena.dtb ramdisk.cpio.gz OUT.img

The header is built from the constants below through tools/linux/mainline/bootimg.py; nothing is
copied from another image. The values are the ones LK on athena expects, as found in the stock boot
image's header (load addresses, page size, os_version), with TECHO5's own command line.

The ramdisk holds only firmware files (MediaTek's MT7663 firmware, which its license does not allow
to be linked into the kernel) and no /init. LK appends root=PARTUUID=<system> init=/init to the
command line; finding no /init in the initramfs, the kernel mounts the system partition (TECHO5's
slot store) and runs /init there, as Amazon's kernel does.
"""
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.normpath(os.path.join(HERE, "..", "..", "mainline")))
import bootimg  # noqa: E402

BOOT_MAGIC = bootimg.BOOT_MAGIC
KERNEL_ADDR = 0x40200000   # LK loads Image.gz here (stock value)
RAMDISK_ADDR = 0x55000000  # LK loads the ramdisk here (stock value)
SECOND_ADDR = 0x40F00000   # stock value; unused, no second stage
TAGS_ADDR = 0x54000000     # stock value
PAGE_SIZE = 2048
HEADER_VERSION = 1
OS_VERSION = 0x20040134    # copied verbatim from the stock athena boot image header
BOARD_NAME = b""
HEADER_SIZE = bootimg.HEADER_V1_SIZE

# bootopt= first, as on the stock image (LK reads it); LK appends root= and its own arguments.
# console=ttyS0 at 921600 as stock; *_ignore_unused keep LK's display path and rails on until
# their drivers take over; mem= keeps LK's framebuffer and reserved areas above the kernel's RAM.
# An RCU stall (a core stuck in the secure firmware) panics, so panic=5 reboots a wedged unit.
CMDLINE = ("bootopt=64S3,32N2,64N2 console=ttyS0,921600 earlycon consoleblank=0 "
           "clk_ignore_unused pd_ignore_unused regulator_ignore_unused cpuidle.off=1 "
           "loglevel=7 panic=5 sysctl.kernel.panic_on_rcu_stall=1 mem=0x7e150000")
EXTRA_CMDLINE = ""

BOOT_PARTITION_SIZE = 16 * 1024 * 1024  # athena's boot partition


def pad(n):
    return bootimg.pad_to_page(n, PAGE_SIZE)


def image_id(kernel, ramdisk=b"", second=b""):
    return bootimg.boot_image_id(kernel, ramdisk, second, header_version=HEADER_VERSION)


def header(kernel_size, ramdisk_size, digest):
    return bootimg.boot_header(
        kernel_size, ramdisk_size, digest,
        kernel_addr=KERNEL_ADDR, ramdisk_addr=RAMDISK_ADDR,
        second_addr=SECOND_ADDR, tags_addr=TAGS_ADDR,
        page_size=PAGE_SIZE, header_version=HEADER_VERSION, os_version=OS_VERSION,
        board_name=BOARD_NAME, cmdline=CMDLINE, extra_cmdline=EXTRA_CMDLINE)


def pack(image_gz, dtb, ramdisk):
    return bootimg.pack_boot_image(
        image_gz, dtb, ramdisk,
        kernel_addr=KERNEL_ADDR, ramdisk_addr=RAMDISK_ADDR,
        second_addr=SECOND_ADDR, tags_addr=TAGS_ADDR,
        page_size=PAGE_SIZE, header_version=HEADER_VERSION, os_version=OS_VERSION,
        board_name=BOARD_NAME, cmdline=CMDLINE, extra_cmdline=EXTRA_CMDLINE,
        partition_size=BOOT_PARTITION_SIZE)


def main(argv):
    if len(argv) != 5:
        print("usage: pack.py Image.gz athena.dtb ramdisk.cpio.gz OUT.img", file=sys.stderr)
        return 2
    assert len(CMDLINE) < 512 and len(EXTRA_CMDLINE) < 1024
    parts = []
    for path in argv[1:4]:
        with open(path, "rb") as f:
            parts.append(f.read())
    image_gz, dtb, ramdisk = parts
    img = pack(image_gz, dtb, ramdisk)
    with open(argv[4], "wb") as f:
        f.write(img)
    print("kernel+dtb %d, ramdisk %d, boot image %d of %d" % (
        len(image_gz) + len(dtb), len(ramdisk), len(img), BOOT_PARTITION_SIZE))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
