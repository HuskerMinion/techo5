#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""pack.py: lk2nd and the unit's stock boot image as one image for boot_a.

    python3 pack.py lk2nd-amber.img stock-boot_a.img vbmeta_a.img boot_a-lk2nd.img

lk2nd takes the first 512 KiB of boot_a and boots what follows it: the stock boot image, which
starts when the store has no extlinux.conf. The header's second_size pads the size
it declares to exactly the image_size of boot in the unit's vbmeta_a, as read off the unit (it
differs between units and Android builds: 26 400 768 bytes on a stock unit, 26 419 200 after a
userdebug Android): the stock
bootloader (aboot) reads the image by its header's sizes and hands that buffer to AVB, which asks for
image_size bytes; a shorter image is a read error, on which aboot marks the slot unbootable and boots
the other one. The header's id (SHA-1 over kernel, ramdisk and second, as mkbootimg makes it) is
written again. The stock image stays whole after lk2nd (the file is 512 KiB longer than the size
the header declares): lk2nd reads it by its own header.
"""
import hashlib
import struct
import sys

OFF = 512 * 1024  # where lk2nd looks for the next image
PAGE = 2048


def pg(n):
    return (n + PAGE - 1) // PAGE * PAGE


def boot_size(vbmeta):
    """The image_size of the hash descriptor for boot in an AVB vbmeta image."""
    if vbmeta[:4] != b"AVB0":
        raise ValueError("not a vbmeta image (no AVB0)")
    auth = struct.unpack(">Q", vbmeta[12:20])[0]
    off, size = struct.unpack(">QQ", vbmeta[96:112])
    o = 256 + auth + off
    end = o + size
    while o < end:
        tag, follow = struct.unpack(">QQ", vbmeta[o:o + 16])
        if tag == 2:  # hash descriptor: image_size, hash_algorithm[32], name, salt, digest lengths, flags, reserved[60]
            image_size = struct.unpack(">Q", vbmeta[o + 16:o + 24])[0]
            name_len = struct.unpack(">I", vbmeta[o + 56:o + 60])[0]
            if vbmeta[o + 132:o + 132 + name_len] == b"boot":
                return image_size
        o += 16 + follow
    raise ValueError("no hash descriptor for boot in the vbmeta image")


def pack(lk, stock, vbmeta):
    """lk2nd, the stock boot image and the unit's vbmeta_a (as bytes) -> (the boot_a image, the size it
    declares, its second_size)."""
    if lk[:8] != b"ANDROID!" or stock[:8] != b"ANDROID!":
        raise ValueError("both images must be Android boot images")
    total = boot_size(vbmeta)
    stock = stock[:total]
    ks, rs = struct.unpack("<I", lk[8:12])[0], struct.unpack("<I", lk[16:20])[0]
    used = PAGE + pg(ks) + pg(rs)
    if len(lk) > OFF or used > OFF:
        raise ValueError("lk2nd is larger than 512 KiB")
    img = bytearray((lk.ljust(OFF, b"\0") + stock).ljust(total, b"\0"))
    second = total - used
    struct.pack_into("<I", img, 24, second)
    k, r, s = img[PAGE:PAGE + ks], img[PAGE + pg(ks):PAGE + pg(ks) + rs], img[used:used + second]
    h = hashlib.sha1()
    for x in (k, r, s):
        h.update(x)
        h.update(struct.pack("<I", len(x)))
    img[576:608] = h.digest().ljust(32, b"\0")
    return bytes(img), total, second


def main(argv):
    if len(argv) != 5:
        print(__doc__.strip(), file=sys.stderr)
        return 2
    try:
        img, total, second = pack(*(open(a, "rb").read() for a in argv[1:4]))
    except ValueError as e:
        sys.exit("pack.py: %s" % e)
    open(argv[4], "wb").write(img)
    print("%s: %d bytes, declares %d (vbmeta_a), second_size %d" % (argv[4], len(img), total, second))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
