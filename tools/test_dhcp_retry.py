"""techo5-dhcp-retry (#1193): busybox's own udhcpc against routers that answer only one kind of request.

Each case runs in a network namespace of its own: a pair of virtual cards with a small DHCP server on the
far one. The client starts as TECHO5 starts it, with shorter waits. Needs busybox and user namespaces."""
import os, re, shutil, subprocess, tempfile, unittest
from concurrent.futures import ThreadPoolExecutor

HERE = os.path.dirname(os.path.abspath(__file__))
ROOTFS = os.path.join(HERE, 'linux', 'rootfs')
RETRY = os.path.join(ROOTFS, 'usr', 'local', 'sbin', 'techo5-dhcp-retry')
HOOK = '[ -r /usr/local/sbin/techo5-dhcp-retry ] && sh /usr/local/sbin/techo5-dhcp-retry $PPID'

SERVER = r'''
import os, socket, struct, sys
answers, log = sys.argv[1], open(sys.argv[2], 'a', buffering=1)
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
s.setsockopt(socket.SOL_SOCKET, socket.SO_BINDTODEVICE, b'far0')
s.bind(('', 67))
me = socket.inet_aton('198.51.100.1')
print('ready', flush=True)
while True:
    p, _ = s.recvfrom(2048)
    bcast = struct.unpack('!H', p[10:12])[0] >> 15
    o, i, kind, host = p[240:], 0, 0, b''
    while i < len(o) and o[i] != 255:
        if o[i] == 0: i += 1; continue
        if o[i] == 53: kind = o[i + 2]
        if o[i] == 12: host = o[i + 2:i + 2 + o[i + 1]]
        i += 2 + o[i + 1]
    log.write('%s %d %s\n' % ({1: 'discover', 3: 'request', 7: 'release'}.get(kind, kind), bcast, host.decode()))
    if answers == 'lost' and not bcast:
        os.system('ip link set far0 down')  # here, so that no answer can come before it
        continue
    if kind not in (1, 3) or answers in ('none', 'lost') or answers == 'plain' and bcast or answers == 'broadcast' and not bcast:
        continue
    r = struct.pack('!BBBB4sHH4s4s4s4s16s192s', 2, 1, 6, 0, p[4:8], 0, 0x8000 * bcast, bytes(4),
                    socket.inet_aton('198.51.100.7'), me, bytes(4), p[28:44], bytes(192))
    r += b'\x63\x82\x53\x63\x35\x01' + bytes([2 if kind == 1 else 5]) + b'\x36\x04' + me
    r += b'\x33\x04\x00\x00\x0e\x10\x01\x04\xff\xff\xff\x00\xff'
    s.sendto(r, ('255.255.255.255', 68))
'''

CASE = r'''
set -e
mount -t tmpfs none /run
mount -t sysfs none /sys
ip link set lo up
ip link add wlan0 type veth peer name far0
ip addr add 198.51.100.1/24 dev far0; ip link set wlan0 up
[ "$CARRIER" = 0 ] || ip link set far0 up
python3 "$T/server.py" "$ANSWERS" "$T/server.log" > "$T/ready" & srv=$!
for i in $(seq 50); do [ -s "$T/ready" ] && break; sleep 0.1; done
export PATH="$T/bin:$PATH" T5_DHCP_UNICAST="$T/keep/dhcp-unicast" T5_KMSG="$T/kmsg"
mkdir /run/techo5; b=-B; [ -e "$T5_DHCP_UNICAST" ] && b=
udhcpc -i wlan0 $b -b -R -t 2 -T 1 -A 4 -p /run/udhcpc.pid -s "$T/hook.sh" -x hostname:kitchen -F kitchen -O ntpsrv > "$T/client.log" 2>&1 || true
eval "$MIDWAY"
for i in $(seq "$WAIT"); do ifconfig wlan0 | grep -q 'inet addr' && break; sleep 1; done
sleep 1
ifconfig wlan0 | sed -n 's/.*inet addr:\([0-9.]*\).*/\1/p' > "$T/address"
pidof udhcpc | wc -w > "$T/clients"
[ -s /run/udhcpc.pid ] && tr '\0' ' ' < "/proc/$(cat /run/udhcpc.pid)/cmdline" > "$T/cmdline" 2>/dev/null || true
killall udhcpc 2>/dev/null || true
kill $srv
'''


