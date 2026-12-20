#!/usr/bin/env python3
"""Offline tests for install-cronos618.py: no unit, no network, no ssh.

    python3 -m unittest tools/test_install_cronos618.py

The installer runs against FakeUnit, a small simulated Echo Show 5 2nd gen on 4.9 (a 16 MiB boot
partition, a few files on /store and /data, the commands the installer sends and no others), so a new
command cannot slip in untested. Boot images, the root filesystem and the FPGA program are made up
here; the pins are patched to them.
"""
import argparse
import contextlib
import hashlib
import importlib.util
import io
import os
import re
import struct
import sys
import tarfile
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location('install_cronos618', os.path.join(HERE, 'install-cronos618.py'))
inst = importlib.util.module_from_spec(spec)
spec.loader.exec_module(inst)
Fail = sys.modules['techo5lib'].Fail

PART = inst.PART_BYTES
FW_NAME = 'fw-test.bin'
FW = b'made-up-fpga-program-0123456789'
FW_SHA = hashlib.sha256(FW).hexdigest()


def sha(b):
    return hashlib.sha256(b).hexdigest()


def make_image(kernel, cmdline, ramdisk=b'rd', page=2048):
    def up(n):
        return (n + page - 1) // page * page
    h = bytearray(page)
    h[:8] = b'ANDROID!'
    struct.pack_into('<9I', h, 8, len(kernel), 0x8000, len(ramdisk), 0x4000000, 0, 0, 0x100, page, 0)
    h[64:64 + len(cmdline)] = cmdline.encode()
    d = hashlib.sha1()
    for part in (kernel, ramdisk, b''):
        d.update(part)
        d.update(struct.pack('<I', len(part)))
    h[576:596] = d.digest()
    return bytes(h) + kernel.ljust(up(len(kernel)), b'\0') + ramdisk.ljust(up(len(ramdisk)), b'\0')


IMG49 = make_image(b'Linux version 4.9.337 (x@y) #1 SMP PREEMPT test' + b'\0' * 3000, 'console=tty0 androidboot.hardware=cronos')
IMG618 = make_image(b'Linux version 6.18.5 (x@y) #7 SMP PREEMPT test' + b'\0' * 3000,
                    'bootopt=64S3,32N2,64N2 clk_ignore_unused console=tty0')
PART49 = IMG49 + b'\0' * (PART - len(IMG49))


def make_rootfs(path, key='arm-cronos618', update=True, build='7', daemon=None, carried=None, krel='6.18.5'):
    conf = 'T5_BOARD=cronos\nT5_ROOTFS_KEY=%s\n%s' % (key, 'KERNEL_UPDATE=1\n' if update else '')
    files = {'etc/techo5/device.conf': conf.encode(), 'etc/techo5/kernel-release': krel.encode(),
             'usr/local/bin/techo5': daemon if daemon is not None else b'x' + inst.DAEMON_MARK + b'y'}
    if build is not None:
        files['etc/techo5/kernel-build'] = build.encode()
    if carried is not None:
        files['usr/share/techo5/kernel/boot-cronos.img'] = carried
    with tarfile.open(path, 'w:gz') as t:
        for n, data in files.items():
            ti = tarfile.TarInfo('./' + n)
            ti.size = len(data)
            t.addfile(ti, io.BytesIO(data))
    return path


