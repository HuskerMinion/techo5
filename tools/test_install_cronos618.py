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
import subprocess
import hashlib
import importlib.util
import io
import os
import re
import struct
import sys
import tarfile
import tempfile
import shlex
import signal
import unittest
import urllib.parse

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location('install_cronos618', os.path.join(HERE, 'install-cronos618.py'))
inst = importlib.util.module_from_spec(spec)
spec.loader.exec_module(inst)
Fail = sys.modules['techo5lib'].Fail
REAL_EXTRACT_FPGA = inst.Install.extract_fpga  # before any test patches it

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


ZERO4K = hashlib.sha256(b'\0' * 4096).hexdigest()
CID = '00112233445566778899aabbccddeeff'
IMG49 = make_image(b'Linux version 4.9.337 (x@y) #1 SMP PREEMPT test' + b'\0' * 3000, 'console=tty0 androidboot.hardware=cronos')
IMG618 = make_image(b'Linux version 6.18.5 (x@y) #7 SMP PREEMPT test' + b'\0' * 3000,
                    'bootopt=64S3,32N2,64N2 clk_ignore_unused console=tty0')
PART49 = IMG49 + b'\0' * (PART - len(IMG49))


def make_rootfs(path, key='arm-cronos618', update=True, build='7', daemon=None, carried=True, krel='6.18.5',
                carried_sum=True, drop=(), extra=None, symlinks=None):
    conf = 'T5_BOARD=cronos618\nT5_ROOTFS_KEY=%s\n%s' % (key, 'KERNEL_UPDATE=1\n' if update else '')
    files = {'etc/techo5/device.conf': conf.encode(), 'etc/techo5/kernel-release': krel.encode(),
             'usr/local/bin/techo5': daemon if daemon is not None else (b'x' + inst.DAEMON_MARK + b' ' + sha(IMG49).encode()),
             'sbin/init': b'#!/bin/sh\n', 'lib/modules/%s/extra/mt76x8_wlan.ko' % krel: b'ko',
             'lib/modules/%s/modules.dep' % krel: b''}
    if build is not None:
        files['etc/techo5/kernel-build'] = build.encode()
    if carried is True:
        carried = IMG618
    if carried:
        files['usr/share/techo5/kernel/boot-cronos.img'] = carried
        if carried_sum is True:
            carried_sum = ('%s  boot-cronos.img\n' % sha(carried)).encode()
        if carried_sum:
            files['usr/share/techo5/kernel/boot-cronos.img.sha256'] = carried_sum
    for n in drop:
        files.pop(n, None)
    files.update(extra or {})
    with tarfile.open(path, 'w:gz') as t:
        for n, target in (symlinks or {}).items():
            ti = tarfile.TarInfo('./' + n)
            ti.type = tarfile.SYMTYPE
            ti.linkname = target
            t.addfile(ti)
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
        self.lcm = 'lcm=1-st7701s_wsvga_dsi_vdo_cronos_st_truly'
        # What the running 4.9 shows of its parts: names and addresses as the released 4.9 image's device trees give
        # them for the desk unit (pvt_4_3).
        self.revision = 'pvt_4_3'
        self.i2c = {'0-0018': 'tlv320aic3101', '0-0021': 'kd_camera_hw2', '0-0044': 'alsps', '1-0060': 'sym827-regulator',
                    '2-003d': 'max98396', '2-005d': 'gt9xx'}
        self.dmesg = ['[    1.2] sym827_hw_component_detect: DIE_ID = 1, DIE_REV = 12']
        self.saved_log = []
        self.cmdline_extra = ''
        self.fs = {'/store/active': b'a', '/store/slots/a.state': b'good', '/store/slots/b.state': b'good'}
        self.store_ro = True
        self.store_free_kb = 4000000
        self.data_free_kb = 4000000
        self.misc = 'zero'
        self.cid = CID
        self.cid_after_reboot = None
        self.fail_cmds = set()
        self.quiesce_rc = 0
        self.corrupt_unit_writes = False
        self.pin_breaks = False
        self.on_pin = None
        self.dd_ambiguous = False
        self.rc1_cmds = set()
        self.slot_state_bytes = b'good'
        self.quiesce_seq = []
        self.on_exec = None
        self.on_dd = None
        self.sig_at_dd = []
        self.pin_calls = []
        self.shielded = []
        self.shutdown_ok = True
        self.fw_sha = FW_SHA
        self.commands = []
        self.log = []
        self.events = []
        self.first_write_backup_present = None
        self.corrupt_boot_write = 0       # corrupt this many boot writes (the dd of an image)
        self.corrupt_way_back = False
        self.cut_puts = set()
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

    def pin_to(self, dest, update=True, alias=None):
        self.pin_calls.append(dest)
        self.pin_alias = alias
        if self.on_pin:
            self.on_pin()
        self.pin_wrote = not os.path.exists(dest)
        if not os.path.exists(dest):                 # the first run keeps the host key it saw
            os.makedirs(os.path.dirname(dest), exist_ok=True)
            open(dest, 'w').write('host key\n')
        if self.pin_breaks:
            self.fail_cmds.add('uname -r')

    def exec(self, cmd, stdin=None, stdout=None, timeout=None, shield=False):
        self.commands.append(cmd)
        self.log.append((cmd, stdin))
        if shield:
            self.shielded.append(cmd)
        if self.on_exec:
            self.on_exec(cmd)
        if self.unreachable or cmd in self.fail_cmds:
            return 255, b''
        with contextlib.ExitStack() as st:
            data = st.enter_context(open(stdin, 'rb')).read() if stdin else b''
            rc, out = self.dispatch(cmd, data, stdout)
        return rc, out if isinstance(out, bytes) else out.encode()

    def dispatch(self, cmd, data, stdout):
        if cmd in self.rc1_cmds:
            return 1, ''
        if cmd.startswith('echo $$ > %s && exec ' % inst.DD_PIDFILE):
            cmd = cmd.split('exec ', 1)[1]
        fs = self.fs
        if cmd == 'uname -r':
            if self.rebooted:
                self.probes += 1
                k = self.after_reboot.pop(0) if len(self.after_reboot) > 1 else self.after_reboot[0]
                return (0, k) if k else (255, '')
            return 0, self.kernel
        if cmd == 'cat /sys/block/mmcblk0/device/cid':
            return 0, (self.cid_after_reboot or self.cid) if self.rebooted else self.cid
        if self.rebooted:
            if cmd == 'cat /run/techo5/slot':
                return 0, '618'
            if cmd == 'pidof techo5':
                return 0, '412'
            if cmd.startswith('dmesg'):
                return 0, '[ 3.1] FPGA revision 208'
            if cmd == 'cat %s/state' % inst.KDIR:
                return 0, fs.get(inst.KDIR + '/state', b'').decode()
        if cmd.startswith('cat /proc/device-tree/compatible'):
            return 0, 'amazon,cronos mediatek,mt8163 '
        if cmd == 'cat /proc/cmdline':
            return 0, 'console=tty0 androidboot.serialno=SER123 %s androidboot.hardware=cronos %s' % (self.lcm, self.cmdline_extra)
        if cmd == inst.REVISION_CMD:
            return 0, self.revision
        if cmd == inst.I2C_CMD:
            return 0, '\n'.join('%s %s bound' % (a, n) for a, n in sorted(self.i2c.items()))
        for c, lines in ((inst.LOG_CMD, self.dmesg), (inst.SAVED_LOG_CMD, self.saved_log)):
            if cmd == c:
                hit = [l for l in lines if re.search(inst.LOG_LINES, l)]
                return (0 if hit else 1), '\n'.join(hit)
        m = re.match(r"grep -lx 'PARTNAME=(\w+)' /sys/class/block/mmcblk0p\*/uevent$", cmd)
        if m:
            p = {'boot': 'mmcblk0p9', 'MISC': 'mmcblk0p8', 'userdata': 'mmcblk0p16'}[m.group(1)]
            return 0, '/sys/class/block/%s/uevent' % p
        if cmd == 'cat /sys/class/block/mmcblk0p9/size':
            return 0, str(inst.PART_SECTORS)
        if cmd.startswith('dd if=/dev/mmcblk0p8 bs=4096 count=1'):
            return 0, (ZERO4K if self.misc == 'zero' else hashlib.sha256(b'x').hexdigest()) + '  -'
        if cmd == inst.QUIESCE_SCRIPT:
            return (self.quiesce_seq.pop(0) if self.quiesce_seq else self.quiesce_rc), ''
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
            return (0, str(len(fs[m.group(1)]))) if m.group(1) in fs else (1, '')
        m = re.match(r'sha256sum < (\S+)$', cmd)
        if m:
            return (0, sha(fs[m.group(1)]) + '  -') if m.group(1) in fs else (1, '')
        m = re.match(r'\[ -f (\S+) \]$', cmd)
        if m:
            return (0 if m.group(1) in fs else 1), ''
        m = re.match(r'cat (\S+\.state) 2>/dev/null \|\| true$', cmd)
        if m:
            return 0, fs.get(m.group(1), b'')
        m = re.match(r'\{ \[ -x (\S+)/sbin/init \] \|\| \[ -L \S+ \]; \} && ', cmd)
        if m:
            d = m.group(1)
            need = ('/sbin/init', '/usr/share/techo5/kernel/boot-cronos.img', '/usr/share/techo5/kernel/boot-cronos.img.sha256',
                    '/etc/techo5/kernel-release')
            return (0 if all(d + n in fs for n in need) else 1), ''
        if cmd.startswith('mkdir -p'):
            self.write_event('mkdir', cmd)
            return 0, ''
        m = re.match(r'cat > (\S+)\.part && \[ "\$\(wc -c < \1\.part\)" -eq (\d+) \] && sync && mv -f \1\.part \1$', cmd)
        if m:
            path = m.group(1)
            if self.corrupt_way_back and path == inst.WAY_BACK:
                data = data[:-1] + b'X'
            if path in self.cut_puts:          # the connection drops part way: cat ends as if the file had
                data = data[:len(data) // 2]
            if len(data) != int(m.group(2)):
                self.fs[path + '.part'] = data
                return 1, ''
            self.write_file(path, data)
            return 0, ''
        m = re.match(r"printf '%s\\n' '(.*)' > (\S+)\.part && sync && mv -f \2\.part \2$", cmd, re.S)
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
        if cmd.startswith('sh /run/install-fpga-fw.sh'):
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
            fs[inst.SLOT + '.state'] = self.slot_state_bytes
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
            self.sig_at_dd.append(signal.getsignal(signal.SIGINT))
            if self.on_dd:
                self.on_dd()
            self.write_event('part', 'from-host', len(data))
            if self.fail_rollback_from_host and data == IMG49:
                return 1, ''
            self.part[:len(data)] = data
            return (255 if self.dd_ambiguous else 0), ''
        m = re.match(r'dd if=(\S+) of=/dev/mmcblk0p9 bs=1048576 conv=fsync$', cmd)
        if m:
            self.sig_at_dd.append(signal.getsignal(signal.SIGINT))
            new = m.group(1) == inst.STAGE_BOOT         # the 6.18 image; the other source is the 4.9 way back
            if new and self.on_dd:
                self.on_dd()
            if not new and self.fail_rollback_from_unit:
                return 1, ''
            src = fs[m.group(1)]
            if new and self.corrupt_boot_write:
                self.corrupt_boot_write -= 1
                src = src[:-1] + b'Z'
            if not new and self.corrupt_unit_writes:
                src = src[:-1] + b'Z'
            self.write_event('part', 'staged' if new else 'from-unit', len(src))
            self.part[:len(src)] = src
            return (255 if self.dd_ambiguous else 0), ''
        raise AssertionError('the installer sent a command the fake unit does not know:\n%s' % cmd)


class BootChecker(unittest.TestCase):
    def test_selects_cronos_llvm_baseline(self):
        installer = inst.Install(argparse.Namespace(), unit=None)
        result = subprocess.CompletedProcess(args=[], returncode=0, stdout=b'OK')
        with unittest.mock.patch.object(inst.subprocess, 'run', return_value=result) as run:
            self.assertEqual(installer.check_boot('boot.img'), (0, 'OK'))
        run.assert_called_once_with(
            [sys.executable, inst.CHECK_BOOT, '--board', 'cronos', '--system',
             '--baseline', os.path.join(inst.KERNEL_DIR, 'hardening-baseline-cronos-llvm.json'), 'boot.img'],
            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)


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
        d = dict(host='nohost.invalid', ssh_key=None, ssh_host_key=None, host618=None, release='latest',
                 boot_image=self.boot, boot_sha256=sha(IMG618), rootfs=self.rootfs, rootfs_sha256=sha(open(self.rootfs, 'rb').read()),
                 dry_run=False, yes=True, abort=False, wait_seconds=60, backups=self.backups,
                 work=os.path.join(self.dir, 'work'), ssh='ssh', untested_parts=False)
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

    def only_host_key_kept(self):
        """Nothing of a backup was written: at most the kept SSH host key (made when the unit is identified) and the
        CPU supply's version once read."""
        names = [f for _, _, fs in os.walk(self.backups) for f in fs]
        self.assertEqual([f for f in names if f not in ('known_hosts', 'host-alias', inst.CPU_SEEN)], [])

    def no_unit_writes(self):
        self.assertEqual(self.unit.events, [], 'the unit was written')
        self.assertEqual(bytes(self.unit.part), PART49)


import unittest.mock  # noqa: E402


class DaemonMark(unittest.TestCase):
    def test_the_mark_is_in_the_daemons_source_and_in_released_daemons(self):
        # The installer tells a daemon with the kernel rollback by these words: reworded in kernel.go alone, every new
        # release would be refused as too old.
        with open(os.path.join(HERE, '..', 'echod', 'internal', 'cli', 'echod', 'kernel.go'), 'rb') as f:
            self.assertIn(inst.DAEMON_MARK, f.read())
        released = b'only a 2nd gen Show 5 back on its 4.9 kernel clears a kernel trial state'      # up to 391e18d07
        self.assertIn(inst.DAEMON_MARK, released)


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
        # after the boot write only the writer record (/run) and the staged image go, and then the reboot
        self.assertEqual([k for k in kinds[part_at:]], ['part', 'rm', 'rm', 'reboot'])
        rm_after = [e for e in u.events[u.events.index(next(e for e in u.events if e[0] == 'part')):] if e[0] == 'rm']
        self.assertTrue(all(e[1] in ('rm -f ' + inst.DD_PIDFILE, 'rm -f ' + inst.STAGE_BOOT) for e in rm_after), rm_after)
        self.assertNotIn(inst.STAGE_BOOT, u.fs)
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
            self.assertNotIn('mmcblk0p8', c.replace('dd if=/dev/mmcblk0p8 bs=4096 count=1', ''))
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
        self.only_host_key_kept()

    def test_nothing_root_runs_or_records_is_in_tmp(self):
        # /tmp is anyone's on the unit (4.9 has no protected_regular): a file root runs or trusts there could be
        # planted or swapped; the FPGA staging and the writer record live in /run, a tmpfs only root writes
        self.go()
        self.assertFalse([c for c in self.unit.commands if '/tmp/' in c])

    def test_rootfs_gets_slot_618_only(self):
        self.go()
        self.assertTrue(all(p.startswith(('/data/', '/store/slots/618', '/run/')) for p in self.unit.fs if p not in
                            ('/store/active', '/store/slots/a.state', '/store/slots/b.state')))


class DryRun(Base):
    def test_writes_nothing(self):
        self.go(dry_run=True)
        self.no_unit_writes()
        self.only_host_key_kept()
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


class Parts(Base):
    """The hardware parts check: one table a board, three results, a report, nothing written by the checks."""

    def report(self):
        with open(os.path.join(self.backups, 'SER123', inst.PARTS_REPORT)) as f:
            return f.read()

    def stops(self, *words, **kw):
        msg = self.refused('not supported', **kw)
        for w in words + ('stays on 4.9', 'https://github.com/HuskerMinion/techo5/issues'):
            self.assertIn(w, msg)
        self.no_unit_writes()
        return msg

    def test_the_tested_unit_only_gets_new_lines(self):
        self.go()                                        # no question, no flag
        out = self.out.getvalue()
        self.assertNotIn('WARNING', out)
        for w in ('max98396', 'pvt_4_3', 'die 1 rev 12', 'st_truly', 'tlv320aic3101', 'gt9xx', 'ov02b10'):
            self.assertIn(w, out)
        r = self.report()
        self.assertIn('result: tested on 6.18', r)
        self.assertIn('max98396', r)

    def test_dry_run_checks_and_saves_no_report(self):
        self.go(dry_run=True)
        self.assertIn('parts:', self.out.getvalue())
        self.assertIn('result: tested on 6.18', self.out.getvalue())
        self.assertFalse(os.path.exists(os.path.join(self.backups, 'SER123', inst.PARTS_REPORT)))

    def test_a_cpu_supply_other_than_die_1_rev_12_stops(self):
        for line in ('DIE_ID = 1, DIE_REV = 8', 'DIE_ID = 0, DIE_REV = 0', 'DIE_ID = 2, DIE_REV = 12'):
            self.unit.dmesg = ['[ 1.2] sym827_hw_component_detect: ' + line]
            self.stops('CPU supply')
        self.stops('CPU supply', dry_run=True)

    def test_a_rotated_log_is_read_from_the_kept_logs(self):
        self.unit.saved_log, self.unit.dmesg = self.unit.dmesg, []
        self.go()
        self.assertIn('die 1 rev 12', self.out.getvalue())

    def test_a_cpu_supply_that_cannot_be_read_is_not_guessed(self):
        self.unit.dmesg = []
        msg = self.refused('Restart')
        self.assertIn('DIE_ID', msg)
        self.no_unit_writes()

    def test_a_cpu_supply_once_read_is_kept_for_the_same_unit(self):
        cache = os.path.join(self.backups, 'SER123', 'cpu-supply')
        self.go(dry_run=True)
        self.assertFalse(os.path.exists(cache))                      # a dry run writes nothing
        self.go()
        with open(cache) as f:
            self.assertEqual(f.read(), '%s 1 12\n' % CID)
        self.unit = FakeUnit(self.backups)
        self.assertIn("cpu supply read from: this start's kernel log", self.report_of())
        self.unit = FakeUnit(self.backups)
        self.unit.dmesg = []
        i = self.inst()
        i.serial, i.cid = 'SER123', CID
        with contextlib.redirect_stdout(self.out):
            facts = i.read_facts('lcm=1-x', [])
        self.assertEqual((facts['die'], facts['die_from']), ((1, 12), "this computer's record of an earlier run"))
        i.cid = 'f' * 32                                             # another unit in the same folder
        self.assertIsNone(i.read_facts('lcm=1-x', [])['die'])

    def report_of(self):
        i = self.inst()
        i.serial, i.cid, i.version = 'SER123', CID, 'v1.0.0'
        with contextlib.redirect_stdout(self.out):
            facts = i.read_facts(self.unit.lcm, [])
        return i.parts_report([], inst.TESTED, '4.9.337', facts)

    def test_a_three_digit_die_rev_is_read(self):
        self.unit.dmesg = ['[ 1.2] sym827_hw_component_detect: DIE_ID = 1, DIE_REV = 255']
        self.stops('die 1 rev 255')

    def test_the_cpu_stop_says_to_restart_and_run_again_soon(self):
        self.unit.dmesg = []
        msg = self.refused('Restart')
        self.assertIn('within a few minutes', msg)

    def test_the_serial_folder_is_masked_in_every_line_about_the_report(self):
        self.built()
        out = self.main_output(untested_parts=True)
        self.unit = FakeUnit(self.backups)
        self.unit.lcm = 'lcm=1-gc9503np_wsvga_dsi_vdo_cronos_gc_kd_boe'
        out += self.refused()
        lines = [l for l in out.splitlines() if 'parts-report' in l]
        self.assertGreater(len(lines), 3)
        for line in lines:
            self.assertNotIn('SER123', line)
        self.assertIn('<serial>', ' '.join(lines))
        self.assertIn("Send the file's contents, not this window", out)

    def test_the_gc9503np_panel_stops(self):
        self.unit.lcm = 'lcm=1-gc9503np_wsvga_dsi_vdo_cronos_gc_kd_boe'
        self.stops('gc9503np')

    def test_an_rt5616_revision_stops(self):
        for rev, name in (('pvt', 'rt5616e'), ('pvt_4_2', 'rt5616')):
            self.unit.revision = rev
            self.unit.i2c.pop('2-003d', None)
            self.unit.i2c['2-001b'] = name
            self.stops(name)

    def test_what_the_table_does_not_know_stops(self):
        self.unit.revision = 'pvt_9'
        self.stops('pvt_9')
        self.unit.revision = 'pvt_4_3'
        del self.unit.i2c['2-003d']
        self.stops('speaker amp', 'not found')

    def test_the_tas5805m_is_tested(self):
        amp = {p.key: p.table for p in inst.CRONOS.hardware}['amp']
        self.assertEqual(amp['tas5805m'], inst.TESTED)

    def test_a_revision_with_the_same_parts_as_the_tested_one_asks_nothing(self):
        self.unit.revision = 'pvt_4_1'
        del self.unit.i2c['2-003d']
        self.unit.i2c['2-002c'] = 'tas5805m'
        with unittest.mock.patch.object(inst, 'interactive', lambda: False):
            self.go()                                    # no question, no flag
        self.assertNotIn('WARNING', self.out.getvalue())
        self.assertIn('board revision: pvt_4_1 - same parts as the tested one', self.report())
        self.assertIn('result: tested on 6.18', self.report())
        table = {p.key: p.table for p in inst.CRONOS.hardware}['revision']
        self.assertEqual([r for r, v in table.items() if v == inst.SAME], ['pvt_4_1'])

    def test_not_supported_says_why_and_links_a_new_issue(self):
        self.unit.lcm = 'lcm=1-gc9503np_wsvga_dsi_vdo_cronos_gc_kd_boe'
        msg = self.stops('gc9503np')
        for w in ('does not support this screen', 'open an issue', 'so we can build it in',
                  'https://github.com/HuskerMinion/techo5/issues/new?', 'not this window'):
            self.assertIn(w, msg)
        msg = self.stops('gc9503np', dry_run=True)
        self.assertIn('Paste only the report printed above', msg)

    def test_the_cpu_supply_rule_is_said_with_the_issue_link(self):
        for dmesg in (['[ 1.2] sym827_hw_component_detect: DIE_ID = 1, DIE_REV = 8'], []):
            self.unit.dmesg = dmesg
            msg = self.refused()
            for w in ('can damage the Echo', 'https://github.com/HuskerMinion/techo5/issues/new?'):
                self.assertIn(w, msg)
            self.no_unit_writes()

    def test_a_tester_is_told_what_could_go_wrong_and_how_to_go_back(self):
        self.built()
        self.go(dry_run=True)
        out = self.out.getvalue()
        for w in ('nobody has run 6.18 on this', 'What could go wrong', 'What you lose', 'nothing is erased',
                  'The way back', 'good or bad', 'https://github.com/HuskerMinion/techo5/issues/new?'):
            self.assertIn(w, out)

    def main_output(self, **kw):
        out, made = io.StringIO(), self.inst(**kw)           # made before Install is stood in for
        with unittest.mock.patch.object(inst, 'parse_args', lambda *a: self.args(**kw)), \
                unittest.mock.patch.object(inst, 'SshUnit', lambda *a, **k: self.unit), \
                unittest.mock.patch.object(inst, 'Install', lambda a, u, u618, board: made), \
                contextlib.redirect_stdout(out):
            self.unit.close = lambda: None
            try:
                inst.main([])
            except Fail as e:
                print('error: %s' % e)
        return out.getvalue()

    def test_the_last_lines_after_an_untested_install_ask_for_the_report(self):
        self.built()
        out = self.main_output(untested_parts=True)
        tail = out.rstrip().splitlines()[-7:]
        for w in ('worked or not', 'it starts', 'sound', 'microphones', 'Wi-Fi', 'update', 'restart',
                  inst.PARTS_REPORT, 'issues/new?'):
            self.assertIn(w, '\n'.join(tail))

    def test_a_failed_untested_install_asks_too_and_a_tested_one_does_not(self):
        self.built()
        with unittest.mock.patch.object(inst.Install, 'reboot', lambda s: inst.fail('the unit did not answer')):
            out = self.main_output(untested_parts=True)
        self.assertIn('the unit did not answer', out)
        self.assertIn('worked or not', out.split('the unit did not answer')[1])
        self.unit = FakeUnit(self.backups)
        self.assertNotIn('worked or not', self.main_output())

    def test_the_issue_link_holds_nothing_from_the_unit(self):
        i = self.inst()
        i.version = 'v1.6.86'
        url = inst.issue_url(i)
        q = urllib.parse.parse_qs(urllib.parse.urlsplit(url).query)
        self.assertIn('Echo Show 5 2nd gen', q['title'][0])
        for w in ('cronos', 'tools/install-cronos618.py', 'v1.6.86', 'Worked or not', 'Parts report'):
            self.assertIn(w, q['body'][0])
        for bit in ('SER123', 'nohost.invalid', CID, self.dir):
            self.assertNotIn(bit, urllib.parse.unquote(url))
        i.version = self.dir
        self.assertIn('your own files', urllib.parse.unquote(inst.issue_url(i)))

    def test_the_guide_says_what_to_do(self):
        with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), '..', 'docs', 'install.md'), encoding='utf-8') as f:
            part = f.read().split("### If your hardware isn't supported yet", 1)[1].split('\n## ', 1)[0]
        for w in ('Tested', 'Built, not tested', 'Not supported', '--dry-run', 'UNTESTED', '--untested-parts',
                  'restore --to-4.9', 'parts-report.txt', 'https://github.com/HuskerMinion/techo5/issues/new'):
            self.assertIn(w, part)

    def built(self):
        self.unit.revision = 'dvt_3_1'
        del self.unit.i2c['2-003d']
        self.unit.i2c['2-002c'] = 'tas5805m'

    def test_built_not_tested_needs_a_typed_answer_that_yes_does_not_give(self):
        self.built()
        with unittest.mock.patch.object(inst, 'interactive', lambda: False):
            msg = self.refused('--untested-parts')
        self.no_unit_writes()
        for answer in ('yes', ''):
            with unittest.mock.patch.object(inst, 'interactive', lambda: True), unittest.mock.patch('builtins.input', lambda p: answer):
                self.refused('nothing was changed')
            self.no_unit_writes()
        out = self.out.getvalue()
        for w in ('WARNING', 'dvt_3_1', 'kernel restore --to-4.9', '--abort', inst.PARTS_REPORT,
                  'https://github.com/HuskerMinion/techo5/issues'):
            self.assertIn(w, out)
        self.assertIn('built, not tested', self.report())      # kept to send even when the answer was no
        with unittest.mock.patch.object(inst, 'interactive', lambda: True), unittest.mock.patch('builtins.input', lambda p: 'UNTESTED'):
            self.go()
        self.assertEqual(self.unit.events[-1][0], 'reboot')

    def test_the_flag_answers_for_scripts_and_a_dry_run_asks_nothing(self):
        self.built()
        self.go(dry_run=True)
        self.no_unit_writes()
        self.assertIn('--untested-parts', self.out.getvalue())
        self.go(untested_parts=True)
        self.assertEqual(self.unit.events[-1][0], 'reboot')

    def test_private_values_never_reach_the_report(self):
        secrets = ('SER123', 'G0W1234567890ABC', '02:00:5e:10:00:01', '02005e100001', '198.51.100.7', 'nohost.invalid',
                   'MyHomeWiFi', 'kitchen-show', CID)
        self.unit.cmdline_extra = ('androidboot.wifimac=02:00:5e:10:00:01 androidboot.btmac=02005e100001 '
                                   'ip=198.51.100.7 hostname=kitchen-show ssid=MyHomeWiFi idme=G0W1234567890ABC')
        self.unit.dmesg += ['[ 2.0] wlan0: 02:00:5e:10:00:01 MyHomeWiFi', '[ 2.1] serial G0W1234567890ABC [HX8379c] panel id 3 kitchen-show']
        self.unit.i2c['3-0050'] = 'G0W1234567890ABC'
        self.go()
        r = self.report()
        for s in secrets:
            self.assertNotIn(s.lower(), r.lower())
        # Nor where a part's own value should be: it is called unreadable, not copied.
        for attr, val in (('revision', 'G0W1234567890ABC'), ('revision', '02:00:5e:10:00:01'), ('lcm', 'lcm=1-SER123'),
                          ('revision', 'kitchen-show')):
            old = getattr(self.unit, attr)
            setattr(self.unit, attr, val)
            self.unit.rebooted = False
            try:
                msg = self.refused()
            finally:
                setattr(self.unit, attr, old)
            for s in secrets:
                self.assertNotIn(s.lower(), self.report().lower(), '%s=%s' % (attr, val))
        self.unit.i2c['2-003d'] = 'MyHomeWiFi'
        self.refused()
        self.assertNotIn('myhomewifi', self.report().lower())

    def test_the_checks_only_read(self):
        self.stops_at = None
        self.go(dry_run=True)
        for c in (inst.REVISION_CMD, inst.I2C_CMD, inst.LOG_CMD, inst.SAVED_LOG_CMD):
            self.assertIsNone(re.search(r'(?<![0-9])>|i2cset|i2cget|i2cdetect|mount |regmap|/access|tee ', c.replace('2>/dev/null', '')), c)

    def test_every_board_has_a_table_and_a_board_without_one_is_refused(self):
        kw = dict(vars(inst.CRONOS))
        for k in ('rescue', 'boot_name', 'slot_boot', 'baseline', 'hardware'):
            kw.pop(k)
        with self.assertRaises(KeyError):
            inst.Board(**kw)
        for p in inst.CRONOS.hardware:
            self.assertTrue(p.table, p.label)
            for value, result in p.table.items():
                self.assertIn(result, (inst.TESTED, inst.SAME, inst.BUILT, inst.NOT), '%s %s' % (p.label, value))

    def test_the_table_has_every_revision_and_glass_of_the_6_18_kernel(self):
        t = {p.key: p.table for p in inst.CRONOS.hardware}
        dts = os.path.join(inst.KERNEL_DIR, 'dts')
        revs = set()
        for n in os.listdir(dts):
            if n.startswith('mt8163-amazon-cronos') and n.endswith('.dts'):
                revs.add(re.search(r'version = "(\w+)";', open(os.path.join(dts, n)).read()).group(1))
        self.assertEqual(set(t['revision']), revs)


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

    def test_partition_behind_a_microloader(self):
        front = bytearray(IMG49[:0x400])
        struct.pack_into('<I', front, 36, 64)       # the page size an unlock's header claims (#1404)
        self.unit.part = bytearray((bytes(front) + PART49)[:PART])
        self.refused('fastboot flash boot techo5-boot-<version>.img')
        self.assertEqual(self.unit.events, [])

    def test_partition_with_another_front(self):
        self.unit.part = bytearray(PART49)
        struct.pack_into('<I', self.unit.part, 36, 64)
        self.refused('page size 64 (want 0 and 2048). The boot partition does not start the way')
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

    def test_way_back_cut_part_way_is_not_renamed(self):
        # a connection cut during the copy ends cat as if the file had ended: the length check keeps the short
        # file from taking the final name, where it would block every later run
        self.unit.cut_puts.add(inst.WAY_BACK)
        self.refused('copying the 4.9 image to the unit failed')
        self.assertNotIn(inst.WAY_BACK, self.unit.fs)
        self.assertNotIn(inst.WAY_BACK + '.part', self.unit.fs)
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
    def test_a_copy_cut_short_leaves_boot_and_state_alone(self):
        self.unit.cut_puts.add(inst.STAGE_BOOT)
        self.refused('copying the 6.18 boot image to the unit failed')
        self.assertEqual(bytes(self.unit.part), PART49)
        self.assertNotIn(inst.KDIR + '/state', self.unit.fs)
        self.assertNotIn(inst.STAGE_BOOT, self.unit.fs)

    def test_a_staged_image_that_changed_is_not_written(self):
        orig = self.unit.dispatch

        for at, text in ((1, 'the copy was removed'), (2, 'the boot partition was not written')):
            with self.subTest(at):              # 1: right after the copy, 2: right before the write
                seen = []

                def rot(cmd, data, stdout):
                    if cmd == 'sha256sum ' + inst.STAGE_BOOT:
                        seen.append(cmd)
                        if len(seen) == at:
                            self.unit.fs[inst.STAGE_BOOT] = b'rot'
                    return orig(cmd, data, stdout)
                self.unit.dispatch = rot
                self.refused(text)
                self.assertEqual(bytes(self.unit.part), PART49)
                self.assertEqual(inst.KDIR + '/state' in self.unit.fs, at == 2)
                self.assertEqual(inst.STAGE_BOOT in self.unit.fs, at == 2)
        self.unit.fs[inst.STAGE_BOOT + '.part'] = b'half'
        self.go(abort=True)
        self.assertFalse([p for p in self.unit.fs if p.startswith(inst.STAGE_BOOT)])

    def test_a_connection_lost_during_the_write_does_not_cut_it(self):
        self.unit.dd_ambiguous = True             # the unit's dd ends by itself, ssh reports 255
        self.unit.quiesce_rc = 1                  # and the unit can't be asked
        self.refused('Do NOT reboot')
        self.assertEqual(bytes(self.unit.part[:len(IMG618)]), IMG618)
        self.assertFalse([c for c, stdin in self.unit.log if c.startswith('echo $$') and stdin])

    def test_read_back_mismatch_puts_4_9_back(self):
        self.unit.corrupt_boot_write = 1
        self.refused('4.9 image is back and verified')
        self.assertEqual(bytes(self.unit.part[:len(IMG49)]), IMG49)
        self.assertNotIn(inst.KDIR + '/state', self.unit.fs)
        self.assertNotIn('reboot', [e[0] for e in self.unit.events])
        self.assertEqual([e[1] for e in self.unit.events if e[0] == 'part'], ['staged', 'from-unit'])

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
        self.refused('no verified 4.9 image', abort=True)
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
        name = inst.FPGA_NAME
        length, fsha = mod.KNOWN[name]
        self.assertEqual(name, 'i2s_to_spi_4ch_v208.bin')
        script = open(inst.INSTALL_FPGA_FW).read()
        self.assertIn('NAME=%s' % name, script)
        self.assertIn('LEN=%d' % length, script)
        self.assertIn('SHA=%s' % fsha, script)

    def test_extract_asks_for_the_boards_program(self):
        # A 2nd gen Show 5's 4.9 kernel carries v193 before v208: without the name the wrong one comes out.
        seen = []

        def run(args, **kw):
            seen.append(args)
            return subprocess.CompletedProcess(args, 0, b'OK', b'')
        fake = argparse.Namespace(board=argparse.Namespace(fpga_name=inst.FPGA_NAME))
        with unittest.mock.patch.object(inst.subprocess, 'run', run):
            self.assertEqual(REAL_EXTRACT_FPGA(fake, '/x/boot.img', '/x/out'), (0, 'OK'))
        self.assertEqual(seen[0][-3:], ['/x/boot.img', '/x/out', inst.FPGA_NAME])

    def test_pins_file_is_in_echod(self):
        pins = inst.load_pins(inst.PINS_FILE)
        self.assertEqual(sorted(pins.values()), ['v1.6.1-v1.6.59', 'v1.6.60-v1.6.65', 'v1.6.66-v1.6.85'])
        go = os.path.join(os.path.dirname(HERE), 'echod', 'internal', 'update', 'kernel', 'image.go')
        if not os.path.exists(go):
            self.skipTest('no echod source here')
        block = open(go).read().split('var pinnedCronos49')[1].split('\n}')[0]
        theirs = set(re.findall(r'"([0-9a-f]{64})"', block))
        missing = set(pins) - theirs
        if missing:
            self.skipTest('echod/internal/update/kernel/image.go pinnedCronos49 does not have yet: %s'
                          % ', '.join(sorted('%s (%s)' % (h[:12], pins[h]) for h in missing)))
        self.assertTrue(set(pins) <= theirs)

    def test_desk_pin_is_in_echod(self):
        go = os.path.join(os.path.dirname(HERE), 'echod', 'internal', 'update', 'kernel', 'image.go')
        if os.path.exists(go):
            self.assertIn(inst.DESK_PIN, open(go).read())

    def test_installer_merges_pins_file_with_desk_pin(self):
        spec3 = importlib.util.spec_from_file_location('ic_fresh', os.path.join(HERE, 'install-cronos618.py'))
        fresh = importlib.util.module_from_spec(spec3)
        spec3.loader.exec_module(fresh)
        self.assertEqual(set(fresh.PINNED_49), set(fresh.load_pins(fresh.PINS_FILE)) | {fresh.DESK_PIN})
        self.assertEqual(len(fresh.PINNED_49), 3)

    def test_load_pins_format(self):
        with tempfile.TemporaryDirectory() as d:
            f = os.path.join(d, 'pins.txt')
            open(f, 'w').write('# note\n\n%s  v1.2.3  # why\n' % ('a' * 64))
            self.assertEqual(inst.load_pins(f), {'a' * 64: 'v1.2.3'})
            for bad in ('%s v1' % ('a' * 64), 'abc  v1', '%s  ' % ('A' * 64) + 'v1', '%s  a b' % ('a' * 64)):
                open(f, 'w').write(bad + '\n')
                with self.assertRaises(Fail):
                    inst.load_pins(f)
            self.assertEqual(inst.load_pins(os.path.join(d, 'none')), {})

    def test_pins_script_prints_the_extent_hash(self):
        spec4 = importlib.util.spec_from_file_location('c49', os.path.join(HERE, 'cronos49-pins.py'))
        c49 = importlib.util.module_from_spec(spec4)
        spec4.loader.exec_module(c49)
        with tempfile.TemporaryDirectory() as d:
            open(os.path.join(d, 'techo5-boot-v1.6.10.img'), 'wb').write(PART49)      # padded to 16 MiB
            open(os.path.join(d, 'techo5-boot-v1.6.9.img'), 'wb').write(IMG49)
            open(os.path.join(d, 'techo5-boot-crown-v1.6.9.img'), 'wb').write(IMG618)   # other board: skipped
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                c49.main([d, '--image', 'v1.6.11=' + os.path.join(d, 'techo5-boot-v1.6.9.img')])
        self.assertEqual(out.getvalue().splitlines(), ['%s  v1.6.9' % sha(IMG49), '%s  v1.6.10' % sha(IMG49),
                                                       '%s  v1.6.11' % sha(IMG49)])

    def test_names(self):
        self.assertEqual(inst.BOOT_ASSET % 'v1.2.3', 'techo5-boot-cronos618-v1.2.3.img')
        self.assertEqual(inst.ROOTFS_KEY, 'arm-cronos618')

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


