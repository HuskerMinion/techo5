#!/usr/bin/env python3
"""Offline tests for the Lenovo Smart Display 7's store tools, tools/linux/ivy: vbmeta-linear.py, which
swaps the display's dm-verity table for a linear one and names the board, factory-tables.py, which takes
the amplifier and microphone tables out of Lenovo's factory test app, kernel-info.py, which reads what a
Bluetooth module has to match from the stock kernel, and the init's A/B-record writer (ivy_ab_good). What
is the Smart Clock's too is tested by test_sparrow.py's classes. No unit, no Lenovo files: everything read
here is made here, with the layout the real ones have.

    python3 tools/test_ivy.py
"""
import gzip
import importlib.util
import io
import os
import struct
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
IVY = os.path.join(HERE, 'linux', 'ivy')
sys.dont_write_bytecode = True
sys.path.insert(0, HERE)
import test_sparrow as clock  # noqa: E402


def load(name):
    spec = importlib.util.spec_from_file_location('ivy_' + name.replace('-', '_'), os.path.join(IVY, name + '.py'))
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    return m


vl = load('vbmeta-linear')
ki = load('kernel-info')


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

    def test_the_verity_table_becomes_a_linear_one_that_names_the_board(self):
        src = clock.vbmeta()
        out = self.run_on(src)
        self.assertEqual(len(out), len(src))
        (_, line), other = clock.lines_of(out)
        self.assertEqual(len(line), len(clock.VERITY))
        self.assertEqual(line.rstrip(), 'dm="1 vroot none rw 1,0 1031864 linear PARTUUID=$(ANDROID_SYSTEM_PARTUUID) 0" '
                                        'root=/dev/dm-0 techo5.board=ivy')
        self.assertEqual(other, (2, clock.PLAIN))

    def test_it_refuses_one_already_linear_or_with_flags(self):
        for img in (self.run_on(clock.vbmeta()), clock.vbmeta(flags=1)):
            with self.assertRaises(SystemExit):
                self.run_on(img)


class FactoryTables(unittest.TestCase):
    CLASS = 'Lcom/yha/factory/domain/Lenovo;'
    FILES = {'AMPLIFIER_HIZ_STATE': 'amp_hiz.bin', 'AMP_INIT': 'amp_init.bin', 'MIC_ADC_INIT': 'mic_init.bin'}
    TABLES = clock.OemTables.TABLES

    def vdex(self, tables, name=CLASS, **kw):
        was, clock.CLASS = clock.CLASS, name
        try:
            dex = bytearray(clock.make_dex(tables, **kw))
        finally:
            clock.CLASS = was
        dex[4:8] = b'035\0'
        struct.pack_into('<I', dex, 0x20, len(dex))
        return b'vdex006\0' + bytes(20) + bytes(dex) + bytes(64)

    def run_on(self, vdex):
        with tempfile.TemporaryDirectory() as t:
            src = os.path.join(t, 'factory.vdex')
            with open(src, 'wb') as f:
                f.write(vdex)
            r = subprocess.run([sys.executable, '-B', os.path.join(IVY, 'factory-tables.py'), src, t],
                               capture_output=True, text=True)
            files = {}
            for name in os.listdir(t):
                if name.endswith('.bin'):
                    with open(os.path.join(t, name), 'rb') as f:
                        files[name] = f.read()
            return r, files

    def test_the_tables_come_out_as_register_value_pairs_in_order(self):
        r, files = self.run_on(self.vdex(self.TABLES))
        self.assertEqual(r.returncode, 0, r.stderr)
        for name, fn in self.FILES.items():
            self.assertEqual(files[fn], b''.join(bytes(p) for p in self.TABLES[name]), fn)
        self.assertIn('amp_init.bin: 6 register writes', r.stdout)

    def test_anything_else_stops_it_with_nothing_written(self):
        missing = {k: v for k, v in self.TABLES.items() if k != 'MIC_ADC_INIT'}
        for why, vdex in {
            'no MIC_ADC_INIT': self.vdex(missing),
            'not a register and a byte': self.vdex(dict(self.TABLES, AMP_INIT=[[0x00, 0x00], [0x01, 0x100]])),
            'unknown instruction': self.vdex(self.TABLES, extra_op=0x00D8),
            'no class': self.vdex(self.TABLES, name='Lcom/example/Other;'),
        }.items():
            r, files = self.run_on(vdex)
            self.assertNotEqual(r.returncode, 0, why)
            self.assertIn(why, r.stderr)
            self.assertEqual(files, {}, why)


# --- An arm64 kernel with what kernel-info.py reads: the export table, whose pointers are only in the
# relocations, the symbols' versions right after it, and the configuration.
BASE = 0xffffff8008080000
SYMBOLS = ['symbol_%04d' % i for i in range(1100)]
CONFIG = b'CONFIG_MODVERSIONS=y\n'


def kernel(symbols=SYMBOLS, relocations=True):
    img = bytearray(0x200)
    img[56:60] = b'ARMd'
    at = []
    for s in symbols:
        at.append(len(img))
        img += s.encode() + b'\0'
    img += bytes(-len(img) % 8)
    table = len(img)
    img += bytes(16 * len(symbols)) + b''.join(struct.pack('<Q', 0x1000 + i) for i in range(len(symbols)))
    img += bytes(8)
    if relocations:
        for i, name in enumerate(at):
            for where, value in ((table + 16 * i, 0x100), (table + 16 * i + 8, name)):
                img += struct.pack('<3Q', BASE + where, 0x403, BASE + value)
    return bytes(img) + b'IKCFG_ST' + gzip.compress(CONFIG) + b'IKCFG_ED'


class KernelInfo(unittest.TestCase):
    def test_every_symbol_has_its_own_version(self):
        self.assertEqual(ki.exports(kernel()), {s: 0x1000 + i for i, s in enumerate(SYMBOLS)})

    def test_the_configuration_is_the_kernels(self):
        self.assertEqual(ki.config(kernel()), CONFIG)

    def test_a_boot_image_is_unpacked(self):
        header = bytearray(2048)
        header[:8] = b'ANDROID!'
        struct.pack_into('<I', header, 36, 2048)
        with tempfile.TemporaryDirectory() as t:
            path = os.path.join(t, 'boot')
            for boot, good in ((bytes(header) + gzip.compress(kernel()) + bytes(99), True),
                               (bytes(header) + gzip.compress(bytes(4096)), False), (bytes(4096), False)):
                with open(path, 'wb') as f:
                    f.write(boot)
                if good:
                    self.assertEqual(ki.image(path), kernel())
                else:
                    with self.assertRaises(ValueError):
                        ki.image(path)

    def test_a_kernel_it_cannot_read_is_refused(self):
        for img in (kernel(relocations=False), kernel(symbols=SYMBOLS[:600])):
            with self.assertRaises(ValueError):
                ki.exports(img)


class AbRecord(clock.AbRecord):
    """The Smart Clock's own tests of its A/B-record writer, on the display's."""

    def setUp(self):
        super().setUp()
        with open(os.path.join(IVY, 'init')) as f:
            src = f.read()
        lib = src[src.index('# crc32 <byte>'):src.index('# The kernel is up')]
        self.assertIn('ivy_ab_good() {', lib)
        self.lib = lib.replace('ivy_ab_good', 'sparrow_ab_good')  # the name those tests call it by


if __name__ == '__main__':
    unittest.main()
