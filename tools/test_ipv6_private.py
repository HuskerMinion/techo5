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


# /proc/net as a Show on a network with IPv6 sees it (documentation prefixes): a stable unique local and
# global address, a temporary one, the link-local one, and a default route from the router's advertisement.
IF_INET6 = """fd00000000000000a1b2c3d4e5f60718 03 40 00 00     wlan0
20010db8000000010000000000000101 03 40 00 01     wlan0
fe80000000000000a1b2c3d4e5f60718 03 40 20 80     wlan0
00000000000000000000000000000001 01 80 10 80       lo
"""
ROUTE6 = ("00000000000000000000000000000000 00 00000000000000000000000000000000 00 "
          "fe800000000000000000000000000001 00000400 00000001 00000000 00450003    wlan0\n"
          "fd000000000000000000000000000000 40 00000000000000000000000000000000 00 "
          "00000000000000000000000000000000 00000100 00000001 00000000 00000001    wlan0\n")


class Ipv6Only(unittest.TestCase):
    """The network keeper's and the boot lease wait's test for a network with no IPv4 at all (#1063):
    t5_ipv6_up, t5_ipv6_only and t5_lease_wait, against a stand-in /proc/net, with ip and sleep as
    shell functions (busybox sh runs its own applets before anything on PATH)."""
    shell = ['sh']

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.net = os.path.join(self.tmp.name, 'net')
        os.makedirs(self.net)

    def tearDown(self):
        self.tmp.cleanup()

    def proc(self, addrs=IF_INET6, route=ROUTE6):
        for name, body in (('if_inet6', addrs), ('ipv6_route', route)):
            path = os.path.join(self.net, name)
            if body is None:
                if os.path.exists(path):
                    os.remove(path)
                continue
            with open(path, 'w') as f:
                f.write(body)

    def run_sh(self, body, ip4='', lease_after=-1):
        """ip -4 prints ip4 (from lease_after sleeps on, when that is not -1); sleep counts itself."""
        script = r'''
            log() { echo "log: $*"; }
            . "$LIB"
            SLEPT=0
            sleep() { SLEPT=$((SLEPT+1)); }
            ip() {
                if [ -n "$IP4" ] && { [ "$LEASE_AFTER" -lt 0 ] || [ $SLEPT -ge "$LEASE_AFTER" ]; }; then
                    echo "3: wlan0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500"
                    echo "    inet $IP4/24 brd 198.51.100.255 scope global wlan0"
                fi
            }
        ''' + body
        env = dict(os.environ, LIB=LIB, T5_PROC_NET=self.net, IP4=ip4, LEASE_AFTER=str(lease_after),
                   T5_RUN=os.path.join(self.tmp.name, 'run'))
        r = subprocess.run(self.shell + ['-c', script], env=env, capture_output=True, text=True)
        return r.returncode, r.stdout + r.stderr

    def up(self):
        return self.run_sh('t5_ipv6_up wlan0')[0] == 0

    def test_ipv6_up(self):
        self.proc()
        self.assertTrue(self.up())

    def test_not_up_without_a_default_route(self):
        self.proc(route=ROUTE6.split('\n')[1] + '\n')
        self.assertFalse(self.up())
        self.proc(route=None)
        self.assertFalse(self.up())

    def test_only_link_local_temporary_deprecated_or_tentative_is_not_up(self):
        for flags in ('01', '20', '40', '08', '21', '61'):
            self.proc(addrs='20010db8000000010000000000000101 03 40 00 %s     wlan0\n' % flags +
                      'fe80000000000000a1b2c3d4e5f60718 03 40 20 80     wlan0\n')
            self.assertFalse(self.up(), flags)
        self.proc(addrs='20010db8000000010000000000000101 03 40 00 80     wlan0\n')
        self.assertTrue(self.up(), 'a permanent (fixed) global address counts')

    def test_another_interfaces_address_or_route_does_not_count(self):
        self.proc(addrs=IF_INET6.replace('wlan0', 'usb0'))
        self.assertFalse(self.up())
        self.proc(route=ROUTE6.replace('wlan0', 'usb0'))
        self.assertFalse(self.up())
        self.proc(addrs=None)
        self.assertFalse(self.up())

    def test_keeper_decision_ipv6_only(self):
        self.proc()
        rc, out = self.run_sh('t5_ipv6_only wlan0 && echo V6ONLY || echo NOT')
        self.assertIn('V6ONLY', out)

    def test_keeper_decision_never_with_ipv4(self):
        # Anything with an IPv4 address keeps today's path, IPv6 or not.
        self.proc()
        rc, out = self.run_sh('t5_ipv6_only wlan0 && echo V6ONLY || echo NOT', ip4='198.51.100.7')
        self.assertIn('NOT', out)
        self.proc(addrs=None, route=None)
        rc, out = self.run_sh('t5_ipv6_only wlan0 && echo V6ONLY || echo NOT')
        self.assertIn('NOT', out)

    def wait(self, **kw):
        rc, out = self.run_sh('T5_V6_GRACE=5 t5_lease_wait 10; echo "rc=$? ip=$IP slept=$SLEPT"', **kw)
        m = re.search(r'rc=(\d) ip=(\S*) slept=(\d+)', out)
        self.assertIsNotNone(m, out)
        return int(m.group(1)), m.group(2), int(m.group(3))

    def test_lease_wait_stops_early_on_ipv6_only(self):
        self.proc()
        self.assertEqual(self.wait(), (2, '', 5))

    def test_lease_wait_without_ipv6_waits_it_all(self):
        self.proc(addrs=None, route=None)
        self.assertEqual(self.wait(), (1, '', 10))

    def test_lease_wait_takes_a_lease_as_before(self):
        self.proc(addrs=None, route=None)
        self.assertEqual(self.wait(ip4='198.51.100.7', lease_after=3), (0, '198.51.100.7', 3))
        # On a network with both, a lease in the grace time is taken, not cut short by IPv6.
        self.proc()
        self.assertEqual(self.wait(ip4='198.51.100.7', lease_after=4), (0, '198.51.100.7', 4))
        self.assertEqual(self.wait(ip4='198.51.100.7'), (0, '198.51.100.7', 0))

    def test_keeper_branch_is_only_for_no_ipv4(self):
        # boot.sh: the IPv6-only branch comes after the IPv4 one, needs the link joined this minute, and
        # sits before anything that counts a round toward the reboot or tears the Wi-Fi down.
        with open(os.path.join(HERE, 'linux', 'rootfs', 'etc', 'techo5', 'boot.sh'), encoding='utf-8') as f:
            boot = f.read()
        v4 = boot.index('if [ -n "$(t5_ip)" ] && [ $lost -lt 3 ]; then')
        v6 = boot.index('if [ $lost -eq 0 ] && t5_ipv6_only wlan0; then')
        down = boot.index('down=$((down+1))')
        kill = boot.index('killall udhcpc wpa_supplicant 2>/dev/null', v6)
        self.assertLess(v4, v6)
        self.assertLess(v6, down)
        self.assertLess(v6, kill)
        r = subprocess.run(['sh', '-n', os.path.join(HERE, 'linux', 'rootfs', 'etc', 'techo5', 'boot.sh')],
                           capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)


@unittest.skipUnless(shutil.which('busybox'), 'needs busybox on the host')
class Ipv6OnlyBusybox(Ipv6Only):
    shell = ['busybox', 'sh']


if __name__ == '__main__':
    unittest.main()
