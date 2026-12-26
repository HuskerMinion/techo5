#!/usr/bin/env python3
"""Install TECHO5 on an Echo Show 8 2nd gen (athena) from TWRP, in one command.

athena is not like the other Shows. There is no LineageOS for it. TECHO5 brings its own 64-bit
mainline Linux kernel, written to the `boot` partition, and the slot store, written to the `system`
partition: the boot and rescue environment at its root and the two root filesystem slots (a and b)
beside it. The kernel mounts `system` read-only as / and runs /init there. TECHO5's state goes into
one folder on userdata (userdata/techo5); nothing else of Fire OS's data is touched.

    python3 tools/install-athena.py --release v1.4.0
    python3 tools/install-athena.py --release v1.4.0 --name Kitchen --wifi MyNetwork
    python3 tools/install-athena.py --release v1.4.0 --for-someone-else
    python3 tools/install-athena.py --image system.img --boot boot.img --dry-run
    python3 tools/install-athena.py --kernel amazon --image system.img
    python3 tools/install-athena.py --boot-layer --release v1.4.0
    python3 tools/install-athena.py --boot-layer-off

--for-someone-else is for a Show you are giving away. It asks for no Wi-Fi network, name or key, writes none,
and marks the Show to start its own setup when it is next powered on; the new owner's Home Assistant can then
add it with nothing typed. It cannot be used with --name, --wifi, --wifi-passphrase-file or --key-file.

--let-home-assistant-add is for a Show you install for yourself and want Home Assistant to add with nothing
typed. Name, Wi-Fi and SSH key are written as usual, but no Home Assistant key: a key already on the unit
is removed, and none is kept in backups/<serial>/. On its first start with a network the Show lets a Home
Assistant add it for 30 minutes; that Home Assistant sets the key. It cannot be used with --key-file or
--for-someone-else.

The kernel's speaker amp needs Amazon's tuning for it (a TI TAS5805M register sequence). TECHO5
doesn't ship it: Amazon's kernel on the unit's own `boot` partition carries it. The installer reads it
out of the backup it makes, checks it against the known tunings by sha256, and puts it into a slot
reserved for it in TECHO5's boot image before it writes that image. The data stays on this computer
and on the unit.

`--kernel amazon` is the older path: Amazon's 32-bit kernel stays on `boot`, and only `system` is
written. The same store image works under both kernels.

The unit has to be unlocked (saiyaku-athena) and in TWRP, with adb working (`adb devices` says
recovery). Each step is checked before the next:

  1. checks    adb sees an athena in TWRP; its partition table is the one this installer knows (boot
               p20, system p21, userdata p23, the unlock's tee1_real and lk_real where they belong);
               for the mainline kernel, the screen is one it is tested on (ILI9881C with BOE
               glass, JD9365 with KD/HSD glass), or another it has tables for and --force-panel is
               given
  2. backup    every partition but cache and userdata, the boot0 and boot1 areas too, into
               backups/<serial>/partitions/, each checked against the unit's own sha256 (skipped when a
               backup is already there)
  3. images    the store image, and for the mainline kernel the boot image: yours (--image, --boot) or
               the release's, checked against its signed manifest
  4. amp       mainline only: the unit's speaker tuning, from Fire OS's boot in the backup, into the
               boot image's tuning slot; the boot image's id recomputed
  5. write     asked once; only then are system and boot unmounted if TWRP had them mounted, and
               written: system, then boot (mainline only), each read back from the flash and compared
               by sha256; the store on system is then grown to fill its partition, from TWRP (Amazon's
               kernel refuses to grow it once it runs: #192). Before this nothing on the unit changes:
               userdata is only mounted, and read-only when TWRP has not mounted it already
  6. settings  name, Home Assistant key, SSH key and Wi-Fi (added to the unit's saved networks) into
               userdata/techo5
  7. boot      restart into TECHO5; the first boot grows the store to fill the partition, then slot a
               starts; the install watches for the daemon over the USB serial console
  8. wake      optional (skipped with --no-vendor-wake): serves Fire OS's backed-up p21-system.img
               on 127.0.0.1 only, gated by a random URL token and forwarded over the installer's
               SSH connection (-R), so the unit copies its own Amazon wake-word engine without
               opening a LAN listener or sending the image in plaintext; skipped cleanly on images
               without the wake-engine helpers, and if the backup or engine is missing the install
               still succeeds

Writes go to two partitions, system (p21) and boot (p20), and only after the partition table names
them so; --boot-layer also writes misc (p6), the 32 bytes of the A/B record and nothing else. Never tee1
or tee1_real (the unlock: writing them bricks the unit), lk, lk_real, lk2_real, preloader, boot0,
recovery (TWRP), vendor or anything else.

Windows, Linux and macOS alike; needs Python 3 and adb. The Home Assistant key is kept in
backups/<serial>/home-assistant.key; a unit that already has one keeps it, so Home Assistant keeps the
device. The way back to Fire OS is printed at the end, and in docs/install-athena.md.

`--boot-layer` (opt-in) moves a unit that already runs TECHO5's mainline kernel to the boot layer:
TECHO5's U-Boot in `boot`, an A/B record in `misc`, and each slot starting its own kernel from the
store. It keeps the store, both slots and the settings, and works in this order: boot and misc saved
into backups/<serial>/boot-layer/; the record written, the slot running now good; each slot's kernel
put at slots/<x>/boot/boot.img (its rootfs's own, else the kernel in boot today); then U-Boot, packed
into the release's boot image with the unit's amp tuning filled in as for the kernel, written to
boot. `--boot-layer-off` is the way back: the saved kernel back in boot, the record cleared.
docs/install-athena.md, "The boot layer".

`--show-amp-tables <stock boot image>` reads a Fire OS boot image on this computer and prints the amp
tunings found in it and their sha256, to add a firmware version this installer doesn't know yet. It
needs no unit.
"""
import argparse
import gzip
import hashlib
import hmac
import http.server
import os
import re
import secrets
import shlex
import shutil
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time
import zlib

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from techo5lib import (CONSOLE_TECHO5, LET_ADD_HELP, LET_ADD_MARKER, Adb, Console, Fail, Release,  # noqa: E402
                       ask_name, ask_wifi, check_gift, check_let_add, check_let_add_release, confirm,
                       default_dir, fail, let_add_done, need, new_api_key, note, pick_unit, run_main, step,
                       valid_api_key, wifi_conf, write_private)

REPO = 'HuskerMinion/techo5'
BOARD_NAME = 'Echo Show 8 2nd gen'

# The eMMC as TWRP's kernel names it (mmcblk1; TECHO5's mainline kernel calls it mmcblk0). Found again
# on the unit: the one whose p21 is named system.
MMC = 'mmcblk1'
MMC_CANDIDATES = ('mmcblk1', 'mmcblk0')

# The partitions this installer writes, by number and by the name the partition table gives them.
SYSTEM = 21
BOOT = 20
WRITABLE = {SYSTEM: 'system', BOOT: 'boot'}


def dev(n):
    return '/dev/block/%sp%d' % (MMC, n)


# The partition table of an unlocked athena, as far as this installer relies on it: the numbers it
# writes or mounts, and the unlock's own partitions, which prove the table is the one it was made for.
# The partition table itself names 3, 4, 18 and 19 tee1, tee2, lk and lk2; TWRP's by-name links call
# them tee1_real... and point tee1, lk... at /dev/null (seen on unit 1, 2026-10-15). Either name is
# the same partition, so either is accepted.
LAYOUT = {
    3: ('tee1', 'tee1_real'), 4: ('tee2', 'tee2_real'), 6: ('misc',), 7: ('recovery',), 12: ('vendor',),
    18: ('lk', 'lk_real'), 19: ('lk2', 'lk2_real'), 20: ('boot',), 21: ('system',), 22: ('cache',),
    23: ('userdata',),
}
USERDATA = 23

# Never written, whatever a table says: the unlock (tee1, and the original lk it replaces), the real
# bootloader and TEE it loads, the boot ROM's area, TWRP, the drivers. misc is written by nothing but the
# boot layer's record (write_record, clear_record): its 32 bytes at byte 2048, with --boot-layer. lk is
# written by nothing but put_logo: TECHO5's logo into its 6105-byte logo slot, over the one known LK.
PROTECTED = {'tee1', 'tee2', 'tee1_real', 'tee2_real', 'lk', 'lk2', 'lk_real', 'lk2_real', 'boot0', 'boot1',
             'preloader', 'recovery', 'vendor', 'kb', 'dkb', 'persist', 'misc', 'nvcfg', 'boot_para',
             'metadata', 'spmfw', 'sspm_1', 'userdata'}

# Not saved: cache is Fire OS's scratch space, userdata is not written (only one folder is added to it).
NOT_SAVED = {'cache', 'userdata'}

# What wpa_supplicant reads (the format boot.sh writes from Android's saved networks): the name and
# WPA's key, both as hex, so only the key ever reaches the unit, never the passphrase.
WIFI_CONF = 'ctrl_interface=/run/wpa\nupdate_config=0\nnetwork={\n\tssid=%s\n\tscan_ssid=1\n\tpsk=%s\n}\n'

EXT4_MAGIC = b'\x53\xef'
STORE_LABEL = b'techo5-store'

# ------------------------------------------------------------------------------------------ the amp tuning
#
# Amazon compiles two TAS5805M register sequences into its kernel's tas5805m driver and picks one with
# the device tree's speaker-config (0 = table A, 1 = table B). Each entry is {u32 reg, u32 val, u32 0},
# little endian; reg 0xfe means "wait val ms". Before the main table the driver sends a short preboot
# sequence (reset, deep sleep, HiZ). The mainline driver loads raw reg,val byte pairs and sends its own
# preboot, so the main table converts to that by dropping the delays and the zero word.
#
# Known tunings, by the sha256 of the converted table. A firmware version whose tables are not here
# stops the installer: add its hashes after checking them (--show-amp-tables, docs/install-athena.md).
KNOWN_AMP_TABLES = {
    # Fire OS PS7574.1.7080N (both tables of its kernel)
    '8c14a75c68e77d071cfc512f2fbeb002351eb2f26b0ee945bd94e87b10c45c49': ('A', 'Fire OS 7080, table A'),
    '5f3f4ddbcb081b6ac49a361c529ef99fcb010cee0100ae37088d831601ba9248': ('B', 'Fire OS 7080, table B'),
}
SPEAKER_CONFIG_TABLE = {0: 'A', 1: 'B'}

# The start of the preboot sequence (page 0, book 0, deep sleep, wait 2 ms, reset), the same in both
# tables. It marks where a main table ends; the preboot itself ends at its DEVICE_CTRL_2 = 2 write.
PREBOOT_START = ((0x00, 0x00), (0x7f, 0x00), (0x03, 0x02), (0xfe, 0x02), (0x01, 0x11))
PREBOOT_END = (0x02, 0x02)
MIN_TABLE = 100
# A table last in its run ends only where the entries stop looking like entries, and some kernels (an
# athena that ran a LineageOS-era kernel, #535) put a few more {reg, val, 0}-shaped words after it. A
# table is also tried with up to this many trailing entries left off; only a known hash is taken.
MAX_TRAILING = 8

# TECHO5's boot image reserves this slot for the tuning: magic, u32 N, sha256 of the data, the data,
# zeros to the end of the slot. It ships with N = 0.
SLOT_MAGIC = b'T5DSPCF1'
SLOT_SIZE = 8192
SLOT_HEAD = 44
SLOT_MAX = SLOT_SIZE - SLOT_HEAD

# The screens TECHO5's mainline kernel has tables for, by LK's name for each: (jd936x_id vendor nibble,
# or None where both controllers use it; what to call it). The kernel picks the unit's own at boot
# (panel-athena-select.c). Only the tested ones are installed without --force-panel.
PANELS = {
    'ili9881c_wxga_dsi_vdo_st_boe': (6, 'ILI9881C, BOE glass'),
    'ili9881c_wxga_dsi_vdo_st_kd_hsd': (None, 'ILI9881C, KD/HSD glass'),
    'ili9881c_wxga_dsi_vdo_st_inx': (8, 'ILI9881C, INX glass'),
    'ili9881c_wxga_dsi_vdo_st_kd_hsd_onyx': (9, 'ILI9881C, KD/HSD glass (onyx)'),
    'ili9881c_wxga_dsi_vdo_st_kd_inx_o': (0xa, 'ILI9881C, KD/INX glass'),
    'jd936x_wxga_dsi_vdo_athena_st_kd_hsd': (1, 'JD9365, KD/HSD glass'),
    'jd936x_wxga_dsi_vdo_athena_st_kd_hsd_new': (2, 'JD9365, KD/HSD glass (new)'),
    'jd936x_wxga_dsi_vdo_athena_st_kd_hsd_proto': (None, 'JD9365, KD/HSD glass (proto)'),
    'jd936x_wxga_dsi_vdo_athena_st_boe': (4, 'JD9365, BOE glass'),
    'jd936x_wxga_dsi_vdo_athena_st_boe_new': (5, 'JD9365, BOE glass (new)'),
    'jd936x_wxga_dsi_vdo_athena_st_inx': (7, 'JD9365, INX glass'),
}
# The screens tested on units: ILI9881C with BOE glass on ours, JD9365 with KD/HSD glass (#187) and JD9365
# with BOE glass (new) (#361) by users.
PANELS_TESTED = ('ili9881c_wxga_dsi_vdo_st_boe', 'jd936x_wxga_dsi_vdo_athena_st_kd_hsd',
                 'jd936x_wxga_dsi_vdo_athena_st_boe_new')


def image_name(version):
    """What a release calls athena's store image."""
    return 'techo5-system-athena-%s.img.gz' % version


def boot_name(version):
    """What a release calls athena's mainline boot image."""
    return 'techo5-boot-athena-%s.img' % version


def quote(s):
    return "'" + s.replace("'", "'\\''") + "'"


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, 'rb') as f:
        for chunk in iter(lambda: f.read(1 << 20), b''):
            h.update(chunk)
    return h.hexdigest()


def first_word(text):
    return (text or '').split(' ')[0].strip()


# ------------------------------------------------------------------------------------------ boot images

class BootImage:
    """An Android boot image, header version 0 to 2, as LK reads it."""

    def __init__(self, data, what='the boot image'):
        if len(data) < 1648 or data[:8] != b'ANDROID!':
            fail('%s is not an Android boot image' % what)
        (self.kernel_size, _, self.ramdisk_size, _, self.second_size, _, _, self.page,
         self.version) = struct.unpack('<9I', data[8:44])
        if self.page not in (2048, 4096, 8192, 16384):
            fail('%s has a page size of %d' % (what, self.page))
        if self.version > 2:
            fail('%s has header version %d; this installer knows 0 to 2' % (what, self.version))
        self.data = data
        self.what = what
        pad = lambda n: (n + self.page - 1) // self.page * self.page  # noqa: E731
        self.kernel_at = self.page
        self.ramdisk_at = self.kernel_at + pad(self.kernel_size)
        self.second_at = self.ramdisk_at + pad(self.ramdisk_size)
        end = self.second_at + self.second_size
        self.dtbo = self.dtb = b''
        if self.version >= 1:
            size, off = struct.unpack('<IQ', data[1632:1644])
            if size:
                self.dtbo = data[off:off + size]
                if len(self.dtbo) != size:
                    fail('%s ends inside its recovery dtbo' % what)
        if self.version >= 2:
            size = struct.unpack('<I', data[1648:1652])[0]
            at = self.second_at + pad(self.second_size) + pad(len(self.dtbo))
            self.dtb = data[at:at + size]
            if len(self.dtb) != size:
                fail('%s ends inside its dtb' % what)
        if end > len(data):
            fail('%s is %d bytes, shorter than its header says (%d)' % (what, len(data), end))

    def kernel(self):
        return self.data[self.kernel_at:self.kernel_at + self.kernel_size]

    def ramdisk(self):
        return self.data[self.ramdisk_at:self.ramdisk_at + self.ramdisk_size]

    def second(self):
        return self.data[self.second_at:self.second_at + self.second_size]

    def stored_id(self):
        return bytes(self.data[576:608])

    def computed_id(self):
        """The header's id the way mkbootimg (and TECHO5's packer) make it: SHA-1 over each part followed
        by its size, the recovery dtbo from version 1, the dtb from version 2; padded to 32 bytes."""
        h = hashlib.sha1()
        parts = [self.kernel(), self.ramdisk(), self.second()]
        if self.version >= 1:
            parts.append(self.dtbo)
        if self.version >= 2:
            parts.append(self.dtb)
        for blob in parts:
            h.update(blob)
            h.update(struct.pack('<I', len(blob)))
        return h.digest().ljust(32, b'\0')


def slot_offset(data, what='the boot image'):
    """Where the tuning slot is: the magic exactly once, with a whole slot after it."""
    n = data.count(SLOT_MAGIC)
    if n != 1:
        fail('%s has %d amp tuning slots, not one: it is not a TECHO5 athena boot image this installer '
             'can fill' % (what, n))
    at = data.find(SLOT_MAGIC)
    if at + SLOT_SIZE > len(data):
        fail('the amp tuning slot in %s runs past its end' % what)
    return at


def is_techo5_boot(data):
    return SLOT_MAGIC in data and not is_techo5_uboot(data)


# Every TECHO5 athena U-Boot build carries this string (u-boot-amazon-echo's CONFIG_AB_SELF_MARKER,
# as TECHO5's athena build sets it).
UBOOT_MARKER = b'techo5-athena-uboot-' + b'image'