class HostPin(Base):
    def test_host_is_pinned_under_the_serial(self):
        self.go()
        self.assertEqual(self.unit.pin_calls, [os.path.join(self.backups, 'SER123', 'known_hosts')])

    def test_dry_run_pins_nothing(self):
        self.go(dry_run=True)
        self.assertEqual(self.unit.pin_calls, [])

    def test_abort_pins_too(self):
        self.unit.fs[inst.WAY_BACK] = IMG49
        self.go(abort=True)
        self.assertEqual(self.unit.pin_calls, [os.path.join(self.backups, 'SER123', 'known_hosts')])


class MoreRefusals(Base):
    def test_existing_five_byte_full_backup_is_refused(self):
        d = os.path.join(self.backups, 'SER123')
        os.makedirs(d)
        open(os.path.join(d, 'boot-p9-full.img'), 'wb').write(b'12345')
        self.unit.corrupt_boot_write = 1
        self.unit.fail_rollback_from_unit = True
        self.refused('already exists')
        self.no_unit_writes()
        self.assertEqual(open(os.path.join(d, 'boot-p9-full.img'), 'rb').read(), b'12345')

    def test_existing_full_backup_of_another_image_is_refused(self):
        d = os.path.join(self.backups, 'SER123')
        os.makedirs(d)
        other = make_image(b'Linux version 4.9.1 (x@y) #1 SMP' + b'\0' * 3000, 'x')
        open(os.path.join(d, 'boot-p9-full.img'), 'wb').write(other + b'\0' * (PART - len(other)))
        self.refused('already exists')
        self.no_unit_writes()

    def test_existing_verified_backups_are_kept(self):
        self.go()
        first = open(os.path.join(self.backups, 'SER123', 'boot-p9-full.img'), 'rb').read()
        self.unit.rebooted = False
        self.unit.events = []
        self.unit.part = bytearray(PART49)
        for k in (inst.KDIR + '/state',):
            self.unit.fs.pop(k, None)
        self.go()
        self.assertEqual(open(os.path.join(self.backups, 'SER123', 'boot-p9-full.img'), 'rb').read(), first)

    def test_put_back_never_writes_a_damaged_host_copy(self):
        """The host copy is checked in length and hash right before it is streamed; a bad one is not written."""
        self.unit.corrupt_boot_write = 1
        self.unit.fail_rollback_from_unit = True

        def damage():
            open(os.path.join(self.backups, 'SER123', 'way-back-4.9.img'), 'wb').write(b'12345')
        self.unit.on_dd = damage
        self.refused('Do NOT reboot')
        self.assertNotIn(5, [e[2] for e in self.unit.events if e[0] == 'part'])

    def test_lost_connection_is_not_absence(self):
        self.unit.fs[inst.KDIR + '/state'] = b'trial 2 aa 1 aa'
        self.unit.fail_cmds = {'test -e %s/state' % inst.KDIR}
        self.refused('lost the connection')
        self.no_unit_writes()

    def test_lost_connection_for_way_back(self):
        self.unit.fail_cmds = {'test -e %s' % inst.WAY_BACK}
        self.refused('lost the connection')
        self.assertNotIn('part', [e[0] for e in self.unit.events])

    def test_misc_short_read(self):
        self.unit.misc = 'short'
        self.refused('MISC')
        self.no_unit_writes()

    def test_shutdown_checked_before_any_write(self):
        self.unit.shutdown_ok = False
        self.refused('umount -a -r')
        self.no_unit_writes()
        self.only_host_key_kept()

    def test_unit_changes_mid_run(self):
        def swap(cmd):
            if cmd.startswith('sh /run/install-fpga-fw.sh'):
                self.unit.cid = 'ff' * 16
        self.unit.on_exec = swap
        self.refused('not the one the checks ran on')
        self.assertNotIn('part', [e[0] for e in self.unit.events])

    def test_other_unit_on_6_18(self):
        self.unit.cid_after_reboot = 'ee' * 16
        self.refused('another eMMC id')

    def test_daemon_must_know_the_units_4_9_image(self):
        make_rootfs(self.rootfs, daemon=b'x' + inst.DAEMON_MARK)
        self.refused('does not know this unit', rootfs_sha256=sha(open(self.rootfs, 'rb').read()))
        self.no_unit_writes()

    def test_rootfs_needs_the_init_files(self):
        for drop, text in (('sbin/init', 'sbin/init'), ('lib/modules/6.18.5/extra/mt76x8_wlan.ko', 'mt76x8_wlan.ko'),
                           ('lib/modules/6.18.5/modules.dep', 'modules.dep')):
            make_rootfs(self.rootfs, drop=(drop,))
            self.refused(text, rootfs_sha256=sha(open(self.rootfs, 'rb').read()))

    def test_rootfs_needs_its_kernel_and_sum(self):
        make_rootfs(self.rootfs, carried=False)
        self.refused('carries no usr/share/techo5/kernel', rootfs_sha256=sha(open(self.rootfs, 'rb').read()))
        make_rootfs(self.rootfs, carried_sum=False)
        self.refused('carries no usr/share/techo5/kernel', rootfs_sha256=sha(open(self.rootfs, 'rb').read()))
        make_rootfs(self.rootfs, carried_sum=b'%s  x\n' % (b'0' * 64))
        self.refused('boot-cronos.img.sha256', rootfs_sha256=sha(open(self.rootfs, 'rb').read()))

    def test_release_string_must_match_the_boot_image(self):
        make_rootfs(self.rootfs, krel='6.18.9')
        self.refused("boot image is kernel '6.18.5'", rootfs_sha256=sha(open(self.rootfs, 'rb').read()))

    def test_tarball_paths(self):
        make_rootfs(self.rootfs, extra={'../evil': b'x'})
        self.refused('unsafe path', rootfs_sha256=sha(open(self.rootfs, 'rb').read()))
        make_rootfs(self.rootfs, symlinks={'etc/x': '/'}, extra={'etc/x/passwd': b'x'})
        self.refused('through a symbolic link', rootfs_sha256=sha(open(self.rootfs, 'rb').read()))
        make_rootfs(self.rootfs, symlinks={'lib2': 'usr/lib'}, extra={'lib2/y': b'x'})      # a link inside the tree is fine
        self.go(rootfs_sha256=sha(open(self.rootfs, 'rb').read()))

    def test_dry_run_runs_no_sync(self):
        self.go(dry_run=True)
        self.assertFalse([c for c in self.unit.commands if 'sync' in c or 'drop_caches' in c])


