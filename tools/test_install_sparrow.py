#!/usr/bin/env python3
"""Offline tests for tools/install-sparrow.py and tools/sparrow_ext4.py: the partition table and seccfg
checks, the A/B record, the archive /init reads, the ext4 reader, and whole installs (and a dry run)
against a stand-in for mtkclient that reads and writes a file shaped like the clock's eMMC. No clock, no
Lenovo files: the stock partitions are made here with the layout the real ones have. Needs mke2fs
(e2fsprogs) for the ext4 images; the tests that need it are skipped without it.

    python3 tools/test_install_sparrow.py
"""
import glob
import hashlib
import importlib.util
import contextlib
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
from unittest import mock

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
import techo5lib  # noqa: E402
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


# A stand-in for bkerler's mtkclient at the pinned commit, as far as the installer's runner reaches into
# it: mtk.py's "multi" runs each command through DaHandler.handle_da_cmds on one connection, and a failed
# "wo" is only printed (da_wo returns False) before the next command runs. The "eMMC" is an image file.
# FAKE_CID_LATER: the CID every connection after the first gives (another clock); FAKE_NO_CID: none;
# FAKE_FAIL_WO: a file whose write fails; FAKE_BAD_RO: a file whose read back comes out changed.
FAKE_MTK = r'''
import os, sys
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from mtkclient.Library.DA.mtk_da_handler import DaHandler
count = os.environ['FAKE_LOG'] + '.connections'
n = int(open(count).read()) if os.path.exists(count) else 0
open(count, 'w').write(str(n + 1))
if n == 1 and os.environ.get('FAKE_HANG_ONCE'):
    import time
    time.sleep(600)
cid = '' if os.environ.get('FAKE_NO_CID') else (os.environ.get('FAKE_CID_LATER') if n and os.environ.get('FAKE_CID_LATER') else '%s')
class Da:
    pass
class Mtk:
    pass
mtk = Mtk()
mtk.daloader = Da()
mtk.daloader.da = Da()
mtk.daloader.da.emmc = Da()
mtk.daloader.da.emmc.cid = bytes.fromhex(cid) if cid else None
if cid:
    print('EMMC CID:        %%s' %% cid)
class Args:
    pass
handler = DaHandler()
for c in (sys.argv[2] if sys.argv[1] == 'multi' else '').split(';'):
    args = c.split(' ')
    a = Args()
    a.offset, a.length, a.filename, a.parttype = args[1], args[2], args[3], None
    handler.handle_da_cmds(mtk, args[0], a)
''' % CID
FAKE_HANDLER = r'''
import os, sys
class DaHandler:
    def handle_da_cmds(self, mtk, cmd, args):
        with open(os.environ['FAKE_LOG'], 'a') as log:
            log.write(' '.join([cmd, args.offset, args.length, args.filename]) + '\n')
        off, n = int(args.offset), int(args.length)
        if cmd == 'ro':
            with open(os.environ['FAKE_EMMC'], 'rb') as f:
                f.seek(off)
                data = f.read(n)
            if args.filename == os.environ.get('FAKE_BAD_RO'):
                data = b'X' + data[1:]
            with open(args.filename, 'wb') as f:
                f.write(data)
            sys.stdout.write('Dumped offset 0x%x with length 0x%x as %s.\r\n' % (off, n, args.filename))
        elif cmd == 'wo':
            if self.da_wo(start=off, length=n, filename=args.filename, parttype=None):
                print('Wrote %s' % args.filename)
            else:
                print('Failed to write %s' % args.filename)
        else:
            raise SystemExit('fake mtk: %s' % cmd)
    def da_wo(self, start, length, filename, parttype):
        if filename == os.environ.get('FAKE_FAIL_WO'):
            with open(os.environ['FAKE_EMMC'], 'r+b') as f:
                f.seek(start)
                f.write(b'cut off')
            return False
        with open(filename, 'rb') as src:
            data = src.read(length)
        with open(os.environ['FAKE_EMMC'], 'r+b') as f:
            f.seek(start)
            f.write(data)
        return True
'''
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
        self.bt = b'\x7fELFbt vermagic=4.4.95+ SMP preempt' + bytes(3000)
        self.stock = ext4(t, 'system', {ins.KO: self.ko, ins.BT_KO: self.bt, '/system/build.prop': b'ro.product=sparrow\n'}, size=8 * MiB)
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
        os.makedirs(os.path.join(t, 'fake mtkclient', 'mtkclient', 'Library', 'DA'))
        with open(self.mtk, 'w') as f:
            f.write(FAKE_MTK)
        for d in ('mtkclient', 'mtkclient/Library', 'mtkclient/Library/DA'):
            open(os.path.join(t, 'fake mtkclient', d, '__init__.py'), 'w').close()
        with open(os.path.join(t, 'fake mtkclient', 'mtkclient', 'Library', 'DA', 'mtk_da_handler.py'), 'w') as f:
            f.write(FAKE_HANDLER)
        for k in ('FAKE_CID_LATER', 'FAKE_NO_CID', 'FAKE_FAIL_WO', 'FAKE_BAD_RO', 'FAKE_HANG_ONCE'):
            os.environ.pop(k, None)
        with open(os.path.join(t, 'fake mtkclient', 'mtkclient', 'Library', 'mtk_main.py'), 'w') as f:
            f.write(FAKE_MAIN)
        os.environ['FAKE_EMMC'] = self.emmc
        os.environ['FAKE_LOG'] = os.path.join(t, 'mtk.log')
        os.environ['TECHO5_REPLUG_WAIT'] = '0'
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
        self.assertEqual(got['lenovo/modules/btmtksdio.ko'], self.bt)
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

    def test_a_system_without_the_bluetooth_driver_still_installs(self):
        self.assertIsNone(ins.stock_bluetooth(self.store))
        other = os.path.join(self.tmp, 'other.img')
        with open(other, 'wb') as f:
            f.write(self.stock.replace(b'bt vermagic=4.4.95+ ', b'bt vermagic=4.4.22+ '))
        self.assertIsNone(ins.stock_bluetooth(other))
        with open(other, 'wb') as f:
            f.write(self.stock)
        self.assertEqual(ins.stock_bluetooth(other), self.bt)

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

    def test_a_full_backup_never_writes_over_the_one_there(self):
        self.run_install('--name', 'Kitchen')
        folder = [os.path.join(self.tmp, 'backups', d) for d in os.listdir(os.path.join(self.tmp, 'backups'))][0]
        with open(os.path.join(folder, 'system_a.bin'), 'rb') as f:
            stock = f.read()
        os.remove(os.environ['FAKE_LOG'])
        out = self.run_install('--name', 'Office', '--full-backup')
        self.assertIn('it is kept as it is', out)
        with open(os.path.join(folder, 'system_a.bin'), 'rb') as f:
            self.assertEqual(f.read(), stock)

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

    def test_another_clock_on_a_later_connection_stops_before_any_command(self):
        os.environ['FAKE_CID_LATER'] = 'fedcba9876543210fedcba9876543210'
        with self.assertRaises(Exception) as e:
            self.run_install('--name', 'Office')
        self.assertIn('not the clock the first connection reached', str(e.exception))
        self.assertEqual(self.writes(), [])
        with open(os.environ['FAKE_LOG']) as f:
            self.assertEqual([ln.split()[0] for ln in f], ['ro'])  # the first connection's read alone

    def test_a_failed_write_stops_the_run_and_misc_is_not_written(self):
        misc = self.part('misc')
        os.environ['FAKE_FAIL_WO'] = 'sparrow-w-system.img'
        with self.assertRaises(Exception) as e:
            self.run_install('--name', 'Office')
        self.assertIn('failed', str(e.exception))
        self.assertEqual(self.part('misc'), misc)
        self.assertNotIn('sparrow-w-misc.bin', [w[3] for w in self.writes()])

    def test_misc_waits_for_every_other_write_to_read_back(self):
        misc = self.part('misc')
        os.environ['FAKE_BAD_RO'] = 'sparrow-w-system-rb.bin'
        with self.assertRaises(Exception) as e:
            self.run_install('--name', 'Office')
        self.assertIn('did not read back as written', str(e.exception))
        self.assertEqual(self.part('misc'), misc)
        self.assertNotIn('sparrow-w-misc.bin', [w[3] for w in self.writes()])

    def test_every_write_is_read_back_whole(self):
        self.run_install('--name', 'Office')
        with open(os.environ['FAKE_LOG']) as f:
            log = [ln.split() for ln in f]
        for w in [x for x in log if x[0] == 'wo']:
            self.assertIn(['ro', w[1], w[2]], [x[:3] for x in log if x[0] == 'ro'])

    def test_force_without_avb_unlocked_stops(self):
        out = io.StringIO()
        from contextlib import redirect_stdout
        with self.assertRaises(Exception) as e, redirect_stdout(out):
            ins.main(['--system', self.store, '--backups', os.path.join(self.tmp, 'backups'),
                      '--work', os.path.join(self.tmp, 'work'), '--mtk', self.mtk, '--force', '--name', 'Office'])
        self.assertIn('--avb-unlocked', str(e.exception))
        self.assertFalse(os.path.exists(os.environ['FAKE_LOG']))

    def test_a_changed_backup_stops_before_writing(self):
        self.run_install('--name', 'Kitchen', '--dry-run')
        self.run_install('--name', 'Kitchen')
        folder = os.path.join(self.tmp, 'backups', 'sparrow-' + ins.unit_id(CID))
        with open(os.path.join(folder, 'oem_a.bin'), 'r+b') as f:
            f.write(b'changed')
        os.remove(os.environ['FAKE_LOG'])
        with self.assertRaises(Exception) as e:
            self.run_install('--name', 'Office')
        self.assertIn('SHA256SUMS', str(e.exception))
        self.assertEqual(self.writes(), [])

    def test_restore_writes_the_backup_back(self):
        before = {n: self.part(n) for n in ('system_a', 'vbmeta_a', 'misc')}
        self.run_install('--name', 'Office')
        self.assertNotEqual(self.part('system_a'), before['system_a'])
        self.run_install('--restore')
        for n in ('system_a', 'vbmeta_a'):
            self.assertEqual(self.part(n), before[n], n)
        # The backup had slot b active; only slot a is written back, so misc now starts a.
        self.assertEqual(before['misc'][2048:2080], ab([14, 0, 0, 0], [15, 0, 1, 0]))
        self.assertEqual(self.part('misc'), ins.ab_active_a(before['misc']))
        self.assertEqual(self.part('userdata', ins.ARCHIVE_BYTES), bytes(ins.ARCHIVE_BYTES))
        self.assertEqual([w[3] for w in self.writes()][-2:], ['sparrow-r-misc.bin', 'sparrow-r-userdata.bin'])

    def test_restore_refuses_a_misc_without_an_ab_record(self):
        self.run_install('--name', 'Office')
        folder = glob.glob(os.path.join(self.tmp, 'backups', 'sparrow-*'))[0]
        with open(os.path.join(folder, 'misc.bin'), 'r+b') as f:
            f.seek(2048)
            f.write(bytes(32))
        os.remove(os.path.join(folder, 'SHA256SUMS'))
        n = len(self.writes())
        with self.assertRaises(Exception) as e:
            self.run_install('--restore', '--backup', folder)
        self.assertIn('no A/B record', str(e.exception))
        self.assertEqual(len(self.writes()), n)

    def test_the_screen_shows_steps_and_progress_and_mtkclient_goes_to_its_log(self):
        out = self.run_install('--name', 'Office')
        self.assertIn('ACTION NEEDED', out)
        self.assertIn('found the clock', out)
        self.assertIn('100%', out)
        # mtkclient ends its lines with \r\n on Windows: each finished read and write still counts, so the
        # line moves on. Counted from the text itself: which labels the screen shows depends on how the
        # output happens to arrive, and under load a step can pass between two looks at it.
        crlf = ('Dumped offset 0x0 with length 0x1000 as sparrow-r-misc.bin.\r\n'
                'Wrote sparrow-w-vbmeta.bin to offset 0x2000 with length 0x1000\r\n'
                'Wrote sparrow-w-misc.bin to offset 0x0 with length 0x1000\r\n'
                'Wrote sparrow-w-oem.bin\r\n')
        self.assertEqual(len(ins.DONE_OP.findall(crlf)), 4)
        self.assertNotIn('EMMC CID', out)
        with open(os.path.join(self.tmp, 'work', 'mtkclient.log')) as f:
            log = f.read()
        self.assertIn('EMMC CID', log)
        self.assertNotRegex(log, r'EMMC CID:\s*[0-9a-fA-F]{32}')  # the unit's own number
        # the second connection takes the clock up again without a catch: connect, then start it
        self.assertEqual(out.count('ACTION NEEDED'), 2)

    def test_a_reconnect_that_does_not_answer_asks_for_a_catch_and_writes_nothing_before(self):
        os.environ['FAKE_HANG_ONCE'] = '1'
        saved, ins.Mtk.RECONNECT = ins.Mtk.RECONNECT, 2
        try:
            out = self.run_install('--name', 'Office')
        finally:
            ins.Mtk.RECONNECT = saved
            del os.environ['FAKE_HANG_ONCE']
        self.assertIn('The clock did not answer', out)
        self.assertEqual(out.count('ACTION NEEDED'), 4)
        with open(os.environ['FAKE_LOG'] + '.connections') as f:
            self.assertGreaterEqual(int(f.read()), 3)
        self.assertEqual(self.part('misc')[2048:2080], ab([15, 7, 0, 0], [14, 0, 1, 0]))

    def test_another_mtkclient_commit_is_refused(self):
        d = os.path.dirname(self.mtk)
        git = ['git', '-C', d, '-c', 'user.name=t', '-c', 'user.email=t@example.com']
        subprocess.run(git + ['init', '-q'], check=True)
        subprocess.run(git + ['add', '-A'], check=True)
        subprocess.run(git + ['commit', '-q', '-m', 'x'], check=True)
        with self.assertRaises(Exception) as e:
            self.run_install('--name', 'Office')
        self.assertIn('not %s' % ins.MTK_COMMIT[:12], str(e.exception))
        self.assertFalse(os.path.exists(os.environ['FAKE_LOG']))

    def hand_backup(self, gpt=True):
        hand = os.path.join(self.tmp, 'hand')
        os.makedirs(hand)
        for n in ins.BACKUP_PARTS:
            with open(os.path.join(hand, n + '.bin'), 'wb') as f:
                f.write(self.part(n))
        if gpt:  # as mtkclient's rl writes it: sectors 0 to 32
            with open(self.emmc, 'rb') as src, open(os.path.join(hand, 'gpt.bin'), 'wb') as f:
                f.write(src.read(33 * SECTOR))
        return hand

    def test_a_backup_made_by_hand_of_another_clock_is_refused(self):
        hand = self.hand_backup()
        with open(os.path.join(hand, 'gpt.bin'), 'r+b') as f:
            f.seek(SECTOR + 56)
            f.write(uuid.uuid4().bytes_le)
        with self.assertRaises(Exception) as e:
            self.run_install('--name', 'Kitchen', '--backup', hand)
        self.assertIn('another clock', str(e.exception))
        self.assertEqual(self.writes(), [])

    def test_a_backup_made_by_hand_without_gpt_is_refused(self):
        with self.assertRaises(Exception) as e:
            self.run_install('--name', 'Kitchen', '--backup', self.hand_backup(gpt=False))
        self.assertIn('gpt.bin', str(e.exception))
        self.assertEqual(self.writes(), [])

    def test_a_backup_made_by_hand_is_taken_with_a_note(self):
        hand = self.hand_backup()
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


