#!/usr/bin/env python3
"""Offline tests for the Lenovo Smart Clock's store tools: tools/linux/sparrow/vbmeta-linear.py, which
swaps the clock's dm-verity table for a linear one, and oem-tables.py, which takes the amplifier and
microphone tables out of Lenovo's OEM app, and the init's A/B-record writer (sparrow_ab_good) and its
reading of the installer's archive at the start of userdata, run with /bin/sh. No unit, no Lenovo files: the vbmeta, the dex and the misc record are made here with the layout
the real ones have.

    python3 tools/test_sparrow.py
"""
import importlib.util
import io
import os
import struct
import subprocess
import sys
import tarfile
import tempfile
import unittest
import zipfile
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
SP = os.path.join(HERE, 'linux', 'sparrow')
sys.dont_write_bytecode = True


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace('-', '_'), os.path.join(SP, name + '.py'))
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    return m


vl = load('vbmeta-linear')
ot = load('oem-tables')
check_modules = load('check-modules')

VERITY = ('dm="1 vroot none ro 1,0 1031864 verity 1 PARTUUID=$(ANDROID_SYSTEM_PARTUUID) '
          'PARTUUID=$(ANDROID_SYSTEM_PARTUUID) 4096 4096 128983 128983 sha1 ' + 'ab' * 20 + ' ' + 'cd' * 32 +
          ' 10 $(ANDROID_VERITY_MODE) ignore_zero_blocks" root=/dev/dm-0')
PLAIN = 'root=PARTUUID=$(ANDROID_SYSTEM_PARTUUID)'


def cmdline_desc(flags, s):
    body = struct.pack('>II', flags, len(s)) + s.encode()
    body += b'\0' * (-len(body) % 8)
    return struct.pack('>QQ', 3, len(body)) + body


def vbmeta(flags=0, lines=((1, VERITY), (2, PLAIN))):
    descs = b''.join(cmdline_desc(f, s) for f, s in lines)
    auth = 64
    aux = descs + b'\0' * (-len(descs) % 64)
    h = bytearray(256)
    h[0:4] = b'AVB0'
    struct.pack_into('>QQ', h, 12, auth, len(aux))
    struct.pack_into('>QQ', h, 96, 0, len(descs))
    struct.pack_into('>I', h, 120, flags)
    img = bytes(h) + b'\0' * auth + aux
    return img + b'\0' * (65536 - len(img))


def lines_of(img):
    auth = struct.unpack_from('>Q', img, 12)[0]
    doff, dsize = struct.unpack_from('>QQ', img, 96)
    p, end, out = 256 + auth + doff, 256 + auth + doff + dsize, []
    while p < end:
        tag, nb = struct.unpack_from('>QQ', img, p)
        fl, ln = struct.unpack_from('>II', img, p + 16)
        out.append((fl, img[p + 24:p + 24 + ln].decode()))
        p += 16 + nb
    return out


class VbmetaLinear(unittest.TestCase):
    def run_on(self, img):
        with tempfile.TemporaryDirectory() as t:
            src, dst = os.path.join(t, 'in'), os.path.join(t, 'out')
            with open(src, 'wb') as f:
                f.write(img)
            sys.stdout = io.StringIO()
            try:
                vl.main(src, dst)
            finally:
                sys.stdout = sys.__stdout__
            with open(dst, 'rb') as f:
                return f.read()

    def test_the_verity_table_becomes_a_linear_writable_one_of_the_same_length(self):
        src = vbmeta()
        out = self.run_on(src)
        self.assertEqual(len(out), len(src))
        (f1, l1), (f2, l2) = lines_of(out)
        self.assertEqual(f1, 1)
        self.assertEqual(len(l1), len(VERITY))
        self.assertEqual(l1.rstrip(),
                         'dm="1 vroot none rw 1,0 1031864 linear PARTUUID=$(ANDROID_SYSTEM_PARTUUID) 0" root=/dev/dm-0')
        self.assertEqual((f2, l2), (2, PLAIN))
        self.assertEqual(struct.unpack_from('>I', out, 120)[0], 0)
        diff = [i for i in range(len(src)) if src[i] != out[i]]
        self.assertTrue(diff and min(diff) > 256, 'only the command line changes, not the header')

    def test_it_refuses_a_vbmeta_with_flags(self):
        with self.assertRaises(SystemExit):
            self.run_on(vbmeta(flags=1))

    def test_it_refuses_one_already_linear(self):
        once = self.run_on(vbmeta())
        with self.assertRaises(SystemExit):
            self.run_on(once)

    def test_it_refuses_a_vbmeta_with_no_verity_line(self):
        with self.assertRaises(SystemExit):
            self.run_on(vbmeta(lines=((2, PLAIN),)))


