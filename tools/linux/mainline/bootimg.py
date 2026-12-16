#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Shared firmware-initramfs and Android/LK boot-image helpers for TECHO5 mainline kernels.

Covers both boot layouts Amazon's stock LK/kaeru bootloaders expect across TECHO5 boards:
  - Header v1 without MediaTek part headers (Show 8 2nd gen `athena`: Image.gz + DTB, firmware
    initramfs);
  - Header v0 (or v1) with the 512-byte MediaTek "KERNEL" header (0x58881688) before Image.gz/zImage
    + DTB(s), as used on MT8163 (`rook`, `checkers`, `cronos`, `crown`) and MT8516 (`donut`,
    `cupcake`).

Everything here is deterministic: cpio entries are sorted, owned by 0:0 with mtime 0, and gzip
headers carry mtime 0 and no file name.
"""
import gzip
import hashlib
import os
import struct
import zlib

BOOT_MAGIC = b"ANDROID!"
FDT_MAGIC = 0xD00DFEED
FDT_MAGIC_BYTES = b"\xd0\x0d\xfe\xed"
ARM64_IMAGE_MAGIC = b"ARM\x64"
ARM32_ZIMAGE_MAGIC = 0x016F2818

MTK_MAGIC = 0x58881688
MTK_HDR_SIZE = 512

HEADER_V0_SIZE = 1632
HEADER_V1_SIZE = 1648

FW_ROOT = "lib/firmware"


def pad_to_page(n, page_size):
    """Round n up to the next multiple of page_size."""
    return (n + page_size - 1) // page_size * page_size


def newc_entry(ino, name, mode, data=b"", nlink=1):
    """Build one SVR4 portable newc cpio archive entry with uid/gid/mtime 0."""
    name_b = name.encode() + b"\0"
    hdr = "070701" + "".join("%08X" % v for v in (
        ino, mode, 0, 0, nlink, 0, len(data), 0, 0, 0, 0, len(name_b), 0))
    out = hdr.encode() + name_b
    out += b"\0" * (-len(out) % 4)
    out += data
    out += b"\0" * (-len(out) % 4)
    return out


def make_fw_cpio(fwdir, files):
    """Build a deterministic newc cpio holding each relative path in files under lib/firmware/."""
    entries = {}
    for rel in files:
        path = FW_ROOT + "/" + rel
        parts = path.split("/")
        for i in range(1, len(parts)):
            entries.setdefault("/".join(parts[:i]), None)
        with open(os.path.join(fwdir, rel), "rb") as f:
            entries[path] = f.read()
    out = b""
    for ino, name in enumerate(sorted(entries), start=1):
        data = entries[name]
        if data is None:
            out += newc_entry(ino, name, 0o040755, nlink=2)
        else:
            out += newc_entry(ino, name, 0o100644, data)
    out += newc_entry(0, "TRAILER!!!", 0, nlink=1)
    return out


def make_fw_cpio_gz(fwdir, files):
    """Return (compressed_bytes, uncompressed_cpio_len) for a firmware-only initramfs."""
    cpio = make_fw_cpio(fwdir, files)
    return gzip.compress(cpio, compresslevel=9, mtime=0), len(cpio)


def empty_cpio_gz():
    """A minimal empty newc cpio (TRAILER!!! only), gzipped, for LK builds that require rsize > 0."""
    body = newc_entry(0, "TRAILER!!!", 0, nlink=1)
    body += b"\0" * (-len(body) % 512)
    return gzip.compress(body, compresslevel=9, mtime=0)


MAX_DECOMPRESS_BYTES = 128 << 20


def gunzip_all(data, max_bytes=MAX_DECOMPRESS_BYTES):
    """Decompress one gzip member with an upper size bound; return (decompressed, trailing_bytes)."""
    d = zlib.decompressobj(16 + zlib.MAX_WBITS)
    out = d.decompress(data, max_bytes + 1)
    if len(out) > max_bytes or d.unconsumed_tail:
        raise ValueError("gzip payload exceeds %d-byte limit" % max_bytes)
    if not d.eof:
        raise ValueError("gzip stream does not end")
    return out, d.unused_data


def cpio_entries(cpio):
    """Parse a newc cpio archive -> {name: (mode, data)}. Raises ValueError if malformed."""
    entries = {}
    p = 0
    while True:
        if p + 110 > len(cpio) or cpio[p:p + 6] != b"070701":
            raise ValueError("bad cpio header at %d" % p)
        f = [int(cpio[p + 6 + 8 * i:p + 14 + 8 * i], 16) for i in range(13)]
        mode, filesize, namesize = f[1], f[6], f[11]
        if namesize < 1 or p + 110 + namesize > len(cpio):
            raise ValueError("cpio namesize %d out of bounds at %d" % (namesize, p))
        if cpio[p + 110 + namesize - 1] != 0:
            raise ValueError("unterminated cpio entry name at %d" % p)
        raw_name = cpio[p + 110:p + 110 + namesize - 1]
        if b"\x00" in raw_name:
            raise ValueError("embedded NUL in cpio entry name at %d" % p)
        name = raw_name.decode()
        p += 110 + namesize
        p += -p % 4
        if p + filesize > len(cpio):
            raise ValueError("cpio entry %r truncated at %d" % (name, p))
        data = cpio[p:p + filesize]
        p += filesize
        p += -p % 4
        if name == "TRAILER!!!":
            break
        while name.startswith("./"):
            name = name[2:]
        if name in ("", "."):
            continue
        if name in entries:
            raise ValueError("duplicate cpio entry %r" % name)
        entries[name] = (mode, data)
    if any(cpio[p:]):
        raise ValueError("data after the cpio trailer")
    return entries


def mtk_header(name, size):
    """Build the 512-byte MediaTek part header (magic 0x58881688, payload length, 32-byte name)."""
    if isinstance(name, str):
        name = name.encode()
    hdr = struct.pack("<II32s", MTK_MAGIC, size, name)
    return hdr + b"\xff" * (MTK_HDR_SIZE - len(hdr))


def strip_mtk_header(blob, expected_name=None):
    """If blob starts with a 512-byte MediaTek part header, validate and return (True, name, payload)."""
    if len(blob) >= MTK_HDR_SIZE and struct.unpack_from("<I", blob, 0)[0] == MTK_MAGIC:
        magic, size, raw_name = struct.unpack_from("<II32s", blob, 0)
        name = raw_name.split(b"\0", 1)[0]
        if any(b != 0xFF for b in blob[40:MTK_HDR_SIZE]):
            raise ValueError("MediaTek header padding is not 0xff")
        payload = blob[MTK_HDR_SIZE:]
        if size != len(payload):
            raise ValueError("MediaTek header size %d != payload %d" % (size, len(payload)))
        if expected_name is not None and name != expected_name:
            raise ValueError("MediaTek header name %r, expected %r" % (name, expected_name))
        return True, name, payload
    return False, None, blob


def dtb_compatibles(dtb):
    """Return the root node 'compatible' strings from a flattened device tree (FDT)."""
    if len(dtb) < 40 or struct.unpack_from(">I", dtb, 0)[0] != FDT_MAGIC:
        raise ValueError("not an FDT")
    totalsize = struct.unpack_from(">I", dtb, 4)[0]
    if totalsize != len(dtb):
        raise ValueError("FDT totalsize %d != %d" % (totalsize, len(dtb)))
    off_struct, off_strings = struct.unpack_from(">II", dtb, 8)
    size_strings, size_struct = struct.unpack_from(">II", dtb, 32)
    if (
        off_struct < 40
        or off_strings < 40
        or size_struct < 4
        or off_struct + size_struct > len(dtb)
        or off_strings + size_strings > len(dtb)
    ):
        raise ValueError("FDT struct/strings offsets out of bounds")
    pos = off_struct
    tag = struct.unpack_from(">I", dtb, pos)[0]
    if tag != 1:  # FDT_BEGIN_NODE
        raise ValueError("FDT does not start with BEGIN_NODE")
    pos += 4
    end = dtb.find(b"\0", pos, off_struct + size_struct)
    if end < 0:
        raise ValueError("unterminated FDT root node name")
    pos = (end + 4) & ~3
    struct_end = off_struct + size_struct
    strings_end = off_strings + size_strings
    while pos + 4 <= struct_end:
        tag = struct.unpack_from(">I", dtb, pos)[0]
        if tag == 4:  # FDT_NOP
            pos += 4
            continue
        if tag != 3:  # first child node or FDT_END: root has no compatible
            return []
        if pos + 12 > struct_end:
            raise ValueError("truncated FDT_PROP header")
        length, nameoff = struct.unpack_from(">II", dtb, pos + 4)
        if pos + 12 + length > struct_end:
            raise ValueError("FDT_PROP value exceeds dt_struct")
        str_start = off_strings + nameoff
        if str_start >= strings_end:
            raise ValueError("FDT_PROP nameoff exceeds dt_strings")
        str_nul = dtb.find(b"\0", str_start, strings_end)
        if str_nul < 0:
            raise ValueError("unterminated FDT_PROP name")
        name = dtb[str_start:str_nul]
        val = dtb[pos + 12:pos + 12 + length]
        if name == b"compatible":
            return [s.decode() for s in val.rstrip(b"\0").split(b"\0") if s]
        pos = (pos + 12 + length + 3) & ~3
    return []


def split_dtbs(blob):
    """Split one or more concatenated FDT blobs; raises ValueError on trailing non-FDT bytes."""
    if not blob:
        raise ValueError("no FDT after kernel")
    dtbs = []
    pos = 0
    while pos < len(blob):
        if pos + 40 > len(blob) or struct.unpack_from(">I", blob, pos)[0] != FDT_MAGIC:
            if not dtbs:
                raise ValueError("no FDT after kernel")
            raise ValueError("trailing non-FDT bytes at %d" % pos)
        size = struct.unpack_from(">I", blob, pos + 4)[0]
        if size < 40 or pos + size > len(blob):
            raise ValueError("FDT totalsize does not match")
        dtbs.append(blob[pos:pos + size])
        pos += size
    return dtbs


def boot_image_id(kernel, ramdisk=b"", second=b"", header_version=1):
    """Compute the mkbootimg SHA-1 id digest for header v0 or v1 (without recovery DTBO)."""
    h = hashlib.sha1()
    for blob in (kernel, ramdisk, second):
        h.update(blob)
        h.update(struct.pack("<I", len(blob)))
    if header_version >= 1:
        h.update(struct.pack("<I", 0))  # recovery_dtbo size
    return h.digest()


def boot_header(kernel_size, ramdisk_size, digest, *,
                kernel_addr, ramdisk_addr, second_addr, tags_addr,
                page_size=2048, header_version=1, os_version=0,
                board_name=b"", cmdline="", extra_cmdline=""):
    """Build a page-padded Android boot image header (v0 or v1)."""
    if isinstance(board_name, str):
        board_name = board_name.encode()
    if len(board_name) > 16:
        raise ValueError("board_name longer than 16 bytes")
    cmd_b = cmdline.encode()
    extra_b = extra_cmdline.encode()
    if len(cmd_b) >= 512 or len(extra_b) >= 1024:
        raise ValueError("cmdline exceeds Android boot header limits")
    if header_version == 0:
        hdr = struct.pack(
            "<8s10I16s512s32s1024s",
            BOOT_MAGIC,
            kernel_size, kernel_addr,
            ramdisk_size, ramdisk_addr,
            0, second_addr,
            tags_addr, page_size, header_version, os_version,
            board_name,
            cmd_b,
            digest.ljust(32, b"\0"),
            extra_b)
        assert len(hdr) == HEADER_V0_SIZE, len(hdr)
    elif header_version == 1:
        hdr = struct.pack(
            "<8s10I16s512s32s1024sIQI",
            BOOT_MAGIC,
            kernel_size, kernel_addr,
            ramdisk_size, ramdisk_addr,
            0, second_addr,
            tags_addr, page_size, header_version, os_version,
            board_name,
            cmd_b,
            digest.ljust(32, b"\0"),
            extra_b,
            0, 0, HEADER_V1_SIZE)
        assert len(hdr) == HEADER_V1_SIZE, len(hdr)
    else:
        raise ValueError("unsupported header_version %d" % header_version)
    return hdr.ljust(page_size, b"\0")


def pack_boot_image(kernel_payload, dtbs, ramdisk, *,
                    kernel_addr, ramdisk_addr, second_addr, tags_addr,
                    page_size=2048, header_version=1, os_version=0,
                    board_name=b"", cmdline="", extra_cmdline="",
                    partition_size=16 * 1024 * 1024,
                    mtk_kernel_hdr=False, atf_base=None):
    """Pack kernel (Image.gz or zImage) + DTB(s) + ramdisk into an Android v0/v1 boot image."""
    if isinstance(dtbs, (bytes, bytearray)):
        dtb_blob = bytes(dtbs)
    else:
        dtb_blob = b"".join(dtbs)
    if atf_base is not None:
        raw = gunzip_all(kernel_payload)[0] if kernel_payload[:2] == b"\x1f\x8b" else kernel_payload
        if len(raw) < 64 or raw[56:60] != ARM64_IMAGE_MAGIC:
            raise ValueError("atf_base check requires an arm64 Image")
        image_size = max(struct.unpack_from("<Q", raw, 16)[0], len(raw))
        if kernel_addr + image_size > atf_base:
            raise SystemExit("decompressed image (%#x bytes) overlaps BL31 at %#x" % (image_size, atf_base))
    body = kernel_payload + dtb_blob
    kernel = mtk_header(b"KERNEL", len(body)) + body if mtk_kernel_hdr else body
    digest = boot_image_id(kernel, ramdisk, header_version=header_version)
    hdr = boot_header(
        len(kernel), len(ramdisk), digest,
        kernel_addr=kernel_addr, ramdisk_addr=ramdisk_addr,
        second_addr=second_addr, tags_addr=tags_addr,
        page_size=page_size, header_version=header_version, os_version=os_version,
        board_name=board_name, cmdline=cmdline, extra_cmdline=extra_cmdline)
    img = (hdr +
           kernel.ljust(pad_to_page(len(kernel), page_size), b"\0") +
           ramdisk.ljust(pad_to_page(len(ramdisk), page_size), b"\0"))
    if partition_size and len(img) > partition_size:
        raise SystemExit("boot image %d bytes, the partition holds %d" % (len(img), partition_size))
    return img


def check_boot_image(img, *,
                     kernel_addr, ramdisk_addr, second_addr, tags_addr,
                     page_size=2048, header_version=1, os_version=0,
                     board_name=b"", cmdline="", extra_cmdline="",
                     partition_size=16 * 1024 * 1024,
                     arch="arm64", mtk_kernel_hdr=False,
                     ramdisk_files=None, allow_empty_ramdisk=False,
                     atf_base=None, compat_prefix=None):
    """Validate a packed Android v0/v1 boot image.

    Returns (errors, info_dict) where info_dict carries parsed kernel/dtb/ramdisk slices for
    board-specific checks (such as athena's DSP tuning slot).
    """
    errors = []

    def want(cond, msg):
        if not cond:
            errors.append(msg)

    if isinstance(board_name, str):
        board_name = board_name.encode()
    if len(img) < page_size:
        return ["shorter than one page"], None

    if header_version == 1:
        f = struct.unpack_from("<8s10I16s512s32s1024sIQI", img, 0)
        (magic, ksize, kaddr, rsize, raddr, ssize, saddr, tags, page, hv, osv,
         name, cmd, digest, extra, dtbo_size, dtbo_off, hsize) = f
        want_hsize = HEADER_V1_SIZE
    elif header_version == 0:
        f = struct.unpack_from("<8s10I16s512s32s1024s", img, 0)
        (magic, ksize, kaddr, rsize, raddr, ssize, saddr, tags, page, hv, osv,
         name, cmd, digest, extra) = f
        dtbo_size = dtbo_off = 0
        hsize = want_hsize = HEADER_V0_SIZE
    else:
        return ["unsupported expected header_version %d" % header_version], None

    want(magic == BOOT_MAGIC, "magic %r" % magic)
    want(kaddr == kernel_addr, "kernel_addr %#x" % kaddr)
    want(rsize > 0, "no ramdisk")
    want(raddr == ramdisk_addr, "ramdisk_addr %#x" % raddr)
    want(ssize == 0, "second_size %d" % ssize)
    want(saddr == second_addr, "second_addr %#x" % saddr)
    want(tags == tags_addr, "tags_addr %#x" % tags)
    want(page == page_size, "page_size %d" % page)
    want(hv == header_version, "header_version %d" % hv)
    want(osv == os_version, "os_version %#x" % osv)
    want(name == board_name.ljust(16, b"\0"), "name %r" % name)
    want(cmd == cmdline.encode().ljust(512, b"\0"), "cmdline %r" % cmd.rstrip(b"\0"))
    want(extra == extra_cmdline.encode().ljust(1024, b"\0"), "extra_cmdline")
    if header_version == 1:
        want(dtbo_size == 0 and dtbo_off == 0, "recovery_dtbo %d@%d" % (dtbo_size, dtbo_off))
        want(hsize == want_hsize, "header_size %d" % hsize)
    want(not any(img[want_hsize:page_size]), "header page padding is not zero")

    k_at = page_size
    r_at = k_at + pad_to_page(ksize, page_size)
    end = r_at + pad_to_page(rsize, page_size)
    kernel = img[k_at:k_at + ksize]
    ramdisk = img[r_at:r_at + rsize]
    want(len(img) == end, "image size %d, expected %d" % (len(img), end))
    want(len(kernel) == ksize and len(ramdisk) == rsize, "image ends early")
    want(not any(img[k_at + ksize:r_at]), "padding after the kernel is not zero")
    want(not any(img[r_at + rsize:]), "padding after the ramdisk is not zero")
    want(digest == boot_image_id(kernel, ramdisk, header_version=header_version).ljust(32, b"\0"),
         "SHA-1 id does not match the contents")
    if partition_size:
        want(len(img) <= partition_size, "larger than the boot partition")

    kbody = kernel
    kbody_off = k_at
    if mtk_kernel_hdr:
        try:
            has_hdr, _, kbody = strip_mtk_header(kernel, expected_name=b"KERNEL")
            want(has_hdr, "missing 512-byte MediaTek KERNEL header")
            if has_hdr:
                kbody_off += MTK_HDR_SIZE
        except ValueError as e:
            return errors + ["MediaTek header: %s" % e], None

    vmlinux = b""
    dtb_tail = b""
    if arch == "arm64":
        try:
            vmlinux, dtb_tail = gunzip_all(kbody)
        except (zlib.error, ValueError) as e:
            return errors + ["Image.gz: %s" % e], None
        want(len(vmlinux) >= 64 and vmlinux[56:60] == ARM64_IMAGE_MAGIC, "decompressed kernel is not an arm64 Image")
        if atf_base is not None and len(vmlinux) >= 24:
            image_size = max(struct.unpack_from("<Q", vmlinux, 16)[0], len(vmlinux))
            want(kernel_addr + image_size <= atf_base,
                 "decompressed kernel (%#x) overlaps BL31 at %#x" % (image_size, atf_base))
    elif arch == "arm":
        if kbody[:2] == b"\x1f\x8b":
            try:
                vmlinux, dtb_tail = gunzip_all(kbody)
            except (zlib.error, ValueError) as e:
                return errors + ["Image.gz: %s" % e], None
        else:
            if len(kbody) < 0x30 or struct.unpack_from("<I", kbody, 0x24)[0] != ARM32_ZIMAGE_MAGIC:
                return errors + ["kernel is not an ARM32 zImage"], None
            z_start, z_end = struct.unpack_from("<II", kbody, 0x28)
            z_size = z_end - z_start
            if z_start != 0 or z_size <= 0 or z_size > len(kbody):
                return errors + ["invalid zImage start/end offsets"], None
            vmlinux = kbody[:z_size]
            dtb_tail = kbody[z_size:]
    else:
        return errors + ["unsupported arch %r" % arch], None

    kernel_bin_len = len(kbody) - len(dtb_tail)
    dtbs = []
    if len(dtb_tail) < 40 or struct.unpack_from(">I", dtb_tail, 0)[0] != FDT_MAGIC:
        errors.append("no FDT after Image.gz" if arch == "arm64" else "no FDT after kernel")
        if len(dtb_tail) >= 8 and struct.unpack_from(">I", dtb_tail, 0)[0] == FDT_MAGIC:
            if struct.unpack_from(">I", dtb_tail, 4)[0] != len(dtb_tail):
                errors.append("FDT totalsize does not match")
    else:
        try:
            dtbs = split_dtbs(dtb_tail)
        except ValueError as e:
            errors.append(str(e))

    if compat_prefix is not None and dtbs:
        for idx, d in enumerate(dtbs):
            try:
                compats = dtb_compatibles(d)
                want(bool(compats) and compats[0].startswith(compat_prefix),
                     "dtb[%d] first compatible %r does not start with %r" % (idx, compats, compat_prefix))
            except ValueError as e:
                errors.append("dtb[%d]: %s" % (idx, e))

    cpio = b""
    try:
        cpio, rest = gunzip_all(ramdisk)
        want(not rest, "data after the ramdisk's gzip stream")
        ents = cpio_entries(cpio)
        want("init" not in ents, "ramdisk has an /init")
        if ramdisk_files is not None:
            files = {n[len("lib/firmware/"):] for n, (m, _) in ents.items()
                     if m & 0o170000 == 0o100000 and n.startswith("lib/firmware/")}
            want(files == set(ramdisk_files), "ramdisk files %s" % sorted(files))
            others = [n for n, (m, _) in ents.items()
                      if m & 0o170000 != 0o040000 and not n.startswith("lib/firmware/")]
            want(not others, "ramdisk has other entries: %s" % others)
        elif allow_empty_ramdisk:
            want(not ents, "expected an empty ramdisk, found %s" % sorted(ents))
    except (zlib.error, ValueError, UnicodeDecodeError) as e:
        errors.append("ramdisk: %s" % e)

    info = {
        "k_at": k_at,
        "ksize": ksize,
        "rsize": rsize,
        "dtb_offset": kbody_off + kernel_bin_len,
        "dtb_end": k_at + ksize,
        "vmlinux": vmlinux,
        "cpio": cpio,
        "dtbs": dtbs,
    }
    return errors, info
