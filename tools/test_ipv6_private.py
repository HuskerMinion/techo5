#!/usr/bin/env python3
"""Offline tests for techo5-lib.sh's IPv6 address settings (t5_ipv6_private, t5_ipv6_secret, #1063),
against a stand-in for /proc/sys/net/ipv6/conf, and for the name the DHCP client sends (t5_dhcp_name,
#1010). No root, no network.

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

    def wait(self, early=True, **kw):
        e = 'T5_V6_EARLY=1 ' if early else ''
        rc, out = self.run_sh(e + 'T5_V6_GRACE=5 t5_lease_wait 10; echo "rc=$? ip=$IP slept=$SLEPT"', **kw)
        m = re.search(r'rc=(\d) ip=(\S*) slept=(\d+)', out)
        self.assertIsNotNone(m, out)
        return int(m.group(1)), m.group(2), int(m.group(3))

    def test_lease_wait_stops_early_on_ipv6_only(self):
        self.proc()
        self.assertEqual(self.wait(), (2, '', 5))

    def test_lease_wait_stops_early_only_when_asked(self):
        # The rescue and the keeper's restarts (no T5_V6_EARLY) wait for IPv4 as long as before.
        self.proc()
        self.assertEqual(self.wait(early=False), (1, '', 10))

    def test_boot_asks_for_the_early_stop_and_waits_beside_the_client(self):
        with open(os.path.join(HERE, 'linux', 'rootfs', 'etc', 'techo5', 'boot.sh'), encoding='utf-8') as f:
            boot = f.read()
        self.assertIn('WIFI_WAIT=20 WIFI_LEASE_WAIT=10 T5_V6_EARLY=1\nt5_wifi_up', boot)
        self.assertIn('unset WIFI_WAIT WIFI_LEASE_WAIT T5_V6_EARLY', boot)
        with open(LIB, encoding='utf-8') as f:
            lib = f.read()
        # The client beside the wait, and the wait longer by the client's own 10 tries of 3 s.
        self.assertIn('T5_DHCP_BG=1 "${T5_NET:-/usr/local/sbin/techo5-net}" up', lib)
        self.assertIn('t5_lease_wait $(( ${WIFI_LEASE_WAIT:-30} + ${T5_DHCP_TRIES_S:-30} ))', lib)

    def clock(self, body, year=2026, ntpd_running=False):
        """t5_clock_start/t5_clock_keep with ntpd, timeout, pidof, killall, hwclock and date as functions."""
        script = r'''
            NTPD_RUNNING=$RUNNING
            ntpd() { echo "ntpd $*" >> "$NTPD_CALLS"; [ "$1" = -S ] && NTPD_RUNNING=1; return 0; }
            timeout() { shift 3; "$@"; }
            pidof() { [ "$1" = ntpd ] && [ "$NTPD_RUNNING" = 1 ]; }
            killall() { echo "killall $*" >> "$NTPD_CALLS"; NTPD_RUNNING=0; }
            hwclock() { :; }
            date() { if [ "$1" = +%Y ]; then echo "$YEAR"; else command date "$@"; fi; }
        ''' + body
        calls = os.path.join(self.tmp.name, 'ntpd-calls')
        if os.path.exists(calls):
            os.remove(calls)
        env = dict(os.environ, YEAR=str(year), RUNNING='1' if ntpd_running else '0', NTPD_CALLS=calls)
        self._clock_run(script, env)
        if not os.path.exists(calls):
            return ''
        with open(calls) as f:
            return f.read()

    def _clock_run(self, script, extra):
        full = r'''
            log() { echo "log: $*"; }
            . "$LIB"
            sleep() { :; }
        ''' + script
        env = dict(os.environ, LIB=LIB, T5_PROC_NET=self.net, T5_RUN=os.path.join(self.tmp.name, 'run'), **extra)
        r = subprocess.run(self.shell + ['-c', full], env=env, capture_output=True, text=True)
        return r.returncode, r.stdout + r.stderr

    def test_clock_on_ipv6_only(self):
        # The boot's start: on IPv6 alone (no IPv4) one bounded try and the daemon, as on IPv4.
        self.proc()
        out = self.clock('ip() { :; }; if [ -n "$IP" ] || t5_ipv6_only wlan0; then t5_clock_start; fi')
        self.assertIn('ntpd -n -q', out)
        self.assertIn('time.cloudflare.com', out)
        self.assertIn('ntpd -S /etc/techo5/ntp-event.sh', out)
        # The keeper's minute: started when not running, left alone when it is, started again while
        # the clock was never set.
        out = self.clock('t5_clock_keep')
        self.assertIn('ntpd -S', out)
        out = self.clock('t5_clock_keep', ntpd_running=True)
        self.assertNotIn('ntpd', out)
        out = self.clock('t5_clock_keep', year=2010, ntpd_running=True)
        self.assertIn('killall ntpd', out)
        self.assertIn('ntpd -S', out)

    def test_keeper_sets_the_clock_on_both_branches(self):
        with open(os.path.join(HERE, 'linux', 'rootfs', 'etc', 'techo5', 'boot.sh'), encoding='utf-8') as f:
            boot = f.read()
        self.assertIn('if [ -n "$IP" ] || t5_ipv6_only wlan0; then\n\tt5_clock_start\nfi', boot)
        v4 = boot.index('if [ -n "$(t5_ip)" ] && [ $lost -lt 3 ]; then')
        v6 = boot.index('if [ $lost -eq 0 ] && t5_ipv6_only wlan0; then')
        end = boot.index('v6only=\n', v6)
        self.assertIn('t5_clock_keep', boot[v4:v6])
        self.assertIn('t5_clock_keep', boot[v6:end])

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


class DhcpBesideTheWait(unittest.TestCase):
    """techo5-net up from the boot (T5_DHCP_BG=1) starts the lease client beside the boot's wait rather
    than holding it until the client's tries are done (#1063); every other caller still waits for the
    client as before. A fake client that holds 3 s, and pidof that sees it. Under the host's sh only:
    busybox sh would run its own udhcpc applet before the fake on PATH."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        d = self.tmp.name
        self.bin = os.path.join(d, 'bin')
        os.makedirs(self.bin)
        self.calls = os.path.join(d, 'calls')
        self.running = os.path.join(d, 'running')
        for name, body in (
                ('udhcpc', 'touch "$RUNNING"; echo "udhcpc $*" >> "$CALLS"; sleep 3; rm -f "$RUNNING"'),
                ('pidof', '[ "$1" = udhcpc ] && [ -e "$RUNNING" ]')):
            p = os.path.join(self.bin, name)
            with open(p, 'w') as f:
                f.write('#!/bin/sh\n' + body + '\n')
            os.chmod(p, 0o755)
        self.root = os.path.join(d, 'root')
        os.makedirs(os.path.join(self.root, 'run', 'techo5'))

    def tearDown(self):
        # The held client ends by itself in 3 s; wait it out so the folder can go.
        import time
        deadline = time.time() + 5
        while os.path.exists(self.running) and time.time() < deadline:
            time.sleep(0.1)
        self.tmp.cleanup()

    def up(self, bg):
        import time
        env = dict(os.environ, PATH=self.bin + ':' + os.environ['PATH'], TECHO5_NET_ROOT=self.root,
                   TECHO5_NETWORK_CONF=os.path.join(self.tmp.name, 'network.conf'), CALLS=self.calls,
                   RUNNING=self.running, UDHCPC_SCRIPT='/bin/true')
        if bg:
            env['T5_DHCP_BG'] = '1'
        net = os.path.join(HERE, 'linux', 'rootfs', 'usr', 'local', 'sbin', 'techo5-net')
        t = time.time()
        r = subprocess.run(['sh', net, 'up'], env=env, capture_output=True, text=True, timeout=20)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        return time.time() - t

    def test_boot_does_not_wait_for_the_client(self):
        took = self.up(bg=True)
        self.assertLess(took, 2, 'techo5-net up (or its output) was held by the client')
        self.assertTrue(os.path.exists(self.running), 'the client is not running beside the wait')
        with open(os.path.join(self.root, 'run', 'techo5', 'network-applied')) as f:
            self.assertEqual(f.read().strip(), 'dhcp')
        # A second run right after starts no second client.
        self.up(bg=True)
        with open(self.calls) as f:
            self.assertEqual(len(f.read().splitlines()), 1)

    def test_other_callers_wait_for_the_client_as_before(self):
        took = self.up(bg=False)
        self.assertGreaterEqual(took, 3)
        with open(self.calls) as f:
            self.assertIn('-b -R -t 10', f.read())

    def test_the_client_sends_the_name(self):
        name = os.path.join(self.tmp.name, 'name')
        with open(name, 'w') as f:
            f.write("Anna's room\n")
        os.environ['T5_NAME_FILE'] = name
        try:
            self.up(bg=False)
        finally:
            del os.environ['T5_NAME_FILE']
        with open(self.calls) as f:
            self.assertIn('-x hostname:anna-s-room -F anna-s-room', f.read())


