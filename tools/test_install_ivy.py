#!/usr/bin/env python3
"""Offline tests for tools/install-ivy.py: the Smart Display 7's partition table, the check of slot a, both of
Lenovo's firmwares, and whole installs, dry runs and restores against test_install_sparrow.py's stand-in for
mtkclient. No display, no Lenovo files: the firmware is made here, with the shapes the real one has. Needs
mke2fs (e2fsprogs) for the ext4 images.

    python3 tools/test_install_ivy.py
"""
import contextlib
import glob
import gzip
import hashlib
import io
import json
import os
import shutil
import struct
import subprocess
import sys
import tarfile
import tempfile
import time
import unittest
import zipfile
from unittest import mock

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
sys.dont_write_bytecode = True
import test_install_sparrow as tis  # noqa: E402

ts = tis.ts
ivy = tis.load(os.path.join(HERE, 'install-ivy.py'), 'install_ivy')
base = ivy.base
KiB, MiB, SECTOR, CID = 1024, 1 << 20, 512, tis.CID

SIZES = dict(tis.LAYOUT, misc=1 * MiB, seccfg=8 * KiB, lk_a=8 * KiB, lk_b=8 * KiB, tee_a=8 * KiB, tee_b=8 * KiB,
             boot_a=256 * KiB, vendor_a=1 * MiB, system_a=8 * MiB, oem_a=4 * MiB, userdata=8 * MiB)
SMALL = [(n, SIZES[n]) for n, _, _ in ivy.LAYOUT]
VERMAGIC = b'4.4.95+ SMP preempt mod_unload aarch64'
FACTORY = {'MIC_ADC_INIT': [[0, 0], [1, 1], [0x1b, 0x4c]], 'AMPLIFIER_HIZ_STATE': [[0, 0], [0x7f, 0]],
           'AMP_INIT': [[3, 2], [1, 0x11]]}
RETAIL = {'MIC_ADC_INIT': [[0, 0], [1, 1], [0x1b, 0x3c], [0x40, 0]], 'AMPLIFIER_HIZ_STATE': [[0, 0], [0x7f, 1]],
          'AMP_INIT': [[3, 2], [1, 0x12]]}


def crcs(seed):
    """The symbol versions of one made-up kernel."""
    return {'sym_%04d' % i: struct.unpack('<I', hashlib.md5(b'%d %d' % (seed, i)).digest()[:4])[0]
            for i in range(1200)}


def boot(versions):
    """A boot image whose arm64 kernel exports versions, with the tables kernel-info.py reads."""
    start, at = 0xffffff8008080000, 4096
    names = sorted(versions)
    strings, where = bytearray(b'\0'), []
    for n in names:
        where.append(len(strings))
        strings += n.encode() + b'\0'
    strings += bytes(-len(strings) % 8)
    text = at + len(names) * 24
    img = bytearray(at) + bytes(len(names) * 16) + b''.join(struct.pack('<Q', versions[n]) for n in names) + strings
    img[56:60] = b'ARMd'
    for i, w in enumerate(where):
        img += struct.pack('<QQQ', start + at + 16 * i, 0x403, start + 64)
        img += struct.pack('<QQQ', start + at + 16 * i + 8, 0x403, start + text + w)
    img += b'IKCFG_ST' + gzip.compress(b'CONFIG_ARM64=y\n')
    head = bytearray(2048)
    head[:8] = b'ANDROID!'
    struct.pack_into('<I', head, 36, 2048)
    return bytes(head) + gzip.compress(bytes(img), mtime=0)


def module(versions, names, pad=0):
    """An arm64 module that imports names at versions, as far as check-modules.py reads one."""
    strtab, symtab = bytearray(b'\0'), bytearray(24)
    for n in names:
        symtab += struct.pack('<IBBHQQ', len(strtab), 0x10, 0, 0, 0, 0)
        strtab += n.encode() + b'\0'
    secs = [('', b''), ('.modinfo', b'vermagic=' + VERMAGIC + b' \0'),
            ('__versions', b''.join(struct.pack('<Q56s', versions[n], n.encode()) for n in names)),
            ('.strtab', bytes(strtab)), ('.symtab', bytes(symtab)), ('.data', os.urandom(pad))]
    shstr = b''.join(n.encode() + b'\0' for n, _ in secs) + b'.shstrtab\0'
    secs.append(('.shstrtab', shstr))
    body, heads, name = bytearray(64), b'', 0
    for n, data in secs:
        heads += struct.pack('<IIQQQQIIQQ', name, 1 if n else 0, 0, 0, len(body), len(data), 0, 0, 1, 0)
        name += len(n) + 1
        body += data
    body[:6] = b'\x7fELF\x02\x01'
    struct.pack_into('<Q', body, 0x28, len(body))
    struct.pack_into('<HHH', body, 0x3a, 64, len(secs), len(secs) - 1)
    return bytes(body) + heads


def dex(cls, tables):
    with mock.patch.object(ts, 'CLASS', cls):
        d = bytearray(ts.make_dex(tables))
    d[:8] = b'dex\n035\0'
    struct.pack_into('<I', d, 0x20, len(d))
    return bytes(d)


def tree_root(data, salt):
    """dm-verity's root digest, the plain way."""
    blocks = [data[i:i + 4096] for i in range(0, len(data), 4096)]
    while True:
        out = b''.join(hashlib.sha1(salt + b.ljust(4096, b'\0')).digest() + bytes(12) for b in blocks)
        if len(blocks) == 1:
            return out[:20]
        blocks = [out[i:i + 4096] for i in range(0, len(out), 4096)]


def vbmeta(images):
    """A signed vbmeta (its signature is not checked, its checksum is) for name -> image."""
    descs = b''.join(ts.cmdline_desc(f, s) for f, s in ((1, ts.VERITY), (2, ts.PLAIN)))
    for name, data in images.items():
        salt, n = hashlib.sha1(name.encode()).digest(), name.encode()
        if name == 'boot':
            d = struct.pack('>Q32sIII', len(data), b'sha256', len(n), len(salt), 32) + bytes(64)
            tag, d = 2, d + n + salt + hashlib.sha256(salt + data).digest()
        else:
            d = struct.pack('>IQQQIIIQQ32sIII', 1, len(data), len(data), 0, 4096, 4096, 0, 0, 0, b'sha1', len(n),
                            len(salt), 20) + bytes(64)
            tag, d = 1, d + n + salt + tree_root(data, salt)
        d += bytes(-len(d) % 8)
        descs += struct.pack('>QQ', tag, len(d)) + d
    aux = descs + bytes(-len(descs) % 64)
    h = bytearray(256)
    h[:4] = b'AVB0'
    struct.pack_into('>QQIQQ', h, 12, 64, len(aux), 1, 0, 32)
    struct.pack_into('>QQ', h, 96, 0, len(descs))
    return bytes(h) + hashlib.sha256(bytes(h) + aux).digest() + bytes(32) + aux


