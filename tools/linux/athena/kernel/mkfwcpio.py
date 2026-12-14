#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Make the athena boot image's ramdisk: a gzip'd newc cpio holding only firmware files.

    mkfwcpio.py FWDIR OUT.cpio.gz FILE...

Delegates to the shared mainline bootimg helper (tools/linux/mainline/bootimg.py).
"""
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.normpath(os.path.join(HERE, "..", "..", "mainline")))
import bootimg  # noqa: E402

FW_ROOT = bootimg.FW_ROOT
newc_entry = bootimg.newc_entry
make_cpio = bootimg.make_fw_cpio


def main(argv):
    if len(argv) < 4:
        print("usage: mkfwcpio.py FWDIR OUT.cpio.gz FILE...", file=sys.stderr)
        return 2
    gz, cpio_len = bootimg.make_fw_cpio_gz(argv[1], argv[3:])
    with open(argv[2], "wb") as f:
        f.write(gz)
    print("ramdisk: %d files, cpio %d bytes" % (len(argv) - 3, cpio_len))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
