#!/usr/bin/env python3
"""Offline tests for install-crown618.py: no unit, no network, no ssh.

    python3 -m unittest tools/test_install_crown618.py

The steps are install-cronos618.py's and are tested with it, the parts of the root filesystem with
install-checkers618.py. Here the same simulated unit answers as a 1st gen Echo Show 8, for what its table changes.
"""
import importlib.util
import os
import re
import sys
import unittest
import unittest.mock

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import test_install_checkers618 as show5  # noqa: E402

base, inst, sha = show5.base, show5.inst, show5.sha
spec = importlib.util.spec_from_file_location('install_crown618', os.path.join(HERE, 'install-crown618.py'))
crown = importlib.util.module_from_spec(spec)
spec.loader.exec_module(crown)
crown.shared = inst                     # one copy of the shared code: the one the fakes and patches know
CROWN = inst.CROWN
SHOW49 = show5.SHOW49
LCM = 'lcm=1-jd936x_wxga_dsi_vdo_crown_st_kd_inx'


class FakeShow8(show5.FakeShow):
    def __init__(self, backups):
        super().__init__(backups)
        self.lcm = LCM
        self.revision = 'pvt'
        self.compat = 'amzn,crown-pvt amzn,crown-pvt '  # as a real unit says it on 4.9: no chip name
        self.i2c = {'0-0018': 'tlv320aic3101', '0-0019': 'dummy', '0-0021': 'camera_sub', '0-002e': 'camera_main',
                    '0-003e': 'I2C_LCD_BIAS', '0-0044': 'alsps', '1-0060': 'sym827-regulator', '2-001b': 'rt5616',
                    '2-0038': 'fts'}

    def dispatch(self, cmd, data, stdout):
        if cmd.startswith('cat /proc/device-tree/compatible'):
            return 0, self.compat
        if cmd.startswith('sh /run/install-fpga-fw.sh'):
            if not cmd.startswith('sh /run/install-fpga-fw.sh --board crown /run/'):
                raise AssertionError('install-fpga-fw.sh ran without --board crown: %s' % cmd)
            cmd = cmd.replace('--board crown ', '--board checkers ')
        return super().dispatch(cmd, data, stdout)


class Base(show5.Base):
    def setUp(self):
        super().setUp()
        self.unit = FakeShow8(self.backups)

    def write_rootfs(self, daemon=None, key='arm-crown618', conf=None, **kw):
        if conf is None:
            conf = 'T5_BOARD=crown618\nT5_ROOTFS_KEY=%s\nKERNEL_UPDATE=1\nRTC_GUARD=1\nVENDOR_VDEC_STORE=1\n' % key
        replace = {CROWN.slot_boot: base.IMG618,
                   CROWN.slot_boot + '.sha256': (sha(base.IMG618) + '  boot-crown.img\n').encode()}
        replace.update(kw.pop('replace', None) or {})
        drop = tuple(kw.pop('drop', ())) + (inst.CHECKERS.slot_boot, inst.CHECKERS.slot_boot + '.sha256')
        super().write_rootfs(daemon=daemon or b'x unit-4.9.sha256 arm-crown618 x', key=key, conf=conf, drop=drop,
                             replace=replace, **kw)

    def inst(self, board=CROWN, **kw):
        kw.setdefault('untested_parts', True)  # LCM's glass is not one a real unit has shown on 6.18
        return super().inst(board=board, **kw)