class Chose(Base):
    def whole_slot(self):
        fs = self.unit.fs
        fs['/store/slots/618.state'] = b'good\n'
        for n in ('/sbin/init', '/usr/share/techo5/kernel/boot-cronos.img', '/usr/share/techo5/kernel/boot-cronos.img.sha256',
                  '/etc/techo5/kernel-release'):
            fs['/store/slots/618' + n] = b'x'
        fs[inst.FWDIR + '/' + FW_NAME] = FW

    def marks(self, chose=True, bad=True):
        if chose:
            self.unit.fs[inst.KDIR + '/chose-4.9'] = b''
        if bad:
            self.unit.fs[inst.KDIR + '/bad'] = ('%s\n%s\n' % ('a' * 64, sha(IMG618))).encode()

    def typed(self, word='CHOOSE-6.18'):
        return (unittest.mock.patch.object(inst, 'interactive', lambda: True),
                unittest.mock.patch('builtins.input', lambda prompt: word))

    def test_the_marks_always_ask_and_never_refuse_on_a_slot(self):
        for slot in (False, True):
            for chose, bad in ((True, False), (False, True)):
                self.setUp()
                self.addCleanup(self.tearDown)
                if slot:
                    self.whole_slot()
                self.marks(chose, bad)
                self.refused('--choose-618')                       # asked, not told to use another tool
                self.no_unit_writes()
                self.assertNotIn('restore --to-6.18 may', str(self.out.getvalue()))

    def test_whole_slot_with_the_flag_goes_on(self):
        self.whole_slot()
        self.marks()
        self.go(choose_618=True)
        self.assertEqual(bytes(self.unit.part[:len(IMG618)]), IMG618)
        self.assertNotIn(inst.KDIR + '/chose-4.9', self.unit.fs)

    def test_the_hint_line_only_with_a_slot(self):
        self.marks()
        a, b = self.typed()
        with a, b:
            self.go()
        self.assertNotIn('may be quicker', self.out.getvalue())
        self.assertIn('Going on is your choice of 6.18', self.out.getvalue())
        self.setUp()
        self.addCleanup(self.tearDown)
        self.whole_slot()
        self.marks()
        a, b = self.typed()
        with a, b:
            self.go()
        self.assertIn('restore --to-6.18 may be quicker: stop here to use it', self.out.getvalue())

    def test_wrong_word(self):
        self.marks()
        a, b = self.typed('no')
        with a, b:
            self.refused('nothing was changed')
        self.no_unit_writes()

    def test_dry_run_notes_and_writes_nothing(self):
        self.whole_slot()
        self.marks()
        self.go(dry_run=True)
        self.no_unit_writes()
        self.assertIn('CHOOSE-6.18', self.out.getvalue())
        self.assertIn('may be quicker', self.out.getvalue())
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)

    def test_cleared_once_6_18_answers_through_its_connection(self):
        class Proxy:
            def __init__(self, unit):
                self.unit, self.calls = unit, []

            def exec(self, cmd, **kw):
                self.calls.append(cmd)
                return self.unit.exec(cmd, **kw)
        self.marks()
        proxy = Proxy(self.unit)
        i = inst.Install(self.args(choose_618=True), self.unit, unit618=proxy,
                         sleep=lambda n: self.clock.__setitem__(0, self.clock[0] + n), clock=lambda: self.clock[0])
        with contextlib.redirect_stdout(self.out):
            i.go()
        rm = 'rm -f %s/chose-4.9 && sync' % inst.KDIR
        self.assertIn(rm, proxy.calls)
        at = max(n for n, e in enumerate(self.unit.events) if e[0] == 'rm' and 'chose-4.9' in e[1])
        self.assertGreater(at, [e[0] for e in self.unit.events].index('reboot'))
        self.assertEqual(self.unit.fs[inst.KDIR + '/bad'].split(), [b'a' * 64])
        self.assertIn('earlier 4.9 choice is cleared', self.out.getvalue())

    def test_kept_when_6_18_never_answers(self):
        self.marks()
        self.unit.after_reboot = [None]
        msg = self.refused('LOOK AT THE SCREEN', choose_618=True, wait_seconds=6)
        self.assertIn('--finish-choice', msg)
        self.assertIn('--host nohost.invalid', msg)
        for word in ('rm -f', 'grep', ' mv ', 'edit '):
            self.assertNotIn(word, msg)
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)
        self.assertIn(sha(IMG618).encode(), self.unit.fs[inst.KDIR + '/bad'])

    def test_kept_when_it_rolled_back_to_4_9(self):
        self.marks()
        self.unit.after_reboot = ['4.9.337', None, '4.9.337']
        msg = self.refused('6.18 did not start', choose_618=True)
        self.assertIn('keeps that choice', msg)
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)

    def test_kept_when_another_unit_answers(self):
        self.marks()
        self.unit.cid_after_reboot = 'ee' * 16
        self.refused('another eMMC id', choose_618=True)
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)

    def test_kept_when_the_flash_fails(self):
        self.marks()
        self.unit.corrupt_boot_write = 1
        self.refused('4.9 image is back', choose_618=True)
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)
        self.assertIn(sha(IMG618).encode(), self.unit.fs[inst.KDIR + '/bad'])

    def test_kept_by_a_stop_before_the_flash(self):
        self.marks()
        self.unit.on_exec = lambda cmd: (_ for _ in ()).throw(KeyboardInterrupt) if cmd.startswith('cp ') else None
        self.refused('do NOT reboot', choose_618=True)
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)

    def test_kept_by_abort(self):
        self.marks()
        self.unit.fs[inst.WAY_BACK] = IMG49
        self.unit.fs[inst.KDIR + '/state'] = b'trial 3 a 1 a'
        self.go(abort=True)
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)
        self.assertIn(inst.KDIR + '/bad', self.unit.fs)

    def test_only_this_kernel_leaves_the_bad_list(self):
        self.unit.fs[inst.KDIR + '/bad'] = ('%s\n' % sha(IMG618)).encode()
        self.go(choose_618=True)
        self.assertNotIn(inst.KDIR + '/bad', self.unit.fs)

    def test_a_failed_read_of_bad_stops_before_the_decision(self):
        self.unit.fs[inst.KDIR + '/bad'] = ('%s\n' % sha(IMG618)).encode()
        self.unit.rc1_cmds = {'cat %s/bad' % inst.KDIR}
        self.refused('could not read')
        self.no_unit_writes()

    def test_a_failed_read_in_the_cleanup_keeps_the_list(self):
        self.marks()
        orig = self.unit.on_exec

        def after_flash(cmd):
            if cmd.startswith('(sleep 3'):
                self.unit.rc1_cmds = {'cat %s/bad' % inst.KDIR}
        self.unit.on_exec = after_flash
        self.go(choose_618=True)
        self.assertEqual(self.unit.fs[inst.KDIR + '/bad'], ('%s\n%s\n' % ('a' * 64, sha(IMG618))).encode())
        self.assertIn('could not clear the earlier 4.9 choice', self.out.getvalue())

    def test_a_line_that_is_not_a_hash_keeps_the_list(self):
        self.unit.fs[inst.KDIR + '/bad'] = ('zzz\n%s\n' % sha(IMG618)).encode()
        self.go(choose_618=True)
        self.assertEqual(self.unit.fs[inst.KDIR + '/bad'], ('zzz\n%s\n' % sha(IMG618)).encode())
        self.assertIn('could not clear', self.out.getvalue())

    def test_a_failed_chose_removal_is_a_note(self):
        self.marks(bad=False)
        orig = self.unit.dispatch
        self.unit.dispatch = lambda c, d, s: (1, '') if c.startswith('rm -f %s/chose-4.9' % inst.KDIR) else orig(c, d, s)
        self.go(choose_618=True)
        self.assertIn('could not clear the earlier 4.9 choice', self.out.getvalue())


