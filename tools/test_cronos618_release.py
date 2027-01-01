#!/usr/bin/env python3
"""Offline checks of what release.ps1 does for the Shows on Linux 6.18 (-Cronos618Rootfs, -Checkers618Rootfs, -Crown618Rootfs
and the boot image and sources that go with each): the script names the right things, and check-image.py refuses the mic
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
        for opt in ('Cronos618', 'Checkers618', 'Crown618'):
            for part in ('Rootfs', 'Boot', 'Source', 'WifiSource'):
                self.assertIn('[string]$%s%s = ' % (opt, part), RELEASE)
                self.assertRegex(RELEASE, r"Opt = '%s';[^}]*\b%s = \$%s%s\b" % (opt, part, opt, part))
        for want in ('mt76x8-wlan-techo5-$($b6.Dev)618-$Version-source.tar.xz',
                     '"mt76x8_wlan-$dev6-source/README.TECHO5"', 'usr/share/licenses/mt76x8_wlan/LICENSE',
                     'techo5-rootfs-$($b6.Dev)618-$Version.tar.gz', 'techo5-boot-${dev6}618-$Version.img',
                     'linux-$kver-techo5-${dev6}618-$Version-source.tar.xz', '"arm-$($b6.Dev)618=$($b6.RootfsNamed)"',
                     '"T5_BOARD=${dev6}618"', '"T5_ROOTFS_KEY=arm-${dev6}618"', 'boot-$dev6.img.sha256',
                     '--board $dev6 --system'):
            self.assertIn(want, RELEASE)

    def test_nothing_names_a_board_in_single_quotes(self):
        # '...$dev6...' is not expanded, so the check it is in would compare with the text itself
        for n, line in enumerate(RELEASE.splitlines(), 1):
            if not line.lstrip().startswith('#'):
                for q in re.findall(r"""'([^']*)'""", re.sub(r'"[^"]*"', '""', line)):
                    self.assertNotRegex(q, r'\$\{?(dev6|b6)', 'line %d' % n)

    def test_each_mic_program_is_the_one_the_installer_takes(self):
        import importlib.util
        spec = importlib.util.spec_from_file_location(
            'extract_fpga', os.path.join(HERE, 'linux', 'mt8163', 'kernel', 'extract_fpga.py'))
        ef = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(ef)
        for dev, name in (('cronos', 'i2s_to_spi_4ch_v208.bin'), ('checkers', 'i2s_to_spi_4ch_v193.bin'),
                          ('crown', 'i2s_to_spi_6ch_v183.bin')):
            size, sha = ef.KNOWN[name][:2]
            self.assertRegex(RELEASE, r"Dev = '%s';[^}]*Fpga = '%s'; FpgaSize = %d; FpgaSha = '%s'" % (dev, re.escape(name), size, sha))

    def test_every_list_of_rootfs_has_all_three(self):
        # A list that misses one would skip its checks (the vendor tree, the FPGA program, the Tailscale pin).
        code = [l for l in RELEASE.splitlines() if not l.lstrip().startswith('#')]
        lists = [l for l in code if '@(' in l and 'pscustomobject' not in l
                 and re.search(r'\$(Cronos|Checkers|Crown)618Rootfs', l)]
        self.assertGreaterEqual(len(lists), 6)
        for line in lists:
            self.assertIn('$Cronos618Rootfs, $Checkers618Rootfs, $Crown618Rootfs)', line)
        for opt in ('Cronos618', 'Checkers618', 'Crown618'):
            self.assertIn('Path = $%sRootfs; Kbase = $false }' % opt, RELEASE)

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
        for board in ('cronos618', 'checkers618', 'crown618'):
            with open(os.path.join(HERE, 'linux', board, 'overlay', 'etc', 'techo5', 'device.conf')) as f:
                conf = f.read()
            self.assertIn('T5_BOARD=%s\n' % board, conf)
            self.assertIn('T5_ROOTFS_KEY=arm-%s\n' % board, conf)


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