class Parts(Base):
    def test_only_what_ran_on_a_real_unit_is_called_tested(self):
        tested = {p.key: [w for w, r in p.table.items() if r == inst.TESTED] for p in CROWN.hardware}
        self.assertEqual(tested, {
            'panel': ['jd936x_wxga_dsi_vdo_crown_st_inx', 'jd936x_wxga_dsi_vdo_crown_st_kd_hsd',
                      'ili9881c_wxga_dsi_vdo_crown_boe'], 'revision': ['pvt'], 'cpu': ['die 1 rev 12'], 'amp': ['rt5616'],
            'mic': ['tlv320aic3101 + tlv320aic3101'], 'light': ['alsps'], 'touch': ['fts'], 'camera': ['ov9734']})
        self.assertEqual({r for p in CROWN.hardware for r in p.table.values()}, {inst.TESTED, inst.BUILT})
        self.refused('--untested-parts', untested_parts=False)      # another glass still asks
        self.no_unit_writes()

    def test_a_unit_of_tested_parts_is_not_asked(self):
        for glass in ('ili9881c_wxga_dsi_vdo_crown_boe', 'jd936x_wxga_dsi_vdo_crown_st_inx',
                      'jd936x_wxga_dsi_vdo_crown_st_kd_hsd'):
            with self.subTest(glass):
                self.unit = FakeShow8(self.backups)
                self.unit.lcm = 'lcm=1-' + glass
                self.go(untested_parts=False)
                self.assertEqual(self.unit.head_sha(len(base.IMG618)), sha(base.IMG618))

    def test_the_table_has_every_revision_and_glass_of_the_6_18_kernel(self):
        t = {p.key: p.table for p in CROWN.hardware}
        dts = os.path.join(inst.KERNEL_DIR, 'dts')
        revs = {re.search(r'version = "(\w+)";', open(os.path.join(dts, n)).read()).group(1)
                for n in os.listdir(dts) if n.startswith('mt8163-amazon-crown') and n.endswith('.dts')}
        self.assertEqual(set(t['revision']), revs)
        patches = os.path.join(inst.KERNEL_DIR, 'patches')
        found = set()
        for n in os.listdir(patches):
            with open(os.path.join(patches, n)) as f:
                found |= set(re.findall(r'"((?:jd936x|ili9881c)_wxga_dsi_vdo_crown_\w+)"', f.read()))
        self.assertEqual(set(t['panel']), found)

    def test_another_chip_glass_or_a_missing_microphone_converter_stops(self):
        for place, chip in (('2-001b', 'max98396'), ('2-0038', 'gt9xx'), ('0-0019', None), ('0-0019', 'max98396'),
                            ('0-0018', None), ('0-0018', 'dummy'), ('0-002e', None)):
            with self.subTest(place):
                self.unit = FakeShow8(self.backups)
                if chip:
                    self.unit.i2c[place] = chip
                else:
                    del self.unit.i2c[place]
                self.refused()
                self.no_unit_writes()
        self.unit = FakeShow8(self.backups)
        self.unit.lcm = 'lcm=1-jd936x_wxga_dsi_vdo_crown_st_other'
        self.refused('not supported')
        self.no_unit_writes()


class Compatible(Base):
    def test_another_board_stops(self):
        for words in ('amzn,checkers-pvt ',
                      'amzn,crown ', 'amzn,crownx-pvt ', 'xamzn,crown-pvt ', 'amazon,other mediatek,mt8173 ', ''):
            with self.subTest(words):
                self.unit = FakeShow8(self.backups)
                self.unit.compat = words
                self.refused('this is not an Echo Show 8 1st gen')
                self.no_unit_writes()

    def test_the_other_boards_still_need_the_chip_name(self):
        for b in (inst.CRONOS, inst.CHECKERS):
            self.assertTrue(b.compat_ok('mediatek,mt8163'))
            self.assertFalse(b.compat_ok('amzn,crown-pvt'))


class Install(Base):
    def test_install_and_abort(self):
        self.go()
        u = self.unit
        self.assertEqual(u.head_sha(len(base.IMG618)), sha(base.IMG618))
        self.assertEqual(u.fs[inst.WAY_BACK], SHOW49)
        self.assertEqual(u.fs[show5.OWN], (sha(SHOW49) + '\n').encode())
        u.rebooted = False
        self.go(abort=True)
        self.assertEqual(u.head_sha(len(SHOW49)), sha(SHOW49))
        self.assertNotIn(inst.KDIR + '/state', u.fs)

    def test_dry_run_writes_nothing(self):
        self.go(dry_run=True)
        self.no_unit_writes()

    def test_what_is_not_a_1st_gen_show8_is_refused(self):
        for lcm in (show5.LCM, show5.CRONOS_LCM, show5.SPOT_LCM, 'lcm=1-other', 'lcm=1-x_crown_y_checkers_'):
            with self.subTest(lcm):
                self.unit = FakeShow8(self.backups)
                self.unit.lcm = lcm
                self.refused('Echo Show 8 1st gen only')
                self.no_unit_writes()

    def test_other_boards_root_filesystems_are_refused(self):
        for key in ('arm-checkers618', 'arm-cronos618', 'arm-rook618', 'arm'):
            with self.subTest(key):
                self.write_rootfs(key=key)
                self.refused('not a crown 6.18 root filesystem')
                self.no_unit_writes()

    def test_a_root_filesystem_without_any_of_its_parts_is_refused(self):
        for part in CROWN.parts + tuple(show5.MODULES):
            with self.subTest(part):
                self.write_rootfs(drop=(part,))
                self.assertIn(part, self.refused())
                self.no_unit_writes()

    def test_a_daemon_that_does_not_know_the_board_is_refused(self):
        self.write_rootfs(daemon=b'x unit-4.9.sha256 arm-checkers618 x')
        self.refused('no kernel rollback code')
        self.no_unit_writes()

    def test_the_other_installers_refuse_a_show8_and_its_files(self):
        for board in (inst.CHECKERS, inst.CRONOS, show5.ROOK):
            # A real unit's device tree is refused first; the panel would stop one that named the chip.
            for assets, compat, why in ((True, None, 'not mediatek,mt8163: this is not an %s' % board.name),
                                        (True, 'mediatek,mt8163 ', 'not a %s panel' % board.key),
                                        (False, None, 'not a %s 6.18 root filesystem' % board.key)):
                with self.subTest(board=board.key, why=why):
                    self.unit = FakeShow8(self.backups)
                    self.unit.compat = compat or self.unit.compat
                    i = self.inst(board=board)
                    skip = unittest.mock.patch.object(i, 'resolve_assets') if assets else unittest.mock.patch('sys.stderr')
                    with self.assertRaises(base.Fail) as cm, skip, unittest.mock.patch('sys.stdout'):
                        i.go()
                    self.assertIn(why, str(cm.exception))
                    self.no_unit_writes()