def is_techo5_uboot(data):
    """Whether a boot image is TECHO5's U-Boot (the boot layer, tools/linux/README.md): its kernel part, gunzipped (or as
    it is, for a raw build), holds the U-Boot marker. Its DTB carries a tuning slot like a kernel's, so
    is_techo5_boot alone would take it for one."""
    try:
        img = BootImage(data)
    except Fail:
        return False
    k = data[img.kernel_at:img.kernel_at + img.kernel_size]
    try:
        payload = zlib.decompressobj(16 + zlib.MAX_WBITS).decompress(k, 64 << 20)
    except zlib.error:
        payload = k
    return UBOOT_MARKER in payload or UBOOT_MARKER in k


def check_techo5_boot(data, what='the boot image'):
    """A TECHO5 mainline boot image as shipped: an Android boot image whose id is right, with one empty
    tuning slot inside the part LK loads."""
    img = BootImage(data, what)
    if img.stored_id() != img.computed_id():
        fail('%s: its header id does not match its contents; it is damaged, or not made the way this '
             'installer can re-sign' % what)
    at = slot_offset(data, what)
    if not (img.kernel_at <= at and at + SLOT_SIZE <= img.second_at + img.second_size):
        fail('the amp tuning slot in %s is not inside its kernel, ramdisk or second stage' % what)
    n = struct.unpack('<I', data[at + 8:at + 12])[0]
    if n != 0:
        fail('the amp tuning slot in %s is already filled (%d bytes); use the image as released' % (what, n))
    if any(data[at + SLOT_HEAD:at + SLOT_SIZE]):
        fail('the amp tuning slot in %s is not empty' % what)
    return img


def fill_slot(data, table, what='the boot image'):
    """The boot image with the tuning in its slot and its header id recomputed; the same size."""
    check_techo5_boot(bytes(data), what)
    if not table or len(table) > SLOT_MAX or len(table) % 2:
        fail('the amp tuning is %d bytes; the slot takes an even number up to %d' % (len(table), SLOT_MAX))
    out = bytearray(data)
    at = slot_offset(out, what)
    out[at + 8:at + 12] = struct.pack('<I', len(table))
    out[at + 12:at + 44] = hashlib.sha256(table).digest()
    out[at + SLOT_HEAD:at + SLOT_HEAD + len(table)] = table
    out[576:608] = BootImage(bytes(out), what).computed_id()
    return bytes(out)


def read_slot(data):
    """The tuning in a filled slot, checked against its own sha256."""
    at = slot_offset(data)
    n = struct.unpack('<I', data[at + 8:at + 12])[0]
    blob = data[at + SLOT_HEAD:at + SLOT_HEAD + n]
    if n == 0 or n > SLOT_MAX or hashlib.sha256(blob).digest() != data[at + 12:at + 44]:
        return None
    return blob


# ------------------------------------------------------------------------------------------ Amazon's kernel

def lz4_legacy(data):
    """LZ4's legacy frame (what the kernel's lz4 compression writes), decoded."""
    out = bytearray()
    p = 4
    while p + 4 <= len(data):
        size = struct.unpack('<I', data[p:p + 4])[0]
        if size == 0x184c2102 or size == 0 or p + 4 + size > len(data):
            break
        blk = data[p + 4:p + 4 + size]
        p += 4 + size
        i = 0
        while i < len(blk):
            tok = blk[i]
            i += 1
            lit = tok >> 4
            if lit == 15:
                while True:
                    b = blk[i]
                    i += 1
                    lit += b
                    if b != 255:
                        break
            out += blk[i:i + lit]
            i += lit
            if i >= len(blk):
                break
            off = blk[i] | blk[i + 1] << 8
            i += 2
            ml = tok & 15
            if ml == 15:
                while True:
                    b = blk[i]
                    i += 1
                    ml += b
                    if b != 255:
                        break
            ml += 4
            if off == 0 or off > len(out):
                raise ValueError('bad lz4 match')
            for _ in range(ml):
                out.append(out[-off])
    return bytes(out)


def kernel_image(kernel):
    """The uncompressed kernel inside a boot image's kernel part: a 32-bit zImage with a gzip or LZ4
    payload, an Image.gz, or an uncompressed arm64 Image."""
    if kernel[0x38:0x3c] == b'ARMd':
        return kernel
    tries = []
    for magic in (b'\x1f\x8b\x08', b'\x02\x21\x4c\x18'):
        at = kernel.find(magic)
        while at >= 0 and len(tries) < 64:
            tries.append(at)
            at = kernel.find(magic, at + 1)
    for at in sorted(tries):
        try:
            if kernel[at] == 0x1f:
                raw = zlib.decompressobj(16 + zlib.MAX_WBITS).decompress(kernel[at:])
            else:
                raw = lz4_legacy(kernel[at:])
        except (zlib.error, ValueError, IndexError):
            continue
        if len(raw) >= 1 << 20:
            return raw
    fail("no compressed kernel found in Fire OS's boot image")


def fdt_props(blob):
    """[(path, name, value)] of a flattened device tree; minimal, for reading a few properties."""
    magic, total, off_struct, off_strings, _, version = struct.unpack('>6I', blob[:24])
    if magic != 0xd00dfeed or version < 16:
        raise ValueError('not a device tree')
    p, path, out = off_struct, [], []
    while p + 4 <= total:
        tok = struct.unpack('>I', blob[p:p + 4])[0]
        p += 4
        if tok == 1:
            e = blob.index(b'\0', p)
            path.append(blob[p:e].decode('ascii', 'replace'))
            p = (e + 4) & ~3
        elif tok == 2:
            path.pop()
        elif tok == 3:
            size, name_at = struct.unpack('>II', blob[p:p + 8])
            p += 8
            s = off_strings + name_at
            out.append(('/'.join(path) or '/', blob[s:blob.index(b'\0', s)].decode('ascii', 'replace'),
                        blob[p:p + size]))
            p = (p + size + 3) & ~3
        elif tok == 4:
            continue
        elif tok == 9:
            return out
        else:
            raise ValueError('bad device tree token %d' % tok)
    raise ValueError('device tree has no end')


def find_dtbs(blob):
    """Every well-formed device tree in blob (Amazon appends one per board revision to its kernel)."""
    found, at = [], blob.find(b'\xd0\x0d\xfe\xed')
    while at >= 0:
        if at + 40 <= len(blob):
            total = struct.unpack('>I', blob[at + 4:at + 8])[0]
            if 40 < total <= len(blob) - at:
                try:
                    found.append(fdt_props(blob[at:at + total]))
                except (ValueError, IndexError, struct.error):
                    pass
        at = blob.find(b'\xd0\x0d\xfe\xed', at + 4)
    return found


def strings(value):
    return [s.decode('ascii', 'replace') for s in value.split(b'\0') if s]


def dtb_compatible(props):
    for path, name, value in props:
        if path == '/' and name == 'compatible':
            return strings(value)
    return []


def dtb_speaker_configs(props):
    """speaker-config of each enabled tas5805m node in one device tree."""
    nodes = {}
    for path, name, value in props:
        nodes.setdefault(path, {})[name] = value
    out = []
    for path, p in sorted(nodes.items()):
        if 'ti,tas5805m' not in strings(p.get('compatible', b'')):
            continue
        status = strings(p.get('status', b'okay'))
        if status and status[0] not in ('okay', 'ok'):
            continue
        if len(p.get('speaker-config', b'')) == 4:
            out.append(struct.unpack('>I', p['speaker-config'])[0])
    return out


def speaker_config(dtbs, live_compatible=None):
    """The speaker-config Amazon's kernel uses on this unit: from the device tree LK picks for it (the
    one whose compatible list is the unit's), else the one every athena device tree agrees on."""
    if live_compatible:
        mine = [d for d in dtbs if dtb_compatible(d) == live_compatible]
        values = sorted({v for d in mine for v in dtb_speaker_configs(d)})
        if len(values) == 1:
            return values[0], 'device tree %s' % live_compatible[0]
    athena = [d for d in dtbs if 'amzn,athena' in dtb_compatible(d)]
    values = sorted({v for d in athena for v in dtb_speaker_configs(d)})
    if len(values) == 1:
        return values[0], 'all %d athena device trees' % len(athena)
    if not values:
        fail("Fire OS's boot image has no athena device tree with an enabled tas5805m speaker-config")
    fail("Fire OS's athena device trees disagree on speaker-config (%s) and none is this unit's (%s)"
         % (values, ' '.join(live_compatible or ['?'])))


def amp_entry_ok(reg, val, zero):
    return zero == 0 and reg < 0x100 and val < 0x100


def amp_tables(raw):
    """Every main table of TAS5805M writes in a decompressed kernel, found by structure rather than by
    offset: a run of 12-byte entries {reg, val, 0} (reg and val below 0x100), split at each copy of the
    preboot sequence. Returns [(offset, [(reg, val), ...])]."""
    sig = b''.join(struct.pack('<3I', r, v, 0) for r, v in PREBOOT_START)
    tables = []
    seen_runs = set()
    at = raw.find(sig)
    while at >= 0:
        if at % 4 == 0:
            start = at
            while start >= 12 and amp_entry_ok(*struct.unpack('<3I', raw[start - 12:start])):
                start -= 12
            if start not in seen_runs:
                seen_runs.add(start)
                end = at
                while end + 12 <= len(raw) and amp_entry_ok(*struct.unpack('<3I', raw[end:end + 12])):
                    end += 12
                entries = [struct.unpack('<3I', raw[o:o + 12])[:2] for o in range(start, end, 12)]
                tables += split_run(entries, start)
        at = raw.find(sig, at + 1)
    return tables


def split_run(entries, base):
    """A run of entries cut into the main tables between preboot sequences."""
    out, seg = [], 0
    i = 0
    n = len(PREBOOT_START)
    while i < len(entries):
        if tuple(entries[i:i + n]) == PREBOOT_START:
            if i - seg >= MIN_TABLE:
                out.append((base + 12 * seg, entries[seg:i]))
            j = i + n
            while j < len(entries) and entries[j] != PREBOOT_END:
                j += 1
            i = seg = j + 1
            continue
        i += 1
    if len(entries) - seg >= MIN_TABLE:
        out.append((base + 12 * seg, entries[seg:]))
    return out


def known_table(entries, want=None):
    """(blob, (letter, description), entries left off) for the longest form of a table that is a known
    tuning (of table want, if given), trying up to MAX_TRAILING trailing entries left off; else None."""
    for cut in range(0, MAX_TRAILING + 1):
        if len(entries) - cut < MIN_TABLE:
            break
        blob = mainline_table(entries[:len(entries) - cut])
        known = KNOWN_AMP_TABLES.get(hashlib.sha256(blob).hexdigest())
        if known and (want is None or known[0] == want):
            return blob, known, cut
    return None


def left_off(cut):
    return ' (%d trailing entries after the table left off)' % cut if cut else ''


def mainline_table(entries):
    """A main table as mainline's tas5805m loads it: reg,val byte pairs, the 0xfe delays left out."""
    return bytes(b for reg, val in entries if reg != 0xfe for b in (reg, val))


def stock_amp_tuning(boot_data, live_compatible=None, what="Fire OS's boot image"):
    """(table bytes, letter, description, speaker-config, where it came from) for this unit, from
    Amazon's boot image, checked against the known tunings."""
    if is_techo5_boot(boot_data):
        fail('%s is TECHO5\'s, not Fire OS\'s' % what)
    img = BootImage(boot_data, what)
    kernel = img.kernel()
    raw = kernel_image(kernel)
    dtbs = find_dtbs(kernel) + find_dtbs(img.second()) + find_dtbs(img.dtb)
    if not dtbs:
        fail('%s carries no device tree' % what)
    cfg, source = speaker_config(dtbs, live_compatible)
    if cfg not in SPEAKER_CONFIG_TABLE:
        fail('%s says speaker-config %d; this installer knows 0 and 1' % (what, cfg))
    want = SPEAKER_CONFIG_TABLE[cfg]
    found = []
    for _, entries in amp_tables(raw):
        found.append(hashlib.sha256(mainline_table(entries)).hexdigest())
        match = known_table(entries, want)
        if match:
            blob, known, cut = match
            return blob, want, known[1] + left_off(cut), cfg, source
    fail('this unit uses amp table %s (speaker-config %d, from %s), and its Fire OS kernel holds no table\n'
         '   this installer knows (found: %s). That Fire OS version is not known yet, so TECHO5\'s kernel\n'
         '   cannot be given its speaker tuning. Use --kernel amazon, or see "A Fire OS version the installer\n'
         '   doesn\'t know" in docs/install-athena.md.'
         % (want, cfg, source, ', '.join(h[:16] for h in found) or 'none'))


def show_amp_tables(path):
    """--show-amp-tables: what a Fire OS boot image holds, for adding a firmware version."""
    with open(path, 'rb') as f:
        data = f.read()
    img = BootImage(data, path)
    print('%s: sha256 %s' % (path, hashlib.sha256(data).hexdigest()))
    kernel = img.kernel()
    raw = kernel_image(kernel)
    print('kernel: %d bytes compressed, %d uncompressed' % (len(kernel), len(raw)))
    for d in find_dtbs(kernel) + find_dtbs(img.second()) + find_dtbs(img.dtb):
        print('device tree %-60s speaker-config %s' % (' '.join(dtb_compatible(d)), dtb_speaker_configs(d) or '-'))
    for off, entries in amp_tables(raw):
        blob = mainline_table(entries)
        h = hashlib.sha256(blob).hexdigest()
        match = known_table(entries)
        print('table at 0x%x: %d entries, %d delays, %d bytes for mainline, sha256 %s %s'
              % (off, len(entries), sum(1 for r, _ in entries if r == 0xfe), len(blob), h,
                 '(%s%s)' % (match[1][1], left_off(match[2])) if match else '(not known)'))
        if match and match[2]:
            print('   left off: %s' % ' '.join('%02x=%02x' % e for e in entries[len(entries) - match[2]:]))


# ------------------------------------------------------------------------------------------ the unit

def find_mmc(adb):
    """The eMMC's name in TWRP: the device whose p21 is named system."""
    for m in MMC_CANDIDATES:
        if adb.sh('sed -n "s/^PARTNAME=//p" /sys/class/block/%sp%d/uevent 2>/dev/null' % (m, SYSTEM)) == 'system':
            return m
    fail('no eMMC with a partition 21 named system: this is not the partition table of an unlocked athena')


def partitions(adb):
    """{number: (name, bytes)} for the unit's eMMC, from sysfs. TWRP's grep crashes on this unit, so
    sed reads the names."""
    out = adb.sh('for d in /sys/class/block/%sp*; do n=${d##*%sp}; '
                 'echo "$n $(sed -n "s/^PARTNAME=//p" $d/uevent) $(cat $d/size)"; done' % (MMC, MMC))
    parts = {}
    for line in out.split('\n'):
        f = line.split()
        if len(f) == 3 and f[0].isdigit() and f[2].isdigit():
            parts[int(f[0])] = (f[1], int(f[2]) * 512)
    return parts


def is_athena(adb):
    """What the unit says it is: TWRP's build properties, and the device tree's compatible list."""
    props = ' '.join(adb.sh('getprop %s' % p) for p in
                     ('ro.product.device', 'ro.build.product', 'ro.product.vendor.device', 'ro.product.board'))
    compat = adb.sh("cat /proc/device-tree/compatible 2>/dev/null | tr '\\0' ' '")
    return 'athena' in props.split() or 'amzn,athena' in compat.split(), (props.strip(), compat.strip())


def check_layout(parts):
    for n, names in sorted(LAYOUT.items()):
        got = parts.get(n, ('(none)', 0))[0]
        if got not in names:
            fail('partition %d on this unit is %s, not %s: this is not the partition table of an unlocked athena\n'
                 '   this installer knows, so nothing will be written. (Is this an Echo Show 8 2nd gen unlocked\n'
                 '   with saiyaku-athena?)' % (n, got, ' or '.join(names)))


def panel_of(adb, work):
    """(jd936x_id or None, LK's panel name or None): what LK told the kernel TWRP runs, on its command
    line and in the framebuffer tag it leaves in the device tree."""
    cmdline = adb.sh('cat /proc/cmdline 2>/dev/null') + ' ' + adb.sh(
        "cat /proc/device-tree/chosen/bootargs 2>/dev/null | tr '\\0' ' '")
    m = re.search(r'(?:^|\s)jd936x_id=(0x[0-9a-fA-F]+|\d+)(?:\s|$)', cmdline)
    panel_id = int(m.group(1), 0) if m else None
    tmp = os.path.join(work, 'athena-videolfb.bin')
    adb.exec_out_to_file('cat /proc/device-tree/chosen/atag,videolfb 2>/dev/null', tmp)
    try:
        with open(tmp, 'rb') as f:
            m = re.search(rb'[a-z0-9_]+_dsi_[a-z0-9_]+', f.read())
    finally:
        os.remove(tmp)
    return panel_id, m.group(0).decode() if m else None


def check_panel(panel_id, lk_name, force):
    """Refuses the mainline kernel on a screen it isn't tested on, unless forced. Returns what to say about it."""
    said = 'jd936x_id=%s, LK panel %s' % ('0x%02x' % panel_id if panel_id is not None else '?', lk_name or '?')
    which, doubt = panel_which(panel_id, lk_name)
    if which in PANELS_TESTED and not doubt:
        return 'screen: %s (%s), one TECHO5\'s kernel is tested on' % (PANELS[which][1], said)
    reach = ('give --wifi and --ssh-key too, so the unit can be reached if the screen stays dark; "Which '
             'screen" in\n   docs/install-athena.md has the way back')
    if which:
        why = 'this unit\'s screen is the %s (%s)' % (PANELS[which][1], said)
        if doubt:
            why += ': %s, and TECHO5\'s kernel would pick that one' % doubt
        else:
            why += ': TECHO5\'s kernel has its tables, but they have not been tested on a unit yet'
        if force:
            return why + '; going on (--force-panel): if the screen stays dark, see "Which screen"'
        fail(why + '.\n   To try it, run this again with --force-panel; ' + reach + '. Or use --kernel amazon '
             '(Amazon\'s kernel\n   drives every screen).')
    if panel_id is None and lk_name is None:
        why = 'TWRP does not show which screen this unit has (no jd936x_id on its command line, no LK panel name)'
    else:
        why = 'this unit\'s screen is not one TECHO5\'s mainline kernel knows (%s)' % said
    if force:
        return why + '; going on anyway (--force-panel): the screen may stay dark'
    fail(why + '.\n   With TECHO5\'s kernel the screen would stay dark. Use --kernel amazon (Amazon\'s kernel '
         'drives every\n   screen), or --force-panel if you know better (and ' + reach + ').')


