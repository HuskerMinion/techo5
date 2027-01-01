"""Tests for the Echo Pop's rescue (tools/linux/mt8519/kernel/initramfs/t5-flash): the address wlan0 gets.
Run: python3 -m unittest tools/test_churro_rescue.py"""
import os
import shutil
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
T5_FLASH = os.path.join(HERE, 'linux', 'mt8519', 'kernel', 'initramfs', 't5-flash')
DRIVERS = '00:0c:43:29:50:00'


class OwnAddress(unittest.TestCase):
    def setUp(self):
        self.d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.d)
        os.makedirs(self.d + '/wlan0')
        with open(T5_FLASH, encoding='utf-8') as f:
            self.src = f.read()
        body = self.src[self.src.index('own_address() {'):]
        self.fn = body[:body.index('\n}\n') + 3]

    def put(self, name, text):
        with open(os.path.join(self.d, name), 'w') as f:
            f.write(text)

    def run_it(self, factory=None, kept=None, takes=True):
        for name, text in (('factory', factory), ('kept', kept)):
            if text is not None:
                self.put(name, text)
            elif os.path.exists(os.path.join(self.d, name)):
                os.remove(os.path.join(self.d, name))
        shells = [['sh']] + ([['busybox', 'sh']] if shutil.which('busybox') else [])
        got = set()
        for shell in shells:
            self.put('wlan0/address', DRIVERS + '\n')
            script = ('WLAN=%s/wlan0 FACTORY=%s/factory KEPT=%s/kept\nlog() { echo "$*"; }\n'
                      'ip() { [ "$4" = address ] || return 0; %s; echo "$5" > $WLAN/address; }\n%sown_address\n'
                      % (self.d, self.d, self.d, ':' if takes else 'return 1', self.fn))
            r = subprocess.run(shell + ['-c', script], capture_output=True, text=True)
            self.assertEqual(r.returncode, 0, r.stderr)
            with open(self.d + '/wlan0/address') as f:
                got.add((f.read().strip(), r.stdout.strip()))
        self.assertEqual(len(got), 1, got)
        address, said = got.pop()
        if address != DRIVERS:
            self.assertNotIn(address, said)   # the address itself is not logged
        return address, said

    def test_the_factory_address_made_local(self):
        # The same pair is in techo5-dot's tools/test_wlan_mac.py: the installed system has to get the same one.
        self.assertEqual(self.run_it('00005E00530A\0')[0], '02:00:5e:00:53:0a')

    def test_a_kept_address_comes_first(self):
        self.assertEqual(self.run_it('00005e00530a\0', '02aabbccddee\n')[0], '02:aa:bb:cc:dd:ee')

    def test_no_factory_address_leaves_the_drivers(self):
        for factory in (None, '000000000000\0', 'ffffffffffff\0', 'junk\0'):
            with self.subTest(factory=factory):
                address, said = self.run_it(factory)
                self.assertEqual(address, DRIVERS)
                self.assertIn("the driver's is used", said)

    def test_a_refused_address_is_not_fatal(self):
        address, said = self.run_it('00005e00530a\0', takes=False)
        self.assertEqual(address, DRIVERS)
        self.assertIn('did not take', said)

    def test_it_is_set_before_the_network_starts(self):
        start = self.src[self.src.index('\nstart() {'):]
        self.assertLess(start.index('WLANWAIT'), start.index('\n\town_address\n'))
        self.assertLess(start.index('\n\town_address\n'), start.index('step bench-net >>'))


if __name__ == '__main__':
    unittest.main()