class FakeUnit:
    def __init__(self, backups):
        self.backups = backups
        self.part = bytearray(PART49)
        self.kernel = '4.9.337-g8d928c5176cc'
        self.lcm = 'lcm=1-st7701s_wsvga_dsi_vdo_cronos_glassa'
        self.fs = {'/store/active': b'a', '/store/slots/a.state': b'good', '/store/slots/b.state': b'good'}
        self.store_ro = True
        self.store_free_kb = 4000000
        self.data_free_kb = 4000000
        self.misc = '0'
        self.shutdown_ok = True
        self.fw_sha = FW_SHA
        self.commands = []
        self.events = []
        self.first_write_backup_present = None
        self.corrupt_boot_write = 0       # corrupt this many boot writes (the dd of an image)
        self.corrupt_way_back = False
        self.fail_rollback_from_unit = False
        self.fail_rollback_from_host = False
        self.after_reboot = ['4.9.337', None, None, '6.18.5']
        self.rebooted = False
        self.probes = 0
        self.unreachable = False

    # ---- helpers
    def write_event(self, *e):
        if not self.events:
            d = os.path.join(self.backups, 'SER123')
            self.first_write_backup_present = os.path.exists(os.path.join(d, 'way-back-4.9.img'))
        self.events.append(e)

    def write_file(self, path, data):
        self.write_event('put', path)
        self.fs[path] = data

    def head_sha(self, n):
        return sha(bytes(self.part[:n]))

    def exec(self, cmd, stdin=None, stdout=None, timeout=None):
        self.commands.append(cmd)
        if self.unreachable:
            return 255, b''
        rc, out = self.dispatch(cmd, open(stdin, 'rb').read() if stdin else b'', stdout)
        return rc, out if isinstance(out, bytes) else out.encode()

    def dispatch(self, cmd, data, stdout):
        fs = self.fs
        if cmd == 'uname -r':
            if self.rebooted:
                self.probes += 1
                k = self.after_reboot.pop(0) if len(self.after_reboot) > 1 else self.after_reboot[0]
                return (0, k) if k else (255, '')
            return 0, self.kernel
        if self.rebooted:
            if cmd == 'cat /run/techo5/slot':
                return 0, '618'
            if cmd == 'pidof techo5':
                return 0, '412'
            if cmd.startswith('dmesg'):
                return 0, '[ 3.1] FPGA revision 208'
            if cmd == 'cat %s/state' % inst.KDIR:
                return 0, fs.get(inst.KDIR + '/state', b'').decode()
            return 1, ''
        if cmd.startswith('cat /proc/device-tree/compatible'):
            return 0, 'amazon,cronos mediatek,mt8163 '
        if cmd == 'cat /proc/cmdline':
            return 0, 'console=tty0 androidboot.serialno=SER123 %s androidboot.hardware=cronos' % self.lcm
        m = re.match(r"grep -lx 'PARTNAME=(\w+)' /sys/class/block/mmcblk0p\*/uevent$", cmd)
        if m:
            p = {'boot': 'mmcblk0p9', 'MISC': 'mmcblk0p8', 'userdata': 'mmcblk0p16'}[m.group(1)]
            return 0, '/sys/class/block/%s/uevent' % p
        if cmd == 'cat /sys/class/block/mmcblk0p9/size':
            return 0, str(inst.PART_SECTORS)
        if cmd.startswith('head -c 4096 /dev/mmcblk0p8'):
            return 0, self.misc
        if cmd == "grep ' /data ' /proc/mounts":
            return 0, '/dev/mmcblk0p16 /data ext4 rw 0 0'
        if 'skip=1080' in cmd:
            return 0, ' 61267'
        if 'skip=1120' in cmd:
            return 0, ' 0'
        if cmd.startswith('mount | grep " /store "'):
            return (0 if self.store_ro else 1), ''
        m = re.match(r'df -P -k (/store|/data) \| tail -n 1$', cmd)
        if m:
            free = self.store_free_kb if m.group(1) == '/store' else self.data_free_kb
            return 0, '/dev/x 9000000 1000 %d 1%% %s' % (free, m.group(1))
        m = re.match(r'test -e (\S+)$', cmd)
        if m:
            return (0 if m.group(1) in fs else 1), ''
        m = re.match(r'cat (/store/\S+|/data/\S+)$', cmd)
        if m:
            return (0, fs[m.group(1)]) if m.group(1) in fs else (1, '')
        if cmd == 'cat /sys/block/mmcblk0/device/cid':
            return 0, '00112233445566778899aabbccddeeff'
        if cmd == 'cat /dev/mmcblk0p9':
            open(stdout, 'wb').write(bytes(self.part))
            return 0, ''
        if cmd == 'sync; echo 3 > /proc/sys/vm/drop_caches':
            return 0, ''
        m = re.match(r'head -c (\d+) /dev/mmcblk0p9 \| sha256sum$', cmd)
        if m:
            return 0, self.head_sha(int(m.group(1))) + '  -'
        m = re.match(r'sha256sum (\S+)$', cmd)
        if m:
            return (0, sha(fs[m.group(1)]) + '  ' + m.group(1)) if m.group(1) in fs else (1, '')
        m = re.match(r'wc -c < (\S+)$', cmd)
        if m:
            return 0, str(len(fs[m.group(1)]))
        if cmd.startswith('mkdir -p'):
            self.write_event('mkdir', cmd)
            return 0, ''
        m = re.match(r'cat > (\S+)\.part && sync && mv -f \1\.part \1$', cmd)
        if m:
            path = m.group(1)
            if self.corrupt_way_back and path == inst.WAY_BACK:
                data = data[:-1] + b'X'
            self.write_file(path, data)
            return 0, ''
        m = re.match(r"printf '%s\\n' '(.*)' > (\S+)\.part && sync && mv -f \2\.part \2$", cmd)
        if m:
            self.write_file(m.group(2), m.group(1).encode() + b'\n')
            return 0, ''
        m = re.match(r'cp (\S+) (\S+)\.part && sync && mv -f \2\.part \2$', cmd)
        if m:
            self.write_file(m.group(2), fs[m.group(1)])
            return 0, ''
        if cmd.startswith('rm -f'):
            for p in cmd.split()[2:]:
                if p in fs:
                    del fs[p]
            self.write_event('rm', cmd)
            return 0, ''
        if cmd.startswith('sh /tmp/install-fpga-fw.sh'):
            src = cmd.split()[2].rstrip(';')
            if sha(fs[src]) != self.fw_sha:
                return 1, ''
            self.write_file('%s/%s' % (inst.FWDIR, FW_NAME), fs[src])
            return 0, ''
        if cmd.startswith('cd '):
            return 0, 'abc  ./one\ndef  ./two'
        if cmd.startswith('find /store/vendor/firmware'):
            return 0, '3'
        if cmd.startswith('set -e\nro()'):
            import tarfile as tf
            self.write_event('slot618')
            with tf.open(fileobj=io.BytesIO(fs[inst.STAGE]), mode='r:gz') as t:
                for mem in t:
                    if mem.isfile():
                        fs['%s/%s' % (inst.SLOT, mem.name[2:])] = t.extractfile(mem).read()
            fs[inst.SLOT + '.state'] = b'good'
            return 0, ''
        m = re.match(r'grep -qx (\S+) (\S+)$', cmd)
        if m:
            return (0 if m.group(1).encode() in fs.get(m.group(2), b'').split(b'\n') else 1), ''
        if cmd.startswith("grep -q '^::shutdown:"):
            return (0 if self.shutdown_ok else 1), ''
        if cmd == 'sync; sleep 2; sync':
            return 0, ''
        if cmd == '(sleep 3; sync; reboot) >/dev/null 2>&1 &':
            self.write_event('reboot')
            self.rebooted = True
            return 0, ''
        m = re.match(r'dd of=/dev/mmcblk0p9 bs=1048576 conv=fsync$', cmd)
        if m:
            self.write_event('part', 'from-host', len(data))
            if self.fail_rollback_from_host and data == PART49:
                return 1, ''
            if self.corrupt_boot_write and data != PART49:
                self.corrupt_boot_write -= 1
                data = data[:-1] + b'Z'
            self.part[:len(data)] = data
            return 0, ''
        m = re.match(r'dd if=(\S+) of=/dev/mmcblk0p9 bs=1048576 conv=fsync$', cmd)
        if m:
            if self.fail_rollback_from_unit:
                return 1, ''
            src = fs[m.group(1)]
            self.write_event('part', 'from-unit', len(src))
            self.part[:len(src)] = src
            return 0, ''
        raise AssertionError('the installer sent a command the fake unit does not know:\n%s' % cmd)


