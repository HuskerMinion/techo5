#!/usr/bin/env python3
"""Offline tests for tools/install-sparrow.py and tools/sparrow_ext4.py: the partition table and seccfg
checks, the A/B record, the archive /init reads, the ext4 reader, and whole installs (and a dry run)
against a stand-in for mtkclient that reads and writes a file shaped like the clock's eMMC. No clock, no
Lenovo files: the stock partitions are made here with the layout the real ones have. Needs mke2fs
(e2fsprogs) for the ext4 images; the tests that need it are skipped without it.

    python3 tools/test_install_sparrow.py
"""
import hashlib
import importlib.util
import io
import os
import shutil
import struct
import subprocess
import sys
import tarfile
import tempfile
import unittest
import uuid
import zipfile
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
sys.dont_write_bytecode = True


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    return m


ins = load(os.path.join(HERE, 'install-sparrow.py'), 'install_sparrow')
ts = load(os.path.join(HERE, 'test_sparrow.py'), 'test_sparrow_shapes')
from sparrow_ext4 import Ext4, Ext4Error  # noqa: E402

MKE2FS = shutil.which('mke2fs')


def rd(path, mode='rb'):
    with open(path, mode) as f:
        return f.read()
SECTOR = 512
CID = '0123456789abcdef0123456789abcdef'
KiB, MiB = 1024, 1 << 20

# The clock's 29 partitions in order, with sizes small enough for a test (the real system_a is 512 MiB).
SMALL_DM = 16384  # dm-0 for the test: 8 MiB
LAYOUT = [('proinfo', 4 * KiB), ('nvram', 4 * KiB), ('misc', 64 * KiB), ('kb', 4 * KiB), ('dkb', 4 * KiB),
          ('seccfg', 8 * KiB), ('para', 4 * KiB), ('frp', 4 * KiB), ('metadata', 4 * KiB), ('logo', 4 * KiB),
          ('lk_a', 4 * KiB), ('lk_b', 4 * KiB), ('tee_a', 4 * KiB), ('tee_b', 4 * KiB), ('boot_a', 64 * KiB),
          ('boot_b', 64 * KiB), ('system_a', 8 * MiB), ('system_b', 4 * KiB), ('vbmeta_a', 64 * KiB),
          ('vbmeta_b', 4 * KiB), ('vendor_a', 4 * KiB), ('vendor_b', 4 * KiB), ('oem_bootloader_a', 4 * KiB),
          ('oem_bootloader_b', 4 * KiB), ('factory', 4 * KiB), ('factory_bootloader', 4 * KiB),
          ('oem_a', 4 * MiB), ('oem_b', 4 * KiB), ('userdata', 8 * MiB)]


def gpt_for(layout):
    """The primary GPT (sectors 0 to 33) and each partition's first sector."""
    first, ents, where = 2048, bytearray(128 * 128), {}
    for i, (name, size) in enumerate(layout):
        n = size // SECTOR
        e = bytearray(128)
        e[0:16] = uuid.UUID('0fc63daf-8483-4772-8e79-3d69d8477de4').bytes_le
        e[16:32] = uuid.uuid4().bytes_le
        struct.pack_into('<QQ', e, 32, first, first + n - 1)
        e[56:56 + 2 * len(name)] = name.encode('utf-16-le')
        ents[i * 128:(i + 1) * 128] = e
        where[name] = first
        first += n
    hdr = bytearray(92)
    hdr[0:8] = b'EFI PART'
    struct.pack_into('<IIIIQQQQ', hdr, 8, 0x10000, 92, 0, 0, 1, first + 33, 34, first)
    hdr[56:72] = uuid.uuid4().bytes_le
    struct.pack_into('<QIII', hdr, 72, 2, 128, 128, zlib.crc32(bytes(ents)))
    struct.pack_into('<I', hdr, 16, zlib.crc32(bytes(hdr)))
    head = bytearray(34 * SECTOR)
    head[SECTOR:SECTOR + 92] = hdr
    head[2 * SECTOR:2 * SECTOR + len(ents)] = ents
    return bytes(head), where, first + 33


def ab(a, b):
    body = b'\0AB0' + bytes([1, 0, 0, 0]) + bytes(a) + bytes(b) + bytes(12)
    return body + struct.pack('>I', zlib.crc32(body))


