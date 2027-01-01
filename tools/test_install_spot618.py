#!/usr/bin/env python3
"""Offline tests for install-spot618.py: no unit, no network, no ssh.

    python3 -m unittest tools/test_install_spot618.py

The steps are install-cronos618.py's and are tested with it. Here the same simulated unit answers as an Echo Spot,
for what the Spot's table changes: the board check, its own 4.9 image, the firmware files, the FPGA program.
"""
import contextlib
import importlib.util
import os
import re
import subprocess
import sys
import tempfile
import unittest
import unittest.mock
import urllib.parse

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import test_install_cronos618 as base  # noqa: E402

spec = importlib.util.spec_from_file_location('install_spot618', os.path.join(HERE, 'install-spot618.py'))
spot = importlib.util.module_from_spec(spec)
spec.loader.exec_module(spot)
inst = spot.shared = base.inst          # one copy of the shared code: the one the fakes and patches know
ROOK = spot.ROOK
sha = base.sha
OWN = inst.KDIR + '/' + inst.OWN_49
KERNEL49 = b'Linux version 4.9.337 (x@y) #1 SMP PREEMPT test' + b'\0' * 3000
SPOT49 = base.make_image(KERNEL49, 'bootopt=64S3,32N2,64N2 buildvariant=userdebug techo5=linux')
LINEAGE = base.make_image(KERNEL49, 'bootopt=64S3,32N2,64N2 buildvariant=userdebug')
PRODUCT = """grep -qx 'T5_PRODUCT="Echo Spot Linux"' /etc/techo5/device.conf"""


def on_part(img):
    return bytearray(img + b'\0' * (base.PART - len(img)))


class FakeSpot(base.FakeUnit):
    def __init__(self, backups):
        super().__init__(backups)
        self.lcm = 'lcm=1-hx8379c_wvga_dsi_vdo'
        self.revision = 'evt'                    # as the desk Spot's bootloader picks it
        self.i2c = {'0-0018': 'tlv320aic3101', '0-001a': 'tlv320aic3101', '0-0021': 'kd_camera_hw2', '0-0044': 'alsps',
                    '0-005d': 'goodix_touch', '1-0060': 'sym827-regulator', '2-0018': 'tlv320aic32x4'}
        self.dmesg = ['[    1.2] sym827_hw_component_detect: DIE_ID = 1, DIE_REV = 12', '[    2.0] [HX8379c] panel id 3']
        self.product_ok = True
        self.fw_files = 3
        self.part = on_part(SPOT49)

    def dispatch(self, cmd, data, stdout):
        if cmd == PRODUCT:
            return (0 if self.product_ok else 1), ''
        if cmd == ROOK.wifi_count:
            return 0, str(self.fw_files)
        if cmd.startswith('find /store/vendor/firmware'):
            raise AssertionError('the Show 5 firmware was looked for on a Spot')
        m = re.match(r'\{ \[ -x (\S+)/sbin/init \]', cmd)
        if m:                                   # a 6.18 slot that is whole, with the Spot's own image name
            names = re.findall(r'\[ -f (\S+) \]', cmd)
            want = [m.group(1) + '/' + n for n in (ROOK.slot_boot, ROOK.slot_boot + '.sha256', 'etc/techo5/kernel-release')]
            if names != want:
                raise AssertionError('the slot check looks for %s' % names)
            return (0 if all(n in self.fs for n in names) else 1), ''
        if cmd == "grep -lx 'PARTNAME=userdata' /sys/class/block/mmcblk0p*/uevent":
            return 0, '/sys/class/block/mmcblk0p13/uevent'
        if cmd == "grep ' /data ' /proc/mounts":
            return 0, '/dev/mmcblk0p13 /data ext4 rw 0 0'
        if cmd.startswith('sh /run/install-fpga-fw.sh'):
            if not cmd.startswith('sh /run/install-fpga-fw.sh --board rook /run/'):
                raise AssertionError('install-fpga-fw.sh ran without --board rook: %s' % cmd)
            cmd = cmd.replace('--board rook ', '')
        return super().dispatch(cmd, data, stdout)


