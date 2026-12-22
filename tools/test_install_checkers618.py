#!/usr/bin/env python3
"""Offline tests for install-checkers618.py: no unit, no network, no ssh.

    python3 -m unittest tools/test_install_checkers618.py

The steps are install-cronos618.py's and are tested with it. Here the same simulated unit answers as a 1st gen Echo
Show 5, for what its table changes: the board check, its own 4.9 image, the parts its files must carry, the FPGA
program. And each installer is shown to refuse the other boards.
"""
import importlib.util
import os
import re
import sys
import unittest
import unittest.mock

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import test_install_cronos618 as base  # noqa: E402
import test_install_spot618 as spot_base  # noqa: E402

inst = base.inst
spec = importlib.util.spec_from_file_location('install_checkers618', os.path.join(HERE, 'install-checkers618.py'))
checkers = importlib.util.module_from_spec(spec)
spec.loader.exec_module(checkers)
checkers.shared = inst                  # one copy of the shared code: the one the fakes and patches know
CHECKERS = inst.CHECKERS
ROOK = spot_base.ROOK
sha = base.sha
OWN = inst.KDIR + '/' + inst.OWN_49
KERNEL49 = b'Linux version 4.9.337 (x@y) #1 SMP PREEMPT test' + b'\0' * 3000
SHOW49 = base.make_image(KERNEL49, 'bootopt=64S3,32N2,64N2 buildvariant=userdebug techo5=linux')
LCM = 'lcm=1-st7701s_wsvga_dsi_vdo_checkers_st_kd_hsd'
CRONOS_LCM = 'lcm=1-st7701s_wsvga_dsi_vdo_cronos_glassa'
CROWN_LCM = 'lcm=1-jd9365_wxga_dsi_vdo_crown'
SPOT_LCM = 'lcm=1-hx8379c_wvga_dsi_vdo'
KREL = '6.18.5'
MODULES = ['lib/modules/%s/extra/%s' % (KREL, n) for n in ('btmtk.ko', 'btmtksdio.ko', 'mtk-vcodec-legacy.ko')]


def on_part(img):
    return bytearray(img + b'\0' * (base.PART - len(img)))


class FakeShow(base.FakeUnit):
    def __init__(self, backups):
        super().__init__(backups)
        self.lcm = LCM
        self.part = on_part(SHOW49)

    def dispatch(self, cmd, data, stdout):
        if cmd.startswith('cat /proc/device-tree/compatible'):
            return 0, 'amazon,checkers mediatek,mt8163 '
        if cmd.startswith('sh /run/install-fpga-fw.sh'):
            if not cmd.startswith('sh /run/install-fpga-fw.sh --board checkers /run/'):
                raise AssertionError('install-fpga-fw.sh ran without --board checkers: %s' % cmd)
            cmd = cmd.replace('--board checkers ', '')
        return super().dispatch(cmd, data, stdout)


class Base(base.Base):
    def setUp(self):
        super().setUp()
        self.unit = FakeShow(self.backups)
        self.write_rootfs()

    def write_rootfs(self, daemon=None, key='arm-checkers618', conf=None, drop=()):
        img = base.IMG618
        if conf is None:
            conf = 'T5_BOARD=checkers618\nT5_ROOTFS_KEY=%s\nKERNEL_UPDATE=1\nRTC_GUARD=1\nVENDOR_VDEC_STORE=1\n' % key
        extra = {'etc/techo5/device.conf': conf.encode(), CHECKERS.slot_boot: img,
                 CHECKERS.slot_boot + '.sha256': (sha(img) + '  boot-checkers.img\n').encode()}
        extra.update({n: b'ko' for n in MODULES})
        extra.update({n: b'bin' for n in CHECKERS.parts})
        for n in drop:
            extra.pop(n, None)
        base.make_rootfs(self.rootfs, carried=False, daemon=daemon or b'x unit-4.9.sha256 arm-checkers618 x',
                         drop=drop, extra=extra)

    def inst(self, board=CHECKERS, **kw):
        def sleep(n):
            self.clock[0] += n
        return inst.Install(self.args(**kw), self.unit, sleep=sleep, clock=lambda: self.clock[0], board=board)

    def no_unit_writes(self, part=SHOW49):
        self.assertEqual(self.unit.events, [], 'the unit was written')
        self.assertEqual(self.unit.part, on_part(part))


