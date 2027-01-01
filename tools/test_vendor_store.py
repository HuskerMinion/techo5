#!/usr/bin/env python3
"""Offline tests for adopting the unit's own decoder libraries into the store (cronos on 6.18,
techo5-lib.sh t5_adopt_vdec_libs), plus busybox syntax checks on the boot scripts and boards' device.conf.

    python3 tools/test_vendor_store.py

Runs under busybox (local busybox or Docker Alpine, via test_lk2nd_ab's harness). No device.
"""
import hashlib
import os
import sys
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
LINUX = os.path.join(HERE, 'linux')
sys.path.insert(0, HERE)
sys.dont_write_bytecode = True
import test_lk2nd_ab as h  # noqa: E402

setUpModule = h.setUpModule
tearDownModule = h.tearDownModule


def put_repo_script(rel, dest, mode=0o644):
    with open(os.path.join(LINUX, rel), 'rb') as f:
        h.put(dest, f.read().replace(b'\r\n', b'\n'), mode)


def install_mount_shims(t, rw_ok=True):
    """Fake mount/umount/mountpoint/sync in t.d/bin that log every call; a remount rw fails unless rw_ok."""
    mount_sh = (
        '#!/bin/sh\n'
        'echo "mount $*" >> %s/mounts.log\n'
        'case "$*" in\n'
        '*remount,rw*) exit %d ;;\n'
        'esac\n'
        'exit 0\n'
    ) % (t.d, 0 if rw_ok else 1)
    h.put(t.d + '/bin/mount', mount_sh.encode(), 0o755)
    h.put(t.d + '/bin/umount', ('#!/bin/sh\necho "umount $*" >> %s/mounts.log\nexit 0\n' % t.d).encode(), 0o755)
    h.put(t.d + '/bin/mountpoint', b'#!/bin/sh\nexit 1\n', 0o755)
    h.put(t.d + '/bin/sync', b'#!/bin/sh\nexit 0\n', 0o755)


class ShellSyntax(unittest.TestCase):
    """The boot scripts the store adoption runs in, and the boards' device.conf files, parse under busybox sh."""

    SCRIPTS = (
        'techo5-lib.sh',
        os.path.join('rootfs', 'etc', 'techo5', 'boot.sh'),
        os.path.join('cronos618', 'overlay', 'etc', 'techo5', 'device.conf'),
        os.path.join('checkers618', 'overlay', 'etc', 'techo5', 'device.conf'),
        os.path.join('crown618', 'overlay', 'etc', 'techo5', 'device.conf'),
        os.path.join('athena', 'overlay', 'etc', 'techo5', 'device.conf'),
        os.path.join('thinksmart', 'thinksmart-firmware'),
        os.path.join('thinksmart', 'init'),
        os.path.join('thinksmart', 'overlay', 'etc', 'techo5', 'device.conf'),
    )

    def test_scripts_parse_under_busybox(self):
        for rel in self.SCRIPTS:
            dst = h.TMP + '/syntax-check.sh'
            put_repo_script(rel, dst)
            st, out = h.sh('sh -n %s' % dst)
            self.assertEqual((st, out), (0, ''), rel)