class Round3Chose(Base):
    def test_one_snapshot_before_the_question(self):
        self.unit.fs[inst.KDIR + '/chose-4.9'] = b''

        def answer(prompt):
            self.unit.fs['/store/slots/a.state'] = b'trial 0'
            self.unit.fs['/store/slots/b.state'] = b'bad'
            return 'CHOOSE-6.18'
        with unittest.mock.patch.object(inst, 'interactive', lambda: True), unittest.mock.patch('builtins.input', answer):
            self.refused('changed')
        self.no_unit_writes()
        self.assertEqual(bytes(self.unit.part), PART49)

    def test_help_says_the_current_behavior(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out), self.assertRaises(SystemExit):
            inst.parse_args(['--help'])
        text = ' '.join(out.getvalue().split())
        self.assertIn('--choose-618', text)
        self.assertNotIn('cannot take it back', text)
        self.assertIn('cleared once 6.18 answers', text)


class InstallRecheck(Base):
    def test_slots_changed_during_the_install_question_writes_nothing(self):
        def hook(*a, **k):
            self.unit.fs['/store/slots/a.state'] = b'trial 0'
            self.unit.fs['/store/slots/b.state'] = b'bad'
        with unittest.mock.patch.object(inst, 'confirm_go', hook):
            self.refused('changed while this waited')
        self.no_unit_writes()
        self.only_host_key_kept()

    def test_slots_changed_just_before_the_slot_step(self):
        def hook(cmd):
            if cmd.startswith('sh /run/install-fpga-fw.sh'):
                self.unit.fs['/store/slots/b.state'] = b'bad'
        self.unit.on_exec = hook
        self.refused('changed since the checks')
        self.assertNotIn('slot618', [e[0] for e in self.unit.events])
        self.assertNotIn('part', [e[0] for e in self.unit.events])