# The names lib/wifi's dhcp_name_test.go gives the daemon's own dhcpLabel, with what both must send.
DHCP_NAMES = [
    ('Kitchen\n', 'kitchen'),
    ("Anna's room\n", 'anna-s-room'),
    ('Küche\n', 'k-che'),
    ('厨房\n', 'techo5'),
    ('living_room\n', 'living-room'),
    ('--Bad--Name--\n', 'bad-name'),
    ('', 'techo5'),
    ('Living Room 2\n', 'living-room-2'),
    ('x; reboot\n', 'x-reboot'),
    ('$(reboot)\n', 'reboot'),
    ('`id` -F evil\n', 'id-f-evil'),
    ('Hall\r\n', 'hall'),
    ('Kitchen\nsecond line\n', 'kitchen'),
    # Cut to 63 before the end's "-" goes: 62 letters, "-" and b, cut to the 62 letters and the "-".
    ('a' * 62 + ' b\n', 'a' * 62),
    ('a' * 70 + '\n', 'a' * 63),
]


class DhcpName(unittest.TestCase):
    """t5_dhcp_name and t5_dhcp_args (#1010): the device's name as the DNS label its DHCP client sends,
    from techo5-lib.sh and from techo5-net's own copy (taken out of the script, which runs when
    sourced), in a UTF-8 locale so LC_ALL=C is what makes it byte by byte."""
    shell = ['sh']
    NET = os.path.join(HERE, 'linux', 'rootfs', 'usr', 'local', 'sbin', 'techo5-net')

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.name = os.path.join(self.tmp.name, 'name')

    def tearDown(self):
        self.tmp.cleanup()

    @staticmethod
    def functions(path):
        with open(path, encoding='utf-8') as f:
            text = f.read()
        m = re.search(r'^t5_dhcp_name\(\) \{\n.*?^\}\n\n(?:#[^\n]*\n)*t5_dhcp_args\(\) \{\n.*?^\}\n', text,
                      re.M | re.S)
        assert m, path + ' has no t5_dhcp_name and t5_dhcp_args'
        return m.group(0)

    def run_sh(self, script, call):
        env = dict(os.environ, T5_NAME_FILE=self.name, LANG='C.UTF-8', LC_ALL='C.UTF-8')
        r = subprocess.run(self.shell + ['-c', script + '\n' + call], env=env, capture_output=True,
                           cwd=self.tmp.name)
        self.assertEqual(r.returncode, 0, r.stderr)
        return r.stdout.decode()

    def check(self, script):
        for body, want in DHCP_NAMES:
            with open(self.name, 'wb') as f:
                f.write(body.encode('utf-8'))
            self.assertEqual(self.run_sh(script, 't5_dhcp_name'), want + '\n', repr(body))
        # Windows-1252, as an installer run on Windows wrote it.
        with open(self.name, 'wb') as f:
            f.write('Küche\n'.encode('cp1252'))
        self.assertEqual(self.run_sh(script, 't5_dhcp_name'), 'k-che\n')
        with open(self.name, 'w') as f:
            f.write('$(touch pwned) x\n')
        self.assertEqual(self.run_sh(script, 'set -- $(t5_dhcp_args); echo $#; echo "$@"'),
                         '6\n-x hostname:touch-pwned-x -F touch-pwned-x -O ntpsrv\n')
        os.remove(self.name)
        self.assertEqual(self.run_sh(script, 't5_dhcp_name'), 'techo5\n')
        self.assertFalse(os.path.exists(os.path.join(self.tmp.name, 'pwned')))

    def test_lib(self):
        self.assertEqual(len(DHCP_NAMES), 15)
        self.check('. "%s"' % LIB)

    def test_net(self):
        self.check(self.functions(self.NET))

    def test_both_copies_are_the_same(self):
        self.assertEqual(self.functions(LIB), self.functions(self.NET))


