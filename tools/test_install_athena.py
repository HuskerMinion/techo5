#!/usr/bin/env python3
"""Offline tests for install-athena.py: no unit, no network.

    python3 tools/test_install_athena.py

The installer runs against a simulated athena in TWRP: its shell commands run in a real POSIX shell
(Git Bash on Windows) with /dev, /sys, /proc, /tmp and /data moved into a scratch folder, so the
partitions are small files there. Stock boot images for those runs are made up here, with made-up amp
tables.

Fire OS's real boot images are not in the repository. To check the extraction on them too, name them
(and optionally the mainline blob to compare table B with) in the environment:

    TECHO5_STOCK_BOOTS=<p20-boot.img>[<os.pathsep><another>]  TECHO5_DSP_REF=<tas5805m_dsp_athena.bin>

They are read in place; nothing is copied.
"""
import gzip
import hashlib
import http.client
import importlib.util
import io
import os
import re
import shlex
import shutil
import socket
import struct
import subprocess
import sys
import tempfile
import time
import unittest
import urllib.parse
import zlib
from contextlib import redirect_stdout, redirect_stderr

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location('install_athena', os.path.join(HERE, 'install-athena.py'))
inst = importlib.util.module_from_spec(spec)
spec.loader.exec_module(inst)
Fail = sys.modules['techo5lib'].Fail

PAGE = 2048


# ------------------------------------------------------------------------------------------ made-up images

def ref_id(kernel, ramdisk, second, hv):
    """The header id as TECHO5's boot image packer computes it (kernel, ramdisk, second, each followed by
    its size; then a zero size for header version 1 and later), written out separately from the
    installer's own code."""
    h = hashlib.sha1()
    for blob in (kernel, ramdisk, second):
        h.update(blob)
        h.update(struct.pack('<I', len(blob)))
    if hv > 0:
        h.update(struct.pack('<I', 0))
    return h.digest().ljust(32, b'\0')


def boot_image(kernel, ramdisk=b'', hv=1, kernel_addr=0x40200000, set_id=True):
    pad = lambda b: b + b'\0' * (-len(b) % PAGE)  # noqa: E731
    hdr = bytearray(PAGE)
    hdr[:8] = b'ANDROID!'
    struct.pack_into('<10I', hdr, 8, len(kernel), kernel_addr, len(ramdisk), 0x45000000, 0, 0, 0x44000000,
                     PAGE, hv, 0)
    hdr[64:64 + 7] = b'bootopt'
    if hv >= 1:
        struct.pack_into('<IQI', hdr, 1632, 0, 0, 1648)
    if set_id:
        hdr[576:608] = ref_id(kernel, ramdisk, b'', hv)
    return bytes(hdr) + pad(kernel) + (pad(ramdisk) if ramdisk else b'')


def empty_slot():
    return inst.SLOT_MAGIC + b'\0' * (inst.SLOT_SIZE - len(inst.SLOT_MAGIC))


def techo5_boot(slots=1, n=0):
    """A made-up TECHO5 mainline boot image: an 'Image.gz' with the empty tuning slot, then a DTB."""
    slot = bytearray(empty_slot())
    struct.pack_into('<I', slot, 8, n)
    kernel = b'\x1f\x8b\x08\x00' + b'\x5a' * 3000 + bytes(slot) * slots + fdt({'compatible': 'amazon,athena'}) + b'\x33' * 100
    return boot_image(kernel)


def fdt(tree):
    """A flattened device tree from {'prop': value, 'node@1': {...}}; values are str, int or bytes."""
    strings = bytearray()
    names = {}
    body = bytearray()

    def name_off(n):
        if n not in names:
            names[n] = len(strings)
            strings.extend(n.encode() + b'\0')
        return names[n]

    def node(name, d):
        body.extend(struct.pack('>I', 1) + name.encode() + b'\0')
        body.extend(b'\0' * (-len(body) % 4))
        for k, v in d.items():
            if isinstance(v, dict):
                continue
            if isinstance(v, int):
                v = struct.pack('>I', v)
            elif isinstance(v, str):
                v = v.encode() + b'\0'
            elif isinstance(v, list):
                v = b''.join(s.encode() + b'\0' for s in v)
            body.extend(struct.pack('>III', 3, len(v), name_off(k)) + v)
            body.extend(b'\0' * (-len(body) % 4))
        for k, v in d.items():
            if isinstance(v, dict):
                node(k, v)
        body.extend(struct.pack('>I', 2))

    node('', tree)
    body.extend(struct.pack('>I', 9))
    off_rsv = 40
    off_struct = off_rsv + 16
    off_strings = off_struct + len(body)
    total = off_strings + len(strings)
    head = struct.pack('>10I', 0xd00dfeed, total, off_struct, off_strings, off_rsv, 17, 16, 0, len(strings), len(body))
    return head + b'\0' * 16 + bytes(body) + bytes(strings)


def athena_dtb(compat, cfg, status='okay'):
    amp = {'compatible': 'ti,tas5805m', 'reg': 0x2d, 'status': status}
    if cfg is not None:
        amp['speaker-config'] = cfg
    return fdt({'model': 'MT8183', 'compatible': compat, 'i2c@11008000': {'tas5805m@2d': amp}})


PREBOOT = [(0, 0), (0x7f, 0), (3, 2), (0xfe, 2), (1, 0x11), (0xfe, 20), (0, 0), (0x7f, 0), (3, 2), (0xfe, 2),
           (3, 0), (0xfe, 20), (0, 0), (0x7f, 0), (0x46, 1), (0, 0), (0x7f, 0), (3, 2), (0xfe, 2), (2, 2)]


def made_up_table(seed, n=300):
    t = [(0, 0), (0x7f, 0), (0x78, 0x80), (0x54, seed)]
    t += [((i * 7 + seed) % 0x7e + 1, (i * 13 + seed) & 0xff) for i in range(n)]
    t += [(0xfe, 5), (3, 3), (0x78, 0x80)]
    return t


TABLE_A, TABLE_B = made_up_table(0x0a), made_up_table(0x13)


def entries_bytes(t):
    return b''.join(struct.pack('<3I', r, v, 0) for r, v in t)


def stock_boot(cfgs=((['amzn,athena-pvt', 'amzn,athena-dvt', 'amzn,athena'], 1),
                     (['amzn,athena-evt', 'amzn,athena'], 1),
                     (['amzn,theia-proto', 'amzn,theia'], 0)),
               tables=(TABLE_A, TABLE_B), last=None):
    """A made-up Fire OS boot image: a 32-bit zImage-like kernel with a gzip payload holding the tables
    as Amazon's kernel lays them out (A, preboot, B, preboot), then one DTB per board revision. With last,
    the last table is followed by those entries instead of its preboot (#535)."""
    runs = [entries_bytes(t) + entries_bytes(PREBOOT) for t in tables]
    if last is not None:
        runs[-1] = entries_bytes(tables[-1]) + entries_bytes(last)
    raw = b'\xff' * (1 << 20) + b''.join(runs) + b'\xff' * 4096
    z = io.BytesIO()
    with gzip.GzipFile(fileobj=z, mode='wb', mtime=0) as g:
        g.write(raw)
    head = bytearray(b'\x00\x00\xa0\xe1' * 9 + b'\x18\x28\x6f\x01' + b'\0' * 64)
    kernel = bytes(head) + b'\x11' * 500 + z.getvalue() + b''.join(athena_dtb(c, v) for c, v in cfgs)
    return boot_image(kernel, kernel_addr=0x40008000)


def known_for_made_up():
    return {hashlib.sha256(inst.mainline_table(TABLE_A)).hexdigest(): ('A', 'made-up A'),
            hashlib.sha256(inst.mainline_table(TABLE_B)).hexdigest(): ('B', 'made-up B')}


def store_image(size=1 << 20):
    img = bytearray(size)
    img[1024 + 56:1024 + 58] = inst.EXT4_MAGIC
    img[1024 + 120:1024 + 120 + len(inst.STORE_LABEL)] = inst.STORE_LABEL
    img[4096:4096 + 16] = b'TECHO5 STORE....'
    return bytes(img)


# ------------------------------------------------------------------------------------------ simulated TWRP

def find_bash():
    if os.name != 'nt':
        return shutil.which('bash')
    git = shutil.which('git')
    if git:
        base = os.path.dirname(os.path.dirname(os.path.realpath(git)))
        for rel in ('bin/bash.exe', 'usr/bin/bash.exe', '../bin/bash.exe'):
            p = os.path.normpath(os.path.join(base, rel))
            if os.path.exists(p):
                return p
    return None


BASH = find_bash()

# The partition table's own names, as unit 1 reported them in TWRP (2026-10-15). TWRP's by-name links
# call 3, 4, 18 and 19 tee1_real, tee2_real, lk_real and lk2_real instead; the installer accepts both.
LAYOUT = {1: 'kb', 2: 'dkb', 3: 'tee1', 4: 'tee2', 5: 'persist', 6: 'misc', 7: 'recovery',
          12: 'vendor', 18: 'lk', 19: 'lk2', 20: 'boot', 21: 'system', 22: 'cache', 23: 'userdata'}
SIZES = {20: 2 << 20, 21: 4 << 20, 22: 64 << 10, 23: 64 << 10}