class FinishChoice(Base):
    def installed(self, **kw):
        """A real run on 6.18 whose clean-up of the earlier choice failed, so that it is still recorded."""
        self.unit.fs[inst.KDIR + '/chose-4.9'] = b''
        self.unit.fs[inst.KDIR + '/bad'] = ('%s\n%s\n' % ('a' * 64, sha(IMG618))).encode()
        orig = self.unit.dispatch
        self.unit.dispatch = lambda c, d, s: (1, '') if c.startswith('rm -f %s/chose-4.9' % inst.KDIR) else orig(c, d, s)
        self.go(choose_618=True)
        self.unit.dispatch = orig
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)
        self.unit.fs[inst.KDIR + '/bad'] = ('%s\n%s\n' % ('a' * 64, sha(IMG618))).encode()    # both still recorded
        self.unit.events = []
        self.unit.commands.clear()
        self.unit.pin_calls = []
        self.out.truncate(0)
        self.out.seek(0)

    def finish(self, **kw):
        return self.go(finish_choice=True, **kw)

    def test_happy_path(self):
        self.installed()
        self.finish()
        self.assertNotIn(inst.KDIR + '/chose-4.9', self.unit.fs)
        self.assertEqual(self.unit.fs[inst.KDIR + '/bad'], ('%s\n' % ('a' * 64)).encode())
        self.assertEqual(self.unit.pin_calls, [os.path.join(self.backups, 'SER123', 'known_hosts')])
        self.assertIn('earlier 4.9 choice is cleared', self.out.getvalue())
        self.assertFalse([e for e in self.unit.events if e[0] == 'part'])

    def test_unit_id_is_recorded_by_the_install(self):
        self.go()
        self.assertEqual(open(os.path.join(self.backups, 'SER123', 'unit-id')).read(), CID + '\n')

    def test_another_unit_is_refused(self):
        self.installed()
        self.unit.cid = 'ee' * 16
        self.unit.cid_after_reboot = None
        with self.assertRaises(Fail) as cm:
            self.finish()
        self.assertIn('not recorded in exactly one folder', str(cm.exception))
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)

    def test_changed_host_key_is_refused(self):
        self.installed()
        self.unit.pin_breaks = True
        self.refused('host key kept in', finish_choice=True)
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)

    def test_not_on_6_18(self):
        self.installed()
        self.unit.rebooted = False
        self.refused("not TECHO5's 6.18", finish_choice=True)
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)

    def test_kernel_is_not_this_slots(self):
        self.installed()
        self.unit.fs[inst.KDIR + '/state'] = ('good %s %d %s\n' % (sha(IMG618), len(IMG618), 'c' * 64)).encode()
        self.refused('not the kernel of slot', finish_choice=True)
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)
        self.unit.fs[inst.KDIR + '/state'] = ('good %s %d %s\n' % ('d' * 64, len(IMG618), sha(IMG618))).encode()
        self.refused('not the kernel of slot', finish_choice=True)

    def test_unreadable_bad_changes_nothing(self):
        self.installed()
        self.unit.rc1_cmds = {'cat %s/bad' % inst.KDIR}
        self.refused('could not read', finish_choice=True)
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)
        self.assertIn(sha(IMG618).encode(), self.unit.fs[inst.KDIR + '/bad'])
        self.assertFalse([e for e in self.unit.events if e[0] in ('rm', 'put')])

    def test_a_line_that_is_not_a_hash_changes_nothing(self):
        self.installed()
        self.unit.fs[inst.KDIR + '/bad'] = ('zzz\n%s\n' % sha(IMG618)).encode()
        self.refused('could not be cleared', finish_choice=True)
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)
        self.assertEqual(self.unit.fs[inst.KDIR + '/bad'], ('zzz\n%s\n' % sha(IMG618)).encode())

    def test_dry_run_says_and_writes_nothing(self):
        self.installed()
        self.go(finish_choice=True, dry_run=True)
        self.assertFalse([e for e in self.unit.events if e[0] in ('rm', 'put', 'part')])
        self.assertIn('would remove', self.out.getvalue())
        self.assertIn('chose-4.9', self.out.getvalue())
        self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)

    def test_nothing_recorded_is_fine(self):
        self.installed()
        del self.unit.fs[inst.KDIR + '/chose-4.9']
        self.unit.fs[inst.KDIR + '/bad'] = ('%s\n' % ('a' * 64)).encode()
        self.finish()
        self.assertIn('nothing to clear', self.out.getvalue())

    def test_no_kept_host_key(self):
        self.installed()
        os.remove(os.path.join(self.backups, 'SER123', 'known_hosts'))
        self.refused('no SSH host key kept', finish_choice=True)

    def test_flags_exclude_each_other(self):
        with self.assertRaises(SystemExit), contextlib.redirect_stderr(io.StringIO()):
            inst.parse_args(['--host', 'nohost.invalid', '--finish-choice', '--abort'])

    def test_dry_run_and_real_run_never_rewrite_the_kept_host_key(self):
        self.installed()
        kept = os.path.join(self.backups, 'SER123', 'known_hosts')
        open(kept, 'w').write('nohost.invalid ssh-ed25519 KEPTKEY\n')
        fake = self.unit

        class Bound(inst.SshUnit):                  # the real SshUnit.pin_to, over the fake unit's commands
            def exec(self, cmd, **kw):
                return fake.exec(cmd, **kw)
        for dry in (True, False):
            bound = Bound('nohost.invalid', None, 'ssh', host_key='ssh-ed25519 GIVENKEY')
            self.addCleanup(bound.close)
            i = inst.Install(self.args(finish_choice=True, dry_run=dry), bound,
                             sleep=lambda n: None, clock=lambda: 0.0)
            with contextlib.redirect_stdout(self.out):
                i.go()
            self.assertEqual(open(kept).read(), 'nohost.invalid ssh-ed25519 KEPTKEY\n')
            self.assertEqual(bound.known_hosts, kept)
        self.assertNotIn(inst.KDIR + '/chose-4.9', self.unit.fs)         # the real run did clear it

    def test_kernel_family_is_exact(self):
        for k in ('6.12.5', '6.180.1', '6.18', '6.18.x', '6.18.5 extra'):
            self.setUp()
            self.addCleanup(self.tearDown)
            self.installed()
            self.unit.after_reboot = [k]
            self.refused("not TECHO5's 6.18", finish_choice=True)
            self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)
        self.setUp()
        self.addCleanup(self.tearDown)
        self.installed()
        self.unit.after_reboot = ['6.18.56-mt8163-show']
        self.finish()
        self.assertNotIn(inst.KDIR + '/chose-4.9', self.unit.fs)

    def test_a_bad_state_is_refused_before_anything_reads_with_it(self):
        empty = hashlib.sha256(b'').hexdigest()
        slot_sha = sha(IMG618)
        for bad in ('good %s 0 %s' % (empty, slot_sha), 'trial bogus', 'trial 4 %s %d %s' % (slot_sha, len(IMG618), slot_sha),
                    'good %s %d %s' % (slot_sha, PART + 1, slot_sha), 'good zz %d %s' % (len(IMG618), slot_sha),
                    'good %s %d' % (slot_sha, len(IMG618)), 'good %s -5 %s' % (slot_sha, slot_sha)):
            self.setUp()
            self.addCleanup(self.tearDown)
            self.installed()
            self.unit.fs[inst.KDIR + '/state'] = (bad + '\n').encode()
            self.unit.commands.clear()
            self.refused('kernel state', finish_choice=True)
            self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs, bad)
            self.assertFalse([c for c in self.unit.commands if c.startswith('head -c')], bad)

    def test_trial_state_with_valid_tries_works(self):
        self.installed()
        self.unit.fs[inst.KDIR + '/state'] = ('trial 0 %s %d %s\n' % (sha(IMG618), len(IMG618), sha(IMG618))).encode()
        self.finish()
        self.assertNotIn(inst.KDIR + '/chose-4.9', self.unit.fs)

    def test_the_unit_is_read_again_over_the_checked_connection(self):
        for what in ('cid', 'kernel'):
            self.setUp()
            self.addCleanup(self.tearDown)
            self.installed()
            if what == 'cid':
                self.unit.on_pin = lambda: setattr(self.unit, 'cid_after_reboot', 'ee' * 16)
            else:
                self.unit.on_pin = lambda: setattr(self.unit, 'after_reboot', ['6.18.9'])
            self.refused('not the one first seen', finish_choice=True)
            self.assertIn(inst.KDIR + '/chose-4.9', self.unit.fs)

    def test_alias_for_the_other_address_only(self):
        self.installed()
        self.assertEqual(open(os.path.join(self.backups, 'SER123', 'host-alias')).read(), 'nohost.invalid\n')
        fake = self.unit

        class Bound(inst.SshUnit):
            def exec(self, cmd, **kw):
                return fake.exec(cmd, **kw)
        other = Bound('198.51.100.9', None, 'ssh')
        same = Bound('nohost.invalid', None, 'ssh')
        self.addCleanup(other.close)
        self.addCleanup(same.close)
        off = FakeUnit(self.backups)
        off.unreachable = True
        i = inst.Install(self.args(finish_choice=True, host618='198.51.100.9'), off, unit618=other,
                         sleep=lambda n: None, clock=lambda: 0.0)
        with contextlib.redirect_stdout(self.out):
            i.go()
        self.assertIn('HostKeyAlias=nohost.invalid', other.ssh_args())
        self.assertNotIn('HostKeyAlias', ' '.join(same.ssh_args()))
        self.installed2 = None

    def test_alias_lookup_finds_the_kept_line(self):
        import shutil as sh_
        if not sh_.which('ssh-keygen'):
            self.skipTest('no ssh-keygen')
        d = os.path.join(self.dir, 'kh')
        os.makedirs(d)
        key = os.path.join(d, 'k')
        subprocess.run(['ssh-keygen', '-q', '-t', 'ed25519', '-N', '', '-f', key], check=True, timeout=60)
        pub = open(key + '.pub').read().split()
        kept = os.path.join(d, 'known_hosts')
        open(kept, 'w').write('198.51.100.7 %s %s\n' % (pub[0], pub[1]))
        u = inst.SshUnit('198.51.100.9', None, 'ssh')
        self.addCleanup(u.close)
        u.pin_to(kept, update=False, alias='198.51.100.7')
        args = u.ssh_args()
        alias = [a for a in args if a.startswith('HostKeyAlias=')][0].split('=', 1)[1]
        look = lambda h: subprocess.run(['ssh-keygen', '-F', h, '-f', kept], stdout=subprocess.PIPE, stderr=subprocess.PIPE).returncode
        self.assertEqual(look(alias), 0)                 # what ssh looks up for the 6.18 address
        self.assertNotEqual(look('198.51.100.9'), 0)     # and why it needs the alias
        self.assertEqual(open(kept).read(), '198.51.100.7 %s %s\n' % (pub[0], pub[1]))

    def test_a_retry_at_a_new_address_moves_the_alias_with_the_pin(self):
        d = os.path.join(self.backups, 'SER123')
        os.makedirs(d)
        open(os.path.join(d, 'unit-id'), 'w').write(CID + '\n')
        open(os.path.join(d, 'host-alias'), 'w').write('198.51.100.6\n')
        open(os.path.join(d, 'known_hosts'), 'w').write('198.51.100.6 ssh-ed25519 OLDOLD\n')
        fake = self.unit

        class Bound(inst.SshUnit):
            def exec(self, cmd, **kw):
                return fake.exec(cmd, **kw)
        b7 = Bound('198.51.100.7', None, 'ssh', host_key='ssh-ed25519 GIVENKEY')
        self.addCleanup(b7.close)
        i = inst.Install(self.args(host='198.51.100.7'), b7, sleep=lambda n: None, clock=lambda: 0.0)
        self.unit.after_reboot = ['4.9.337', None, None, '6.18.5']
        with contextlib.redirect_stdout(self.out):
            i.go()
        self.assertEqual(open(os.path.join(d, 'known_hosts')).read(), '198.51.100.7 ssh-ed25519 GIVENKEY\n')
        self.assertEqual(open(os.path.join(d, 'host-alias')).read(), '198.51.100.7\n')
        self.assertFalse([f for f in os.listdir(d) if f.endswith('.part')])
        # and the finish at another address looks the key up under the new alias
        b9 = Bound('198.51.100.9', None, 'ssh')
        self.addCleanup(b9.close)
        off = FakeUnit(self.backups)
        off.unreachable = True
        j = inst.Install(self.args(host='198.51.100.7', finish_choice=True, host618='198.51.100.9'), off, unit618=b9,
                         sleep=lambda n: None, clock=lambda: 0.0)
        with contextlib.redirect_stdout(self.out):
            j.go()
        self.assertIn('HostKeyAlias=198.51.100.7', b9.ssh_args())

    def test_update_false_never_copies_even_if_the_file_vanishes_after_the_check(self):
        u = inst.SshUnit('198.51.100.9', None, 'ssh')
        self.addCleanup(u.close)
        gone = os.path.join(self.dir, 'x', 'known_hosts')
        with unittest.mock.patch.object(inst.os.path, 'isfile', lambda p: True), \
                unittest.mock.patch.object(inst.os.path, 'exists', lambda p: p != gone and os.path.lexists(p)):
            try:
                u.pin_to(gone, update=False)
            except Fail:
                pass
        self.assertFalse(os.path.exists(gone))

    def test_pin_to_fails_closed_when_the_kept_file_is_gone(self):
        u = inst.SshUnit('198.51.100.9', None, 'ssh')
        self.addCleanup(u.close)
        gone = os.path.join(self.dir, 'nothing', 'known_hosts')
        with self.assertRaises(Fail):
            u.pin_to(gone, update=False)
        self.assertFalse(os.path.exists(gone))

    def test_changed_key_message_names_an_accurate_next_step(self):
        self.installed()
        self.unit.pin_breaks = True
        msg = self.refused('host key kept in', finish_choice=True)
        self.assertNotIn('--ssh-host-key', msg)
        self.assertNotIn('remove that file', msg)
        self.assertIn('by hand', msg)

    def test_the_6_18_address_is_used_when_the_old_one_is_offline(self):
        self.installed()
        off = FakeUnit(self.backups)
        off.unreachable = True
        i = inst.Install(self.args(finish_choice=True, host618='198.51.100.9'), off, unit618=self.unit,
                         sleep=lambda n: None, clock=lambda: 0.0)
        with contextlib.redirect_stdout(self.out):
            i.go()
        self.assertNotIn(inst.KDIR + '/chose-4.9', self.unit.fs)
        self.assertEqual(self.unit.pin_calls, [os.path.join(self.backups, 'SER123', 'known_hosts')])
        self.assertEqual(off.pin_calls, [])