class NtpOffered(unittest.TestCase):
    """The time servers a network offers (DHCP option 42): the lease script and t5_ntp_peers keep only
    addresses a server can have, and count the four after that check."""
    shell = ['sh']
    UDHCPC = os.path.join(HERE, 'linux', 'rootfs', 'etc', 'techo5', 'udhcpc.sh')
    BAD = '0.0.0.0 224.0.0.1 255.255.255.255 127.0.0.1 256.1.1.1 01.2.3.4 1.2.3 0.1.2.3'
    GOOD = ['192.0.2.1', '192.0.2.2', '192.0.2.3', '192.0.2.4']

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.run_dir = os.path.join(self.tmp.name, 'run')
        os.makedirs(self.run_dir)

    def tearDown(self):
        self.tmp.cleanup()

    def sh(self, script, **env):
        e = dict(os.environ, T5_RUN=self.run_dir, **env)
        r = subprocess.run(self.shell + ['-c', script], env=e, capture_output=True, text=True,
                           cwd=self.tmp.name, timeout=30)
        self.assertEqual(r.returncode, 0, r.stderr)
        return r.stdout

    def test_ip_rule(self):
        for ip, ok in [('192.0.2.1', True), ('10.0.0.1', True), ('223.255.255.254', True), ('1.0.0.0', True),
                       ('0.0.0.0', False), ('0.1.2.3', False), ('224.0.0.1', False),
                       ('255.255.255.255', False), ('127.0.0.1', False), ('256.1.1.1', False),
                       ('01.2.3.4', False), ('1.2.3', False), ('1.2.3.4.5', False), ('1.2..4', False),
                       ('1.2.3.', False), ('', False), ('ntp.example', False), ('1.2.3.4a', False)]:
            out = self.sh('. "%s"; t5_ntp_ip "%s" && echo ok || echo no' % (LIB, ip))
            self.assertEqual(out.strip(), 'ok' if ok else 'no', ip)

    def test_lease_script_drops_them_before_the_cap(self):
        with open(self.UDHCPC, encoding='utf-8') as f:
            src = f.read().replace('RESOLV=/run/resolv.conf', 'RESOLV=' + self.run_dir + '/resolv.conf').replace('/run/techo5', self.run_dir).replace('/data/misc/techo5/ntp-server', '/nonexistent')
        script = os.path.join(self.tmp.name, 'udhcpc.sh')
        with open(script, 'w') as f:
            f.write(src)
        bindir = os.path.join(self.tmp.name, 'bin')
        os.makedirs(bindir)
        for n in ('ifconfig', 'route', 'killall'):
            with open(os.path.join(bindir, n), 'w') as f:
                f.write('#!/bin/sh\nexit 0\n')
            os.chmod(os.path.join(bindir, n), 0o755)
        self.sh('%s %s bound' % (' '.join(self.shell), script), interface='lo', ip='198.51.100.5',
                subnet='255.255.255.0', ntpsrv=self.BAD + ' ' + ' '.join(self.GOOD) + ' 192.0.2.5',
                PATH=bindir + ':' + os.environ['PATH'])
        with open(os.path.join(self.run_dir, 'ntp-dhcp')) as f:
            self.assertEqual(f.read().split(), self.GOOD)

    def test_reader_drops_them_before_the_cap(self):
        with open(os.path.join(self.run_dir, 'ntp-dhcp'), 'w') as f:
            f.write('\n'.join(self.BAD.split() + ['-q', '$(x)'] + self.GOOD + ['192.0.2.5']) + '\n')
        out = self.sh('. "%s"; NTP_SERVER=; t5_ntp_peers' % LIB).split()
        self.assertEqual(out[:8], sum([['-p', a] for a in self.GOOD], []))
        self.assertEqual(out[8:10], ['-p', 'time.cloudflare.com'])
        self.assertNotIn('192.0.2.5', out)


@unittest.skipUnless(shutil.which('busybox'), 'needs busybox on the host')
class NtpOfferedBusybox(NtpOffered):
    shell = ['busybox', 'sh']


@unittest.skipUnless(shutil.which('busybox'), 'needs busybox on the host')
class DhcpNameBusybox(DhcpName):
    shell = ['busybox', 'sh']


@unittest.skipUnless(shutil.which('busybox'), 'needs busybox on the host')
class Ipv6OnlyBusybox(Ipv6Only):
    shell = ['busybox', 'sh']


if __name__ == '__main__':
    unittest.main()