def text(*path):
    with open(os.path.join(*path), encoding='utf-8') as f:
        return f.read()


def namespaces():
    try:
        return shutil.which('busybox') and subprocess.run(
            ['unshare', '-Urnmp', '--fork', '--mount-proc', 'sh', '-c', 'mount -t tmpfs none /run && mount -t sysfs none /sys && ip link add near0 type veth peer name far0'],
            capture_output=True).returncode == 0
    except OSError:
        return False


def run(answers, kept=False, wait=14, midway='', carrier=1):
    with tempfile.TemporaryDirectory() as t:
        p = lambda *a: os.path.join(t, *a)
        os.mkdir(p('bin')); os.mkdir(p('keep'))
        for n in 'udhcpc ifconfig pidof killall sh tr cat sleep grep sed true ip'.split():
            os.symlink(shutil.which('busybox'), p('bin', n))
        def put(body, *n):
            with open(p(*n), 'w', encoding='utf-8') as f:
                f.write(body)
        put(SERVER, 'server.py')
        if kept:
            put('', 'keep', 'dhcp-unicast')
        # The rootfs's own hook, with the helper from this tree.
        hook = text(ROOTFS, 'etc', 'techo5', 'udhcpc.sh').replace('/usr/local/sbin/techo5-dhcp-retry', RETRY)
        put(hook, 'hook.sh'); os.chmod(p('hook.sh'), 0o755)
        env = dict(os.environ, T=t, ANSWERS=answers, WAIT=str(wait), MIDWAY=midway, CARRIER=str(carrier))
        r = subprocess.run(['unshare', '-Urnmp', '--fork', '--mount-proc', 'bash', '-c', CASE], env=env, capture_output=True, text=True, timeout=90)
        flags = text(p('restart')).strip() if os.path.exists(p('restart')) else ''
        read = lambda n: text(p(n)).strip() if os.path.exists(p(n)) else ''
        return dict(restart=flags, address=read('address'), clients=read('clients'), cmdline=read('cmdline'), kmsg=read('kmsg'), asked=read('server.log').splitlines(),
                    kept=os.path.exists(p('keep', 'dhcp-unicast')), err=r.stderr, rc=r.returncode)


GONE = 'p=$(cat /run/udhcpc.pid); for i in $(seq 900); do [ -d /proc/$p ] || break; sleep 0.01; done'

CASES = {
    'both': dict(answers='both'),
    'broadcast': dict(answers='broadcast'),
    'plain': dict(answers='plain'),
    'plain, kept': dict(answers='plain', kept=True),
    'broadcast, plain kept': dict(answers='broadcast', kept=True),
    'none': dict(answers='none', wait=16),
    'fixed address meanwhile': dict(answers='plain', wait=9, midway='killall udhcpc; sleep 1'),
    'not joined': dict(answers='plain', wait=9, carrier=0),
    # As techo5-net does it, the moment the old client is gone: under its lock.
    'fixed address at the change': dict(answers='plain', wait=1, midway=GONE + """
        exec 7> /run/techo5/network.lock; flock 7
        killall udhcpc 2>/dev/null || true; for i in $(seq 30); do pidof udhcpc > /dev/null || break; sleep 0.1; done
        ifconfig wlan0 198.51.100.50 netmask 255.255.255.0; echo static > /run/techo5/network-applied; exec 7>&-; sleep 4"""),
    # As the daemon does it (RestartDHCP), without the lock: the way is kept already.
    'restarted at the change': dict(answers='plain', midway=GONE + """
        b=-B; [ -e "$T5_DHCP_UNICAST" ] && b=; echo "restart$b" > "$T/restart"
        pidof udhcpc > /dev/null || udhcpc -i wlan0 $b -b -R -t 2 -T 1 -A 4 -p /run/udhcpc.pid -s "$T/hook.sh" -x hostname:kitchen -F kitchen -O ntpsrv > /dev/null 2>&1"""),
    'link lost at the question': dict(answers='lost', wait=5, midway="""
        for i in $(seq 200); do grep -q '^discover 0' "$T/server.log" && break; sleep 0.05; done"""),
}