class VdecLibsAdoption(unittest.TestCase):
    """techo5-lib.sh's t5_adopt_vdec_libs and t5_store_has_vdec_libs (cronos618): only the three decoder
    libraries leave the unit's vendor tree, with a manifest, the store read-write only while writing."""

    LIBS = ('libmtk_drvb.so', 'libvcodec_utility.so', 'libvcodecdrv.so')

    def setUp(self):
        h.sh('rm -rf %s/vdec' % h.TMP)
        self.d = h.TMP + '/vdec'
        put_repo_script('techo5-lib.sh', self.d + '/techo5-lib.sh')
        h.sh('mkdir -p %s/bin %s/store/vendor/lib %s/run' % (self.d, self.d, self.d))
        self.files = {n: ('blob-%s\n' % n).encode() for n in self.LIBS}
        for n, data in self.files.items():
            h.put('%s/store/vendor/lib/%s' % (self.d, n), data)
        h.put(self.d + '/store/vendor/lib/libother.so', b'must not be copied\n')
        install_mount_shims(self, rw_ok=True)

    def run_lib(self, cmd, extra_env=''):
        return h.sh(
            'PATH=%s/bin:$PATH T5_STORE=%s/store T5_RUN=%s/run %s '
            'sh -c \'log() { echo "log: $*"; }; . %s/techo5-lib.sh; %s\''
            % (self.d, self.d, self.d, extra_env, self.d, cmd))

    def test_adopts_three_libraries_once(self):
        st, out = self.run_lib('t5_adopt_vdec_libs')
        self.assertEqual(st, 0, out)
        self.assertIn('copied 3 libraries', out)
        for n, data in self.files.items():
            self.assertEqual(h.get('%s/store/vendor/vdec/%s' % (self.d, n)), data, n)
        st, listing = h.sh('ls %s/store/vendor/vdec' % self.d)
        self.assertEqual(sorted(listing.split()), sorted(self.LIBS))  # nothing else, no .new left behind
        st, ls = h.sh('ls %s/store/vendor' % self.d)
        self.assertEqual(sorted(ls.split()), ['lib', 'vdec', 'vdec.sha256'])
        manifest = h.get('%s/store/vendor/vdec.sha256' % self.d).decode()
        self.assertEqual(manifest.splitlines(),
                         ['%s  %s' % (hashlib.sha256(self.files[k]).hexdigest(), k) for k in self.LIBS])
        mounts = h.get(self.d + '/mounts.log').decode()
        self.assertIn('remount,rw', mounts)
        self.assertIn('remount,ro', mounts)
        # second boot: nothing mounted, nothing written, nothing said
        h.sh('rm -f %s/mounts.log' % self.d)
        h.put(self.d + '/store/vendor/lib/libvcodecdrv.so', b'changed later\n')
        st, out2 = self.run_lib('t5_adopt_vdec_libs')
        self.assertEqual((st, out2), (0, ''))
        self.assertIsNone(h.get(self.d + '/mounts.log'))
        self.assertEqual(h.get(self.d + '/store/vendor/vdec/libvcodecdrv.so'), self.files['libvcodecdrv.so'])

    def test_missing_library_leaves_the_store_alone(self):
        h.sh('rm %s/store/vendor/lib/libvcodec_utility.so' % self.d)
        st, out = self.run_lib('t5_adopt_vdec_libs')
        self.assertEqual(st, 1, out)
        self.assertIn('not on this unit', out)
        self.assertIsNone(h.get(self.d + '/mounts.log'))  # no remount at all
        st, _ = h.sh('test -e %s/store/vendor/vdec' % self.d)
        self.assertNotEqual(st, 0)
        st, _ = self.run_lib('t5_store_has_vdec_libs')
        self.assertNotEqual(st, 0)

    def test_store_that_stays_read_only_is_left_alone(self):
        install_mount_shims(self, rw_ok=False)
        st, out = self.run_lib('t5_adopt_vdec_libs')
        self.assertEqual(st, 1, out)
        self.assertIn('could not be made writable', out)
        st, _ = self.run_lib('t5_store_has_vdec_libs')
        self.assertNotEqual(st, 0)

    def test_finds_the_libraries_in_a_slot_and_replaces_a_stale_copy(self):
        h.sh('rm -rf %s/store/vendor/lib; mkdir -p %s/store/slots/b/vendor/lib %s/store/vendor/vdec' % (self.d, self.d, self.d))
        for n, data in self.files.items():
            h.put('%s/store/slots/b/vendor/lib/%s' % (self.d, n), data)
        h.put(self.d + '/store/vendor/vdec/stale.so', b'old\n')  # a half-made earlier attempt, no manifest
        st, out = self.run_lib('t5_adopt_vdec_libs')
        self.assertEqual(st, 0, out)
        st, listing = h.sh('ls %s/store/vendor/vdec' % self.d)
        self.assertEqual(sorted(listing.split()), sorted(self.LIBS))
        st, _ = self.run_lib('t5_store_has_vdec_libs')
        self.assertEqual(st, 0)

    def test_manifest_naming_another_file_is_not_trusted(self):
        st, out = self.run_lib('t5_adopt_vdec_libs')
        self.assertEqual(st, 0, out)
        h.put(self.d + '/store/vendor/vdec.sha256', ('%s  ../../etc/passwd\n' % ('0' * 64)).encode())
        st, _ = self.run_lib('t5_store_has_vdec_libs')
        self.assertNotEqual(st, 0)

    def test_symlinked_source_is_not_used(self):
        h.sh('mv %s/store/vendor/lib %s/real-lib && ln -s %s/real-lib %s/store/vendor/lib' % (self.d, self.d, self.d, self.d))
        st, out = self.run_lib('t5_adopt_vdec_libs', 'T5_VDEC_SRC=%s/store/vendor/lib' % self.d)
        self.assertEqual(st, 1, out)
        self.assertIn('symlink', out)
        self.assertIsNone(h.get(self.d + '/mounts.log'))
        # a symlinked library, in a real directory
        h.sh('rm %s/store/vendor/lib; mkdir %s/store/vendor/lib; cp %s/real-lib/* %s/store/vendor/lib/; '
             'rm %s/store/vendor/lib/libvcodecdrv.so; ln -s %s/real-lib/libvcodecdrv.so %s/store/vendor/lib/libvcodecdrv.so'
             % ((self.d,) * 7))
        st, out = self.run_lib('t5_adopt_vdec_libs')
        self.assertEqual(st, 1, out)
        self.assertIn('symlink', out)

    def test_tampered_or_resized_store_copy_is_adopted_again(self):
        st, out = self.run_lib('t5_adopt_vdec_libs')
        self.assertEqual(st, 0, out)
        h.put(self.d + '/store/vendor/vdec/libvcodecdrv.so', b'x' * 3)
        st, _ = self.run_lib('t5_store_has_vdec_libs')
        self.assertNotEqual(st, 0)
        st, out = self.run_lib('t5_adopt_vdec_libs')
        self.assertEqual(st, 0, out)
        self.assertEqual(h.get(self.d + '/store/vendor/vdec/libvcodecdrv.so'), self.files['libvcodecdrv.so'])
        # a symlink in place of a library, and in place of the directory
        h.sh('rm %s/store/vendor/vdec/libvcodecdrv.so && ln -s /etc/passwd %s/store/vendor/vdec/libvcodecdrv.so' % (self.d, self.d))
        st, _ = self.run_lib('t5_store_has_vdec_libs')
        self.assertNotEqual(st, 0)
        h.sh('rm -rf %s/store/vendor/vdec && ln -s /nonexistent %s/store/vendor/vdec' % (self.d, self.d))  # dangling
        st, out = self.run_lib('t5_adopt_vdec_libs')
        self.assertEqual(st, 0, out)
        st, _ = h.sh('test -d %s/store/vendor/vdec -a ! -L %s/store/vendor/vdec' % (self.d, self.d))
        self.assertEqual(st, 0)

    def test_every_interruption_point_recovers(self):
        for step in range(1, 14):
            h.sh('rm -rf %s/store/vendor/vdec %s/store/vendor/vdec.*; true' % (self.d, self.d))
            st, out = self.run_lib('t5_adopt_vdec_libs')
            self.assertEqual(st, 0, out)
            # a copy that no longer matches its manifest, and a stale .old: the next adoption has to swap
            h.put(self.d + '/store/vendor/vdec/libvcodecdrv.so', b'damaged\n')
            h.sh('mkdir -p %s/store/vendor/vdec.old; echo stale > %s/store/vendor/vdec.old/x' % (self.d, self.d))
            # the nth mv, cp, rm, chmod or mkdir of the adoption never happens: it dies there, as in a power cut
            cmd = ('c=0; for f in mv cp rm chmod mkdir; do eval "$f() { c=\\$((c+1)); [ \\$c -eq %d ] && exit 137; command $f \\\"\\$@\\\"; }"; done; '
                   't5_adopt_vdec_libs' % step)
            self.run_lib(cmd)
            # the next boot ends with good copies of the libraries
            st, out = self.run_lib('t5_adopt_vdec_libs')
            self.assertEqual(st, 0, 'step %d: %s' % (step, out))
            st, _ = self.run_lib('t5_store_has_vdec_libs')
            self.assertEqual(st, 0, 'step %d' % step)
            for n in self.LIBS:
                self.assertEqual(h.get('%s/store/vendor/vdec/%s' % (self.d, n)), self.files[n], 'step %d %s' % (step, n))


if __name__ == '__main__':
    unittest.main()