class ReconnectDeadline(unittest.TestCase):
    """mtkclient's output that reached the queue before the reconnect deadline is read before the
    connection is stopped: one that has started writing is never stopped mid-write."""

    def run_with(self, chunks):
        import queue
        import unittest.mock as mock

        class LateQueue(queue.Queue):
            # Its first get finds nothing, as when the output lands just as the deadline passes.
            first = True

            def get(self, block=True, timeout=None):
                if LateQueue.first and timeout is not None:
                    LateQueue.first = False
                    import time as _t
                    _t.sleep(0.3)  # the pump has put every chunk by now
                    raise queue.Empty
                return super().get(block, timeout)

        class Proc:
            returncode = 0

            def __init__(self):
                self.stdout = io.BytesIO(b''.join(chunks))
                self.killed = False

            def kill(self):
                self.killed = True

            def wait(self):
                return 0

        proc = Proc()
        clock = iter([0.0] + [1000.0] * 100)
        tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, tmp)
        m = ins.Mtk(None, verbose=True)
        with mock.patch.object(ins.subprocess, 'Popen', return_value=proc), \
                mock.patch('queue.Queue', LateQueue), \
                mock.patch.object(ins.time, 'time', side_effect=lambda: next(clock)), \
                contextlib.redirect_stdout(io.StringIO()):
            got = m.run(tmp, 'wo', {}, [('wo', 0, 1, 'sparrow-w-x.bin')], ins.Mtk.RECONNECT)
        return proc, got

    def test_a_write_queued_at_the_deadline_goes_on(self):
        proc, got = self.run_with([b'DaHandler - Writing sector 0\n'])
        self.assertFalse(proc.killed, 'stopped a connection that had started writing')
        self.assertIsNotNone(got)

    def test_nothing_from_the_clock_by_the_deadline_is_stopped(self):
        proc, got = self.run_with([b'waiting for the device\n'])
        self.assertIsNone(got)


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

    def test_the_avb_question_takes_any_case_and_a_second_try(self):
        answers = iter(['unlockd', 'Unlocked'])
        saved = ins.interactive
        ins.interactive = lambda: True
        import builtins
        real = builtins.input
        builtins.input = lambda prompt='': next(answers)
        try:
            with contextlib.redirect_stdout(io.StringIO()):
                ins.confirm_avb()
        finally:
            builtins.input = real
            ins.interactive = saved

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
class UserNamespace(unittest.TestCase):
    def said(self, code, sysctl):
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, 'sysctl')
            if sysctl is not None:
                with open(path, 'w') as f:
                    f.write(sysctl + '\n')
            with mock.patch.object(ins, 'USERNS_SYSCTL', path), \
                    mock.patch.object(ins.subprocess, 'run', return_value=mock.Mock(returncode=code)):
                try:
                    ins.check_userns()
                except techo5lib.Fail as e:
                    return str(e)
            return None

    def test_a_namespace_with_rights_passes_whatever_the_rule_says(self):
        self.assertIsNone(self.said(0, '1'))

    def test_the_apparmor_rule_is_named(self):
        self.assertIn('--build-only', self.said(1, '1'))
        self.assertIn('sysctl', self.said(1, '1'))

    def test_another_refusal_does_not_blame_apparmor(self):
        for v in ('0', None):
            self.assertNotIn('AppArmor', self.said(1, v))
            self.assertIn('user namespaces', self.said(1, v))

    def test_a_computer_without_unshare_is_told_what_to_install(self):
        with mock.patch.object(ins.subprocess, 'run', side_effect=FileNotFoundError('unshare')):
            with self.assertRaises(techo5lib.Fail) as caught:
                ins.check_userns()
        self.assertIn('util-linux', str(caught.exception))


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