# The Smart Clock tests' stand-in for mtkclient, with a display that can go away. FAKE_GONE, on the first
# connection (FAKE_GONE_ALWAYS: on each): idle, it does not answer the read that keeps the connection alive;
# hang, that read never returns; ro or wo NAME, it goes in the middle of that one.
FAKE_ALIVE = """
gone = os.environ.get('FAKE_GONE', '') if n == 0 or os.environ.get('FAKE_GONE_ALWAYS') else ''
os.environ['FAKE_GONE'] = gone
def readflash(addr, length, filename, parttype, display):
    with open(os.environ['FAKE_LOG'] + '.alive', 'a') as f:
        f.write('.')
    if gone == 'hang':
        import time
        time.sleep(600)
    return b'' if gone == 'idle' else bytes(length)
mtk.daloader.readflash = readflash
"""
FAKE_CUT = """        off, n = int(args.offset), int(args.length)
        if os.environ['FAKE_GONE'] == 'ro ' + args.filename:
            open(args.filename, 'wb').write(b'cut off')
            print('Failed to dump offset')
            return
        if os.environ['FAKE_GONE'] == 'wo ' + args.filename:
            self.da_wo(start=off, length=n // 2, filename=args.filename, parttype=None)
            os._exit(1)
        off, n = int(args.offset)"""


