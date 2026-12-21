#!/usr/bin/env python3
"""Offline checks of what release.ps1 does for the Show 5 2nd gen on Linux 6.18 (-Cronos618Rootfs,
-Cronos618Boot, -Cronos618Source): the script names the right things, and check-image.py refuses the mic
FPGA program in a rootfs tarball. No kernel is built.

    python3 tools/test_cronos618_release.py
"""
import io
import os
import re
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
                     '[string]$Cronos618WifiSource', 'mt76x8-wlan-techo5-cronos618-$Version-source.tar.xz',
                     'mt76x8_wlan-cronos-source/README.TECHO5', 'usr/share/licenses/mt76x8_wlan/LICENSE',
                     'techo5-rootfs-cronos618-$Version.tar.gz', 'techo5-boot-cronos618-$Version.img',
                     'linux-$kver-techo5-cronos618-$Version-source.tar.xz', '-rootfs-arm-cronos618',
                     'T5_BOARD=cronos618', 'T5_ROOTFS_KEY=arm-cronos618', 'boot-cronos.img.sha256',
                     '--board cronos --system', 'i2s_to_spi'):
            self.assertIn(want, RELEASE)

    def test_the_four_go_together_and_stay_optional(self):
        self.assertIn('-notin 0, 4', RELEASE)

    def test_the_wifi_source_name_matches_the_build(self):
        # build.sh writes the module's source under the name release.ps1 reads, and the notice it puts in the rootfs
        with open(os.path.join(HERE, 'linux', 'mt8163', 'kernel', 'build.sh')) as f:
            build = f.read()
        self.assertIn('mt76x8_wlan-$BOARD-source.tar.xz', build)
        self.assertIn('usr/share/licenses/mt76x8_wlan', build)
        with open(os.path.join(HERE, 'linux', 'mainline', 'mt7668', 'build-modules.sh')) as f:
            mods = f.read()
        self.assertIn('$MODULE_NAME-$BOARD-source', mods)
        self.assertIn('module sha256: $MOD_SHA', mods)

    def test_the_rootfs_script_matches(self):
        with open(os.path.join(HERE, 'linux', 'cronos618', 'overlay', 'etc', 'techo5', 'device.conf')) as f:
            conf = f.read()
        self.assertIn('T5_BOARD=cronos618\n', conf)
        self.assertIn('T5_ROOTFS_KEY=arm-cronos618\n', conf)


class Quoting(unittest.TestCase):
    def test_no_variable_runs_into_a_colon_in_a_double_quoted_string(self):
        # "$Name: ..." is read by PowerShell as a drive-qualified variable and refuses to parse
        # (InvalidVariableReferenceWithDrive); it must be "${Name}: ...". $env:, $script: and the like are fine.
        bad = []
        for n, line in enumerate(RELEASE.splitlines(), 1):
            for q in re.findall(r'"[^"]*"', line):
                for m in re.finditer(r'\$([A-Za-z_][A-Za-z0-9_]*):', q):
                    if m.group(1).lower() not in ('env', 'script', 'global', 'local', 'private', 'using', 'variable', 'function'):
                        bad.append('%d: %s' % (n, q))
        self.assertEqual(bad, [])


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



class Cronos49PinCheck(unittest.TestCase):
    """release.ps1 refuses a 2nd gen Show 5 4.9 boot image the kernel package does not pin."""

    def test_release_checks_the_boot_image_against_pinned_cronos49(self):
        ps1 = RELEASE
        self.assertIn('pinnedCronos49', ps1)
        self.assertIn('internal/update/kernel/image.go', ps1)

    def test_every_released_4_9_image_is_pinned(self):
        with open(os.path.join(HERE, '..', 'echod', 'internal', 'update', 'kernel', 'image.go'), encoding='utf-8') as f:
            go = f.read()
        block = go[go.index('var pinnedCronos49'):]
        block = block[:block.index('}')]
        for h in ('7e9ce93a54fc613cbfab5d15929aa06bfd6f63c2c432d6f8261b3599fc3cd791',
                  '3af79f059e23ca89a0529b158c009752babd9b3ef0f761ed1f0846016c93aff1',
                  '795b56326fe11a266b0dc0cc888063f7c8af43dbb4aa5fbdaef3d792a545c531'):
            self.assertIn('"%s"' % h, block)


if __name__ == '__main__':
    unittest.main()