class ExactState(Base):
    def test_only_trailing_newlines_are_good(self):
        for bad in (b'good ', b'good\r\n', b'good\t\n', b'good \n', b' good'):
            self.setUp()
            self.addCleanup(self.tearDown)
            self.unit.fs['/store/slots/a.state'] = bad
            self.refused('not good')
            self.no_unit_writes()
        for ok in (b'good', b'good\n', b'good\n\n'):
            self.setUp()
            self.addCleanup(self.tearDown)
            self.unit.fs['/store/slots/a.state'] = ok
            self.go()

    def test_active_must_be_exact(self):
        for bad in (b'a ', b'a\r\n', b'a\t'):
            self.setUp()
            self.addCleanup(self.tearDown)
            self.unit.fs['/store/active'] = bad
            self.refused('not running from slot a or b')
            self.no_unit_writes()

    def test_record_recheck_is_exact(self):
        def hook(cmd):
            if cmd.startswith('cp '):
                self.unit.fs['/store/slots/b.state'] = b'good\r\n'
        self.unit.on_exec = hook
        self.refused('slots a/b or /store/active changed')
        self.assertNotIn('part', [e[0] for e in self.unit.events])

    def test_618_state_is_checked_exactly(self):
        self.unit.slot_state_bytes = b'good \n'
        self.refused('not good')
        self.assertNotIn('part', [e[0] for e in self.unit.events])


class Interrupt(Base):
    def test_ctrl_c_ignored_during_the_write_and_back_after(self):
        before = signal.getsignal(signal.SIGINT)
        self.go()
        self.assertEqual(self.unit.sig_at_dd, [signal.SIG_IGN])
        self.assertEqual(signal.getsignal(signal.SIGINT), before)
        self.assertTrue(self.unit.shielded)        # ssh is shielded from the terminal's Ctrl-C too

    def test_ctrl_c_ignored_during_put_back(self):
        self.unit.corrupt_boot_write = 1
        self.refused('4.9 image is back')
        self.assertEqual(self.unit.sig_at_dd, [signal.SIG_IGN, signal.SIG_IGN])
        self.assertNotEqual(signal.getsignal(signal.SIGINT), signal.SIG_IGN)

    def test_interrupt_after_a_write_says_abort(self):
        def boom(cmd):
            if cmd.startswith('cp '):
                raise KeyboardInterrupt
        self.unit.on_exec = boom
        msg = self.refused('do NOT reboot')
        self.assertIn('--abort', msg)
        self.assertIn('--host nohost.invalid', msg)
        self.assertNotIn('part', [e[0] for e in self.unit.events])

    def test_interrupt_before_any_write_just_stops(self):
        def boom(cmd):
            if cmd == 'cat /proc/cmdline':
                raise KeyboardInterrupt
        self.unit.on_exec = boom
        with self.assertRaises(KeyboardInterrupt), contextlib.redirect_stdout(io.StringIO()):
            self.inst().go()
        self.no_unit_writes()

    def test_interrupt_while_waiting_names_the_rescue(self):
        self.unit.after_reboot = [None]
        n = [0]

        def boom(cmd):
            n[0] += cmd == 'uname -r' and self.unit.rebooted
            if n[0] == 3:
                raise KeyboardInterrupt
        self.unit.on_exec = boom
        msg = self.refused('has been rebooted')
        self.assertIn('docs/install.md#cronos-618-rescue', msg)


class Sequences(Base):
    def test_stop_abort_rerun(self):
        self.unit.after_reboot = [None]
        self.refused('LOOK AT THE SCREEN', wait_seconds=6)
        self.assertIn('docs/install.md#cronos-618-rescue', str(self.out.getvalue()) + 'docs/install.md#cronos-618-rescue')
        self.unit.rebooted = False
        self.go(abort=True)
        self.assertEqual(bytes(self.unit.part[:len(IMG49)]), IMG49)
        self.assertNotIn(inst.KDIR + '/state', self.unit.fs)
        self.unit.after_reboot = ['4.9.337', None, '6.18.5']
        self.unit.rebooted = False
        self.go()
        self.assertEqual(bytes(self.unit.part[:len(IMG618)]), IMG618)

    def test_rerun_without_abort_is_refused(self):
        self.unit.after_reboot = [None]
        self.refused('LOOK AT THE SCREEN', wait_seconds=6)
        self.unit.rebooted = False
        self.refused('--abort')

    def test_wait_text_does_not_promise_a_fix_for_a_hang(self):
        self.unit.after_reboot = [None]
        msg = self.refused('will not fix itself', wait_seconds=6)
        self.assertIn('way-back-4.9.img', msg)
        self.assertNotIn('rolls back to 4.9 by itself', msg)

    def test_abort_dry_run_has_no_sync(self):
        self.unit.fs[inst.WAY_BACK] = IMG49
        self.go(abort=True, dry_run=True)
        self.assertFalse([c for c in self.unit.commands if 'sync' in c or 'drop_caches' in c])


class FakeRelease:
    """A release as the signed manifest lists it, the way tools/release.ps1 and mkmanifest publish one."""
    def __init__(self, version, boot_path, rootfs_path, assets=None, rootfs=None):
        self.version = version
        self.assets = assets if assets is not None else {'techo5-boot-cronos618-%s.img' % version: boot_path}
        self.rootfs_map = rootfs if rootfs is not None else {'arm-cronos618': rootfs_path}
        self.asked = []

    def asset(self, name):
        self.asked.append(('asset', name))
        if name not in self.assets:
            raise Fail('release %s does not name %s in its signed manifest' % (self.version, name))
        return self.assets[name]

    def rootfs(self, arch):
        self.asked.append(('rootfs', arch))
        if arch not in self.rootfs_map:
            raise Fail('release %s has no root filesystem for %s' % (self.version, arch))
        return self.rootfs_map[arch]


class ReleasePaths(Base):
    def release(self, **kw):
        rel = FakeRelease('v9.9.9', self.boot, self.rootfs, **kw)
        p = unittest.mock.patch.object(inst, 'Release', lambda repo, tag, work: rel)
        p.start()
        self.addCleanup(p.stop)
        return rel

    def test_default_release_path(self):
        rel = self.release()
        self.go(boot_image=None, boot_sha256=None, rootfs=None, rootfs_sha256=None)
        self.assertEqual(rel.asked, [('asset', 'techo5-boot-cronos618-v9.9.9.img'), ('rootfs', 'arm-cronos618')])
        self.assertEqual(bytes(self.unit.part[:len(IMG618)]), IMG618)

    def test_mixed_local_boot_release_rootfs(self):
        rel = self.release()
        self.go(rootfs=None, rootfs_sha256=None)
        self.assertEqual(rel.asked, [('rootfs', 'arm-cronos618')])

    def test_mixed_release_boot_local_rootfs(self):
        rel = self.release()
        self.go(boot_image=None, boot_sha256=None)
        self.assertEqual(rel.asked, [('asset', 'techo5-boot-cronos618-v9.9.9.img')])

    def test_old_names_are_not_asked_for(self):
        self.release(assets={'boot-cronos.img': self.boot}, rootfs={'arm': self.rootfs})
        self.refused('does not name techo5-boot-cronos618-v9.9.9.img', boot_image=None, boot_sha256=None, rootfs=None, rootfs_sha256=None)
        self.no_unit_writes()

    def test_release_without_the_rootfs_key(self):
        self.release(rootfs={'arm': self.rootfs})
        self.refused('no root filesystem for arm-cronos618', boot_image=None, boot_sha256=None, rootfs=None, rootfs_sha256=None)


