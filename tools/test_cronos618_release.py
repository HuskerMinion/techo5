#!/usr/bin/env python3
"""Offline checks of what release.ps1 does for the Show 5 2nd gen on Linux 6.18 (-Cronos618Rootfs,
-Cronos618Boot, -Cronos618Source): the script names the right things, and check-image.py refuses the mic
FPGA program in a rootfs tarball. No kernel is built.

    python3 tools/test_cronos618_release.py
"""
import io
import os
import subprocess
import sys
import tarfile
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
with open(os.path.join(HERE, 'release.ps1'), encoding='utf-8') as _f:
    RELEASE = _f.read()


def tarball(path, names):
    with tarfile.open(path, 'w:gz') as t:
        for n in names:
            info = tarfile.TarInfo(n)
            info.size = 3
            t.addfile(info, io.BytesIO(b'abc'))


class ReleaseScript(unittest.TestCase):
    def test_the_params_and_names(self):
        for want in ('[string]$Cronos618Rootfs', '[string]$Cronos618Boot', '[string]$Cronos618Source',
                     'techo5-rootfs-cronos618-$Version.tar.gz', 'techo5-boot-cronos618-$Version.img',
                     'linux-$kver-techo5-cronos618-$Version-source.tar.xz', '-rootfs-arm-cronos618',
                     'T5_BOARD=cronos618', 'T5_ROOTFS_KEY=arm-cronos618', 'boot-cronos.img.sha256',
                     '--board cronos --system', 'i2s_to_spi'):
            self.assertIn(want, RELEASE)

    def test_the_three_go_together_and_stay_optional(self):
        self.assertIn('-notin 0, 3', RELEASE)

    def test_the_rootfs_script_matches(self):
        with open(os.path.join(HERE, 'linux', 'cronos618', 'overlay', 'etc', 'techo5', 'device.conf')) as f:
            conf = f.read()
        self.assertIn('T5_BOARD=cronos618\n', conf)
        self.assertIn('T5_ROOTFS_KEY=arm-cronos618\n', conf)


class FpgaProgram(unittest.TestCase):
    def run_check(self, names):
        with tempfile.TemporaryDirectory() as d:
            p = os.path.join(d, 'rootfs.tar.gz')
            tarball(p, names)
            r = subprocess.run([sys.executable, '-I', os.path.join(HERE, 'check-image.py'),
                                '--no-file', 'i2s_to_spi_4ch_v208.bin', p], capture_output=True, text=True)
            return r.returncode

    def test_a_clean_rootfs_passes(self):
        self.assertEqual(self.run_check(['./usr/local/bin/techo5', './etc/techo5/device.conf']), 0)

    def test_the_fpga_program_is_refused(self):
        self.assertNotEqual(self.run_check(['./usr/local/bin/techo5', './lib/firmware/i2s_to_spi_4ch_v208.bin']), 0)


if __name__ == '__main__':
    unittest.main()