class FakeTWRP:
    """An athena in TWRP: adb's calls, run in a scratch folder that stands for the unit's root."""

    def __init__(self, root, mmc='mmcblk1', cmdline='jd936x_id=0x36', lk_panel='ili9881c_wxga_dsi_vdo_st_boe',
                 boot=None, live_cfg=1, compat=('amzn,athena-pvt', 'amzn,athena-dvt', 'amzn,athena'), sizes=None):
        self.root = root
        self.mmc = mmc
        self.log = []
        self.readies = {}
        self.rebooted = False
        self.sh_root = subprocess.run([BASH, '-c', 'cygpath -u "$1" 2>/dev/null || echo "$1"', '_', root],
                                      stdout=subprocess.PIPE).stdout.decode().strip() if os.name == 'nt' else root
        for d in ('dev/block', 'sys/class/block', 'proc/sys/vm', 'proc/device-tree/chosen', 'tmp', 'data'):
            os.makedirs(os.path.join(root, d), exist_ok=True)
        for n, name in LAYOUT.items():
            size = (sizes or SIZES).get(n, 16 << 10)
            content = (hashlib.sha256(name.encode()).digest() * (size // 32 + 1))[:size]
            if n == 20:
                content = (boot or b'').ljust(size, b'\0')
            self.put('dev/block/%sp%d' % (mmc, n), content)
            self.put('sys/class/block/%sp%d/uevent' % (mmc, n), 'MAJOR=179\nPARTN=%d\nPARTNAME=%s\n' % (n, name))
            self.put('sys/class/block/%sp%d/size' % (mmc, n), '%d\n' % (size // 512))
        for b in ('boot0', 'boot1'):
            self.put('dev/block/%s%s' % (mmc, b), b'\x5a' * 8192)
            self.put('sys/class/block/%s%s/size' % (mmc, b), '16\n')
        # As the shell sees it: the paths in it are in the scratch folder too.
        self.put('proc/mounts', 'rootfs / rootfs rw 0 0\n%s/dev/block/%sp23 %s/data ext4 rw 0 0\n'
                 % (self.sh_root, mmc, self.sh_root))
        self.put('proc/cmdline', 'console=tty0 androidboot.hardware=mt8183 %s gpt=1\n' % cmdline)
        self.put('proc/device-tree/compatible', b''.join(c.encode() + b'\0' for c in compat))
        self.put('proc/device-tree/chosen/bootargs', b'console=tty0\0')
        self.put('proc/device-tree/chosen/atag,videolfb',
                 b'\x00\x00\x25\x53\x01\x00\x00\x00' + (lk_panel.encode() + b'\0' if lk_panel else b''))
        if live_cfg is not None:
            self.put('proc/device-tree/i2c@11008000/tas5805m@2d/speaker-config', struct.pack('>I', live_cfg))
        self.put('proc/sys/vm/drop_caches', '')
        self.before = self.snapshot()

    def put(self, rel, content):
        p = os.path.join(self.root, rel)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, 'wb') as f:
            f.write(content.encode() if isinstance(content, str) else content)

    def get(self, rel):
        with open(os.path.join(self.root, rel), 'rb') as f:
            return f.read()

    def part(self, n):
        return self.get('dev/block/%sp%d' % (self.mmc, n))

    def snapshot(self):
        return {n: hashlib.sha256(self.part(n)).hexdigest() for n in LAYOUT}

    def changed(self):
        now = self.snapshot()
        return sorted(n for n in LAYOUT if now[n] != self.before[n])

    # Paths on the unit, moved into the scratch folder; /dev/null stays.
    PATH_RE = re.compile(r"(?<![\w.~])/(?!dev/null)(dev|sys|proc|tmp|data)(?=/|\s|'|\"|$)")

    def translate(self, cmd):
        return self.PATH_RE.sub(lambda m: self.sh_root + '/' + m.group(1), cmd).replace('[ -b ', '[ -f ')

    def prelude(self):
        return ('id() { echo "uid=0(root) gid=0(root)"; }\n'
                'getprop() { case "$1" in ro.product.device) echo athena;; *) echo;; esac; }\n'
                'dd() { command dd "$@" conv=notrunc; }\n'
                'mount() { echo "mount not simulated" >&2; return 1; }\n'
                'umount() { :; }\n')

    def run(self, cmd, stdout=subprocess.PIPE):
        self.log.append(cmd)
        return subprocess.run([BASH, '-c', self.prelude() + self.translate(cmd)], stdout=stdout,
                              stderr=subprocess.DEVNULL)

    # adb's interface, as install-athena.py uses it
    def state(self):
        return 'recovery'

    def sh(self, cmd):
        out = self.run(cmd).stdout.decode('utf-8', 'replace').replace('\r\n', '\n').strip()
        return out.replace(self.sh_root, '')

    def push(self, local, remote, tries=4, ready=None):
        self.log.append('push %s' % remote)
        self.readies[remote] = ready
        shutil.copyfile(local, os.path.join(self.root, remote.lstrip('/')))

    def exec_out_to_file(self, cmd, path):
        with open(path, 'wb') as f:
            return self.run(cmd, stdout=f).returncode

    def reboot(self, target=None):
        self.log.append('reboot')
        self.rebooted = True

    def writes(self):
        """The partitions written, in order, from the dd commands run."""
        return [int(m.group(1)) for c in self.log for m in [re.search(r'of=/dev/block/mmcblk\dp(\d+)', c)] if m]


def run_installer(unit, args, tmp, name=True):
    """install-athena.py's main against the simulated unit. Returns (output, error or None)."""
    inst.Adb = lambda serial, exe='adb': unit
    inst.need = lambda *a, **k: None
    out, err = io.StringIO(), io.StringIO()
    error = None
    with redirect_stdout(out), redirect_stderr(err):
        try:
            inst.main(['--serial', 'SIMULATED', '--backups', os.path.join(tmp, 'backups'),
                       '--work', os.path.join(tmp, 'work')] + (['--name', 'Kitchen'] if name else [])
                      + ['--force', '--no-watch'] + args)
        except Fail as e:
            error = str(e)
    return out.getvalue(), error


# ------------------------------------------------------------------------------------------ tests

class UserdataRoom(unittest.TestCase):
    """userdata_room: a warning when Fire OS's data leaves no room for an update to download into."""

    class Canned:
        def __init__(self, free_kb, ota_kb):
            self.free_kb, self.ota_kb = free_kb, ota_kb

        def sh(self, cmd):
            if cmd.startswith('df '):
                return self.free_kb
            if cmd.startswith('du '):
                return '%s\t/data/ota_package' % self.ota_kb if self.ota_kb else ''
            return ''

    def test_room_enough_says_nothing(self):
        self.assertIsNone(inst.userdata_room(self.Canned('2000000', '1100000'), '/data'))

    def test_full_userdata_names_fire_os_update(self):
        msg = inst.userdata_room(self.Canned('70656', '1153434'), '/data')
        self.assertIn('only 69 MB free', msg)
        self.assertIn('update of 1126 MB in ota_package', msg)
        self.assertIn('rm -rf /data/ota_package/*', msg)

    def test_full_userdata_without_ota_package(self):
        msg = inst.userdata_room(self.Canned('70656', ''), '/data')
        self.assertIn('only 69 MB free', msg)
        self.assertNotIn('ota_package', msg)

    def test_unreadable_df_says_nothing(self):
        self.assertIsNone(inst.userdata_room(self.Canned('', ''), '/data'))


class SlotAndHeader(unittest.TestCase):
    def test_fill(self):
        shipped = techo5_boot()
        table = inst.mainline_table(TABLE_B)
        filled = inst.fill_slot(shipped, table)
        self.assertEqual(len(filled), len(shipped))
        at = shipped.find(inst.SLOT_MAGIC)
        self.assertEqual(filled[at:at + 8], inst.SLOT_MAGIC)
        self.assertEqual(struct.unpack('<I', filled[at + 8:at + 12])[0], len(table))
        self.assertEqual(filled[at + 12:at + 44], hashlib.sha256(table).digest())
        self.assertEqual(filled[at + 44:at + 44 + len(table)], table)
        self.assertFalse(any(filled[at + 44 + len(table):at + inst.SLOT_SIZE]))
        # Nothing outside the slot and the id changed.
        diff = [i for i in range(len(shipped)) if shipped[i] != filled[i]]
        self.assertTrue(all(576 <= i < 608 or at <= i < at + inst.SLOT_SIZE for i in diff))
        self.assertEqual(inst.read_slot(filled), table)

    def test_header_id_matches_reference(self):
        filled = inst.fill_slot(techo5_boot(), inst.mainline_table(TABLE_A))
        ksize = struct.unpack('<I', filled[8:12])[0]
        kernel = filled[PAGE:PAGE + ksize]
        self.assertEqual(filled[576:608], ref_id(kernel, b'', b'', 1))
        self.assertNotEqual(filled[576:608], techo5_boot()[576:608])
        for hv in (0, 1, 2):
            img = boot_image(b'kernel' * 1000, ramdisk=b'rd' * 300, hv=hv)
            if hv == 2:  # version 2 adds the (here empty) dtb's size
                h = hashlib.sha1()
                for blob in (b'kernel' * 1000, b'rd' * 300, b'', b'', b''):
                    h.update(blob)
                    h.update(struct.pack('<I', len(blob)))
                img = img[:576] + h.digest().ljust(32, b'\0') + img[608:]
            b = inst.BootImage(img)
            self.assertEqual(b.computed_id(), b.stored_id(), 'header version %d' % hv)

    def test_refuses_filled_slot(self):
        with self.assertRaisesRegex(Fail, 'already filled'):
            inst.fill_slot(techo5_boot(n=10), b'\x01\x02')

    def test_refuses_magic_count(self):
        with self.assertRaisesRegex(Fail, '0 amp tuning slots'):
            inst.fill_slot(boot_image(b'\x1f\x8b\x08' + b'\0' * 9000), b'\x01\x02')
        with self.assertRaisesRegex(Fail, '2 amp tuning slots'):
            inst.fill_slot(techo5_boot(slots=2), b'\x01\x02')

    def test_refuses_wrong_id_and_dirty_slot(self):
        bad = bytearray(techo5_boot())
        bad[600] ^= 1
        with self.assertRaisesRegex(Fail, 'header id'):
            inst.fill_slot(bytes(bad), b'\x01\x02')
        dirty = bytearray(techo5_boot())
        at = dirty.find(inst.SLOT_MAGIC)
        dirty[at + 100] = 1
        dirty = boot_image(bytes(dirty[PAGE:PAGE + struct.unpack('<I', dirty[8:12])[0]]))
        with self.assertRaisesRegex(Fail, 'not empty'):
            inst.fill_slot(dirty, b'\x01\x02')

    def test_refuses_oversize_table(self):
        with self.assertRaisesRegex(Fail, 'slot takes'):
            inst.fill_slot(techo5_boot(), b'\x01\x02' * 5000)


class UBootInBoot(unittest.TestCase):
    """p20 holding TECHO5's U-Boot (the boot layer) is never taken for a kernel."""

    def uboot(self, raw=False):
        payload = b'\x00' * 100 + b'U-Boot 2026.10 ' + inst.UBOOT_MARKER + b'\0' + b'\x11' * 5000
        body = payload if raw else gzip.compress(payload)
        slot = bytearray(empty_slot())
        return boot_image(body + bytes(slot) + fdt({'compatible': 'amazon,athena'}))

    def test_uboot_is_recognised(self):
        for raw in (False, True):
            img = self.uboot(raw)
            self.assertTrue(inst.is_techo5_uboot(img))
            self.assertFalse(inst.is_techo5_boot(img))

    def test_kernels_are_not_uboot(self):
        self.assertFalse(inst.is_techo5_uboot(techo5_boot()))
        self.assertTrue(inst.is_techo5_boot(techo5_boot()))
        self.assertFalse(inst.is_techo5_uboot(b'not a boot image' * 200))


class MadeUpStock(unittest.TestCase):
    def setUp(self):
        self.saved = dict(inst.KNOWN_AMP_TABLES)
        inst.KNOWN_AMP_TABLES.update(known_for_made_up())

    def tearDown(self):
        inst.KNOWN_AMP_TABLES.clear()
        inst.KNOWN_AMP_TABLES.update(self.saved)

    def test_extracts_by_structure(self):
        raw = inst.kernel_image(inst.BootImage(stock_boot()).kernel())
        tables = inst.amp_tables(raw)
        self.assertEqual([len(t) for _, t in tables], [len(TABLE_A), len(TABLE_B)])
        blob, letter, _, cfg, _ = inst.stock_amp_tuning(stock_boot(), ['amzn,athena-pvt', 'amzn,athena-dvt', 'amzn,athena'])
        self.assertEqual((letter, cfg), ('B', 1))
        self.assertEqual(blob, inst.mainline_table(TABLE_B))
        self.assertNotIn(b'\xfe\x05', blob[::1])

    def test_table_order_does_not_matter(self):
        blob, letter, _, _, _ = inst.stock_amp_tuning(stock_boot(tables=(TABLE_B, TABLE_A)), None)
        self.assertEqual((letter, blob), ('B', inst.mainline_table(TABLE_B)))

    def test_config_zero_picks_a(self):
        img = stock_boot(cfgs=((['amzn,athena-pvt', 'amzn,athena'], 0),))
        blob, letter, _, cfg, _ = inst.stock_amp_tuning(img, ['amzn,athena-pvt', 'amzn,athena'])
        self.assertEqual((letter, cfg, blob), ('A', 0, inst.mainline_table(TABLE_A)))

    def test_disagreeing_trees(self):
        img = stock_boot(cfgs=((['amzn,athena-pvt', 'amzn,athena'], 0), (['amzn,athena-evt', 'amzn,athena'], 1)))
        with self.assertRaisesRegex(Fail, 'disagree'):
            inst.stock_amp_tuning(img, ['amzn,athena-xyz', 'amzn,athena'])
        _, letter, _, _, _ = inst.stock_amp_tuning(img, ['amzn,athena-evt', 'amzn,athena'])
        self.assertEqual(letter, 'B')

    def test_entries_after_the_last_table_are_left_off(self):
        # #535: a LineageOS-era kernel puts six entry-like words after table B, where Fire OS has none.
        extra = [(0x10 + i, i) for i in range(6)]
        blob, letter, desc, _, _ = inst.stock_amp_tuning(stock_boot(last=extra), None)
        self.assertEqual((letter, blob), ('B', inst.mainline_table(TABLE_B)))
        self.assertIn('6 trailing entries', desc)

    def test_too_many_entries_after_the_table_are_not_left_off(self):
        extra = [(0x10 + i, i) for i in range(inst.MAX_TRAILING + 1)]
        with self.assertRaisesRegex(Fail, 'not known yet'):
            inst.stock_amp_tuning(stock_boot(last=extra), None)

    def test_a_known_table_is_taken_whole(self):
        blob, _, desc, _, _ = inst.stock_amp_tuning(stock_boot(), None)
        self.assertEqual(blob, inst.mainline_table(TABLE_B))
        self.assertNotIn('left off', desc)

    def test_unknown_table(self):
        inst.KNOWN_AMP_TABLES.clear()
        with self.assertRaisesRegex(Fail, 'not known yet'):
            inst.stock_amp_tuning(stock_boot(), None)

    def test_refuses_techo5_boot_as_stock(self):
        with self.assertRaisesRegex(Fail, "TECHO5's"):
            inst.stock_amp_tuning(techo5_boot(), None)


class Panel(unittest.TestCase):
    def test_boe(self):
        self.assertIn('ILI9881C', inst.check_panel(0x36, 'ili9881c_wxga_dsi_vdo_st_boe', False))
        self.assertIn('ILI9881C', inst.check_panel(0x36, None, False))
        self.assertIn('ILI9881C', inst.check_panel(None, 'ili9881c_wxga_dsi_vdo_st_boe', False))
        # The JD9365 with KD/HSD glass, tested by a user (#187), goes on by itself too.
        self.assertIn('tested on', inst.check_panel(0x31, None, False))
        self.assertIn('JD9365, KD/HSD glass', inst.check_panel(0x31, 'jd936x_wxga_dsi_vdo_athena_st_kd_hsd', False))
        # And the JD9365 with BOE glass (new) (#361).
        self.assertIn('tested on', inst.check_panel(0x35, None, False))
        self.assertIn('BOE glass (new)', inst.check_panel(0x35, 'jd936x_wxga_dsi_vdo_athena_st_boe_new', False))

    def test_others_refused(self):
        for pid, name in ((0x32, None), (0x34, 'jd936x_wxga_dsi_vdo_athena_st_boe'), (0x38, None),
                          (0x36, 'ili9881c_wxga_dsi_vdo_st_inx'), (None, None)):
            with self.assertRaisesRegex(Fail, 'kernel amazon'):
                inst.check_panel(pid, name, False)
            self.assertIn('--force-panel', inst.check_panel(pid, name, True))

    def test_untested_known(self):
        with self.assertRaisesRegex(Fail, 'JD9365, BOE glass .*not been tested'):
            inst.check_panel(0x34, 'jd936x_wxga_dsi_vdo_athena_st_boe', False)
        said = inst.check_panel(0x34, 'jd936x_wxga_dsi_vdo_athena_st_boe', True)
        self.assertIn('JD9365, BOE glass', said)
        self.assertIn('--force-panel', said)
        self.assertIn('JD9365, KD/HSD glass (new)', inst.check_panel(0x32, None, True))
        self.assertIn('ILI9881C, KD/HSD glass', inst.check_panel(0x33, 'ili9881c_wxga_dsi_vdo_st_kd_hsd', True))

    def test_which(self):
        boe_new = 'jd936x_wxga_dsi_vdo_athena_st_boe_new'
        inx = 'ili9881c_wxga_dsi_vdo_st_inx'
        self.assertEqual(inst.panel_which(0x35, None), (boe_new, None))
        self.assertEqual(inst.panel_which(None, inx), (inx, None))
        self.assertEqual(inst.panel_which(0x33, None), (None, None), 'nibble 3 is on both controllers')
        which, doubt = inst.panel_which(0x36, inx)
        self.assertEqual(which, inx, 'the kernel goes by the name')
        self.assertIn('disagree', doubt)
        which, doubt = inst.panel_which(0x36, 'some_other_dsi_panel')
        self.assertEqual(which, 'ili9881c_wxga_dsi_vdo_st_boe', 'the kernel falls back to the nibble')
        self.assertIn('does not know', doubt)
        self.assertEqual(inst.panel_which(0x3b, None), (None, None))
        self.assertEqual(inst.panel_which(None, None), (None, None))

    def test_doubt_needs_force(self):
        with self.assertRaisesRegex(Fail, 'disagree'):
            inst.check_panel(0x36, 'ili9881c_wxga_dsi_vdo_st_inx', False)
        with self.assertRaisesRegex(Fail, 'does not know'):
            inst.check_panel(0x36, 'some_other_dsi_panel', False)
        self.assertIn('--force-panel', inst.check_panel(0x36, 'some_other_dsi_panel', True))
        with self.assertRaisesRegex(Fail, '--ssh-key'):
            inst.check_panel(0x34, None, False)

    def test_same_table_as_the_kernel(self):
        src = os.path.join(os.path.dirname(os.path.abspath(__file__)),
                           'linux', 'athena', 'kernel', 'src', 'panel', 'panel-athena-select.c')
        with open(src) as f:
            rows = re.findall(r'ATHENA_(ILI|JD)\("(\w+)", (-1|0x[0-9a-f]+|\d+), "[\w-]+"\)', f.read())
        prefix = {'ILI': 'ili9881c_wxga_dsi_vdo_st_', 'JD': 'jd936x_wxga_dsi_vdo_athena_st_'}
        kernel = {prefix[ic] + name: (None if nib == '-1' else int(nib, 0)) for ic, name, nib in rows}
        self.assertEqual(kernel, {n: nib for n, (nib, _) in inst.PANELS.items()})
        self.assertEqual(rows[0][:2], ('ILI', 'boe'), "the kernel's first row is the device tree's own")


@unittest.skipUnless(BASH, 'needs a POSIX shell (Git Bash on Windows)')
class SimulatedTWRP(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix='t5-athena-test-')
        self.saved = dict(inst.KNOWN_AMP_TABLES)
        inst.KNOWN_AMP_TABLES.update(known_for_made_up())
        self.store = os.path.join(self.tmp, 'system.img')
        with open(self.store, 'wb') as f:
            f.write(store_image())
        self.boot = os.path.join(self.tmp, 'boot.img')
        with open(self.boot, 'wb') as f:
            f.write(techo5_boot())

    def tearDown(self):
        inst.KNOWN_AMP_TABLES.clear()
        inst.KNOWN_AMP_TABLES.update(self.saved)
        shutil.rmtree(self.tmp, ignore_errors=True)

    def unit(self, **kw):
        kw.setdefault('boot', stock_boot())
        return FakeTWRP(os.path.join(self.tmp, 'unit'), **kw)

    def install(self, unit, *extra, name=True):
        return run_installer(unit, list(extra), self.tmp, name=name)

    def mainline_args(self):
        return ['--image', self.store, '--boot', self.boot]

    def test_store_grown_after_written(self):
        # #192: the store is grown from TWRP once written and read back, before the boot partition
        # and the reboot; a grow that cannot be done says so and leaves it to the first boot.
        u = self.unit()
        out, err = self.install(u, *self.mainline_args())
        self.assertIsNone(err, out)
        system = next(i for i, c in enumerate(u.log) if 'of=/dev/block/mmcblk1p21' in c)
        boot = next(i for i, c in enumerate(u.log) if 'of=/dev/block/mmcblk1p20' in c)
        grow = [i for i, c in enumerate(u.log) if 'resize2fs /dev/block/mmcblk1p21' in c]
        self.assertTrue(grow and system < grow[0] < boot, u.log)
        # The simulated partition holds no real ext4: the grow is not done, and that is said.
        self.assertIn('the store was not grown here', out)
        self.assertTrue(u.rebooted)

    def has(self, u, rel):
        return os.path.exists(os.path.join(u.root, rel))

    def test_gift_install_writes_only_the_marker(self):
        u = self.unit()
        out, err = self.install(u, '--for-someone-else', *self.mainline_args(), name=False)
        self.assertIsNone(err, out)
        self.assertEqual(u.writes(), [21, 20])
        # echod's layout.StateDir is userdata/techo5/misc/techo5 here: an empty firstrun, and no name, key or Wi-Fi.
        self.assertEqual(u.get('data/techo5/misc/techo5/firstrun'), b'')
        self.assertFalse(self.has(u, 'data/techo5/misc/techo5/name'))
        self.assertFalse(self.has(u, 'data/techo5/misc/techo5/psk'))
        # a configuration with no network, and .wifi-imported so Fire OS's saved networks are not imported
        self.assertEqual(u.get('data/techo5/techo5-linux/wpa_supplicant.conf'), b'ctrl_interface=/run/wpa\nupdate_config=0\n')
        self.assertEqual(u.get('data/techo5/techo5-linux/.wifi-imported'), b'')
        self.assertFalse(os.path.exists(os.path.join(self.tmp, 'backups', 'SIMULATED', 'home-assistant.key')))
        self.assertNotIn('encryption key', out)
        self.assertIn('can be unplugged and given away as it is', out)
        self.assertIn('with nothing typed', out)

    def test_gift_install_clears_an_earlier_identity_and_networks(self):
        u = self.unit()
        out, err = self.install(u, *self.mainline_args())
        self.assertIsNone(err, out)
        self.assertTrue(self.has(u, 'data/techo5/misc/techo5/name'))
        out, err = self.install(u, '--for-someone-else', *self.mainline_args(), name=False)
        self.assertIsNone(err, out)
        self.assertFalse(self.has(u, 'data/techo5/misc/techo5/name'))
        self.assertFalse(self.has(u, 'data/techo5/misc/techo5/psk'))
        self.assertEqual(u.get('data/techo5/misc/techo5/firstrun'), b'')

    def test_usual_install_leaves_no_marker(self):
        u = self.unit()
        out, err = self.install(u, *self.mainline_args())
        self.assertIsNone(err, out)
        self.assertFalse(self.has(u, 'data/techo5/misc/techo5/firstrun'))

    def test_gift_cannot_be_combined_with_name_wifi_or_key(self):
        for extra in (['--name', 'Kitchen'], ['--wifi', 'Net'], ['--wifi-passphrase-file', 'p.txt'],
                      ['--key-file', 'k.key']):
            out, err = self.install(self.unit(), '--for-someone-else', *self.mainline_args(), *extra, name=False)
            self.assertIn('--for-someone-else', err or '', extra)
            self.assertIn(extra[0], err, extra)

    def test_let_add_writes_the_marker_and_no_key(self):
        u = self.unit()
        pub = os.path.join(self.tmp, 'id.pub')
        with open(pub, 'w') as f:
            f.write('ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample made-up\n')
        out, err = self.install(u, '--let-home-assistant-add', '--ssh-key', pub, *self.mainline_args())
        self.assertIsNone(err, out)
        # The name and SSH key as usual; the marker echod turns into a window, and no key anywhere.
        self.assertTrue(self.has(u, 'data/techo5/misc/techo5/name'))
        self.assertTrue(self.has(u, 'data/techo5/misc/techo5/ssh/authorized_keys'))
        self.assertEqual(u.get('data/techo5/misc/techo5/adopt-on-first-start'), b'')
        self.assertFalse(self.has(u, 'data/techo5/misc/techo5/psk'))
        self.assertFalse(self.has(u, 'data/techo5/misc/techo5/firstrun'))
        self.assertFalse(os.path.exists(os.path.join(self.tmp, 'backups', 'SIMULATED', 'home-assistant.key')))
        self.assertNotIn('encryption key, paste', out)
        self.assertIn('within 30 minutes', out)

    def test_let_add_removes_a_key_from_an_earlier_install(self):
        u = self.unit()
        out, err = self.install(u, *self.mainline_args())
        self.assertIsNone(err, out)
        self.assertTrue(self.has(u, 'data/techo5/misc/techo5/psk'))
        out, err = self.install(u, '--let-home-assistant-add', *self.mainline_args())
        self.assertIsNone(err, out)
        self.assertFalse(self.has(u, 'data/techo5/misc/techo5/psk'))
        self.assertEqual(u.get('data/techo5/misc/techo5/adopt-on-first-start'), b'')

    def test_usual_install_leaves_no_let_add_marker(self):
        u = self.unit()
        out, err = self.install(u, *self.mainline_args())
        self.assertIsNone(err, out)
        self.assertFalse(self.has(u, 'data/techo5/misc/techo5/adopt-on-first-start'))

    def test_let_add_cannot_be_combined_with_a_key_or_a_gift(self):
        for extra, name in ((['--key-file', 'k.key'], True), (['--for-someone-else'], False)):
            out, err = self.install(self.unit(), '--let-home-assistant-add', *self.mainline_args(), *extra, name=name)
            self.assertIn('--let-home-assistant-add', err or '', extra)
            self.assertIn(extra[0], err, extra)

    def test_mainline_install(self):
        u = self.unit()
        out, err = self.install(u, *self.mainline_args())
        self.assertIsNone(err, out)
        # Backups first, then system, then boot; nothing else written.
        self.assertEqual(u.writes(), [21, 20])
        first_write = next(i for i, c in enumerate(u.log) if 'of=/dev/block' in c)
        backup_reads = [i for i, c in enumerate(u.log) if re.search(r'dd if=/dev/block/mmcblk1p\d+ bs', c)]
        self.assertTrue(backup_reads and max(backup_reads) < first_write)
        self.assertEqual(u.changed(), [20, 21])
        folder = os.path.join(self.tmp, 'backups', 'SIMULATED', 'partitions')
        saved = sorted(os.listdir(folder))
        self.assertIn('p20-boot.img', saved)
        self.assertIn('p21-system.img', saved)
        self.assertIn('mmcblk1boot0.img', saved)
        self.assertNotIn('p22-cache.img', saved)
        self.assertNotIn('p23-userdata.img', saved)
        with open(os.path.join(folder, 'p20-boot.img'), 'rb') as f:
            self.assertEqual(hashlib.sha256(f.read()).hexdigest(), u.before[20])
        # boot holds the shipped image with the unit's table B in its slot, its id right.
        with open(self.boot, 'rb') as f:
            shipped = f.read()
        boot_now = u.part(20)[:len(shipped)]
        self.assertEqual(boot_now, inst.fill_slot(shipped, inst.mainline_table(TABLE_B)))
        self.assertEqual(inst.read_slot(boot_now), inst.mainline_table(TABLE_B))
        ksize = struct.unpack('<I', boot_now[8:12])[0]
        self.assertEqual(boot_now[576:608], ref_id(boot_now[PAGE:PAGE + ksize], b'', b'', 1))
        self.assertEqual(u.part(21)[:len(store_image())], store_image())
        self.assertEqual(u.get('data/techo5/misc/techo5/name'), b'Kitchen\n')
        self.assertTrue(u.rebooted)
        self.assertIn('p20-boot.img', out)

        # Again: the backup is kept (its boot is Fire OS's) while boot now holds TECHO5's.
        u2_before = u.snapshot()
        out, err = self.install(u, *self.mainline_args())
        self.assertIsNone(err, out)
        self.assertIn("boot now holds TECHO5's", out)
        self.assertEqual(u.snapshot(), u2_before)

    def test_dry_run_writes_nothing(self):
        u = self.unit()
        out, err = self.install(u, '--dry-run', *self.mainline_args())
        self.assertIsNone(err, out)
        self.assertEqual(u.writes(), [])
        self.assertEqual(u.changed(), [])
        self.assertIn('table B', out)
        self.assertFalse(os.path.exists(os.path.join(self.tmp, 'backups', 'SIMULATED', 'partitions')))

    def test_mmcblk0(self):
        u = self.unit(mmc='mmcblk0')
        out, err = self.install(u, *self.mainline_args())
        self.assertIsNone(err, out)
        self.assertEqual(u.changed(), [20, 21])

    def test_other_panel_refused(self):
        for kw in ({'cmdline': 'jd936x_id=0x32', 'lk_panel': 'jd936x_wxga_dsi_vdo_athena_st_kd_hsd_new'},
                   {'cmdline': '', 'lk_panel': None}):
            u = self.unit(**kw)
            out, err = self.install(u, *self.mainline_args())
            self.assertIn('--kernel amazon', err or '')
            self.assertEqual(u.changed(), [])
            self.assertFalse(any('dd if=' in c for c in u.log), 'nothing read before the panel check')
            shutil.rmtree(os.path.join(self.tmp, 'unit'))
        u = self.unit(cmdline='jd936x_id=0x32', lk_panel=None)
        out, err = self.install(u, '--force-panel', '--dry-run', *self.mainline_args())
        self.assertIsNone(err, out)
        self.assertIn('--force-panel', out)

    def test_techo5_boot_without_stock_backup(self):
        filled = inst.fill_slot(techo5_boot(), inst.mainline_table(TABLE_B))
        u = self.unit(boot=filled)
        out, err = self.install(u, *self.mainline_args())
        self.assertIn('--stock-boot', err or '')
        self.assertEqual(u.writes(), [])
        stock = os.path.join(self.tmp, 'stock-boot.img')
        with open(stock, 'wb') as f:
            f.write(stock_boot())
        out, err = self.install(u, '--stock-boot', stock, *self.mainline_args())
        self.assertIsNone(err, out)
        self.assertEqual(u.writes(), [21, 20])
        # The backup was made with TECHO5 on boot: said plainly, and no restore lines that would not
        # bring Fire OS back.
        self.assertIn('NOT a Fire OS backup', out)
        self.assertNotIn('adb exec-in', out)

    def test_unknown_table_stops_before_writing(self):
        inst.KNOWN_AMP_TABLES.clear()
        u = self.unit()
        out, err = self.install(u, *self.mainline_args())
        self.assertIn('not known yet', err or '')
        self.assertEqual(u.writes(), [])
        self.assertEqual(u.changed(), [])

    def test_live_speaker_config_disagrees(self):
        u = self.unit(live_cfg=0)
        out, err = self.install(u, *self.mainline_args())
        self.assertIn('not guessing', err or '')
        self.assertEqual(u.writes(), [])

    def test_shipped_boot_already_filled(self):
        with open(self.boot, 'wb') as f:
            f.write(inst.fill_slot(techo5_boot(), b'\x01\x02'))
        u = self.unit()
        out, err = self.install(u, *self.mainline_args())
        self.assertIn('already filled', err or '')
        self.assertEqual(u.writes(), [])

    def test_amazon_kernel(self):
        u = self.unit(cmdline='jd936x_id=0x31', lk_panel=None)  # any screen
        out, err = self.install(u, '--kernel', 'amazon', '--image', self.store)
        self.assertIsNone(err, out)
        self.assertEqual(u.writes(), [21])
        self.assertEqual(u.changed(), [21])

    def test_amazon_kernel_refused_over_techo5_boot(self):
        u = self.unit(boot=inst.fill_slot(techo5_boot(), inst.mainline_table(TABLE_B)))
        out, err = self.install(u, '--kernel', 'amazon', '--image', self.store)
        self.assertIn("Amazon's kernel on boot", err or '')
        self.assertEqual(u.writes(), [])

    def test_wrong_partition_table(self):
        u = self.unit()
        u.put('sys/class/block/mmcblk1p3/uevent', 'PARTNAME=frp\n')
        out, err = self.install(u, *self.mainline_args())
        self.assertIn('saiyaku-athena', err or '')
        self.assertEqual(u.writes(), [])

    def test_fire_os_backup_gets_restore_lines(self):
        u = self.unit()
        out, err = self.install(u, *self.mainline_args())
        self.assertIsNone(err, out)
        self.assertNotIn('NOT a Fire OS backup', out)
        self.assertIn('adb exec-in', out)

    def test_settings_pushes_wait_for_userdata(self):
        u = self.unit()
        pub = os.path.join(self.tmp, 'id.pub')
        with open(pub, 'w') as f:
            f.write('ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample made-up\n')
        out, err = self.install(u, '--ssh-key', pub, *self.mainline_args())
        self.assertIsNone(err, out)
        settings = {r: f for r, f in u.readies.items() if r.startswith('/data/')}
        self.assertEqual(len(settings), 4, settings)  # name, psk, authorized_keys, state.json
        for remote, ready in settings.items():
            self.assertIsNotNone(ready, remote)
            self.assertTrue(ready(), remote)

    def test_a_missing_ssh_key_file_is_said_plainly(self):
        missing = os.path.join(self.tmp, 'no-such.pub')
        out, err = self.install(self.unit(), '--ssh-key', missing, *self.mainline_args())
        self.assertIn('nothing at %s' % missing, str(err))

    def test_wifi_added_to_saved_networks(self):
        u = self.unit()
        conf = 'data/techo5/techo5-linux/wpa_supplicant.conf'
        home = 'Home'.encode().hex()
        u.put(conf, 'ctrl_interface=/run/wpa\nupdate_config=0\n'
                    'network={\n\tssid=%s\n\tscan_ssid=1\n\tpsk=%s\n}\n'
                    'network={\n\tssid="Home"\n\tpsk="an old one"\n}\n'
                    'network={\n\tssid=%s\n\tscan_ssid=1\n\tpsk=%s\n}\n' % ('aa' * 4, 'bb' * 32, home, 'cc' * 32))
        passfile = os.path.join(self.tmp, 'pass.txt')
        with open(passfile, 'wb') as f:
            f.write(b'\xef\xbb\xbfcorrect horse\r\n')  # as Notepad saves it
        out, err = self.install(u, '--wifi', 'Home', '--wifi-passphrase-file', passfile, *self.mainline_args())
        self.assertIsNone(err, out)
        got = u.get(conf).decode()
        want_psk = hashlib.pbkdf2_hmac('sha1', b'correct horse', b'Home', 4096, 32).hex()
        self.assertEqual(got, 'ctrl_interface=/run/wpa\nupdate_config=0\n'
                              'network={\n\tssid=%s\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=2\n}\n'
                              'network={\n\tssid=%s\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=1\n}\n'
                              % (home, want_psk, 'aa' * 4, 'bb' * 32))

    def test_nothing_unmounted_before_confirm(self):
        u = self.unit()
        u.put('proc/mounts', u.get('proc/mounts').decode() + '%s/dev/block/mmcblk1p21 /system_root ext4 ro 0 0\n'
              % u.sh_root)
        asked = []

        def no(force, lines):
            asked.append(list(u.log))
            raise Fail('not confirmed')
        saved, inst.confirm = inst.confirm, no
        try:
            out, err = self.install(u, *self.mainline_args())
        finally:
            inst.confirm = saved
        self.assertEqual(err, 'not confirmed')
        self.assertFalse(any('umount' in c or 'mount -' in c for c in asked[0]), asked[0])
        self.assertIn('unmounted once you confirm', out)
        self.assertEqual(u.changed(), [])

    def test_readback_mismatch_twice_stops(self):
        u = self.unit()
        real_sh = u.sh
        u.sh = lambda cmd: '0' * 64 + '  -' if 'drop_caches' in cmd and 'p21' in cmd else real_sh(cmd)
        out, err = self.install(u, *self.mainline_args())
        self.assertIn('did not read back as written, twice', err or '')
        self.assertEqual(u.writes(), [21, 21])  # system twice, boot never
        self.assertNotIn(20, u.changed())
        self.assertFalse(u.rebooted)
        self.assertIn('try 1 of 2', out)

    def test_readback_mismatch_once_retries(self):
        u = self.unit()
        real_sh = u.sh
        bad = [1]

        def sh(cmd):
            if 'drop_caches' in cmd and 'p21' in cmd and bad:
                bad.pop()
                return '0' * 64 + '  -'
            return real_sh(cmd)
        u.sh = sh
        out, err = self.install(u, *self.mainline_args())
        self.assertIsNone(err, out)
        self.assertEqual(u.writes(), [21, 21, 20])
        self.assertIn('second try', out)


# ------------------------------------------------------------------------------------------ the boot layer

def arm64_payload(text, size=6000):
    """An arm64 Image as far as the packer and the checks look: its header, then text and filler."""
    img = bytearray(64)
    img[0x38:0x3c] = b'ARM\x64'
    return bytes(img) + text.encode() + b'\0' + bytes((i * 7) & 0xff for i in range(size))


def shipped_kernel():
    """A made-up release boot image shaped as pack.py makes it: Image.gz, then a DTB holding the empty
    tuning slot, then a ramdisk; its id right. pack-uboot.py takes it apart as it would a real one."""
    dtb = fdt({'compatible': 'amazon,athena', 'sound': {'compatible': 'ti,tas5805m',
                                                         'techo5,dsp-config': empty_slot()}})
    return boot_image(gzip.compress(arm64_payload('Linux version 6.18.56-techo5-athena'), mtime=0) + dtb,
                      ramdisk=b'\x1f\x8b firmware' * 100)


def uboot_bin(marker=inst.UBOOT_MARKER):
    return arm64_payload('U-Boot 2026.10 ' + marker.decode())


def ref_record(raw):
    """The record as the SPEC lays it out, decoded here apart from the installer's code."""
    assert raw[4:8] == b'BCAB' and raw[8] == 1 and raw[9] & 7 == 2, raw[:12].hex()
    assert struct.unpack('<I', raw[28:32])[0] == zlib.crc32(raw[:28]) & 0xffffffff
    assert not any(raw[20:28])
    return raw[0:2].decode(), {s: (raw[12 + 2 * i] & 15, (raw[12 + 2 * i] >> 4) & 7, raw[12 + 2 * i] >> 7)
                               for i, s in enumerate('ab')}


class StoreTWRP(FakeTWRP):
    """The simulated unit with its store: the store's files are a folder that stands for system mounted at
    /tmp/t5-store (mount succeeds for that one only, and is logged)."""

    STORE = 'tmp/t5-store'

    def prelude(self):
        return super().prelude() + (
            'mount() { case "$*" in *t5-store*) echo "mount $*" >> %s/mounts.log; return 0;; esac; return 1; }\n'
            % self.sh_root)

    def store(self, rel, content):
        self.put(self.STORE + '/' + rel, content)

    def stored(self, rel):
        return self.get(self.STORE + '/' + rel)


class BootLayer(unittest.TestCase):
    """--boot-layer and --boot-layer-off on a simulated unit that runs TECHO5's kernel and store."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix='t5-athena-bl-')
        self.saved = dict(inst.KNOWN_AMP_TABLES)
        inst.KNOWN_AMP_TABLES.update(known_for_made_up())
        self.table = inst.mainline_table(TABLE_B)
        self.shipped = shipped_kernel()
        self.kernel_now = inst.fill_slot(self.shipped, self.table)
        self.boot = os.path.join(self.tmp, 'boot.img')
        self.uboot = os.path.join(self.tmp, 'u-boot.bin')
        with open(self.boot, 'wb') as f:
            f.write(self.shipped)
        with open(self.uboot, 'wb') as f:
            f.write(uboot_bin())

    def tearDown(self):
        inst.KNOWN_AMP_TABLES.clear()
        inst.KNOWN_AMP_TABLES.update(self.saved)
        shutil.rmtree(self.tmp, ignore_errors=True)

    def unit(self, b='aware', a_state='good', b_state='good', init=True, misc=None, args=None):
        """A unit on TECHO5: slot a runs (a release with its own kernel), slot b as asked: aware (a
        release that knows the boot layer, without a kernel of its own), old (one that does not), or
        None (empty)."""
        u = StoreTWRP(os.path.join(self.tmp, 'unit'), boot=self.kernel_now,
                      sizes={**SIZES, 6: 64 << 10, 20: 4 << 20})
        u.put('dev/block/mmcblk1p6', misc if misc is not None else b'\0' * (64 << 10))
        u.store('.techo5-store', 'board=athena\n')
        u.store('active', 'a\n')
        u.store('init', '#!/bin/sh\nAB_SLOT=$(t5_ab_slot)\n' if init else '#!/bin/sh\nslotctl next\n')
        u.store('lib/techo5-lib.sh', 't5_ab_slot() { :; }\nt5_watchdog() { :; }\n' if init else 't5_log() { :; }\n')
        u.store('usr/local/sbin/bootctl', '#!/bin/sh\n')
        u.store('slots/a.state', a_state + '\n')
        u.store('slots/a/etc/techo5/boot.sh', 'if t5_boot_layer; then :; fi\n')
        u.store('slots/a/etc/techo5-release', 'techo5 rootfs v1.5.0 built 2026-10-28 12:00 UTC\n')
        u.store('slots/a/' + inst.SLOT_KERNEL, self.shipped)
        if args:
            u.store('slots/a/' + inst.HDR_ARGS, args + '\n')
        if b:
            u.store('slots/b.state', b_state + '\n')
            u.store('slots/b/etc/techo5/boot.sh', 'if t5_boot_layer; then :; fi\n' if b == 'aware' else 'echo old\n')
            u.store('slots/b/etc/techo5-release', 'techo5 rootfs v1.4.9 built 2026-09-02 08:00 UTC\n')
        u.before = u.snapshot()
        return u

    def run_layer(self, u, *extra):
        return run_installer(u, list(extra), self.tmp)

    def layer_args(self):
        return ['--boot-layer', '--uboot', self.uboot, '--boot', self.boot]

    def index(self, u, pattern, last=False):
        hits = [i for i, c in enumerate(u.log) if re.search(pattern, c)]
        self.assertTrue(hits, 'no command matching %s in\n%s' % (pattern, '\n'.join(u.log)))
        return hits[-1] if last else hits[0]

    def test_steps_in_order(self):
        u = self.unit()
        out, err = self.run_layer(u, *self.layer_args())
        self.assertIsNone(err, out)
        # Only misc (the record) and boot (U-Boot) are written, in that order; the store's files change
        # through its mount, between the two.
        self.assertEqual(u.writes(), [6, 20])
        self.assertEqual(u.changed(), [6, 20])
        backup = self.index(u, r'dd if=/dev/block/mmcblk1p6 bs=1048576', last=True)
        record = self.index(u, r'of=/dev/block/mmcblk1p6 ')
        slots = self.index(u, r'ln -f .*t5-store/slots/a/boot/boot\.img')
        boot = self.index(u, r'of=/dev/block/mmcblk1p20 ')
        # boot is read when the unit is checked, and saved again with misc once the install is confirmed.
        self.assertGreaterEqual(len([i for i, c in enumerate(u.log)
                                     if i < backup and 'dd if=/dev/block/mmcblk1p20 bs=1048576' in c]), 2)
        self.assertTrue(backup < record < slots < boot, (backup, record, slots, boot))
        self.assertIn('-o rw,noatime', u.get('mounts.log').decode())

        # The backup: boot and misc as they were.
        folder = os.path.join(self.tmp, 'backups', 'SIMULATED', 'boot-layer')
        with open(os.path.join(folder, 'p20-boot.img'), 'rb') as f:
            self.assertEqual(hashlib.sha256(f.read()).hexdigest(), u.before[20])
        with open(os.path.join(folder, 'p6-misc.img'), 'rb') as f:
            self.assertEqual(hashlib.sha256(f.read()).hexdigest(), u.before[6])

        # The record: slot a (running) good and first, slot b good; nothing else in misc changed.
        misc = u.part(6)
        last, slots_ = ref_record(misc[2048:2080])
        self.assertEqual(last, '_a')
        self.assertEqual(slots_, {'a': (15, 3, 1), 'b': (14, 3, 1)})
        self.assertFalse(any(misc[:2048]) or any(misc[2080:]))

        # Each slot's kernel: a's own (linked, as slotctl links it), b the kernel the unit ran.
        a_img = os.path.join(u.root, StoreTWRP.STORE, 'slots/a/boot/boot.img')
        self.assertEqual(u.stored('slots/a/boot/boot.img'), self.shipped)
        self.assertEqual(os.stat(a_img).st_ino,
                         os.stat(os.path.join(u.root, StoreTWRP.STORE, 'slots/a', inst.SLOT_KERNEL)).st_ino)
        self.assertEqual(u.stored('slots/b/boot/boot.img'), self.kernel_now)
        self.assertEqual(u.stored('slots/a/boot/label'), b'28 Oct 2026\n')
        self.assertEqual(u.stored('slots/b/boot/label'), b'2 Sep 2026\n')

        # boot: U-Boot in the shipped image's shape, the unit's tuning in its slot, the id right.
        now = u.part(20)
        img = inst.BootImage(now)
        self.assertTrue(inst.is_techo5_uboot(now))
        self.assertFalse(inst.is_techo5_boot(now))
        self.assertEqual(inst.read_slot(now), self.table)
        self.assertEqual(img.stored_id(), img.computed_id())
        self.assertEqual(now[64:576], self.shipped[64:576])  # the header command line
        self.assertEqual(img.ramdisk(), inst.BootImage(self.shipped).ramdisk())
        self.assertGreaterEqual(img.kernel_size, 0x210000)  # the 2 MB rule
        self.assertTrue(u.rebooted)
        self.assertIn('--boot-layer-off', out)

    def test_old_release_in_the_other_slot_is_marked_bad(self):
        u = self.unit(b='old')
        out, err = self.run_layer(u, *self.layer_args())
        self.assertIsNone(err, out)
        self.assertEqual(ref_record(u.part(6)[2048:2080])[1], {'a': (15, 3, 1), 'b': (0, 0, 0)})
        self.assertIn('does not know the boot layer', out)

    def test_other_slot_on_trial_keeps_its_tries(self):
        u = self.unit(b_state='trial 2')
        out, err = self.run_layer(u, *self.layer_args())
        self.assertIsNone(err, out)
        self.assertEqual(ref_record(u.part(6)[2048:2080])[1], {'a': (15, 3, 1), 'b': (14, 2, 0)})

    def test_one_slot(self):
        u = self.unit(b=None)
        out, err = self.run_layer(u, *self.layer_args())
        self.assertIsNone(err, out)
        self.assertEqual(ref_record(u.part(6)[2048:2080])[1], {'a': (15, 3, 1), 'b': (0, 0, 0)})
        self.assertFalse(os.path.exists(os.path.join(u.root, StoreTWRP.STORE, 'slots/b')))

    def test_header_args(self):
        # A rootfs asking for words in its header command line gets a copy with them, the store's GPT GUID in.
        u = self.unit(args='root=PARTUUID=@STORE_PARTUUID@ rootwait')
        gpt = bytearray(512 * 34)
        gpt[512:520] = b'EFI PART'
        struct.pack_into('<QII', gpt, 512 + 72, 2, 128, 128)
        at = 2 * 512 + 20 * 128
        gpt[at + 16:at + 32] = bytes.fromhex('33221100554477668899aabbccddeeff')
        u.put('dev/block/mmcblk1', bytes(gpt))
        out, err = self.run_layer(u, *self.layer_args())
        self.assertIsNone(err, out)
        img = u.stored('slots/a/boot/boot.img')
        self.assertIn(b' root=PARTUUID=00112233-4455-6677-8899-aabbccddeeff rootwait\0', img[64:576])
        self.assertEqual(img[576:], self.shipped[576:])
        self.assertEqual(u.stored('slots/a/' + inst.SLOT_KERNEL), self.shipped)

    def test_refusals_write_nothing(self):
        cases = [
            (dict(init=False), "store's /init does not know the boot layer"),
            (dict(a_state='trial 2'), 'not good: let it commit'),
            (dict(misc=b'\0' * 2048 + b'someone else' + b'\0' * (62 << 10)), 'not an A/B record'),
        ]
        for kw, want in cases:
            u = self.unit(**kw)
            out, err = self.run_layer(u, *self.layer_args())
            self.assertIn(want, err or '', out)
            self.assertEqual(u.writes(), [], kw)
            self.assertEqual(u.changed(), [], kw)
            self.assertFalse(os.path.exists(os.path.join(u.root, StoreTWRP.STORE, 'slots/a/boot')), kw)
            shutil.rmtree(u.root)

    def test_refuses_amazon_kernel_and_a_uboot_without_marker(self):
        u = self.unit()
        u.put('dev/block/mmcblk1p20', stock_boot().ljust(4 << 20, b'\0'))
        out, err = self.run_layer(u, *self.layer_args())
        self.assertIn("holds Amazon's kernel", err or '', out)
        shutil.rmtree(u.root)
        u = self.unit()
        with open(self.uboot, 'wb') as f:
            f.write(uboot_bin(b'abboot-echo-show-8-gen2-self'))
        out, err = self.run_layer(u, *self.layer_args())
        self.assertIn("not TECHO5's athena U-Boot", err or '', out)
        self.assertEqual(u.writes(), [])

    def test_dry_run_writes_nothing(self):
        u = self.unit()
        out, err = self.run_layer(u, '--dry-run', *self.layer_args())
        self.assertIsNone(err, out)
        self.assertEqual(u.writes(), [])
        self.assertEqual(u.changed(), [])
        self.assertNotIn('-o rw', u.get('mounts.log').decode())
        self.assertIn('slot a good (priority 15), slot b good (priority 14)', out)

    def test_again_and_the_way_back(self):
        u = self.unit()
        out, err = self.run_layer(u, *self.layer_args())
        self.assertIsNone(err, out)
        # Again: already on the boot layer.
        out, err = self.run_layer(u, *self.layer_args())
        self.assertIn('already holds', err or '', out)
        # A normal install stops at U-Boot (the guard), and writes nothing.
        store = os.path.join(self.tmp, 'system.img')
        with open(store, 'wb') as f:
            f.write(store_image())
        n = len(u.log)
        out, err = self.run_layer(u, '--image', store, '--boot', self.boot)
        self.assertIn("holds TECHO5's U-Boot", err or '', out)
        self.assertNotIn('of=/dev/block', ' '.join(u.log[n:]))
        # The way back: the kernel saved before, the record cleared.
        n = len(u.log)
        out, err = self.run_layer(u, '--boot-layer-off')
        self.assertIsNone(err, out)
        self.assertEqual(hashlib.sha256(u.part(20)).hexdigest(), u.before[20])
        self.assertEqual(hashlib.sha256(u.part(6)).hexdigest(), u.before[6])
        writes = [int(m.group(1)) for c in u.log[n:] for m in [re.search(r'of=/dev/block/mmcblk\dp(\d+)', c)] if m]
        self.assertEqual(writes, [20, 6])
        out, err = self.run_layer(u, '--boot-layer-off')
        self.assertIn('not on the boot layer', err or '', out)

    def test_replace_uboot_clears_the_record(self):
        u = self.unit()
        out, err = self.run_layer(u, *self.layer_args())
        self.assertIsNone(err, out)
        store = os.path.join(self.tmp, 'system.img')
        with open(store, 'wb') as f:
            f.write(store_image())
        # The amp tuning of a fresh install comes from Fire OS's boot, as always.
        out, err = self.run_layer(u, '--replace-uboot', '--image', store, '--boot', self.boot,
                                  '--stock-boot', self.write_stock())
        self.assertIsNone(err, out)
        self.assertFalse(inst.is_techo5_uboot(u.part(20)))
        self.assertEqual(inst.read_slot(u.part(20)[:len(self.shipped)]), self.table)
        self.assertFalse(any(u.part(6)[2048:2080]))
        self.assertIn('record cleared', out)

    def write_stock(self):
        path = os.path.join(self.tmp, 'stock.img')
        with open(path, 'wb') as f:
            f.write(stock_boot())
        return path

    def test_without_the_flag_nothing_of_it_runs(self):
        # A normal install on the same unit: system and boot written, misc and the store's files never.
        u = self.unit()
        store = os.path.join(self.tmp, 'system.img')
        with open(store, 'wb') as f:
            f.write(store_image())
        out, err = self.run_layer(u, '--image', store, '--boot', self.boot, '--stock-boot', self.write_stock())
        self.assertIsNone(err, out)
        self.assertEqual(u.writes(), [21, 20])
        self.assertEqual(u.changed(), [21])  # boot gets the same kernel and tuning it holds
        self.assertFalse(any('t5-store' in c or 'of=/dev/block/mmcblk1p6' in c for c in u.log), u.log)
        self.assertFalse(os.path.exists(os.path.join(u.root, 'mounts.log')))

    def test_options_that_do_not_go_together(self):
        u = self.unit()
        for args, want in ((['--boot-layer', '--image', self.boot], 'write boot and misc only'),
                           (['--boot-layer', '--uboot', self.uboot], 'give both --uboot and --boot'),
                           (['--uboot', self.uboot, '--boot', self.boot], '--uboot goes with --boot-layer'),
                           (['--boot-layer', '--boot-layer-off'], 'not both')):
            out, err = self.run_layer(u, *args)
            self.assertIn(want, err or '', args)
        self.assertEqual(u.writes(), [])


class ABRecord(unittest.TestCase):
    def test_as_bootctl_leaves_it(self):
        # bootctl init, set-active a, mark-good a; b good: a 15/3/good, b 14/3/good, last a.
        rec = inst.ab_record('a', {'a': 'good', 'b': 'good'})
        self.assertEqual(ref_record(rec), ('_a', {'a': (15, 3, 1), 'b': (14, 3, 1)}))
        self.assertEqual(ref_record(inst.ab_record('b', {'a': 'bad', 'b': 'good'})),
                         ('_b', {'a': (0, 0, 0), 'b': (15, 3, 1)}))
        self.assertEqual(ref_record(inst.ab_record('a', {'a': 'good', 'b': 'trial 0'}))[1]['b'], (0, 0, 0))
        self.assertEqual(inst.ab_decode(rec), {'last': 'a', 'a': (15, 3, 1), 'b': (14, 3, 1)})

    def test_area(self):
        self.assertTrue(inst.area_free(bytes(2048)))
        self.assertTrue(inst.area_free(inst.ab_record('a', {}) + bytes(2016)))
        bad = bytearray(inst.ab_record('a', {}) + bytes(2016))
        bad[12] ^= 1
        self.assertFalse(inst.area_free(bytes(bad)))
        self.assertFalse(inst.area_free(bytes(100) + b'x' + bytes(1947)))

    def test_label(self):
        self.assertEqual(inst.slot_label('techo5 rootfs v1.5.0 built 2026-01-05 10:00 UTC'), '5 Jan 2026')
        self.assertIsNone(inst.slot_label('techo5 rootfs dev'))
        self.assertIsNone(inst.slot_label(None))


class TargetCheck(unittest.TestCase):
    """target_ok, the check run right before every write."""

    class Answers:
        def __init__(self, out):
            self.out = out

        def sh(self, cmd):
            return self.out

    PARTS = {21: ('system', 4 << 20), 20: ('boot', 2 << 20), 23: ('userdata', 64 << 10)}

    def setUp(self):
        self.mmc, inst.MMC = inst.MMC, 'mmcblk1'

    def tearDown(self):
        inst.MMC = self.mmc

    def test_the_partition(self):
        a = self.Answers('BLOCK\n/dev/block/mmcblk1p21\nsystem')
        self.assertEqual(inst.target_ok(a, self.PARTS, 21), 4 << 20)

    def test_link_to_another_node(self):
        # The node is a link: readlink -f names where it really goes.
        for out in ('BLOCK\n/dev/block/mmcblk1p23\nsystem', 'BLOCK\n/dev/block/mmcblk1p3\nsystem',
                    '\n/dev/null\nsystem', 'BLOCK\n/dev/block/mmcblk1p21\nuserdata', 'BLOCK'):
            with self.assertRaisesRegex(Fail, 'refusing to write'):
                inst.target_ok(self.Answers(out), self.PARTS, 21)

    def test_never_other_partitions(self):
        with self.assertRaisesRegex(Fail, 'refusing to write'):
            inst.target_ok(self.Answers('BLOCK\n/dev/block/mmcblk1p23\nuserdata'), self.PARTS, 23)

    def test_symlinked_node_on_the_simulated_unit(self):
        tmp = tempfile.mkdtemp(prefix='t5-athena-link-')
        try:
            u = FakeTWRP(os.path.join(tmp, 'unit'), boot=stock_boot())
            node = os.path.join(u.root, 'dev', 'block', 'mmcblk1p21')
            os.remove(node)
            try:
                os.symlink(os.path.join(u.root, 'dev', 'block', 'mmcblk1p23'), node)
            except (OSError, NotImplementedError) as e:
                self.skipTest('no symlinks here: %s' % e)
            with self.assertRaisesRegex(Fail, 'refusing to write'):
                inst.target_ok(u, {21: ('system', 4 << 20)}, 21)
        finally:
            shutil.rmtree(tmp, ignore_errors=True)


class MergeWifi(unittest.TestCase):
    NEW = ('4e6577', 'ab' * 32)

    def test_no_configuration(self):
        for existing in (None, '', '\n'):
            self.assertEqual(inst.merge_wifi(existing, *self.NEW), inst.WIFI_CONF % self.NEW)

    def test_header_only(self):
        self.assertEqual(inst.merge_wifi('ctrl_interface=/run/wpa\nupdate_config=0', *self.NEW),
                         inst.WIFI_CONF % self.NEW)

    def test_keeps_others_replaces_same_name(self):
        existing = ('ctrl_interface=/run/wpa\r\nupdate_config=0\r\nnetwork={\r\n\tssid="New"\r\n\tpsk="x"\r\n}\r\n'
                    'network={\n\tssid=4f6c64\n\tkey_mgmt=NONE\n}\nnetwork={\n\tssid=4E6577\n\tpsk=%s\n}' % ('cd' * 32))
        self.assertEqual(inst.merge_wifi(existing, *self.NEW),
                         'ctrl_interface=/run/wpa\nupdate_config=0\n'
                         'network={\n\tssid=4e6577\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=2\n}\n'
                         'network={\n\tssid=4f6c64\n\tkey_mgmt=NONE\n\tpriority=1\n}\n' % ('ab' * 32))

    def test_indented_braces(self):
        # An indented closing brace still closes its block: the next block is not swallowed with it.
        existing = ('ctrl_interface=/run/wpa\n  network={\n\tssid="New"\n\tpsk="x"\n\t}\n'
                    'network={\n\tssid="Other"\n\tpsk="y"\n  }\n')
        self.assertEqual(inst.merge_wifi(existing, *self.NEW),
                         'ctrl_interface=/run/wpa\n'
                         'network={\n\tssid=4e6577\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=2\n}\n'
                         'network={\n\tssid="Other"\n\tpsk="y"\n\tpriority=1\n  }\n' % ('ab' * 32))

    def test_first_of_two_same_name(self):
        existing = ('# saved by hand\nnetwork={\n\tssid=4e6577\n\tpsk="old"\n}\n'
                    'network={\n\tssid="Next"\n\tkey_mgmt=NONE\n}\n')
        self.assertEqual(inst.merge_wifi(existing, *self.NEW),
                         '# saved by hand\n'
                         'network={\n\tssid=4e6577\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=2\n}\n'
                         'network={\n\tssid="Next"\n\tkey_mgmt=NONE\n\tpriority=1\n}\n' % ('ab' * 32))

    def test_p_ssid(self):
        for ssid in ('P"New"', 'P"N\\x65w"', 'P"\\x4e\\x65\\x77"'):
            existing = 'update_config=0\nnetwork={\n\tssid=%s\n\tpsk="old"\n}\n' % ssid
            self.assertEqual(inst.merge_wifi(existing, *self.NEW), 'update_config=0\n'
                             'network={\n\tssid=4e6577\n\tscan_ssid=1\n\tpsk=%s\n}\n' % ('ab' * 32), ssid)
        self.assertEqual(inst.wifi_ssid_hex(['\tssid=P"a\\tb\\\\"']), b'a\tb\\'.hex())
        self.assertEqual(inst.wifi_ssid_hex(['\tssid="a"b"']), b'a"b'.hex())

    def test_only_block_removed_leaves_no_blank_line(self):
        existing = 'ctrl_interface=/run/wpa\nupdate_config=0\n\nnetwork={\n\tssid="New"\n\tpsk="x"\n}\n\n'
        self.assertEqual(inst.merge_wifi(existing, *self.NEW), inst.WIFI_CONF % self.NEW)

    def test_new_network_outranks_existing_prioritized_networks(self):
        # Re-installing with --wifi on a unit that already has 2+ saved networks (with descending
        # priorities from echod) puts the installer's network first at the highest priority and
        # renumbers the rest cleanly without duplicating priority lines.
        existing = ('ctrl_interface=/run/wpa\nupdate_config=0\n'
                    'network={\n\tssid=4f6c6431\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=2\n}\n'
                    'network={\n\tssid=4f6c6432\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=1\n}\n'
                    % ('11' * 32, '22' * 32))
        self.assertEqual(inst.merge_wifi(existing, *self.NEW),
                         'ctrl_interface=/run/wpa\nupdate_config=0\n'
                         'network={\n\tssid=4e6577\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=3\n}\n'
                         'network={\n\tssid=4f6c6431\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=2\n}\n'
                         'network={\n\tssid=4f6c6432\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=1\n}\n'
                         % ('ab' * 32, '11' * 32, '22' * 32))

    def test_updating_existing_network_keeps_it_at_highest_priority(self):
        # Re-running --wifi for an existing SSID with a new passphrase promotes it to top priority
        # instead of leaving it at priority 0 below the older networks; replacing the only saved
        # network drops any stale priority line.
        existing = ('ctrl_interface=/run/wpa\nupdate_config=0\n'
                    'network={\n\tssid=4f6c6431\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=3\n}\n'
                    'network={\n\tssid=4e6577\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=2\n}\n'
                    'network={\n\tssid=4f6c6432\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=1\n}\n'
                    % ('11' * 32, 'cd' * 32, '22' * 32))
        self.assertEqual(inst.merge_wifi(existing, *self.NEW),
                         'ctrl_interface=/run/wpa\nupdate_config=0\n'
                         'network={\n\tssid=4e6577\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=3\n}\n'
                         'network={\n\tssid=4f6c6431\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=2\n}\n'
                         'network={\n\tssid=4f6c6432\n\tscan_ssid=1\n\tpsk=%s\n\tpriority=1\n}\n'
                         % ('ab' * 32, '11' * 32, '22' * 32))

        stale_single = ('ctrl_interface=/run/wpa\nupdate_config=0\n'
                        'network={\n\tssid=4e6577\n\tscan_ssid=1\n\tpsk=%s\n\tpriority = 2\n}\n' % ('cd' * 32))
        self.assertEqual(inst.merge_wifi(stale_single, *self.NEW), inst.WIFI_CONF % self.NEW)


STOCK = [p for p in os.environ.get('TECHO5_STOCK_BOOTS', '').split(os.pathsep) if p]


@unittest.skipUnless(STOCK, 'set TECHO5_STOCK_BOOTS to Fire OS boot images to check the extraction on them')
class RealStockBoot(unittest.TestCase):
    """Fire OS 7080's boot image, read in place."""

    def test_extraction(self):
        ref = os.environ.get('TECHO5_DSP_REF')
        for path in STOCK:
            with open(path, 'rb') as f:
                data = f.read()
            img = inst.BootImage(data, path)
            self.assertEqual(img.computed_id(), img.stored_id(), 'the header id method on Amazon\'s image')
            hashes = {hashlib.sha256(inst.mainline_table(t)).hexdigest()
                      for _, t in inst.amp_tables(inst.kernel_image(img.kernel()))}
            self.assertEqual(hashes, set(inst.KNOWN_AMP_TABLES), path)
            blob, letter, _, cfg, _ = inst.stock_amp_tuning(
                data, ['amzn,athena-pvt', 'amzn,athena-dvt', 'amzn,athena'], path)
            self.assertEqual((letter, cfg), ('B', 1))
            blob2, letter2, _, _, _ = inst.stock_amp_tuning(data, None, path)
            self.assertEqual((blob2, letter2), (blob, letter))
            if ref:
                with open(ref, 'rb') as f:
                    self.assertEqual(blob, f.read(), 'table B as the mainline blob')
            filled = inst.fill_slot(techo5_boot(), blob)
            self.assertEqual(inst.read_slot(filled), blob)



class LKLogo(unittest.TestCase):
    """put_logo on a made-up LK: the shipped slot is checked by its own sha, so these use a synthetic
    LK and logo of the real sizes, with the module's hashes pointed at them."""

    class FakeLK:
        def __init__(self, lk, logo_path, flip=False, dd_fails=False, link=False):
            self.lk = bytearray(lk)
            self.files = {}
            self.flip = flip            # the flash reads back one byte wrong after the logo write
            self.dd_fails = dd_fails
            self.link = link
            self.writes = 0

        def sh(self, cmd):
            d = inst.dev(inst.LK)
            if cmd.startswith('[ -b %s ]' % d):
                return '' if self.link else 'yes'
            if 'drop_caches' in cmd and 'sha256sum %s' % d in cmd:
                return hashlib.sha256(bytes(self.lk)).hexdigest() + '  ' + d
            m = re.match(r'sha256sum (\S+)$', cmd)
            if m:
                return hashlib.sha256(self.files[m.group(1)]).hexdigest() + '  ' + m.group(1)
            m = re.match(r'dd if=(\S+) of=%s bs=1 seek=(\d+) count=(\d+) && echo (\S+)' % re.escape(d), cmd)
            assert 'conv=' not in cmd, 'TWRP dd refuses conv=: %r' % cmd
            if m:
                if self.dd_fails:
                    return 'dd: write error'
                src, at, n = self.files[m.group(1)], int(m.group(2)), int(m.group(3))
                self.lk[at:at + n] = src[:n]
                if self.flip:
                    self.lk[at] ^= 1
                self.writes += 1
                return m.group(4)
            m = re.match(r'dd if=(\S+) of=%s bs=4096' % re.escape(d), cmd)
            if m:
                self.lk[:] = self.files[m.group(1)]
                self.writes += 1
                return ''
            if cmd.startswith('rm -f'):
                return ''
            raise AssertionError('unexpected command: ' + cmd)

        def push(self, local, remote, tries=4, ready=None):
            with open(local, 'rb') as f:
                self.files[remote] = f.read()

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp)
        rnd = bytes((i * 7 + 3) & 0xFF for i in range(inst.LK_SIZE))
        logo = bytes((i * 13 + 5) & 0xFF for i in range(inst.LK_LOGO_SIZE))
        at = inst.LK_LOGO_AT
        self.stock = rnd
        self.patched = rnd[:at] + logo + rnd[at + len(logo):]
        logo_path = os.path.join(self.tmp, 'logo.bin')
        with open(logo_path, 'wb') as f:
            f.write(logo)
        self.folder = os.path.join(self.tmp, 'partitions')
        os.makedirs(self.folder)
        with open(os.path.join(self.folder, 'p%d-lk.img' % inst.LK), 'wb') as f:
            f.write(rnd)
        self.logo_path = logo_path
        for name in ('LK_LOGO_FILE', 'LK_LOGO_SHA', 'LK_STOCK', 'LK_TECHO5'):
            self.addCleanup(setattr, inst, name, getattr(inst, name))
        inst.LK_LOGO_FILE = logo_path
        inst.LK_LOGO_SHA = hashlib.sha256(logo).hexdigest()
        inst.LK_STOCK = hashlib.sha256(self.stock).hexdigest()
        inst.LK_TECHO5 = hashlib.sha256(self.patched).hexdigest()

    def test_shipped_slot_is_known(self):
        with open(os.path.join(HERE, 'boot-logo', 'athena-wordmark.bin'), 'rb') as f:
            b = f.read()
        self.assertEqual(len(b), 6105)
        self.assertEqual(hashlib.sha256(b).hexdigest(), '75673b918796eed183860bc275479e5efc82690fc69904c3644c3e4b649ac6b6')

    def test_stock_is_written_and_read_back(self):
        u = self.FakeLK(self.stock, self.logo_path)
        self.assertIn('written into lk', inst.put_logo(u, self.folder))
        self.assertEqual(bytes(u.lk), self.patched)
        self.assertEqual(u.writes, 1)

    def test_already_patched_writes_nothing(self):
        u = self.FakeLK(self.patched, self.logo_path)
        self.assertEqual(inst.put_logo(u, self.folder), 'the TECHO5 boot logo is already there')
        self.assertEqual(u.writes, 0)

    def test_unknown_lk_keeps_amazons(self):
        other = bytearray(self.stock)
        other[100] ^= 0xFF
        u = self.FakeLK(other, self.logo_path)
        self.assertIn("kept Amazon's", inst.put_logo(u, self.folder))
        self.assertEqual(u.writes, 0)
        self.assertEqual(bytes(u.lk), bytes(other))

    def test_by_name_link_is_refused(self):
        u = self.FakeLK(self.stock, self.logo_path, link=True)
        self.assertIn('not a block device', inst.put_logo(u, self.folder))
        self.assertEqual(u.writes, 0)

    def test_wrong_readback_puts_the_saved_lk_back(self):
        u = self.FakeLK(self.stock, self.logo_path, flip=True)
        self.assertIn('saved lk was put back', inst.put_logo(u, self.folder))
        self.assertEqual(bytes(u.lk), self.stock)

    def test_failed_dd_leaves_lk_alone(self):
        u = self.FakeLK(self.stock, self.logo_path, dd_fails=True)
        self.assertIn('writing the logo failed', inst.put_logo(u, self.folder))
        self.assertEqual(bytes(u.lk), self.stock)


class VendorWakeStep(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix='t5-vw-step-')
        self.addCleanup(shutil.rmtree, self.tmp, ignore_errors=True)
        self.data = bytes((i * 31 + 7) & 0xFF for i in range(20000))
        self.sys_img = os.path.join(self.tmp, 'p21-system.img')
        with open(self.sys_img, 'wb') as f:
            f.write(self.data)

    def _http_req(self, port, method, path, headers=None):
        conn = http.client.HTTPConnection('127.0.0.1', port, timeout=5)
        try:
            conn.request(method, path, headers=headers or {})
            resp = conn.getresponse()
            body = resp.read()
            return resp.status, dict(resp.getheaders()), body
        finally:
            conn.close()

    def _assert_port_closed(self, port):
        with self.assertRaises(OSError):
            with socket.create_connection(('127.0.0.1', port), timeout=1):
                pass

    def test_is_lan_ipv4_and_parse_byte_range(self):
        # Private-range classification is what this checks: these are range boundaries, not hosts (fixture-address exception).
        for ip in ('10.0.0.1', '172.16.0.1', '172.31.255.254', '192.168.0.1', '169.254.0.1'):
            self.assertTrue(inst.is_lan_ipv4(ip), ip)
        for ip in ('198.51.100.10', '8.8.8.8', '127.0.0.1', '172.15.0.1', '172.32.0.1', '10.1', 'example.com', ''):
            self.assertFalse(inst.is_lan_ipv4(ip), ip)

        self.assertEqual(inst.parse_byte_range('bytes=0-0', 100), (0, 0))
        self.assertEqual(inst.parse_byte_range('bytes=10-19', 100), (10, 19))
        self.assertEqual(inst.parse_byte_range('bytes=90-200', 100), (90, 99))
        self.assertEqual(inst.parse_byte_range('bytes=95-', 100), (95, 99))
        self.assertEqual(inst.parse_byte_range('bytes=-5', 100), (95, 99))
        for bad in (None, '', 'items=0-5', 'bytes=100-105', 'bytes=20-10', 'bytes=0-1,2-3', 'bytes=-0', 'bytes=a-b'):
            self.assertIsNone(inst.parse_byte_range(bad, 100), bad)

    def test_range_server_head_ranges_403_and_stop(self):
        srv = inst.SingleFileRangeServer(self.sys_img, '127.0.0.1')
        url = srv.start()
        self.addCleanup(srv.stop)

        self.assertRegex(url, r'^http://127\.0\.0\.1:\d+/[0-9a-f]{64}/p21-system\.img$')
        parsed = urllib.parse.urlparse(url)
        port = parsed.port
        path = parsed.path

        # HEAD returns 200 with whole length and Accept-Ranges.
        status, hdrs, body = self._http_req(port, 'HEAD', path)
        self.assertEqual(status, 200)
        self.assertEqual(hdrs.get('Accept-Ranges'), 'bytes')
        self.assertEqual(hdrs.get('Content-Length'), str(len(self.data)))
        self.assertEqual(body, b'')

        # Valid byte ranges return 206 with exact Content-Range and data.
        for start, end in ((0, 0), (123, 4218), (19900, 19999)):
            status, hdrs, body = self._http_req(port, 'GET', path, {'Range': 'bytes=%d-%d' % (start, end)})
            self.assertEqual(status, 206)
            self.assertEqual(hdrs.get('Content-Range'), 'bytes %d-%d/%d' % (start, end, len(self.data)))
            self.assertEqual(hdrs.get('Content-Length'), str(end - start + 1))
            self.assertEqual(body, self.data[start:end + 1])

        # Missing or unsatisfiable Range returns 416.
        status, hdrs, _ = self._http_req(port, 'GET', path)
        self.assertEqual(status, 416)
        self.assertEqual(hdrs.get('Content-Range'), 'bytes */%d' % len(self.data))
        status, _, _ = self._http_req(port, 'GET', path, {'Range': 'bytes=20000-20010'})
        self.assertEqual(status, 416)

        # Wrong token, missing token, traversal, and query string all return 403.
        bad_paths = (
            '/' + ('0' * 64) + '/p21-system.img',
            '/p21-system.img',
            '/',
            '/' + srv.token + '/../p21-system.img',
            path + '?extra=1',
        )
        for bad in bad_paths:
            status, _, _ = self._http_req(port, 'GET', bad, {'Range': 'bytes=0-15'})
            self.assertEqual(status, 403, bad)
            status, _, _ = self._http_req(port, 'HEAD', bad)
            self.assertEqual(status, 403, bad)

        # Disallowed methods return 405 on valid token and 403 on wrong token.
        status, _, _ = self._http_req(port, 'POST', path)
        self.assertEqual(status, 405)
        status, _, _ = self._http_req(port, 'POST', '/' + ('0' * 64) + '/p21-system.img')
        self.assertEqual(status, 403)

        # Stopping closes the listening socket.
        srv.stop()
        self.assertTrue(srv.stopped)
        self._assert_port_closed(port)

    def test_range_server_refuses_non_loopback_bind(self):
        # Private-range classification is what this checks: these are range boundaries, not hosts (fixture-address exception).
        for bad_host in ('0.0.0.0', '', '192.168.0.1', '10.0.0.1', '198.51.100.10', 'localhost'):
            with self.assertRaises(ValueError):
                inst.SingleFileRangeServer(self.sys_img, bad_host)

    def test_range_server_bounds_concurrent_connections(self):
        srv = inst.SingleFileRangeServer(self.sys_img, '127.0.0.1', max_connections=2)
        srv.start()
        self.addCleanup(srv.stop)

        # Hold 2 idle connections open (consuming all semaphore slots).
        held = []
        try:
            for _ in range(2):
                s = socket.create_connection(('127.0.0.1', srv.port), timeout=2)
                held.append(s)
            # Wait briefly for the accept loop to acquire both slots.
            deadline = time.monotonic() + 2.0
            while time.monotonic() < deadline and srv._httpd._conn_sem._value > 0:
                time.sleep(0.01)
            self.assertEqual(srv._httpd._conn_sem._value, 0)

            # A 3rd connection must be closed immediately instead of spawning another worker.
            extra = socket.create_connection(('127.0.0.1', srv.port), timeout=2)
            try:
                extra.settimeout(2.0)
                extra.sendall(b'HEAD / HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n')
                self.assertEqual(extra.recv(64), b'')
            except (ConnectionResetError, BrokenPipeError):
                pass
            finally:
                extra.close()
        finally:
            for s in held:
                s.close()

        # Once the held connections close, new requests succeed again.
        deadline = time.monotonic() + 2.0
        while time.monotonic() < deadline and srv._httpd._conn_sem._value < 2:
            time.sleep(0.02)
        status, _, _ = self._http_req(srv.port, 'HEAD', srv.expected_path)
        self.assertEqual(status, 200)

    def test_range_server_non_ascii_path_is_403_not_an_error(self):
        # hmac.compare_digest raises TypeError on a str holding non-ASCII; the path check compares
        # bytes, so such a path is simply refused, and the right one still works after it.
        srv = inst.SingleFileRangeServer(self.sys_img, '127.0.0.1')
        srv.start()
        self.addCleanup(srv.stop)
        for raw in (b'/' + srv.token.encode() + b'/p21-syst\xc3\xa9m.img', b'/\xff\xfe', srv.expected_path.encode() + b'\xe2\x80\x8b'):
            with socket.create_connection(('127.0.0.1', srv.port), timeout=5) as c:
                c.sendall(b'HEAD ' + raw + b' HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n')
                c.settimeout(5)
                reply = b''
                while True:
                    chunk = c.recv(4096)
                    if not chunk:
                        break
                    reply += chunk
            self.assertTrue(reply.startswith(b'HTTP/1.0 403') or reply.startswith(b'HTTP/1.1 403'), (raw, reply[:40]))
        status, _, _ = self._http_req(srv.port, 'HEAD', srv.expected_path)
        self.assertEqual(status, 200)

    def test_range_server_transfer_limit_returns_403_and_stops(self):
        srv = inst.SingleFileRangeServer(self.sys_img, '127.0.0.1', max_bytes=32)
        srv.start()
        self.addCleanup(srv.stop)
        status, _, body = self._http_req(srv.port, 'GET', srv.expected_path, {'Range': 'bytes=0-31'})
        self.assertEqual(status, 206)
        self.assertEqual(body, self.data[:32])
        status, _, _ = self._http_req(srv.port, 'GET', srv.expected_path, {'Range': 'bytes=0-0'})
        self.assertEqual(status, 403)
        srv.stop()
        self.assertTrue(srv.stopped)

    def test_run_ssh_adopt_reverse_tunnel_stdin_and_host_key_pinning(self):
        captured = {}

        class FakeStdin:
            def __init__(self):
                self.buf = []
                self.closed = False

            def write(self, s):
                self.buf.append(s)

            def flush(self):
                pass

            def close(self):
                self.closed = True

        class FakeProc:
            def __init__(self, cmd, **kwargs):
                captured['cmd'] = list(cmd)
                captured['kwargs'] = kwargs
                # Snapshot known_hosts while the process is running (before finally unlinks it).
                for arg in cmd:
                    if arg.startswith('UserKnownHostsFile='):
                        raw_kh = arg.split('=', 1)[1]
                        captured['kh_raw'] = raw_kh
                        kh = raw_kh[1:-1] if len(raw_kh) >= 2 and raw_kh[0] == '"' and raw_kh[-1] == '"' else raw_kh
                        captured['kh_path'] = kh
                        with open(kh, 'r', encoding='utf-8') as f:
                            captured['kh_content'] = f.read()
                        if os.name != 'nt':
                            captured['kh_mode'] = os.stat(kh).st_mode & 0o777
                self.stdin = FakeStdin()
                self.stdout = io.StringIO('Done. Alexa is ready.\n')
                self.returncode = 0

            def wait(self):
                captured['stdin_data'] = ''.join(self.stdin.buf)
                captured['stdin_closed'] = self.stdin.closed
                return self.returncode

            def kill(self):
                pass

        saved_popen = inst.subprocess.Popen
        self.addCleanup(setattr, inst.subprocess, 'Popen', saved_popen)
        inst.subprocess.Popen = FakeProc

        url = 'http://127.0.0.1:45678/' + ('a' * 64) + '/p21-system.img'
        host_key = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleHostKey1234567890'
        rc, lines = inst.run_ssh_adopt(
            '198.51.100.10', url,
            identity='/tmp/fake-id',
            local_port=54321,
            remote_port=45678,
            host_keys=[host_key],
            on_line=None,
        )
        self.assertEqual(rc, 0)
        self.assertEqual(lines, ['Done. Alexa is ready.'])

        cmd = captured['cmd']
        # URL and token must NEVER appear in ssh argv; passed on stdin instead.
        self.assertNotIn('a' * 64, ' '.join(cmd))
        self.assertNotIn(url, ' '.join(cmd))
        self.assertEqual(captured['stdin_data'], url + '\n')
        self.assertTrue(captured['stdin_closed'])

        # Reverse tunnel, helper check, and remote flags must be present.
        self.assertIn('ExitOnForwardFailure=yes', cmd)
        self.assertIn('127.0.0.1:45678:127.0.0.1:54321', cmd)
        self.assertIn(inst.VENDOR_WAKE_HELPERS_CHECK, cmd[-1])
        self.assertIn('techo5 tools vendor-wake adopt --via-ssh-tunnel --from-url -', cmd[-1])

        # Host key pinning must use StrictHostKeyChecking=yes, quote UserKnownHostsFile,
        # and clean up the 0600 temp file.
        self.assertIn('StrictHostKeyChecking=yes', cmd)
        self.assertNotIn('StrictHostKeyChecking=accept-new', cmd)
        self.assertTrue(captured['kh_raw'].startswith('"') and captured['kh_raw'].endswith('"'),
                        captured['kh_raw'])
        self.assertEqual(captured['kh_content'], '198.51.100.10 %s\n' % host_key)
        if os.name != 'nt':
            self.assertEqual(captured['kh_mode'], 0o600)
        self.assertFalse(os.path.exists(captured['kh_path']))

        # Spaces in the temporary directory path stay inside the quoted UserKnownHostsFile option.
        space_dir = os.path.join(self.tmp, 'dir with spaces')
        os.makedirs(space_dir, exist_ok=True)
        saved_tempdir = inst.tempfile.tempdir
        self.addCleanup(setattr, inst.tempfile, 'tempdir', saved_tempdir)
        inst.tempfile.tempdir = space_dir
        captured.clear()
        rc, _ = inst.run_ssh_adopt(
            '198.51.100.10', url,
            local_port=54321,
            remote_port=45678,
            host_keys=[host_key],
            on_line=None,
        )
        self.assertEqual(rc, 0)
        self.assertIn('dir with spaces', captured['kh_path'])
        self.assertEqual(captured['kh_raw'], '"%s"' % captured['kh_path'])
        self.assertFalse(os.path.exists(captured['kh_path']))

    @unittest.skipUnless(shutil.which('sh'), 'needs a POSIX sh')
    def test_run_ssh_adopt_checks_helpers_before_running_adopt(self):
        # Capture the exact remote shell command built by run_ssh_adopt and run it under sh
        # with /usr/local/lib/techo5 moved to a temp dir and a fake techo5 binary on PATH.
        captured = {}

        class CaptureProc:
            def __init__(self, cmd, **kwargs):
                captured['remote_cmd'] = cmd[-1]
                self.stdin = io.StringIO()
                self.stdout = io.StringIO('')
                self.stderr = None
                self.returncode = 0

            def __enter__(self):
                return self

            def __exit__(self, exc_type, exc, tb):
                self.stdin.close()
                self.stdout.close()
                return False

            def wait(self, timeout=None):
                return self.returncode

            def communicate(self, input=None, timeout=None):
                return self.stdout.read(), ''

            def kill(self):
                pass

        saved_popen = inst.subprocess.Popen
        inst.subprocess.Popen = CaptureProc
        try:
            url = 'http://127.0.0.1:45678/' + ('b' * 64) + '/p21-system.img'
            host_key = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleHostKey1234567890'
            inst.run_ssh_adopt(
                '198.51.100.10', url,
                local_port=54321,
                remote_port=45678,
                host_keys=[host_key],
                on_line=None,
            )
        finally:
            inst.subprocess.Popen = saved_popen
        remote_cmd = captured['remote_cmd']

        for case, files in (
            ('missing_both', ()),
            ('missing_pryon', (('vendorwake-exec', 0o755),)),
            ('non_executable', (('vendorwake-exec', 0o755), ('pryon_stream', 0o644))),
            ('both_present', (('vendorwake-exec', 0o755), ('pryon_stream', 0o755))),
        ):
            with self.subTest(case=case):
                d = tempfile.mkdtemp()
                self.addCleanup(shutil.rmtree, d)
                libdir = os.path.join(d, 'lib')
                bindir = os.path.join(d, 'bin')
                os.makedirs(libdir)
                os.makedirs(bindir)
                for name, mode in files:
                    p = os.path.join(libdir, name)
                    with open(p, 'w', encoding='utf-8') as f:
                        f.write('#!/bin/sh\n')
                    os.chmod(p, mode)
                ran_log = os.path.join(d, 'ran.txt')
                fake_techo5 = os.path.join(bindir, 'techo5')
                with open(fake_techo5, 'w', encoding='utf-8') as f:
                    f.write('#!/bin/sh\n'
                            'read -r url\n'
                            'printf "%s|%s\\n" "$*" "$url" > ' + shlex.quote(ran_log) + '\n'
                            'echo "Done. Alexa is ready."\n')
                os.chmod(fake_techo5, 0o755)

                local_cmd = remote_cmd.replace('/usr/local/lib/techo5', libdir)
                env = {'PATH': bindir + os.pathsep + os.environ.get('PATH', '')}
                res = subprocess.run(['sh', '-c', local_cmd], input=url + '\n',
                                     capture_output=True, text=True, env=env, timeout=10)
                if case == 'both_present':
                    self.assertEqual(res.returncode, 0, res.stderr)
                    self.assertIn('Done. Alexa is ready.', res.stdout)
                    with open(ran_log, encoding='utf-8') as f:
                        self.assertEqual(
                            f.read().strip(),
                            'tools vendor-wake adopt --via-ssh-tunnel --from-url -|' + url,
                        )
                else:
                    self.assertEqual(res.returncode, inst.VENDOR_WAKE_NO_HELPERS_RC)
                    self.assertEqual(res.stdout.strip(), inst.VENDOR_WAKE_NO_HELPERS_MARKER)
                    self.assertFalse(os.path.exists(ran_log))

    def test_adopt_step_skips_cleanly_when_helpers_missing(self):
        # First verify run_ssh_adopt suppresses the raw marker from on_line while returning it.
        class MissingHelpersProc:
            def __init__(self, cmd, **kwargs):
                self.stdin = io.StringIO()
                self.stdout = io.StringIO(inst.VENDOR_WAKE_NO_HELPERS_MARKER + '\n')
                self.returncode = inst.VENDOR_WAKE_NO_HELPERS_RC

            def wait(self):
                return self.returncode

            def kill(self):
                pass

        saved_popen = inst.subprocess.Popen
        self.addCleanup(setattr, inst.subprocess, 'Popen', saved_popen)
        inst.subprocess.Popen = MissingHelpersProc

        seen_lines = []
        rc, lines = inst.run_ssh_adopt(
            '198.51.100.10',
            'http://127.0.0.1:45678/' + ('c' * 64) + '/p21-system.img',
            local_port=54321,
            remote_port=45678,
            host_keys=['ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleHostKey1234567890'],
            on_line=seen_lines.append,
        )
        self.assertEqual(rc, inst.VENDOR_WAKE_NO_HELPERS_RC)
        self.assertEqual(lines, [inst.VENDOR_WAKE_NO_HELPERS_MARKER])
        self.assertEqual(seen_lines, [])

        # Next verify adopt_vendor_wake skips cleanly with a single note and stops the HTTP server.
        notes = []
        ports = []

        def fake_missing_helpers(host, url, identity=None, timeout=None, on_line=None,
                                 local_port=None, remote_port=None, host_keys=None):
            ports.append(local_port)
            return inst.VENDOR_WAKE_NO_HELPERS_RC, [inst.VENDOR_WAKE_NO_HELPERS_MARKER]

        ok = inst.adopt_vendor_wake(
            sys_img=self.sys_img,
            backup_not_fire_os=False,
            device_host='198.51.100.10',
            ssh_configured=True,
            ssh_runner=fake_missing_helpers,
            on_line=notes.append,
        )
        self.assertFalse(ok)
        self._assert_port_closed(ports[-1])
        self.assertTrue(any('does not include the wake-engine helpers' in n for n in notes), notes)
        self.assertFalse(any('exit 78' in n for n in notes), notes)
        self.assertFalse(any('setup page' in n for n in notes), notes)

    def test_run_ssh_adopt_and_adopt_step_fail_closed_without_host_keys(self):
        spawned = []

        def boom_popen(*args, **kwargs):
            spawned.append(args)
            raise AssertionError('ssh must not be spawned without pinned host keys')

        saved_popen = inst.subprocess.Popen
        self.addCleanup(setattr, inst.subprocess, 'Popen', saved_popen)
        inst.subprocess.Popen = boom_popen

        url = 'http://127.0.0.1:45678/' + ('a' * 64) + '/p21-system.img'
        for bad_keys in (None, [], ['not-a-valid-host-key']):
            notes = []
            rc, lines = inst.run_ssh_adopt(
                '198.51.100.10', url,
                local_port=54321,
                remote_port=45678,
                host_keys=bad_keys,
                on_line=notes.append,
            )
            self.assertEqual(rc, 2)
            self.assertFalse(spawned)
            joined = '\n'.join(lines)
            self.assertIn('no pinned SSH host key', joined)
            self.assertIn('--ssh-host-key', joined)
            self.assertEqual(notes, lines)

        # adopt_vendor_wake with the default runner must refuse BEFORE starting
        # SingleFileRangeServer or probing TCP/22.
        server_started = []

        class FailServer:
            def __init__(self, *args, **kwargs):
                server_started.append(True)
                raise AssertionError('HTTP server must not start without pinned SSH host keys')

        notes = []
        ok = inst.adopt_vendor_wake(
            sys_img=self.sys_img,
            backup_not_fire_os=False,
            device_host='198.51.100.10',
            ssh_configured=True,
            ssh_host_keys=None,
            server_cls=FailServer,
            wait_ssh=0,
            on_line=notes.append,
        )
        self.assertFalse(ok)
        self.assertFalse(server_started)
        self.assertTrue(any('no pinned SSH host key' in n and '--ssh-host-key' in n for n in notes), notes)

    def test_parse_and_read_unit_ssh_host_keys(self):
        sample = (
            'Public host key portion is:\n'
            'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIUnitKey1 root@athena\n'
            'Fingerprint: sha1!! aa:bb:cc\n'
            'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIUnitKey1 duplicate\n'
            'ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIUnitKey2\n'
        )
        self.assertEqual(inst.parse_ssh_host_keys(sample), [
            'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIUnitKey1',
            'ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIUnitKey2',
        ])

        seen_cmds = []

        class FakeConsole:
            def run(self, cmd, timeout=4):
                seen_cmds.append(cmd)
                return sample

        self.assertEqual(inst.unit_ssh_host_keys(FakeConsole(), wait=1), [
            'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIUnitKey1',
            'ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAIUnitKey2',
        ])
        self.assertEqual(len(seen_cmds), 1)
        self.assertIn('/data/techo5-linux/dropbear/dropbear_*_host_key', seen_cmds[0])
        self.assertIn('-f /data/techo5-linux/dropbear/dropbear_ed25519_host_key', seen_cmds[0])

    @unittest.skipUnless(shutil.which('sh'), 'needs a POSIX sh')
    def test_unit_ssh_host_keys_makes_a_key_only_when_there_is_none(self):
        # Run the command the console is sent under sh, with both key folders moved to temp dirs and a
        # fake dropbearkey that records each key it makes. A key in either place, or both, is enough:
        # none is made then. With none anywhere, one is made.
        seen = []

        class FakeConsole:
            def run(self, cmd, timeout=4):
                seen.append(cmd)
                return 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIUnitKey1\n'

        inst.unit_ssh_host_keys(FakeConsole(), wait=1)
        cmd = seen[0]
        for where in ('', 'etc', 'data', 'both'):
            with self.subTest(keys=where or 'none'):
                d = tempfile.mkdtemp()
                self.addCleanup(shutil.rmtree, d)
                etc, data, bin_ = (os.path.join(d, n) for n in ('etc', 'data', 'bin'))
                for p in (etc, bin_):
                    os.makedirs(p)
                if where in ('etc', 'both'):
                    open(os.path.join(etc, 'dropbear_rsa_host_key'), 'w').close()
                if where in ('data', 'both'):
                    os.makedirs(data)
                    open(os.path.join(data, 'dropbear_ed25519_host_key'), 'w').close()
                made = os.path.join(d, 'made')
                fake = os.path.join(bin_, 'dropbearkey')
                with open(fake, 'w') as f:
                    f.write('#!/bin/sh\n'
                            'if [ "$1" = -t ]; then echo "$4" >> %s; : > "$4"; fi\n' % made)
                os.chmod(fake, 0o755)
                local = (cmd.replace('/etc/dropbear', etc)
                         .replace('/data/techo5-linux/dropbear', data)
                         .replace('/etc/ssh', os.path.join(d, 'ssh')))
                subprocess.run(['sh', '-c', local], env={'PATH': bin_ + os.pathsep + os.environ.get('PATH', '')},
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=10)
                keys = open(made).read().split() if os.path.exists(made) else []
                if where:
                    self.assertEqual(keys, [], 'a key was made with one already in %s' % where)
                else:
                    self.assertEqual(keys, [os.path.join(etc, 'dropbear_ed25519_host_key')])

    def test_known_hosts_pins_a_port_22_host_bare(self):
        # OpenSSH keeps a port-22 host bare, IPv6 included; [host] alone would never match.
        key = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIUnitKey1'
        for host in ('198.51.100.10', '2001:db8::5'):
            path = inst._write_known_hosts(host, [key])
            self.addCleanup(os.unlink, path)
            with open(path, encoding='utf-8') as f:
                self.assertEqual(f.read(), '%s %s\n' % (host, key))

    def test_adopt_step_with_fake_ssh_fetches_ranges_and_stops_server(self):
        seen = {}
        notes = []

        def fake_ssh(host, url, identity=None, timeout=None, on_line=None,
                     local_port=None, remote_port=None, host_keys=None):
            seen['host'] = host
            seen['url'] = url
            seen['identity'] = identity
            seen['timeout'] = timeout
            seen['local_port'] = local_port
            seen['remote_port'] = remote_port
            seen['host_keys'] = host_keys
            parsed = urllib.parse.urlparse(url)
            self.assertEqual(parsed.hostname, '127.0.0.1')
            self.assertEqual(parsed.port, remote_port)

            status, hdrs, _ = self._http_req(local_port, 'HEAD', parsed.path)
            self.assertEqual(status, 200)
            self.assertEqual(int(hdrs['Content-Length']), len(self.data))

            status, hdrs, body = self._http_req(local_port, 'GET', parsed.path, {'Range': 'bytes=512-1023'})
            self.assertEqual(status, 206)
            self.assertEqual(hdrs['Content-Range'], 'bytes 512-1023/%d' % len(self.data))
            self.assertEqual(body, self.data[512:1024])

            # Wrong token must be refused with 403 even while the job is active.
            status, _, _ = self._http_req(local_port, 'GET', '/' + ('f' * 64) + '/p21-system.img',
                                          {'Range': 'bytes=0-15'})
            self.assertEqual(status, 403)

            lines = ['Checking the file...', 'This is for athena.', 'Done. Alexa is ready.']
            for line in lines:
                on_line(line)
            return 0, lines

        ok = inst.adopt_vendor_wake(
            sys_img=self.sys_img,
            backup_not_fire_os=False,
            device_host='198.51.100.10',
            ssh_configured=True,
            ssh_identity='/tmp/fake-key',
            ssh_host_keys=['ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIUnitKey1'],
            ssh_runner=fake_ssh,
            remote_port_fn=lambda: 45123,
            on_line=notes.append,
        )
        self.assertTrue(ok)
        self.assertEqual(seen['host'], '198.51.100.10')
        self.assertEqual(seen['identity'], '/tmp/fake-key')
        self.assertEqual(seen['remote_port'], 45123)
        self.assertEqual(seen['host_keys'], ['ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIUnitKey1'])
        self.assertRegex(seen['url'], r'^http://127\.0\.0\.1:45123/[0-9a-f]{64}/p21-system\.img$')
        self.assertIn('This is for athena.', notes)
        self.assertTrue(any('copied from p21-system.img' in n for n in notes), notes)
        # Server must be stopped immediately after the job completes.
        self._assert_port_closed(seen['local_port'])

    def test_adopt_step_missing_engine_and_ssh_error_stop_server(self):
        notes = []
        ports = []

        def fake_no_engine(host, url, identity=None, timeout=None, on_line=None,
                           local_port=None, remote_port=None, host_keys=None):
            ports.append(local_port)
            msg = 'no Amazon wake engine found in this file'
            on_line(msg)
            return 1, [msg]

        ok = inst.adopt_vendor_wake(
            sys_img=self.sys_img,
            backup_not_fire_os=False,
            device_host='198.51.100.10',
            ssh_configured=True,
            ssh_runner=fake_no_engine,
            on_line=notes.append,
        )
        self.assertFalse(ok)
        self.assertTrue(any('no Amazon wake engine' in n and 'still succeeded' in n for n in notes), notes)
        self._assert_port_closed(ports[-1])

        notes.clear()

        def fake_boom(host, url, identity=None, timeout=None, on_line=None,
                      local_port=None, remote_port=None, host_keys=None):
            ports.append(local_port)
            raise OSError('ssh failed to launch')

        ok = inst.adopt_vendor_wake(
            sys_img=self.sys_img,
            backup_not_fire_os=False,
            device_host='198.51.100.10',
            ssh_configured=True,
            ssh_runner=fake_boom,
            on_line=notes.append,
        )
        self.assertFalse(ok)
        self.assertTrue(any('still succeeded' in n for n in notes), notes)
        self._assert_port_closed(ports[-1])

    def test_adopt_step_skips_cleanly_when_backup_or_ssh_missing(self):
        called = []

        def fail_if_called(*args, **kwargs):
            called.append(True)
            return 0, []

        # Missing backup file.
        notes = []
        ok = inst.adopt_vendor_wake(
            sys_img=os.path.join(self.tmp, 'missing.img'),
            backup_not_fire_os=False,
            device_host='198.51.100.10',
            ssh_configured=True,
            ssh_runner=fail_if_called,
            on_line=notes.append,
        )
        self.assertFalse(ok)
        self.assertFalse(called)
        self.assertTrue(any('not found' in n for n in notes), notes)

        # Backup is not Fire OS.
        notes = []
        ok = inst.adopt_vendor_wake(
            sys_img=self.sys_img,
            backup_not_fire_os=True,
            device_host='198.51.100.10',
            ssh_configured=True,
            ssh_runner=fail_if_called,
            on_line=notes.append,
        )
        self.assertFalse(ok)
        self.assertFalse(called)
        self.assertTrue(any('not Fire OS' in n for n in notes), notes)

        # SSH not configured.
        notes = []
        ok = inst.adopt_vendor_wake(
            sys_img=self.sys_img,
            backup_not_fire_os=False,
            device_host='198.51.100.10',
            ssh_configured=False,
            ssh_runner=fail_if_called,
            on_line=notes.append,
        )
        self.assertFalse(ok)
        self.assertFalse(called)
        self.assertTrue(any('SSH is not set up' in n for n in notes), notes)

    @unittest.skipUnless(BASH, 'needs a POSIX shell (Git Bash on Windows)')
    def test_installer_main_no_vendor_wake_and_fake_ssh(self):
        saved_tables = dict(inst.KNOWN_AMP_TABLES)
        saved_runner = inst.run_ssh_adopt
        self.addCleanup(lambda: (inst.KNOWN_AMP_TABLES.clear(), inst.KNOWN_AMP_TABLES.update(saved_tables)))
        self.addCleanup(setattr, inst, 'run_ssh_adopt', saved_runner)

        inst.KNOWN_AMP_TABLES.update(known_for_made_up())
        store = os.path.join(self.tmp, 'system.img')
        with open(store, 'wb') as f:
            f.write(store_image())
        boot = os.path.join(self.tmp, 'boot.img')
        with open(boot, 'wb') as f:
            f.write(techo5_boot())
        pub = os.path.join(self.tmp, 'id_ed25519.pub')
        with open(pub, 'w') as f:
            f.write('ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample made-up\n')

        calls = []

        def fake_ssh(host, url, identity=None, timeout=None, on_line=None,
                     local_port=None, remote_port=None, host_keys=None):
            parsed = urllib.parse.urlparse(url)
            status, _, body = self._http_req(local_port, 'GET', parsed.path, {'Range': 'bytes=0-15'})
            self.assertEqual(status, 206)
            self.assertEqual(len(body), 16)
            calls.append((host, url, local_port))
            on_line('Done. Alexa is ready.')
            return 0, ['Done. Alexa is ready.']

        inst.run_ssh_adopt = fake_ssh

        # With --no-vendor-wake, the step is skipped and fake_ssh is not called.
        run1 = os.path.join(self.tmp, 'run1')
        u1 = FakeTWRP(os.path.join(run1, 'unit'), boot=stock_boot())
        out, err = run_installer(u1, ['--image', store, '--boot', boot, '--ssh-key', pub,
                                      '--ssh-host', '198.51.100.10', '--no-vendor-wake'], run1)
        self.assertIsNone(err, out)
        self.assertIn('skipped (--no-vendor-wake)', out)
        self.assertEqual(calls, [])

        # Without --no-vendor-wake, the installer serves p21-system.img on 127.0.0.1, runs SSH, and stops the server.
        run2 = os.path.join(self.tmp, 'run2')
        u2 = FakeTWRP(os.path.join(run2, 'unit'), boot=stock_boot())
        out, err = run_installer(u2, ['--image', store, '--boot', boot, '--ssh-key', pub,
                                      '--ssh-host', '198.51.100.10'], run2)
        self.assertIsNone(err, out)
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0][0], '198.51.100.10')
        self.assertIn('Done. Alexa is ready.', out)
        self.assertIn("Amazon's wake engine copied", out)
        self._assert_port_closed(calls[0][2])


if __name__ == '__main__':
    unittest.main(verbosity=2)
