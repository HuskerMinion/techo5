#!/usr/bin/env python3
"""Offline tests for tools/install-amber.py. No unit.

    python3 tools/test_install_amber.py

The unit's partition table is made up here, shaped like a Smart Display 8's (56 partitions, the A/B
pairs the install looks at, userdata last), and so is its backup. Reading Lenovo's files from a real
backup is checked by hand (docs/install-amber.md); here only what needs no Lenovo image.
"""
import contextlib
import importlib.util
import io
import os
import shutil
import struct
import sys
import tarfile
import tempfile
import unittest
import uuid
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
sys.dont_write_bytecode = True
_spec = importlib.util.spec_from_file_location('install_amber', os.path.join(HERE, 'install-amber.py'))
ia = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(ia)
from techo5lib import Fail  # noqa: E402

S = ia.SECTOR
BASIC = uuid.UUID('ebd0a0a2-b9e5-4433-87c0-68b6b72699c7')
DISK = uuid.UUID('21fb2f50-94bd-4b9b-b619-ae1a109e254f')


def names():
    out = []
    for b in ia.BOOT_CHAIN + ia.RADIO + ('boot', 'system', 'vbmeta', 'oem'):
        out += [b + '_a', b + '_b']
    while len(out) < ia.PARTITIONS - 1:
        out.append('other%d' % len(out))
    return out + ['userdata']


def make_gpt(attrs=None, disk=DISK, sizes=None, swapped=False, leftovers=0):
    """The first 34 sectors of a disk with a Smart Display 8 shaped GPT, small partitions. swapped: each
    _a and _b partition's GUIDs swapped, as aboot does when it switches slots; leftovers: empty entries
    after the last, with a type and nothing else, as aboot leaves them."""
    attrs, sizes = attrs or {}, sizes or {}
    table = bytearray(128 * 128)
    lba = 64
    for i, n in enumerate(names()):
        size = sizes.get(n, ia.NEEDED.get(n) or 8)
        g = n[:-1] + {'a': 'b', 'b': 'a'}[n[-1]] if swapped and n[-2:] in ('_a', '_b') else n
        struct.pack_into('<16s16sQQQ', table, i * 128, BASIC.bytes_le, uuid.uuid5(disk, g).bytes_le, lba,
                         lba + size - 1, attrs.get(n, 0))
        table[i * 128 + 56:i * 128 + 128] = n.encode('utf-16-le').ljust(72, b'\0')
        lba += size
    for i in range(ia.PARTITIONS, ia.PARTITIONS + leftovers):
        table[i * 128:i * 128 + 16] = BASIC.bytes_le
    hdr = bytearray(92)
    hdr[:8] = b'EFI PART'
    struct.pack_into('<IIIIQQQQ16sQIII', hdr, 8, 0x10000, 92, 0, 0, 1, lba + 33, 34, lba, disk.bytes_le, 2,
                     128, 128, zlib.crc32(table) & 0xffffffff)
    struct.pack_into('<I', hdr, 16, zlib.crc32(hdr) & 0xffffffff)
    return bytes(S) + bytes(hdr).ljust(S, b'\0') + bytes(table)


class Gpt(unittest.TestCase):
    def test_layout(self):
        disk, entries = ia.read_gpt(make_gpt())
        self.assertEqual(disk, DISK)
        n, problems = ia.check_layout(entries)
        self.assertEqual(problems, [])
        self.assertEqual(n['system_a'].sectors, 1048576)

    def test_crc(self):
        g = bytearray(make_gpt())
        g[2 * S + 60] ^= 1
        with self.assertRaises(ValueError):
            ia.read_gpt(bytes(g))

    def test_other_board(self):
        _, entries = ia.read_gpt(make_gpt(sizes={'boot_a': 32768}))
        _, problems = ia.check_layout(entries)
        self.assertIn('boot_a is 32768 sectors, not 65536', problems)
        _, problems = ia.check_layout(entries[:-1])
        self.assertTrue(any('partitions' in p for p in problems))

    def test_slots(self):
        for attrs, want in (({'boot_a': ia.ATTR_ACTIVE | ia.ATTR_SUCCESSFUL}, ('a', True, False)),
                            ({'boot_b': ia.ATTR_ACTIVE, 'boot_a': ia.ATTR_UNBOOTABLE}, ('b', False, True))):
            n, _ = ia.check_layout(ia.read_gpt(make_gpt(attrs))[1])
            self.assertEqual(ia.slot_state(n), want)

    def test_leftover_entries(self):
        names, problems = ia.check_layout(ia.read_gpt(make_gpt(leftovers=2))[1])
        self.assertEqual(problems, [])
        self.assertEqual(len(names), ia.PARTITIONS)

    def test_signature_ignores_slot_flags(self):
        a = ia.gpt_signature(make_gpt({'boot_a': ia.ATTR_ACTIVE}))
        self.assertEqual(a, ia.gpt_signature(make_gpt({'boot_b': ia.ATTR_ACTIVE})))
        self.assertEqual(a, ia.gpt_signature(make_gpt({'boot_b': ia.ATTR_ACTIVE}, swapped=True, leftovers=2)))
        self.assertNotEqual(a, ia.gpt_signature(make_gpt(disk=uuid.uuid4())))


