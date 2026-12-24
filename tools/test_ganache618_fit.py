#!/usr/bin/env python3
"""The Dot 4's 6.18 boot FIT carries both models: each board's configuration names lead to its own device tree, and
check-dts.py refuses a mixed-up one. Uses small stand-in trees; needs dtc and fdtget."""
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
KERNEL = os.path.join(HERE, 'linux', 'mt8512', 'kernel')
TOOLS = all(shutil.which(t) for t in ('dtc', 'fdtget'))


def text(*p, base=KERNEL):
    with open(os.path.join(base, *p), encoding='utf-8') as f:
        return f.read()


class Source(unittest.TestCase):
    def test_the_map_names_every_output_once(self):
        m = re.search(r'channel-map = /bits/ 8 <([^>]*)>', text('dts', 'mt8512-amazon-ganache.dtsi'))
        self.assertEqual(sorted(int(v) for v in m.group(1).split()), list(range(36)))

    def test_the_names_the_daemon_looks_for(self):
        patch = next(p for p in os.listdir(os.path.join(KERNEL, 'patches')) if p.startswith('0033-'))
        body = text('patches', patch)
        clock = text('..', 'echod', 'internal', 'hardware', 'segclock', 'segclock.go', base=HERE)
        for const, want in (('frameName', '{ "%s" },'), ('frameDriver', '.name = "%s",')):
            name = re.search(const + r'\s*= "([^"]+)"', clock).group(1)
            self.assertIn(want % name, body)

    def test_the_plain_dot_4_has_no_readout(self):
        self.assertNotIn('lp5036-frame', text('dts', 'mt8512-amazon-brownie.dts'))


@unittest.skipUnless(TOOLS, 'needs dtc and fdtget')
class Fit(unittest.TestCase):
    def setUp(self):
        self.d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.d)
        image = bytearray(4096)
        image[16:24] = (0x100000).to_bytes(8, 'little')
        image[56:60] = b'ARM\x64'
        self.write('Image', bytes(image))
        self.write('rd', b'ramdisk')
        for name in ('brownie', 'ganache'):
            subprocess.run(['dtc', '-q', '-I', 'dts', '-O', 'dtb', '-o', self.p(name)], check=True,
                           input=('/dts-v1/; / { compatible = "amazon,%s"; };' % name).encode())

    def p(self, n):
        return os.path.join(self.d, n)

    def write(self, n, b):
        with open(self.p(n), 'wb') as f:
            f.write(b)

    def get(self, node, prop):
        return subprocess.run(['fdtget', '-t', 's', self.p('fit'), node, prop], check=True, capture_output=True,
                              text=True).stdout.strip()

    def fit(self, *extra):
        subprocess.run([sys.executable, os.path.join(KERNEL, 'mkfit.py'), '--image', self.p('Image'), '--dtb', self.p('brownie'),
                        '--ramdisk', self.p('rd'), '--out', self.p('fit'), *extra], check=True, stdout=subprocess.DEVNULL)

    def test_each_board_gets_its_tree(self):
        self.fit('--clock-dtb', self.p('ganache'))
        for conf, fdt in (('conf-1', 'fdt-1'), ('brownie-mt8512-nand-mp-recovery', 'fdt-1'), ('brownie-mt8512-nand-recovery', 'fdt-1'),
                          ('ganache-mt8512-nand-recovery', 'fdt-2'), ('ganache-mt8512-nand-pvt-recovery', 'fdt-2'),
                          ('ganache-mt8512-nand', 'fdt-2')):
            self.assertEqual(self.get('/configurations/' + conf, 'fdt'), fdt, conf)
        self.assertEqual(self.get('/configurations', 'default'), 'brownie-mt8512-nand-recovery')

    def test_one_model_alone(self):
        self.fit()
        names = subprocess.run(['fdtget', '-l', self.p('fit'), '/configurations'], capture_output=True, text=True).stdout
        self.assertNotIn('ganache', names)

    def test_a_tree_of_the_wrong_model_is_refused(self):
        for flags, tree, want in ((['--clock'], 'brownie', 'not the model with clock'), ([], 'ganache', 'not the plain one')):
            r = subprocess.run([sys.executable, os.path.join(KERNEL, 'check-dts.py'), *flags, self.p(tree)], capture_output=True, text=True)
            self.assertEqual(r.returncode, 1)
            self.assertIn(want, r.stderr)


if __name__ == '__main__':
    unittest.main()