class Table(unittest.TestCase):
    def test_the_table_agrees_with_the_code_it_names(self):
        fpga = inst.Install.load_known_fpga(unittest.mock.Mock(board=CROWN))
        self.assertEqual(fpga[:2], ('i2s_to_spi_6ch_v183.bin', 30964))
        self.assertTrue(os.path.isfile(os.path.join(inst.KERNEL_DIR, CROWN.baseline)))
        with open(os.path.join(HERE, 'linux', 'crown618', 'overlay', 'etc', 'techo5', 'device.conf')) as f:
            conf = f.read().split('\n')
        for line in ('T5_ROOTFS_KEY=' + CROWN.rootfs_key, 'KERNEL_UPDATE=1') + CROWN.conf_lines:
            self.assertIn(line, conf)

    def test_the_way_back_is_told(self):
        self.assertIs(crown.RESCUE_PROVEN, True)
        with open(os.path.join(HERE, '..', 'docs', 'install.md')) as f:
            guide = f.read()
        self.assertEqual(guide.count('<a id="crown-618-rescue"></a>'), 1)
        for text in (crown.__doc__, CROWN.rescue):
            self.assertIn('docs/install.md#crown-618-rescue', text)
            self.assertNotIn('proven', text.lower())
            self.assertNotIn('checkers-618', text)
        self.assertIn('volume-down button alone', CROWN.rescue)
        section = guide.split('<a id="crown-618-rescue"></a>')[1].split('\n## ')[0]
        for text in ('**Volume Down** alone', '**Volume Up** alone', '10 seconds', '--abort', 'tools/install-crown618.py',
                     'of=/dev/block/%s ' % inst.BOOT_PART):
            self.assertIn(text, section)
        self.assertNotIn('checkers', section)
        for text in (section, CROWN.rescue):        # the whole partition is what was tried with fastboot
            self.assertIn('fastboot flash boot backups/<serial>/boot-p9-full.img', ' '.join(text.split()))
            self.assertNotIn('way-back-4.9.img', text)

    @unittest.mock.patch.object(crown, 'RESCUE_PROVEN', False)
    def test_only_a_dry_run_where_the_way_back_is_not_proven(self):
        for extra in ([], ['--yes'], ['--abort'], ['--finish-choice']):
            with self.subTest(extra), unittest.mock.patch.object(crown.shared, 'main') as main:
                with self.assertRaises(base.Fail):
                    crown.main(['--host', 'nohost.invalid'] + extra)
                main.assert_not_called()
        with unittest.mock.patch.object(crown.shared, 'main') as main:
            crown.main(['--host', 'nohost.invalid', '--dry-run'])
        self.assertIs(main.call_args[0][1], CROWN)

    def test_a_real_run_goes_on(self):
        with unittest.mock.patch.object(crown.shared, 'main') as main:
            crown.main(['--host', 'nohost.invalid'])
        self.assertIs(main.call_args[0][1], CROWN)


if __name__ == '__main__':
    unittest.main()