# --- A dex with the OEM app's shape: class Lenovo, whose <clinit> fills short[][] tables.
CLASS = 'Lcom/google/android/things/sparrow/oemcustom/Lenovo;'


def uleb(v):
    out = bytearray()
    while True:
        b = v & 0x7F
        v >>= 7
        out.append(b | (0x80 if v else 0))
        if not v:
            return bytes(out)


def make_dex(tables, extra_op=None):
    strings = sorted({CLASS, '[[S', '[S', '<clinit>', 'V', 'TAG', 'Ljava/lang/String;'} | set(tables))
    si = {s: i for i, s in enumerate(strings)}
    types = [CLASS, '[[S', '[S', 'V', 'Ljava/lang/String;']
    ti = {t: i for i, t in enumerate(types)}
    fields = [(CLASS, '[[S', name) for name in tables] + [(CLASS, 'Ljava/lang/String;', 'TAG')]
    fi = {f[2]: i for i, f in enumerate(fields)}
    # code: rows, then the payloads after return-void
    code, fixups, payloads = [], [], []
    code += [0x0012]                      # const/4 v0, 0
    code += [0x0069, fi['TAG']]           # sput-object v0, TAG (a field that is no table)
    if extra_op is not None:
        code += [extra_op]
    for name, rows in tables.items():
        code += [0x0113, len(rows)]       # const/16 v1, n
        code += [0x1023, ti['[[S']]       # new-array v0, v1, [[S
        for i, r in enumerate(rows):
            code += [0x2212]              # const/4 v2, 2
            code += [0x2323, ti['[S']]    # new-array v3, v2, [S
            fixups.append((len(code), r))
            code += [0x0326, 0, 0]        # fill-array-data v3, +payload
            code += [0x0413, i]           # const/16 v4, i
            code += [0x034D, 0x0400]      # aput-object v3, v0, v4
        code += [0x0069, fi[name]]        # sput-object v0, <table>
    code += [0x000E]                      # return-void
    if len(code) % 2:
        code += [0x0000]                  # nop: payloads are 4-byte aligned
    for at, r in fixups:
        off = len(code) - at
        code[at + 1], code[at + 2] = off & 0xFFFF, off >> 16
        data = struct.pack('<%dh' % len(r), *r)
        data += b'\0' * (len(data) % 2)
        code += [0x0300, 2, len(r) & 0xFFFF, len(r) >> 16] + list(struct.unpack('<%dH' % (len(data) // 2), data))
    # layout
    b = bytearray(0x70)
    def here():
        return len(b)
    str_data = []
    for s in strings:
        str_data.append(here())
        b += uleb(len(s)) + s.encode() + b'\0'
    while len(b) % 4:
        b.append(0)
    str_ids = here()
    for o in str_data:
        b += struct.pack('<I', o)
    type_ids = here()
    for t in types:
        b += struct.pack('<I', si[t])
    field_ids = here()
    for c, t, n in fields:
        b += struct.pack('<HHI', ti[c], ti[t], si[n])
    method_ids = here()
    b += struct.pack('<HHI', ti[CLASS], 0, si['<clinit>'])
    while len(b) % 4:
        b.append(0)
    code_off = here()
    b += struct.pack('<HHHHII', 5, 0, 0, 0, 0, len(code)) + struct.pack('<%dH' % len(code), *code)
    while len(b) % 4:
        b.append(0)
    class_data = here()
    b += uleb(len(fields)) + uleb(0) + uleb(1) + uleb(0)
    prev = 0
    for i in range(len(fields)):
        b += uleb(i - prev) + uleb(0x0009)
        prev = i
    b += uleb(0) + uleb(0x10008) + uleb(code_off)
    while len(b) % 4:
        b.append(0)
    class_defs = here()
    b += struct.pack('<8I', ti[CLASS], 1, 0xFFFFFFFF, 0, 0xFFFFFFFF, 0, class_data, 0)
    b[0:4] = b'dex\n'
    struct.pack_into('<II', b, 0x38, len(strings), str_ids)
    struct.pack_into('<II', b, 0x40, len(types), type_ids)
    struct.pack_into('<II', b, 0x50, len(fields), field_ids)
    struct.pack_into('<II', b, 0x58, 1, method_ids)
    struct.pack_into('<II', b, 0x60, 1, class_defs)
    return bytes(b)


class OemTables(unittest.TestCase):
    TABLES = {
        'AMPLIFIER_HIZ_STATE': [[0x00, 0x00], [0x7F, 0x00], [0x03, 0x02]],
        'AMP_INIT': [[0x00, 0x00], [0x7F, 0x00], [0x03, 0x02], [0x01, 0x11], [0x03, 0x03], [0xFE, 0xFF]],
        'MIC_ADC_INIT': [[0x00, 0x00], [0x01, 0x01]],
    }

    def run_on(self, dex):
        with tempfile.TemporaryDirectory() as t:
            apk = os.path.join(t, 'app.apk')
            with zipfile.ZipFile(apk, 'w') as z:
                z.writestr('classes.dex', dex)
            out = os.path.join(t, 'out')
            sys.stdout = io.StringIO()
            try:
                ot.main(apk, out)
                printed = sys.stdout.getvalue()
            finally:
                sys.stdout = sys.__stdout__
            files = {}
            for name in os.listdir(out):
                with open(os.path.join(out, name), 'rb') as f:
                    files[name] = f.read()
            return files, printed

    def test_the_tables_come_out_as_register_value_pairs_in_order(self):
        files, printed = self.run_on(make_dex(self.TABLES))
        for name, fn in ot.TABLES.items():
            self.assertEqual(files[fn], b''.join(bytes(p) for p in self.TABLES[name]), fn)
        self.assertIn('amp_init.bin: 6 writes', printed)

    def test_a_missing_table_stops_it(self):
        t = dict(self.TABLES)
        del t['MIC_ADC_INIT']
        with self.assertRaises(SystemExit):
            self.run_on(make_dex(t))

    def test_a_row_that_is_not_a_byte_pair_stops_it(self):
        t = dict(self.TABLES)
        t['AMP_INIT'] = [[0x00, 0x00], [0x01, 0x100]]
        with self.assertRaises(SystemExit):
            self.run_on(make_dex(t))
        t['AMP_INIT'] = [[0x00, 0x00, 0x00]]
        with self.assertRaises(SystemExit):
            self.run_on(make_dex(t))

    def test_an_instruction_it_does_not_know_stops_it(self):
        with self.assertRaises(ValueError):
            self.run_on(make_dex(self.TABLES, extra_op=0x00D8))  # add-int/lit8: not in this initializer


# --- The bootloader's A/B record in misc: libavb's AvbABData at byte 2048.
INIT = os.path.join(HERE, 'linux', 'sparrow', 'init')


def ab_record(a, b, crc=None):
    body = b'\0AB0' + bytes([1, 0, 0, 0]) + bytes(a) + bytes(b) + bytes(12)
    return body + struct.pack('>I', zlib.crc32(body) if crc is None else crc)


class ModuleCheck(unittest.TestCase):
    """check-modules.py: only modules the stock kernel would take."""

    MAGIC = '4.4.95+ SMP preempt mod_unload modversions aarch64'

    def setUp(self):
        self.stock = {'kfree': 0x1111, 'module_layout': 0x2222}
        self.mods = {
            'a.ko': (self.MAGIC + ' ', {'kfree': 0x1111, 'module_layout': 0x2222}, {'kfree'}, {'hci_up': 0x33}),
            'b.ko': (self.MAGIC, {'hci_up': 0x33, 'module_layout': 0x2222}, {'hci_up'}, {}),
        }

    def check(self):
        return check_modules.check(self.stock, self.MAGIC, self.mods)

    def test_modules_with_the_kernels_versions_pass(self):
        self.assertEqual(self.check(), [])

    def test_another_version_is_refused(self):
        self.mods['a.ko'][1]['kfree'] = 0x1112
        self.assertEqual(len(self.check()), 1)

    def test_a_symbol_the_kernel_lacks_is_refused(self):
        self.mods['a.ko'][1]['new_call'] = 1
        self.assertIn('not in the stock kernel', self.check()[0])

    def test_an_import_without_a_version_is_refused(self):
        self.mods['a.ko'][2].add('memcpy')
        self.assertIn('has no version', self.check()[0])

    def test_another_vermagic_is_refused(self):
        self.stock = dict(self.stock)
        self.mods['b.ko'] = ('4.4.22+ SMP',) + self.mods['b.ko'][1:]
        self.assertIn('vermagic', self.check()[0])

    def test_the_stock_lists_read(self):
        lists = {}
        for kernel in ('2020', '2021'):
            with open(os.path.join(SP, 'bt-modules', 'stock-symvers-%s.txt' % kernel)) as f:
                rows = [line.split() for line in f]
            self.assertTrue(all(len(crc) == 10 and int(crc, 16) for crc, _ in rows))
            lists[kernel] = {name: crc for crc, name in rows}
        self.assertEqual(set(lists['2020']), set(lists['2021']))
        # What keeps one kernel's modules off the other.
        self.assertNotEqual(lists['2020']['module_layout'], lists['2021']['module_layout'])


class ModuleChoice(unittest.TestCase):
    """device.conf: the Bluetooth modules built for the kernel that runs."""

    def picked(self, version):
        with tempfile.TemporaryDirectory() as d:
            proc = os.path.join(d, 'version')
            if version is not None:
                with open(proc, 'w') as f:
                    f.write(version)
            conf = os.path.join(SP, 'overlay', 'etc', 'techo5', 'device.conf')
            r = subprocess.run(['sh', '-ec', '. "$1"; echo "$T5_MODULES $BT_STACK"', 'sh', conf], check=True,
                               env=dict(os.environ, T5_PROC_VERSION=proc), stdout=subprocess.PIPE)
            return r.stdout.decode().split()

    BANNER = 'Linux version 4.4.95+ (android-build@host) (gcc version 4.9.x 20150123 (prerelease) (GCC) ) #1 SMP PREEMPT %s\n'

    def test_each_known_kernel_gets_its_own(self):
        for built, kernel in (('Sun Dec 13 06:40:10 UTC 2020', '2020'), ('Tue Oct 5 18:35:18 UTC 2021', '2021')):
            self.assertEqual(self.picked(self.BANNER % built), ['/lib/modules/4.4.95+/' + kernel, 'modules'])

    def test_another_kernel_gets_none(self):
        for text in (self.BANNER % 'Mon Mar 1 10:00:00 UTC 2021', self.BANNER % 'Mon Mar 1 10:00:00 UTC 2020', '', None):
            self.assertEqual(self.picked(text)[0], '/lib/modules/4.4.95+/unknown-kernel', text)


class AbRecord(unittest.TestCase):
    def setUp(self):
        src = open(INIT).read()
        self.lib = src[src.index('# crc32 <byte>'):src.index('# The kernel is up')]
        self.tmp = tempfile.TemporaryDirectory()
        self.misc = os.path.join(self.tmp.name, 'misc')

    def tearDown(self):
        self.tmp.cleanup()

    def run_it(self, rec):
        misc = bytearray(os.urandom(65536))
        misc[2048:2080] = rec
        with open(self.misc, 'wb') as f:
            f.write(misc)
        r = subprocess.run(['/bin/sh', '-c', self.lib + '\nsparrow_ab_good "$1"', 'sh', self.misc],
                           capture_output=True, text=True)
        after = open(self.misc, 'rb').read()
        self.assertEqual(after[:2048] + after[2080:], bytes(misc[:2048] + misc[2080:]))
        return r, after[2048:2080]

    def test_slot_a_is_marked_successful_and_the_crc_rewritten(self):
        r, rec = self.run_it(ab_record([15, 4, 0, 0], [14, 0, 0, 0]))
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        self.assertEqual(rec, ab_record([15, 0, 1, 0], [14, 0, 0, 0]))

    def test_a_marked_record_is_left_alone(self):
        good = ab_record([15, 0, 1, 0], [0, 0, 0, 0])
        r, rec = self.run_it(good)
        self.assertEqual((r.returncode, rec), (0, good))
        self.assertIn('already', r.stdout)

    def test_a_bad_crc_or_magic_or_an_unbootable_slot_a_is_not_touched(self):
        for bad in (ab_record([15, 4, 0, 0], [14, 0, 0, 0], crc=1),
                    b'\0AB1' + ab_record([15, 4, 0, 0], [14, 0, 0, 0])[4:],
                    ab_record([0, 0, 0, 0], [14, 0, 0, 0])):
            r, rec = self.run_it(bad)
            self.assertEqual((r.returncode, rec), (1, bad), r.stdout)


class InstallerArchive(unittest.TestCase):
    """The block that looks at the start of userdata: the installer's tar archive is unpacked and the
    partition marked for a new filesystem; a blank one is marked; anything else is left alone."""

    def setUp(self):
        src = open(INIT).read()
        start = src.index('INSTALLED=\nNEW_DATA=')
        end = src.index('\nfi\n', start) + 4
        self.tmp = tempfile.TemporaryDirectory()
        self.out = os.path.join(self.tmp.name, 'install')
        self.block = src[start:end].replace('/tmp/install', self.out)

    def tearDown(self):
        self.tmp.cleanup()

    def run_on(self, head):
        dev = os.path.join(self.tmp.name, 'userdata')
        with open(dev, 'wb') as f:
            f.write(head + bytes(8 << 20))
        script = 'crumb() { echo "$*"; }\nDATA_DEV="$1"\n' + self.block + '\necho "[$INSTALLED] [$NEW_DATA]"'
        r = subprocess.run(['/bin/sh', '-c', script, 'sh', dev], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        return r.stdout.strip().splitlines()[-1]

    def test_the_archive_is_unpacked_and_userdata_gets_a_new_filesystem(self):
        buf = io.BytesIO()
        with tarfile.open(fileobj=buf, mode='w', format=tarfile.USTAR_FORMAT) as t:
            for name, data in (('settings/name', b'Kitchen\n'), ('lenovo/amp_init.bin', b'\1' * 3332),
                               ('lenovo/modules/wlan_drv_gen4_mt7668.ko', b'\2' * (2 << 20))):
                info = tarfile.TarInfo(name)
                info.size = len(data)
                t.addfile(info, io.BytesIO(data))
        self.assertEqual(self.run_on(buf.getvalue()), "[1] [it holds the installer's archive]")
        self.assertEqual(open(os.path.join(self.out, 'settings', 'name')).read(), 'Kitchen\n')
        self.assertEqual(os.path.getsize(os.path.join(self.out, 'lenovo', 'modules', 'wlan_drv_gen4_mt7668.ko')), 2 << 20)

    def test_a_blank_userdata_is_marked_and_a_filesystem_is_left_alone(self):
        self.assertEqual(self.run_on(b''), '[] [it is blank (all zeros)]')
        self.assertEqual(self.run_on(bytes(1024) + b'\x53\xef'), '[] []')
        self.assertFalse(os.path.exists(self.out))


if __name__ == '__main__':
    unittest.main()