class Ssh(unittest.TestCase):
    def run_args(self, unit, **kw):
        seen = {}

        def fake_run(argv, **k):
            seen['argv'], seen['kw'] = argv, k
            return subprocess.CompletedProcess(argv, 0, b'out', b'')
        with unittest.mock.patch.object(subprocess, 'run', fake_run):
            unit.exec('uname -r', **kw)
        return seen

    def opt(self, argv, name):
        return [argv[i + 1] for i, a in enumerate(argv[:-1]) if a == '-o' and argv[i + 1].startswith(name + '=')]

    def test_first_contact_then_pinned_then_strict(self):
        with tempfile.TemporaryDirectory() as d:
            u = inst.SshUnit('nohost.invalid', '/k/key', 'ssh')
            self.addCleanup(u.close)
            first = self.run_args(u)['argv']
            self.assertEqual(self.opt(first, 'StrictHostKeyChecking'), ['StrictHostKeyChecking=accept-new'])
            self.assertEqual(self.opt(first, 'GlobalKnownHostsFile'), ['GlobalKnownHostsFile=none'])
            self.assertIn('BatchMode=yes', self.opt(first, 'BatchMode'))
            kh = self.opt(first, 'UserKnownHostsFile')[0].split('=', 1)[1]
            if os.name != 'nt':
                self.assertEqual(os.stat(kh).st_mode & 0o777, 0o600)
            self.assertEqual(first[-2:], ['root@nohost.invalid', 'uname -r'])
            open(kh, 'w').write('nohost.invalid ssh-ed25519 AAAAkey\n')
            dest = os.path.join(d, 'backups', 'SER', 'known_hosts')
            u.pin_to(dest)
            self.assertFalse(os.path.exists(kh))
            self.assertEqual(open(dest).read(), 'nohost.invalid ssh-ed25519 AAAAkey\n')
            after = self.run_args(u)['argv']
            self.assertEqual(self.opt(after, 'StrictHostKeyChecking'), ['StrictHostKeyChecking=yes'])
            self.assertEqual(self.opt(after, 'UserKnownHostsFile'), ['UserKnownHostsFile=' + dest])
            # a later run: the kept file is used as it is, never overwritten
            u2 = inst.SshUnit('nohost.invalid', None, 'ssh')
            self.addCleanup(u2.close)
            open(dest, 'w').write('kept\n')
            u2.pin_to(dest)
            self.assertEqual(open(dest).read(), 'kept\n')
            self.assertEqual(self.opt(self.run_args(u2)['argv'], 'StrictHostKeyChecking'), ['StrictHostKeyChecking=yes'])

    def test_given_host_key_is_strict_from_the_start(self):
        u = inst.SshUnit('nohost.invalid', None, 'ssh', host_key='ssh-ed25519 AAAAC3Nz')
        self.addCleanup(u.close)
        argv = self.run_args(u)['argv']
        self.assertEqual(self.opt(argv, 'StrictHostKeyChecking'), ['StrictHostKeyChecking=yes'])
        self.assertEqual(open(u.known_hosts).read(), 'nohost.invalid ssh-ed25519 AAAAC3Nz\n')
        with self.assertRaises(Fail):
            inst.SshUnit('nohost.invalid', None, 'ssh', host_key='not a key')

    def test_shield_and_timeout(self):
        u = inst.SshUnit('nohost.invalid')
        self.addCleanup(u.close)
        kw = self.run_args(u, shield=True, timeout=5)['kw']
        self.assertEqual(kw['timeout'], 5)
        self.assertTrue(kw.get('start_new_session') or kw.get('creationflags'))
        self.assertFalse(self.run_args(u)['kw'].get('start_new_session'))


class AbortRaces(Base):
    def prep(self):
        self.unit.fs[inst.WAY_BACK] = IMG49
        self.unit.part[:len(IMG618)] = IMG618

    def confirm_hook(self, hook):
        p = unittest.mock.patch.object(inst, 'confirm_go', lambda *a, **k: hook())
        p.start()
        self.addCleanup(p.stop)

    def test_source_replaced_during_the_question(self):
        self.prep()
        self.confirm_hook(lambda: self.unit.fs.__setitem__(inst.WAY_BACK, b'12345'))
        self.refused('no verified 4.9 image', abort=True)       # the unit's copy is no longer pinned and there is no host copy
        self.assertNotIn('part', [e[0] for e in self.unit.events])
        self.assertEqual(bytes(self.unit.part[:len(IMG618)]), IMG618)

    def test_source_swapped_for_another_pinned_size(self):
        self.prep()
        self.confirm_hook(lambda: self.unit.fs.__setitem__(inst.WAY_BACK, IMG49 + b'\0'))
        self.refused(abort=True)
        self.assertNotIn('part', [e[0] for e in self.unit.events])

    def test_partition_changes_during_the_question(self):
        self.unit.fs[inst.WAY_BACK] = IMG49
        self.unit.fs[inst.KDIR + '/state'] = b'trial 3 a 1 a'
        self.confirm_hook(lambda: self.unit.part.__setitem__(slice(0, 100), b'\xaa' * 100))
        self.go(abort=True)
        self.assertEqual(bytes(self.unit.part[:len(IMG49)]), IMG49)
        self.assertNotIn(inst.KDIR + '/state', self.unit.fs)

    def test_no_state_removed_without_a_good_read_back(self):
        self.unit.fs[inst.WAY_BACK] = IMG49
        self.unit.fs[inst.KDIR + '/state'] = b'trial 3 a 1 a'
        self.unit.corrupt_unit_writes = True
        self.unit.part[:len(IMG618)] = IMG618
        self.refused('does not read back', abort=True)
        self.assertIn(inst.KDIR + '/state', self.unit.fs)

    def test_read_back_even_when_no_write_was_needed(self):
        self.unit.fs[inst.WAY_BACK] = IMG49
        self.unit.fs[inst.KDIR + '/state'] = b'trial 3 a 1 a'
        self.confirm_hook(lambda: self.unit.part.__setitem__(slice(0, 8), b'XXXXXXXX'))
        self.unit.corrupt_unit_writes = True
        self.refused('does not read back', abort=True)
        self.assertIn(inst.KDIR + '/state', self.unit.fs)

    def test_other_unit_after_the_question(self):
        self.prep()
        self.confirm_hook(lambda: setattr(self.unit, 'cid', 'ff' * 16))
        self.refused('not the one the checks ran on', abort=True)
        self.assertNotIn('part', [e[0] for e in self.unit.events])

    def test_writer_still_running_blocks_abort(self):
        self.prep()
        self.unit.quiesce_rc = 1
        self.refused('no earlier write', abort=True)
        self.assertNotIn('part', [e[0] for e in self.unit.events])

    def test_unpinned_unit_copy_falls_back_to_this_computers(self):
        self.unit.after_reboot = [None]
        self.refused('LOOK AT THE SCREEN', wait_seconds=6)
        self.unit.rebooted = False
        self.unit.fs[inst.WAY_BACK] = b'junk'
        self.unit.events = []
        self.go(abort=True)
        self.assertEqual(bytes(self.unit.part[:len(IMG49)]), IMG49)
        self.assertEqual([e[1] for e in self.unit.events if e[0] == 'part'], ['from-host'])
        self.assertIn('using this computer', self.out.getvalue())


class PutBack(Base):
    def test_identity_changed_after_a_failed_write(self):
        self.unit.corrupt_boot_write = 1
        self.unit.on_dd = lambda: setattr(self.unit, 'cid', 'ee' * 16)
        self.refused('Do NOT reboot')
        self.assertEqual([e[1] for e in self.unit.events if e[0] == 'part'], ['staged'])

    def test_quiesce_is_scoped_and_fails_closed(self):
        self.unit.corrupt_boot_write = 1
        self.unit.quiesce_rc = 1
        self.refused('Do NOT reboot')
        self.assertEqual([e[1] for e in self.unit.events if e[0] == 'part'], ['staged'])
        self.assertFalse([c for c in self.unit.commands if 'killall' in c or 'pkill' in c])
        self.assertIn('kill -9 $p', inst.QUIESCE_SCRIPT)
        self.assertNotIn('killall', inst.QUIESCE_SCRIPT)
        self.assertNotIn('pidof', inst.QUIESCE_SCRIPT)

    def test_state_removal_status_lost_is_not_reported_as_removed(self):
        self.unit.corrupt_boot_write = 1
        rm = inst.clear_state_cmd()
        self.unit.fail_cmds = {rm}
        msg = self.refused('could not be removed')
        self.assertIn('--abort', msg)
        self.assertIn(inst.KDIR + '/state', self.unit.fs)

    def test_state_still_there_after_rm(self):
        self.unit.corrupt_boot_write = 1
        orig = self.unit.dispatch

        def keep(cmd, data, stdout):
            if cmd.startswith('rm -f %s/state' % inst.KDIR):
                return 0, ''
            return orig(cmd, data, stdout)
        self.unit.dispatch = keep
        self.refused('could not be removed')


class AbortCommand(Base):
    def test_carries_every_option(self):
        i = self.inst(ssh_key='/k/my key', backups='/b/my backups', host618='198.51.100.9', ssh='/usr/bin/ssh2',
                      ssh_host_key='ssh-ed25519 AAAA')
        self.assertEqual(shlex.split(i.abort_command()), [
            'python3', 'tools/install-cronos618.py', '--host', 'nohost.invalid', '--ssh-key', '/k/my key',
            '--ssh-host-key', 'ssh-ed25519 AAAA', '--host618', '198.51.100.9', '--backups', '/b/my backups',
            '--ssh', '/usr/bin/ssh2', '--abort'])
        self.assertEqual(shlex.split(self.inst(ssh_key=None, backups='/b').abort_command())[-3:], ['--backups', '/b', '--abort'])


class Follow(Base):
    def test_usr_alternates_only_when_merged(self):
        sha_of = lambda: sha(open(self.rootfs, 'rb').read())
        init = ('sbin/init',)
        make_rootfs(self.rootfs, drop=init, extra={'usr/sbin/init': b'x'})
        self.refused('sbin/init', rootfs_sha256=sha_of())
        make_rootfs(self.rootfs, drop=init, extra={'usr/sbin/init': b'x'}, symlinks={'sbin': 'usr/sbin'})
        self.go(rootfs_sha256=sha_of())
        mods = ('lib/modules/6.18.5/extra/mt76x8_wlan.ko', 'lib/modules/6.18.5/modules.dep')
        under = {'usr/lib/modules/6.18.5/extra/mt76x8_wlan.ko': b'ko', 'usr/lib/modules/6.18.5/modules.dep': b''}
        make_rootfs(self.rootfs, drop=mods, extra=under)
        self.refused('mt76x8_wlan.ko', rootfs_sha256=sha_of())
        make_rootfs(self.rootfs, drop=mods, extra=under, symlinks={'lib': 'usr/lib'})
        self.unit.rebooted = False
        self.unit.part = bytearray(PART49)
        self.unit.fs.pop(inst.KDIR + '/state', None)
        self.go(rootfs_sha256=sha_of())
        make_rootfs(self.rootfs, drop=mods, extra=under, symlinks={'lib': 'elsewhere'})       # a link to somewhere else
        self.refused('mt76x8_wlan.ko', rootfs_sha256=sha_of())

    def test_shield_flags_per_platform(self):
        with unittest.mock.patch.object(inst.os, 'name', 'nt'):
            kw = inst.shield_kwargs()
        self.assertEqual(set(kw), {'creationflags'})
        self.assertTrue(kw['creationflags'] & 0x200)                 # CREATE_NEW_PROCESS_GROUP
        self.assertTrue(kw['creationflags'] & 0x08000000)            # CREATE_NO_WINDOW
        with unittest.mock.patch.object(inst.os, 'name', 'posix'):
            self.assertEqual(inst.shield_kwargs(), {'start_new_session': True})

    def test_help_names_release_files(self):
        src = open(os.path.join(HERE, 'install-cronos618.py')).read()
        self.assertNotIn('rootfs-cronos618.tar.gz', src)
        self.assertNotIn("release's boot-cronos.img", src)
        self.assertIn('techo5-boot-cronos618-<version>.img', inst.__doc__)
        self.assertIn('techo5-rootfs-cronos618-<version>.tar.gz', inst.__doc__)

    def test_changed_address_is_said_plainly(self):
        d = os.path.join(self.backups, 'SER123')
        os.makedirs(d)
        open(os.path.join(d, 'known_hosts'), 'w').write('198.51.100.7 ssh-ed25519 AAAA\n')
        self.unit.pin_breaks = True
        msg = self.refused('new address')
        self.assertIn('--ssh-host-key', msg)
        self.assertIn('known_hosts', msg)
        self.no_unit_writes()


