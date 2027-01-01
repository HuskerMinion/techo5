#!/usr/bin/env python3
"""Offline checks of the Echo Pop (MT8519) kernel recipe's patches.

    python3 tools/linux/mt8519/kernel/test_recipe.py

The flash checks need an unpacked linux-6.18.56 tree (only drivers/mtd/nand/spi is read, into a temporary copy):
set T5_LINUX_SRC, or keep it in refs/linux-6.18.56 of the checkout. Without one they are skipped.
"""
import glob
import hashlib
import os
import re
import shutil
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, '..', '..', '..', '..'))
PATCHES = sorted(glob.glob(os.path.join(HERE, 'patches', '*.patch')))
SRC = os.environ.get('T5_LINUX_SRC') or os.path.join(REPO, 'refs', 'linux-6.18.56')
NANDDIR = os.path.join('drivers', 'mtd', 'nand', 'spi')

# The Macronix chips with two planes that the core would otherwise send the plane bit to twice: spi-mtk-snfi has no
# dirmap ops, so spi-mem adds the per-plane dirmap offset to a column that already has the bit.
TWO_PLANE = ('MX35LF2GE4AB', 'MX35LF2G24AD', 'MX35LF4G24AD', 'MX35LF2G14AC', 'MX35UF4G24AD', 'MX35UF2G14AC',
             'MX35UF2G24AD')


def chips(path):
    """{name: (planes a LUN, the entry's text)} of one manufacturer's table."""
    with open(path, encoding='utf-8') as f:
        text = f.read()
    out = {}
    for entry in re.split(r'(?=SPINAND_INFO\(")', text)[1:]:
        name = entry.split('"')[1]
        org = re.search(r'NAND_MEMORG\(([^)]*)\)', entry).group(1).split(',')
        out[name] = (int(org[6]), entry)
    return out


class Series(unittest.TestCase):
    def test_numbers_run_without_a_gap(self):
        self.assertEqual([os.path.basename(p)[:4] for p in PATCHES], ['%04d' % n for n in range(1, len(PATCHES) + 1)])

    def test_the_readme_names_the_last_patch(self):
        with open(os.path.join(HERE, 'README.md'), encoding='utf-8') as f:
            self.assertIn('`%s`' % os.path.basename(PATCHES[-1])[:4], f.read())


@unittest.skipUnless(os.path.isdir(os.path.join(SRC, NANDDIR)), 'no linux-6.18.56 tree (set T5_LINUX_SRC)')
class Flash(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        shutil.copytree(os.path.join(SRC, NANDDIR), os.path.join(cls.tmp.name, NANDDIR),
                        ignore=shutil.ignore_patterns('*.o', '*.cmd'))
        for p in PATCHES:
            with open(p, encoding='utf-8') as f:
                text = f.read()
            if '+++ b/%s/' % NANDDIR.replace(os.sep, '/') not in text:
                continue
            subprocess.run(['patch', '-d', cls.tmp.name, '-p1', '--forward', '--batch', '--fuzz=0',
                            '--no-backup-if-mismatch', '-s', '-i', p], check=True)

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def tables(self, root):
        out = {}
        for path in glob.glob(os.path.join(root, NANDDIR, '*.c')):
            out.update(chips(path))
        return out

    def test_no_two_plane_chip_gets_the_plane_bit_from_the_core(self):
        table = self.tables(self.tmp.name)
        flagged = sorted(n for n, (planes, e) in table.items() if planes > 1 and 'PLANE_SELECT_BIT' in e)
        self.assertEqual(flagged, [])

    def test_only_those_entries_change_and_the_tested_toshiba_does_not(self):
        before, after = self.tables(SRC), self.tables(self.tmp.name)
        self.assertEqual(sorted(before), sorted(after))
        changed = sorted(n for n in before if before[n] != after[n])
        self.assertEqual(changed, sorted(TWO_PLANE))
        self.assertEqual(before['TC58CVG2S0HRAIJ'], after['TC58CVG2S0HRAIJ'])
        self.assertEqual(after['TC58CVG2S0HRAIJ'][0], 1)
        # core.c and the controller are as they were for every chip.
        with open(os.path.join(SRC, NANDDIR, 'core.c'), 'rb') as a, open(os.path.join(self.tmp.name, NANDDIR, 'core.c'), 'rb') as b:
            self.assertEqual(hashlib.sha256(a.read()).hexdigest(), hashlib.sha256(b.read()).hexdigest())


if __name__ == '__main__':
    unittest.main()
