#!/usr/bin/env python3
"""Offline tests for techo5-lib.sh's IPv6 address settings (t5_ipv6_private, t5_ipv6_secret, #1063),
against a stand-in for /proc/sys/net/ipv6/conf. No root, no network.

    python3 tools/test_ipv6_private.py
"""
import os
import re
import shutil
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
LIB = os.path.join(HERE, 'linux', 'techo5-lib.sh')
SECRET = re.compile(r'^[0-9a-f]{4}(:[0-9a-f]{4}){7}$')


class Ipv6Private(unittest.TestCase):
    shell = ['sh']

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.d = self.tmp.name
        self.conf = os.path.join(self.d, 'conf')
        self.secret = os.path.join(self.d, 'data', 'misc', 'techo5', 'ipv6-secret')

    def tearDown(self):
        self.tmp.cleanup()

    def kernel(self, *, secret=True, gen_mode=True):
        """A conf tree as a kernel leaves it: random identifiers, no secret."""
        for w in ('default', 'wlan0'):
            p = os.path.join(self.conf, w)
            os.makedirs(p, exist_ok=True)
            self.write(p, 'use_tempaddr', '0')
            if gen_mode:
                self.write(p, 'addr_gen_mode', '0')
            if secret:
                self.write(p, 'stable_secret', '')

    @staticmethod
    def write(d, name, v):
        with open(os.path.join(d, name), 'w') as f:
            f.write(v + '\n')

    def read(self, w, name):
        with open(os.path.join(self.conf, w, name)) as f:
            return f.read().strip()

    def run_lib(self):
        env = dict(os.environ, LIB=LIB, T5_RUN=os.path.join(self.d, 'run'),
                   T5_IPV6_CONF=self.conf, T5_IPV6_SECRET=self.secret)
        r = subprocess.run(self.shell + ['-c', 'log() { echo "log: $*"; }; . "$LIB"; t5_ipv6_private wlan0'],
                           env=env, capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        return r.stdout + r.stderr

    def test_secret_made_once_and_kept(self):
        self.kernel()
        out = self.run_lib()
        self.assertIn('a stable secret made', out)
        self.assertIn('stable private addresses', out)
        with open(self.secret) as f:
            first = f.read().strip()
        self.assertRegex(first, SECRET)
        self.assertEqual(os.stat(self.secret).st_mode & 0o777, 0o600)
        self.assertEqual(os.stat(os.path.dirname(self.secret)).st_mode & 0o777, 0o700)
        self.assertFalse(os.path.exists(self.secret + '.new'))
        for w in ('default', 'wlan0'):
            self.assertEqual(self.read(w, 'stable_secret'), first)
            self.assertEqual(self.read(w, 'addr_gen_mode'), '2')
            self.assertEqual(self.read(w, 'use_tempaddr'), '2')

        # The next boot: same secret, nothing written to the file.
        self.kernel()
        before = os.stat(self.secret).st_mtime_ns
        out = self.run_lib()
        self.assertNotIn('a stable secret made', out)
        self.assertEqual(os.stat(self.secret).st_mtime_ns, before)
        self.assertEqual(self.read('wlan0', 'stable_secret'), first)

    def test_bad_secret_file_replaced(self):
        self.kernel()
        os.makedirs(os.path.dirname(self.secret))
        with open(self.secret, 'w') as f:
            f.write('not an address\n')
        out = self.run_lib()
        self.assertIn('a stable secret made', out)
        with open(self.secret) as f:
            self.assertRegex(f.read().strip(), SECRET)

    def test_two_devices_differ(self):
        self.kernel()
        self.run_lib()
        with open(self.secret) as f:
            a = f.read()
        os.remove(self.secret)
        self.run_lib()
        with open(self.secret) as f:
            self.assertNotEqual(a, f.read())

    def test_no_place_for_secret_keeps_random(self):
        self.kernel()
        # The secret's folder cannot be made: a file stands where its parent would be.
        with open(os.path.join(self.d, 'data'), 'w') as f:
            f.write('')
        out = self.run_lib()
        self.assertIn('random identifier', out)
        self.assertEqual(self.read('wlan0', 'addr_gen_mode'), '3')
        self.assertEqual(self.read('wlan0', 'stable_secret'), '')

    def test_kernel_without_secret_writes_nothing(self):
        self.kernel(secret=False)
        out = self.run_lib()
        self.assertIn('random identifier', out)
        self.assertFalse(os.path.exists(self.secret))
        self.assertEqual(self.read('wlan0', 'addr_gen_mode'), '3')

    def test_kernel_with_secret_but_no_gen_mode(self):
        # Linux 4.0..4.4 (the Dot 3's 4.4): the secret alone switches the interface to stable privacy.
        self.kernel(gen_mode=False)
        out = self.run_lib()
        self.assertIn('stable private addresses', out)
        self.assertRegex(self.read('wlan0', 'stable_secret'), SECRET)

    def test_old_kernel(self):
        self.kernel(secret=False, gen_mode=False)
        out = self.run_lib()
        self.assertIn('no addr_gen_mode', out)
        self.assertEqual(self.read('wlan0', 'use_tempaddr'), '2')


@unittest.skipUnless(shutil.which('busybox'), 'needs busybox on the host')
class Ipv6PrivateBusybox(Ipv6Private):
    """The same, in the ash the devices run."""
    shell = ['busybox', 'sh']


if __name__ == '__main__':
    unittest.main()