class Base(base.Base):
    def setUp(self):
        super().setUp()
        self.unit = FakeSpot(self.backups)
        self.write_rootfs()

    def write_rootfs(self, daemon=None, key='arm-rook618'):
        img = base.IMG618
        base.make_rootfs(self.rootfs, key=key, carried=False, daemon=daemon or b'x unit-4.9.sha256 x',
                         drop=[n for n in ('lib/modules/6.18.5/extra/mt76x8_wlan.ko', 'lib/modules/6.18.5/modules.dep')],
                         extra={ROOK.slot_boot: img, ROOK.slot_boot + '.sha256': (sha(img) + '  boot-rook.img\n').encode()})

    def inst(self, **kw):
        def sleep(n):
            self.clock[0] += n
        return inst.Install(self.args(**kw), self.unit, sleep=sleep, clock=lambda: self.clock[0], board=ROOK)

    def no_unit_writes(self, part=SPOT49):
        self.assertEqual(self.unit.events, [], 'the unit was written')
        self.assertEqual(self.unit.part, on_part(part))


class Install(Base):
    def test_install_keeps_and_records_the_spots_own_49(self):
        self.go()
        u = self.unit
        self.assertEqual(u.head_sha(len(base.IMG618)), sha(base.IMG618))
        self.assertEqual(u.fs[inst.WAY_BACK], SPOT49)
        self.assertEqual(u.fs[inst.KDIR + '/prev.img'], SPOT49)
        self.assertEqual(u.fs[OWN], (sha(SPOT49) + '\n').encode())        # exactly what echod's unit49 reads
        with open(os.path.join(self.backups, 'SER123', inst.OWN_49)) as f:
            self.assertEqual(f.read(), sha(SPOT49) + '\n')
        puts = [e[1] for e in u.events if e[0] == 'put']
        self.assertLess(puts.index(inst.WAY_BACK), puts.index(OWN))
        self.assertLess(puts.index(OWN), puts.index(inst.KDIR + '/state'))
        self.assertEqual(u.events[-1][0], 'reboot')

    def test_dry_run_writes_nothing(self):
        self.go(dry_run=True)
        self.no_unit_writes()

    def test_what_is_not_a_spot_is_refused(self):
        for lcm in ('lcm=1-st7701s_wsvga_dsi_vdo_cronos_glassa', 'lcm=1-other'):
            self.unit = FakeSpot(self.backups)
            self.unit.lcm = lcm
            self.refused('Echo Spot 1st gen only')
            self.no_unit_writes()
        self.unit = FakeSpot(self.backups)
        self.unit.product_ok = False
        self.refused('T5_PRODUCT="Echo Spot Linux"')
        self.no_unit_writes()

    def test_a_partition_without_techo5s_49_image_is_refused(self):
        newer = base.make_image(b'Linux version 4.19.1 (x@y) #1 SMP test' + b'\0' * 3000, 'techo5=linux')
        for img, text in ((LINEAGE, 'no techo5=linux'), (newer, 'not 4.9')):
            self.unit = FakeSpot(self.backups)
            self.unit.part = on_part(img)
            self.refused(text)
            self.no_unit_writes(img)

    def test_a_daemon_that_cannot_read_the_record_is_refused(self):
        self.write_rootfs(daemon=b'x' + inst.DAEMON_MARK)
        self.refused('no kernel rollback code')
        self.no_unit_writes()

    def test_the_show5s_rootfs_is_refused(self):
        self.write_rootfs(key='arm-cronos618')
        self.refused('not a rook 6.18 root filesystem')
        self.no_unit_writes()

    def test_missing_firmware_is_refused_before_the_slot(self):
        self.unit.fw_files = 2
        self.refused('BCM43569A2')
        self.assertNotIn(('slot618',), self.unit.events)
        self.assertEqual(self.unit.part, on_part(SPOT49))

    def test_a_record_that_does_not_read_back_stops_before_the_slot(self):
        def spoil(cmd):
            if cmd == 'cat ' + OWN:
                self.unit.fs[OWN] = b'junk\n'
        self.unit.on_exec = spoil
        self.refused('does not read back')
        self.assertNotIn(('slot618',), self.unit.events)
        self.assertEqual(self.unit.part, on_part(SPOT49))

    def test_a_record_that_is_lost_stops_the_flash(self):
        def lose(cmd):
            if cmd.startswith('cp ') and OWN in self.unit.fs:       # prev.img is being made: after the record
                del self.unit.fs[OWN]
        self.unit.on_exec = lose
        self.refused('could not go back to 4.9')
        self.assertEqual(self.unit.part, on_part(SPOT49))