def seccfg(state):
    d = bytearray(SECTOR)
    d[0:4], d[0x18:0x1C] = b'MMMM', b'EEEE'
    struct.pack_into('<II', d, 4, 4, 0x3C)
    struct.pack_into('<I', d, 0x0C, state)
    return bytes(d)


def ext4(tmp, name, files, label='', size=4 * MiB):
    src = os.path.join(tmp, name + '.d')
    for path, data in files.items():
        p = os.path.join(src, path.lstrip('/'))
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, 'wb') as f:
            f.write(data)
    os.makedirs(src, exist_ok=True)
    img = os.path.join(tmp, name + '.img')
    subprocess.run(['mke2fs', '-q', '-F', '-t', 'ext4', '-b', '4096', '-L', label, '-d', src, img,
                    str(size // 1024) + 'k'], check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    with open(img, 'rb') as f:
        return f.read()


FAKE_MTK = r'''
import os, sys
cmds = sys.argv[2] if sys.argv[1] == 'multi' else ''
emmc = os.environ['FAKE_EMMC']
if not os.environ.get('FAKE_NO_CID'):
    print('EMMC CID:        %s')
for c in cmds.split(';'):
    args = c.split(' ')
    with open(os.environ['FAKE_LOG'], 'a') as log:
        log.write(' '.join(args) + '\n')
    if args[0] == 'ro':
        off, n, out = int(args[1]), int(args[2]), args[3]
        with open(emmc, 'rb') as f:
            f.seek(off)
            data = f.read(n)
        with open(out, 'wb') as f:
            f.write(data)
    elif args[0] == 'wo':
        off, n, src = int(args[1]), int(args[2]), args[3]
        with open(src, 'rb') as f:
            data = f.read(n)
        with open(emmc, 'r+b') as f:
            f.seek(off)
            f.write(data)
    else:
        sys.exit('fake mtk: %%s' %% args[0])
''' % CID
FAKE_MAIN = 'class ArgHandler:\n    def __init__(self, args, config):\n        pass\n'


@unittest.skipUnless(MKE2FS, 'needs mke2fs')
class Install(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        t = self.tmp
        self.ko = b'\x7fELF' + os.urandom(300 * KiB) + b'vermagic=4.4.95+ SMP preempt mod_unload ARMv7 p2v8 \0'
        tables = {'AMPLIFIER_HIZ_STATE': [[0x00, 0x00], [0x7F, 0x00]], 'AMP_INIT': [[0x03, 0x02], [0x01, 0x11]],
                  'MIC_ADC_INIT': [[0x00, 0x00], [0x01, 0x01]]}
        apk = io.BytesIO()
        with zipfile.ZipFile(apk, 'w') as z:
            z.writestr('classes.dex', ts.make_dex(tables))
        self.stock = ext4(t, 'system', {ins.KO: self.ko, '/system/build.prop': b'ro.product=sparrow\n'}, size=8 * MiB)
        oem = ext4(t, 'oem', {ins.OEM_APK: apk.getvalue()})
        self.store = os.path.join(t, 'store.img')
        with open(self.store, 'wb') as f:
            f.write(ext4(t, 'store', {'/init': b'#!/bin/busybox.static sh\n', '/.techo5-store': b'board=sparrow\n',
                                      '/lenovo/modules/.keep': b''}, label='techo5-store', size=2 * MiB))
        head, self.at, total = gpt_for(LAYOUT)
        self.emmc = os.path.join(t, 'emmc.img')
        with open(self.emmc, 'wb') as f:
            f.truncate(total * SECTOR)
            f.write(head)

            def put(name, data):
                f.seek(self.at[name] * SECTOR)
                f.write(data)
            put('misc', bytes(2048) + ab([14, 0, 0, 0], [15, 0, 1, 0]))
            put('seccfg', seccfg(3))
            put('boot_a', b'ANDROID!' + bytes(100))
            put('system_a', self.stock)
            put('vbmeta_a', ts.vbmeta())
            put('oem_a', oem)
            put('userdata', b'\xa5' * MiB)
        self.mtk = os.path.join(t, 'fake mtkclient', 'mtk.py')
        os.makedirs(os.path.join(t, 'fake mtkclient', 'mtkclient', 'Library'))
        with open(self.mtk, 'w') as f:
            f.write(FAKE_MTK)
        for d in ('mtkclient', 'mtkclient/Library'):
            open(os.path.join(t, 'fake mtkclient', d, '__init__.py'), 'w').close()
        with open(os.path.join(t, 'fake mtkclient', 'mtkclient', 'Library', 'mtk_main.py'), 'w') as f:
            f.write(FAKE_MAIN)
        os.environ['FAKE_EMMC'] = self.emmc
        os.environ['FAKE_LOG'] = os.path.join(t, 'mtk.log')
        self.saved = ins.DM_SECTORS
        ins.DM_SECTORS = SMALL_DM

    def tearDown(self):
        ins.DM_SECTORS = self.saved
        shutil.rmtree(self.tmp)

    def part(self, name, n=None):
        size = dict(LAYOUT)[name]
        with open(self.emmc, 'rb') as f:
            f.seek(self.at[name] * SECTOR)
            return f.read(n or size)

    def run_install(self, *extra):
        out = io.StringIO()
        argv = ['--system', self.store, '--backups', os.path.join(self.tmp, 'backups'),
                '--work', os.path.join(self.tmp, 'work'), '--mtk', self.mtk, '--force', '--avb-unlocked'] + list(extra)
        from contextlib import redirect_stdout
        with redirect_stdout(out):
            ins.main(argv)
        return out.getvalue()

    def writes(self):
        with open(os.environ['FAKE_LOG']) as f:
            return [ln.split() for ln in f if ln.startswith('wo ')]

    def test_an_install_writes_vbmeta_the_store_the_archive_and_slot_a(self):
        before = {n: self.part(n) for n in ('boot_a', 'oem_a', 'seccfg', 'vendor_a')}
        self.run_install('--name', 'Kitchen')
        # vbmeta: the linear table, the same length
        lines = ts.lines_of(self.part('vbmeta_a'))
        self.assertTrue(lines[0][1].startswith('dm="1 vroot none rw 1,0 1031864 linear '), lines[0])
        # system_a: the store image
        self.assertEqual(self.part('system_a', os.path.getsize(self.store)), rd(self.store))
        # userdata: the archive, read as /init reads it
        with tarfile.open(fileobj=io.BytesIO(self.part('userdata', ins.ARCHIVE_BYTES))) as t:
            got = {m.name: t.extractfile(m).read() for m in t.getmembers() if m.isfile()}
        self.assertEqual(got['settings/name'], b'Kitchen\n')
        self.assertTrue(ins.valid_api_key(got['settings/psk'].decode().strip()))
        self.assertEqual(got['lenovo/modules/wlan_drv_gen4_mt7668.ko'], self.ko)
        self.assertEqual(got['lenovo/amp_init.bin'], bytes([0x03, 0x02, 0x01, 0x11]))
        self.assertIn('lenovo/silence.wav', got)
        # misc: slot a first, with its tries; b below it
        self.assertEqual(self.part('misc')[2048:2080], ab([15, 7, 0, 0], [14, 0, 1, 0]))
        # nothing else written
        for n, data in before.items():
            self.assertEqual(self.part(n), data, n)
        offs = sorted(int(w[1]) for w in self.writes())
        self.assertEqual(offs, sorted(self.at[n] * SECTOR for n in ('misc', 'system_a', 'vbmeta_a', 'userdata')))
        # the backup: stock, verified, and the key beside it
        folder = os.path.join(self.tmp, 'backups', 'sparrow-' + ins.unit_id(CID))
        self.assertEqual(rd(os.path.join(folder, 'system_a.bin'))[:len(self.stock)], self.stock)
        self.assertTrue(os.path.exists(os.path.join(folder, 'verified')))
        self.assertEqual(rd(os.path.join(folder, 'home-assistant.key'), 'r').strip(),
                         got['settings/psk'].decode().strip())

    def test_the_init_reads_the_archive_the_installer_wrote(self):
        self.run_install('--name', 'Kitchen')
        src = rd(os.path.join(HERE, 'linux', 'sparrow', 'init'), 'r')
        start = src.index('INSTALLED=\nNEW_DATA=')
        block = src[start:src.index('\nfi\n', start) + 4].replace('/tmp/install', os.path.join(self.tmp, 'unpacked'))
        ud = os.path.join(self.tmp, 'userdata')
        with open(ud, 'wb') as f:
            f.write(self.part('userdata'))
        r = subprocess.run(['/bin/sh', '-c', 'crumb() { :; }\nDATA_DEV="$1"\n' + block + '\necho "$INSTALLED"', 'sh', ud],
                           capture_output=True, text=True)
        self.assertEqual(r.stdout.strip(), '1', r.stderr)
        with open(os.path.join(self.tmp, 'unpacked', 'lenovo', 'modules', 'wlan_drv_gen4_mt7668.ko'), 'rb') as f:
            self.assertEqual(f.read(), self.ko)

    def test_a_dry_run_writes_nothing(self):
        h = hashlib.sha256(rd(self.emmc)).hexdigest()
        out = self.run_install('--name', 'Kitchen', '--dry-run')
        self.assertIn('Nothing was written', out)
        self.assertEqual(hashlib.sha256(rd(self.emmc)).hexdigest(), h)
        self.assertEqual(self.writes(), [])

    def test_a_second_install_uses_the_first_backup(self):
        self.run_install('--name', 'Kitchen')
        os.remove(os.environ['FAKE_LOG'])
        out = self.run_install('--name', 'Office')
        self.assertIn('a verified backup of this clock is there already', out)
        with tarfile.open(fileobj=io.BytesIO(self.part('userdata', ins.ARCHIVE_BYTES))) as t:
            self.assertEqual(t.extractfile('settings/name').read(), b'Office\n')
            self.assertEqual(t.extractfile('lenovo/modules/wlan_drv_gen4_mt7668.ko').read(), self.ko)

    def test_a_clock_already_running_techo5_needs_the_old_backup(self):
        with open(self.emmc, 'r+b') as f:
            f.seek(self.at['system_a'] * SECTOR)
            f.write(rd(self.store))
        with self.assertRaises(ins.Fail if hasattr(ins, 'Fail') else Exception) as e:
            self.run_install('--name', 'Kitchen')
        self.assertIn('not stock Android', str(e.exception))
        self.assertEqual(self.writes(), [])

    def test_a_clock_left_in_download_mode_is_told_apart(self):
        # Caught while still in download mode from an earlier run, it answers without the CID.
        os.environ['FAKE_NO_CID'] = '1'
        try:
            with self.assertRaises(Exception) as e:
                self.run_install('--name', 'Office')
        finally:
            del os.environ['FAKE_NO_CID']
        self.assertIn('download mode', str(e.exception))
        self.assertEqual(self.writes(), [])

    def test_a_backup_made_by_hand_is_taken_with_a_note(self):
        hand = os.path.join(self.tmp, 'hand')
        os.makedirs(hand)
        for n in ins.BACKUP_PARTS:
            with open(os.path.join(hand, n + '.bin'), 'wb') as f:
                f.write(self.part(n))
        with open(self.emmc, 'r+b') as f:
            f.seek(self.at['system_a'] * SECTOR)
            f.write(rd(self.store))
        out = self.run_install('--name', 'Kitchen', '--backup', hand)
        self.assertIn('was not made by this installer', out)
        with tarfile.open(fileobj=io.BytesIO(self.part('userdata', ins.ARCHIVE_BYTES))) as t:
            self.assertEqual(t.extractfile('lenovo/modules/wlan_drv_gen4_mt7668.ko').read(), self.ko)

    def test_a_locked_bootloader_stops_it(self):
        with open(self.emmc, 'r+b') as f:
            f.seek(self.at['seccfg'] * SECTOR)
            f.write(seccfg(1))
        with self.assertRaises(Exception) as e:
            self.run_install('--name', 'Kitchen')
        self.assertIn('locked', str(e.exception))
        self.assertEqual(self.writes(), [])

    def test_a_store_with_lenovo_files_is_refused(self):
        with open(self.store, 'wb') as f:
            f.write(ext4(self.tmp, 'store2', {'/init': b'x', '/.techo5-store': b'board=sparrow\n',
                                              '/lenovo/modules/wlan_drv_gen4_mt7668.ko': b'ko'},
                         label='techo5-store', size=2 * MiB))
        with self.assertRaises(Exception) as e:
            self.run_install('--name', 'Kitchen')
        self.assertIn('-u none', str(e.exception))


class Checks(unittest.TestCase):
    def test_the_clock_layout_is_known_and_another_is_not(self):
        head, _, _ = gpt_for(LAYOUT)
        parts = ins.read_gpt(head)
        saved, ins.DM_SECTORS = ins.DM_SECTORS, SMALL_DM
        try:
            self.assertEqual(ins.check_layout(parts), '')
            self.assertIn('userdata', ins.check_layout(ins.read_gpt(gpt_for(LAYOUT[:-1])[0])))
            self.assertIn('partitions', ins.check_layout(ins.read_gpt(gpt_for(LAYOUT + [('extra', 4096)])[0])))
        finally:
            ins.DM_SECTORS = saved
        bad = bytearray(head)
        bad[2 * SECTOR + 60] ^= 1
        with self.assertRaises(ins.GPTError):
            ins.read_gpt(bytes(bad))

    def test_seccfg(self):
        self.assertTrue(ins.seccfg_unlocked(seccfg(3)))
        self.assertFalse(ins.seccfg_unlocked(seccfg(1)))
        self.assertIsNone(ins.seccfg_unlocked(bytes(SECTOR)))

    def test_slot_a_made_active_and_a_record_it_does_not_know_left_alone(self):
        misc = bytes(2048) + ab([14, 0, 0, 0], [15, 0, 1, 0]) + bytes(100)
        out = ins.ab_active_a(misc)
        self.assertEqual(out[2048:2080], ab([15, 7, 0, 0], [14, 0, 1, 0]))
        self.assertEqual(out[:2048] + out[2080:], misc[:2048] + misc[2080:])
        broken = bytearray(misc)
        broken[2060] ^= 1
        self.assertIsNone(ins.ab_active_a(bytes(broken)))

    def test_the_archive_holds_settings_and_files_and_is_padded(self):
        data = ins.archive({'name': 'Den\n'}, {'amp_init.bin': b'\1\2'})
        self.assertEqual(len(data), ins.ARCHIVE_BYTES)
        self.assertEqual(data[257:262], b'ustar')
        with tarfile.open(fileobj=io.BytesIO(data)) as t:
            self.assertEqual(sorted(t.getnames()), ['lenovo/amp_init.bin', 'settings/name'])
        with self.assertRaises(Exception):
            ins.archive({}, {'big': bytes(ins.ARCHIVE_BYTES)})


@unittest.skipUnless(MKE2FS, 'needs mke2fs')
class Ext4Reader(unittest.TestCase):
    def test_files_read_back_from_each_kind_of_image(self):
        files = {'/a/b/c.ko': os.urandom(2500 * KiB), '/small': b'hi', '/mid': os.urandom(70 * KiB)}
        files.update({'/many/f%d' % i: b'%d' % i for i in range(300)})
        with tempfile.TemporaryDirectory() as t:
            for kind, block, opts in (('ext4', '4096', []), ('ext4', '1024', []), ('ext2', '1024', []),
                                      ('ext3', '4096', []), ('ext4', '4096', ['-O', '^64bit'])):
                src = os.path.join(t, 'src')
                shutil.rmtree(src, ignore_errors=True)
                for p, d in files.items():
                    os.makedirs(os.path.dirname(src + p), exist_ok=True)
                    with open(src + p, 'wb') as f:
                        f.write(d)
                img = os.path.join(t, 'img')
                if os.path.exists(img):
                    os.remove(img)
                subprocess.run(['mke2fs', '-q', '-t', kind, '-b', block] + opts + ['-d', src, img, '16M'],
                               check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                with open(img, 'rb') as f:
                    e = Ext4(f)
                    for p in ('/a/b/c.ko', '/small', '/mid', '/many/f299'):
                        self.assertEqual(e.read(p), files[p], (kind, block, opts, p))
                    with self.assertRaises(Ext4Error):
                        e.read('/a/b/missing')
                    with self.assertRaises(Ext4Error):
                        e.read('/a/b')


if __name__ == '__main__':
    unittest.main()