class Base(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = self.tmp.name
        self.backups = os.path.join(self.dir, 'backups')
        self.boot = os.path.join(self.dir, 'boot-cronos.img')
        self.rootfs = os.path.join(self.dir, 'rootfs-cronos618.tar.gz')
        open(self.boot, 'wb').write(IMG618)
        make_rootfs(self.rootfs)
        self.unit = FakeUnit(self.backups)
        self.clock = [0.0]
        self.pins = unittest.mock.patch.dict(inst.PINNED_49, {sha(IMG49): 'test 4.9 image'}, clear=True)
        self.pins.start()
        self.stubs = [
            unittest.mock.patch.object(inst.Install, 'check_boot', lambda s, p: (0, 'OK: stub')),
            unittest.mock.patch.object(inst.Install, 'load_known_fpga', lambda s: (FW_NAME, len(FW), FW_SHA)),
            unittest.mock.patch.object(inst.Install, 'extract_fpga', self.fake_extract),
        ]
        for p in self.stubs:
            p.start()
        self.out = io.StringIO()

    def tearDown(self):
        for p in self.stubs:
            p.stop()
        self.pins.stop()
        self.tmp.cleanup()

    def fake_extract(self, boot_file, outdir):
        self.extracted_from = boot_file
        open(os.path.join(outdir, FW_NAME), 'wb').write(FW)
        return 0, 'ok'

    def args(self, **kw):
        d = dict(host='nohost.invalid', ssh_key=None, host618=None, release='latest',
                 boot_image=self.boot, boot_sha256=sha(IMG618), rootfs=self.rootfs, rootfs_sha256=sha(open(self.rootfs, 'rb').read()),
                 dry_run=False, yes=True, abort=False, wait_seconds=60, backups=self.backups,
                 work=os.path.join(self.dir, 'work'), ssh='ssh')
        d.update(kw)
        return argparse.Namespace(**d)

    def inst(self, **kw):
        def sleep(n):
            self.clock[0] += n
        return inst.Install(self.args(**kw), self.unit, sleep=sleep, clock=lambda: self.clock[0])

    def go(self, **kw):
        i = self.inst(**kw)
        with contextlib.redirect_stdout(self.out):
            i.go()
        return i

    def refused(self, text=None, **kw):
        with self.assertRaises(Fail) as cm:
            self.go(**kw)
        if text:
            self.assertIn(text, str(cm.exception))
        return str(cm.exception)

    def no_unit_writes(self):
        self.assertEqual(self.unit.events, [], 'the unit was written')
        self.assertEqual(bytes(self.unit.part), PART49)


import unittest.mock  # noqa: E402


class HappyPath(Base):
    def test_install(self):
        i = self.go()
        u = self.unit
        kinds = [e[0] for e in u.events]
        # the PC backup existed before the first write on the unit
        self.assertTrue(u.first_write_backup_present)
        d = os.path.join(self.backups, 'SER123')
        self.assertEqual(open(os.path.join(d, 'boot-p9-full.img'), 'rb').read(), PART49)
        self.assertEqual(open(os.path.join(d, 'way-back-4.9.img'), 'rb').read(), IMG49)
        # the order: way-back, fpga, slot, prev.img + state (state last), flash, reboot last
        puts = [e[1] for e in u.events if e[0] == 'put']
        self.assertEqual(puts[0], inst.WAY_BACK)
        self.assertIn('%s/%s' % (inst.FWDIR, FW_NAME), puts)
        self.assertLess(puts.index(inst.STAGE), puts.index(inst.KDIR + '/prev.img'))
        self.assertEqual(puts[-1], inst.KDIR + '/state')
        self.assertLess(kinds.index('slot618'), kinds.index('part'))
        state_at = max(n for n, e in enumerate(u.events) if e == ('put', inst.KDIR + '/state'))
        part_at = kinds.index('part')
        self.assertLess(state_at, part_at)
        self.assertEqual(kinds.count('part'), 1)
        self.assertEqual(kinds[-1], 'reboot')
        self.assertEqual([k for k in kinds[part_at:]], ['part', 'reboot'][:len(kinds[part_at:])])
        # results
        self.assertEqual(bytes(u.part[:len(IMG618)]), IMG618)
        self.assertEqual(u.fs[inst.WAY_BACK], IMG49)
        self.assertEqual(u.fs[inst.KDIR + '/prev.img'], IMG49)
        self.assertEqual(u.fs[inst.KDIR + '/state'].decode().strip(), 'trial 3 %s %d %s' % (sha(IMG618), len(IMG618), sha(IMG618)))
        self.assertEqual(u.fs[inst.SLOT + '.state'], b'good')
        self.assertEqual(u.fs['/store/active'], b'a')
        self.assertEqual(u.fs['/store/slots/a.state'], b'good')
        self.assertEqual(u.fs['/store/slots/b.state'], b'good')
        self.assertIn('Linux 6.18', self.out.getvalue())
        self.assertIn('5 minutes', self.out.getvalue())
        self.assertEqual(i.way_sha, sha(IMG49))

    def test_nothing_forbidden_is_written(self):
        self.go()
        for c in self.unit.commands:
            for m in re.finditer(r'of=(\S+)', c):
                self.assertEqual(m.group(1), inst.BOOT_DEV)
            self.assertNotIn('mmcblk0p8', c.replace('head -c 4096 /dev/mmcblk0p8', ''))
            self.assertNotIn('recovery', c)
            if not c.startswith('cat /store/'):
                self.assertIsNone(re.search(r'/store/slots/[ab]\.state|/store/active(?!618)', c), c)
        self.assertEqual(self.unit.fs['/store/slots/a.state'], b'good')
        self.assertNotIn('/store/active618', self.unit.fs)

    def test_end_state_is_what_echod_expects(self):
        """The files echod's kernel package reads for a later round trip (kernel.go readState/Prepare)."""
        self.go()
        fs = self.unit.fs
        k = inst.KDIR
        self.assertEqual(fs[k + '/way-back-4.9.img'], IMG49)
        self.assertEqual(fs[k + '/prev.img'], IMG49)
        self.assertEqual(fs[k + '/prev.sha256'], (sha(IMG49) + '\n').encode())
        w = ('trial 3 %s %d %s\n' % (sha(IMG618), len(IMG618), sha(IMG618))).encode()
        self.assertEqual(fs[k + '/state'], w)
        self.assertEqual(len(w.split()), 5)
        self.assertNotIn(k + '/prev-slot', fs)
        self.assertEqual(fs['/store/slots/618.state'], b'good')
        self.assertEqual(fs['/store/slots/618/etc/techo5/kernel-release'], b'6.18.5')
        fw = inst.FWDIR + '/' + FW_NAME
        self.assertEqual(fs[fw], FW)
        self.assertNotIn('/store/active618', fs)

    def test_dry_run_names_evidence(self):
        self.go(dry_run=True)
        o = self.out.getvalue()
        for word in ('kernel: 4.9', 'board: cronos', 'boot partition: mmcblk0p9', 'MISC', 'slots:', 'room:',
                     'pinned 4.9 image', 'vendor OK', 'extracted', 'would write', 'would copy'):
            self.assertIn(word, o)

    def test_confirm_needed_without_yes(self):
        self.refused('nobody is at the terminal', yes=False)
        self.no_unit_writes()
        self.assertFalse(os.path.exists(self.backups))

    def test_rootfs_gets_slot_618_only(self):
        self.go()
        self.assertTrue(all(p.startswith(('/data/', '/store/slots/618', '/tmp/')) for p in self.unit.fs if p not in
                            ('/store/active', '/store/slots/a.state', '/store/slots/b.state')))


class DryRun(Base):
    def test_writes_nothing(self):
        self.go(dry_run=True)
        self.no_unit_writes()
        self.assertFalse(os.path.exists(self.backups))
        self.assertNotIn('dd of=', ' '.join(self.unit.commands))
        self.assertFalse([c for c in self.unit.commands if c.startswith(('mkdir', 'rm ', 'cat >', 'printf'))])
        self.assertIn('Dry run done', self.out.getvalue())
        self.assertIn('would write', self.out.getvalue())

    def test_dry_run_still_refuses(self):
        self.unit.lcm = 'lcm=1-x_checkers_y'
        self.refused('not a cronos panel', dry_run=True)

    def test_dry_run_checks_the_pin(self):
        inst.PINNED_49.clear()
        self.refused('does not know', dry_run=True)


class Refusals(Base):
    def test_wrong_board(self):
        self.unit.lcm = 'lcm=1-st7701s_wsvga_dsi_vdo_checkers_glassa'
        self.refused('not a cronos panel')
        self.no_unit_writes()

    def test_not_a_mt8163(self):
        self.unit.dispatch_orig = self.unit.dispatch
        self.unit.dispatch = lambda c, d, s: (0, 'amazon,other mediatek,mt8173') if c.startswith('cat /proc/device-tree') else self.unit.dispatch_orig(c, d, s)
        self.refused('not mediatek,mt8163')
        self.no_unit_writes()

    def test_on_trial(self):
        self.unit.fs[inst.KDIR + '/state'] = b'trial 2 aa 1 aa'
        self.refused('on trial')
        self.no_unit_writes()

    def test_old_state_left_over(self):
        self.unit.fs[inst.KDIR + '/state'] = b'good aa 1 aa'
        self.refused('--abort')
        self.no_unit_writes()

    def test_already_on_618(self):
        self.unit.kernel = '6.18.5'
        self.refused('restore --to-4.9')
        self.no_unit_writes()

    def test_not_4_9(self):
        self.unit.kernel = '4.4.1'
        self.refused('needs the working TECHO5 4.9 kernel')
        self.no_unit_writes()

    def test_unreachable(self):
        self.unit.unreachable = True
        self.refused('cannot reach the unit')

    def test_slot_not_a_or_b(self):
        self.unit.fs['/store/active'] = b'618'
        self.refused('not running from slot a or b')

    def test_slot_not_good(self):
        self.unit.fs['/store/slots/a.state'] = b'trial 2'
        self.refused('not good')

    def test_misc_not_zero(self):
        self.unit.misc = '12'
        self.refused('MISC')
        self.no_unit_writes()

    def test_store_writable(self):
        self.unit.store_ro = False
        self.refused('/store is not read-only')

    def test_no_room(self):
        self.unit.store_free_kb = 0
        self.refused('/store has')
        self.unit.store_free_kb = 4000000
        self.unit.data_free_kb = 1000
        self.refused('/data has')
        self.no_unit_writes()

    def test_bad_boot_hash(self):
        self.refused('not the expected', boot_sha256='0' * 64)
        self.no_unit_writes()

    def test_bad_rootfs_hash(self):
        self.refused('not the expected', rootfs_sha256='f' * 64)
        self.no_unit_writes()

    def test_local_file_needs_hash(self):
        with self.assertRaises(SystemExit), contextlib.redirect_stderr(io.StringIO()):
            inst.parse_args(['--host', 'nohost.invalid', '--boot-image', 'x'])

    def test_unpinned_4_9_image(self):
        inst.PINNED_49.clear()
        self.refused('does not know')
        self.no_unit_writes()
        self.assertFalse(os.path.exists(os.path.join(self.backups, 'SER123', 'way-back-4.9.img')))

    def test_partition_is_not_a_boot_image(self):
        self.unit.part = bytearray(PART)
        self.refused('not an Android boot image')
        self.assertEqual(self.unit.events, [])

    def test_check_boot_rejects(self):
        unittest.mock.patch.object(inst.Install, 'check_boot', lambda s, p: (1, 'FAIL: bad ramdisk')).start()
        self.addCleanup(unittest.mock.patch.stopall)
        self.refused('check-boot.py refused')
        self.no_unit_writes()

    def test_real_check_boot_script_is_there(self):
        self.assertTrue(os.path.isfile(inst.CHECK_BOOT))
        self.assertTrue(os.path.isfile(inst.EXTRACT_FPGA))
        self.assertTrue(os.path.isfile(inst.INSTALL_FPGA_FW))

    def test_boot_image_not_release_shaped(self):
        for cmd in ('console=tty0', 'bootopt=64S3,32N2,64N2 clk_ignore_unused androidboot.x=1',
                    'bootopt=64S3,32N2,64N2 clk_ignore_unused rdinit=/bench', 'bootopt=64S3,32N2,64N2 ' + 'x' * 160):
            img = make_image(b'Linux version 6.18.5 (x@y) #7 SMP' + b'\0' * 3000, cmd)
            open(self.boot, 'wb').write(img)
            self.refused(boot_sha256=sha(img))
        open(self.boot, 'wb').write(IMG618[:-5])
        self.refused(boot_sha256=sha(IMG618[:-5]))
        self.no_unit_writes()

    def test_boot_image_bad_id(self):
        img = bytearray(IMG618)
        img[580] ^= 1
        open(self.boot, 'wb').write(bytes(img))
        self.refused('header id', boot_sha256=sha(bytes(img)))

    def test_rootfs_not_618(self):
        make_rootfs(self.rootfs, key='arm-cronos')
        self.refused('not a cronos 6.18 root filesystem', rootfs_sha256=sha(open(self.rootfs, 'rb').read()))

    def test_rootfs_without_kernel_trial(self):
        make_rootfs(self.rootfs, update=False)
        self.refused('KERNEL_UPDATE=1', rootfs_sha256=sha(open(self.rootfs, 'rb').read()))

    def test_rootfs_old_daemon(self):
        make_rootfs(self.rootfs, daemon=b'old')
        self.refused('rollback code', rootfs_sha256=sha(open(self.rootfs, 'rb').read()))

    def test_rootfs_other_build(self):
        make_rootfs(self.rootfs, build='9')
        self.refused('not from one build', rootfs_sha256=sha(open(self.rootfs, 'rb').read()))

    def test_rootfs_carries_other_kernel(self):
        make_rootfs(self.rootfs, carried=IMG49)
        self.refused('different boot-cronos.img', rootfs_sha256=sha(open(self.rootfs, 'rb').read()))

    def test_rootfs_carries_same_kernel(self):
        make_rootfs(self.rootfs, carried=IMG618)
        self.go(rootfs_sha256=sha(open(self.rootfs, 'rb').read()))

    def test_rootfs_not_a_tarball(self):
        open(self.rootfs, 'wb').write(b'nope')
        self.refused('not a readable', rootfs_sha256=sha(b'nope'))

    def test_way_back_does_not_read_back(self):
        self.unit.corrupt_way_back = True
        self.refused('does not read back')
        self.assertNotIn(inst.WAY_BACK, self.unit.fs)
        self.assertEqual(bytes(self.unit.part), PART49)
        self.assertNotIn('part', [e[0] for e in self.unit.events])

    def test_existing_way_back_must_match(self):
        self.unit.fs[inst.WAY_BACK] = b'something else'
        self.refused('not overwritten')
        self.assertNotIn('part', [e[0] for e in self.unit.events])

    def test_existing_pc_backup_must_match(self):
        d = os.path.join(self.backups, 'SER123')
        os.makedirs(d)
        open(os.path.join(d, 'way-back-4.9.img'), 'wb').write(b'different')
        self.refused('already exists')
        self.no_unit_writes()

    def test_fpga_refused(self):
        unittest.mock.patch.object(inst.Install, 'extract_fpga', lambda s, b, o: (1, 'no header')).start()
        self.addCleanup(unittest.mock.patch.stopall)
        self.refused('extract_fpga.py refused')
        self.assertNotIn('part', [e[0] for e in self.unit.events])
        self.assertNotIn('slot618', [e[0] for e in self.unit.events])

    def test_fpga_wrong_program(self):
        self.unit.fw_sha = '1' * 64
        self.refused('install-fpga-fw.sh refused')
        self.assertNotIn('part', [e[0] for e in self.unit.events])

    def test_no_wifi_firmware(self):
        orig = self.unit.dispatch
        self.unit.dispatch = lambda c, d, s: (0, '0') if c.startswith('find /store/vendor/firmware') else orig(c, d, s)
        self.refused('WIFI_RAM_CODE')
        self.assertNotIn('part', [e[0] for e in self.unit.events])

    def test_shutdown_not_clean_refuses_reboot_after_flash(self):
        self.unit.shutdown_ok = False
        self.refused('umount -a -r')
        self.assertNotIn('reboot', [e[0] for e in self.unit.events])


class FlashFailures(Base):
    def test_read_back_mismatch_puts_4_9_back(self):
        self.unit.corrupt_boot_write = 1
        self.refused('4.9 image is back and verified')
        self.assertEqual(bytes(self.unit.part[:len(IMG49)]), IMG49)
        self.assertNotIn(inst.KDIR + '/state', self.unit.fs)
        self.assertNotIn('reboot', [e[0] for e in self.unit.events])
        self.assertEqual([e[1] for e in self.unit.events if e[0] == 'part'], ['from-host', 'from-unit'])

    def test_rollback_from_unit_fails_host_copy_used(self):
        self.unit.corrupt_boot_write = 1
        self.unit.fail_rollback_from_unit = True
        self.refused('4.9 image is back and verified')
        self.assertEqual(bytes(self.unit.part), PART49)

    def test_rollback_impossible(self):
        self.unit.corrupt_boot_write = 1
        self.unit.fail_rollback_from_unit = True
        self.unit.fail_rollback_from_host = True
        self.refused('Do NOT reboot')
        self.assertNotIn('reboot', [e[0] for e in self.unit.events])


class Reboot(Base):
    def test_comes_back_on_4_9(self):
        self.unit.after_reboot = ['4.9.337', None, '4.9.337']
        self.refused('6.18 did not start')

    def test_never_answers(self):
        self.unit.after_reboot = [None]
        self.refused('LOOK AT THE SCREEN', wait_seconds=30)

    def test_wait_is_bounded(self):
        self.unit.after_reboot = [None]
        self.refused(wait_seconds=12)
        self.assertLess(self.clock[0], 200)

    def test_wrong_slot_after_boot(self):
        orig = self.unit.dispatch
        self.unit.dispatch = lambda c, d, s: (0, 'a') if c == 'cat /run/techo5/slot' else orig(c, d, s)
        self.refused('not 618')


class Abort(Base):
    def flashed(self):
        self.unit.after_reboot = [None]
        self.refused(wait_seconds=6)
        self.unit.rebooted = False
        self.unit.events = []
        self.assertEqual(bytes(self.unit.part[:len(IMG618)]), IMG618)

    def test_abort_puts_4_9_back(self):
        self.flashed()
        self.unit.commands.clear()
        self.go(abort=True)
        self.assertEqual(bytes(self.unit.part[:len(IMG49)]), IMG49)
        self.assertNotIn(inst.KDIR + '/state', self.unit.fs)
        self.assertIn(inst.SLOT + '.state', self.unit.fs)          # slot 618 stays
        self.assertEqual([e[1] for e in self.unit.events if e[0] == 'part'], ['from-unit'])

    def test_abort_when_already_4_9_only_removes_state(self):
        self.unit.fs[inst.KDIR + '/state'] = b'trial 3 a 1 a'
        self.unit.fs[inst.WAY_BACK] = IMG49
        self.go(abort=True)
        self.assertEqual([e[0] for e in self.unit.events], ['rm'])
        self.assertNotIn(inst.KDIR + '/state', self.unit.fs)

    def test_abort_uses_pc_copy_when_unit_has_none(self):
        self.flashed()
        del self.unit.fs[inst.WAY_BACK]
        self.go(abort=True)
        self.assertEqual(bytes(self.unit.part[:len(IMG49)]), IMG49)
        self.assertEqual([e[1] for e in self.unit.events if e[0] == 'part'], ['from-host'])

    def test_abort_refuses_unpinned_copy(self):
        self.unit.fs[inst.WAY_BACK] = b'junk'
        self.refused('not a pinned 4.9 image', abort=True)
        self.no_unit_writes()

    def test_abort_on_618_points_to_restore(self):
        self.unit.kernel = '6.18.5'
        self.refused('restore --to-4.9', abort=True)

    def test_abort_dry_run_writes_nothing(self):
        self.unit.fs[inst.WAY_BACK] = IMG49
        self.unit.part[:len(IMG618)] = IMG618
        self.go(abort=True, dry_run=True)
        self.assertEqual(self.unit.events, [])

    def test_abort_confirms(self):
        self.unit.fs[inst.WAY_BACK] = IMG49
        self.refused('nobody is at the terminal', abort=True, yes=False)
        self.no_unit_writes()


class Pins(unittest.TestCase):
    def test_fpga_pin_matches_the_device_script(self):
        spec2 = importlib.util.spec_from_file_location('extract_fpga', inst.EXTRACT_FPGA)
        mod = importlib.util.module_from_spec(spec2)
        spec2.loader.exec_module(mod)
        (name, (length, fsha)), = mod.KNOWN.items()
        script = open(inst.INSTALL_FPGA_FW).read()
        self.assertIn('NAME=%s' % name, script)
        self.assertIn('LEN=%d' % length, script)
        self.assertIn('SHA=%s' % fsha, script)

    def test_4_9_pins_match_echod(self):
        go = os.path.join(os.path.dirname(HERE), 'echod', 'internal', 'update', 'kernel', 'image.go')
        if not os.path.exists(go):
            self.skipTest('no echod source here')
        block = open(go).read().split('var pinnedCronos49')[1].split('}')[0]
        self.assertEqual(set(re.findall(r'"([0-9a-f]{64})"', block)), set(inst.PINNED_49))

    def test_names(self):
        self.assertEqual(inst.BOOT_ASSET, 'boot-cronos.img')
        self.assertEqual(inst.ROOTFS_ASSET, 'rootfs-cronos618.tar.gz')

    def test_extent_and_build_id(self):
        self.assertEqual(inst.parse_image(IMG618)['extent'], len(IMG618))
        self.assertTrue(inst.parse_image(IMG618)['id_ok'])
        self.assertEqual(inst.image_build_id(IMG618), '7')
        self.assertTrue(inst.build_fits('', '1'))
        self.assertFalse(inst.build_fits('', '5'))
        self.assertFalse(inst.build_fits('6', '7'))

    def test_no_personal_or_lane_words(self):
        text = open(os.path.join(HERE, 'install-cronos618.py')).read().lower()
        for bad in ('192.168.', '/home/', '/srv/dev'):
            self.assertNotIn(bad, text)


if __name__ == '__main__':
    unittest.main()