class Parts(Base):
    def report(self):
        with open(os.path.join(self.backups, 'SER123', inst.PARTS_REPORT)) as f:
            return f.read()

    def test_the_tested_spot_only_gets_new_lines(self):
        self.go()
        self.assertNotIn('WARNING', self.out.getvalue())
        for w in ('hx8379c', 'evt', 'die 1 rev 12', 'tlv320aic32x4', 'goodix_touch', 'gc0312'):
            self.assertIn(w, self.report())
        self.assertIn('result: tested on 6.18', self.report())
        self.assertIn('install-spot618.py', self.report())

    def test_another_cpu_supply_stops(self):
        self.unit.dmesg[0] = 'DIE_ID = 1, DIE_REV = 9'
        msg = self.refused('not supported')
        self.assertIn('https://github.com/HuskerMinion/techo5-spot/issues', msg)
        self.no_unit_writes()

    def test_the_tested_revision_asks_nothing(self):
        with unittest.mock.patch.object(inst, 'interactive', lambda: False):
            self.go()
        self.assertNotIn('WARNING', self.out.getvalue())
        self.assertIn('board revision: evt - tested on 6.18', self.report())

    def test_another_glass_or_revision_is_built_not_tested(self):
        for attr, val in (('dmesg', [self.unit.dmesg[0], '[HX8379c] panel id 0']),
                          ('dmesg', [self.unit.dmesg[0], '[HX8379c] panel id 2']), ('dmesg', self.unit.dmesg[:1]),
                          ('revision', 'hvt'), ('revision', 'dvt'), ('revision', 'pvt'), ('revision', 'proto')):
            self.unit = FakeSpot(self.backups)
            setattr(self.unit, attr, val)
            with unittest.mock.patch.object(inst, 'interactive', lambda: False):
                self.refused('--untested-parts')
            self.no_unit_writes()
            self.assertIn('built, not tested', self.report())

    def test_the_glass_reported_working_asks_nothing(self):
        self.unit.dmesg = [self.unit.dmesg[0], '[HX8379c] panel id 1']
        with unittest.mock.patch.object(inst, 'interactive', lambda: False):
            self.go()
        self.assertNotIn('WARNING', self.out.getvalue())
        self.assertIn('screen glass: panel id 1 - tested on 6.18', self.report())

    def test_the_glass_id_on_the_command_line_counts_before_the_log(self):
        self.unit.dmesg = self.unit.dmesg[:1]
        self.unit.cmdline_extra = 'nt35521_id=3'
        self.go()
        self.assertIn('screen glass: panel id 3 - tested', self.report())
        self.unit = FakeSpot(self.backups)
        self.unit.cmdline_extra = 'nt35521_id=2'
        self.unit.dmesg = self.unit.dmesg[:1]                        # no line in the log to differ from
        with unittest.mock.patch.object(inst, 'interactive', lambda: False):
            self.refused('--untested-parts')
        self.assertIn('screen glass: panel id 2 - built, not tested', self.report())

    def test_a_glass_id_the_command_line_and_the_log_disagree_on_is_not_tested(self):
        for cmdline, log in ((3, 1), (1, 3)):
            self.unit = FakeSpot(self.backups)
            self.unit.cmdline_extra = 'nt35521_id=%d' % cmdline
            self.unit.dmesg = [self.unit.dmesg[0], '[HX8379c] panel id %d' % log]
            with unittest.mock.patch.object(inst, 'interactive', lambda: False):
                self.refused('--untested-parts')
            self.no_unit_writes()
            self.assertIn('screen glass: panel id %d on the command line, %d in the log - built, not tested'
                          % (cmdline, log), self.report())
        # A kept copy of an earlier start's log is not this start's: the command line counts.
        self.unit = FakeSpot(self.backups)
        self.unit.cmdline_extra = 'nt35521_id=3'
        self.unit.dmesg, self.unit.saved_log = self.unit.dmesg[:1], ['[HX8379c] panel id 1']
        self.go()
        self.assertIn('screen glass: panel id 3 - tested', self.report())

    def test_a_spot_refusal_and_warning_link_the_spots_issues(self):
        self.unit.dmesg[0] = 'DIE_ID = 1, DIE_REV = 9'
        msg = self.refused('not supported')
        for w in ('can damage the Echo', 'https://github.com/HuskerMinion/techo5-spot/issues/new?'):
            self.assertIn(w, msg)
        self.unit = FakeSpot(self.backups)
        self.unit.revision = 'hvt'
        self.go(untested_parts=True)
        out = self.out.getvalue()
        for w in ('What could go wrong', 'nothing is erased', 'good or bad', 'techo5-spot/issues/new?'):
            self.assertIn(w, out)
        url = urllib.parse.unquote(inst.issue_url(self.inst()))
        self.assertIn('install-spot618.py', url)
        self.assertIn('Echo Spot', url)

    def test_the_spot_guide_says_what_to_do(self):
        with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), '..', 'docs', 'spot-618.md'), encoding='utf-8') as f:
            part = f.read().split("## If your hardware isn't supported yet", 1)[1].split('\n## ', 1)[0]
        for w in ('Tested', 'Built, not tested', 'Not supported', '--dry-run', 'UNTESTED', '--untested-parts',
                  'restore --to-4.9', 'parts-report.txt', 'https://github.com/HuskerMinion/techo5-spot/issues/new'):
            self.assertIn(w, part)

    def test_the_show5s_parts_are_not_the_spots(self):
        self.unit.i2c['2-0018'] = 'max98396'
        self.refused('not supported')
        self.no_unit_writes()

    def test_the_table_has_every_revision_of_the_6_18_kernel(self):
        t = {p.key: p.table for p in ROOK.hardware}
        dts = os.path.join(inst.KERNEL_DIR, 'dts')
        revs = {re.search(r'version = "(\w+)";', open(os.path.join(dts, n)).read()).group(1)
                for n in os.listdir(dts) if n.startswith('mt8163-amazon-rook') and n.endswith('.dts')}
        self.assertEqual(set(t['revision']), revs)