def panel_which(panel_id, lk_name):
    """(LK's name for the screen TECHO5's kernel would pick, or None; why that pick is in doubt, or None).
    As the kernel picks: by LK's name, else by the id's vendor nibble where only one screen has it."""
    nibble = panel_id & 0xf if panel_id is not None else None
    if lk_name in PANELS:
        want = PANELS[lk_name][0]
        if nibble is not None and want is not None and want != nibble:
            return lk_name, 'LK\'s name and jd936x_id disagree'
        return lk_name, None
    named = [n for n, (nib, _) in PANELS.items() if nibble is not None and nib == nibble]
    if len(named) != 1:
        return None, None
    if lk_name is not None:
        return named[0], 'LK names a screen this installer does not know, so this is by jd936x_id'
    return named[0], None


def live_speaker_config(adb):
    """speaker-config in the device tree TWRP runs with, when it has one (the same board's tree)."""
    out = adb.sh('for f in /proc/device-tree/*/tas5805m@*/speaker-config '
                 '/proc/device-tree/*/*/tas5805m@*/speaker-config; do [ -f "$f" ] && od -An -tx1 "$f"; done')
    values = set()
    for line in out.split('\n'):
        b = line.split()
        if len(b) == 4 and all(re.fullmatch('[0-9a-f]{2}', x) for x in b):
            values.add(int(''.join(b), 16))
    return values


def mounts_of(adb, block):
    """Where a block device is mounted, by whatever name /proc/mounts gives it (TWRP mounts by-name)."""
    out = adb.sh('awk \'{print $1, $2}\' /proc/mounts | while read d m; do '
                 '[ "$(readlink -f "$d" 2>/dev/null)" = "%s" ] && echo "$m"; done' % block)
    return [m for m in out.split('\n') if m.strip()]


def target_ok(adb, parts, n):
    """A write target, checked again right before every write: one of the two this installer writes,
    the node exists, is a block device, is the partition so named, and is not a link to anything else."""
    want = WRITABLE.get(n)
    name, size = parts[n]
    if want is None or name != want or name in PROTECTED:
        fail('refusing to write: partition %d is %s' % (n, name))
    d = dev(n)
    out = adb.sh('[ -b {d} ] && echo BLOCK; readlink -f {d}; sed -n "s/^PARTNAME=//p" /sys/class/block/{m}p{n}/uevent'
                 .format(d=d, m=MMC, n=n)).split('\n')
    if len(out) < 3 or out[0] != 'BLOCK' or out[1] != d or out[2] != want:
        fail('refusing to write: %s is not the %s partition as expected (%s)' % (d, want, ' / '.join(out)))
    return size


OWN_USERDATA = '/tmp/t5-userdata'


def userdata_dir(adb, dry_run):
    """Where userdata is mounted in TWRP, mounting it when TWRP has not. Its root is never encrypted, so
    TECHO5's folder there is readable however TWRP left Fire OS's own. Mounted here, it is read-only
    until the install is confirmed (userdata_writable)."""
    block = dev(USERDATA)
    for m in mounts_of(adb, block):
        if adb.sh('[ -d %s ] && echo YES' % quote(m)) == 'YES':
            return m
    if dry_run:
        return None
    out = adb.sh('mkdir -p %s && mount -t ext4 -o ro %s %s && echo MOUNTED' % (OWN_USERDATA, block, OWN_USERDATA))
    if 'MOUNTED' not in out:
        fail('userdata (%s) could not be mounted in TWRP: %s\n'
             '   TECHO5 keeps its settings there. Mount Data in TWRP (Mount menu) and run this again.' % (block, out))
    return OWN_USERDATA


# An update downloads its root filesystem (about 85 MB) to userdata before installing it, and Fire OS's
# own data shares that partition: a unit whose userdata is nearly full installs, then fails every update
# with "bytes free on /data/techo5-linux" (a 1.1 GB Fire OS update left in ota_package, 2026-12-07).
LOW_USERDATA_MB = 300


def userdata_room(adb, ud):
    """A warning when userdata has under LOW_USERDATA_MB free, naming Fire OS's downloaded update in
    ota_package when there is one, or None. Only a warning: nothing of Fire OS's is deleted here."""
    out = adb.sh("df -k %s 2>/dev/null | tail -n 1 | awk '{print $(NF-2)}'" % quote(ud))
    if not out.isdigit():
        return None
    free = int(out) >> 10
    if free >= LOW_USERDATA_MB:
        return None
    msg = ('userdata has only %d MB free, and an update needs about 100 MB there to download into: until '
           'there is more room, updates will fail with "bytes free on /data/techo5-linux"' % free)
    ota = adb.sh('du -sk %s 2>/dev/null' % quote(ud + '/ota_package')).split()
    if ota and ota[0].isdigit() and int(ota[0]) >> 10 >= 10:
        msg += ('.\n   Fire OS left a downloaded update of %d MB in ota_package; it can be deleted '
                '(adb shell "rm -rf %s/ota_package/*"), and Fire OS downloads it again if it is ever needed'
                % (int(ota[0]) >> 10, ud))
    return msg


def userdata_writable(adb, ud):
    """userdata read-write for the settings, once the install is confirmed. TWRP's own mount is left as
    TWRP made it; the one this installer made read-only is remounted read-write."""
    if ud != OWN_USERDATA:
        return
    out = adb.sh('mount -o remount,rw %s && echo REMOUNTED' % OWN_USERDATA)
    if 'REMOUNTED' not in out:
        fail('userdata (%s) could not be made writable for the settings: %s\n'
             '   system and boot are written. Mount Data in TWRP (Mount menu) and run this again: it keeps\n'
             '   the backup and writes the same images and the settings.' % (dev(USERDATA), out))


def userdata_ready(adb, ud):
    """For Adb.push's ready: userdata mounted where the settings go, mounted again (read-write) where
    this installer had mounted it. TWRP may have restarted since, and a push before then would land in
    its RAM disk instead."""
    def ready():
        if ud in mounts_of(adb, dev(USERDATA)):
            return True
        if ud == OWN_USERDATA:
            adb.sh('mkdir -p %s && mount -t ext4 %s %s' % (OWN_USERDATA, dev(USERDATA), OWN_USERDATA))
            return ud in mounts_of(adb, dev(USERDATA))
        return False
    return ready


def read_partition(adb, n, size, path):
    """A partition into a file here, compared with the sha256 the unit computes of its own."""
    adb.exec_out_to_file('dd if=%s bs=1048576 2>/dev/null' % dev(n), path + '.partial')
    if os.path.getsize(path + '.partial') != size:
        fail('reading %s gave %d bytes, not %d' % (dev(n), os.path.getsize(path + '.partial'), size))
    if sha256_file(path + '.partial') != first_word(adb.sh('sha256sum %s' % dev(n))):
        fail('reading %s: the copy here is not what the unit reads' % dev(n))
    os.replace(path + '.partial', path)
    return path


# ------------------------------------------------------------------------------------------ backup

def save_partitions(adb, parts, folder):
    """Every partition but cache and userdata, and the boot areas, into folder, each compared with the
    sha256 the unit computes of its own. Read only; nothing on the unit changes."""
    os.makedirs(folder, exist_ok=True)
    sums = []
    todo = [(dev(n), 'p%d-%s.img' % (n, name), size)
            for n, (name, size) in sorted(parts.items()) if name not in NOT_SAVED]
    for b in ('boot0', 'boot1'):
        size = int(adb.sh('cat /sys/class/block/%s%s/size 2>/dev/null' % (MMC, b)) or 0) * 512
        # TWRP links mmcblk1boot0 (the preloader's area) to /dev/null, as it does tee1 and lk, so it
        # cannot be read, or written, from TWRP at all (unit 1, 2026-10-15). Nothing here writes it.
        if size and adb.sh('readlink /dev/block/%s%s 2>/dev/null' % (MMC, b)).strip() == '/dev/null':
            note('%s%s is not readable from TWRP (it points at /dev/null); not saved, and never written'
                 % (MMC, b))
            continue
        if size:
            todo.append(('/dev/block/%s%s' % (MMC, b), '%s%s.img' % (MMC, b), size))
    for d, name, size in todo:
        out = os.path.join(folder, name)
        if size >= 64 << 20:
            note('saving %s (%d MiB)...' % (name, size >> 20))
        adb.exec_out_to_file('dd if=%s bs=1048576 2>/dev/null' % d, out + '.partial')
        got = os.path.getsize(out + '.partial')
        if got != size:
            fail('saving %s gave %d bytes, not %d' % (d, got, size))
        mine = sha256_file(out + '.partial')
        theirs = first_word(adb.sh('sha256sum %s' % d))
        if mine != theirs:
            fail('saving %s: the copy here (%s) is not what the unit reads (%s)' % (d, mine[:16], theirs[:16]))
        os.replace(out + '.partial', out)
        sums.append('%s  %s' % (mine, name))
    with open(os.path.join(folder, 'SHA256SUMS'), 'w') as f:
        f.write('\n'.join(sums) + '\n')
    return len(sums)


def backup_done(folder):
    try:
        with open(os.path.join(folder, 'SHA256SUMS')) as f:
            names = f.read()
    except OSError:
        return False
    return all(re.search(r'\sp%d-%s\.img$' % (n, LAYOUT[n][0]), names, re.M) and
               os.path.exists(os.path.join(folder, 'p%d-%s.img' % (n, LAYOUT[n][0]))) for n in (BOOT, SYSTEM))


# ------------------------------------------------------------------------------------------ the images

def raw_image(path, work):
    """The image as a raw file: a .gz is unpacked into work first."""
    if not path.endswith('.gz'):
        return path
    out = os.path.join(work, os.path.basename(path)[:-3])
    with gzip.open(path, 'rb') as src, open(out + '.partial', 'wb') as dst:
        shutil.copyfileobj(src, dst, 1 << 20)
    os.replace(out + '.partial', out)
    return out


def check_image(path):
    """A TECHO5 athena store: ext4, labeled techo5-store, a whole number of 4 KiB blocks."""
    size = os.path.getsize(path)
    with open(path, 'rb') as f:
        sb = f.read(2048)[1024:]
    if len(sb) < 136 or sb[56:58] != EXT4_MAGIC:
        fail('%s is not an ext4 image' % path)
    label = sb[120:136].rstrip(b'\0')
    if label != STORE_LABEL:
        fail("%s is labeled '%s', not '%s': not an athena store image (tools/linux/athena/mkstore.sh)"
             % (path, label.decode('ascii', 'replace'), STORE_LABEL.decode()))
    if size % 4096:
        fail('%s is %d bytes, not a whole number of blocks' % (path, size))
    return size


def unmount(adb, n):
    """TWRP may have a partition mounted; it has to be free before it is written."""
    for m in mounts_of(adb, dev(n)):
        adb.sh('umount %s' % quote(m))
    still = mounts_of(adb, dev(n))
    if still:
        fail('the %s partition is mounted at %s and would not unmount; unmount it in TWRP (Mount menu)\n'
             '   and run this again' % (WRITABLE[n], ', '.join(still)))


# The marker grow_store's script prints when the store was grown and checked clean.
GROWN = 'T5-STORE-GROWN'


def grow_store(adb):
    """Grow the store just written to fill its partition, here in TWRP, with nothing mounted. The first
    boot grows it online otherwise, but Amazon's 4.4 kernel flags the filesystem with errors as it
    mounts it, and then refuses the online grow at every boot: a unit left at the image's 200 MiB could
    never take an update (#192). Not done (TWRP without the tools, or the resize failing) leaves it to
    the first boot as before."""
    d = dev(SYSTEM)
    out = adb.sh('command -v e2fsck >/dev/null && command -v resize2fs >/dev/null || { echo no-tools; exit; }; '
                 'e2fsck -fy %s >/dev/null 2>&1; [ $? -le 1 ] || { echo e2fsck-failed; exit; }; '
                 'resize2fs %s >/dev/null 2>&1 || { echo resize-failed; exit; }; '
                 'e2fsck -fn %s >/dev/null 2>&1 && echo %s' % (d, d, d, GROWN))
    if GROWN in out:
        note('store grown to fill %s, and checked clean' % d)
    else:
        note('the store was not grown here (%s); the first boot grows it' % (out.strip() or 'no answer'))


def write_partition(adb, parts, n, image, want):
    """An image onto partition n, through TWRP's RAM disk, read back from the flash."""
    size = os.path.getsize(image)
    psize = target_ok(adb, parts, n)
    name = WRITABLE[n]
    if size > psize:
        fail('the %s image (%d MiB) is larger than the partition (%d MiB)' % (name, size >> 20, psize >> 20))
    unmount(adb, n)
    free = adb.sh("df -k /tmp | awk 'NR==2 {print $4}'")
    if free.isdigit() and int(free) * 1024 < size + (32 << 20):
        fail("TWRP's /tmp has %d MiB free, and the image needs %d MiB" % (int(free) >> 10, size >> 20))
    remote = '/tmp/techo5-%s.img' % name
    note('pushing the %s image (%d MiB) through TWRP; this is silent and takes a few minutes' % (name, size >> 20))
    adb.push(image, remote)
    if first_word(adb.sh('sha256sum ' + remote)) != want:
        adb.sh('rm -f ' + remote)
        fail('the %s image changed on its way to the unit; nothing was written' % name)

    def readback():
        # From the flash rather than the page cache, which would only give back what was just written.
        return first_word(adb.sh('sync; echo 3 > /proc/sys/vm/drop_caches; head -c %d %s | sha256sum'
                                 % (size, dev(n))))

    for attempt in (1, 2):
        target_ok(adb, parts, n)
        note('writing %s and reading it back from the flash; this is silent too' % dev(n))
        adb.sh('dd if=%s of=%s bs=1048576 2>/dev/null; sync' % (remote, dev(n)))
        if readback() == want:
            adb.sh('rm -f ' + remote)
            return attempt
        note('the %s partition did not read back as written (try %d of 2)' % (name, attempt))
    fail('the %s partition did not read back as written, twice. Do not restart the unit from here.\n'
         '   The image is still in TWRP\'s /tmp; try again with this installer, or put Fire OS back\n'
         '   (see the way back in docs/install-athena.md).' % name)


# ------------------------------------------------------------------------------------------ the boot logo
#
# What athena's bootloader paints at power-on is compiled into LK itself (lk, p18): the "amazon" wordmark
# is a 6105-byte zlib bundle at file offset 0x85CBC (docs/hardware.md, "Boot logo"). TECHO5's wordmark
# goes into that slot in place, the same slot and the same way as on the Show 5 and Show 8 1st gen
# (tools/linux/patch-lk-logo.py --base 0x56000000 --bundle 0x85CBC --in-place --key 24 --colors 16;
# done on both of our units on 2026-10-15). tools/boot-logo/athena-wordmark.bin is that slot. LK is the
# one partition here whose loss cannot be undone from fastboot (fastboot lives in it), so the slot is
# only ever written over the exact LK it was made for, checked whole before and after.
LK = 18
LK_SIZE = 1 << 20
LK_LOGO_FILE = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'boot-logo', 'athena-wordmark.bin')
LK_LOGO_SHA = '75673b918796eed183860bc275479e5efc82690fc69904c3644c3e4b649ac6b6'
LK_LOGO_AT = 0x85CBC
LK_LOGO_SIZE = 6105
LK_STOCK = '293bdb34869cf331d82dc474d0816bd4fed86535cf4b061fe69fdfc55c97bdba'
LK_TECHO5 = '61b7a6c738ef498def6ddf62fee0f01bfac996ec80aa1e1ef552cac549ef7a63'
LK_DD_OK = 'T5-LK-DD-OK'


def lk_backup(folder):
    """The saved copy of lk in the backup, by either name TWRP gives it."""
    for name in LAYOUT[LK]:
        path = os.path.join(folder, 'p%d-%s.img' % (LK, name))
        if os.path.exists(path):
            return path
    return None


def lk_on_flash(adb):
    """lk's sha256, read from the flash rather than the page cache."""
    return first_word(adb.sh('sync; echo 3 > /proc/sys/vm/drop_caches; sha256sum %s' % dev(LK)))