@unittest.skipUnless(tis.MKE2FS, 'needs mke2fs')
class Install(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.shared = tempfile.mkdtemp()
        cls.kernel, cls.other = crcs(1), crcs(2)
        cls.ko = module(cls.kernel, ['sym_0001', 'sym_0700'], 300 * KiB)
        cls.bt = module(cls.kernel, ['sym_0002'], 3000)
        vdex = b'vdex' + bytes(60) + dex('Lcom/yha/factory/domain/Lenovo;', FACTORY)
        prop = {'/system/build.prop': b'ro.build.id=X\nro.product.device=mt8167s_xl\n'}
        cls.system = {
            'factory': cls.ext4('sys-f', {**prop, base.KO: cls.ko, base.BT_KO: cls.bt, ivy.VDEX: vdex}, 8 * MiB),
            'retail': cls.ext4('sys-r', {**prop, base.KO: cls.ko, base.BT_KO: cls.bt}, 8 * MiB),
            'clock': cls.ext4('sys-c', {'/system/build.prop': b'ro.product.device=mt8167s_som\n', base.KO: cls.ko,
                                        ivy.VDEX: vdex}, 8 * MiB)}
        cls.oem = cls.oem_image(RETAIL)
        cls.vendor = cls.ext4('vendor', {'/etc/mixer_paths_0.xml': b'<mixer/>'}, MiB)
        cls.store = cls.store_image('store', [module(cls.kernel, ['sym_0003'])] * 3)

    @classmethod
    def ext4(cls, name, files, size, label=''):
        return tis.ext4(cls.shared, name, files, label=label, size=size)

    @classmethod
    def oem_image(cls, tables, name='Ivy'):
        apk = io.BytesIO()
        with zipfile.ZipFile(apk, 'w') as z:
            z.writestr('classes.dex', dex('Lcom/google/android/things/sparrow/oemcustom/%s;' % name, tables))
        return cls.ext4('oem-%d' % len(os.listdir(cls.shared)), {base.OEM_APK: apk.getvalue()}, 4 * MiB)

    @classmethod
    def store_image(cls, name, modules=(), daemon=b'x' + ivy.MODEL + ivy.MIC_WIDTH, board=b'board=ivy\n'):
        files = {'/init': b'#!/bin/busybox.static sh\n', '/.techo5-store': board, ivy.DAEMON: daemon,
                 '/lenovo/modules/.keep': b''}
        if not isinstance(modules, dict):
            modules = {'factory': modules}
        for s, mods in modules.items():
            files.update({ivy.BT_DIR % s + n: m for n, m in zip(ivy.BT_MODULES, mods)})
        path = os.path.join(cls.shared, name + '-out.img')
        with open(path, 'wb') as f:
            f.write(cls.ext4(name, files, 2 * MiB, 'techo5-store'))
        return path

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.shared)

    def setUp(self):
        self.tmp = t = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, t)
        head, self.at, total = tis.gpt_for(SMALL)
        self.emmc = os.path.join(t, 'emmc.img')
        with open(self.emmc, 'wb') as f:
            f.truncate(total * SECTOR)
            f.write(head)
        for n in SIZES:  # something of its own in every partition, so a stray write shows
            self.put(n, n.encode())
        self.put('misc', bytes(2048) + tis.ab([0, 0, 0, 0], [15, 3, 0, 0]))
        self.put('seccfg', tis.seccfg(3))
        for n in ('lk_a', 'tee_a'):
            self.put(n, ivy.MTK_MAGIC + struct.pack('<I', 1000) + bytes(1000))
        self.put('userdata', b'\xa5' * MiB)
        self.firmware('factory')
        for d in ('mtkclient', 'mtkclient/Library', 'mtkclient/Library/DA'):
            os.makedirs(os.path.join(t, 'fake', d))
            open(os.path.join(t, 'fake', d, '__init__.py'), 'w').close()
        self.mtk = os.path.join(t, 'fake', 'mtk.py')
        for path, text in ((self.mtk, tis.FAKE_MTK.replace('class Args:', FAKE_ALIVE + 'class Args:')),
                           (os.path.join(t, 'fake/mtkclient/Library/DA/mtk_da_handler.py'),
                            tis.FAKE_HANDLER.replace("        off, n = int(args.offset)", FAKE_CUT)),
                           (os.path.join(t, 'fake/mtkclient/Library/mtk_main.py'), tis.FAKE_MAIN)):
            with open(path, 'w') as f:
                f.write(text)
        layout = tuple((n, self.at[n] * SECTOR, None if n == 'userdata' else SIZES[n]) for n, _ in SMALL)
        for p in (mock.patch.object(ivy, 'LAYOUT', layout),
                  mock.patch.dict(os.environ, {'FAKE_EMMC': self.emmc, 'FAKE_LOG': os.path.join(t, 'mtk.log'),
                                               'TECHO5_REPLUG_WAIT': '0'})):
            p.start()
            self.addCleanup(p.stop)
        for k in [k for k in os.environ if k.startswith('FAKE_') and k not in ('FAKE_EMMC', 'FAKE_LOG')]:
            del os.environ[k]

    def put(self, name, data, at=0):
        self.assertLessEqual(at + len(data), SIZES[name])
        with open(self.emmc, 'r+b') as f:
            f.seek(self.at[name] * SECTOR + at)
            f.write(data)

    def firmware(self, system, oem=None, kernel=None):
        """Slot a with one of the made-up firmwares, and the vbmeta_a that belongs to it."""
        images = {'boot': boot(kernel or self.kernel), 'system': self.system[system], 'vendor': self.vendor,
                  'oem': oem or self.oem}
        for n, data in images.items():
            self.put(n + '_a', data)
        self.put('vbmeta_a', vbmeta(images))

    def part(self, name, n=None):
        with open(self.emmc, 'rb') as f:
            f.seek(self.at[name] * SECTOR)
            return f.read(n or SIZES[name])

    def run_install(self, *extra, system=None):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            ivy.main(['--system', system or self.store, '--backups', os.path.join(self.tmp, 'backups'), '--work',
                      os.path.join(self.tmp, 'work'), '--mtk', self.mtk, '--force', '--avb-unlocked'] + list(extra))
        return out.getvalue()

    def refused(self, why, *extra, **kw):
        """The run stops saying why, and has written nothing."""
        before = len(self.writes())
        with self.assertRaises(tis.techo5lib.Fail) as e:
            self.run_install(*(extra or ('--name', 'Kitchen')), **kw)
        self.assertIn(why, str(e.exception))
        self.assertEqual(len(self.writes()), before)
        return str(e.exception)

    def writes(self):
        if not os.path.exists(os.environ['FAKE_LOG']):
            return []
        with open(os.environ['FAKE_LOG']) as f:
            return [ln.split() for ln in f if ln.startswith('wo ')]

    def archive(self):
        with tarfile.open(fileobj=io.BytesIO(self.part('userdata', base.ARCHIVE_BYTES))) as t:
            return {m.name: t.extractfile(m).read() for m in t.getmembers() if m.isfile()}

    # -------------------------------------------------------------------------------- installs

    def test_an_install_writes_four_places_and_nothing_else(self):
        before = {n: self.part(n) for n in SIZES}
        out = self.run_install('--name', 'Kitchen')
        self.assertIn('16-bit microphones', out)
        self.assertEqual(self.part('system_a', os.path.getsize(self.store)), tis.rd(self.store))
        self.assertRegex(self.part('vbmeta_a'), rb'dm="1 vroot none rw 1,0 1031864 linear [^"]*" root=/dev/dm-0 techo5.board=ivy ')
        got = self.archive()
        self.assertEqual(got['settings/name'], b'Kitchen\n')
        self.assertEqual(got['lenovo/modules/wlan_drv_gen4_mt7668.ko'], self.ko)
        self.assertEqual(got['lenovo/modules/btmtksdio.ko'], self.bt)
        self.assertEqual(got['lenovo/modules/bt-set'], b'factory\n')
        for n, table in (('mic_init', 'MIC_ADC_INIT'), ('amp_hiz', 'AMPLIFIER_HIZ_STATE'), ('amp_init', 'AMP_INIT')):
            self.assertEqual(got['lenovo/%s.bin' % n], bytes(sum(FACTORY[table], [])))
        self.assertEqual(self.part('misc')[2048:2080], tis.ab([15, 7, 0, 0], [14, 3, 0, 0]))
        for n in SIZES:
            if n not in ('system_a', 'vbmeta_a', 'userdata', 'misc'):
                self.assertEqual(self.part(n), before[n], n)
        self.assertEqual([int(w[1]) for w in self.writes()],
                         [self.at[n] * SECTOR for n in ('system_a', 'vbmeta_a', 'userdata', 'misc')])

    def test_the_backup_is_every_partition_but_userdata(self):
        before = {n: self.part(n) for n in SIZES}
        self.run_install('--name', 'Kitchen')
        folder = glob.glob(os.path.join(self.tmp, 'backups', 'ivy-*'))[0]
        for n in SIZES:
            if n != 'userdata':
                self.assertEqual(tis.rd(os.path.join(folder, n + '.bin')), before[n], n)
        self.assertFalse(os.path.exists(os.path.join(folder, 'userdata.bin')))
        self.assertIn('install-ivy.py --restore', tis.rd(os.path.join(folder, 'RESTORE.txt'), 'r'))

    def test_a_small_backup_has_what_the_install_reads(self):
        self.run_install('--name', 'Kitchen', '--small-backup')
        folder = glob.glob(os.path.join(self.tmp, 'backups', 'ivy-*'))[0]
        self.assertEqual(sorted(f[:-4] for f in os.listdir(folder) if f.endswith('.bin') and f != 'gpt.bin'),
                         sorted(base.BACKUP_PARTS))

    def test_the_retail_firmware_gives_its_own_tables(self):
        self.firmware('retail')
        out = self.run_install('--name', 'Kitchen')
        self.assertIn("Lenovo's retail firmware: 32-bit microphones", out)
        self.assertIn('this installer has not been', out)
        got = self.archive()
        self.assertEqual(got['lenovo/mic_init.bin'], bytes(sum(RETAIL['MIC_ADC_INIT'], [])))
        self.assertEqual(got['lenovo/amp_init.bin'], bytes(sum(RETAIL['AMP_INIT'], [])))
        self.assertIn(b' root=/dev/dm-0 techo5.board=ivy ', self.part('vbmeta_a'))

    def test_a_linear_vbmeta_has_to_name_the_board(self):
        with tempfile.TemporaryDirectory() as t:
            src = os.path.join(t, 'vbmeta_a.bin')
            for word in (b' techo5.board=ivy', b''):
                line = b'dm="1 vroot none rw 1,0 1031864 linear PARTUUID=x 0" root=/dev/dm-0' + word
                with open(src, 'wb') as f:
                    f.write(line.ljust(200))
                if word:
                    self.assertEqual(base.linear_vbmeta(t, t), (src, 1031864))
                    continue
                with self.assertRaises(tis.techo5lib.Fail) as e:
                    base.linear_vbmeta(t, t)
                self.assertIn('take it for another device', str(e.exception))

    def test_a_dry_run_writes_nothing(self):
        h = hashlib.sha256(tis.rd(self.emmc)).hexdigest()
        out = self.run_install('--name', 'Kitchen', '--dry-run')
        self.assertIn('Nothing was written', out)
        self.assertIn('NOT CHECKED YET: slot a', out)
        self.assertEqual(hashlib.sha256(tis.rd(self.emmc)).hexdigest(), h)

    def test_the_init_takes_the_archive(self):
        self.run_install('--name', 'Kitchen')
        src = tis.rd(os.path.join(HERE, 'linux', 'ivy', 'init'), 'r')
        start = src.index('INSTALLED=\nNEW_DATA=')
        block = src[start:src.index('\nfi\n', start) + 4].replace('/tmp/install', os.path.join(self.tmp, 'unpacked'))
        ud = os.path.join(self.tmp, 'userdata')
        with open(ud, 'wb') as f:
            f.write(self.part('userdata'))
        r = subprocess.run(['/bin/sh', '-c', 'crumb() { :; }\nDATA_DEV="$1"\n' + block + '\necho "$INSTALLED"', 'sh', ud],
                           capture_output=True, text=True)
        self.assertEqual(r.stdout.strip(), '1', r.stderr)
        self.assertEqual(tis.rd(os.path.join(self.tmp, 'unpacked/lenovo/modules/wlan_drv_gen4_mt7668.ko')), self.ko)

    def test_it_speaks_of_the_display_and_keeps_the_names_given(self):
        work = os.path.join(self.tmp, 'my clock', 'work')
        out = self.run_install('--name', 'Kitchen clock', '--work', work, '--dry-run')
        out += self.run_install('--name', 'Kitchen clock', '--work', work)
        out += self.run_install('--restore')
        self.assertIn("Add 'Kitchen clock' in Home Assistant", out)
        self.assertNotRegex(out.replace('Kitchen clock', ''), r'(?i)\bclock|sparrow|XDA')
        self.run_install('--name', 'K', '--dry-run')
        self.assertEqual(ivy.words('THE CLOCK K'), 'THE DISPLAY K')
        help_text = io.StringIO()
        with contextlib.redirect_stdout(help_text), self.assertRaises(SystemExit):
            ivy.main(['--help'])
        options = help_text.getvalue().split('\noptions:')[1]
        self.assertNotRegex(options, r'(?i)\bclock|sparrow|XDA')

    # -------------------------------------------------------------------------------- slot a

    def test_a_slot_a_that_is_not_whole_is_refused(self):
        for name, at in (('boot_a', 5000), ('system_a', 5 * MiB), ('vendor_a', 700 * KiB), ('oem_a', 3 * MiB),
                         ('vbmeta_a', 400), ('lk_a', 0), ('tee_a', 0)):
            with self.subTest(name):
                was = self.part(name, at + 1)[at:]
                self.put(name, bytes([was[0] ^ 1]), at)
                shutil.rmtree(os.path.join(self.tmp, 'backups'), ignore_errors=True)
                self.assertIn(name, self.refused('slot a is not a whole Lenovo system'))
                self.put(name, was, at)

    def test_an_empty_slot_a_is_refused(self):
        self.put('system_a', bytes(8 * MiB))
        self.refused('not stock Android')

    def test_drivers_of_another_kernel_are_refused(self):
        self.firmware('factory', kernel=self.other)
        self.refused('do not belong to its kernel')

    def test_a_system_for_another_device_is_refused(self):
        self.firmware('clock')
        self.refused('not for a Smart Display 7')

    def test_an_unknown_firmware_is_refused(self):
        self.firmware('retail', oem=self.oem_image(RETAIL, name='Lenovo'))
        self.refused('retail firmware as expected')
        shutil.rmtree(os.path.join(self.tmp, 'backups'))
        self.firmware('retail', oem=self.ext4('oem-none', {'/x': b'x'}, 4 * MiB))
        self.refused('neither the factory nor the retail')

    def test_an_unknown_microphone_format_is_refused(self):
        self.firmware('retail', oem=self.oem_image(dict(RETAIL, MIC_ADC_INIT=[[0, 0], [0x1b, 0x20]])))
        self.refused('sample format')

    def test_a_second_install_wants_the_kernel_of_the_backup(self):
        self.run_install('--name', 'Kitchen')
        self.assertIn('the kernel on the display is the one in the backup', self.run_install('--name', 'Office'))
        self.put('boot_a', boot(self.other))
        self.refused('is not the one in the backup')

    def by_hand(self, chip=None):
        """A backup as `mtk.py rl .` leaves it, run in an empty folder: every partition but userdata, gpt.bin, and
        the hwparam.json mtkclient writes where it is run (without one if chip is '')."""
        folder = os.path.join(self.tmp, 'my-backup')
        shutil.rmtree(folder, ignore_errors=True)
        os.makedirs(folder)
        for n in SIZES:
            if n != 'userdata':
                with open(os.path.join(folder, n + '.bin'), 'wb') as f:
                    f.write(self.part(n))
        with open(self.emmc, 'rb') as f, open(os.path.join(folder, 'gpt.bin'), 'wb') as g:
            g.write(f.read(34 * SECTOR))
        if chip != '':
            with open(os.path.join(folder, 'hwparam.json'), 'w') as f:
                json.dump({'hwcode': '0x8167', 'meid': '00' * 16, 'socid': '00' * 32, 'cid': chip or tis.CID}, f)
        return folder

    def person(self, *args, says='YES'):
        """A run with a person at it: what it said, and what it asked before and after the catch."""
        asked, out = [], io.StringIO()

        def answer(prompt):
            asked.append((prompt.strip(), os.path.exists(os.environ['FAKE_LOG'] + '.connections')))
            if 'Wi-Fi network' in prompt:
                return 'skip'
            return says if 'YES' in prompt else next((w for w in ('ERASE', 'RESTORE') if w in prompt), '')
        with mock.patch.object(base, 'interactive', lambda: True), mock.patch('builtins.input', answer), \
                mock.patch.object(tis.techo5lib, 'interactive', lambda: True), contextlib.redirect_stdout(out):
            try:
                ivy.main(['--work', os.path.join(self.tmp, 'work'), '--mtk', self.mtk] + list(args))
            except tis.techo5lib.Fail as e:
                return str(e), asked
        return out.getvalue(), asked

    def test_a_backup_made_by_hand_from_this_display(self):
        install = ('--system', self.store, '--avb-unlocked', '--name', 'Kitchen', '--backup', self.by_hand())
        for args in (install, ('--restore', '--backup', install[-1])):
            out, asked = self.person(*args)
            self.assertIn("backup: made by hand, and it's from this display", out)
            self.assertIn('DONE', out)
            self.assertFalse([p for p, _ in asked if 'YES' in p])
            for scary in ('was not made by', 'unit file', 'nothing in it', tis.CID):
                self.assertNotIn(scary, out)

    def test_a_backup_made_by_hand_from_another_display_stops_it(self):
        folder = self.by_hand('fe' * 16)
        self.refused('was made from another display', '--name', 'Kitchen', '--backup', folder)
        self.refused('was made from another display', '--restore', '--backup', folder)

    def test_a_backup_that_does_not_say_which_display_it_is_from(self):
        folder = self.by_hand('')
        install = ('--system', self.store, '--avb-unlocked', '--name', 'Kitchen', '--backup', folder)
        for args in (install, ('--restore', '--backup', folder)):
            out, asked = self.person(*args, says='no')
            self.assertIn('stopped; nothing was changed', out)
            self.assertFalse(os.path.exists(os.environ['FAKE_LOG'] + '.connections'))
        self.assertEqual(self.writes(), [])
        for bad in ('', 'not json', '[]', '{"cid": null}', '{"cid": "00000000000000000000000000000000"}'):
            with open(os.path.join(folder, 'hwparam.json'), 'w') as f:
                f.write(bad)
            self.assertIsNone(ivy.backup_chip(folder), bad)
        out, asked = self.person(*install)
        self.assertIn("I can't confirm that this backup came from this display", out)
        self.assertIn('DONE', out)
        self.assertEqual([caught for p, caught in asked if 'YES' in p], [False])

    def connections(self):
        with open(os.environ['FAKE_LOG'] + '.connections') as f:
            return int(f.read())

    def test_a_run_takes_one_connection(self):
        self.run_install('--name', 'Kitchen')
        self.assertEqual(self.connections(), 1)  # with the backup in it
        folder = os.path.join(self.tmp, 'backups')
        backup = os.path.join(folder, os.listdir(folder)[0])
        # An old copy of the kernel in the work folder is never taken for the one on the display.
        stale = os.path.join(self.tmp, 'work', ivy.BOOT_NOW)
        for extra in (('--name', 'Office', '--dry-run'), ('--name', 'Office'),
                      ('--name', 'Office', '--backup', backup, '--dry-run'),
                      ('--name', 'Office', '--backup', backup), ('--restore',)):
            with open(stale, 'wb') as f:
                f.write(bytes(SIZES['boot_a']))
            was = self.connections()
            out = self.run_install(*extra)
            self.assertEqual(self.connections() - was, 1, extra)
            self.assertEqual(out.count('ACTION NEEDED'), 1 if '--dry-run' in extra else 2, extra)
            self.assertEqual('the kernel on the display is the one in the backup' in out, '--restore' not in extra)
            self.assertFalse(os.path.exists(stale))

    def gone(self, what, *extra, **env):
        with mock.patch.dict(os.environ, dict(env, FAKE_GONE=what)):
            return self.run_install(*(extra or ('--name', 'Kitchen')))

    def test_a_connection_lost_before_the_writing_is_caught_again(self):
        for what in ('idle', 'hang', 'ro ivy-head.bin', 'ro system_a.bin.partial'):
            with self.subTest(what), mock.patch.object(ivy.Mtk, 'ANSWER', 2):
                self.setUp()
                out = self.gone(what)
                self.assertIn('the connection to the display was lost', out)
                self.assertIn('Catch it again', out)
                self.assertEqual(self.connections(), 2)
                self.assertEqual([w[3] for w in self.writes()], ['ivy-w-system.img', 'ivy-w-vbmeta.bin',
                                                                 'ivy-w-archive.bin', 'ivy-w-misc.bin'])
                self.assertEqual(self.part('misc')[2048:2080], tis.ab([15, 7, 0, 0], [14, 3, 0, 0]))
                self.assertIn('DONE', out)

    def test_a_connection_lost_while_writing_says_how_to_go_on(self):
        misc = self.part('misc')
        for what in ('wo ivy-w-system.img', 'wo ivy-w-vbmeta.bin', 'ro ivy-w-system-rb.bin'):
            with self.subTest(what), self.assertRaises(tis.techo5lib.Fail) as e:
                os.path.exists(os.environ['FAKE_LOG'] + '.connections') and os.remove(
                    os.environ['FAKE_LOG'] + '.connections')
                self.gone(what)
            self.assertIn('run the same\n   command again', str(e.exception))
            self.assertNotIn('Nothing was written', str(e.exception))
            self.assertEqual(self.part('misc'), misc)
        self.assertIn('DONE', self.run_install('--name', 'Kitchen'))
        self.assertEqual(self.part('misc')[2048:2080], tis.ab([15, 7, 0, 0], [14, 3, 0, 0]))

    def test_a_restore_that_is_cut_can_be_run_again(self):
        start = [self.part(n) for n in ('system_a', 'vbmeta_a')]
        self.run_install('--name', 'Kitchen')
        os.remove(os.environ['FAKE_LOG'] + '.connections')
        with self.assertRaises(tis.techo5lib.Fail) as e:
            self.gone('wo ivy-r-system_a.bin', '--restore')
        self.assertIn('run the same\n   command again', str(e.exception))
        self.run_install('--restore')
        self.assertEqual([self.part(n) for n in ('system_a', 'vbmeta_a')], start)

    def test_another_display_on_the_new_catch_is_refused(self):
        env = {'FAKE_GONE': 'idle', 'FAKE_CID_LATER': 'fedcba98' * 4}
        with mock.patch.dict(os.environ, env):
            self.refused('another display')
        self.run_install('--name', 'Kitchen')
        os.remove(os.environ['FAKE_LOG'] + '.connections')
        with mock.patch.dict(os.environ, env):  # now the lost batch is the one that writes
            self.refused('another display')

    def test_a_connection_that_is_always_lost_stops(self):
        with mock.patch.dict(os.environ, {'FAKE_GONE': 'idle', 'FAKE_GONE_ALWAYS': '1'}):
            # A new connection starts with the batch itself, so only the next one finds it gone.
            with mock.patch.object(ivy.Mtk, 'CATCHES', 1):
                self.refused('was lost 1 times')

    def test_an_idle_connection_is_kept_alive_and_ended(self):
        check, runs = base.check_store_image, []

        def slow(*args):
            time.sleep(1.5)
            runs.append(ivy.Mtk.live[0].p)
            return check(*args)
        with mock.patch.object(ivy.Mtk, 'KEEP', 0.2), mock.patch.object(base, 'check_store_image', slow):
            self.run_install('--name', 'Kitchen', '--dry-run')
        self.assertGreater(os.path.getsize(os.environ['FAKE_LOG'] + '.alive'), 3)
        self.assertIsNotNone(runs[0].returncode)
        self.assertEqual(ivy.Mtk.live, [])

    def test_a_person_answers_everything_but_erase_before_the_catch(self):
        order = []

        def answer(prompt):
            caught = os.path.exists(os.environ['FAKE_LOG'] + '.connections')
            for word, said in (('UNLOCKED', 'unlocked'), ('Name for', 'Kitchen'), ('ERASE', 'ERASE'), ('', '')):
                if word in prompt:
                    order.append((word, caught))
                    return said
        out = io.StringIO()
        with mock.patch.object(base, 'interactive', lambda: True), mock.patch('builtins.input', answer), \
                mock.patch.object(ivy, 'clock_ask_wifi', lambda ssid: tis.ins.wifi_conf(ssid, 'secret-secret')), \
                mock.patch.object(tis.techo5lib, 'interactive', lambda: True), contextlib.redirect_stdout(out):
            ivy.main(['--system', self.store, '--backups', os.path.join(self.tmp, 'backups'), '--work',
                      os.path.join(self.tmp, 'work'), '--mtk', self.mtk, '--wifi', 'My clock'])
        self.assertEqual(order, [('UNLOCKED', False), ('Name for', False), ('', False), ('ERASE', True)])
        self.assertIn('DONE', out.getvalue())
        self.assertNotIn('proinfo: ', out.getvalue())
        self.assertEqual(self.archive()['settings/name'].strip(), b'Kitchen')

    def wifi(self, *answers, here='', passwords=('secret-secret',), args=()):
        """A run whose person answers the Wi-Fi questions so: what it said, the questions, and the file written."""
        said, words, asked, out = iter(answers), iter(passwords), [], io.StringIO()

        def answer(prompt):
            if 'Wi-Fi network' in prompt:
                asked.append(prompt.strip())
                return next(said)
            return 'ERASE' if 'ERASE' in prompt else ''
        with mock.patch.object(base, 'interactive', lambda: True), mock.patch('builtins.input', answer), \
                mock.patch.object(ivy, 'this_network', lambda: here), \
                mock.patch.object(ivy, 'clock_ask_wifi', lambda ssid: tis.ins.wifi_conf(ssid, next(words))), \
                mock.patch.object(tis.techo5lib, 'interactive', lambda: True), contextlib.redirect_stdout(out):
            ivy.main(['--system', self.store, '--backups', os.path.join(self.tmp, 'backups'), '--work',
                      os.path.join(self.tmp, 'work'), '--mtk', self.mtk, '--avb-unlocked', '--name', 'K'] + list(args))
        self.assertEqual(list(said) + list(words), [])
        return out.getvalue(), asked, self.archive().get('settings/wpa_supplicant.conf', b'').decode()

    def test_it_asks_for_the_wifi_network(self):
        out, asked, conf = self.wifi('My clock')
        self.assertEqual(asked, ['Wi-Fi network for the display:'])
        self.assertIn('ssid=' + b'My clock'.hex() + '\n', conf)
        self.assertIn("the password of 'My clock'", out)
        self.assertNotIn('secret', out)

    def test_enter_takes_the_network_this_computer_is_on(self):
        out, asked, conf = self.wifi('', here='Home net')
        self.assertEqual(asked, ['Wi-Fi network for the display [Home net]:'])
        self.assertIn('ssid=' + b'Home net'.hex() + '\n', conf)
        self.assertIn('ssid=' + b'Other'.hex() + '\n', self.wifi('Other', here='Home net')[2])

    def test_a_wrong_wifi_answer_is_asked_again(self):
        out, asked, conf = self.wifi('', 'x' * 33, 'Home', passwords=('short', 'y' * 64, 'long enough'))
        self.assertEqual(len(asked), 3)
        self.assertEqual(out.count('A network name has 1 to 32 characters'), 2)
        self.assertEqual(out.count('A Wi-Fi password has 8 to 63 characters'), 2)
        self.assertIn(tis.ins.wifi_conf('Home', 'long enough').split('psk=')[1].strip(), conf)

    def test_the_network_can_be_left_for_the_display(self):
        out, asked, conf = self.wifi('skip', here='Home net', passwords=())
        self.assertEqual((len(asked), conf), (1, ''))

    def test_wifi_on_the_command_line_is_not_asked_for(self):
        out, asked, conf = self.wifi(args=('--wifi', 'Given'))
        self.assertEqual(asked, [])
        self.assertIn('ssid=' + b'Given'.hex() + '\n', conf)

    def test_the_network_a_computer_says_it_is_on(self):
        windows = b'    Name  : Wi-Fi\r\n    State : connected\r\n    SSID  : Home net \r\n    AP BSSID : 00:11:22:33:44:55\r\n'
        for tool, text, want in (('netsh.exe', windows, 'Home net'), ('netsh.exe', b'State : disconnected\r\n', ''),
                                 ('netsh.exe', b' SSID : Caf\x82\r\n', ''), ('iwgetid', b'Home\n', 'Home'),
                                 ('nmcli', b'no:Other\nyes:Home\n', 'Home'),
                                 ('networksetup', b'You are not associated with an AirPort network.\n', ''),
                                 ('none', b'', '')):
            with mock.patch.object(ivy.shutil, 'which', lambda x: x if x == tool else None), \
                    mock.patch.object(ivy.subprocess, 'run', lambda *a, **k: mock.Mock(stdout=text, returncode=0)):
                self.assertEqual(ivy.this_network(), want, (tool, text))
        with mock.patch.object(ivy.shutil, 'which', lambda x: x), \
                mock.patch.object(ivy.subprocess, 'run', side_effect=subprocess.TimeoutExpired('x', 5)):
            self.assertEqual(ivy.this_network(), '')

    def test_mtkclient_starts_once_the_display_is_unplugged(self):
        asked = []

        def enter(prompt):
            asked.append(os.path.exists(os.environ['FAKE_LOG'] + '.connections'))
            return ''
        with mock.patch.object(base, 'interactive', lambda: True), mock.patch('builtins.input', enter):
            out = self.run_install('--name', 'Kitchen', '--dry-run')
        self.assertEqual(asked, [False])
        self.assertLess(out.index('Press Enter here once both are unplugged'), out.index('waiting for the display'))

    # -------------------------------------------------------------------------------- the rest

    def test_a_locked_bootloader_stops_it(self):
        self.put('seccfg', tis.seccfg(1))
        self.refused('locked')

    def test_the_clocks_table_is_refused_and_named(self):
        layout = tuple((n, o, ivy.CLOCK_LK if n == 'lk_a' else s) for n, o, s in ivy.LAYOUT)
        with mock.patch.object(ivy, 'LAYOUT', layout), mock.patch.object(ivy, 'CLOCK_LK', SIZES['lk_a']):
            self.assertIn("it is the Smart Clock's. This is either a clock (tools/install-sparrow.py)",
                          self.refused('Nothing was written'))

    def test_a_failed_write_leaves_misc_alone(self):
        misc = self.part('misc')
        for k, v in (('FAKE_FAIL_WO', 'ivy-w-system.img'), ('FAKE_BAD_RO', 'ivy-w-system-rb.bin')):
            with self.subTest(k), mock.patch.dict(os.environ, {k: v}):
                with self.assertRaises(tis.techo5lib.Fail):
                    self.run_install('--name', 'Kitchen')
                self.assertEqual(self.part('misc'), misc)

    def test_restore_brings_the_old_slot_back(self):
        before = {n: self.part(n) for n in SIZES}
        self.run_install('--name', 'Kitchen')
        n = len(self.writes())
        self.assertIn('Nothing was written', self.run_install('--restore', '--dry-run'))
        self.assertEqual(len(self.writes()), n)
        self.run_install('--restore')
        for n in SIZES:
            if n not in ('misc', 'userdata'):
                self.assertEqual(self.part(n), before[n], n)
        self.assertEqual(self.part('misc'), before['misc'][:2048] + tis.ab([0, 0, 0, 0], [15, 7, 0, 0]) +
                         before['misc'][2080:])
        self.assertEqual(self.part('userdata', base.ARCHIVE_BYTES), bytes(base.ARCHIVE_BYTES))

    def test_after_a_restore_the_slot_that_was_active_is_the_one_to_start(self):
        self.assertRegex(self.run_install('--name', 'Kitchen'), r'--start\n')
        self.put('misc', bytes(2048) + tis.ab([15, 7, 0, 0], [14, 3, 0, 0]))
        shutil.rmtree(os.path.join(self.tmp, 'backups'))
        self.firmware('factory')
        self.run_install('--name', 'Kitchen')
        self.assertRegex(self.run_install('--restore'), r'--start\n')
        self.put('misc', bytes(2048) + tis.ab([14, 3, 0, 0], [15, 7, 0, 0]))
        shutil.rmtree(os.path.join(self.tmp, 'backups'))
        self.firmware('factory')
        self.run_install('--name', 'Kitchen')
        self.assertRegex(self.run_install('--restore'), r'--start b\n')

    def test_images_that_are_not_the_displays_are_refused(self):
        self.refused('another board', system=self.store_image('clock', board=b'board=sparrow\n'))
        self.refused('does not have all the Smart Display 7 needs', system=self.store_image('old', daemon=b'an older one'))

    def test_what_is_said_about_the_images_bluetooth(self):
        self.assertIn("factory Bluetooth modules fit", self.run_install('--name', 'Kitchen'))
        wrong = self.store_image('btother', [module(self.other, ['sym_0003'])] * 3)
        self.assertIn('built for another kernel', self.run_install('--name', 'Kitchen', system=wrong))
        self.assertIn('no Bluetooth modules', self.run_install('--name', 'Kitchen', system=self.store_image('btnone')))
        self.assertNotIn('lenovo/modules/bt-set', self.archive())

    def test_the_bluetooth_modules_that_fit_the_kernel_are_picked(self):
        fit, other = [module(self.kernel, ['sym_0003'])] * 3, [module(self.other, ['sym_0003'])] * 3
        for i, (sets, want) in enumerate(((dict(factory=other, retail=fit), 'retail'),
                                          (dict(factory=fit, retail=other), 'factory'),
                                          (dict(factory=fit[:2], retail=fit), 'retail'))):
            with self.subTest(i):
                out = self.run_install('--name', 'Kitchen', system=self.store_image('btset%d' % i, sets))
                self.assertIn(want + ' Bluetooth modules fit', out)
                self.assertEqual(self.archive()['lenovo/modules/bt-set'], want.encode() + b'\n')

    def test_the_display_loads_the_set_that_was_picked(self):
        conf = tis.rd(os.path.join(HERE, 'linux/ivy/overlay/etc/techo5/device.conf'), 'r')
        note = os.path.join(self.tmp, 'bt-set')
        self.assertIn('/store/lenovo/modules/bt-set', conf)
        for said, want in ((None, 'factory'), ('factory\n', 'factory'), ('retail\n', 'retail'), ('x\n', 'factory')):
            if said:
                with open(note, 'w') as f:
                    f.write(said)
            r = subprocess.run(['/bin/sh', '-ec', conf.replace('/store/lenovo/modules/bt-set', note) + '\necho $T5_MODULES'],
                               capture_output=True, text=True)
            self.assertEqual(r.stdout.strip() + '/extra/', ivy.BT_DIR[len('/slots/a'):] % want, r.stderr)