class Choice(Base):
    def test_the_question_never_names_the_show5s_command(self):
        # A Spot back on 4.9 by choice, both 6.18 slots still there.
        u = self.unit
        u.fs[inst.KDIR + '/chose-4.9'] = b''
        for f in ('/sbin/init', '/' + ROOK.slot_boot, '/' + ROOK.slot_boot + '.sha256', '/etc/techo5/kernel-release'):
            u.fs[inst.SLOT + f] = b'x'
        u.fs[inst.SLOT + '.state'] = b'good'
        u.fs['%s/%s' % (inst.FWDIR, base.FW_NAME)] = base.FW
        self.assertEqual(self.inst().slot_still_there(), '618')         # so only the table keeps the command out
        self.go(dry_run=True)
        self.assertIn('This unit chose 4.9 before', self.out.getvalue())
        self.assertNotIn('--to-6.18', self.out.getvalue())
        self.go(choose_618=True)
        self.assertNotIn(inst.KDIR + '/chose-4.9', u.fs)


class Abort(Base):
    def stopped_after_flash(self):
        self.go()
        self.unit.rebooted = False
        self.unit.events = []

    def test_abort_puts_the_recorded_49_back(self):
        self.stopped_after_flash()
        self.go(abort=True)
        self.assertEqual(self.unit.head_sha(len(SPOT49)), sha(SPOT49))
        self.assertNotIn(inst.KDIR + '/state', self.unit.fs)

    def test_abort_uses_this_computers_copy_when_the_units_is_damaged(self):
        self.stopped_after_flash()
        self.unit.fs[inst.WAY_BACK] = b'damaged'
        self.unit.fs[OWN] = b'junk\n'
        self.go(abort=True)
        self.assertEqual(self.unit.head_sha(len(SPOT49)), sha(SPOT49))

    def test_abort_writes_nothing_without_a_record(self):
        self.stopped_after_flash()
        del self.unit.fs[OWN]
        os.remove(os.path.join(self.backups, 'SER123', inst.OWN_49))
        before = bytes(self.unit.part)
        self.refused('not a pinned 4.9 image', abort=True)
        self.assertEqual(bytes(self.unit.part), before)
        self.assertIn(inst.KDIR + '/state', self.unit.fs)

    def test_abort_refuses_what_is_not_a_spot(self):
        self.stopped_after_flash()
        self.unit.product_ok = False
        before = bytes(self.unit.part)
        self.refused('T5_PRODUCT="Echo Spot Linux"', abort=True)
        self.assertEqual(bytes(self.unit.part), before)

    def test_the_commands_it_prints_are_the_spots(self):
        self.assertIn('tools/install-spot618.py', self.inst().abort_command())