def put_logo(adb, folder):
    """TECHO5's wordmark into LK's logo slot. What it did, as a line for the log; a unit it does not fit
    keeps Amazon's logo. A read back that is wrong puts the saved lk back at once, before anything
    restarts the unit."""
    d = dev(LK)
    # TWRP points some of the unlock's by-name links at /dev/null; lk must be the real block device.
    if adb.sh('[ -b %s ] && [ ! -L %s ] && echo yes' % (d, d)) != 'yes':
        return "kept Amazon's boot logo: %s is not a block device here" % d
    now = lk_on_flash(adb)
    if now == LK_TECHO5:
        return 'the TECHO5 boot logo is already there'
    if now != LK_STOCK:
        return "kept Amazon's boot logo: this unit's bootloader (lk) is not the one the logo was made for"
    backup = lk_backup(folder)
    if not backup:
        return "kept Amazon's boot logo: lk (p%d) is not among the partitions saved" % LK
    with open(backup, 'rb') as f:
        saved = f.read()
    with open(LK_LOGO_FILE, 'rb') as f:
        logo = f.read()
    if hashlib.sha256(saved).hexdigest() != LK_STOCK or len(saved) != LK_SIZE:
        return "kept Amazon's boot logo: the saved lk in %s is not the unit's" % backup
    if len(logo) != LK_LOGO_SIZE or hashlib.sha256(logo).hexdigest() != LK_LOGO_SHA:
        return "kept Amazon's boot logo: %s is not the one this installer knows" % LK_LOGO_FILE
    if hashlib.sha256(saved[:LK_LOGO_AT] + logo + saved[LK_LOGO_AT + LK_LOGO_SIZE:]).hexdigest() != LK_TECHO5:
        return "kept Amazon's boot logo: the patched bootloader would not be the one that has been run"

    remote_logo = '/tmp/techo5-lk-logo.bin'
    adb.push(LK_LOGO_FILE, remote_logo)
    if first_word(adb.sh('sha256sum %s' % remote_logo)) != LK_LOGO_SHA:
        adb.sh('rm -f %s' % remote_logo)
        return "kept Amazon's boot logo: the logo changed on its way to the unit"
    # No conv=notrunc: TWRP's busybox dd is built without conv= and writes nothing when given one (as for
    # the A/B record below), and a block device is never truncated anyway.
    out = adb.sh('dd if=%s of=%s bs=1 seek=%d count=%d && echo %s; sync; rm -f %s'
                 % (remote_logo, d, LK_LOGO_AT, LK_LOGO_SIZE, LK_DD_OK, remote_logo))
    after = lk_on_flash(adb)
    if after == LK_TECHO5:
        return 'the TECHO5 boot logo written into lk (p%d) and read back from the flash' % LK
    if after == LK_STOCK and LK_DD_OK not in out:
        return "kept Amazon's boot logo: writing the logo failed (%s), and lk is unchanged" % (out.strip()[-200:] or 'no answer')

    # Wrong on the flash: the verified backup goes back whole.
    remote_lk = '/tmp/techo5-lk.img'
    adb.push(backup, remote_lk)
    if first_word(adb.sh('sha256sum %s' % remote_lk)) == LK_STOCK:
        adb.sh('dd if=%s of=%s bs=4096 && sync' % (remote_lk, d))
        if lk_on_flash(adb) == LK_STOCK:
            adb.sh('rm -f %s' % remote_lk)
            return "kept Amazon's boot logo: writing the logo did not read back right, so the saved lk was put back"
    fail('lk (%s) did not read back right after the boot logo, nor after putting the saved copy back.\n'
         '   Do not restart the unit: LK is its bootloader. Write the saved copy again:\n'
         '     adb push %s %s\n'
         '     adb shell "dd if=%s of=%s bs=4096; sync"\n'
         '   and check that adb shell sha256sum %s gives %s' % (d, backup, remote_lk, remote_lk, d, d, LK_STOCK))


# ------------------------------------------------------------------------------------------ the boot layer
#
# The boot layer (opt-in; issue #336, tools/linux/README.md, docs/install-athena.md "The boot layer"):
# TECHO5's U-Boot with abboot in boot (p20) in place of the kernel. It keeps an A/B record in misc,
# picks the slot, counts its tries and starts that slot's own kernel from slots/<x>/boot/boot.img on
# the store. --boot-layer moves a unit that runs TECHO5's mainline kernel there, keeping its store and
# both slots; --boot-layer-off puts the kernel it ran before back. U-Boot is built by the release
# workflow (tools/linux/athena/uboot/build.sh) and packed here, by u-boot-amazon-echo's pack-uboot.py,
# into the release's own boot image shape, so its device tree holds the tuning slot the installer fills.

MISC = 6
# The A/B record: 32 bytes at byte 2048 of misc, the layout of AOSP's bootloader_control
# (u-boot-amazon-echo SPEC.md, "The A/B record"). Bytes 2048-4095 hold the record and nothing else.
RECORD_AT = 2048
AREA_SIZE = 2048
AB_MAGIC = 0x42414342
PACKER = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'linux', 'athena', 'uboot', 'pack-uboot.py')
# Where the store is mounted in TWRP while the slots' boot files are put in.
STORE_MNT = '/tmp/t5-store'
# What a store's /init and a slot's boot.sh must hold to run under the boot layer (#338): /init boots
# the slot named by ab.slot= and feeds the watchdog, boot.sh marks the slot good and keeps the kernel
# update off.
STORE_NEEDS = (('init', 't5_ab_slot'), ('lib/techo5-lib.sh', 't5_watchdog'))
SLOT_NEEDS = ('etc/techo5/boot.sh', 't5_boot_layer')
SLOT_KERNEL = 'usr/share/techo5/kernel/boot-athena.img'
HDR_ARGS = 'usr/share/techo5/kernel/boot-header-args'


def uboot_name(version):
    """What a release calls athena's U-Boot (the boot layer), as CI built it."""
    return 'techo5-uboot-athena-%s.bin' % version


def ab_crc(b):
    return zlib.crc32(bytes(b[:28])) & 0xffffffff


def ab_decode(raw):
    """{'last': 'a'|'b'|'-', 'a': (priority, tries, successful), 'b': ...} of a valid record, else None."""
    if len(raw) < 32 or struct.unpack_from('<I', raw, 4)[0] != AB_MAGIC:
        return None
    if struct.unpack_from('<I', raw, 28)[0] != ab_crc(raw):
        return None
    if raw[8] != 1 or (raw[9] & 7) < 2:
        return None
    rec = {'last': chr(raw[1]) if raw[0:1] == b'_' and raw[1:2] in (b'a', b'b') else '-'}
    for i, s in enumerate('ab'):
        b = raw[12 + 2 * i]
        rec[s] = (b & 15, (b >> 4) & 7, b >> 7)
    return rec


def ab_record(current, states):
    """The record a unit moving to the boot layer starts with: what bootctl init, set-active <current>
    and mark-good <current> leave, the running slot good and first; the other slot as its files on the
    store say (slotctl's slots/<x>.state): good, on trial with the tries it has left, or not bootable.
    states maps a slot to good, 'trial N', bad or none (empty, or not fit for the boot layer)."""
    slots = {}
    for s in 'ab':
        st = states.get(s, 'none')
        if s == current:
            slots[s] = (15, 3, 1)
        elif st == 'good':
            slots[s] = (14, 3, 1)
        elif re.fullmatch(r'trial [1-7]', st):
            slots[s] = (14, int(st.split()[1]), 0)
        else:
            slots[s] = (0, 0, 0)
    b = bytearray(32)
    b[0:4] = b'_' + current.encode() + b'\0\0'
    struct.pack_into('<I', b, 4, AB_MAGIC)
    b[8], b[9] = 1, 2
    for i, s in enumerate('ab'):
        p, t, ok = slots[s]
        b[12 + 2 * i] = p | t << 4 | (0x80 if ok else 0)
    struct.pack_into('<I', b, 28, ab_crc(b))
    return bytes(b)


def ab_words(raw):
    rec = ab_decode(raw)
    if not rec:
        return 'no record'
    word = lambda x: 'bad' if not (x[0] and (x[2] or x[1])) else ('good' if x[2] else 'trial')  # noqa: E731
    return ', '.join('slot %s %s (priority %d)' % (s, word(rec[s]), rec[s][0]) for s in 'ab')


def misc_ok(adb, parts):
    """misc, checked right before it is read for a write or written: partition 6, so named, a block
    device that is no link to anything else. Only the record's 32 bytes are ever written."""
    name = parts.get(MISC, ('(none)', 0))[0]
    if name != 'misc':
        fail('refusing to write: partition %d is %s, not misc' % (MISC, name))
    d = dev(MISC)
    out = adb.sh('[ -b {d} ] && echo BLOCK; readlink -f {d}; sed -n "s/^PARTNAME=//p" /sys/class/block/{m}p{n}/uevent'
                 .format(d=d, m=MMC, n=MISC)).split('\n')
    if len(out) < 3 or out[0] != 'BLOCK' or out[1] != d or out[2] != 'misc':
        fail('refusing to write: %s is not the misc partition as expected (%s)' % (d, ' / '.join(out)))


def read_area(adb, work):
    """misc bytes 2048-4095, from the flash."""
    tmp = os.path.join(work, 'athena-misc-area.bin')
    adb.exec_out_to_file('sync; echo 3 > /proc/sys/vm/drop_caches; dd if=%s bs=%d skip=1 count=1 2>/dev/null'
                         % (dev(MISC), AREA_SIZE), tmp)
    data = read_file(tmp)
    os.remove(tmp)
    if len(data) != AREA_SIZE:
        fail('reading misc gave %d bytes, not %d' % (len(data), AREA_SIZE))
    return data


def area_free(area):
    """Whether the record may be written: the area is all zero, or holds a valid record (the SPEC's rule,
    as bootctl keeps it). Other data there belongs to someone else and is never written over."""
    return not any(area) or ab_decode(area) is not None