class Backup(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.gpt = make_gpt({'boot_a': ia.ATTR_ACTIVE})
        _, self.entries = ia.read_gpt(self.gpt)
        self.parts = os.path.join(self.dir, 'partitions')
        os.makedirs(self.parts)
        ia.write_bytes(os.path.join(self.parts, ia.GPT_FILE), self.gpt)
        for e in self.entries:
            if e.name != 'userdata':
                with open(os.path.join(self.parts, e.name + '.bin'), 'wb') as f:
                    f.truncate(e.sectors * S)

    def tearDown(self):
        shutil.rmtree(self.dir)

    def test_whole(self):
        self.assertIn('SHA256SUMS', ia.backup_problems(self.dir, self.gpt))
        ia.write_sums(self.dir, self.parts)
        self.assertEqual(ia.backup_problems(self.dir, self.gpt), '')
        # The same unit after a boot: other slot flags, the same backup.
        self.assertEqual(ia.backup_problems(self.dir, make_gpt({'boot_b': ia.ATTR_ACTIVE})), '')

    def test_short_or_changed(self):
        ia.write_sums(self.dir, self.parts)
        with open(os.path.join(self.parts, 'tz_a.bin'), 'r+b') as f:
            f.write(b'x')
        self.assertIn('checksum', ia.backup_problems(self.dir, self.gpt))
        os.truncate(os.path.join(self.parts, 'aboot_b.bin'), S)
        self.assertIn('aboot_b', ia.backup_problems(self.dir, self.gpt))

    def test_other_unit(self):
        ia.write_sums(self.dir, self.parts)
        self.assertIn('another unit', ia.backup_problems(self.dir, make_gpt(disk=uuid.uuid4())))


class Settings(unittest.TestCase):
    def test_archive(self):
        files = ia.settings_files(False, 'Kitchen', 'KEY', ia.WIFI_CONF % ('"Net"', 'ab' * 32), False,
                                  'ssh-ed25519 AAAA me')
        img = ia.settings_image(files, {'amp-registers.bin': b'\x00\x01', 'gpu/a530_pm4.fw': b'fw'})
        self.assertEqual(len(img) % S, 0)
        self.assertEqual(img[257:262], b'ustar')
        with tarfile.open(fileobj=io.BytesIO(img)) as t:
            got = {m.name: t.extractfile(m).read() for m in t.getmembers()}
            modes = {m.name: m.mode for m in t.getmembers()}
        self.assertEqual(got['settings/name'], b'Kitchen\n')
        self.assertEqual(got['settings/psk'], b'KEY\n')
        self.assertEqual(got['settings/state.json'], b'{"security":{"ssh":true}}\n')
        self.assertIn(b'ssid="Net"', got['settings/wpa_supplicant.conf'])
        self.assertEqual(got['lenovo/gpu/a530_pm4.fw'], b'fw')
        self.assertEqual(modes['settings/psk'], 0o600)

    def test_gift_and_let_add(self):
        self.assertEqual(ia.settings_files(True, 'x', 'k', None), {'firstrun': ''})
        f = ia.settings_files(False, 'Hall', '', None, let_add=True)
        self.assertNotIn('psk', f)
        self.assertIn(ia.LET_ADD_MARKER, f)

    def test_too_big(self):
        with self.assertRaises(Fail):
            ia.settings_image({}, {'big': bytes(ia.SETTINGS_BYTES)})


class Fastboot(unittest.TestCase):
    def test_refuses(self):
        for args in (('flash', 'vbmeta_a', 'x'), ('flash', 'boot_b', 'x'), ('oem', 'at-lock-vboot'),
                     ('flashing', 'lock'), ('erase', 'userdata'), ('format', 'userdata')):
            with self.assertRaises(Fail, msg=args):
                ia.fastboot('false', 'serial', *args)

    def test_allows(self):
        for part in ('boot_a', 'system_a', 'userdata'):
            ia.fastboot('true', 'serial', 'flash', part, 'x')

    def test_value(self):
        out = '(bootloader) avb-locked: 0\n(bootloader) at-perm-attr-hash: 802e\nproduct: msm8x53\n'
        self.assertEqual(ia.value(out, 'avb-locked'), '0')
        self.assertEqual(ia.value(out, 'product'), 'msm8x53')
        self.assertEqual(ia.value(out, 'unlocked'), '')


class Pack(unittest.TestCase):
    def vbmeta(self, size):
        desc = bytearray(132)
        struct.pack_into('>QQQ', desc, 0, 2, 132 + 4 - 16, size)
        struct.pack_into('>I', desc, 56, 4)
        aux = bytes(desc) + b'boot'
        hdr = bytearray(256)
        hdr[:4] = b'AVB0'
        struct.pack_into('>QQ', hdr, 12, 0, len(aux))
        struct.pack_into('>QQ', hdr, 96, 0, len(aux))
        return bytes(hdr) + aux

    def test_declares_vbmeta_size(self):
        pack = ia.load('tools/linux/amber/lk2nd/pack.py', 'pack')
        lk = bytearray(4096)
        lk[:8] = b'ANDROID!'
        struct.pack_into('<I', lk, 8, 100)
        stock = b'ANDROID!'.ljust(8 << 20, b'\1')
        img, total, second = pack.pack(bytes(lk), stock, self.vbmeta(6 << 20))
        self.assertEqual(total, 6 << 20)
        self.assertEqual(len(img), (512 << 10) + (6 << 20))  # the stock image whole, behind lk2nd
        self.assertEqual(pack.PAGE + pack.pg(100) + second, total)
        with self.assertRaises(ValueError):
            pack.pack(bytes(lk), stock, b'nope')


class UsbModes(unittest.TestCase):
    """The unit's mode read from a made-up sysfs, as the computer sees its USB devices."""

    def setUp(self):
        self.dir = tempfile.mkdtemp()

    def tearDown(self):
        shutil.rmtree(self.dir)

    def plug(self, ids):
        for d in os.listdir(self.dir):
            shutil.rmtree(os.path.join(self.dir, d))
        for n, (v, p) in enumerate([('1d6b', '0002'), ('8087', '0026')] + ([ids] if ids else [])):
            os.makedirs(os.path.join(self.dir, '3-%d' % n))
            for f, x in (('idVendor', v), ('idProduct', p)):
                with open(os.path.join(self.dir, '3-%d' % n, f), 'w') as fh:
                    fh.write(x + '\n')

    def test_mode(self):
        for ids, want in ((None, 'none'), (('05c6', '9008'), 'EDL'), (('18d1', 'd00d'), 'fastboot'),
                          (('18d1', '4ee7'), 'Android'), (('1d6b', '0104'), 'TECHO5')):
            self.plug(ids)
            self.assertEqual(ia.usb_mode(self.dir), want)
        self.assertIsNone(ia.usb_mode(os.path.join(self.dir, 'nothing')))

    def run_wait(self, timeline, minutes=1):
        """timeline: (seconds, USB ids or None) the unit shows from then on. Returns what was said."""
        now = [0.0]

        def sleep(t):
            now[0] += t
            for at, ids in timeline:
                if abs(now[0] - at) < 0.25:
                    self.plug(ids)
        self.plug(timeline[0][1])
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            try:
                ia.wait_mode('EDL', 'HOW', 'LATE', minutes, sysfs=self.dir, clock=lambda: now[0], sleep=sleep)
            except Fail as e:
                print('FAIL', e)
        return out.getvalue()

    def test_found(self):
        said = self.run_wait([(0, None), (30, ('05c6', '9008'))])
        self.assertIn('put the unit in EDL: HOW', said)
        self.assertIn('nothing yet', said)
        self.assertIn('the unit is in: EDL', said)
        self.assertTrue(said.rstrip().endswith('Let go of the buttons if you are still holding them.'))

    def test_started_normally(self):
        said = self.run_wait([(0, None), (5, ('18d1', '4ee7')), (40, None), (50, ('05c6', '9008'))])
        self.assertIn('the unit is in: Android', said)
        self.assertEqual(said.count('nothing yet'), 1)
        self.assertIn('found it', said)

    def test_wrong_mode(self):
        said = self.run_wait([(0, ('18d1', 'd00d')), (15, ('05c6', '9008'))])
        self.assertIn('that is still fastboot, not EDL', said)
        self.assertEqual(said.count('HOW'), 1)
        self.assertIn('found it', said)

    def test_leaving_the_other_mode(self):
        said = self.run_wait([(0, ('18d1', 'd00d')), (3, None), (8, ('05c6', '9008'))])
        self.assertNotIn('that is', said)
        self.assertNotIn('nothing yet', said)
        self.assertIn('found it', said)

    def test_never(self):
        said = self.run_wait([(0, None)], minutes=1)
        self.assertIn('FAIL the unit did not show up in EDL within 1 minutes. LATE', said)


if __name__ == '__main__':
    unittest.main()