FAKE_FASTBOOT = r"""
import os, sys
a = sys.argv[1:]
log = os.environ['FB_LOG']
before = open(log).read() if os.path.exists(log) else ''
with open(log, 'a') as f:
    f.write(' '.join(a) + chr(10))
if a == ['devices']:
    left = 'reboot-bootloader' in before and os.environ.get('FB_LEAVES')
    print('' if left else os.environ['FB_DEVICES'].replace('|', chr(10)))
elif 'getvar' in a:
    print('product: ' + os.environ['FB_PRODUCT'], file=sys.stderr)
elif os.environ.get('FB_FAILS') in a:
    sys.exit('FAILED (remote: no SERIAL1)')
"""


class Start(unittest.TestCase):
    """--start, against a made-up fastboot."""
    def start(self, *slot, devices='SERIAL1\tfastboot', product='mt8167s', **env):
        t = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, t)
        exe, log, out = os.path.join(t, 'fastboot.py'), os.path.join(t, 'log'), io.StringIO()
        with open(exe, 'w') as f:
            f.write(FAKE_FASTBOOT)
        with mock.patch.dict(os.environ, dict(env, FB_LOG=log, FB_DEVICES=devices, FB_PRODUCT=product)), \
                mock.patch.object(ivy, 'find_fastboot', lambda: exe), mock.patch.object(ivy, 'FASTBOOT_WAIT', 0.5), \
                contextlib.redirect_stdout(out):
            try:
                ivy.main(['--start'] + list(slot))
            except SystemExit as e:
                said = out.getvalue()
                self.assertFalse(e.code)
            except tis.techo5lib.Fail as e:
                said = str(e)
        self.assertNotIn('SERIAL1', said)
        with open(log) as f:
            return said, [ln.strip().replace('-s SERIAL1 ', '') for ln in f if 'devices' not in ln and 'getvar' not in ln]

    def test_it_starts_a_display_in_fastboot(self):
        said, did = self.start()
        self.assertEqual(did, ['set_active a', 'reboot-bootloader', 'reboot'])
        self.assertIn('should start now', said)
        self.assertEqual(self.start('b')[1][0], 'set_active b')

    def test_a_display_that_starts_by_itself_is_left_alone(self):
        said, did = self.start(FB_LEAVES='1')
        self.assertEqual(did, ['set_active a', 'reboot-bootloader'])
        self.assertIn('may be starting already', said)

    def test_what_it_does_not_touch(self):
        for why, kw in (('no device in fastboot was found', {'devices': ''}),
                        ('2 devices are in fastboot', {'devices': 'SERIAL1\tfastboot|SERIAL2\tfastboot'}),
                        ('with sudo', {'devices': 'SERIAL1\tno permissions; see [http://example]'}),
                        ('is not a Smart Display 7 (it says CRONOS)', {'product': 'CRONOS'}),
                        ('nothing about itself', {'product': ''})):
            said, did = self.start(**kw)
            self.assertIn(why, said)
            self.assertEqual(did, [], why)

    def test_a_command_that_fails_stops_it(self):
        said, did = self.start(FB_FAILS='set_active')
        self.assertEqual(did, ['set_active a'])
        self.assertIn('fastboot set_active a did not work: FAILED', said)

    def test_without_fastboot_it_says_where_to_get_it(self):
        with mock.patch.object(ivy, 'find_fastboot', lambda: None), contextlib.redirect_stdout(io.StringIO()):
            with self.assertRaises(tis.techo5lib.Fail) as e:
                ivy.main(['--start'])
        for part in (ivy.PLATFORM_TOOLS, 'Unzip it into this folder', '--start'):
            self.assertIn(part, str(e.exception))

    def test_without_fastboot_it_names_the_same_slot_again(self):
        for slot, same in (('a', '--start'), ('b', '--start b')):
            with mock.patch.object(ivy, 'find_fastboot', lambda: None), contextlib.redirect_stdout(io.StringIO()), \
                    self.assertRaises(tis.techo5lib.Fail) as e:
                ivy.start_display(slot)
            self.assertTrue(str(e.exception).endswith(ivy.again(same)), e.exception)

    def test_the_command_to_run_again_suits_the_terminal(self):
        with mock.patch.object(ivy.sys, 'argv', ['tools/install-ivy.py']), \
                mock.patch.object(ivy.shutil, 'which', lambda x: None), \
                mock.patch.object(ivy.sys, 'executable', '/my env/python'), mock.patch.dict(os.environ):
            os.environ.pop('PROMPT', None)
            cmd = '"/my env/python" tools/install-ivy.py --start'
            self.assertEqual(ivy.again('--start'), ('& ' if os.name == 'nt' else '') + cmd)
            os.environ['PROMPT'] = '$P$G'
            self.assertEqual(ivy.again('--start'), cmd)

    def test_it_finds_fastboot_where_the_steps_put_it(self):
        exe = 'fastboot.exe' if os.name == 'nt' else 'fastboot'
        for deep in ('platform-tools', 'platform-tools-latest-windows/platform-tools'):
            with tempfile.TemporaryDirectory() as t, mock.patch.object(ivy, 'HERE', os.path.join(t, 'tools')):
                os.makedirs(os.path.join(t, deep))
                open(os.path.join(t, deep, exe), 'w').close()
                self.assertEqual(ivy.find_fastboot(), os.path.join(t, *deep.split('/'), exe))