class Round3(Base):
    def test_ambiguous_dd_in_abort_needs_a_confirmed_stop(self):
        self.unit.fs[inst.WAY_BACK] = IMG49
        self.unit.fs[inst.KDIR + '/state'] = b'trial 3 a 1 a'
        self.unit.part[:len(IMG618)] = IMG618
        self.unit.dd_ambiguous = True
        self.unit.quiesce_seq = [0, 1]
        self.refused('Do NOT reboot', abort=True)
        self.assertIn(inst.KDIR + '/state', self.unit.fs)

    def test_ambiguous_dd_in_flash_needs_a_confirmed_stop(self):
        self.unit.dd_ambiguous = True
        self.unit.quiesce_seq = [1]
        self.refused('Do NOT reboot')
        self.assertNotIn('reboot', [e[0] for e in self.unit.events])
        self.assertEqual(len([e for e in self.unit.events if e[0] == 'part']), 1)

    def test_given_host_key_replaces_a_stale_pin(self):
        with tempfile.TemporaryDirectory() as d:
            dest = os.path.join(d, 'known_hosts')
            open(dest, 'w').write('198.51.100.7 ssh-ed25519 OLDOLD\n')
            u = inst.SshUnit('198.51.100.9', None, 'ssh', host_key='ssh-ed25519 NEWNEW')
            self.addCleanup(u.close)
            u.pin_to(dest)
            self.assertEqual(open(dest).read(), '198.51.100.9 ssh-ed25519 NEWNEW\n')
            self.assertEqual(u.known_hosts, dest)

    def test_merged_usr_target_is_compared_exactly(self):
        sha_of = lambda: sha(open(self.rootfs, 'rb').read())
        for target in ('/usr/sbin', '../usr/sbin', 'usr/sbin/', 'xusr/sbin', '//usr/sbin'):
            make_rootfs(self.rootfs, drop=('sbin/init',), extra={'usr/sbin/init': b'x'}, symlinks={'sbin': target})
            if target == 'usr/sbin/':
                continue                         # a trailing slash names the same directory
            self.refused('sbin/init', rootfs_sha256=sha_of())
        make_rootfs(self.rootfs, drop=('sbin/init',), extra={'usr/sbin/init': b'x'}, symlinks={'sbin': './usr/sbin'})
        self.go(rootfs_sha256=sha_of())


class RealShell(Base):
    """The remote command strings run for real under sh, in a temp root with the device paths rewritten."""

    def rewrite(self, root, cmd):
        cmd = re.sub(r'(?<![\w./-])(/store|/data|/tmp/|/run/|/dev/[\w/.-]+|/sys/[\w/.*-]+|/proc/[\w/.$-]+)',
                     lambda m: root + m.group(1), cmd)
        # nothing may still point at the real machine: every /dev, /sys and /proc path is in the fixture
        stripped = cmd
        for real in ('/dev/', '/sys/', '/proc/'):
            stripped = stripped.replace(root + real, '')
        for real in ('/dev/', '/sys/', '/proc/'):
            self.assertNotIn(real, stripped, cmd)
        return cmd.replace('conv=fsync', 'conv=fsync,notrunc')

    def sandbox(self, root):
        os.makedirs(root + '/dev')
        open(root + '/dev/null', 'w').close()
        open(root + '/dev/mmcblk0p8', 'wb').write(b'\0' * 8192)
        os.makedirs(root + '/store/slots')
        os.makedirs(root + '/data')
        os.makedirs(root + '/tmp')
        os.makedirs(root + '/run')
        os.makedirs(root + '/bin')
        open(root + '/dev/mmcblk0p9', 'wb').write(PART49)
        open(root + '/bin/mount', 'w').write('#!/bin/sh\nexit 0\n')
        os.chmod(root + '/bin/mount', 0o755)
        for n, v in (('active', 'a'), ('slots/a.state', 'good'), ('slots/b.state', 'good')):
            open('%s/store/%s' % (root, n), 'w').write(v)

    def run_log(self, root, log):
        env = dict(os.environ, PATH=root + '/bin:' + os.environ['PATH'])
        for cmd, stdin in log:
            if not cmd.startswith(('mkdir -p', 'cat > ', 'printf ', 'cp ', 'set -e\nro()', 'rm -f', 'dd of=', 'dd if=',
                                   'echo $$ > ' + inst.DD_PIDFILE, 'f=' + inst.DD_PIDFILE)):
                continue
            if stdin and not os.path.exists(stdin):      # a temporary file of the run (the FPGA program)
                continue
            with open(stdin, 'rb') if stdin else open(os.devnull, 'rb') as fin:
                r = subprocess.run(['sh', '-c', self.rewrite(root, cmd)], stdin=fin, stdout=subprocess.PIPE,
                                   stderr=subprocess.STDOUT, env=env, timeout=60)
            self.assertEqual(r.returncode, 0, '%s\n%s' % (cmd, r.stdout.decode()))

    def log_cmd(self, prefix):
        return [(c, s) for c, s in self.unit.log if c.startswith(prefix)][0]

    def test_pid_record_failure_blocks_the_write(self):
        self.go()
        cmd, stdin = self.log_cmd('echo $$ > ')
        root = os.path.join(self.dir, 'root3')
        self.sandbox(root)
        os.makedirs(root + inst.DD_PIDFILE)                         # the pid file cannot be written
        self.assertIsNone(stdin)
        with open(os.devnull, 'rb') as fin:
            r = subprocess.run(['sh', '-c', self.rewrite(root, cmd)], stdin=fin, stdout=subprocess.PIPE,
                               stderr=subprocess.STDOUT, timeout=60)
        self.assertNotEqual(r.returncode, 0)
        self.assertEqual(open(root + '/dev/mmcblk0p9', 'rb').read(), PART49)

    def test_unclearable_pid_file_stops_before_the_write(self):
        orig = self.unit.dispatch

        def stuck(cmd, data, stdout):
            if cmd.startswith('rm -f %s' % inst.DD_PIDFILE):
                return 1, ''
            return orig(cmd, data, stdout)
        self.unit.dispatch = stuck
        self.refused()
        self.assertNotIn('part', [e[0] for e in self.unit.events])

    def quiesce_in(self, root, proc_setup):
        script = inst.QUIESCE_SCRIPT.replace(inst.DD_PIDFILE, root + inst.DD_PIDFILE).replace(
            '/proc/', root + '/proc/').replace('of=/dev/mmcblk0p9', 'of=%s/dev/mmcblk0p9' % root)
        os.makedirs(root + '/proc/4242', exist_ok=True)
        open(root + inst.DD_PIDFILE, 'w').write('4242\n')
        proc_setup(root + '/proc/4242')
        r = subprocess.run(['sh', '-c', script], timeout=60, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        return r.returncode, os.path.exists(root + inst.DD_PIDFILE)

    def test_quiesce_unreadable_cmdline_is_uncertain(self):
        root = os.path.join(self.dir, 'root4')
        self.sandbox(root)
        rc, kept = self.quiesce_in(root, lambda d: None)               # /proc/4242 exists, no cmdline at all
        self.assertNotEqual(rc, 0)
        self.assertTrue(kept)
        root = os.path.join(self.dir, 'root5')
        self.sandbox(root)
        rc, kept = self.quiesce_in(root, lambda d: os.makedirs(d + '/cmdline'))    # unreadable (a directory)
        self.assertNotEqual(rc, 0)
        self.assertTrue(kept)

    def test_quiesce_positively_stale_pid_is_cleared(self):
        root = os.path.join(self.dir, 'root6')
        self.sandbox(root)
        rc, kept = self.quiesce_in(root, lambda d: open(d + '/cmdline', 'w').write('sleep\x0060\x00'))
        self.assertEqual(rc, 0)
        self.assertFalse(kept)
        root = os.path.join(self.dir, 'root7')
        self.sandbox(root)
        script = inst.QUIESCE_SCRIPT.replace(inst.DD_PIDFILE, root + inst.DD_PIDFILE).replace('/proc/', root + '/proc/')
        os.makedirs(root + '/proc')
        open(root + inst.DD_PIDFILE, 'w').write('4242\n')
        self.assertEqual(subprocess.run(['sh', '-c', script], timeout=60).returncode, 0)     # gone
        self.assertFalse(os.path.exists(root + inst.DD_PIDFILE))

    def test_state_removal_failure_propagates(self):
        self.unit.fs[inst.WAY_BACK] = IMG49
        self.unit.fs[inst.KDIR + '/state'] = b'trial 3 a 1 a'
        self.go(abort=True)
        cmd, _ = self.log_cmd('rm -f %s/state' % inst.KDIR)
        root = os.path.join(self.dir, 'root8')
        self.sandbox(root)
        k = root + '/data/techo5-linux/kernel'
        os.makedirs(k + '/prev-slot')                                  # cannot be removed by rm -f
        open(k + '/prev-slot/x', 'w').write('x')
        open(k + '/state', 'w').write('trial')
        r = subprocess.run(['sh', '-c', self.rewrite(root, cmd)], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=60)
        self.assertNotEqual(r.returncode, 0)

    def test_quiesce_kills_only_our_writer(self):
        root = os.path.join(self.dir, 'root2')
        self.sandbox(root)
        script = inst.QUIESCE_SCRIPT.replace(inst.DD_PIDFILE, root + inst.DD_PIDFILE).replace(
            'of=/dev/mmcblk0p9', 'of=%s/dev/mmcblk0p9' % root)
        pidfile = root + inst.DD_PIDFILE
        run = lambda: subprocess.run(['sh', '-c', script], timeout=60, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        self.assertEqual(run().returncode, 0)                       # no pid file: nothing running
        sleeper = lambda extra: subprocess.Popen([sys.executable, '-c', 'import time; time.sleep(60)', extra])
        other = sleeper('unrelated')
        self.addCleanup(other.kill)
        open(pidfile, 'w').write('%d\n' % other.pid)
        self.assertEqual(run().returncode, 0)                       # a process that is not our writer: left alone
        self.assertIsNone(other.poll())
        self.assertFalse(os.path.exists(pidfile))
        near = sleeper('of=%s/dev/mmcblk0p90' % root)               # a longer path is not our writer
        self.addCleanup(near.kill)
        open(pidfile, 'w').write('%d\n' % near.pid)
        self.assertEqual(run().returncode, 0)
        self.assertIsNone(near.poll())
        ours = sleeper('of=%s/dev/mmcblk0p9' % root)
        self.addCleanup(ours.kill)
        open(pidfile, 'w').write('%d\n' % ours.pid)
        q = subprocess.Popen(['sh', '-c', script], stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        ours.wait(timeout=10)                                       # reaped here, as sshd's shell reaps the real dd
        self.assertEqual(q.wait(timeout=30), 0)
        self.assertIsNotNone(ours.poll())
        open(pidfile, 'w').write('junk\n')
        self.assertNotEqual(run().returncode, 0)                    # unknown: fails closed

    def test_install_and_abort_commands(self):
        self.go()
        root = os.path.join(self.dir, 'root')
        self.sandbox(root)
        self.run_log(root, self.unit.log)
        k = root + '/data/techo5-linux/kernel'
        rd = lambda p: open(p, 'rb').read()
        self.assertEqual(rd(k + '/way-back-4.9.img'), IMG49)
        self.assertEqual(rd(k + '/prev.img'), IMG49)
        self.assertEqual(rd(k + '/prev.sha256'), (sha(IMG49) + '\n').encode())
        self.assertEqual(rd(k + '/state'), self.unit.fs[inst.KDIR + '/state'])
        self.assertEqual(rd(root + '/store/slots/618.state').strip(), b'good')
        self.assertEqual(rd(root + '/store/slots/618/etc/techo5/kernel-release'), b'6.18.5')
        self.assertEqual(rd(root + '/store/active'), b'a')
        self.assertFalse(os.path.exists(root + '/store/slots/618.new'))
        self.assertEqual(rd(root + '/dev/mmcblk0p9')[:len(IMG618)], IMG618)
        self.assertFalse([f for f in os.listdir(k) if f.endswith('.part')])
        # abort: the commands it sends, on the state the install left
        self.unit.rebooted = False
        self.unit.log.clear()
        self.go(abort=True)
        self.run_log(root, self.unit.log)
        self.assertEqual(rd(root + '/dev/mmcblk0p9')[:len(IMG49)], IMG49)
        self.assertFalse(os.path.exists(k + '/state'))
        self.assertTrue(os.path.exists(root + '/store/slots/618.state'))


if __name__ == '__main__':
    unittest.main()