@unittest.skipUnless(namespaces(), 'needs busybox and user namespaces')
class Retry(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        with ThreadPoolExecutor(len(CASES)) as ex:
            cls.r = dict(zip(CASES, ex.map(lambda k: run(**CASES[k]), CASES)))

    def one(self, name, address, kept, bcast):
        r = self.r[name]
        self.assertEqual(r['rc'], 0, r)
        self.assertEqual((r['address'], r['kept'], r['clients']), (address, kept, '1'), r)
        self.assertEqual(' -B ' in r['cmdline'], bcast, r)
        for w in ('-i wlan0', '-b', '-R', '-p /run/udhcpc.pid', '-x hostname:kitchen', '-F kitchen', '-O ntpsrv', 'hook.sh'):
            self.assertIn(w, r['cmdline'])
        return r

    def test_a_router_that_answers_everything_is_asked_as_before(self):
        r = self.one('both', '198.51.100.7', False, True)
        self.assertEqual([l.split()[:2] for l in r['asked']][:2], [['discover', '1'], ['request', '1']])
        self.assertFalse([l for l in r['asked'] if l.split()[1] == '0' and not l.startswith('release')], r)

    def test_a_router_that_answers_only_broadcast_requests(self):
        self.one('broadcast', '198.51.100.7', False, True)

    def test_a_router_that_answers_only_plain_requests(self):
        r = self.one('plain', '198.51.100.7', True, False)
        self.assertIn('without it', r['kmsg'])
        self.assertTrue(all(l.endswith(' kitchen') for l in r['asked'] if not l.startswith('release')), r)

    def test_the_next_start_asks_the_kept_way_at_once(self):
        r = self.one('plain, kept', '198.51.100.7', True, False)
        self.assertEqual(r['asked'][0].split()[:2], ['discover', '0'])
        self.assertEqual(r['kmsg'], '')

    def test_another_router_takes_the_kept_way_back(self):
        r = self.one('broadcast, plain kept', '198.51.100.7', False, True)
        self.assertIn('to a broadcast request', r['kmsg'])

    def test_no_dhcp_at_all_changes_nothing(self):
        r = self.r['none']
        # Two while the question is out: these waits are shorter than a device's.
        self.assertIn(r['clients'], ('1', '2'), r)
        self.assertEqual((r['rc'], r['address'], r['kept']), (0, '', False), r)
        self.assertIn(' -B ', r['cmdline'])
        self.assertEqual({l.split()[1] for l in r['asked']}, {'0', '1'}, r)
        self.assertEqual(r['kmsg'], '')

    def test_a_client_ended_meanwhile_stays_ended(self):
        r = self.r['fixed address meanwhile']
        self.assertEqual((r['rc'], r['address'], r['clients'], r['kept']), (0, '', '0', False), r)

    def test_nothing_is_asked_when_not_joined(self):
        r = self.r['not joined']
        self.assertEqual((r['asked'], r['kept']), ([], False), r)


    def test_an_address_set_by_hand_at_the_change_stays(self):
        r = self.r['fixed address at the change']
        self.assertEqual((r['rc'], r['address'], r['clients'], r['kept']), (0, '198.51.100.50', '0', True), r)

    def test_a_restart_at_the_change_asks_the_new_way(self):
        r = self.one('restarted at the change', '198.51.100.7', True, False)
        self.assertEqual(r['restart'], 'restart', r)

    def test_a_link_lost_at_the_question_changes_nothing(self):
        r = self.r['link lost at the question']
        self.assertIn('discover 0 kitchen', r['asked'], r)
        self.assertEqual((r['rc'], r['address'], r['kept']), (0, '', False), r)
        self.assertIn(' -B ', r['cmdline'], r)


class Wiring(unittest.TestCase):
    def test_every_client_can_be_asked_both_ways(self):
        for f in ('linux/techo5-lib.sh', 'linux/rootfs/etc/techo5/boot.sh', 'linux/rootfs/usr/local/sbin/techo5-net'):
            s = text(HERE, f)
            starts = re.findall(r'udhcpc -i \S+ .*', s)
            self.assertTrue(starts, f)
            for l in starts:
                self.assertIn('$(t5_dhcp_bcast)', l, f)

    def test_the_hook_runs_it(self):
        self.assertIn(HOOK, text(ROOTFS, 'etc', 'techo5', 'udhcpc.sh'))
        self.assertIn(HOOK, text(HERE, '..', 'echod', 'internal', 'lib', 'wifi', 'dhcp.go'))


if __name__ == '__main__':
    unittest.main()