def write_record(adb, parts, work, rec):
    """The 32 bytes of the record into misc at byte 2048, nothing else, read back from the flash."""
    misc_ok(adb, parts)
    if not area_free(read_area(adb, work)):
        fail('misc bytes 2048-4095 hold data that is not an A/B record; not writing over it')
    tmp = os.path.join(work, 'athena-ab-record.bin')
    with open(tmp, 'wb') as f:
        f.write(rec)
    remote = '/tmp/techo5-ab-record.bin'
    adb.push(tmp, remote)
    os.remove(tmp)
    if first_word(adb.sh('sha256sum ' + remote)) != hashlib.sha256(rec).hexdigest():
        fail('the A/B record changed on its way to the unit; nothing was written')
    misc_ok(adb, parts)
    # No conv=notrunc: TWRP's busybox dd is built without conv= and writes nothing when given one, and a
    # block device is never truncated anyway.
    adb.sh('dd if=%s of=%s bs=32 seek=%d count=1 2>/dev/null; sync; rm -f %s'
           % (remote, dev(MISC), RECORD_AT // 32, remote))
    if read_area(adb, work)[:32] != rec:
        fail('misc did not read back with the A/B record written. Do not restart the unit from here: boot\n'
             '   still holds the kernel, so it would start as before; run this again.')


def clear_record(adb, parts, work):
    """The record gone (the 32 bytes zero, as before the boot layer), where there is one. Returns whether
    there was."""
    misc_ok(adb, parts)
    area = read_area(adb, work)
    if ab_decode(area) is None:
        return False
    write_zero = os.path.join(work, 'athena-ab-zero.bin')
    with open(write_zero, 'wb') as f:
        f.write(bytes(32))
    adb.push(write_zero, '/tmp/techo5-ab-zero.bin')
    os.remove(write_zero)
    misc_ok(adb, parts)
    adb.sh('dd if=/tmp/techo5-ab-zero.bin of=%s bs=32 seek=%d count=1 2>/dev/null; sync; '
           'rm -f /tmp/techo5-ab-zero.bin' % (dev(MISC), RECORD_AT // 32))
    if any(read_area(adb, work)[:32]):
        fail('misc did not read back with the A/B record cleared')
    return True


def boot_image_bytes(data, what):
    """A boot image without the partition's padding after it: the header page, kernel and ramdisk (no
    second stage or dtbo, as TECHO5's kernels have none), each to the page."""
    img = BootImage(data, what)
    if img.second_size or img.dtbo or img.dtb:
        fail('%s has a second stage or a separate device tree; not a TECHO5 athena kernel' % what)
    if img.stored_id() != img.computed_id():
        fail('%s: its header id does not match its contents' % what)
    return data[:img.ramdisk_at + (img.ramdisk_size + img.page - 1) // img.page * img.page]


def check_uboot_bin(data, what):
    if data[0x38:0x3c] != b'ARM\x64':
        fail('%s has no arm64 Image header: it is not a U-Boot build LK can start' % what)
    if UBOOT_MARKER not in data:
        fail("%s does not carry %s: it is not TECHO5's athena U-Boot (tools/linux/athena/uboot/build.sh)"
             % (what, UBOOT_MARKER.decode()))


def pack_uboot(shipped_path, uboot_path, work):
    """U-Boot as the kernel of the release's boot image (u-boot-amazon-echo's pack-uboot.py, a copy in
    tools/linux/athena/uboot): its header, device tree (tuning slot empty) and ramdisk kept."""
    out = os.path.join(work, 'athena-uboot-packed.img')
    r = subprocess.run([sys.executable, '-I', PACKER, '--boot', shipped_path, '--uboot', uboot_path, '--out', out,
                        '--marker', UBOOT_MARKER.decode()], stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    if r.returncode != 0 or not os.path.exists(out):
        fail('packing U-Boot into the boot image failed: %s' % r.stdout.decode('utf-8', 'replace').strip())
    data = read_file(out)
    os.remove(out)
    return data


def store_probe(adb, m):
    """{key: value} of what the boot layer needs from the store mounted at m (read only)."""
    lines = ['echo store=$([ -e {m}/.techo5-store ] && echo yes)',
             "echo board=$(sed -n 's/^board=//p' {m}/.techo5-store 2>/dev/null | tail -1)",
             'echo active=$(cat {m}/active 2>/dev/null)',
             'echo bootctl=$([ -f {m}/usr/local/sbin/bootctl ] && echo yes)']
    for i, (f, word) in enumerate(STORE_NEEDS):
        lines.append("echo need%d=$(sed -n '/%s/{s/.*/yes/p;q}' {m}/%s 2>/dev/null)" % (i, word, f))
    for s in 'ab':
        r = '{m}/slots/' + s
        lines += ['echo %s.dir=$([ -d %s ] && echo yes)' % (s, r),
                  'echo %s.state=$(cat %s.state 2>/dev/null)' % (s, r),
                  "echo %s.aware=$(sed -n '/%s/{s/.*/yes/p;q}' %s/%s 2>/dev/null)"
                  % (s, SLOT_NEEDS[1], r, SLOT_NEEDS[0]),
                  'echo %s.kernel=$([ -f %s/%s ] && echo yes)' % (s, r, SLOT_KERNEL),
                  'echo %s.args=$([ -f %s/%s ] && echo yes)' % (s, r, HDR_ARGS),
                  'echo %s.bootimg=$([ -f %s/boot/boot.img ] && echo yes)' % (s, r),
                  'echo %s.label=$([ -s %s/boot/label ] && echo yes)' % (s, r),
                  'echo %s.release=$(head -1 %s/etc/techo5-release 2>/dev/null)' % (s, r)]
    out = adb.sh('; '.join(lines).replace('{m}', m))
    return dict(line.split('=', 1) for line in out.split('\n') if '=' in line)


def mount_store(adb, rw=False):
    """Where the store (system, p21) can be read: (mount point, whether this installer mounted it). For
    the checks, read-only: where TWRP has it mounted, else at STORE_MNT, read-only. Once the install is
    confirmed, read-write at STORE_MNT, any mount TWRP made unmounted first."""
    if not rw:
        mounted = mounts_of(adb, dev(SYSTEM))
        if mounted:
            return mounted[0], False
    unmount(adb, SYSTEM)
    out = adb.sh('mkdir -p {m} && mount -t ext4 -o {o},noatime {d} {m} && echo MOUNTED'
                 .format(m=STORE_MNT, o='rw' if rw else 'ro', d=dev(SYSTEM)))
    if 'MOUNTED' not in out:
        fail('the store (%s) could not be mounted in TWRP%s: %s' % (dev(SYSTEM), ' read-write' if rw else '', out))
    return STORE_MNT, True


def unmount_store(adb, check=False):
    """The store unmounted; checked after it was written to, as grow_store does: TWRP's kernel may have
    flagged it while it was mounted (#192), which e2fsck clears."""
    adb.sh('sync; umount %s' % STORE_MNT)
    if not check:
        return
    out = adb.sh('command -v e2fsck >/dev/null || { echo no-tools; exit; }; e2fsck -fy %s >/dev/null 2>&1; '
                 '[ $? -le 1 ] || { echo e2fsck-failed; exit; }; e2fsck -fn %s >/dev/null 2>&1 && echo CLEAN'
                 % (dev(SYSTEM), dev(SYSTEM)))
    if 'CLEAN' in out:
        note('store unmounted and checked clean')
    else:
        note('the store was not checked here (%s)' % (out.strip() or 'no answer'))


def store_partuuid(adb, work):
    """The store partition's GPT unique GUID, lower case, from the eMMC's GPT (what slotctl reads)."""
    tmp = os.path.join(work, 'athena-gpt.bin')
    adb.exec_out_to_file('dd if=/dev/block/%s bs=512 count=34 2>/dev/null' % MMC, tmp)
    gpt = read_file(tmp)
    os.remove(tmp)
    if gpt[512:520] != b'EFI PART':
        fail("the eMMC's GPT could not be read for the store's partition GUID")
    lba, _, esize = struct.unpack_from('<QII', gpt, 512 + 72)
    at = lba * 512 + (SYSTEM - 1) * esize
    e = gpt[at + 16:at + 32]
    if len(e) != 16 or not any(e):
        fail("the store's entry in the eMMC's GPT could not be read")
    h = e.hex()
    le = lambda s: ''.join(reversed([s[i:i + 2] for i in range(0, len(s), 2)]))  # noqa: E731
    return '%s-%s-%s-%s-%s' % (le(h[0:8]), le(h[8:12]), le(h[12:16]), h[16:20], h[20:32])


def with_header_args(image, words):
    """A boot image with words added to its header command line (slotctl's boot_image_with_args); the id
    covers only the parts, so it stays right."""
    cmd = image[64:576].split(b'\0')[0].decode('ascii', 'replace')
    new = (cmd + ' ' if cmd else '') + words
    if len(new) >= 512:
        fail('the header command line would be too long with "%s"' % words)
    out = bytearray(image)
    out[64:576] = new.encode().ljust(512, b'\0')
    return bytes(out)


def slot_label(release):
    """slotctl's label: the build date of etc/techo5-release's line, as '28 Oct 2026'."""
    m = re.search(r' built (\d{4})-(\d{2})-(\d{2})', release or '')
    if not m or not 1 <= int(m.group(2)) <= 12:
        return None
    month = 'Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec'.split()[int(m.group(2)) - 1]
    return '%d %s %s' % (int(m.group(3)), month, m.group(1))


def slot_boot_files(adb, work, probe, slots, kernel_now):
    """slots/<x>/boot/ for each slot, as slotctl puts them where there is a record: boot.img from the
    rootfs's own kernel (a hard link, as slotctl makes it), else the kernel the unit runs today
    (kernel_now, boot's image), and a label. A slot that has them keeps them. The store is mounted
    read-write at STORE_MNT. Returns {slot: what its boot.img is}."""
    done = {}
    now_remote = None
    uuid = None
    for s in slots:
        r = '%s/slots/%s' % (STORE_MNT, s)
        if probe.get(s + '.bootimg') == 'yes':
            done[s] = 'its own boot/boot.img, kept'
        else:
            adb.sh('mkdir -p %s/boot' % r)
            if probe.get(s + '.kernel') == 'yes' and probe.get(s + '.args') == 'yes':
                if uuid is None:
                    uuid = store_partuuid(adb, work)
                local = os.path.join(work, 'athena-slot-kernel.img')
                adb.exec_out_to_file('cat %s/%s' % (r, SLOT_KERNEL), local)
                words = ' '.join(adb.sh('cat %s/%s' % (r, HDR_ARGS)).replace('@STORE_PARTUUID@', uuid).split())
                img = with_header_args(read_file(local), words)
                with open(local, 'wb') as f:
                    f.write(img)
                want = hashlib.sha256(img).hexdigest()
                adb.push(local, r + '/boot/boot.img.tmp')
                os.remove(local)
                adb.sh('mv -f %s/boot/boot.img.tmp %s/boot/boot.img' % (r, r))
                done[s] = 'the rootfs\'s own kernel, its header with "%s"' % words
            elif probe.get(s + '.kernel') == 'yes':
                want = first_word(adb.sh('sha256sum %s/%s' % (r, SLOT_KERNEL)))
                adb.sh('ln -f {r}/{k} {r}/boot/boot.img 2>/dev/null || cp {r}/{k} {r}/boot/boot.img'
                       .format(r=r, k=SLOT_KERNEL))
                done[s] = "the rootfs's own kernel"
            else:
                want = hashlib.sha256(kernel_now).hexdigest()
                if now_remote is None:
                    local = os.path.join(work, 'athena-kernel-now.img')
                    with open(local, 'wb') as f:
                        f.write(kernel_now)
                    now_remote = '/tmp/techo5-kernel-now.img'
                    adb.push(local, now_remote)
                    os.remove(local)
                    if first_word(adb.sh('sha256sum ' + now_remote)) != want:
                        fail('the kernel changed on its way to the unit; the boot partition is not written')
                adb.sh('cp %s %s/boot/boot.img.tmp && mv -f %s/boot/boot.img.tmp %s/boot/boot.img'
                       % (now_remote, r, r, r))
                done[s] = 'the kernel the unit runs today (no kernel in this rootfs)'
            adb.sh('sync')
            if first_word(adb.sh('sha256sum %s/boot/boot.img' % r)) != want:
                fail("slot %s's boot/boot.img did not check out; the boot partition is not written" % s)
        label = slot_label(probe.get(s + '.release'))
        if probe.get(s + '.label') != 'yes' and label:
            put_file(adb, work, label + '\n', r + '/boot/label', '644')
    if now_remote:
        adb.sh('rm -f ' + now_remote)
    adb.sh('sync')
    return done


def boot_layer_install(a, adb, parts, backup, current_boot):
    """--boot-layer: in order, the backup of boot and misc, the A/B record, the slots' boot files, then
    U-Boot in boot. Nothing on the unit changes before the install is confirmed."""
    # ------------------------------------------------------------------------------------ checks
    if is_techo5_uboot(current_boot):
        fail("boot (p%d) already holds TECHO5's U-Boot: the unit is on the boot layer. To go back, run this\n"
             '   with --boot-layer-off.' % BOOT)
    if not is_techo5_boot(current_boot):
        fail("boot (p%d) holds Amazon's kernel: the boot layer moves a unit that runs TECHO5's mainline kernel.\n"
             '   Install TECHO5 first (this installer without --boot-layer), let slot a commit, then run this.'
             % BOOT)
    kernel_now = boot_image_bytes(current_boot, 'the kernel in boot')
    table = read_slot(kernel_now)
    if table is None:
        fail('the kernel in boot carries no amp tuning in its slot; install TECHO5 again first')
    known = KNOWN_AMP_TABLES.get(hashlib.sha256(table).hexdigest())
    note("boot holds TECHO5's kernel; its amp tuning: %s, %d bytes" % (known[1] if known else 'not one this installer '
         'knows, kept as the unit has it', len(table)))
    mnt, ours = mount_store(adb)
    try:
        probe = store_probe(adb, mnt)
    finally:
        if ours:
            unmount_store(adb)
    if probe.get('store') != 'yes':
        fail('system (p%d) holds no TECHO5 store' % SYSTEM)
    if probe.get('board') not in ('', 'athena'):
        fail("the store is for board '%s', not athena" % probe.get('board'))
    if not (probe.get('bootctl') == 'yes' and probe.get('need0') == 'yes' and probe.get('need1') == 'yes'):
        fail("the store's /init does not know the boot layer yet (it would not boot the slot U-Boot picks, nor\n"
             '   feed its watchdog). Install a release that does with this installer first (the store is\n'
             '   written again), let it commit, then run this.')
    cur = probe.get('active')
    if cur not in ('a', 'b') or probe.get(cur + '.dir') != 'yes':
        fail("the store names no active slot ('%s')" % cur)
    if probe.get(cur + '.state') != 'good':
        fail("slot %s, the one the unit runs, is '%s', not good: let it commit (five healthy minutes) first"
             % (cur, probe.get(cur + '.state') or 'none'))
    if probe.get(cur + '.aware') != 'yes':
        fail('slot %s holds a release that does not know the boot layer; update it first, then run this' % cur)
    states = {}
    slots = []
    for s in 'ab':
        if probe.get(s + '.dir') != 'yes':
            continue
        st = probe.get(s + '.state') or 'none'
        if probe.get(s + '.aware') != 'yes':
            note("slot %s (%s, %s) does not know the boot layer: the record marks it bad, so U-Boot never starts\n"
                 '   it; an update puts a release there that does' % (s, probe.get(s + '.release') or '-', st))
            st = 'bad'
        states[s] = st
        slots.append(s)
    rec = ab_record(cur, states)
    misc_ok(adb, parts)
    if not area_free(read_area(adb, a.work)):
        fail('misc bytes 2048-4095 hold data that is not an A/B record; the boot layer cannot keep its record there')
    for s in slots:
        what = ('boot/boot.img there, kept' if probe.get(s + '.bootimg') == 'yes' else
                "the rootfs's own kernel" if probe.get(s + '.kernel') == 'yes' else 'the kernel the unit runs today')
        note('slot %s: %s, %s; its kernel: %s' % (s, probe.get(s + '.release') or '-', states[s], what))
    note('the record: %s (slot %s runs now)' % (ab_words(rec), cur))

    # ------------------------------------------------------------------------------------ images
    step('the images')
    if a.uboot:
        uboot_src, boot_src, version = os.path.abspath(a.uboot), os.path.abspath(a.boot), 'your build'
        note('U-Boot: your own, %s; packed into %s' % (uboot_src, boot_src))
    else:
        rel = Release(REPO, a.release, a.work)
        version = rel.version
        uboot_src = rel.asset(uboot_name(rel.version))
        boot_src = rel.asset(boot_name(rel.version))
        note('%s and %s checked against the signed manifest'
             % (os.path.basename(uboot_src), os.path.basename(boot_src)))
    check_uboot_bin(read_file(uboot_src), os.path.basename(uboot_src))
    check_techo5_boot(read_file(boot_src), os.path.basename(boot_src))
    packed = pack_uboot(boot_src, uboot_src, a.work)
    if not is_techo5_uboot(packed):
        fail("the packed image is not recognised as TECHO5's U-Boot; nothing was written")
    filled = fill_slot(packed, table, 'the packed U-Boot image')
    if read_slot(filled) != table or BootImage(filled).stored_id() != BootImage(filled).computed_id():
        fail('the filled U-Boot image does not check out; nothing was written')
    if len(filled) > parts[BOOT][1]:
        fail('the U-Boot image (%d bytes) is larger than the boot partition' % len(filled))
    uboot_image = os.path.join(a.work, 'athena-uboot-filled.img')
    with open(uboot_image, 'wb') as f:
        f.write(filled)
    uboot_want = hashlib.sha256(filled).hexdigest()
    note("U-Boot packed in %s's shape, the unit's amp tuning in its slot: %d bytes, sha256 %s"
         % (os.path.basename(boot_src), len(filled), uboot_want))

    if a.dry_run:
        print('\nDry run: the unit and the images check out; nothing was written to the unit.')
        return
    folder = os.path.join(backup, 'boot-layer')
    lines = ["About to put the boot layer (%s) on %s (%s), from TWRP:" % (version, a.serial, BOARD_NAME),
             '  1. save boot and misc as they are now into %s;' % folder,
             '  2. write the A/B record into misc (%s, 32 bytes at byte 2048);' % ab_words(rec),
             "  3. put each slot's kernel at slots/<x>/boot/boot.img on the store;",
             "  4. write TECHO5's U-Boot to the boot partition (%s), in place of the kernel." % dev(BOOT),
             'The slots, userdata, recovery (TWRP) and the unlock are not touched otherwise. The way back:',
             'this installer with --boot-layer-off.']
    confirm(a.force, lines)

    # ------------------------------------------------------------------------------------ 1. backup
    step('backup of boot and misc')
    os.makedirs(folder, exist_ok=True)
    saved = []
    for n, name in ((BOOT, 'boot'), (MISC, 'misc')):
        path = read_partition(adb, n, parts[n][1], os.path.join(folder, 'p%d-%s.img' % (n, name)))
        saved.append('%s  %s' % (sha256_file(path), os.path.basename(path)))
    with open(os.path.join(folder, 'SHA256SUMS'), 'w') as f:
        f.write('\n'.join(saved) + '\n')
    if read_file(os.path.join(folder, 'p%d-boot.img' % BOOT)) != current_boot:
        fail('boot changed since it was read; nothing was written')
    note('boot and misc saved, checked by sha256: %s' % folder)

    # ------------------------------------------------------------------------------------ 2. record
    step('the A/B record')
    write_record(adb, parts, a.work, rec)
    note('misc: the record written and read back (%s)' % ab_words(rec))

    # ------------------------------------------------------------------------------------ 3. slots
    step("the slots' kernels")
    mount_store(adb, rw=True)
    try:
        done = slot_boot_files(adb, a.work, probe, slots, kernel_now)
    finally:
        unmount_store(adb, check=True)
    for s in slots:
        note('slot %s: boot/boot.img: %s' % (s, done[s]))

    # ------------------------------------------------------------------------------------ 4. boot
    step('write the boot partition')
    again = os.path.join(a.work, 'athena-boot-now.img')
    if read_file(read_partition(adb, BOOT, parts[BOOT][1], again)) != current_boot:
        fail('boot changed since it was saved; not writing it')
    os.remove(again)
    tries = write_partition(adb, parts, BOOT, uboot_image, uboot_want)
    note("%s: TECHO5's U-Boot written and read back from the flash (sha256 matches%s)"
         % (dev(BOOT), '' if tries == 1 else ', second try'))

    step('first boot')
    adb.reboot()
    note('restarting: U-Boot shows its menu for 5 seconds (Volume Up or Down moves the bar, both together '
         'start the slot), then starts slot %s' % cur)
    if not a.no_watch:
        console = Console(a.serial, CONSOLE_TECHO5)
        deadline = time.time() + 300
        seen = ''
        while time.time() < deadline:
            seen = console.run('echo ab=$(sed -n "s/.*ab\\.slot=\\([ab]\\).*/\\1/p" /proc/cmdline)- '
                               'daemon=$(pidof techo5)-', 4) or ''
            if re.search(r'ab=[ab]- daemon=\d', seen):
                break
            time.sleep(5)
        if re.search(r'ab=[ab]- daemon=\d', seen):
            note('the boot layer started slot %s, and TECHO5 runs' % re.search(r'ab=([ab])-', seen).group(1))
        elif console.blocked:
            # Said by name when the console was there all along but could not be opened (#729): the
            # usual reason this watch sees nothing, and one the person can fix.
            note('the USB serial console did not show a slot started by the boot layer within 5 minutes:\n   %s\n'
                 "   The Show's screen says what it is doing." % console.waiting_hint())
        else:
            note('the USB serial console did not show a slot started by the boot layer within 5 minutes. That may\n'
                 "   only be this computer not seeing the console: the Show's screen says what it is doing.")
    print('\nDone: %s starts from the boot layer. The way back:\n'
          '    python3 tools/install-athena.py --boot-layer-off\n'
          '(from TWRP: hold Volume Up while the unit powers on). It writes %s back to boot and clears the\n'
          'record; docs/install-athena.md, "The boot layer", has the way by hand.'
          % (a.serial, os.path.join(folder, 'p%d-boot.img' % BOOT)))


def boot_layer_off(a, adb, parts, backup, current_boot):
    """--boot-layer-off: the kernel the unit ran before --boot-layer back in boot, and the record cleared."""
    folder = os.path.join(backup, 'boot-layer')
    saved = os.path.join(folder, 'p%d-boot.img' % BOOT)
    if not is_techo5_uboot(current_boot):
        fail("boot (p%d) does not hold TECHO5's U-Boot: the unit is not on the boot layer, so there is nothing to "
             'undo' % BOOT)
    if not os.path.exists(saved):
        fail('there is no %s, the boot partition saved by --boot-layer. Install TECHO5 again with\n'
             '   --replace-uboot instead: it writes the release\'s kernel over U-Boot (and the store afresh).' % saved)
    old = read_file(saved)
    if is_techo5_uboot(old) or not is_techo5_boot(old) or read_slot(boot_image_bytes(old, saved)) is None:
        fail("%s is not TECHO5's kernel with its amp tuning; not writing it" % saved)
    note('%s: the kernel the unit ran before the boot layer' % saved)
    if a.dry_run:
        print('\nDry run: the unit and the backup check out; nothing was written to the unit.')
        return
    confirm(a.force, ['About to take the boot layer off %s (%s), from TWRP:' % (a.serial, BOARD_NAME),
                      '  1. write %s back to the boot partition (%s);' % (saved, dev(BOOT)),
                      '  2. clear the A/B record in misc.',
                      'The slots keep their files; the kernel in boot starts the active slot, as before.'])
    step('write the boot partition')
    tries = write_partition(adb, parts, BOOT, saved, sha256_file(saved))
    note('%s: the kernel written back and read back from the flash (sha256 matches%s)'
         % (dev(BOOT), '' if tries == 1 else ', second try'))
    step('the A/B record')
    note('misc: the record cleared' if clear_record(adb, parts, a.work) else 'misc: there was no record')
    adb.reboot()
    print('\nDone: %s starts its kernel from boot again, without the boot layer.' % a.serial)


# ------------------------------------------------------------------------------------------ settings

def unit_file(adb, path):
    out = adb.sh('[ -f %s ] && cat %s' % (quote(path), quote(path)))
    return out.strip() or None


def put_file(adb, local_dir, text, remote, mode, ready=None):
    """A small file onto the unit through adb push (no shell quoting of its contents), mode set after.
    Written as bytes, so Windows does not turn its line ends into CRLF on the way: wpa_supplicant and
    the daemon read these exactly. Readable only by its owner here, as write_private makes it. ready is
    Adb.push's: what must be true again before a retry, after TWRP resets USB."""
    tmp = os.path.join(local_dir, 'athena-setting.tmp')
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC | getattr(os, 'O_BINARY', 0), 0o600)
    with os.fdopen(fd, 'wb') as f:
        f.write(text.encode('utf-8'))
    try:
        adb.push(tmp, remote, ready=ready)
    finally:
        os.remove(tmp)
    adb.sh('chmod %s %s' % (mode, quote(remote)))


def wifi_with_priority(block, prio):
    """A network block with priority=prio before its closing brace, or any earlier priority line
    removed when prio is zero (matching echod's lib/wifi withPriority)."""
    out = []
    for line in block:
        key, eq, _ = line.strip().partition('=')
        if eq and key.strip() == 'priority':
            continue
        if line.strip() == '}' and prio > 0:
            out.append('\tpriority=%d' % prio)
        out.append(line)
    return out


def merge_wifi(existing, ssid_hex, psk_hex):
    """The unit's wpa_supplicant configuration (existing, or None) with the --wifi network put first:
    its other saved networks kept in order after it, and any earlier stanza of the same name replaced.
    When more than one network is saved, each gets a descending priority (highest first) so the
    installer's network wins on boot, matching echod's lib/wifi; a single network keeps no priority
    line. With no configuration yet, the one the unit writes, with this network in it."""
    text = (existing or '').replace('\r\n', '\n')
    if not text.strip():
        return WIFI_CONF % (ssid_hex, psk_hex)
    # A line at a time, as echod's wifi package reads it (lib/wifi blocks): a trimmed "network={" opens
    # a block and a trimmed "}" closes it, so indenting either changes nothing. Lines outside blocks,
    # comments included, are kept as they are.
    outside, others, block = [], [], None
    for line in text.split('\n'):
        if block is None:
            if line.strip() == 'network={':
                block = [line]
            else:
                outside.append(line)
            continue
        block.append(line)
        if line.strip() == '}':
            if wifi_ssid_hex(block) != ssid_hex.lower():
                others.append(block)
            block = None
    while outside and not outside[-1].strip():
        outside.pop()
    new_block = ['network={', '\tssid=%s' % ssid_hex, '\tscan_ssid=1', '\tpsk=%s' % psk_hex, '}']
    all_blocks = [new_block] + others
    lines = list(outside)
    for i, b in enumerate(all_blocks):
        prio = len(all_blocks) - i if len(all_blocks) > 1 else 0
        lines.extend(wifi_with_priority(b, prio))
    if block is not None:  # never closed: kept as it was
        lines.extend(block)
    return '\n'.join(lines) + '\n'


def wifi_ssid_hex(block):
    """A network block's name as lowercase hex, or None: hex as written, "text" (what lies between the
    first quote and the last, as the supplicant reads it), or P"text" with its printf escapes."""
    for line in block:
        key, eq, v = line.strip().partition('=')
        if not eq or key != 'ssid':
            continue
        if v.startswith('P"') and v.endswith('"') and len(v) >= 3:
            out, s, i = bytearray(), v[2:-1], 0
            while i < len(s):
                if s[i] == '\\' and i + 1 < len(s):
                    c = s[i + 1]
                    if c == 'x' and re.fullmatch(r'[0-9a-fA-F]{2}', s[i + 2:i + 4]):
                        out.append(int(s[i + 2:i + 4], 16))
                        i += 4
                        continue
                    out += {'n': b'\n', 'r': b'\r', 't': b'\t', 'e': b'\x1b'}.get(c, c.encode('utf-8'))
                    i += 2
                    continue
                out += s[i].encode('utf-8')
                i += 1
            return out.hex()
        if v.startswith('"'):
            end = v.rfind('"')
            return v[1:end].encode('utf-8').hex() if end > 0 else None
        if re.fullmatch(r'(?:[0-9a-fA-F]{2})+', v):
            return v.lower()
        return None
    return None


def read_file(path):
    with open(path, 'rb') as f:
        return f.read()


# ------------------------------------------------------------------------------------------ vendor wake engine

VENDOR_WAKE_TIMEOUT = 20 * 60   # 20 minutes, matching rangefeed.DefaultJobTimeout
VENDOR_WAKE_TOKEN_BYTES = 32    # 32 random bytes -> 64 hex chars in the URL path
VENDOR_WAKE_CHUNK = 64 * 1024
VENDOR_WAKE_SSH_WAIT = 30
VENDOR_WAKE_MAX_CONNS = 8
VENDOR_WAKE_HEADER_TIMEOUT = 5
VENDOR_WAKE_TRANSFER_TIMEOUT = 30
VENDOR_WAKE_TUNNEL_PORT_MIN = 40000
VENDOR_WAKE_TUNNEL_PORT_MAX = 59999
VENDOR_WAKE_HELPERS_CHECK = (
    'test -x /usr/local/lib/techo5/vendorwake-exec -a -x /usr/local/lib/techo5/pryon_stream'
)
VENDOR_WAKE_NO_HELPERS_MARKER = 'vendor-wake-helpers-missing'
VENDOR_WAKE_NO_HELPERS_RC = 78

_SSH_HOST_KEY_RE = re.compile(
    r'^(ssh-(?:ed25519|rsa|dss)|ecdsa-sha2-nistp(?:256|384|521))\s+([A-Za-z0-9+/=]+)(?:\s.*)?$'
)


def is_lan_ipv4(ip):
    """True for a dotted-quad RFC 1918 private-LAN or IPv4 link-local address."""
    try:
        raw = socket.inet_pton(socket.AF_INET, ip)
    except OSError:
        return False
    a, b = raw[0], raw[1]
    return (a == 10 or
            (a == 172 and 16 <= b <= 31) or
            (a == 192 and b == 168) or
            (a == 169 and b == 254))


def lan_ip_for(device_host):
    """The local IPv4 address this computer uses to reach device_host."""
    infos = socket.getaddrinfo(device_host, 22, socket.AF_INET, socket.SOCK_DGRAM)
    target = infos[0][4][0]
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:
        sock.connect((target, 22))
        return sock.getsockname()[0]
    finally:
        sock.close()


def parse_byte_range(header, total):
    """Parse a single HTTP Range header into inclusive (start, end) within [0, total), or None."""
    if not header or total <= 0:
        return None
    header = header.strip()
    if not header.startswith('bytes='):
        return None
    spec = header[len('bytes='):].strip()
    if not spec or ',' in spec or '-' not in spec:
        return None
    a, b = spec.split('-', 1)
    a, b = a.strip(), b.strip()
    if a == '':
        if not b.isdigit():
            return None
        suffix = int(b)
        if suffix <= 0:
            return None
        return (max(0, total - suffix), total - 1)
    if not a.isdigit():
        return None
    start = int(a)
    if start >= total:
        return None
    if b == '':
        return (start, total - 1)
    if not b.isdigit():
        return None
    end = min(int(b), total - 1)
    if end < start:
        return None
    return (start, end)


class _RangeHTTPServer(http.server.ThreadingHTTPServer):
    allow_reuse_address = True
    daemon_threads = True

    def __init__(self, server_address, RequestHandlerClass, max_connections=VENDOR_WAKE_MAX_CONNS):
        self._conn_sem = threading.BoundedSemaphore(max(1, int(max_connections)))
        super().__init__(server_address, RequestHandlerClass)

    def process_request(self, request, client_address):
        if not self._conn_sem.acquire(blocking=False):
            self.shutdown_request(request)
            return
        try:
            super().process_request(request, client_address)
        except BaseException:
            self._conn_sem.release()
            raise

    def process_request_thread(self, request, client_address):
        try:
            super().process_request_thread(request, client_address)
        finally:
            self._conn_sem.release()


class SingleFileRangeServer:
    """Serves a single local file over HTTP Range requests at /<token>/<filename> for one job.

    Bound exclusively to 127.0.0.1 (never a LAN interface or 0.0.0.0) and reached by the device
    over an SSH reverse tunnel, gated by a fresh 32-byte random token checked in constant time
    (403 on mismatch), supporting HEAD (size probe) and GET Range (206), with bounded concurrent
    connections, and stopped automatically after max_seconds or when stop() is called.
    """

    def __init__(self, path, bind_host='127.0.0.1', max_seconds=VENDOR_WAKE_TIMEOUT,
                 max_bytes=None, max_connections=VENDOR_WAKE_MAX_CONNS):
        if bind_host != '127.0.0.1':
            raise ValueError('SingleFileRangeServer only binds 127.0.0.1 (got %r)' % (bind_host,))
        self.path = os.path.abspath(path)
        self.filename = os.path.basename(self.path)
        self.size = os.path.getsize(self.path)
        self.bind_host = bind_host
        self.token = secrets.token_hex(VENDOR_WAKE_TOKEN_BYTES)
        self.expected_path = '/%s/%s' % (self.token, self.filename)
        self.max_seconds = max_seconds
        self.max_bytes = max_bytes if max_bytes is not None else max(self.size * 5, 1 << 20)
        self.max_connections = max(1, int(max_connections))
        self.deadline = None
        self.port = None
        self.url = None
        self.stopped = False
        self._served_bytes = 0
        self._lock = threading.Lock()
        self._stopping = False
        self._httpd = None
        self._thread = None
        self._timer = None

    def _make_handler(self):
        srv = self

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = 'HTTP/1.1'

            def log_message(self, fmt, *args):
                return

            def setup(self):
                super().setup()
                self.request.settimeout(VENDOR_WAKE_HEADER_TIMEOUT)

            def _send_empty(self, code, body=b'', extra_headers=None, close=True):
                self.send_response(code)
                self.send_header('Content-Type', 'text/plain; charset=utf-8')
                self.send_header('Content-Length', str(len(body)))
                self.send_header('Cache-Control', 'no-store')
                if extra_headers:
                    for k, v in extra_headers.items():
                        self.send_header(k, v)
                if close or srv._stopping:
                    self.send_header('Connection', 'close')
                    self.close_connection = True
                self.end_headers()
                if body and self.command != 'HEAD':
                    try:
                        self.wfile.write(body)
                    except OSError:
                        pass

            def _authorized(self):
                # Bytes, not str: compare_digest raises TypeError on a str holding anything but ASCII,
                # and a request path may hold anything (http.server decodes it as Latin-1).
                if not hmac.compare_digest(self.path.encode('utf-8', 'surrogateescape'),
                                           srv.expected_path.encode('utf-8', 'surrogateescape')):
                    self._send_empty(403, b'Forbidden\n', close=True)
                    return False
                if srv._stopping or time.monotonic() > srv.deadline:
                    self._send_empty(410, b'Expired\n', close=True)
                    return False
                return True

            def do_HEAD(self):
                if not self._authorized():
                    return
                self.send_response(200)
                self.send_header('Content-Type', 'application/octet-stream')
                self.send_header('Accept-Ranges', 'bytes')
                self.send_header('Content-Length', str(srv.size))
                self.send_header('Cache-Control', 'no-store')
                if srv._stopping:
                    self.send_header('Connection', 'close')
                    self.close_connection = True
                self.end_headers()

            def do_GET(self):
                if not self._authorized():
                    return
                rng = parse_byte_range(self.headers.get('Range'), srv.size)
                if rng is None:
                    self._send_empty(416, b'Range Not Satisfiable\n',
                                     {'Content-Range': 'bytes */%d' % srv.size}, close=False)
                    return
                start, end = rng
                length = end - start + 1
                over_limit = False
                with srv._lock:
                    if srv._served_bytes + length > srv.max_bytes:
                        over_limit = True
                    else:
                        srv._served_bytes += length
                if over_limit:
                    self._send_empty(403, b'Transfer limit exceeded\n', close=True)
                    return
                try:
                    self.request.settimeout(VENDOR_WAKE_TRANSFER_TIMEOUT)
                except OSError:
                    pass
                try:
                    self.send_response(206)
                    self.send_header('Content-Type', 'application/octet-stream')
                    self.send_header('Accept-Ranges', 'bytes')
                    self.send_header('Content-Range', 'bytes %d-%d/%d' % (start, end, srv.size))
                    self.send_header('Content-Length', str(length))
                    self.send_header('Cache-Control', 'no-store')
                    if srv._stopping:
                        self.send_header('Connection', 'close')
                        self.close_connection = True
                    self.end_headers()
                    with open(srv.path, 'rb') as f:
                        f.seek(start)
                        left = length
                        while left > 0 and not srv._stopping and time.monotonic() <= srv.deadline:
                            chunk = f.read(min(VENDOR_WAKE_CHUNK, left))
                            if not chunk:
                                break
                            self.wfile.write(chunk)
                            left -= len(chunk)
                        if left > 0:
                            self.close_connection = True
                except OSError:
                    self.close_connection = True
                finally:
                    try:
                        self.request.settimeout(VENDOR_WAKE_HEADER_TIMEOUT)
                    except OSError:
                        pass

            def _method_not_allowed(self):
                if not self._authorized():
                    return
                self._send_empty(405, b'Method Not Allowed\n', {'Allow': 'GET, HEAD'}, close=True)

            do_POST = _method_not_allowed
            do_PUT = _method_not_allowed
            do_DELETE = _method_not_allowed
            do_PATCH = _method_not_allowed
            do_OPTIONS = _method_not_allowed

        return Handler

    def start(self):
        httpd = _RangeHTTPServer((self.bind_host, 0), self._make_handler(),
                                 max_connections=self.max_connections)
        self._httpd = httpd
        self.port = httpd.server_address[1]
        self.url = 'http://%s:%d%s' % (self.bind_host, self.port, self.expected_path)
        self.deadline = time.monotonic() + self.max_seconds
        self._thread = threading.Thread(target=httpd.serve_forever, kwargs={'poll_interval': 0.1}, daemon=True)
        self._thread.start()
        self._timer = threading.Timer(self.max_seconds, self.stop)
        self._timer.daemon = True
        self._timer.start()
        return self.url

    def stop(self):
        with self._lock:
            self._stopping = True
            timer, self._timer = self._timer, None
            httpd, self._httpd = self._httpd, None
            thread, self._thread = self._thread, None
        if timer is not None:
            timer.cancel()
        if httpd is not None:
            try:
                httpd.shutdown()
            except OSError:
                pass
            try:
                httpd.server_close()
            except OSError:
                pass
        if thread is not None and thread is not threading.current_thread():
            thread.join(timeout=5)
        self.stopped = True

    def __enter__(self):
        self.start()
        return self

    def __exit__(self, exc_type, exc, tb):
        self.stop()
        return False


def default_ssh_identity(ssh_key_path, explicit_identity):
    """Return the SSH private key path to pass to -i, or None to use default keys / ssh-agent."""
    if explicit_identity:
        return os.path.expanduser(explicit_identity)
    if ssh_key_path:
        expanded = os.path.expanduser(ssh_key_path)
        if expanded.endswith('.pub'):
            candidate = expanded[:-4]
            if os.path.isfile(candidate):
                return candidate
    return None


def unit_lan_ip(console, wait=45):
    """Wait briefly over the USB serial console for the booted unit's LAN IPv4 address."""
    deadline = time.time() + wait
    cmd = "ip -4 -o addr show scope global 2>/dev/null | awk '{print $4}' | cut -d/ -f1"
    while time.time() < deadline:
        out = console.run(cmd, 4) or ''
        for line in out.splitlines():
            ip = line.strip()
            if is_lan_ipv4(ip):
                return ip
        time.sleep(3)
    return None


def parse_ssh_host_keys(output):
    """Extract deduplicated '<keytype> <base64>' SSH host public keys from command output."""
    keys = []
    seen = set()
    for raw in (output or '').splitlines():
        line = raw.strip()
        m = _SSH_HOST_KEY_RE.match(line)
        if not m:
            continue
        entry = '%s %s' % (m.group(1), m.group(2))
        if entry not in seen:
            seen.add(entry)
            keys.append(entry)
    return keys


def unit_ssh_host_keys(console, wait=15):
    """Read (or initialize if missing) the unit's SSH host public keys over the USB serial console."""
    deadline = time.time() + wait
    # A key is made only when there is none in either place: `ls a b` fails when only one of the two
    # globs matches, which made a second host key on a unit that already had one.
    cmd = (
        'have=; '
        'for f in /etc/dropbear/dropbear_*_host_key /data/techo5-linux/dropbear/dropbear_*_host_key; do '
        '[ -e "$f" ] && have=1; '
        'done; '
        'if [ -z "$have" ]; then '
        'if [ -d /etc/dropbear ] && [ -w /etc/dropbear ]; then '
        'dropbearkey -t ed25519 -f /etc/dropbear/dropbear_ed25519_host_key >/dev/null 2>&1; '
        'else '
        'mkdir -p /data/techo5-linux/dropbear && chmod 700 /data/techo5-linux/dropbear && '
        'dropbearkey -t ed25519 -f /data/techo5-linux/dropbear/dropbear_ed25519_host_key >/dev/null 2>&1; '
        'fi; '
        'fi; '
        'for f in /etc/dropbear/dropbear_*_host_key /data/techo5-linux/dropbear/dropbear_*_host_key; do '
        '[ -f "$f" ] && dropbearkey -y -f "$f" 2>/dev/null; '
        'done; '
        'cat /etc/ssh/ssh_host_*_key.pub 2>/dev/null'
    )
    while True:
        out = console.run(cmd, 6) or ''
        keys = parse_ssh_host_keys(out)
        if keys or time.time() >= deadline:
            return keys
        time.sleep(2)


def _pick_tunnel_port():
    """Choose a random unprivileged loopback port on the device for the SSH reverse forward."""
    span = VENDOR_WAKE_TUNNEL_PORT_MAX - VENDOR_WAKE_TUNNEL_PORT_MIN + 1
    return VENDOR_WAKE_TUNNEL_PORT_MIN + secrets.randbelow(span)


def _write_known_hosts(host, host_keys):
    """Write a temporary 0600 known_hosts file pinning host to host_keys and return its path."""
    fd, path = tempfile.mkstemp(prefix='t5-known-hosts-')
    try:
        if os.name != 'nt':
            os.chmod(path, 0o600)
        # ssh connects on port 22 here, and OpenSSH stores and matches a port-22 host bare, IPv6 too:
        # brackets are only for [host]:port on another port, so a bracketed IPv6 address never matched.
        host_entry = host
        with os.fdopen(fd, 'w', encoding='utf-8') as f:
            for key in host_keys:
                f.write('%s %s\n' % (host_entry, key))
    except Exception:
        try:
            os.unlink(path)
        except OSError:
            pass
        raise
    return path


def wait_tcp_port(host, port, timeout=VENDOR_WAKE_SSH_WAIT):
    """Return True once host:port accepts a TCP connection, or False on timeout."""
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            with socket.create_connection((host, port), timeout=3):
                return True
        except OSError:
            time.sleep(2)
    return False


def run_ssh_adopt(host, url, identity=None, timeout=VENDOR_WAKE_TIMEOUT, on_line=note,
                  local_port=None, remote_port=None, host_keys=None):
    """Run `techo5 tools vendor-wake adopt --via-ssh-tunnel --from-url -` over an SSH reverse tunnel.

    The URL (including its secret path token) is written to stdin rather than argv so it never
    appears in process lists on the device or host. Pinned host_keys are required: SSH always runs
    with StrictHostKeyChecking=yes against a temporary 0600 known_hosts file and refuses the
    transfer if no valid host keys were provided.
    """
    valid_keys = parse_ssh_host_keys('\n'.join(host_keys)) if host_keys else []
    if not valid_keys:
        msg = (
            'refused: no pinned SSH host key for %s (will not accept an unverified host key). '
            'Run without --no-watch to read the key over USB serial, pass --ssh-host-key "<type> <base64>", '
            "or copy Amazon's wake engine from the setup page on an image that includes the wake-engine helpers." % host
        )
        if on_line is not None:
            on_line(msg)
        return 2, [msg]

    known_hosts_path = None
    try:
        known_hosts_path = _write_known_hosts(host, valid_keys)
        if any(ch in known_hosts_path for ch in ('"', '\n', '\r')):
            raise OSError('temporary known_hosts path contains unsupported characters')
        cmd = [
            'ssh', '-o', 'BatchMode=yes', '-o', 'ConnectTimeout=15',
            '-o', 'StrictHostKeyChecking=yes',
            '-o', 'UserKnownHostsFile="%s"' % known_hosts_path,
            '-o', 'GlobalKnownHostsFile=none',
        ]
        if local_port is not None and remote_port is not None:
            cmd += ['-o', 'ExitOnForwardFailure=yes',
                    '-R', '127.0.0.1:%d:127.0.0.1:%d' % (remote_port, local_port)]
        if identity:
            cmd += ['-i', identity]
        remote_cmd = (
            'if %s; then '
            'techo5 tools vendor-wake adopt --via-ssh-tunnel --from-url -; '
            'else echo %s; exit %d; fi'
            % (VENDOR_WAKE_HELPERS_CHECK, VENDOR_WAKE_NO_HELPERS_MARKER, VENDOR_WAKE_NO_HELPERS_RC)
        )
        cmd += ['root@%s' % host, remote_cmd]

        proc = subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, text=True, errors='replace')
        timed_out = [False]

        def _kill():
            timed_out[0] = True
            try:
                proc.kill()
            except OSError:
                pass

        timer = threading.Timer(timeout, _kill)
        timer.daemon = True
        timer.start()
        lines = []
        try:
            if proc.stdin is not None:
                try:
                    proc.stdin.write(url + '\n')
                    proc.stdin.flush()
                except OSError:
                    pass
                finally:
                    try:
                        proc.stdin.close()
                    except OSError:
                        pass
            for raw in proc.stdout:
                line = raw.rstrip('\r\n')
                if line:
                    lines.append(line)
                    if on_line is not None and line != VENDOR_WAKE_NO_HELPERS_MARKER:
                        on_line(line)
            proc.wait()
        finally:
            timer.cancel()
            if proc.stdout is not None:
                try:
                    proc.stdout.close()
                except OSError:
                    pass
        return (124 if timed_out[0] else proc.returncode), lines
    finally:
        if known_hosts_path is not None:
            try:
                os.unlink(known_hosts_path)
            except OSError:
                pass


_DEFAULT_SSH_ADOPT = run_ssh_adopt


def adopt_vendor_wake(sys_img, backup_not_fire_os, device_host, ssh_configured=True,
                      ssh_identity=None, ssh_host_keys=None, let_add=False,
                      timeout=VENDOR_WAKE_TIMEOUT, ssh_runner=None, server_cls=None,
                      remote_port_fn=None, wait_ssh=None, on_line=note):
    """Serve p21-system.img on 127.0.0.1 only and run vendor-wake adopt over an SSH reverse tunnel.

    Always stops the HTTP server when done. Never fails the overall install: missing backups,
    missing wake engines, or unreachable SSH are reported with a plain note and return False.
    """
    if backup_not_fire_os:
        on_line("skipped: the backup is not Fire OS; on an image with the wake-engine helpers, "
                "copy Amazon's wake engine later from the setup page if you have the original Fire OS backup")
        return False
    if not sys_img or not os.path.isfile(sys_img):
        on_line("skipped: Fire OS system backup not found (%s); the install still succeeded" % sys_img)
        return False
    if let_add and not device_host:
        on_line("skipped: with --let-home-assistant-add, SSH starts after Home Assistant adds the Show; "
                "on an image with the wake-engine helpers, copy Amazon's wake engine later from the setup page with %s"
                % sys_img)
        return False
    if not ssh_configured:
        on_line("skipped: SSH is not set up on the unit (pass --ssh-key to copy Amazon's wake engine "
                'during install, or on an image with the wake-engine helpers use the setup page later with %s)'
                % sys_img)
        return False
    if not device_host:
        on_line("skipped: the unit's LAN address was not found yet; on an image with the wake-engine helpers, "
                "copy Amazon's wake engine later from the setup page with %s" % sys_img)
        return False
    if ssh_runner is None:
        ssh_runner = run_ssh_adopt
    if ssh_runner is _DEFAULT_SSH_ADOPT:
        valid_host_keys = parse_ssh_host_keys('\n'.join(ssh_host_keys)) if ssh_host_keys else []
        if not valid_host_keys:
            on_line("skipped: no pinned SSH host key for %s (refusing unverified SSH). "
                    'Run without --no-watch so the installer reads the key over USB serial, '
                    'pass --ssh-host-key "<type> <base64>", or on an image with the wake-engine helpers '
                    "copy Amazon's wake engine later from the setup page with %s" % (device_host, sys_img))
            return False
        if not shutil.which('ssh'):
            on_line("skipped: 'ssh' was not found on this computer; on an image with the wake-engine helpers, "
                    "copy Amazon's wake engine later from the setup page with %s" % sys_img)
            return False
        ssh_wait = VENDOR_WAKE_SSH_WAIT if wait_ssh is None else wait_ssh
        if ssh_wait > 0 and not wait_tcp_port(device_host, 22, timeout=ssh_wait):
            on_line("skipped: SSH on %s did not respond within %d s; on an image with the wake-engine helpers, "
                    "copy Amazon's wake engine later from the setup page with %s" % (device_host, ssh_wait, sys_img))
            return False

    if server_cls is None:
        server_cls = SingleFileRangeServer
    if remote_port_fn is None:
        remote_port_fn = _pick_tunnel_port

    srv = server_cls(sys_img, '127.0.0.1', max_seconds=timeout)
    try:
        srv.start()
        remote_port = remote_port_fn()
        tunnel_url = 'http://127.0.0.1:%d%s' % (remote_port, srv.expected_path)
        on_line('serving %s to %s over SSH reverse tunnel (one adoption, max %d min)'
                % (os.path.basename(sys_img), device_host, max(1, int(timeout // 60))))
        rc, lines = ssh_runner(device_host, tunnel_url, identity=ssh_identity, timeout=timeout,
                               on_line=on_line, local_port=srv.port, remote_port=remote_port,
                               host_keys=ssh_host_keys)
    except OSError as e:
        on_line("could not copy Amazon's wake engine (%s); the install still succeeded" % e)
        return False
    finally:
        srv.stop()

    if rc == 0:
        on_line("Amazon's wake engine copied from %s" % os.path.basename(sys_img))
        return True

    if rc == VENDOR_WAKE_NO_HELPERS_RC and VENDOR_WAKE_NO_HELPERS_MARKER in lines:
        on_line("skipped: this TECHO5 image does not include the wake-engine helpers; "
                "update to a newer image to copy Amazon's wake engine")
        return False

    combined = '\n'.join(lines).lower()
    if 'no amazon wake engine' in combined or 'no pryon' in combined:
        on_line('no Amazon wake engine was found in %s; the install still succeeded' % sys_img)
    elif 'already running' in combined:
        on_line('another wake-engine adoption job was already running on the unit; the install still succeeded')
    else:
        on_line("could not copy Amazon's wake engine over SSH (exit %d); the install still succeeded. "
                'On an image with the wake-engine helpers, you can retry from the setup page with %s' % (rc, sys_img))
    return False


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument('--serial', help="the unit's adb serial (adb devices); found, or asked for, when missing")
    ap.add_argument('--kernel', choices=('mainline', 'amazon'), default='mainline',
                    help="mainline (default): TECHO5's 64-bit kernel on boot; amazon: keep Amazon's kernel, "
                    'write system only')
    ap.add_argument('--image', help='a store image you built (tools/linux/athena/mkstore.sh), .img or .img.gz')
    ap.add_argument('--boot', help='with --image: a TECHO5 mainline boot image you built (its amp slot empty)')
    ap.add_argument('--release', default='latest', help="without --image: a release tag, or latest, whose "
                    "signed manifest names %s and %s" % (image_name('<version>'), boot_name('<version>')))
    ap.add_argument('--stock-boot', help="Fire OS's boot image, when the backup's boot is already TECHO5's "
                    '(the amp tuning is read from it)')
    ap.add_argument('--force-panel', action='store_true',
                    help='install the mainline kernel on a screen it is not tested on, or one it does not know')
    ap.add_argument('--name', help='the name Home Assistant shows, e.g. Kitchen; a unit that has one keeps it')
    ap.add_argument('--key-file', help='where the Home Assistant key is kept (default backups/<serial>/home-assistant.key)')
    ap.add_argument('--ssh-key', help='an SSH public key the unit accepts from the start (SSH is switched on)')
    ap.add_argument('--ssh-host', help="the unit's LAN address for SSH after first boot "
                    '(found over the USB console when omitted)')
    ap.add_argument('--ssh-identity', help='SSH private key file for post-boot commands '
                    '(defaults to ssh-agent or the private key beside --ssh-key)')
    ap.add_argument('--ssh-host-key', action='append',
                    help="the unit's pinned SSH host public key ('<type> <base64>') for post-boot SSH "
                         '(read over the USB console when omitted; may be given more than once)')
    ap.add_argument('--no-vendor-wake', action='store_true',
                    help="skip copying Amazon's wake-word engine from the Fire OS backup after first boot")
    ap.add_argument('--wifi', help="a Wi-Fi network to join (its passphrase is asked for); otherwise Fire OS's "
                    'saved one, or the Show\'s screen')
    ap.add_argument('--wifi-passphrase-file', help='a file holding the --wifi passphrase, for running from a script')
    ap.add_argument('--for-someone-else', action='store_true',
                    help='a gift install: no Wi-Fi, name or key is asked for or written; the Show starts its own setup when next powered on')
    ap.add_argument('--let-home-assistant-add', action='store_true', help=LET_ADD_HELP)
    ap.add_argument('--dry-run', action='store_true', help='check the unit and the images; write nothing')
    ap.add_argument('--force', action='store_true', help='do not ask before writing')
    ap.add_argument('--replace-uboot', action='store_true',
                    help="write the kernel over TECHO5's U-Boot in boot (p20): back to the layout without U-Boot")
    ap.add_argument('--boot-layer', action='store_true',
                    help="opt-in: move a unit running TECHO5's mainline kernel to the boot layer (U-Boot in boot, "
                    'an A/B record in misc, each slot its own kernel); its store and slots are kept')
    ap.add_argument('--boot-layer-off', action='store_true',
                    help='the way back from --boot-layer: the kernel saved then back in boot, the record cleared')
    ap.add_argument('--uboot',
                    help='with --boot-layer and --boot: a U-Boot you built (tools/linux/athena/uboot/build.sh)')
    ap.add_argument('--amazon-logo', action='store_true',
                    help="keep Amazon's boot logo; by default the bootloader's logo becomes TECHO5's")
    ap.add_argument('--no-watch', action='store_true', help='restart the unit and stop; do not watch the first boot')
    ap.add_argument('--show-amp-tables', metavar='BOOT_IMG',
                    help="print the amp tunings in a Fire OS boot image and their sha256; needs no unit")
    ap.add_argument('--backups', default=default_dir('TECHO5_BACKUPS', 'backups'))
    ap.add_argument('--work', default=default_dir('TECHO5_WORK', 'build'))
    ap.add_argument('--adb', default='adb')
    a = ap.parse_args(argv)
    check_gift(a, **{'--name': a.name, '--wifi': a.wifi, '--wifi-passphrase-file': a.wifi_passphrase_file,
                     '--key-file': a.key_file, '--ssh-key': a.ssh_key,
                     '--ssh-host': a.ssh_host, '--ssh-identity': a.ssh_identity,
                     '--ssh-host-key': a.ssh_host_key})
    check_let_add(a, **{'--key-file': a.key_file, '--for-someone-else': a.for_someone_else})
    gift = a.for_someone_else
    let_add = a.let_home_assistant_add
    global MMC
    mainline = a.kernel == 'mainline'

    if a.show_amp_tables:
        show_amp_tables(a.show_amp_tables)
        return

    # ------------------------------------------------------------------------------------ 1. checks
    step('checks')
    need(a.adb, 'install the Android platform tools (adb)')
    for opt in ('image', 'boot', 'stock_boot', 'uboot'):
        path = getattr(a, opt)
        if path and not os.path.exists(path):
            fail('no file at %s' % path)
    if a.boot and not mainline:
        fail('--boot is for the mainline kernel; --kernel amazon leaves boot as it is')
    layer = a.boot_layer or a.boot_layer_off
    if gift and layer:
        fail('--for-someone-else is for a full install; --boot-layer and --boot-layer-off change only the boot layer')
    if a.boot_layer and a.boot_layer_off:
        fail('--boot-layer or --boot-layer-off, not both')
    if layer and (a.image or not mainline or a.stock_boot or a.replace_uboot):
        fail('--boot-layer and --boot-layer-off write boot and misc only: not with --image, --kernel amazon,\n'
             '   --stock-boot or --replace-uboot')
    if a.uboot and not a.boot_layer:
        fail('--uboot goes with --boot-layer')
    if a.boot_layer_off and a.boot:
        fail('--boot-layer-off writes back the kernel --boot-layer saved; it takes no --boot')
    if a.boot_layer and bool(a.uboot) != bool(a.boot):
        fail('give both --uboot and --boot (your builds: U-Boot is packed into that boot image), or neither '
             "(the release's)")
    if mainline and not layer and bool(a.image) != bool(a.boot):
        fail('give both --image and --boot (images you built), or neither (the release\'s): a store and a '
             'kernel from different builds may not fit')
    a.serial = pick_unit(a.serial, a.adb, ('recovery',), 'Echo Show 8 in TWRP')
    adb = Adb(a.serial, a.adb)
    state = adb.state()
    if state != 'recovery':
        fail("adb does not see %s in TWRP (state '%s'): start TWRP (hold Volume Up while it powers on) and "
             'run this again' % (a.serial, state))
    if adb.sh('id').split('(')[0] != 'uid=0':
        fail('adb in TWRP is not root on %s' % a.serial)
    athena, (props, compat) = is_athena(adb)
    if not athena:
        fail("%s does not say it is an athena (properties '%s', device tree '%s')" % (a.serial, props, compat))
    MMC = find_mmc(adb)
    parts = partitions(adb)
    check_layout(parts)
    note('%s: an athena in TWRP; boot is %s, system %s (%d MiB)' % (a.serial, dev(BOOT), dev(SYSTEM),
                                                                    parts[SYSTEM][1] >> 20))
    os.makedirs(a.work, exist_ok=True)
    if mainline and not layer:
        note(check_panel(*panel_of(adb, a.work), force=a.force_panel))
    backup = os.path.join(a.backups, a.serial)
    if layer:
        # The boot layer changes boot and misc, and the slots' boot/ folders on the store; nothing else.
        current_boot = read_file(read_partition(adb, BOOT, parts[BOOT][1], os.path.join(a.work, 'athena-boot-now.img')))
        os.remove(os.path.join(a.work, 'athena-boot-now.img'))
        (boot_layer_install if a.boot_layer else boot_layer_off)(a, adb, parts, backup, current_boot)
        return
    key_file = a.key_file or os.path.join(backup, 'home-assistant.key')
    pub = None
    if a.ssh_key:
        if not os.path.isfile(os.path.expanduser(a.ssh_key)):
            fail('nothing at %s' % a.ssh_key)
        with open(os.path.expanduser(a.ssh_key)) as f:
            pub = f.read().strip()
        if not pub.startswith(('ssh-', 'ecdsa-', 'sk-')) or '\n' in pub:
            fail('%s does not look like one SSH public key' % a.ssh_key)
    pinned_host_keys = []
    if a.ssh_host_key:
        for raw_key in a.ssh_host_key:
            parsed = parse_ssh_host_keys(raw_key)
            if not parsed:
                fail('--ssh-host-key %r does not look like an SSH host public key (<type> <base64>)' % (raw_key,))
            for k in parsed:
                if k not in pinned_host_keys:
                    pinned_host_keys.append(k)
    wifi = None
    if a.wifi:
        if a.wifi_passphrase_file:
            with open(a.wifi_passphrase_file, encoding='utf-8-sig') as f:
                wifi = wifi_conf(a.wifi, f.read().rstrip('\r\n'))
        else:
            wifi = ask_wifi(a.wifi)
        kv = dict(line.split('=', 1) for line in wifi.strip().split('\n'))
        wifi = (kv['ssid'], kv['psk'])
        note("Wi-Fi: '%s' (only its key goes to the unit)" % a.wifi)
    # Nothing is unmounted or written before the install is confirmed. userdata is only mounted, and
    # read-only when this installer mounts it.
    targets = (SYSTEM, BOOT) if mainline else (SYSTEM,)
    for n in targets:
        mounted = mounts_of(adb, dev(n))
        if mounted:
            note('the %s partition is mounted at %s; it is unmounted once you confirm'
                 % (WRITABLE[n], ', '.join(mounted)))
    ud = userdata_dir(adb, a.dry_run)
    if ud:
        note('userdata mounted at %s%s; TECHO5 keeps its settings in its techo5 folder'
             % (ud, ' (read-only until you confirm)' if ud == OWN_USERDATA else ''))
        low = userdata_room(adb, ud)
        if low:
            note('WARNING: ' + low)
    else:
        note('dry run: userdata is not mounted in TWRP; the real run mounts it')
    state_dir = ud + '/techo5/misc/techo5' if ud else None
    unit_name = unit_file(adb, state_dir + '/name') if ud else None
    unit_psk = unit_file(adb, state_dir + '/psk') if ud else None
    if gift:
        note('gift install: no name, Wi-Fi network or Home Assistant key is asked for or written')
    elif a.name is not None:
        a.name = ask_name(a.name, '')
    elif unit_name:
        a.name = unit_name
        note("name in Home Assistant: '%s' (already on the unit)" % a.name)
    else:
        a.name = ask_name(None, BOARD_NAME)

    # ------------------------------------------------------------------------------------ 2. backup
    step('backup')
    folder = os.path.join(backup, 'partitions')
    saved_boot = os.path.join(folder, 'p%d-boot.img' % BOOT)
    if backup_done(folder):
        note('partitions already saved: %s' % folder)
    elif a.dry_run:
        note('dry run: the partitions are saved by the real run')
    else:
        note('this reads about %d MiB over USB; system alone is %d MiB'
             % (sum(s for n, s in parts.values() if n not in NOT_SAVED) >> 20, parts[SYSTEM][1] >> 20))
        note('%d partitions saved and checked by sha256: %s' % (save_partitions(adb, parts, folder), folder))
    # What boot holds now, read fresh (the backup may be older than the last install).
    current_boot = read_file(read_partition(adb, BOOT, parts[BOOT][1], os.path.join(a.work, 'athena-boot-now.img')))
    os.remove(os.path.join(a.work, 'athena-boot-now.img'))
    replacing_uboot = is_techo5_uboot(current_boot)
    if replacing_uboot and not (a.replace_uboot and mainline):
        fail("boot (p%d) holds TECHO5's U-Boot, which starts each slot's own kernel: this installer would\n"
             "   put a kernel over it. Install the store from the unit instead (slotctl install), or, to go\n"
             "   back to booting a kernel from p%d without U-Boot, run this again with --boot-layer-off (the\n"
             "   kernel and slots kept), or with --replace-uboot (a fresh install, the record cleared)."
             % (BOOT, BOOT))
    boot_is_techo5 = is_techo5_boot(current_boot)
    note('boot now holds %s' % ("TECHO5's U-Boot (replaced: --replace-uboot)" if replacing_uboot else
                                "TECHO5's mainline kernel" if boot_is_techo5 else "Amazon's kernel"))
    # A backup made with TECHO5 already on the unit holds TECHO5, not Fire OS.
    saved_img = read_file(saved_boot) if os.path.exists(saved_boot) else None
    backup_not_fire_os = saved_img is not None and (is_techo5_boot(saved_img) or is_techo5_uboot(saved_img))
    if backup_not_fire_os:
        note('WARNING: the backup in %s is NOT a Fire OS backup.\n'
             '   It was made with TECHO5 already installed: its p%d-boot.img holds TECHO5\'s kernel, and\n'
             '   writing it back does not bring Fire OS back. Keep the backup made before TECHO5 was first\n'
             '   installed: that one is the way back to Fire OS.' % (folder, BOOT))
    if not mainline and boot_is_techo5:
        fail("--kernel amazon needs Amazon's kernel on boot, and boot holds TECHO5's. Put Fire OS's boot back\n"
             '   first (the way back in docs/install-athena.md: %s to boot), then run this again.' % saved_boot)

    # ------------------------------------------------------------------------------------ 3. images
    step('the images')
    if a.image:
        src = os.path.abspath(a.image)
        boot_src = os.path.abspath(a.boot) if a.boot else None
        version = 'your images'
        check_let_add_release(a, None)
        note('store image: your own, %s' % src)
        if boot_src:
            note('boot image: your own, %s' % boot_src)
    else:
        rel = Release(REPO, a.release, a.work)
        version = rel.version
        check_let_add_release(a, rel.version)
        src = rel.asset(image_name(rel.version))
        note('store image %s checked against the signed manifest' % os.path.basename(src))
        boot_src = None
        if mainline:
            boot_src = rel.asset(boot_name(rel.version))
            note('boot image %s checked against the signed manifest' % os.path.basename(boot_src))
    image = raw_image(src, a.work)
    size = check_image(image)
    want = sha256_file(image)
    if size > parts[SYSTEM][1]:
        fail('the image (%d MiB) is larger than the system partition (%d MiB)' % (size >> 20, parts[SYSTEM][1] >> 20))
    note('%s: %d MiB, sha256 %s' % (os.path.basename(image), size >> 20, want))
    boot_image = None
    if mainline:
        shipped = read_file(boot_src)
        check_techo5_boot(shipped, os.path.basename(boot_src))
        if len(shipped) > parts[BOOT][1]:
            fail('the boot image (%d bytes) is larger than the boot partition (%d)' % (len(shipped), parts[BOOT][1]))
        note('%s: %d bytes, header id right, amp tuning slot empty' % (os.path.basename(boot_src), len(shipped)))

        # -------------------------------------------------------------------------------- 4. amp
        step('the speaker tuning')
        if a.stock_boot:
            stock_path, what = os.path.abspath(a.stock_boot), 'the boot image in --stock-boot'
        elif os.path.exists(saved_boot):
            stock_path, what = saved_boot, "the backup's boot (%s)" % saved_boot
        else:
            stock_path, what = None, "Fire OS's boot on the unit"
        stock = read_file(stock_path) if stock_path else current_boot
        if is_techo5_boot(stock) or is_techo5_uboot(stock):
            fail("%s is TECHO5's, not Fire OS's, so it has no speaker tuning to read. Pass Fire OS's boot\n"
                 '   with --stock-boot (the p20-boot.img of the backup made before TECHO5 was first installed).' % what)
        live = compat.split()
        table, letter, desc, cfg, source = stock_amp_tuning(stock, live, what)
        live_cfg = live_speaker_config(adb)
        if live_cfg and live_cfg != {cfg}:
            fail('TWRP\'s device tree says speaker-config %s, and Fire OS\'s says %d; not guessing which is right'
                 % (sorted(live_cfg), cfg))
        note('speaker-config %d (%s): table %s, %s, %d bytes, sha256 %s'
             % (cfg, source, letter, desc, len(table), hashlib.sha256(table).hexdigest()[:16]))
        filled = fill_slot(shipped, table, os.path.basename(boot_src))
        if read_slot(filled) != table or BootImage(filled).stored_id() != BootImage(filled).computed_id():
            fail('the filled boot image does not check out; nothing was written')
        boot_image = os.path.join(a.work, 'athena-boot-filled.img')
        with open(boot_image, 'wb') as f:
            f.write(filled)
        boot_want = hashlib.sha256(filled).hexdigest()
        note('tuning in the boot image\'s slot, header id recomputed: sha256 %s' % boot_want)

    if a.dry_run:
        if not a.amazon_logo:
            lk_now = lk_on_flash(adb)
            note('boot logo: %s' % ('TECHO5\'s already' if lk_now == LK_TECHO5 else
                                    'would become TECHO5\'s' if lk_now == LK_STOCK else
                                    'Amazon\'s stays (an lk this installer does not know)'))
        print('\nDry run: the unit and the images check out; nothing was written to the unit.')
        return

    as_name = "as '%s'" % a.name if a.name else 'as a gift'
    lines = ["About to install TECHO5 (%s) on %s (%s) %s, from TWRP." % (version, a.serial, BOARD_NAME, as_name),
             'This writes the system partition (%s), which replaces Fire OS (or the TECHO5 there now).' % dev(SYSTEM)]
    if mainline:
        lines += ["It also writes the boot partition (%s) with TECHO5's mainline kernel." % dev(BOOT),
                  'vendor, recovery (TWRP) and the unlock are not touched; userdata only gains settings in its']
    else:
        lines += ['boot, vendor, recovery (TWRP) and the unlock are not touched; userdata only gains settings in its']
    lines += ['techo5 folder. The backup is in %s.' % folder]
    if not a.amazon_logo:
        lines += ["The bootloader's Amazon logo becomes TECHO5's (only its logo slot in lk, checked before and",
                  'after; --amazon-logo keeps it).']
    confirm(a.force, lines)
    for n in targets:
        mounted = mounts_of(adb, dev(n))
        if mounted:
            unmount(adb, n)
            note('%s partition unmounted (TWRP had it at %s)' % (WRITABLE[n], ', '.join(mounted)))

    # ------------------------------------------------------------------------------------ 5. write
    # system first: a unit left with TECHO5's store and Amazon's kernel still starts TECHO5 (the store
    # works under both); one left with TECHO5's kernel and Fire OS's system would not.
    step('write the system partition')
    tries = write_partition(adb, parts, SYSTEM, image, want)
    note('%s written and read back from the flash (sha256 matches%s)' % (dev(SYSTEM), '' if tries == 1 else ', second try'))
    grow_store(adb)
    if mainline:
        step('write the boot partition')
        tries = write_partition(adb, parts, BOOT, boot_image, boot_want)
        note('%s written and read back from the flash (sha256 matches%s)' % (dev(BOOT), '' if tries == 1 else ', second try'))
        if replacing_uboot and clear_record(adb, parts, a.work):
            note("misc: the boot layer's A/B record cleared (U-Boot is gone)")

    # ------------------------------------------------------------------------------------ 6. settings
    step('settings')
    psk = None
    if let_add:
        note('Home Assistant key: none; Home Assistant sets one when it adds the Show')
    elif not gift:
        os.makedirs(os.path.dirname(key_file) or '.', exist_ok=True)
        local_psk = None
        if os.path.exists(key_file):
            with open(key_file) as f:
                local_psk = f.read().strip()
            if not valid_api_key(local_psk):
                fail('the key in %s is not 32 bytes of base64' % key_file)
        if unit_psk and valid_api_key(unit_psk):
            # Home Assistant knows this unit by the key it has; keep that one.
            psk = unit_psk
            if local_psk != psk:
                if local_psk:
                    os.replace(key_file, key_file + '.old')
                    note('the key in %s differed from the unit\'s; kept as %s.old' % (key_file, key_file))
                write_private(key_file, psk)
            note('Home Assistant key: the one already on the unit (copy in %s)' % key_file)
        elif local_psk:
            psk = local_psk
            note('Home Assistant key: the existing one in %s' % key_file)
        else:
            psk = new_api_key()
            write_private(key_file, psk)
            note('Home Assistant key: new, in %s' % key_file)
    userdata_writable(adb, ud)
    ready = userdata_ready(adb, ud)
    linux_dir = ud + '/techo5/techo5-linux'
    adb.sh('mkdir -p %s %s && chmod 700 %s' % (quote(state_dir), quote(linux_dir), quote(state_dir)))
    if gift:
        # An empty file in the state directory (userdata/techo5/misc/techo5, echod's layout.StateDir):
        # the Show starts its own setup (first run).
        # Nothing of the giver's stays: no name or key from an earlier install, and a configuration with no
        # network in it plus .wifi-imported, so the first boot does not import Fire OS's saved networks.
        adb.sh('rm -f %s %s %s' % (quote(state_dir + '/name'), quote(state_dir + '/psk'), quote(linux_dir + '/wifi.conf')))
        put_file(adb, a.work, '', state_dir + '/firstrun', '644', ready)
        put_file(adb, a.work, 'ctrl_interface=/run/wpa\nupdate_config=0\n', linux_dir + '/wpa_supplicant.conf', '600', ready)
        put_file(adb, a.work, '', linux_dir + '/.wifi-imported', '600', ready)
        done = ['first-run marker', 'name, key and Wi-Fi cleared']
    elif let_add:
        # No key, and the marker echod turns into a window for a Home Assistant to add the Show on its
        # first start with a network (api/adopt_first.go). A key from an earlier install would make it
        # ignore the marker, so that goes.
        put_file(adb, a.work, a.name + '\n', state_dir + '/name', '644', ready)
        adb.sh('rm -f %s' % quote(state_dir + '/psk'))
        put_file(adb, a.work, '', state_dir + '/' + LET_ADD_MARKER, '644', ready)
        done = ['name', 'marker to let Home Assistant add it']
    else:
        put_file(adb, a.work, a.name + '\n', state_dir + '/name', '644', ready)
        put_file(adb, a.work, psk + '\n', state_dir + '/psk', '600', ready)
        done = ['name', 'Home Assistant key']
    if pub:
        adb.sh('mkdir -p %s/ssh && chmod 700 %s/ssh' % (quote(state_dir), quote(state_dir)))
        put_file(adb, a.work, pub + '\n', state_dir + '/ssh/authorized_keys', '600', ready)
        if not unit_file(adb, state_dir + '/state.json'):
            put_file(adb, a.work, '{"security":{"ssh":true}}\n', state_dir + '/state.json', '600', ready)
        done.append('SSH key')
    if wifi:
        # Added to the networks the unit has saved, not in place of them.
        conf = linux_dir + '/wpa_supplicant.conf'
        put_file(adb, a.work, merge_wifi(unit_file(adb, conf), *wifi), conf, '600', ready)
        done.append('Wi-Fi')
    ssh_configured = bool(pub) or bool(unit_file(adb, state_dir + '/ssh/authorized_keys'))
    if ud == OWN_USERDATA:
        adb.sh('sync; umount /tmp/t5-userdata')
    else:
        adb.sh('sync')
    note('%s written to userdata/techo5' % ', '.join(done))
    if not a.amazon_logo:
        note('boot logo: %s' % put_logo(adb, folder))

    # ------------------------------------------------------------------------------------ 7. boot
    step('first boot')
    adb.reboot()
    note('restarting into TECHO5; the first boot grows the store to fill the partition, then starts slot a')
    boot_console = None
    daemon_up = False
    if not a.no_watch:
        console = Console(a.serial, CONSOLE_TECHO5)
        deadline = time.time() + 300
        seen = ''
        started = False  # slot a was seen without the daemon yet; the console may go away after that
        while time.time() < deadline:
            seen = console.run('echo slot=$(cat /run/techo5/slot 2>/dev/null)- daemon=$(pidof techo5)-', 4) or ''
            if re.search(r'slot=a- daemon=\d', seen):
                break
            if 'slot=a-' in seen:
                started = True
            elif 'slot=-' in seen:
                started = False  # back in rescue
            time.sleep(5)
        if re.search(r'slot=a- daemon=\d', seen):
            daemon_up = True
            boot_console = console
            o = console.run('cat /etc/techo5-release; STORE=/store slotctl status | head -1; '
                            'tail -1 /data/techo5-linux/grow.log 2>/dev/null', 8) or ''
            for line in o.split('\n'):
                note(line)
        elif started and 'slot=' not in seen:
            note('the unit started slot a, and then its console went away, as it does once TECHO5 is up. The\n'
                 "   install is probably done: check Home Assistant (a discovered ESPHome device named '%s') or\n"
                 "   the unit's setup page. If the screen says RESCUE instead, /data/techo5-linux/ on the unit has\n"
                 '   the boot logs.' % (a.name or 'this Show'))
        else:
            note('the USB serial console did not show slot a with the daemon within 5 minutes. That may only be\n'
                 '   this computer not seeing the console: the Show\'s screen says what it is doing (RESCUE if\n'
                 '   no slot started). /data/techo5-linux/ on the unit has the boot logs.')

    # ------------------------------------------------------------------------------------ 8. wake engine
    if not gift:
        step('wake engine')
        if a.no_vendor_wake:
            note('skipped (--no-vendor-wake)')
        else:
            sys_img = os.path.join(folder, 'p%d-system.img' % SYSTEM)
            device_host = a.ssh_host
            ssh_host_keys = list(pinned_host_keys) if pinned_host_keys else None
            can_probe_console = (daemon_up and boot_console is not None and
                                 not backup_not_fire_os and os.path.isfile(sys_img) and
                                 (ssh_configured or bool(a.ssh_host)) and not let_add)
            if not device_host and can_probe_console:
                device_host = unit_lan_ip(boot_console)
            if device_host and not ssh_host_keys and can_probe_console:
                ssh_host_keys = unit_ssh_host_keys(boot_console)
            adopt_vendor_wake(
                sys_img=sys_img,
                backup_not_fire_os=backup_not_fire_os,
                device_host=device_host,
                ssh_configured=ssh_configured or bool(a.ssh_host),
                ssh_identity=default_ssh_identity(a.ssh_key, a.ssh_identity),
                ssh_host_keys=ssh_host_keys,
                let_add=let_add,
            )

    if gift:
        print('\nDone. TECHO5 is on slot a; the slot commits itself after five healthy minutes.')
        print("\nThe Show's screen is now showing its own setup. It can be unplugged and given away as it is.")
        print("Its owner's Home Assistant can add it with nothing typed.")
    elif let_add:
        print("\nDone. '%s' runs TECHO5 from slot a; the slot commits itself after five healthy minutes." % a.name)
        print(let_add_done(a.name))
    else:
        print("\nDone. '%s' runs TECHO5 from slot a; the slot commits itself after five healthy minutes." % a.name)
        print('Home Assistant finds it as an ESPHome device. When it asks for the encryption key, paste:\n\n    %s\n\n'
              '(kept in %s)' % (psk, key_file))
    if backup_not_fire_os:
        print('\nWARNING: the backup in %s is NOT a Fire OS backup. It was made with TECHO5 already\n'
              'installed, so writing it back does not return the unit to Fire OS. The way back is the backup\n'
              'made before TECHO5 was first installed (docs/install-athena.md, "The way back to Fire OS").'
              % folder)
        return
    restore = [('system', SYSTEM)] + ([('boot', BOOT)] if mainline else [])
    print('\nThe way back to Fire OS (TWRP stays in recovery; %s and the unlock were never changed):'
          % ('vendor' if mainline else 'boot, vendor'))
    print('  from TWRP (adb in recovery), streaming the backup straight to each partition:')
    for name, n in restore:
        print('      adb exec-in "dd of=%s bs=1048576" < %s' % (dev(n), os.path.join(folder, 'p%d-%s.img' % (n, name))))
    print('      (PowerShell has no "<": run each line through cmd /c "...")')
    print('  Fire OS then replaces TWRP with Amazon\'s recovery on its first start: write p7-recovery.img back')
    print('  with mtkclient (mtk w recovery ...) if you want TWRP again. Never write tee1, lk or the preloader.')


if __name__ == '__main__':
    run_main(main)
