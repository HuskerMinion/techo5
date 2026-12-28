#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Print the build id (the "#N" of /proc/version) baked into an Android boot image's kernel.

    kernel-build-id.py boot.img
    kernel-build-id.py --has TEXT boot.img

Reads the header (v0: kernel size at 8, page size at 36), takes the kernel from the first page behind the
header, decompresses it when it is an appended Image.gz (the device tree behind it is ignored), and prints N of the
"Linux version ... #N SMP" banner. Exit 1 and a message on stderr when there is none.

With --has, prints nothing and exits 0 only when TEXT is in the kernel (a message of a patch it must have).
"""
import re
import struct
import sys
import zlib


def kernel(img: bytes) -> bytes:
    if img[:8] != b"ANDROID!":
        raise ValueError("not an Android boot image")
    ksize, = struct.unpack_from("<I", img, 8)
    page, = struct.unpack_from("<I", img, 36)
    if page not in (2048, 4096) or ksize == 0 or page + ksize > len(img):
        raise ValueError("odd boot image header")
    kern = img[page:page + ksize]
    if kern[:2] == b"\x1f\x8b":
        d = zlib.decompressobj(31)
        kern = d.decompress(kern)
    return kern


def build_id(img: bytes) -> str:
    m = re.search(rb"Linux version [^\n\0]*? #([0-9]+) ", kernel(img))
    if not m:
        raise ValueError("no Linux version banner in the kernel")
    return m.group(1).decode()


if __name__ == "__main__":
    try:
        if sys.argv[1] == "--has":
            if not sys.argv[2] or sys.argv[2].encode() not in kernel(open(sys.argv[3], "rb").read()):
                raise ValueError("not in the kernel: %r" % sys.argv[2])
        else:
            print(build_id(open(sys.argv[1], "rb").read()))
    except Exception as e:  # noqa: BLE001
        print("kernel-build-id: %s" % e, file=sys.stderr)
        sys.exit(1)