class Table(unittest.TestCase):
    def test_the_table_agrees_with_the_code_it_names(self):
        with open(os.path.join(HERE, '..', 'echod', 'internal', 'update', 'kernel', 'image.go')) as f:
            self.assertIn('unit49File = "%s"' % inst.OWN_49, f.read())
        self.assertIn(ROOK.fpga_name, inst.Install.load_known_fpga(unittest.mock.Mock(board=ROOK)))
        self.assertTrue(os.path.isfile(os.path.join(inst.KERNEL_DIR, ROOK.baseline)))
        with open(os.path.join(inst.KERNEL_DIR, 'install-fpga-fw.sh')) as f:
            self.assertRegex(f.read(), r'rook\)\n\tNAME=' + re.escape(ROOK.fpga_name))
        with open(os.path.join(HERE, 'linux', 'rook618', 'overlay', 'etc', 'techo5', 'device.conf')) as f:
            self.assertIn('T5_ROOTFS_KEY=%s\n' % ROOK.rootfs_key, f.read())

    def test_check_boot_is_asked_about_a_spot(self):
        with unittest.mock.patch.object(inst.subprocess, 'run', return_value=unittest.mock.Mock(returncode=0, stdout=b'')) as run:
            inst.Install.check_boot(unittest.mock.Mock(board=ROOK), 'x.img')
        args = run.call_args[0][0]
        self.assertEqual(args[args.index('--board') + 1], 'rook')
        self.assertTrue(args[args.index('--baseline') + 1].endswith('hardening-baseline-rook-llvm.json'))

    def test_wifi_count_wants_one_of_each_kind(self):
        both = ['BCM43569A2_a.hcd', 'BCM43569A2_b.hcd']
        for files, want in ((['bcm43569a2-firmware.bin', 'bcm43569a2.nvm'] + both, '3'),
                            (['bcm43569a2-firmware.bin'] + both, '2'), (['bcm43569a2.nvm'] + both, '2'),
                            (['bcm43569a2-firmware.bin', 'bcm43569a2.nvm'], '2'), ([], '0')):
            with self.subTest(files=files), tempfile.TemporaryDirectory() as d:
                for f in files:
                    open(os.path.join(d, f), 'w').close()
                out = subprocess.run(['sh', '-c', ROOK.wifi_count.replace(spot.FW, d)], stdout=subprocess.PIPE)
                self.assertEqual(out.stdout.decode().strip(), want)

    def test_help_and_arguments(self):
        with contextlib.redirect_stdout(base.io.StringIO()) as out, self.assertRaises(SystemExit):
            spot.shared.main(['--help'], ROOK, spot.__doc__)
        self.assertIn('Move an Echo Spot 1st gen', out.getvalue())
        self.assertNotIn('Show 5', out.getvalue())


def load_tests(loader, tests, pattern):
    """Only this file's cases: the imported module's run with their own file."""
    suite = unittest.TestSuite()
    for case in (Install, Parts, Choice, Abort, Table):
        suite.addTests(loader.loadTestsFromTestCase(case))
    return suite


if __name__ == '__main__':
    unittest.main()
