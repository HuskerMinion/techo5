#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Extract the mic FPGA program from a cronos 4.9 boot image (host side).

    extract_fpga.py BOOT.img OUT_DIR

The program (i2s_to_spi_4ch_v208.bin, an iCE40UL640 bitstream) is Amazon's. It is never
shipped in a TECHO5 image, rootfs or repository: only its SHA-256 and length are pinned here.
Amazon's 4.9 kernel has it compiled in (CONFIG_EXTRA_FIRMWARE), so it sits inside the
gzip-compressed kernel of the unit's own boot image. This tool

  1. unpacks the Android boot image (header v0) and gunzips the kernel,
  2. finds every iCE40 header in it (ff 00 "Lattice" ... "Part: iCE40UL640-SWG16"),
  3. cuts the pinned length at each and keeps the cut whose SHA-256 is pinned,
  4. writes OUT_DIR/<name> (mode 0644) and OUT_DIR/<name>.sha256, and reads both back.

Any other result (no header, no cut with the pinned hash, a truncated image) is a refusal:
exit status 1, nothing written. Callers treat that as "do not switch kernels".
The device side is install-fpga-fw.sh, which puts the file in /data/techo5-linux/fw/.
"""
import hashlib
import os
import struct
import sys
import zlib

# name -> (length, sha256). Add a line only after hashing a program from Amazon's source.
KNOWN = {
    "i2s_to_spi_4ch_v208.bin": (
        30962,
        "0c07cb13b0656a326edc8023511903c7a7111ca013c94e9594057081afd6408b",
    ),
}
HEADER = b"\xff\x00Lattice\x00"
PART = b"Part: iCE40UL640-SWG16"
BOOT_MAGIC = b"ANDROID!"


class Refused(Exception):
    pass


def kernel_of(img):
    """The kernel part of an Android boot image (v0), gunzipped when it is gzip."""
    if len(img) < 2048 or img[:8] != BOOT_MAGIC:
        raise Refused("not an Android boot image")
    ksize, = struct.unpack_from("<I", img, 8)
    page, = struct.unpack_from("<I", img, 36)
    if page not in (2048, 4096, 8192, 16384) or ksize == 0 or page + ksize > len(img):
        raise Refused("bad kernel size or page size in the boot header")
    kern = img[page:page + ksize]
    if kern[:2] == b"\x1f\x8b":
        d = zlib.decompressobj(16 + zlib.MAX_WBITS)
        try:
            return d.decompress(kern)
        except zlib.error as e:
            raise Refused("kernel gzip stream is damaged: %s" % e)
    return kern


def candidates(blob):
    at = blob.find(HEADER)
    while at >= 0:
        if PART in blob[at:at + 0x80]:
            yield at
        at = blob.find(HEADER, at + 1)


def find_program(blob):
    """(name, bytes) of the first known program in blob, or raise Refused."""
    seen = 0
    for at in candidates(blob):
        seen += 1
        for name, (length, sha) in KNOWN.items():
            cut = blob[at:at + length]
            if len(cut) == length and hashlib.sha256(cut).hexdigest() == sha:
                return name, cut
    if seen == 0:
        raise Refused("no iCE40UL640 bitstream header in the kernel")
    raise Refused("%d iCE40 header(s) found, none matches a pinned program (length and SHA-256)" % seen)


def extract(boot_img_bytes):
    return find_program(kernel_of(boot_img_bytes))


def write_out(out_dir, name, data):
    os.makedirs(out_dir, exist_ok=True)
    path = os.path.join(out_dir, name)
    sha = hashlib.sha256(data).hexdigest()
    for p, content, mode in ((path, data, 0o644), (path + ".sha256", ("%s  %s\n" % (sha, name)).encode(), 0o644)):
        tmp = p + ".part"
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, mode)
        with os.fdopen(fd, "wb") as f:
            f.write(content)
            f.flush()
            os.fsync(f.fileno())
        os.chmod(tmp, mode)
        os.replace(tmp, p)
    with open(path, "rb") as f:
        if hashlib.sha256(f.read()).hexdigest() != sha:
            raise Refused("read-back of %s does not match" % path)
    return path, sha


def main(argv):
    if len(argv) != 3:
        print(__doc__, file=sys.stderr)
        return 2
    try:
        with open(argv[1], "rb") as f:
            img = f.read()
        name, data = extract(img)
        path, sha = write_out(argv[2], name, data)
    except (Refused, OSError) as e:
        print("REFUSED: %s" % e, file=sys.stderr)
        return 1
    print("OK: %s (%d bytes, sha256 %s)" % (path, len(data), sha))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