class Checks(unittest.TestCase):
    def layout(self, change=None):
        rows = [(n, o, s or 0x100000000) for n, o, s in ivy.LAYOUT]
        return [base.Entry(n, o // SECTOR, (o + s) // SECTOR - 1, b'') for n, o, s in (change or list)(rows)]

    def test_lenovos_table_and_no_other(self):
        self.assertEqual(ivy.check_layout(self.layout()), '')
        ends = [(o + s, ivy.LAYOUT[i + 1][1]) for i, (_, o, s) in enumerate(ivy.LAYOUT[:-1])]
        self.assertTrue(all(a == b for a, b in ends))
        self.assertIn('Lenovo made', ivy.check_layout(self.layout(lambda r: r[:-1])))
        self.assertIn('Lenovo made', ivy.check_layout(self.layout(lambda r: r + [('x', 0x200000000, 512)])))
        self.assertIn('oem_b', ivy.check_layout(self.layout(
            lambda r: [(n, o, s - 512 if n == 'oem_b' else s) for n, o, s in r])))
        self.assertIn('boot_a', ivy.check_layout(self.layout(
            lambda r: [(n, o + 512 if n == 'boot_a' else o, s) for n, o, s in r])))
        self.assertIn("Smart Clock's", ivy.check_layout(self.layout(
            lambda r: [(n, o, 0x60000 if n == 'lk_a' else s) for n, o, s in r])))

    def test_the_slot_a_restore_starts(self):
        for was, want in ((([15, 0, 1, 0], [14, 7, 0, 0]), ([15, 0, 1, 0], [14, 7, 0, 0])),
                          (([0, 0, 0, 0], [15, 2, 0, 0]), ([0, 0, 0, 0], [15, 7, 0, 0])),
                          (([14, 0, 0, 0], [15, 0, 1, 0]), ([14, 0, 0, 0], [15, 0, 1, 0])),
                          (([0, 0, 0, 0], [0, 0, 0, 0]), ([15, 7, 0, 0], [0, 0, 0, 0]))):
            misc = bytes(2048) + tis.ab(*was) + b'rest'
            self.assertEqual(ivy.restore_misc(misc), bytes(2048) + tis.ab(*want) + b'rest')
        self.assertIsNone(ivy.restore_misc(bytes(4096)))

    def test_mic_bits(self):
        for table, bits in (([0, 0, 0x1b, 0x4c], 16), ([0, 0, 0x1b, 0x3c], 32), ([0, 0, 0x1b, 0x0c], None),
                            ([0, 1, 0x1b, 0x4c], None), ([], None)):
            self.assertEqual(ivy.mic_bits(bytes(table)), bits)

    def test_a_build_needs_a_daemon_that_knows_the_display(self):
        with tempfile.TemporaryDirectory() as d:
            own, tar = os.path.join(d, 'echod'), os.path.join(d, 'rootfs.tar.gz')
            rel = mock.Mock(version='v9.9.9', **{'rootfs.return_value': tar})
            # In ECHOD, or else the release's own: neither without both firmwares' microphones.
            for data, good in ((b'an older daemon', False), (b'x' + ivy.MODEL, False),
                               (b'x' + ivy.MODEL + ivy.MIC_WIDTH, True)):
                with open(own, 'wb') as f:
                    f.write(data)
                with tarfile.open(tar, 'w:gz') as t:
                    t.add(own, './usr/local/bin/techo5')
                for value in ('', own):
                    with mock.patch.dict(os.environ, {'ECHOD': value}), \
                            mock.patch.object(ivy, 'clock_build_store', return_value='img') as build:
                        if good:
                            self.assertEqual(ivy.build_store(rel, '', ''), 'img')
                            continue
                        with self.assertRaises(tis.techo5lib.Fail) as e:
                            ivy.build_store(rel, '', '')
                        self.assertIn('ECHOD', str(e.exception))
                        build.assert_not_called()
            with mock.patch.dict(os.environ, {'ECHOD': own + '-gone'}), self.assertRaises(tis.techo5lib.Fail) as e:
                ivy.build_store(rel, '', '')
            self.assertIn('no such file', str(e.exception))

    def test_the_clocks_installer_is_left_as_it_is(self):
        self.assertEqual((tis.ins.BOARD, tis.ins.DEFAULT_NAME), ('sparrow', 'Smart Clock'))
        self.assertNotIn('vendor_a', tis.ins.BACKUP_PARTS)


if __name__ == '__main__':
    unittest.main()