class Install(Base):
    def test_install_keeps_and_records_the_shows_own_49(self):
        self.go()
        u = self.unit
        self.assertEqual(u.head_sha(len(base.IMG618)), sha(base.IMG618))
        self.assertEqual(u.fs[inst.WAY_BACK], SHOW49)
        self.assertEqual(u.fs[inst.KDIR + '/prev.img'], SHOW49)
        self.assertEqual(u.fs[OWN], (sha(SHOW49) + '\n').encode())
        self.assertEqual(u.events[-1][0], 'reboot')

    def test_dry_run_writes_nothing(self):
        self.go(dry_run=True)
        self.no_unit_writes()

    def test_abort_puts_the_recorded_49_back(self):
        self.go()
        self.unit.rebooted = False
        self.go(abort=True)
        self.assertEqual(self.unit.head_sha(len(SHOW49)), sha(SHOW49))
        self.assertNotIn(inst.KDIR + '/state', self.unit.fs)

    def test_what_is_not_a_1st_gen_show5_is_refused(self):
        for lcm in (CRONOS_LCM, CROWN_LCM, SPOT_LCM, 'lcm=1-other', 'lcm=1-x_checkers_y_cronos_'):
            with self.subTest(lcm):
                self.unit = FakeShow(self.backups)
                self.unit.lcm = lcm
                self.refused('Echo Show 5 1st gen only')
                self.no_unit_writes()

    def test_abort_refuses_another_board(self):
        self.go()
        self.unit.rebooted = False
        self.unit.lcm = CRONOS_LCM
        before = bytes(self.unit.part)
        self.refused('not a checkers', abort=True)
        self.assertEqual(bytes(self.unit.part), before)

    def test_other_boards_root_filesystems_are_refused(self):
        for key in ('arm-cronos618', 'arm-rook618', 'arm'):
            self.write_rootfs(key=key)
            self.refused('not a checkers 6.18 root filesystem')
            self.no_unit_writes()
        self.write_rootfs(conf='T5_BOARD=cronos618\nT5_ROOTFS_KEY=arm-checkers618\nKERNEL_UPDATE=1\n'
                               'RTC_GUARD=1\nVENDOR_VDEC_STORE=1\n')
        self.refused('T5_BOARD=checkers618 is missing')
        self.no_unit_writes()

    def test_a_root_filesystem_without_any_of_its_parts_is_refused(self):
        for part in CHECKERS.parts + tuple(MODULES):
            with self.subTest(part):
                self.write_rootfs(drop=(part,))
                self.assertIn(part, self.refused())
                self.no_unit_writes()

    def test_a_daemon_that_does_not_know_the_board_is_refused(self):
        for daemon in (b'x unit-4.9.sha256 x', b'x arm-checkers618 x', b'x' + inst.DAEMON_MARK):
            self.write_rootfs(daemon=daemon)
            self.refused('no kernel rollback code')
            self.no_unit_writes()


class TheOtherInstallersRefuseIt(Base):
    """A 1st gen Show 5 and its files, given to the 2nd gen's installer and to the Spot's."""

    def test_the_unit(self):
        for board, text in ((inst.CRONOS, 'not a cronos panel'), (ROOK, 'not a rook panel')):
            with self.subTest(board.key):
                self.unit = FakeShow(self.backups)
                i = self.inst(board=board)
                with self.assertRaises(base.Fail) as cm, unittest.mock.patch.object(i, 'resolve_assets'), \
                        unittest.mock.patch('sys.stdout'):
                    i.go()
                self.assertIn(text, str(cm.exception))
                self.no_unit_writes()

    def test_the_files(self):
        for board in (inst.CRONOS, ROOK):
            with self.subTest(board.key):
                i = self.inst(board=board)
                with self.assertRaises(base.Fail) as cm, unittest.mock.patch('sys.stdout'):
                    i.go()
                self.assertIn('not a %s 6.18 root filesystem' % board.key, str(cm.exception))
                self.no_unit_writes()


class Table(unittest.TestCase):
    def test_the_table_agrees_with_the_code_it_names(self):
        fpga = inst.Install.load_known_fpga(unittest.mock.Mock(board=CHECKERS))
        self.assertEqual(fpga[:2], ('i2s_to_spi_4ch_v193.bin', 30961))
        self.assertTrue(os.path.isfile(os.path.join(inst.KERNEL_DIR, CHECKERS.baseline)))
        self.assertEqual(CHECKERS.boot_name, 'boot-checkers.img')
        with open(os.path.join(inst.KERNEL_DIR, 'install-fpga-fw.sh')) as f:
            self.assertRegex(f.read(), r'checkers\)\n\tNAME=' + re.escape(CHECKERS.fpga_name))
        with open(os.path.join(HERE, 'linux', 'checkers618', 'overlay', 'etc', 'techo5', 'device.conf')) as f:
            conf = f.read().split('\n')
        for line in ('T5_ROOTFS_KEY=' + CHECKERS.rootfs_key, 'KERNEL_UPDATE=1') + CHECKERS.conf_lines:
            self.assertIn(line, conf)

    def test_every_part_is_one_the_image_build_looks_for(self):
        with open(os.path.join(HERE, 'linux', 'deploy-rootfs.sh')) as f:
            check = f.read()
        check = check[check.index('t5_checkers_parts() {'):check.index('[ -n "$HOST" ] || [ -n "$KEEP" ]')]
        for part in CHECKERS.parts:
            self.assertRegex(check, r'[{,/ ]%s[},\s]' % re.escape(part.rsplit('/', 1)[1]))

    def test_cronos_is_as_it_was(self):
        c = inst.CRONOS
        self.assertEqual((c.parts, c.conf_lines, c.daemon_mark), ((), (), inst.DAEMON_MARK))
        self.assertEqual(c.rescue, inst.rescue_text('docs/install.md#cronos-618-rescue'))
        self.assertEqual(ROOK.rescue, inst.rescue_text(ROOK.rescue_link))
        self.assertEqual((ROOK.parts, ROOK.conf_lines), ((), ()))

    def test_the_rescue_text_claims_no_buttons(self):
        self.assertIn('not been proven', CHECKERS.rescue)
        self.assertNotIn('volume', CHECKERS.rescue.lower())

    def test_check_boot_is_asked_about_checkers(self):
        with unittest.mock.patch.object(inst.subprocess, 'run', return_value=unittest.mock.Mock(returncode=0, stdout=b'')) as run:
            inst.Install.check_boot(unittest.mock.Mock(board=CHECKERS), 'x.img')
        args = run.call_args[0][0]
        self.assertEqual(args[args.index('--board') + 1], 'checkers')
        self.assertTrue(args[args.index('--baseline') + 1].endswith('hardening-baseline-checkers-llvm.json'))

    def test_main_uses_the_checkers_table(self):
        with unittest.mock.patch.object(checkers.shared, 'main') as main:
            checkers.main(['--host', 'nohost.invalid'])
        self.assertIs(main.call_args[0][1], CHECKERS)


if __name__ == '__main__':
    unittest.main()
