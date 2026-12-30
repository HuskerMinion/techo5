#!/usr/bin/env python3
"""Move an Echo Show 5 2nd gen (board "cronos") from TECHO5 on Linux 4.9 to TECHO5 on Linux 6.18.

    python3 tools/install-cronos618.py --host 198.51.100.7 --ssh-key ~/.ssh/techo5 --dry-run
    python3 tools/install-cronos618.py --host 198.51.100.7 --ssh-key ~/.ssh/techo5
    python3 tools/install-cronos618.py --host 198.51.100.7 --ssh-key ~/.ssh/techo5 --abort

The unit must already run TECHO5 on its 4.9 kernel (installed with install-show.py), with SSH switched on
(install-show.py --ssh-key) so that this computer can reach it as root with that key. Nothing is erased:
the 4.9 system stays on its slots a and b, and the 6.18 system goes into a third slot, 618.

Hardware parts: before anything is written, also in a dry run, the screen, CPU supply, speaker amp, microphone
ADC, light sensor, camera, touch chip and board revision are read from the running 4.9 system and shown. Parts
tested on 6.18 go on. A part 6.18 has but no real unit has run asks for a typed UNTESTED. A part 6.18 does not
support stops the run, and the unit stays on 4.9; the CPU supply is never tried. Its version is read from the
kernel log, which keeps the line only for a while after a start (run this soon after a restart if it is missing);
a real run keeps what it read in the unit's backup folder, tied to the eMMC id. Refusals and warnings carry a
link that opens a new issue. A real run saves backups/<serial>/parts-report.txt, without
serials, addresses or names.

What it does, each step checked before the next, and refusing with a plain message on any mismatch:

  1. checks   the unit is a cronos on 4.9, running TECHO5 from slot a or b, nothing on trial, SSH as
              root works, the boot partition is the one by name, /store is read-only, there is room on
              /store and /data; the 6.18 boot image (techo5-boot-cronos618-<version>.img) and root
              filesystem (techo5-rootfs-cronos618-<version>.tar.gz, manifest key arm-cronos618) are the
              release's, checked against its signed manifest, or
              your own with --boot-image/--boot-sha256 and --rootfs/--rootfs-sha256; the boot image
              passes tools/linux/mt8163/kernel/check-boot.py --board cronos --system
  2. backup   the boot partition is read to backups/<serial>/ on this computer, and must be a 4.9
              TECHO5 boot image this installer knows by its SHA-256 (any other is refused: it could not
              be put back by the rollback). The 4.9 image is also kept on the unit as
              /data/techo5-linux/kernel/way-back-4.9.img and read back: the partition, this computer's
              copy and the unit's copy all agree before anything else is written
  3. vendor   the unit's own speaker tuning and Wi-Fi firmware in /store/vendor are checked (install-show.py
              put them there; 6.18 reads them from the same place). Nothing is written: a unit without
              them is refused, since 6.18 would play untuned and have no Wi-Fi
  4. fpga     the microphone FPGA program is cut out of the unit's own 4.9 boot image on this computer
              (extract_fpga.py) and stored in /data/techo5-linux/fw/ (install-fpga-fw.sh), each time
              checked against its pinned length and SHA-256. It is Amazon's, comes from your own unit
              and is never part of a TECHO5 release
  5. slot     the 6.18 root filesystem is unpacked into /store/slots/618 and marked good. Slots a and
              b and /store/active are not touched (their records are compared before and after)
  6. seed     the kernel trial state (3 tries) and the 4.9 image to go back to, as the daemon's kernel
              package keeps them
  7. flash    the 6.18 boot image is written to the boot partition and read back (the only partition ever
              written); a failed write puts the verified 4.9 image back by itself
  8. reboot   a plain reboot, then a wait (bounded) for 6.18 to answer
  9. check    kernel 6.18, slot 618, the daemon, the FPGA and the trial state

The new kernel is on trial. It commits as good after about 5 minutes of a healthy run (daemon up,
hardware found, a network route). A boot that gets as far as starting the system but never settles is
counted, and after three tries the 4.9 image is put back by itself. A boot that hangs or loops BEFORE the
system runs (a dark or restarting screen) is not counted and will not fix itself: use the rescue below.

--dry-run runs every read-only check, reads the boot partition into a temporary folder to check it, and
prints what would be written. Nothing is written on the unit or in backups/.

Ways back, strongest last:
  * not yet rebooted, or 6.18 never started and 4.9 answers:  python3 tools/install-cronos618.py
    --host ... --abort (on 4.9: the verified 4.9 image back into the boot partition, the kernel trial removed)
  * 6.18 runs and you want 4.9:  on the unit, techo5 tools kernel restore --to-4.9 (it restarts by itself)
  * rebooting to recovery from 6.18 is a plain reboot (it does not need any key combination)
  * 6.18 does not answer at all (dark screen, restarting over and over): it will not fix itself. Use the
    rescue in docs/install.md#cronos-618-rescue. In short: connect the micro-USB cable to the computer
    first, unplug the power, hold the volume-down button alone and plug the power back in, holding it until
    the screen shows FASTBOOT mode (`fastboot getvar product` says CRONOS); then
    `fastboot flash boot backups/<serial>/way-back-4.9.img` and `fastboot continue` (not `fastboot
    reboot`, which comes back to fastboot here; backups/<serial>/boot-p9-full.img, the whole 16 MiB, is the
    fallback); then run --abort on 4.9.
  * last resort: the unlock's own recovery, as in docs/install.md.

Never written: MISC, recovery, lk, expdb, swdl, slots a and b, /store/active. Only the boot partition, the
618 slot and its state on /store, and /data/techo5-linux (kernel trial state, the 4.9 images, the FPGA
program).
"""
import argparse
import hashlib
import importlib.util
import os
import re
import struct
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.parse
import zlib
import contextlib
import fnmatch
import posixpath
import shlex
import shutil
import signal

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from techo5lib import Fail, Release, default_dir, fail, hash_file, interactive, note, run_main, step  # noqa: E402

# How the release names its 6.18 files (tools/release.ps1, echod/cmd/mkmanifest): the boot image is a signed
# asset, the root filesystem is the manifest's rootfs entry under this key.
BOOT_ASSET = 'techo5-boot-cronos618-%s.img'
ROOTFS_KEY = 'arm-cronos618'


def rescue_text(link):
    """What to do with a unit that 6.18 left dark, with the board's guide."""
    return ('A dark or restarting screen will not fix itself: the kernel trial is counted only once the system has '
            'started. Use the rescue in %s: connect the micro-USB cable to the computer first, unplug the power, '
            'hold the volume-down button alone and plug the power back in until the screen shows FASTBOOT mode, '
            'run `fastboot flash boot backups/<serial>/way-back-4.9.img` and `fastboot continue` (not fastboot '
            'reboot; backups/<serial>/boot-p9-full.img, the whole 16 MiB, is the fallback), then run --abort on 4.9.' % link)


KERNEL_DIR = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'linux', 'mt8163', 'kernel')
CHECK_BOOT = os.path.join(KERNEL_DIR, 'check-boot.py')
EXTRACT_FPGA = os.path.join(KERNEL_DIR, 'extract_fpga.py')
FPGA_NAME = 'i2s_to_spi_4ch_v208.bin'   # this board's program; extract_fpga.py also pins the Echo Spot's
INSTALL_FPGA_FW = os.path.join(KERNEL_DIR, 'install-fpga-fw.sh')

# The 4.9 TECHO5 cronos boot images the rollback may put back, by SHA-256 of the image at its own length
# (the extent its header declares): the built-in desk image, plus the lines of cronos49-pins.txt (sha256, two
# spaces, release tag; tools/cronos49-pins.py makes them from downloaded release images). Every pin must also be
# in pinnedCronos49 in echod/internal/update/kernel/image.go, or the 6.18 daemon could not put that image back.
PINS_FILE = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'cronos49-pins.txt')
DESK_PIN = '795b56326fe11a266b0dc0cc888063f7c8af43dbb4aa5fbdaef3d792a545c531'
PINNED_49 = {}


def load_pins(path):
    """{sha256: release tag} from a pins file; a line that is not 'sha256  tag' is refused."""
    pins = {}
    if not os.path.exists(path):
        return pins
    with open(path, encoding='utf-8') as f:
        for n, line in enumerate(f, 1):
            line = line.split('#', 1)[0].strip()
            if not line:
                continue
            m = re.match(r'^([0-9a-f]{64})  (\S+)$', line)
            if not m:
                fail('%s line %d is not "<sha256>  <release tag>": %r' % (path, n, line))
            pins[m.group(1)] = m.group(2)
    return pins


PINNED_49[DESK_PIN] = 'desk image'
for _sha, _tag in load_pins(PINS_FILE).items():
    PINNED_49[_sha] = _tag

PART_BYTES = 16 * 1024 * 1024        # the boot partition, 16 MiB
PART_SECTORS = 32768                 # the same in 512-byte sectors
BOOT_PART = 'mmcblk0p9'              # the only device path ever written
BOOT_DEV = '/dev/' + BOOT_PART
MISC_PART = 'mmcblk0p8'
KDIR = '/data/techo5-linux/kernel'
FWDIR = '/data/techo5-linux/fw'
WAY_BACK = KDIR + '/way-back-4.9.img'
# The sha256 of the unit's own 4.9 image, on a board where each unit has its own (unit49File in echod's kernel
# package): the daemon takes that image as it takes a pinned one.
OWN_49 = 'unit-4.9.sha256'
STAGE = '/data/techo5-linux/slot618.tar.gz'
STAGE_BOOT = KDIR + '/install-6.18.img'  # the 6.18 boot image, whole on the unit before the boot partition is written
SLOT = '/store/slots/618'
TRIES = 3
MIN_DATA_KB = 40960
ZERO_4K = hashlib.sha256(b'\0' * 4096).hexdigest()
CMDLINE_STOP = 1000                  # LK's buffer takes 1015 characters of the 4.9 command line
# Words of `kernel clear` (echod/internal/cli/echod/kernel.go), in every daemon that has the kernel rollback: the part
# that stayed the same when the message came to name the Echo Spot too.
DAEMON_MARK = b' back on its 4.9 kernel clears a kernel trial state'
WAIT_SECONDS = 1500
POLL_SECONDS = 3
PROBE_SECONDS = 8

# Our own writer to the boot partition: its pid goes into this file (in RAM) before dd takes over the
# process, so that it can be stopped exactly, never by name. In /run (a tmpfs only root can write), not /tmp:
# in /tmp, which anyone can write, a program on the unit could put its own file there first.
DD_PIDFILE = '/run/t5-install-dd.pid'
# Stop our writer, by the pid it recorded and nothing else. Exit 0 only when that is certain: no pid file, the
# process gone, a process whose command line is readable and is not our dd, or our dd killed and gone. A pid
# that cannot be read, a command line that cannot be read, a process that will not die: status 1 and the pid
# file stays as evidence.
QUIESCE_SCRIPT = (
    'f=%s; [ -e $f ] || exit 0; p=$(cat $f) || exit 1\n'
    'case "$p" in \'\'|*[!0-9]*) exit 1;; esac\n'
    'for i in 1 2 3 4 5 6 7 8 9 10; do\n'
    '  [ -e /proc/$p ] || { rm -f $f; exit 0; }\n'
    "  c=$(tr '\\000' ' ' < /proc/$p/cmdline) || exit 1\n"
    '  if [ -n "$c" ]; then\n'
    # The writer is dd (or the shell about to exec it) with exactly this of= as a whole argument: the
    # spaces around it keep of=/dev/mmcblk0p90 or a longer path from passing for it.
    "    case \" $c \" in *' of=%s '*) kill -9 $p 2>/dev/null;; *) rm -f $f; exit 0;; esac\n"
    '  fi\n'
    '  sleep 1\n'
    'done\n'
    '[ ! -e /proc/$p ] && { rm -f $f; exit 0; }\n'
    'exit 1' % (DD_PIDFILE, '/dev/' + 'mmcblk0p9'))


# ------------------------------------------------------------------------------------- hardware parts
#
# The 6.18 rule: every part a unit can have is tested, built but not tested, or not supported, and the installer says
# which before it writes anything. Each board has its own table (Board.hardware): a value found on the unit that is
# not in its row's table is not supported.

TESTED, BUILT, NOT = 'tested', 'built', 'not supported'
# A board revision only: its device tree differs from the tested revision's in names, or in nothing but a part
# that has its own row here and is tested. It goes on like a tested one and the report says which it is.
SAME = 'same'
RESULT_TEXT = {TESTED: 'tested on 6.18', SAME: 'same parts as the tested one', BUILT: 'built, not tested', NOT: 'not supported'}
PARTS_REPORT = 'parts-report.txt'
# The CPU supply's version, once read, kept beside the unit's backup: 4.9 prints it once, at start.
CPU_SEEN = 'cpu-supply'

# All of these only read. The CPU supply's chip version is printed once by the 4.9 driver as the kernel starts. The
# chip is never asked again: its bus is left alone. Where the log has rotated the line away, the copies of earlier
# kernel logs that 4.9 keeps on /data (boot.sh, the Wi-Fi reset) still have it.
REVISION_CMD = "cat /proc/device-tree/version 2>/dev/null | tr -d '\\000'"
I2C_CMD = ('for d in /sys/bus/i2c/devices/*-*; do [ -f "$d/name" ] || continue; b=; [ -e "$d/driver" ] && b=bound; '
           'echo "${d##*/} $(cat "$d/name") $b"; done')
LOG_LINES = r'DIE_ID = |\[HX8379c\] panel id '
LOG_CMD = "dmesg | grep -aE '%s'" % LOG_LINES
SAVED_LOG_CMD = ("cat /data/techo5-linux/crash/*console* /data/techo5-linux/wifi-fail/*.txt 2>/dev/null | "
                 "grep -aE '%s'" % LOG_LINES)

# What a value of each kind looks like. Anything else is called unreadable and never printed or saved, so that nothing
# personal that turns up where a part's name should be gets into a report.
SHAPES = {'panel': r'[a-z0-9]{4,12}_[a-z]{3,6}_dsi_vdo(_[a-z0-9_]{1,30})?', 'revision': r'[a-z]{3,5}(_[0-9]{1,2}){0,2}',
          'chip': r'[a-z]{2,10}[0-9]{2,5}[a-z]?([_-][a-z0-9]{1,8}){0,2}|alsps|goodix_touch',
          'cpu': r'die [0-9]{1,2} rev [0-9]{1,3}', 'glass': r'panel id [0-3]'}


# Said with every refusal and failed read of the CPU supply: it is never tried.
CPU_RULE = 'The CPU supply is never tried: a wrong guess there can damage the Echo.'
WHY_NOT = {'panel': 'TECHO5 on 6.18 does not support this screen', 'revision': 'TECHO5 does not know this board revision',
           'cpu': 'only die 1 rev 12 is known to be safe', 'amp': 'TECHO5 cannot play sound through this part'}


def issue_url(install):
    """A link that opens a new issue with the form filled in. It holds nothing read from the unit."""
    b = install.board
    body = '\n'.join(['Device: %s (%s)' % (b.name, b.key), 'Installer: %s' % installer_line(b),
                      'Release: %s' % release_word(install.version), '', 'Worked or not:', 'What did not work:', '',
                      'Parts report (paste the text of %s here, not what the terminal printed):' % PARTS_REPORT, ''])
    return 'https://github.com/%s/issues/new?%s' % (b.repo, urllib.parse.urlencode(
        {'title': 'Linux 6.18 on %s: hardware report' % b.name, 'body': body}, quote_via=urllib.parse.quote))


def installer_line(board):
    with open(os.path.abspath(__file__), 'rb') as f:
        return '%s, shared code %s' % (board.script, sha256_bytes(f.read())[:12])


def release_word(version):
    return version if re.fullmatch(r'[A-Za-z0-9._-]{1,30}', version or '') else 'your own files'


def report_shown(backups):
    """Where the report is, as printed: the unit's folder is named after its serial number, which is left out."""
    return os.path.join(backups, '<serial>', PARTS_REPORT)


def paste_what(where):
    if where:
        return ('The report file is %s (<serial> is the folder named after your serial number).\n'
                "Send the file's contents, not this window: this window can show your serial number." % where)
    return ('Paste only the report printed above (it starts with "TECHO5 Linux 6.18 parts report"), not the rest of '
            'the terminal output, which can show your serial number.')


def tester_ask(install):
    where = report_shown(install.a.backups)
    return '\n'.join([
        'This install was on hardware nobody has tested. Please tell us: worked or not.',
        'Check first: it starts; the screen and touch work; sound plays; the microphones hear you; Wi-Fi stays '
        'connected; an update from Home Assistant works; a restart comes back.',
        paste_what(where), 'Open an issue:', '  ' + issue_url(install)])


class Part:
    """One row of a board's table. read(facts) gives the value found (None: not there); table says what each known
    value is. shape names the pattern a value must have to be shown."""

    def __init__(self, key, label, read, table, shape, missing=NOT):
        self.key, self.label, self.read, self.table = key, label, read, table
        self.shape, self.missing = shape, missing

    def judge(self, facts):
        """(value to show, result)."""
        value = self.read(facts)
        if value is None:
            return 'not found', self.missing
        if value in self.table:
            return value, self.table[value]
        if not all(re.fullmatch(SHAPES[self.shape], v) for v in value.split(' + ')):
            return 'unreadable', NOT
        return value, NOT


def lcm_name(facts):
    return facts['lcm']


def board_revision(facts):
    return facts['revision']


def i2c_chips(*addresses):
    """The names of the I2C parts 4.9 lists at these bus-address places, in that order."""
    def read(facts):
        names = [facts['i2c'][a] for a in addresses if a in facts['i2c']]
        return ' + '.join(names) if names else None
    return read


def cpu_supply(facts):
    return None if facts['die'] is None else 'die %d rev %d' % facts['die']


def panel_glass(facts):
    if facts['glass'] is None:
        return None
    if facts['glass_log'] not in (None, facts['glass']):    # the board's table names each such pair
        return 'panel id %d on the command line, %d in the log' % (facts['glass'], facts['glass_log'])
    return 'panel id %d' % facts['glass']


# The SYM827 the 6.18 driver takes (patch 0010). Amazon's 4.9 driver takes any version and sets it up by it.
CPU_SUPPLY = Part('cpu', 'CPU supply (SYM827)', cpu_supply, {'die 1 rev 12': TESTED}, 'cpu')


class Board:
    """What the installer needs to know of a board: one table a board, everything else is shared, so a fix reaches
    every board. CRONOS, CHECKERS (the 1st gen Show 5, install-checkers618.py) and CROWN (the 1st gen Show 8,
    install-crown618.py) are below; the Echo Spot's is in install-spot618.py."""

    def __init__(self, **kw):
        self.key = kw.pop('key')                    # the board as check-boot.py and install-fpga-fw.sh name it
        self.name = kw.pop('name')                  # for people
        self.script = kw.pop('script')              # this tool's path, for the commands it prints
        self.installer = kw.pop('installer')        # what put TECHO5 on 4.9 there
        self.repo = kw.pop('repo')                  # whose releases carry the board's 6.18 files
        self.boot_asset = kw.pop('boot_asset')
        self.rootfs_key = kw.pop('rootfs_key')
        self.rescue_link = kw.pop('rescue_link')
        self.data_part = kw.pop('data_part')
        self.fpga_name = kw.pop('fpga_name')        # the board's program among those extract_fpga.py pins
        # Words only a daemon that can roll this board back has: bytes, or a tuple that must all be there.
        self.daemon_mark = kw.pop('daemon_mark')
        # Files the root filesystem must carry, and device.conf lines beyond the key and KERNEL_UPDATE=1.
        self.parts = kw.pop('parts', ())
        self.conf_lines = kw.pop('conf_lines', ())
        # (file, bytes it must contain, the script that builds it)
        self.holds = kw.pop('holds', ())
        self.modules = kw.pop('modules')            # files under lib/modules/<release>/ the 6.18 init insists on
        self.wifi_count = kw.pop('wifi_count')      # counts the unit's own Wi-Fi firmware files in the store
        self.wifi_need = kw.pop('wifi_need')        # how many of them there must be
        self.wifi_what = kw.pop('wifi_what')
        self.hardware = kw.pop('hardware')          # the board's parts table: every board has its own
        # {sha256: name} of the board's 4.9 images, or None where each unit's image is its own (unit49).
        self.pins = kw.pop('pins')
        self.panel_ok = kw.pop('panel_ok')          # whether an lcm= word is this board's panel
        self.to618 = kw.pop('to618')                # whether `techo5 tools kernel restore --to-6.18` runs on the board
        # Whether a word of the 4.9 device tree's compatible names this board or its chip.
        self.compat_ok = kw.pop('compat_ok', lambda w: w == 'mediatek,mt8163')
        self.product = kw.pop('product', None)      # T5_PRODUCT of the running 4.9 system, where the panel is not enough
        rescue = kw.pop('rescue', None)             # where the Show 5 2nd gen's buttons are not this board's
        if kw:
            raise TypeError('unknown board fields: %s' % ', '.join(sorted(kw)))
        self.rescue = rescue or rescue_text(self.rescue_link)
        self.boot_name = 'boot-%s.img' % self.key
        self.slot_boot = 'usr/share/techo5/kernel/' + self.boot_name
        self.baseline = 'hardening-baseline-%s-llvm.json' % self.key

    @property
    def unit49(self):
        """Whether the 4.9 boot image is built per unit, so that no release can pin it."""
        return self.pins is None


CRONOS_REVISIONS = {r: BUILT for r in ('proto', 'hvt', 'evt', 'dvt', 'dvt_3_1', 'dvt_3_2', 'dvt_3_3',
                                       'pvt', 'pvt_4_1', 'pvt_4_2')}
CRONOS_REVISIONS['pvt_4_3'] = TESTED
# Compiled 6.18 trees against pvt_4_3: pvt_4_1 differs in the TAS5805M in place of the MAX98396 and nothing
# else. The others add temperature sensors, or have the RT5616 codec, another camera or mic FPGA program.
CRONOS_REVISIONS['pvt_4_1'] = SAME


def cronos_camera(facts):
    """4.9 lists the camera only as MediaTek's imgsensor: which sensor it is follows from the board revision."""
    rev = facts['revision']
    return None if rev not in CRONOS_REVISIONS else 'ov9734' if rev == 'proto' else 'ov02b10'


CRONOS_PANEL = 'st7701s_wsvga_dsi_vdo_cronos_st_'
CRONOS_HARDWARE = (
    # kd_boe tested: a field user ran the released v1.6.89 on one, a pvt_4_3 (techo5 #1299, 2026-12-27).
    Part('panel', 'screen', lcm_name, {
        CRONOS_PANEL + 'truly': TESTED, CRONOS_PANEL + 'kd_boe': TESTED, CRONOS_PANEL + 'kd_inx': BUILT,
        CRONOS_PANEL + 'kd_hsd': BUILT, 'gc9503np_wsvga_dsi_vdo_cronos_gc_kd_boe': NOT}, 'panel'),
    Part('revision', 'board revision', board_revision, CRONOS_REVISIONS, 'revision'),
    CPU_SUPPLY,
    # The RT5616 boards: neither the 4.9 nor the 6.18 daemon sets that codec up on a 2nd gen Show 5.
    # TAS5805M tested: a field user confirmed the speaker on the released v1.6.86 (techo5 #1134, 2026-12-22).
    Part('amp', 'speaker amp', i2c_chips('2-001b', '2-002c', '2-003d'),
         {'max98396': TESTED, 'tas5805m': TESTED, 'rt5616': NOT, 'rt5616e': NOT}, 'chip'),
    Part('mic', 'microphone ADC', i2c_chips('0-0018'), {'tlv320aic3101': TESTED}, 'chip'),
    Part('light', 'light sensor (JSA1214)', i2c_chips('0-0044'), {'alsps': TESTED}, 'chip'),
    Part('touch', 'touch (Goodix)', i2c_chips('2-005d'), {'gt9xx': TESTED}, 'chip'),
    Part('camera', 'camera (by board revision)', cronos_camera, {'ov02b10': TESTED, 'ov9734': BUILT}, 'chip'),
)


CRONOS = Board(
    key='cronos', name='Echo Show 5 2nd gen', script='tools/install-cronos618.py', installer='install-show.py',
    repo='HuskerMinion/techo5', boot_asset=BOOT_ASSET, rootfs_key=ROOTFS_KEY,
    rescue_link='docs/install.md#cronos-618-rescue', data_part='mmcblk0p16', fpga_name=FPGA_NAME,
    daemon_mark=DAEMON_MARK, modules=('extra/mt76x8_wlan.ko', 'modules.dep'),
    wifi_count='find /store/vendor/firmware -type f -name "WIFI_RAM_CODE*" 2>/dev/null | wc -l',
    wifi_need=1, wifi_what='WIFI_RAM_CODE*', pins=PINNED_49, to618=True, hardware=CRONOS_HARDWARE,
    panel_ok=lambda w: '_cronos_' in w and 'checkers' not in w and 'crown' not in w)

def unfit_parts(t, members, parts, holds):
    """(parts the root filesystem lacks, what is wrong inside one). A part is there only with something in it: a
    file of a size above zero, or a link that ends in one. A * in a part's name stands for any text."""
    def find(name, hops=0):
        names = name.split('/')
        for i in range(len(names)):
            here = '/'.join(names[:i + 1])
            m = members.get(here)
            if m is not None and m.issym():
                base = '' if m.linkname.startswith('/') else posixpath.dirname(here)
                to = posixpath.normpath(posixpath.join(base, m.linkname.lstrip('/'), *names[i + 1:]))
                return find(to, hops + 1) if hops < 16 else None
        m = members.get(name)
        if m is not None and m.islnk():
            to = m.linkname[2:] if m.linkname.startswith('./') else m.linkname
            return find(to, hops + 1) if hops < 16 else None
        return m if m is not None and m.isfile() and m.size > 0 else None

    lacking = [p for p in parts if not any(find(n) for n in members
                                           if n.count('/') == p.count('/') and fnmatch.fnmatchcase(n, p))]
    wrong = ['%s has no %s: build it again with %s' % (name, word.decode(), how) for name, word, how in holds
             if find(name) and word not in t.extractfile(find(name)).read()]
    return lacking, wrong


# The 1st gen Show 5. Its releases, 4.9 installer, partitions and Wi-Fi chip are the 2nd gen's; its mic FPGA
# program, panel and names are its own. Each unit's own 4.9 image is its way back (pins=None): nothing has shown
# that every checkers runs the same one. No release ships an optional part for it, so the root filesystem is
# refused without any of them.
CHECKERS_PANEL = 'st7701s_wsvga_dsi_vdo_checkers_st_'
CHECKERS_HARDWARE = (
    # The bench unit is a dvt with the kd_hsd glass. A part is tested once it has worked on a real unit on 6.18:
    # there, or in a hardware report (the inx glass: #1270, kd_inx: #1242).
    Part('panel', 'screen', lcm_name, dict({CHECKERS_PANEL + g: BUILT for g in ('kd_ctp', 'protokd', 'truly')},
                                           **{CHECKERS_PANEL + g: TESTED for g in ('inx', 'kd_hsd', 'kd_inx')}), 'panel'),
    Part('revision', 'board revision', board_revision,
         {'dvt': TESTED, 'pvt': BUILT, 'evt': BUILT, 'hvt': BUILT, 'proto': BUILT}, 'revision'),
    CPU_SUPPLY,
    Part('amp', 'speaker codec', i2c_chips('2-001b'), {'rt5616': TESTED}, 'chip'),
    # hvt and proto have a second one at 0-0019, which the 6.18 device tree does not have: not supported.
    Part('mic', 'microphone ADC', i2c_chips('0-0018', '0-0019'), {'tlv320aic3101': TESTED}, 'chip'),
    Part('light', 'light sensor (JSA1214)', i2c_chips('0-0044'), {'alsps': TESTED}, 'chip'),
    Part('touch', 'touch (Goodix)', i2c_chips('2-005d'), {'gt9xx': TESTED}, 'chip'),
    # Amazon's code has one sensor; 4.9 lists it only by its place.
    Part('camera', 'camera', lambda facts: 'ov9734' if '0-002e' in facts['i2c'] else None, {'ov9734': TESTED}, 'chip'),
)

CHECKERS = Board(
    key='checkers', name='Echo Show 5 1st gen', script='tools/install-checkers618.py', installer='install-show.py',
    repo='HuskerMinion/techo5', boot_asset='techo5-boot-checkers618-%s.img', rootfs_key='arm-checkers618',
    rescue_link='docs/install.md#checkers-618-rescue', data_part='mmcblk0p16', fpga_name='i2s_to_spi_4ch_v193.bin',
    daemon_mark=(OWN_49.encode(), b'arm-checkers618'),
    modules=('extra/mt76x8_wlan.ko', 'extra/btmtk.ko', 'extra/btmtksdio.ko', 'extra/mtk-vcodec-legacy.ko',
             'modules.dep'),
    wifi_count=CRONOS.wifi_count, wifi_need=1, wifi_what=CRONOS.wifi_what, pins=None, to618=False,
    hardware=CHECKERS_HARDWARE,
    panel_ok=lambda w: '_checkers_' in w and 'cronos' not in w and 'crown' not in w,
    conf_lines=('T5_BOARD=checkers618', 'RTC_GUARD=1', 'VENDOR_VDEC_STORE=1'),
    parts=tuple('usr/local/bin/' + n for n in (
        'techo5-vdec', 'techo5-gpu', 'techo5-ffmpeg', 'techo5-ffmpeg64', 'techo5-aec', 'techo5-librespot',
        'techo5-shairport-sync', 'techo5-nqptp', 'tailscaled')) +
    tuple('usr/local/lib/techo5/' + n for n in ('pryon_stream', 'vendorwake-exec', 'vendorwake.wasm.gz', 'wasm_exec.js')) +
    ('usr/lib/libEGL.so.1', 'usr/lib/libGLESv2.so.2', 'usr/lib/libgbm.so.1', 'usr/lib/gbm/dri_gbm.so',
     'usr/lib/libgallium-*.so', 'lib/firmware/regulatory.db') +
    tuple('usr/share/techo5/models/%s.%s' % (m, e) for m in (
        'okay_nabu', 'hey_jarvis', 'hey_mycroft', 'alexa', 'computer', 'jarvis', 'hey_friday', 'glados', 'hal', 'marvin',
        'home_assistant') for e in ('tflite', 'json')),
    holds=tuple(('usr/local/bin/techo5-ffmpeg64', w, 'tools/linux/build-ffmpeg-arm64.sh')
                for w in (b'h264_mp4toannexb', b'hevc_mp4toannexb')),
    rescue='A dark or restarting screen will not fix itself: the kernel trial is counted only once the system has '
           'started. Use the rescue in docs/install.md#checkers-618-rescue: connect the micro-USB cable to the computer '
           'first, unplug the power, hold the volume-down button alone and plug the power back in, hold it until '
           '`fastboot devices` lists the Show, run `fastboot flash boot backups/<serial>/boot-p9-full.img`, then unplug the power, wait 10 seconds and plug it in with no '
           'button held (not fastboot reboot or continue). Then run --abort on 4.9.')


def crown_mics(facts):
    """Both converters are one device of 4.9's driver, at 0-0018. It claims the second address as a "dummy", so that is
    how a real unit lists the second one."""
    names = [facts['i2c'][a] for a in ('0-0018', '0-0019') if a in facts['i2c']]
    if names == ['tlv320aic3101', 'dummy']:
        names[1] = names[0]
    return ' + '.join(names) or None


# The 1st gen Show 8. Its releases, 4.9 installer, partitions, Wi-Fi chip and the parts of its root filesystem are the
# 1st gen Show 5's. TESTED is what has worked on 6.18 on a real unit: a pvt with the ili9881c boe glass, or a unit in a
# hardware report (the st_inx glass: #1329, sharp since v1.6.91; st_kd_hsd: #1332). A panel the kernel cannot name
# would be driven as another glass, so only the names the kernel has are here.
CROWN_HARDWARE = (
    Part('panel', 'screen', lcm_name, dict(
        {'jd936x_wxga_dsi_vdo_crown_st_' + g: BUILT for g in ('boe', 'kd_inx', 'proto_inx', 'proto_kd_inx', 'proto_kd_hsd')},
        jd936x_wxga_dsi_vdo_crown_st_inx=TESTED, jd936x_wxga_dsi_vdo_crown_st_kd_hsd=TESTED,
        ili9881c_wxga_dsi_vdo_crown_hsd=BUILT, ili9881c_wxga_dsi_vdo_crown_boe=TESTED), 'panel'),
    Part('revision', 'board revision', board_revision,
         {'pvt': TESTED, 'dvt': BUILT, 'evt_1_1': BUILT, 'evt': BUILT, 'proto': BUILT}, 'revision'),
    Part('cpu', 'CPU supply (SYM827)', cpu_supply, {'die 1 rev 12': TESTED}, 'cpu'),
    Part('amp', 'speaker codec', i2c_chips('2-001b'), {'rt5616': TESTED}, 'chip'),
    # Four microphones on two converters: a unit that lists only one of them is not supported.
    Part('mic', 'microphone ADCs', crown_mics, {'tlv320aic3101 + tlv320aic3101': TESTED}, 'chip'),
    Part('light', 'light sensor (JSA1214)', i2c_chips('0-0044'), {'alsps': TESTED}, 'chip'),
    Part('touch', 'touch (FocalTech)', i2c_chips('2-0038'), {'fts': TESTED}, 'chip'),
    # Amazon's code has one sensor; 4.9 lists it only by its place, seen at 0-002e on a real unit.
    Part('camera', 'camera', lambda facts: 'ov9734' if '0-002e' in facts['i2c'] else None, {'ov9734': TESTED}, 'chip'),
)

CROWN = Board(
    key='crown', name='Echo Show 8 1st gen', script='tools/install-crown618.py', installer='install-show.py',
    repo='HuskerMinion/techo5', boot_asset='techo5-boot-crown618-%s.img', rootfs_key='arm-crown618',
    rescue_link='docs/install.md#crown-618-rescue', data_part='mmcblk0p16', fpga_name='i2s_to_spi_6ch_v183.bin',
    daemon_mark=(OWN_49.encode(), b'arm-crown618'), modules=CHECKERS.modules,
    wifi_count=CRONOS.wifi_count, wifi_need=1, wifi_what=CRONOS.wifi_what, pins=None, to618=False,
    hardware=CROWN_HARDWARE,
    # The 4.9 device tree names only the board and its revision, not the chip: seen on a real pvt.
    compat_ok=lambda w: w == 'mediatek,mt8163' or w.startswith('amzn,crown-'),
    panel_ok=lambda w: '_crown_' in w and 'checkers' not in w and 'cronos' not in w,
    conf_lines=('T5_BOARD=crown618', 'RTC_GUARD=1', 'VENDOR_VDEC_STORE=1'),
    parts=CHECKERS.parts, holds=CHECKERS.holds,
    rescue=CHECKERS.rescue.replace('checkers-618-rescue', 'crown-618-rescue'))


def clear_state_cmd():
    """Removes the kernel trial state files; its status is rm's, so a file that cannot be removed shows."""
    return 'rm -f {d}/state {d}/state.part {d}/noroute {d}/retry {d}/prev-slot {s} {s}.part && sync'.format(d=KDIR, s=STAGE_BOOT)

SHA_RE = re.compile(r'^[0-9a-f]{64}$')


def sha256_bytes(b):
    return hashlib.sha256(b).hexdigest()


# ------------------------------------------------------------------------------------- boot images

def parse_image(b):
    """The Android boot image (header v0) fields this tool needs, or a Fail that says what is wrong."""
    if len(b) < 2048 or b[:8] != b'ANDROID!':
        fail('not an Android boot image (no ANDROID! header)')
    ks, _ka, rs, _ra, ss, _sa, _tags, page, ver = struct.unpack_from('<9I', b, 8)
    if ver != 0 or page != 2048:
        fail('boot image header version %d, page size %d (want 0 and 2048)' % (ver, page))

    def up(n):
        return (n + page - 1) // page * page
    extent = page + up(ks) + up(rs) + up(ss)
    k = b[page:page + ks]
    r = b[page + up(ks):page + up(ks) + rs]
    s = b[page + up(ks) + up(rs):page + up(ks) + up(rs) + ss]
    h = hashlib.sha1()
    for part, n in ((k, ks), (r, rs), (s, ss)):
        h.update(part)
        h.update(struct.pack('<I', n))
    cmd = b[64:576].split(b'\0')[0].decode('latin-1')
    extra = b[608:1632].split(b'\0')[0].decode('latin-1')
    return {'extent': extent, 'id_ok': h.digest() == b[576:596], 'cmdline': cmd, 'extra': extra,
            'kernel': k}


def behind_microloader(b):
    """Whether a boot partition starts with an unlock's own 1 KB microloader, the boot image after it."""
    try:
        parse_image(b)
        return False
    except Fail:
        pass
    try:
        return bool(parse_image(b[0x400:]))
    except Fail:
        return False


def image_version(b):
    """The kernel release in the banner of a boot image ("Linux version X"), or ''."""
    k = parse_image(b)['kernel']
    if k[:2] == b'\x1f\x8b':
        try:
            k = zlib.decompressobj(31).decompress(k)
        except zlib.error:
            return ''
    m = re.search(rb'Linux version (\S+)', k)
    return m.group(1).decode() if m else ''


def image_build_id(b):
    """The "#N" build number in the kernel banner of a boot image, or ''."""
    k = parse_image(b)['kernel']
    if k[:2] == b'\x1f\x8b':
        try:
            k = zlib.decompressobj(31).decompress(k)
        except zlib.error:
            return ''
    m = re.search(rb'Linux version [^\n\0]*? #([0-9]+) ', k)
    return m.group(1).decode() if m else ''


def build_fits(slot_id, running_id):
    """The init's rule: equal ids; a slot with none fits only a kernel with none or the old "#1"."""
    if not slot_id:
        return running_id in ('', '1')
    return slot_id == running_id


# ------------------------------------------------------------------------------------- the unit

HOSTKEY_RE = re.compile(r'^(ssh-[a-z0-9@.-]+|ecdsa-sha2-nistp[0-9]+|sk-[a-z0-9@.-]+) [A-Za-z0-9+/=]+$')


@contextlib.contextmanager
def no_interrupt():
    """Ctrl-C (and the console break on Windows) does nothing while a write to the boot partition is in
    flight: stopping half way would leave a torn boot image."""
    saved = {}
    for name in ('SIGINT', 'SIGBREAK'):
        sig = getattr(signal, name, None)
        if sig is None:
            continue
        try:
            saved[sig] = signal.signal(sig, signal.SIG_IGN)
        except (ValueError, OSError):
            pass
    try:
        yield
    finally:
        for sig, h in saved.items():
            signal.signal(sig, h)


def shield_kwargs():
    """Popen arguments that keep the terminal's Ctrl-C (POSIX) or Ctrl-Break (Windows) from reaching ssh while
    it streams a write: its own session, or on Windows its own process group with no console window (pipes
    to a console program work as usual with CREATE_NO_WINDOW)."""
    if os.name == 'nt':
        return {'creationflags': getattr(subprocess, 'CREATE_NEW_PROCESS_GROUP', 0x200) |
                getattr(subprocess, 'CREATE_NO_WINDOW', 0x08000000)}
    return {'start_new_session': True}


class SshUnit:
    """One unit reached over SSH as root with a key. exec() runs one command string there and returns
    (status, stdout bytes); status 255 is ssh's own (could not connect). stdin is a file streamed to
    the command, stdout a file to stream its output into; shield=True keeps the terminal's Ctrl-C from
    reaching ssh (a write to the boot partition must not be cut off).

    Host key: the first contact trusts what it is shown (StrictHostKeyChecking=accept-new) into a private
    temporary known_hosts, or is strict from the start when --ssh-host-key gave the unit's key. Once the unit
    is identified, pin_to() moves that file to backups/<serial>/known_hosts, and from then on every
    connection, the ones after the reboot too, is StrictHostKeyChecking=yes against it. TECHO5 keeps its SSH
    host keys on /data (/data/techo5-linux/dropbear), which both kernels share, so the key does not change."""

    def __init__(self, host, key=None, ssh='ssh', host_key=None, known_hosts=None):
        self.host, self.key, self.ssh = host, key, ssh
        self.temp = None
        self.strict = False
        self.given_key = bool(host_key)
        self.host_alias = None
        if known_hosts:
            self.known_hosts, self.strict = known_hosts, True
        else:
            fd, self.known_hosts = tempfile.mkstemp(prefix='t5-known-hosts-')
            self.temp = self.known_hosts
            with os.fdopen(fd, 'w', encoding='utf-8') as f:
                if host_key:
                    if not HOSTKEY_RE.match(host_key.strip()):
                        fail('--ssh-host-key must look like "<type> <base64>", for example the line of ssh-keyscan without the host')
                    f.write('%s %s\n' % (host, host_key.strip()))
                    self.strict = True
            if os.name != 'nt':
                os.chmod(self.known_hosts, 0o600)

    def ssh_args(self):
        kh = self.known_hosts
        if ' ' in kh or '"' in kh:
            kh = '"%s"' % kh
        a = ['-o', 'BatchMode=yes', '-o', 'ConnectTimeout=%d' % PROBE_SECONDS,
             '-o', 'StrictHostKeyChecking=%s' % ('yes' if self.strict else 'accept-new'),
             '-o', 'UserKnownHostsFile=' + kh, '-o', 'GlobalKnownHostsFile=none',
             '-o', 'LogLevel=ERROR', '-o', 'ServerAliveInterval=15']
        if self.host_alias:
            # The kept key was recorded under another address (the unit's address on 4.9): look it up by that name.
            a += ['-o', 'HostKeyAlias=' + self.host_alias]
        if self.key:
            a += ['-i', self.key, '-o', 'IdentitiesOnly=yes']
        return a

    def pin_to(self, dest, update=True, alias=None):
        """From now on strict against dest (backups/<serial>/known_hosts). With update=False (read only) the existing
        file is selected and nothing is ever written or copied: a missing one is a refusal. With update=True the first
        run's file is moved there, a key given for this address replaces an older file, and a later run's earlier file
        is used as it is, so a changed key is a refusal. pin_wrote says whether the file was written now."""
        self.pin_wrote = False
        if alias and alias != self.host:
            self.host_alias = alias
        if not update:
            if not os.path.isfile(dest):
                fail('the kept SSH host key file %s is gone; nothing was changed' % dest)
            self.known_hosts, self.strict = dest, True
            self.close()
            return
        if self.given_key or not os.path.exists(dest):
            # The key given for this address is the pin, over any older file (an earlier address's line goes).
            os.makedirs(os.path.dirname(dest), exist_ok=True)
            shutil.copyfile(self.known_hosts, dest)
            if os.name != 'nt':
                os.chmod(dest, 0o600)
            self.pin_wrote = True
        self.known_hosts = dest
        self.strict = True
        self.close()

    def close(self):
        if self.temp and os.path.exists(self.temp):
            os.remove(self.temp)
        self.temp = None

    def exec(self, cmd, stdin=None, stdout=None, timeout=None, shield=False):
        argv = [self.ssh] + self.ssh_args() + ['root@' + self.host, cmd]
        fin = open(stdin, 'rb') if stdin else subprocess.DEVNULL
        fout = open(stdout, 'wb') if stdout else subprocess.PIPE
        kw = shield_kwargs() if shield else {}
        try:
            try:
                p = subprocess.run(argv, stdin=fin, stdout=fout, stderr=subprocess.PIPE, timeout=timeout, **kw)
            except subprocess.TimeoutExpired:
                return 255, b''
            except OSError as e:
                fail('could not run %s: %s' % (self.ssh, e))
        finally:
            if stdin:
                fin.close()
            if stdout:
                fout.close()
        return p.returncode, (b'' if stdout else p.stdout)


# ------------------------------------------------------------------------------------- the installer

def confirm_go(yes, lines, word):
    """One question before the first write; --yes answers it for a script."""
    if yes:
        return
    if not interactive():
        fail('nobody is at the terminal to confirm this; pass --yes to go on without asking')
    for line in lines:
        print('   ' + line)
    if input('   Type %s to go on: ' % word).strip() != word:
        fail('stopped; nothing was changed on the unit')


class Install:
    def __init__(self, a, unit, unit618=None, sleep=time.sleep, clock=time.monotonic, board=CRONOS):
        self.a = a
        self.board = board
        self.pins = board.pins if board.pins is not None else {}     # on a unit49 board: this unit's own, once read
        self.unit = unit
        self.unit618 = unit618 or unit
        self.sleep = sleep
        self.clock = clock
        self.dry = bool(getattr(a, 'dry_run', False))
        self.serial = ''
        self.boot = self.boot_sha = self.rootfs = self.rootfs_sha = ''
        self.boot_size = 0
        self.rootfs_unpacked = 0
        self.rootfs_size = 0
        self.cid = ''
        self.wrote = False
        self.rebooting = False
        self.clear_choice = False
        self.daemon_pins = set()
        self.version = ''
        self.record = ''
        self.way_sha = ''
        self.way_len = 0
        self.report = ''
        self.untested = False           # an untested part was accepted
        self.tester = False             # and the install went past its last question: ask how it went
        self.way_file = ''
        self.full_file = ''
        self.fw = None
        self.fw_file = ''
        self.tmp = None

    # -------------------------------------------------------------- unit helpers

    def run(self, cmd, what=None, timeout=600):
        """Output of a command that must succeed."""
        rc, out = self.unit.exec(cmd, timeout=timeout)
        if rc != 0:
            fail('%s failed on the unit (status %d)' % (what or cmd, rc))
        return out.decode('utf-8', 'replace').strip()

    def ok(self, cmd, timeout=120):
        """A test on the unit: True (status 0) or False (status 1). Any other status, 255 above all (ssh
        itself failed), is not an answer: it stops the run, so a lost connection is never read as "absent"."""
        rc, _ = self.unit.exec(cmd, timeout=timeout)
        if rc == 0:
            return True
        if rc == 1:
            return False
        fail('lost the connection to the unit, or the test failed (status %d): %s' % (rc, cmd.split('\n')[0][:70]))

    def exists(self, path):
        return self.ok('test -e %s' % path)

    def text(self, cmd):
        """Output of a command that may fail: '' then. A lost connection is not "empty": it stops the run."""
        rc, out = self.unit.exec(cmd, timeout=120)
        if rc == 255:
            fail('lost the connection to the unit: %s' % cmd.split('\n')[0][:70])
        return out.decode('utf-8', 'replace').strip() if rc == 0 else ''

    def strict_text(self, cmd):
        """Output the way slotctl reads a one-line file ($(cat f)): trailing newlines go, nothing else, so 'good '
        or 'good<CR>' are not 'good'. '' when the command fails; a lost connection stops the run."""
        rc, out = self.unit.exec(cmd, timeout=120)
        if rc == 255:
            fail('lost the connection to the unit: %s' % cmd.split('\n')[0][:70])
        return out.decode('utf-8', 'replace').rstrip('\n') if rc == 0 else ''

    def read_checked(self, path):
        """A file's content, or None when it is positively absent; a read that fails any other way stops the
        run (a failed read is not an empty file)."""
        if not self.exists(path):
            return None
        rc, out = self.unit.exec('cat %s' % path, timeout=120)
        if rc != 0:
            fail('could not read %s on the unit (status %d); nothing was changed' % (path, rc))
        return out.decode('utf-8', 'replace')

    @contextlib.contextmanager
    def using(self, unit):
        """Run the helpers (run, ok, text, exists, ...) on another connection for a while: the unit on 6.18."""
        old, self.unit = self.unit, unit
        try:
            yield
        finally:
            self.unit = old

    def put(self, local, remote, what):
        """A file onto the unit through a temporary name, renamed only once it is whole: a connection cut part way
        ends cat as if the file had ended, so the length is checked before the rename."""
        n = os.path.getsize(local)
        rc, _ = self.unit.exec('cat > %s.part && [ "$(wc -c < %s.part)" -eq %d ] && sync && mv -f %s.part %s'
                               % (remote, remote, n, remote, remote), stdin=local, timeout=1200)
        if rc != 0:
            self.unit.exec('rm -f %s.part' % remote)
            fail('copying %s to the unit failed' % what)

    def put_text(self, remote, line):
        cmd = "printf '%%s\\n' '%s' > %s.part && sync && mv -f %s.part %s" % (line, remote, remote, remote)
        self.run(cmd, 'writing ' + remote)

    def drop_caches(self):
        if self.dry:          # a dry run runs nothing that changes the unit, not even a sync
            return
        self.run('sync; echo 3 > /proc/sys/vm/drop_caches', 'dropping caches')

    def unit_sha(self, path):
        self.drop_caches()
        out = self.run('sha256sum %s' % path, 'reading ' + path)
        got = out.split()[0] if out else ''
        if not SHA_RE.match(got):
            fail('bad hash output for %s: %r' % (path, out))
        return got

    def boot_head_sha(self, nbytes):
        """SHA-256 of the first nbytes of the boot partition, read from the eMMC with caches dropped."""
        self.drop_caches()
        out = self.run('head -c %d %s | sha256sum' % (nbytes, BOOT_DEV), 'reading the boot partition')
        got = out.split()[0] if out else ''
        if not SHA_RE.match(got):
            fail('bad hash output for the boot partition: %r' % out)
        return got

    def part_by_name(self, name):
        out = self.text("grep -lx 'PARTNAME=%s' /sys/class/block/mmcblk0p*/uevent" % name)
        if not out:
            fail('no partition named %s found on the unit' % name)
        lines = out.split('\n')
        if len(lines) != 1:
            fail('%d partitions are named %s: %s' % (len(lines), name, ' '.join(lines)))
        m = re.match(r'^/sys/class/block/(mmcblk0p[0-9]+)/uevent$', lines[0].strip())
        if not m:
            fail('unexpected match for the partition named %s: %s' % (name, lines[0]))
        return m.group(1)

    def store_ro(self):
        return self.ok('mount | grep " /store " | grep -q "(ro,"')

    def free_kb(self, path):
        out = self.run('df -P -k %s | tail -n 1' % path, 'reading the free space of ' + path)
        f = out.split()
        if len(f) < 4 or not f[3].isdigit():
            fail('cannot read the free space of %s: %r' % (path, out))
        return int(f[3])

    def store_record(self):
        """The record of what /store/active and slots a and b hold (read as slotctl reads them): one snapshot,
        taken once before any question and compared again after every question and before every write."""
        return tuple(self.strict_text('cat %s' % p) for p in
                     ('/store/active', '/store/slots/a.state', '/store/slots/b.state'))

    def kernel_state_gone(self):
        return not self.exists(KDIR + '/state')

    # -------------------------------------------------------------- 1. checks

    def resolve_assets(self):
        a = self.a
        rel = None
        if not (a.boot_image and a.rootfs):
            rel = Release(self.board.repo, a.release, a.work)
            self.version = rel.version
            note('release %s' % rel.version)
        if a.boot_image:
            self.boot = os.path.abspath(os.path.expanduser(a.boot_image))
            want = (a.boot_sha256 or '').lower()
            note('boot image: your own, %s' % self.boot)
        else:
            name = self.board.boot_asset % rel.version
            self.boot = rel.asset(name)
            want = ''
            note('boot image %s checked against the signed manifest' % name)
        if a.rootfs:
            self.rootfs = os.path.abspath(os.path.expanduser(a.rootfs))
            wantfs = (a.rootfs_sha256 or '').lower()
            note('root filesystem: your own, %s' % self.rootfs)
        else:
            self.rootfs = rel.rootfs(self.board.rootfs_key)
            wantfs = ''
            note('root filesystem %s checked against the signed manifest (%s)' % (os.path.basename(self.rootfs), self.board.rootfs_key))
        self.check_boot_image(want)
        self.check_rootfs(wantfs)

    def check_boot_image(self, want):
        p = self.boot
        if not os.path.isfile(p):
            fail('no boot image file %s' % p)
        self.boot_sha = hash_file(p)
        if want:
            if not SHA_RE.match(want):
                fail('--boot-sha256 must be 64 hex digits')
            if want != self.boot_sha:
                fail('the boot image hash is %s, not the expected %s' % (self.boot_sha, want))
        elif self.a.boot_image:
            fail('--boot-image needs --boot-sha256 (the hash you expect)')
        with open(p, 'rb') as f:
            b = f.read()
        self.boot_size = len(b)
        if not 0 < self.boot_size <= PART_BYTES:
            fail('the boot image is %d bytes; the boot partition takes %d' % (self.boot_size, PART_BYTES))
        im = parse_image(b)
        cmd = im['cmdline']
        if not im['id_ok']:
            fail('the boot image header id does not match its contents')
        if im['extent'] != len(b):
            fail('the boot image ends at %d bytes but its file is %d' % (im['extent'], len(b)))
        allcmd = (cmd + ' ' + im['extra']).split()
        if 'bootopt=64S3,32N2,64N2' not in allcmd:
            fail('the boot image command line has no 64-bit bootopt: %r' % cmd)
        if 'clk_ignore_unused' not in allcmd:
            fail('the boot image command line has no clk_ignore_unused: %r' % cmd)
        if any(w.startswith('androidboot.') or w == 'techo5=linux' for w in allcmd):
            fail('the boot image command line looks like a 4.9 image: %r' % cmd)
        if any(w in ('trial',) or w.startswith(('rdinit=', 'cpufreq.off')) for w in allcmd):
            fail('the boot image command line is a bench or trial one: %r' % cmd)
        if len(cmd) >= 150:
            fail('the boot image command line is %d characters; the boot loader takes fewer than 150' % len(cmd))
        self.build_id = image_build_id(b)
        self.build_version = image_version(b)
        rc, out = self.check_boot(p)
        if rc != 0:
            fail('check-boot.py refused the boot image:\n   %s' % out.strip().replace('\n', '\n   '))
        note('boot image OK: %d bytes, %s' % (self.boot_size, self.boot_sha[:12]))
        self.boot_bytes = b

    def check_boot(self, path):
        """Run check-boot.py with the board's shipped LLVM baseline: (status, output)."""
        if not os.path.isfile(CHECK_BOOT):
            fail('%s is missing; run this from a complete techo5 checkout' % CHECK_BOOT)
        p = subprocess.run([sys.executable, CHECK_BOOT, '--board', self.board.key, '--system',
                            '--baseline', os.path.join(KERNEL_DIR, self.board.baseline), path],
                           stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        return p.returncode, p.stdout.decode('utf-8', 'replace')

    def check_rootfs(self, want):
        p = self.rootfs
        if not os.path.isfile(p):
            fail('no root filesystem file %s' % p)
        self.rootfs_sha = hash_file(p)
        if want:
            if not SHA_RE.match(want):
                fail('--rootfs-sha256 must be 64 hex digits')
            if want != self.rootfs_sha:
                fail('the root filesystem hash is %s, not the expected %s' % (self.rootfs_sha, want))
        elif self.a.rootfs:
            fail('--rootfs needs --rootfs-sha256 (the hash you expect)')
        self.rootfs_size = os.path.getsize(p)
        try:
            with tarfile.open(p, 'r:gz') as t:
                members, links, total = {}, {}, 0
                for m in t:
                    name = m.name[2:] if m.name.startswith('./') else m.name
                    name = name.rstrip('/')
                    if name.startswith('/') or '..' in name.split('/'):
                        fail('the root filesystem has an unsafe path: %s' % m.name)
                    if m.islnk() and (m.linkname.startswith('/') or '..' in m.linkname.split('/')):
                        fail('the root filesystem has a hard link out of its tree: %s' % m.name)
                    parts = name.split('/')
                    for i in range(1, len(parts)):
                        tgt = links.get('/'.join(parts[:i]))
                        if tgt is not None and (tgt.startswith('/') or '..' in tgt.split('/')):
                            fail('the root filesystem would write through a symbolic link that leaves its tree: %s' % m.name)
                    if m.issym():
                        links[name] = m.linkname
                    if m.isfile():
                        total += m.size
                    members[name] = m

                def has(*names):
                    return any(n in members for n in names)

                def read(n):
                    m = members.get(n)
                    return t.extractfile(m).read() if m is not None and m.isfile() else None
                conf = read('etc/techo5/device.conf')
                krel = read('etc/techo5/kernel-release')
                kbuild = read('etc/techo5/kernel-build')
                daemon = read('usr/local/bin/techo5')
                carried = read(self.board.slot_boot)
                carried_sum = read(self.board.slot_boot + '.sha256')
                krel_s = (krel or b'').decode('utf-8', 'replace').strip()
                # The init checks $root/sbin/init and $root/lib/modules/<release>/...: a file under usr/ counts
                # only when sbin or lib is a symbolic link to it, as in a merged-usr tree.
                def merged(top):
                    return links.get(top, '') in ('usr/' + top, './usr/' + top)

                def init_has(path):
                    top = path.split('/')[0]
                    return has(path) or (merged(top) and has('usr/' + path))
                need = {'sbin/init': init_has('sbin/init')}
                for f in self.board.modules:
                    f = 'lib/modules/%s/%s' % (krel_s, f)
                    need[f] = init_has(f)
                lacking, wrong = unfit_parts(t, members, self.board.parts, self.board.holds)
        except (tarfile.TarError, OSError, EOFError, zlib.error) as e:
            fail('the root filesystem is not a readable .tar.gz: %s' % e)
        self.rootfs_unpacked = total
        lines = [x.strip() for x in (conf or b'').decode('utf-8', 'replace').split('\n')]
        if 'T5_ROOTFS_KEY=' + self.board.rootfs_key not in lines:
            fail('this is not a %s 6.18 root filesystem (T5_ROOTFS_KEY=%s is missing)' % (self.board.key, self.board.rootfs_key))
        if 'KERNEL_UPDATE=1' not in lines:
            fail('the root filesystem does not turn the kernel trial on (KERNEL_UPDATE=1): no rollback would ever run')
        for line in self.board.conf_lines:
            if line not in lines:
                fail('this is not a %s 6.18 root filesystem (%s is missing)' % (self.board.key, line))
        if lacking:
            fail('the root filesystem lacks %s: it was not built whole, and is not installed' % ', '.join(lacking))
        if wrong:
            fail('the root filesystem is not installed: %s' % '; '.join(wrong))
        if not krel_s:
            fail('the root filesystem has no etc/techo5/kernel-release')
        self.kernel_release = krel_s
        for n, present in need.items():
            if not present:
                fail('the root filesystem has no %s: the 6.18 init would refuse the slot' % n)
        marks = self.board.daemon_mark
        if daemon is None or any(m not in daemon for m in (marks if isinstance(marks, tuple) else (marks,))):
            fail("the root filesystem's daemon has no kernel rollback code (too old for this installer)")
        # The daemon puts a 4.9 image back only if it knows it: its pin list holds the images as plain strings.
        self.daemon_pins = {h for h in self.pins if h.encode() in daemon}
        # The init skips a slot whose kernel build id is not the booted kernel's, and the kernel must be the
        # slot's own: one build, one release string.
        if not build_fits((kbuild or b'').decode().strip(), self.build_id):
            fail("the root filesystem is for kernel build '%s' but the boot image is build #%s: they are not from one build"
                 % ((kbuild or b'').decode().strip() or 'none', self.build_id or 'none'))
        if self.build_version != krel_s:
            fail("the boot image is kernel '%s' but the root filesystem is for kernel '%s' (etc/techo5/kernel-release)"
                 % (self.build_version or 'unknown', krel_s))
        if carried is None or carried_sum is None:
            fail('the root filesystem carries no %s with its .sha256: it is not '
                 'a release root filesystem (the daemon could not keep the kernel)' % self.board.slot_boot)
        if sha256_bytes(carried) != self.boot_sha:
            fail('the root filesystem carries a different %s than the one to be written: '
                 'use the two files of one release' % self.board.boot_name)
        if carried_sum.decode('utf-8', 'replace').split()[:1] != [self.boot_sha]:
            fail("the root filesystem's %s.sha256 is not the hash of the boot image to be written" % self.board.boot_name)
        note('root filesystem OK: kernel %s, %d MiB unpacked' % (self.kernel_release, total // 1048576))

    def check_unit(self):
        a = self.a
        rc, out = self.unit.exec('uname -r', timeout=PROBE_SECONDS * 2)
        if rc != 0:
            fail('cannot reach the unit as root over SSH (host %s). Switch SSH on in the unit\'s settings, '
                 'check --host, and give --ssh-key the private key whose public half you installed with '
                 '%s --ssh-key' % (a.host, self.board.installer))
        kver = out.decode().strip()
        if kver.startswith('6.'):
            fail('the unit already runs kernel %s. To go back to 4.9 use, on the unit: techo5 tools kernel '
                 'restore --to-4.9 (it restarts by itself)' % kver)
        if not kver.startswith('4.9.'):
            fail("the unit's kernel is '%s'; this needs the working TECHO5 4.9 kernel" % kver)
        note('kernel: %s' % kver)
        compat = self.text("cat /proc/device-tree/compatible /sys/firmware/devicetree/base/compatible 2>/dev/null | tr '\\000' ' '")
        if not any(self.board.compat_ok(w) for w in compat.split()):
            fail("the device tree says '%s', not mediatek,mt8163: this is not an %s" % (compat, self.board.name))
        cmdline = self.run('cat /proc/cmdline', 'reading the kernel command line')
        words = cmdline.split()
        lcm = [w for w in words if w.startswith('lcm=')]
        if len(lcm) != 1 or not self.board.panel_ok(lcm[0]):
            fail("the panel is %r, not a %s panel: this installer is for the %s only" % (lcm, self.board.key, self.board.name))
        self.check_product()
        note('board: %s' % self.board.key)
        if len(cmdline) >= CMDLINE_STOP:
            fail('the unit\'s kernel command line is %d characters; the boot loader takes 1015. Reboot the unit '
                 'plainly (not from recovery) and run this again' % len(cmdline))
        self.serial, self.cid = self.unit_ident(cmdline)
        self.pin_host()
        note('unit: %s (the eMMC id is read again after every step that writes, and on 6.18)' % self.serial)
        boot = self.part_by_name('boot')
        if boot != BOOT_PART:
            fail('the boot partition is %s, expected %s' % (boot, BOOT_PART))
        sectors = self.run('cat /sys/class/block/%s/size' % BOOT_PART, 'reading the boot partition size')
        if sectors != str(PART_SECTORS):
            fail('%s is %s sectors, expected %d (16 MiB)' % (BOOT_PART, sectors, PART_SECTORS))
        note('boot partition: %s, %d sectors' % (BOOT_PART, PART_SECTORS))
        # What this tool never writes must at least look as it should.
        misc = self.part_by_name('MISC')
        if misc != MISC_PART:
            fail('MISC is %s, expected %s' % (misc, MISC_PART))
        # Exactly 4096 bytes read, all zero: a short or failed read hashes to something else.
        got = self.run('dd if=/dev/%s bs=4096 count=1 2>/dev/null | sha256sum' % misc, 'reading MISC').split()[:1]
        if got != [ZERO_4K]:
            fail("MISC's first 4 KiB could not be read whole, or are not zero: a boot command there could send the unit elsewhere. "
                 'Reboot the unit plainly and run this again')
        udata = self.part_by_name('userdata')
        mnt = self.text("grep ' /data ' /proc/mounts").split(' ')[0]
        if udata != self.board.data_part or mnt != '/dev/' + self.board.data_part:
            fail('/data is %r on %s, expected /dev/%s' % (mnt, udata, self.board.data_part))
        magic = self.text('dd if=/dev/%s bs=1 skip=1080 count=2 2>/dev/null | od -An -tu2' % self.board.data_part).strip()
        if magic != '61267':
            fail('/data has no ext4 superblock (magic %r)' % magic)
        inc = self.text('dd if=/dev/%s bs=1 skip=1120 count=4 2>/dev/null | od -An -tu4' % self.board.data_part).strip()
        if not inc.isdigit():
            fail('cannot read the ext4 feature flags of /data')
        if int(inc) & 0x10000 or int(inc) & 0x20000:
            fail("/data has an ext4 'encrypt' or 'casefold' feature that the 6.18 kernel cannot mount")
        note('MISC: first 4 KiB zero; /data: ext4 (%s), no encrypt or casefold feature' % ('/dev/' + self.board.data_part))
        self.check_parts(lcm[0], kver, words)
        # TECHO5 runs from slot a or b, healthy, and nothing is on trial.
        self.record = self.store_record()
        active, state_a, state_b = self.record
        if active not in ('a', 'b'):
            fail("/store/active says '%s': TECHO5 is not running from slot a or b. Install it with %s first" % (active, self.board.installer))
        st = state_a if active == 'a' else state_b
        if st != 'good':
            fail("slot %s is '%s', not good: wait until it settles or fix it first" % (active, st or 'unreadable'))
        note('TECHO5 runs from slot %s (state good); no kernel state in %s, nothing on trial' % (active, KDIR))
        if self.exists(KDIR + '/state'):
            cur = self.text('cat %s/state' % KDIR)
            if cur.startswith('trial'):
                fail('a kernel is on trial (%s): wait until it settles, or put it back with --abort' % cur)
            fail("a kernel state is already there (%s). If an earlier run of this installer stopped, run it "
                 "again with --abort; otherwise look at it with: techo5 tools kernel status" % cur)
        if not self.store_ro():
            fail('/store is not read-only; look at it before anything else')
        self.check_chose()
        # The 6.18 init reads /data without replaying its journal for the FPGA program: 4.9's shutdown must
        # end with umount -a -r, as the unit's plain reboot does. Checked here, before anything is written.
        if not self.ok("grep -q '^::shutdown:.*/techo5/shutdown[.]sh$' /etc/inittab && grep -q '^umount -a -r' /etc/techo5/shutdown.sh"):
            fail("4.9's shutdown does not end with umount -a -r: the first 6.18 boot might not see the FPGA "
                 'program. Nothing was written')
        note("shutdown ends with umount -a -r (the unit's plain reboot flushes /data)")
        note('slots: active=%s a=%s b=%s' % self.record)
        # Room: the same rules as cronos-618-slot.sh used.
        sfree = self.free_kb('/store')
        if sfree * 1024 <= self.rootfs_unpacked * 2:
            fail('/store has %d MiB free; the root filesystem needs %d MiB' % (sfree // 1024, self.rootfs_unpacked * 2 // 1048576))
        dfree = self.free_kb('/data')
        need = self.rootfs_size * 2 + 104857600 + 3 * PART_BYTES   # and the 4.9 image twice, the 6.18 image once
        if dfree < MIN_DATA_KB or dfree * 1024 <= need:
            fail('/data has %d MiB free; this needs %d MiB' % (dfree // 1024, need // 1048576 + 1))
        note('room: /store %d MiB, /data %d MiB free' % (sfree // 1024, dfree // 1024))

    # -------------------------------------------------------------- hardware parts

    def read_facts(self, lcm, words):
        """What the running 4.9 system shows of the unit's parts. Only reads."""
        m = re.match(r'lcm=(?:[0-9]+-)?([A-Za-z0-9_]+)$', lcm)
        i2c = {}
        for line in self.text(I2C_CMD).split('\n'):
            f = line.split()
            if len(f) >= 2 and re.fullmatch(r'[0-9]+-[0-9a-f]{4}', f[0]):
                i2c[f[0]] = f[1]
        die = die_from = glass = glass_log = None
        # The bootloader tells the kernel which glass it found (nt35521_id=), so that comes before the log.
        for w in words:
            if re.fullmatch(r'nt35521_id=[0-3]', w):
                glass = int(w[-1])
        for cmd, source in ((LOG_CMD, "this start's kernel log"), (SAVED_LOG_CMD, 'a kept copy of an earlier kernel log')):
            log = self.text(cmd)
            dies = re.findall(r'DIE_ID = ([0-9]{1,2}), DIE_REV = ([0-9]{1,3})\b', log)
            ids = re.findall(r'\[HX8379c\] panel id ([0-3])\b', log)
            if ids and cmd == LOG_CMD:
                glass_log = int(ids[-1])         # this start's, to hold against the command line
            if die is None and dies:
                die, die_from = (int(dies[-1][0]), int(dies[-1][1])), source
            if glass is None and ids:
                glass = int(ids[-1])
            if die is not None and glass is not None:
                break
        if die is None:
            die = self.kept_die()
            die_from = die and "this computer's record of an earlier run"
        return {'lcm': m.group(1) if m else lcm, 'revision': self.text(REVISION_CMD) or None, 'i2c': i2c,
                'die': die, 'die_from': die_from, 'glass': glass,
                'glass_log': glass_log}

    def kept_die(self):
        """What an earlier real run read on this unit (the same eMMC id), or None."""
        try:
            with open(os.path.join(self.a.backups, self.serial, CPU_SEEN), encoding='ascii') as f:
                m = re.fullmatch(r'([0-9a-f]+) ([0-9]{1,2}) ([0-9]{1,3})\n', f.read())
        except (OSError, UnicodeError):
            return None
        return (int(m.group(2)), int(m.group(3))) if m and m.group(1) == self.cid else None

    def keep_die(self, die):
        if self.dry:
            return
        folder = os.path.join(self.a.backups, self.serial)
        os.makedirs(folder, exist_ok=True)
        path = os.path.join(folder, CPU_SEEN)
        with open(path + '.part', 'w', encoding='ascii') as f:
            f.write('%s %d %d\n' % (self.cid, die[0], die[1]))
        os.replace(path + '.part', path)

    def check_parts(self, lcm, kver, words):
        """Every part of the board's table, before anything is written: tested goes on, built but not tested asks,
        not supported stops."""
        b = self.board
        facts = self.read_facts(lcm, words)
        if facts['die'] is None:
            fail("the CPU supply's chip version (the DIE_ID line) is not in the kernel log or in the kept copies of it, "
                 'and it is not guessed. %s Restart the Echo (it stays on 4.9), then run this again within a few '
                 'minutes: 4.9 prints the line once, at start, and its small log soon moves past it. A real run keeps '
                 'it for next time. Nothing was written. If the line is still missing, please open an issue:\n  %s'
                 % (CPU_RULE, issue_url(self)))
        self.keep_die(facts['die'])
        found = [(p.label,) + p.judge(facts) for p in b.hardware]
        results = [r for _, _, r in found]
        worst = NOT if NOT in results else BUILT if BUILT in results else TESTED
        note('parts:')
        for label, value, result in found:
            note('  %s: %s (%s)' % (label, value, RESULT_TEXT[result]))
        report = self.report = self.parts_report(found, worst, kver, facts)
        # A unit that goes no further, or may not, has its report saved now; a tested one with its backup.
        where = self.save_report() if worst != TESTED else None
        note('result: %s%s' % (RESULT_TEXT[worst], ', report in %s' % where if where else ''))
        if self.dry:
            print(report)
        if worst == NOT:
            bad = [(p.key, l, v) for p, (l, v, r) in zip(b.hardware, found) if r == NOT]
            lines = ['  %s: %s. %s.' % (l, v, 'It could not be read' if v == 'not found'
                                        else WHY_NOT.get(k, 'TECHO5 does not know this part')) for k, l, v in bad]
            if any(k == 'cpu' for k, _, _ in bad):
                lines.append(CPU_RULE)
            fail('this %s has hardware that is not supported on 6.18, so it stays on 4.9:\n%s\nNothing was written. '
                 'There is no option to install anyway. Please open an issue so we can build it in.\n%s\n  %s'
                 % (b.name, '\n'.join(lines), paste_what(where), issue_url(self)))
        if worst == BUILT:
            self.confirm_untested(found, where)

    def parts_report(self, found, worst, kver, facts):
        """The report: parts, versions and results. Only values that passed the table or its shape are in it: no
        serial, address, name or id of the unit."""
        kernel = kver if re.fullmatch(r'4\.9\.[0-9]+(-g[0-9a-f]+)?', kver) else '4.9'
        lines = ['TECHO5 Linux 6.18 parts report', 'board: %s (%s)' % (self.board.key, self.board.name),
                 'installer: %s' % installer_line(self.board), 'release: %s' % release_word(self.version),
                 '4.9 kernel: %s' % kernel, 'result: %s' % RESULT_TEXT[worst],
                 'cpu supply read from: %s' % facts['die_from'], '']
        lines += ['%s: %s - %s' % (label, value, RESULT_TEXT[result]) for label, value, result in found]
        return '\n'.join(lines) + '\n'

    def save_report(self):
        """Beside the unit's backup; a dry run writes nothing there and only shows it."""
        if self.dry or not self.report:
            return None
        folder = os.path.join(self.a.backups, self.serial)
        os.makedirs(folder, exist_ok=True)
        path = os.path.join(folder, PARTS_REPORT)
        with open(path, 'w', encoding='utf-8') as f:
            f.write(self.report)
        return report_shown(self.a.backups)

    def confirm_untested(self, found, where):
        lines = ['WARNING: nobody has run 6.18 on this:']
        lines += ['  %s: %s' % (label, value) for label, value, result in found if result == BUILT]
        lines += ['What could go wrong: that part may not work (a dark screen, no sound, no touch), or 6.18 may not '
                  'start.',
                  'What you lose: nothing is erased. The boot partition is replaced (your 4.9 image is kept, on the '
                  'unit and on this computer) and 6.18 goes into its own slot, 618. The 4.9 system stays.',
                  'The way back to 4.9: on the unit, techo5 tools kernel restore --to-4.9; if 6.18 never answers,',
                  '  %s; if the screen stays dark, the rescue in %s.' % (self.abort_command(), self.board.rescue_link),
                  'We want to hear how it goes, good or bad.', paste_what(where), 'Open an issue:',
                  '  ' + issue_url(self)]
        for l in lines:
            note(l)
        if self.dry:
            note('dry run: a real run asks to type UNTESTED (or --untested-parts) here')
            return
        if getattr(self.a, 'untested_parts', False):
            self.untested = True
            return
        if not interactive():
            fail('nobody is at the terminal to accept untested parts: pass --untested-parts to go on. Nothing was written')
        if input('   Type UNTESTED to go on: ').strip() != 'UNTESTED':
            fail('stopped; nothing was changed on the unit')
        self.untested = True

    # -------------------------------------------------------------- 2. backup

    def unit_ident(self, cmdline=None):
        """(serial, eMMC id) of the unit that answers: the serial from the command line, the eMMC id from the
        card. Both are read again before every write, and the eMMC id again on 6.18 (its command line has no
        serial), so a different unit answering at the same address is noticed."""
        if cmdline is None:
            cmdline = self.run('cat /proc/cmdline', 'reading the kernel command line')
        serial = ''
        for w in cmdline.split():
            if w.startswith('androidboot.serialno='):
                serial = w.split('=', 1)[1]
        cid = self.text('cat /sys/block/mmcblk0/device/cid')
        if not re.match(r'^[0-9a-fA-F]{16,}$', cid):
            fail("cannot read this unit's eMMC id: not going on, since nothing could tell it apart from another unit")
        serial = re.sub(r'[^A-Za-z0-9_-]', '', serial or cid[:16]) or 'unit'
        return serial, cid.lower()

    def pin_host(self, force=False, update=True, alias=None):
        """The host key seen on first contact is kept in backups/<serial>/known_hosts (a real run), and every
        later connection must match it. A key kept from an earlier run that differs is a refusal."""
        pin = getattr(self.unit, 'pin_to', None)
        if (self.dry and not force) or pin is None:
            return
        kept = os.path.join(self.a.backups, self.serial, 'known_hosts')
        had = os.path.exists(kept)
        if update:
            pin(kept)
            if getattr(self.unit, 'pin_wrote', False):
                self.keep_host_alias(os.path.dirname(kept))       # the pin and its address change together
        else:
            pin(kept, update=False, alias=alias)
        rc, _ = self.unit.exec('uname -r', timeout=PROBE_SECONDS * 2)
        if rc != 0:
            if not update:
                fail('the SSH host key kept in %s does not match this connection (%s%s), or the unit stopped '
                     'answering. This tool never changes that file. If it is the same unit and its key really changed, '
                     'check the key on the unit itself, replace that file by hand with the line "<address> <type> <key>" '
                     'you verified, and run this again. Nothing was changed.'
                     % (kept, self.a.host618 or self.a.host if getattr(self.a, 'host618', None) else self.a.host,
                        (', looked up as %s' % alias) if alias else ''))
            if had:
                fail('the SSH host keys kept in %s from an earlier run do not match this connection. They are kept '
                     'by address, so the likeliest cause is that this unit has a new address (%s) since then; '
                     'the unit\'s key changing, or the unit stopping, are the others. Nothing was written. If it is the '
                     'same unit, give its key with --ssh-host-key "<type> <base64>" (read it off the unit), or '
                     'remove that file (or just its line) and run this again' % (kept, self.a.host))
            fail('the unit stopped answering right after it was identified; nothing was written')

    def keep_host_alias(self, folder):
        """backups/<serial>/host-alias = the address the kept SSH host key is recorded under (this run's), written
        by a temporary file and a rename, and read back. --finish-choice looks the key up under it."""
        path = os.path.join(folder, 'host-alias')
        with open(path + '.part', 'w') as f:
            f.write(self.a.host + '\n')
        os.replace(path + '.part', path)
        if open(path).read() != self.a.host + '\n':
            fail('%s does not read back' % path)

    def verify_identity(self):
        """Before each step that writes: still the same unit, still on 4.9 (the host key is strict by now)."""
        if self.dry:
            return
        serial, cid = self.unit_ident()
        if (serial, cid) != (self.serial, self.cid):
            fail('the unit at this address is not the one the checks ran on (serial or eMMC id changed). '
                 'Nothing more was written; look at it, and run --abort if the unit is the right one')

    def chose_records(self):
        """What says this unit should stay on 4.9: the owner's chose-4.9 mark, and this kernel in the bad list.
        Reads are checked: a file that cannot be read stops the run, it is not "no entry"."""
        found = []
        if self.exists(KDIR + '/chose-4.9'):
            found.append(KDIR + '/chose-4.9 exists')
        bad = self.read_checked(KDIR + '/bad')
        if bad is not None and self.boot_sha in bad.split():
            found.append('this kernel is in %s/bad' % KDIR)
        return found

    def slot_still_there(self):
        """Loosely: a good 618/618b slot and the stored FPGA program are on the unit. Only a hint: whether
        `techo5 tools kernel restore --to-6.18` would really take it back is that command's to say, and a
        guess here would only recreate the circle of each tool sending the owner to the other."""
        name, length, sha = self.load_known_fpga()
        fw = '%s/%s' % (FWDIR, name)
        if not (self.ok('[ -f %s ]' % fw) and self.text('wc -c < %s' % fw).strip() == str(length)
                and self.text('sha256sum < %s' % fw).split()[:1] == [sha]):
            return None
        for s in ('618', '618b'):
            d = '/store/slots/%s' % s
            if self.strict_text('cat %s.state 2>/dev/null || true' % d) != 'good':
                continue
            if self.ok('{ [ -x %s/sbin/init ] || [ -L %s/sbin/init ]; } && '
                       '[ -f %s/%s ] && [ -f %s/%s.sha256 ] && [ -f %s/etc/techo5/kernel-release ]'
                       % (d, d, d, self.board.slot_boot, d, self.board.slot_boot, d)):
                return s
        return None

    def check_chose(self):
        """A unit that chose 4.9 on purpose, or whose 6.18 kernel failed before, is not put on 6.18 behind its back:
        running this installer is the owner's choice of 6.18, asked as a typed CHOOSE-6.18 (--choose-618 for
        scripts). It never refuses on a guess about another tool; when a 6.18 slot is still on the unit the question
        says that `restore --to-6.18` may be quicker. The records are removed only once 6.18 answers (check()),
        so a stop, a failure, a rollback or --abort keeps them."""
        found = self.chose_records()
        self.clear_choice = False
        if not found:
            return
        lines = ['This unit chose 4.9 before, or this 6.18 kernel failed its trial on it (%s).' % '; '.join(found),
                 'Going on is your choice of 6.18: that earlier choice is cleared once 6.18 answers after the reboot.']
        slot = self.slot_still_there() if self.board.to618 else None
        if slot:
            lines.append('A 6.18 slot is still on the unit; on the unit, techo5 tools kernel restore --to-6.18 may be '
                         'quicker: stop here to use it.')
        if self.dry:
            for l in lines:
                note(l)
            note('dry run: a real run asks to type CHOOSE-6.18 (or --choose-618) here')
        elif not getattr(self.a, 'choose_618', False):
            if not interactive():
                fail('%s\nNobody is at the terminal to answer: pass --choose-618 to go on without asking' % '\n'.join(lines))
            for l in lines:
                print('   ' + l)
            if input('   Type CHOOSE-6.18 to go on: ').strip() != 'CHOOSE-6.18':
                fail('stopped; nothing was changed on the unit')
        # The answer may have taken a while: the slots must still be what the checks saw and validated.
        if self.record and self.store_record() != self.record:
            fail('slots a/b or /store/active changed while this waited for the answer; nothing was written')
        self.clear_choice = True

    def pending_choice_text(self):
        """For a message when 6.18 did not answer: the earlier choice is still recorded, and the one command that
        clears it (no shell is ever printed for editing the unit's state files)."""
        if not self.clear_choice:
            return ''
        return ('\nThe earlier 4.9 choice is still recorded (%s/chose-4.9, and this kernel in %s/bad). If the unit went '
                'back to 4.9 it keeps that choice. Once 6.18 runs, finish it with this command, which checks that it '
                'is the same unit running 6.18 and clears only that choice:\n  %s' % (KDIR, KDIR, self.reach_command('--finish-choice')))

    def clear_chose_records(self):
        """The chose-4.9 mark and this kernel's line in the bad list go, each checked; True when both are gone. The
        bad list is read first (checked) and every line must be a hash; if that fails nothing at all is removed. Every
        other entry is kept: the remaining set is written and read back and must equal what was meant. A failure is
        said, not hidden."""
        errors = []
        remain = lines = None
        try:
            bad = self.read_checked(KDIR + '/bad')
            if bad is not None:
                lines = [l for l in bad.split('\n') if l != '']
                if any(not SHA_RE.match(l) for l in lines):
                    fail('%s/bad holds a line that is not a hash; it is left as it is' % KDIR)
                remain = [l for l in lines if l != self.boot_sha]
        except Fail as e:
            errors.append(str(e))
        if not errors:
            try:
                self.run('rm -f %s/chose-4.9 && sync' % KDIR, 'removing the chose-4.9 mark')
                if self.exists(KDIR + '/chose-4.9'):
                    fail('%s/chose-4.9 is still there' % KDIR)
            except Fail as e:
                errors.append(str(e))
            try:
                if lines is not None and len(remain) != len(lines):
                    if remain:
                        self.put_text(KDIR + '/bad', '\n'.join(remain))
                        back = self.read_checked(KDIR + '/bad')
                        if back is None or back.split('\n') != remain + ['']:
                            fail('%s/bad does not read back as the remaining entries' % KDIR)
                    else:
                        self.run('rm -f %s/bad && sync' % KDIR, 'removing the bad list')
                        if self.exists(KDIR + '/bad'):
                            fail('%s/bad is still there' % KDIR)
            except Fail as e:
                errors.append(str(e))
        if errors:
            note('could not clear the earlier 4.9 choice (%s): 6.18 runs, but its updates refuse until it is gone; run '
                 'again with --finish-choice once that is fixed' % '; '.join(errors))
        else:
            note('the earlier 4.9 choice is cleared')
        return not errors

    def check_product(self):
        """The running 4.9 system names the board too, where the panel alone does not say enough."""
        if self.board.product and not self.ok("grep -qx 'T5_PRODUCT=\"%s\"' /etc/techo5/device.conf" % self.board.product):
            fail('/etc/techo5/device.conf on the unit does not say T5_PRODUCT="%s": this installer is for the %s only'
                 % (self.board.product, self.board.name))

    def know_own_49(self, im, ext, sha):
        """On a board whose 4.9 boot image is built per unit: the image in the partition is this unit's own way back
        when it is shaped as TECHO5's 4.9 one (the same rule as techo549 in echod, plus the kernel's banner)."""
        if 'techo5=linux' not in im['cmdline'].split():
            fail("the boot partition's image has no techo5=linux on its command line: it is not TECHO5's 4.9 boot "
                 'image. Nothing was written')
        if not image_version(ext).startswith('4.9.'):
            fail("the boot partition's image is kernel '%s', not 4.9. Nothing was written" % (image_version(ext) or 'unknown'))
        self.pins = {sha: "this unit's own 4.9 image"}

    def record_own_49(self, sha):
        """The unit's record of its own 4.9 image, without which the 6.18 daemon would not put it back."""
        path = KDIR + '/' + OWN_49
        self.put_text(path, sha)
        self.drop_caches()
        if self.read_checked(path) != sha + '\n':
            fail('%s on the unit does not read back; nothing was flashed' % path)
        note("recorded the unit's own 4.9 image in %s" % path)

    def load_own_49(self):
        """For --abort: the 4.9 images an earlier run recorded for this unit, on this computer and on the unit."""
        texts = [self.read_checked(KDIR + '/' + OWN_49)]
        kept = os.path.join(self.a.backups, self.serial, OWN_49)
        if os.path.isfile(kept):
            texts.append(open(kept).read())
        self.pins = {t.strip(): "this unit's own 4.9 image" for t in texts if t and SHA_RE.match(t.strip())}

    def read_partition(self, dest):
        """The boot partition into a file, checked: 16 MiB, a boot image, one this installer pins."""
        rc, _ = self.unit.exec('cat %s' % BOOT_DEV, stdout=dest, timeout=1200)
        if rc != 0:
            fail('could not read the boot partition')
        b = open(dest, 'rb').read()
        if len(b) != PART_BYTES:
            fail('read %d bytes of the boot partition, expected %d' % (len(b), PART_BYTES))
        if behind_microloader(b):
            fail('the boot partition starts with a microloader, which an older or different unlock puts in front '
                 'of the boot image. TECHO5 on Linux 6.18 does not start behind it. Nothing was written to the '
                 'Show, and it runs as before. To change that:\n'
                 '   1. Flash amonet-cronos-v2.0.1.zip in TWRP.\n'
                 '   2. Put the Show in fastboot and run: fastboot flash boot techo5-boot-<version>.img\n'
                 '      Take that file from the TECHO5 release this Show runs. Then run: fastboot continue\n'
                 '   3. When TECHO5 is back, run this installer again.\n'
                 '   Do not run install-show.py again: it is for a Show without TECHO5. More is in docs/install.md, '
                 'under "Unlocked before v2.0.0?"')
        try:
            im = parse_image(b)
        except Fail as e:
            fail('%s. The boot partition does not start the way a TECHO5 boot image does, so this installer '
                 'could not put it back later. An unlock that changes the start of the partition can cause '
                 'this. Nothing was written to the Show, and it runs as before. Report this on the issue '
                 'tracker, with how the Show was unlocked' % e)
        if im['extent'] > len(b):
            fail('the boot image in the partition claims %d bytes' % im['extent'])
        ext = b[:im['extent']]
        sha = sha256_bytes(ext)
        if self.board.unit49:
            self.know_own_49(im, ext, sha)
        if sha not in self.pins:
            fail("the boot partition holds an image this installer does not know (%s, %d bytes): it is not "
                 "a 4.9 TECHO5 boot image from a release, so it could not be put back by the rollback. Nothing "
                 "was written. If you installed TECHO5 with %s from a release, report this hash "
                 "on the issue tracker" % (sha, im['extent'], self.board.installer))
        return b, ext, sha

    def backup(self):
        step('backup')
        folder = os.path.join(self.a.backups, self.serial)
        if self.dry:
            self.tmp = tempfile.TemporaryDirectory()
            folder = self.tmp.name
        else:
            os.makedirs(folder, exist_ok=True)
            # The eMMC id of this unit, kept beside its backups: --finish-choice (on 6.18, where the command line has
            # no serial) finds the unit's folder by it, and refuses any other unit.
            alias_file = os.path.join(folder, 'host-alias')
            if not os.path.exists(alias_file):          # the address the kept SSH host key is recorded under
                with open(alias_file, 'w') as f:
                    f.write(self.a.host + '\n')
            uid = os.path.join(folder, 'unit-id')
            if os.path.exists(uid):
                if open(uid).read().split()[:1] != [self.cid]:
                    fail('%s names another unit than the one that answers: this folder is not this unit\'s. Nothing was written' % uid)
            else:
                with open(uid, 'w') as f:
                    f.write(self.cid + '\n')
            note('hardware parts report: %s' % self.save_report())
        full = os.path.join(folder, 'boot-p9-full.img')
        way = os.path.join(folder, 'way-back-4.9.img')
        part_file = full + '.new'
        b, ext, sha = self.read_partition(part_file)
        if not self.board.unit49 and sha not in self.daemon_pins:
            os.remove(part_file)
            fail("the 6.18 daemon in this root filesystem does not know this unit's 4.9 image (%s), so it could "
                 "not roll back to it. Use a newer release's files. Nothing was written" % sha[:12])
        # The live partition must still read the same: the stream was faithful and nothing moved.
        if self.boot_head_sha(len(ext)) != sha:
            os.remove(part_file)
            fail('the boot partition reads differently the second time; nothing was written')
        if not self.dry:
            for path, want_len, want_sha in ((way, len(ext), sha), (full, PART_BYTES, None)):
                if not os.path.exists(path):
                    continue
                old = open(path, 'rb').read()
                bad = len(old) != want_len
                if not bad and want_sha is None:      # the full partition: its image at its extent must be this one
                    try:
                        bad = sha256_bytes(old[:parse_image(old)['extent']]) != sha
                    except Fail:
                        bad = True
                elif not bad:
                    bad = sha256_bytes(old) != want_sha
                if bad:
                    os.remove(part_file)
                    fail('%s already exists but is not the 4.9 image read from this unit; it is a kept backup and '
                         'is not overwritten. Look at it, move it away, and run this again' % path)
        note('boot partition is the pinned 4.9 image %s (%d bytes of 16 MiB)' % (sha[:12], len(ext)))
        self.way_sha, self.way_len = sha, len(ext)
        if self.dry:
            self.full_file, self.way_file = part_file, way
            with open(way, 'wb') as f:
                f.write(ext)
            note('dry run: the real run keeps the 4.9 image in %s and on the unit as %s' % (self.a.backups + '/' + self.serial, WAY_BACK))
            return
        # Keep: the full partition (the rescue image) and the 4.9 image at its own length.
        if not os.path.exists(full):
            os.replace(part_file, full)
        else:
            os.remove(part_file)
        if not os.path.exists(way):
            with open(way + '.part', 'wb') as f:
                f.write(ext)
            os.replace(way + '.part', way)
        self.verify_input(way, len(ext), sha)
        if self.board.unit49:
            kept = os.path.join(folder, OWN_49)
            with open(kept + '.part', 'w') as f:
                f.write(sha + '\n')
            os.replace(kept + '.part', kept)
        self.full_file, self.way_file = full, way
        note('kept on this computer: %s, %s' % (full, way))
        # And on the unit, once; an existing one must be the pinned image already.
        self.verify_identity()
        self.wrote = True
        self.run('mkdir -p %s' % KDIR, 'making ' + KDIR)
        if self.exists(WAY_BACK):
            have = self.unit_sha(WAY_BACK)
            if have != sha:
                fail('%s on the unit is not the pinned 4.9 image of this unit (%s). It is a kept backup and '
                     'is not overwritten: look at it first' % (WAY_BACK, have))
            note('%s is already on the unit and matches' % WAY_BACK)
        else:
            self.put(way, WAY_BACK, 'the 4.9 image')
            if self.unit_sha(WAY_BACK) != sha:
                self.unit.exec('rm -f %s' % WAY_BACK)
                fail('the 4.9 image on the unit does not read back; the copy was removed. Nothing else was written')
        # Three copies agree: partition, this computer's file, the unit's file.
        if not (self.boot_head_sha(len(ext)) == hash_file(way) == self.unit_sha(WAY_BACK) == sha):
            fail('the three copies of the 4.9 image do not agree; stopping before anything else is written')
        note('three copies agree: partition, %s, unit %s (%s)' % (way, WAY_BACK, sha[:12]))
        if self.board.unit49:
            self.record_own_49(sha)

    def verify_input(self, path, length, sha):
        """The exact file about to be streamed into the boot partition: its length and SHA-256, checked
        right before the write."""
        if not os.path.isfile(path) or os.path.getsize(path) != length or hash_file(path) != sha:
            fail('%s is not the %d-byte image with hash %s; it is not written to the boot partition' % (path, length, sha[:12]))

    # -------------------------------------------------------------- 3. vendor

    def vendor(self):
        # The 4.9 installer already put this unit's own vendor tree (speaker tuning, Wi-Fi and Bluetooth
        # firmware and drivers) into /store/vendor, and echod's 4.9 boot copies it into every slot; the
        # 6.18 init reads the firmware from /store/vendor too (sysinit-lib.sh sl_stage_fw) and the
        # audio tuning from the same tree. So nothing is written here, only checked.
        step('vendor')
        act = self.text('cat /store/active')
        # xargs -r: with no files sha256sum would hash its empty stdin and an empty folder would read as one file
        cmd = 'cd %s/etc/audio-algorithms 2>/dev/null && find . -type f | sort | xargs -r sha256sum'
        ours = self.text(cmd % '/store/vendor')
        theirs = self.text(cmd % ('/store/slots/%s/vendor' % act))
        if not ours:
            fail('/store/vendor/etc/audio-algorithms is empty or missing: 6.18 would play untuned. Install '
                 'TECHO5 on this unit again with %s (it keeps the unit\'s own tuning)' % self.board.installer)
        if ours != theirs:
            fail("/store/vendor's speaker tuning differs from slot %s's: look at the unit before going on" % act)
        fw = self.text(self.board.wifi_count)
        if not fw.isdigit() or int(fw) < self.board.wifi_need:
            fail('/store/vendor/firmware has no %s: 6.18 Wi-Fi needs it' % self.board.wifi_what)
        note('vendor OK: %d tuning files, %s Wi-Fi firmware files' % (len(ours.split('\n')), fw))

    # -------------------------------------------------------------- 4. fpga

    def load_known_fpga(self):
        spec = importlib.util.spec_from_file_location('extract_fpga', EXTRACT_FPGA)
        mod = importlib.util.module_from_spec(spec)
        sys.dont_write_bytecode = True
        spec.loader.exec_module(mod)
        name = self.board.fpga_name
        length, sha = mod.KNOWN[name]
        return name, length, sha

    def extract_fpga(self, boot_file, outdir):
        """extract_fpga.py on the 4.9 image, for this board's program: (status, output). A 2nd gen
        Show 5's 4.9 kernel carries the 1st gen's program (v193) too, before its own."""
        p = subprocess.run([sys.executable, '-I', EXTRACT_FPGA, boot_file, outdir, self.board.fpga_name],
                           stdin=subprocess.DEVNULL,
                           stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        return p.returncode, p.stdout.decode('utf-8', 'replace')

    def fpga(self):
        step('fpga')
        name, length, sha = self.fw = self.load_known_fpga()
        out = tempfile.mkdtemp(prefix='fpga-')
        try:
            rc, msg = self.extract_fpga(self.way_file, out)
            if rc != 0:
                fail("extract_fpga.py refused this unit's 4.9 boot image; the unit stays on 4.9 and nothing "
                     'was changed:\n   %s' % msg.strip().replace('\n', '\n   '))
            f = os.path.join(out, name)
            if not os.path.isfile(f) or os.path.getsize(f) != length or hash_file(f) != sha:
                fail("the program extracted from this unit's boot image does not match the pin (%s)" % sha[:12])
            note('extracted the unit\'s own microphone FPGA program: %s, %d bytes, %s' % (name, length, sha[:12]))
            if self.dry:
                note('dry run: the real run stores it in %s' % FWDIR)
                return
            self.verify_identity()
            # Staged in /run (a tmpfs only root can write), never /tmp: a script root runs from /tmp could be
            # swapped by any program on the unit between the copy and the run (4.9 has no protected_regular).
            self.put(f, '/run/' + name, 'the FPGA program')
            self.put(INSTALL_FPGA_FW, '/run/install-fpga-fw.sh', 'install-fpga-fw.sh')
            rc, _ = self.unit.exec('sh /run/install-fpga-fw.sh %s/run/%s; rc=$?; rm -f /run/%s /run/install-fpga-fw.sh; exit $rc'
                                   % ('' if self.board.key == 'cronos' else '--board %s ' % self.board.key, name, name), timeout=300)
            if rc != 0:
                fail('install-fpga-fw.sh refused on the unit: the unit stays on 4.9')
            if self.unit_sha('%s/%s' % (FWDIR, name)) != sha:
                fail('the FPGA program on /data does not read back')
            note('FPGA program stored in %s and read back' % FWDIR)
        finally:
            for fn in os.listdir(out):
                os.remove(os.path.join(out, fn))
            os.rmdir(out)

    # -------------------------------------------------------------- 5. slot

    def slot(self):
        step('slot')
        if self.dry:
            note('dry run: would unpack %s into %s on /store (read-write only for that), mark it good, '
                 'and compare slots a/b and /store/active before and after' % (os.path.basename(self.rootfs), SLOT))
            return
        self.verify_identity()
        if self.store_record() != self.record:
            fail('slots a/b or /store/active changed since the checks; nothing was changed in the slots')
        note('copying the root filesystem to the unit (%d MiB)' % (self.rootfs_size // 1048576))
        self.put(self.rootfs, STAGE, 'the root filesystem')
        if self.unit_sha(STAGE) != self.rootfs_sha:
            self.unit.exec('rm -f %s' % STAGE)
            fail('the copy of the root filesystem on the unit does not match; it was removed')
        note('unpacking into %s (/store is writable only for this)' % SLOT)
        script = (
            'set -e\n'
            'ro() { sync; mount -o remount,ro /store; }\n'
            'trap ro EXIT\n'
            "trap 'ro; exit 1' HUP INT TERM\n"
            'mount -o remount,rw /store\n'
            'rm -rf @S@.new @S@.old\n'
            'mkdir @S@.new\n'
            'tar -xzf @STAGE@ -C @S@.new\n'
            "grep -q '^T5_ROOTFS_KEY=@KEY@$' @S@.new/etc/techo5/device.conf\n"
            'test -s @S@.new/etc/techo5/kernel-release\n'
            '[ ! -e @S@ ] || mv @S@ @S@.old\n'
            'mv @S@.new @S@\n'
            'rm -rf @S@.old\n'
            'rm -rf @S@b @S@b.new @S@b.old @S@b.state /store/active618\n'
            'echo good > @S@.state.part\n'
            'sync\n'
            'mv @S@.state.part @S@.state\n'
            'sync\n'
            'test "$(cat @S@.state)" = good'
        ).replace('@S@', SLOT).replace('@STAGE@', STAGE).replace('@KEY@', self.board.rootfs_key)
        rc, _ = self.unit.exec(script, timeout=1200)
        self.unit.exec('rm -f %s' % STAGE)
        if rc != 0:
            if not self.store_ro():
                note('WARNING: /store may still be read-write; reboot the unit plainly before anything else')
            fail('unpacking on the unit failed (the staged copy was removed). Slots a and b were not touched; '
                 'run --dry-run, then try again, or remove %s by hand' % SLOT)
        if not self.store_ro():
            fail('/store is not read-only again; check it before anything else')
        if self.store_record() != self.record:
            fail("slots a/b or /store/active changed: now '%s', was '%s'" % (self.store_record(), self.record))
        if self.strict_text('cat %s.state' % SLOT) != 'good':
            fail('%s.state is not good' % SLOT)
        if not self.ok('grep -qx KERNEL_UPDATE=1 %s/etc/techo5/device.conf' % SLOT):
            fail('slot 618 does not turn the kernel trial on: no rollback would ever run')
        if self.text('cat %s/etc/techo5/kernel-release' % SLOT) != self.kernel_release:
            fail("slot 618's kernel-release is not the one in the tarball")
        note('slot 618 installed, good, kernel %s; slots a/b and /store/active unchanged' % self.kernel_release)

    # -------------------------------------------------------------- 6. seed, 7. flash

    def state_line(self):
        return 'trial %d %s %d %s' % (TRIES, self.boot_sha, self.boot_size, self.boot_sha)

    def seed(self):
        step('seed')
        if self.dry:
            note('dry run: would copy the 4.9 image to %s/prev.img and write %s/state = "%s"'
                 % (KDIR, KDIR, self.state_line()))
            return
        self.verify_identity()
        if not self.clear_choice and self.chose_records():
            self.check_chose()
        if self.exists(KDIR + '/state'):
            fail('%s/state exists; run --abort first' % KDIR)
        # The 6.18 image goes onto the unit first. flash() then writes it from /data: Wi-Fi that drops during the copy
        # leaves the boot partition and the state alone, and Wi-Fi that drops during the write does not cut it short.
        self.verify_input(self.boot, self.boot_size, self.boot_sha)
        self.put(self.boot, STAGE_BOOT, 'the 6.18 boot image')
        if self.unit_sha(STAGE_BOOT) != self.boot_sha:
            self.unit.exec('rm -f %s' % STAGE_BOOT)
            fail('the 6.18 boot image on the unit does not read back; the copy was removed. Nothing was flashed')
        try:
            self.run('cp %s %s/prev.img.part && sync && mv -f %s/prev.img.part %s/prev.img'
                     % (WAY_BACK, KDIR, KDIR, KDIR), 'writing prev.img')
            self.put_text(KDIR + '/prev.sha256', self.way_sha)   # as the kernel package writes it: the hash and a newline
            self.put_text(KDIR + '/state', self.state_line())          # the state last
        except Exception:
            if not self.clear_state():
                note('WARNING: the kernel trial state could not be removed: run --abort (%s) before anything else' % self.abort_command())
            raise
        ok = (self.unit_sha(KDIR + '/prev.img') == self.way_sha and
              self.text('cat %s/state' % KDIR) == self.state_line())
        if not ok:
            gone = self.clear_state()
            fail('the kernel trial state does not read back (%s). Nothing was flashed' %
                 ('removed' if gone else 'and it could NOT be removed: run --abort (%s)' % self.abort_command()))
        note('seeded: %s/state = %s, prev.img = the 4.9 image' % (KDIR, self.state_line()[:40] + '...'))

    def quiesce(self):
        """Our own writer to the boot partition is not running (an ssh that timed out leaves its dd going):
        found by the pid it recorded, checked to be a dd writing the boot partition, killed and waited for.
        Nothing else is touched. True only when that is positively so; any other status is a no."""
        rc, _ = self.unit.exec(QUIESCE_SCRIPT, timeout=60)
        return rc == 0

    def dd_boot(self, stdin=None, source=None):
        """One write of an image into the boot partition (the only place this tool ever writes), shielded
        from Ctrl-C; the caller has checked the exact input."""
        # The pid file must be clear and writable first, and the write only starts when the pid is recorded:
        # dd takes over this very process, so the pid is dd's.
        self.run('rm -f %s' % DD_PIDFILE, 'clearing the writer record')
        pre = 'echo $$ > %s && exec ' % DD_PIDFILE
        if source:
            cmd = pre + 'dd if=%s of=%s bs=1048576 conv=fsync' % (source, BOOT_DEV)
        else:
            cmd = pre + 'dd of=%s bs=1048576 conv=fsync' % BOOT_DEV
        rc, _ = self.unit.exec(cmd, stdin=stdin, timeout=600, shield=True)
        if rc == 0:
            # dd has ended: its record goes, so a later process with the same pid is never taken for it.
            self.unit.exec('rm -f %s' % DD_PIDFILE, timeout=30)   # best effort: a stale record only makes quiesce careful
        if rc != 0 and not self.quiesce():
            # An error, a lost connection or a timeout does not say whether the write is still going: until it is
            # positively stopped nothing is read back, restored or removed.
            fail('could not confirm that the write to the boot partition has stopped; the partition may be part '
                 'written. Do NOT reboot. Run --abort (%s); if that fails: %s' % (self.abort_command(), self.board.rescue))
        return rc

    def put_back(self):
        """After a failed or unverified write: the verified 4.9 image back, read back. True when it is back.
        The input is the verified 4.9 image only (never the full 16 MiB file, which may be anything a
        stale run left): the copy on the unit, checked in length and hash right before, then this computer's.
        The unit's identity is checked again before each write."""
        try:
            n = self.way_len
            self.verify_identity()
            if not self.quiesce():
                return False
            if (self.text('wc -c < %s' % WAY_BACK) == str(n) and self.exists(WAY_BACK) and
                    self.unit_sha(WAY_BACK) == self.way_sha):
                if self.dd_boot(source=WAY_BACK) == 0 and self.safe_head_sha(n) == self.way_sha:
                    return True
            self.verify_input(self.way_file, n, self.way_sha)
            self.verify_identity()
            if self.quiesce() and self.dd_boot(stdin=self.way_file) == 0 and self.safe_head_sha(n) == self.way_sha:
                return True
        except Fail:
            pass
        return False

    def clear_state(self):
        """The kernel trial state removed, and positively gone (a removal whose status is lost proves nothing)."""
        rc, _ = self.unit.exec(clear_state_cmd(), timeout=120)
        try:
            return rc == 0 and not self.exists(KDIR + '/state')
        except Fail:
            return False

    def safe_head_sha(self, n):
        try:
            return self.boot_head_sha(n)
        except Exception:
            return ''

    def flash(self):
        step('flash')
        if self.dry:
            note('dry run: would write %s (%d bytes, %s) to %s, read it back, and compare'
                 % (os.path.basename(self.boot), self.boot_size, self.boot_sha[:12], BOOT_DEV))
            return
        # One more look right before the write: the same unit, the partition still the pinned 4.9 image, the
        # slots as recorded, the seed there, the backup copies agreeing.
        self.verify_identity()
        if self.boot_head_sha(self.way_len) != self.way_sha:
            fail('the boot partition is no longer the 4.9 image; nothing was written')
        if self.store_record() != self.record or not self.store_ro():
            fail('slots a/b or /store/active changed, or /store is not read-only; nothing was written')
        if self.text('cat %s/state' % KDIR) != self.state_line():
            fail('the seeded kernel state is gone or changed; nothing was written')
        if self.unit_sha(KDIR + '/prev.img') != self.way_sha:
            fail('prev.img is gone or changed; nothing was written')
        if self.board.unit49 and self.read_checked(KDIR + '/' + OWN_49) != self.way_sha + '\n':
            fail('%s/%s is gone or changed: 6.18 could not go back to 4.9; nothing was written' % (KDIR, OWN_49))
        if self.unit_sha(STAGE_BOOT) != self.boot_sha:
            fail('the 6.18 boot image on the unit does not read back; the boot partition was not written')
        note('writing %d bytes to %s (Ctrl-C is ignored until the read-back is done)' % (self.boot_size, BOOT_DEV))
        with no_interrupt():
            rc = self.dd_boot(source=STAGE_BOOT)
            got = self.safe_head_sha(self.boot_size) if rc == 0 else ''
            if got != self.boot_sha:
                note('the write or its read-back failed; putting the 4.9 image back')
                if self.put_back():
                    if not self.clear_state():
                        fail('the write failed; the 4.9 image is back and verified, but the kernel trial state could '
                             'not be removed. Do NOT reboot. Run --abort (%s)' % self.abort_command())
                    fail('the write failed; the 4.9 image is back and verified and the kernel state removed. Nothing changed')
                fail('the write failed AND the 4.9 image could not be put back; the boot partition is unknown. '
                     'Do NOT reboot. Run --abort (%s); if that fails too: %s' % (self.abort_command(), self.board.rescue))
        self.unit.exec('rm -f %s' % STAGE_BOOT, timeout=30)   # best effort: --abort and the next run clear it too
        note('flash OK: read-back matches %s. The unit has not been rebooted yet' % self.boot_sha[:12])

    # -------------------------------------------------------------- 8. reboot, wait, 9. check

    def reboot(self):
        step('reboot')
        if self.dry:
            note('dry run: would reboot the unit plainly and wait up to %d seconds for 6.18' % self.a.wait_seconds)
            return
        self.verify_identity()
        self.run('sync; sleep 2; sync', 'sync')
        self.run('(sleep 3; sync; reboot) >/dev/null 2>&1 &', 'starting the reboot')
        self.rebooting = True
        note('rebooting; watch the screen')

    def probe(self, unit):
        rc, out = unit.exec('uname -r', timeout=PROBE_SECONDS)
        return out.decode('utf-8', 'replace').strip() if rc == 0 else None

    def wait(self):
        step('wait')
        if self.dry:
            return
        t0 = self.clock()
        while self.clock() - t0 < 60 and self.probe(self.unit) is not None:
            self.sleep(POLL_SECONDS)
        t0 = self.clock()
        limit = self.a.wait_seconds
        while self.clock() - t0 < limit:
            k = self.probe(self.unit618)
            if k is not None:
                if k.startswith('6.'):
                    note('6.18 answered after %d seconds (kernel %s)' % (self.clock() - t0, k))
                    return
                if k.startswith('4.'):
                    fail('the unit answered on kernel %s: 6.18 did not start (or the trial rolled back). 4.9 is '
                         'running; look at %s/state on the unit, and run --abort (%s) if it is still there.%s'
                         % (k, KDIR, self.abort_command(), self.pending_choice_text()))
            self.sleep(POLL_SECONDS)
        fail('nothing answered within %d seconds. LOOK AT THE SCREEN. A boot that gets as far as the system and '
             'does not settle is put back to 4.9 by itself after three tries (give it time, then run this '
             'again to check). %s%s' % (limit, self.board.rescue, self.pending_choice_text()))

    def check(self):
        step('check')
        if self.dry:
            return
        u = self.unit618
        deadline = self.clock() + 180
        while True:
            r = {}
            for key, cmd in (('kernel', 'uname -r'), ('slot', 'cat /run/techo5/slot'), ('daemon', 'pidof techo5'),
                             ('state', 'cat %s/state' % KDIR),
                             ('fpga', 'dmesg | grep -m1 "FPGA revision"')):
                rc, out = u.exec(cmd, timeout=60)
                r[key] = out.decode('utf-8', 'replace').strip() if rc == 0 else ''
            if (r['daemon'] and r['fpga']) or self.clock() >= deadline:
                break
            self.sleep(POLL_SECONDS)
        rc, out = u.exec('cat /sys/block/mmcblk0/device/cid', timeout=60)
        if rc != 0 or out.decode('utf-8', 'replace').strip().lower() != self.cid:
            fail('the unit that answers on 6.18 has another eMMC id than the unit that was installed: not the same unit. '
                 'Nothing more was done')
        if not r['kernel'].startswith('6.18'):
            fail("the unit runs kernel '%s', not 6.18.%s" % (r['kernel'], self.pending_choice_text()))
        if r['slot'] != '618':
            fail("the unit runs slot '%s', not 618.%s" % (r['slot'], self.pending_choice_text()))
        note('kernel %s, slot 618' % r['kernel'])
        if self.clear_choice:
            with self.using(u):
                self.clear_chose_records()
        note('kernel trial: %s' % (r['state'] or 'none (already settled)'))
        if r['daemon']:
            note('daemon running (pid %s)' % r['daemon'].split()[0])
        else:
            note('WARNING: the daemon is not running yet; give it a few minutes and look again')
        if r['fpga']:
            note('FPGA: %s' % r['fpga'][-60:])
        else:
            note('WARNING: no FPGA revision in the kernel log yet; microphones may not work')
        print('\nDone. This unit now runs TECHO5 on Linux 6.18 (slot 618).')
        print('The kernel is on trial: it commits as good after about 5 minutes of a healthy run (daemon up,')
        print('hardware found, a network route). A boot that starts the system but never settles is put back to 4.9')
        print('by itself after three tries; a dark or restarting screen is not, and needs the rescue (%s).' % self.board.rescue_link)
        print('To go back to 4.9 later: on the unit, techo5 tools kernel restore --to-4.9 (it restarts by itself).')

    # -------------------------------------------------------------- abort

    def abort(self):
        step('abort')
        self.check_unit_for_abort()
        # One source decides the length and the hash: the unit's way-back-4.9.img, else this computer's.
        src, way, length, sha = self.abort_source()
        self.way_sha, self.way_len = sha, length
        current = self.boot_head_sha(length)
        if self.dry:
            note('dry run: the boot partition %s the pinned 4.9 image (%s); would %s, then remove the kernel '
                 'trial state in %s' % ('holds' if current == sha else 'does not hold', sha[:12],
                                        'leave it' if current == sha else 'write it back from the %s copy and read it back' % src, KDIR))
            return
        confirm_go(self.a.yes, ['This puts the verified 4.9 boot image back into the boot partition (if it is not',
                                'there) and removes the kernel trial state. Slot 618 and the FPGA program stay.'],
                   word='ABORT')
        # Everything read before the question may have changed while it was open: the same unit, no writer of
        # ours running, the source and the partition read again, and only then a write.
        self.verify_identity()
        if not self.quiesce():
            fail('could not make sure that no earlier write to the boot partition is still running; nothing was '
                 'written. Wait a minute and run --abort again')
        src2, way, length2, sha2 = self.abort_source()
        if (src2, length2, sha2) != (src, length, sha):
            fail('the kept 4.9 image changed while this waited for the answer; nothing was written')
        current = self.boot_head_sha(length)
        if current != sha:
            note('the boot partition is not the 4.9 image; putting it back')
            with no_interrupt():
                if src == 'unit':
                    if self.unit_sha(WAY_BACK) != sha or self.text('wc -c < %s' % WAY_BACK) != str(length):
                        fail('the 4.9 image on the unit changed just before the write; nothing was written')
                    ok = self.dd_boot(source=WAY_BACK) == 0
                else:
                    self.verify_input(way, length, sha)
                    ok = self.dd_boot(stdin=way) == 0
                if not ok:
                    note('the write reported an error; checking what the partition holds')
        # No state is removed before the partition reads back as the pinned 4.9 image, written or not.
        if self.safe_head_sha(length) != sha:
            fail('the boot partition does not read back as the 4.9 image; the kernel trial state was left as it is. '
                 'Do NOT reboot. %s' % self.board.rescue)
        if not self.clear_state():
            fail('the kernel trial state could not be removed (or is still there); run --abort again')
        note('abort OK: the boot partition is the verified 4.9 image (read back), the kernel trial state is removed')

    def abort_source(self):
        """(where, host file, length, sha) of the 4.9 image to put back: the unit's way-back-4.9.img when it is a
        pinned image, else (said so) this computer's verified copy; read now and checked against the pins."""
        way = os.path.join(self.a.backups, self.serial, 'way-back-4.9.img')
        if self.exists(WAY_BACK):
            length = self.text('wc -c < %s' % WAY_BACK)
            if length.isdigit():
                sha = self.unit_sha(WAY_BACK)
                if sha in self.pins:
                    return 'unit', way, int(length), sha
            note("%s on the unit is not a pinned 4.9 image (or cannot be sized); using this computer's copy" % WAY_BACK)
        if not os.path.isfile(way):
            fail('no verified 4.9 image to put back (none on the unit, and none in backups/%s). %s' % (self.serial, self.board.rescue))
        length, sha = os.path.getsize(way), hash_file(way)
        if sha not in self.pins:
            fail('the kept 4.9 image (%s, %d bytes) is not a pinned 4.9 image; not writing it' % (sha[:12], length))
        return 'host', way, length, sha

    def check_unit_for_abort(self):
        rc, out = self.unit.exec('uname -r', timeout=PROBE_SECONDS * 2)
        if rc != 0:
            fail('cannot reach the unit over SSH (host %s)' % self.a.host)
        k = out.decode().strip()
        if k.startswith('6.'):
            fail('the unit runs kernel %s. On 6.18 go back with, on the unit: techo5 tools kernel restore --to-4.9' % k)
        if not k.startswith('4.9.'):
            fail("the unit's kernel is '%s', need 4.9" % k)
        cmdline = self.run('cat /proc/cmdline', 'reading the command line')
        if not any(self.board.panel_ok(w) for w in cmdline.split() if w.startswith('lcm=')):
            fail('this is not a %s (%s)' % (self.board.key, self.board.name))
        self.check_product()
        part = self.part_by_name('boot')
        if part != BOOT_PART or self.run('cat /sys/class/block/%s/size' % BOOT_PART, 'size') != str(PART_SECTORS):
            fail('the boot partition is not %s with %d sectors' % (BOOT_PART, PART_SECTORS))
        self.serial, self.cid = self.unit_ident(cmdline)
        self.pin_host()
        if self.board.unit49:
            self.load_own_49()

    def reach_command(self, flag):
        """This tool's command line that reaches the same unit and backups again, with one more flag."""
        a = self.a
        parts = ['python3', self.board.script, '--host', a.host]
        for opt, val in (('--ssh-key', a.ssh_key), ('--ssh-host-key', getattr(a, 'ssh_host_key', None)),
                         ('--host618', getattr(a, 'host618', None)), ('--backups', a.backups),
                         ('--ssh', a.ssh if a.ssh != 'ssh' else None)):
            if val:
                parts += [opt, val]
        return ' '.join(shlex.quote(x) for x in parts) + ' ' + flag

    def abort_command(self):
        """The command that reaches the same unit and backups again, with --abort."""
        return self.reach_command('--abort')

    KERNEL_618 = re.compile(r'^6\.18\.[0-9]+(-[A-Za-z0-9._+-]+)?$')

    def finish_probe(self):
        """(kernel, slot, eMMC id) of the unit that answers on 6.18, each checked on its own."""
        rc, out = self.unit.exec('uname -r', timeout=PROBE_SECONDS * 2)
        if rc != 0:
            fail('cannot reach the unit over SSH (host %s)' % (getattr(self.a, 'host618', None) or self.a.host))
        k = out.decode().strip()
        if not self.KERNEL_618.match(k):
            fail("the unit runs kernel '%s', not TECHO5's 6.18: the earlier 4.9 choice is cleared only once 6.18 runs" % k)
        slot = self.strict_text('cat /run/techo5/slot')
        if slot not in ('618', '618b'):
            fail("the unit runs slot '%s', not 618 or 618b" % slot)
        cid = self.text('cat /sys/block/mmcblk0/device/cid').lower()
        if not re.match(r'^[0-9a-f]{16,}$', cid):
            fail("cannot read this unit's eMMC id; nothing was changed")
        return k, slot, cid

    @staticmethod
    def parse_kernel_state(text):
        """(written sha, length, shipped sha) of a kernel state, strictly as echod's kernel package reads it: a
        trial with tries 0..3, or good with its length; every hash 64 hex, the length positive and no longer than the
        boot partition. Anything else is a refusal."""
        f = text.split()
        if len(f) == 5 and f[0] == 'trial' and f[1] in ('0', '1', '2', '3'):
            written, length, shipped = f[2], f[3], f[4]
        elif len(f) == 4 and f[0] == 'good':
            written, length, shipped = f[1], f[2], f[3]
        else:
            fail('the kernel state is not one this tool knows (%r); nothing was changed' % ' '.join(f))
        if not (SHA_RE.match(written) and SHA_RE.match(shipped) and length.isdigit() and 0 < int(length) <= PART_BYTES):
            fail('the kernel state has a hash or a length that is not valid (%r); nothing was changed' % ' '.join(f))
        return written, int(length), shipped

    def finish_choice(self):
        """On 6.18, after the install: clear the earlier 4.9 choice (the chose-4.9 mark, this kernel's line in the
        bad list) that the install kept. Only for the unit this computer installed: it is found by its eMMC id in
        backups/<serial>/unit-id, the SSH host key must be the one kept in backups/<serial>/known_hosts (that file is
        only read here, never changed, also with --ssh-host-key; it is replaced by hand), and kernel, slot and id are
        read again over that checked connection and must be the same. It runs 6.18 from slot 618 or 618b, and the
        kernel is the one that slot carries, named by the kernel state and found on the boot partition. With
        --host618 the unit is reached at that address. Any doubt is a refusal and nothing is changed."""
        step('finish-choice')
        if getattr(self.a, 'host618', None):
            self.unit = self.unit618
        first = self.finish_probe()
        k, slot, cid = first
        found = []
        if os.path.isdir(self.a.backups):
            for name in sorted(os.listdir(self.a.backups)):
                f = os.path.join(self.a.backups, name, 'unit-id')
                if os.path.isfile(f) and open(f).read().split()[:1] == [cid]:
                    found.append(name)
        if len(found) != 1:
            fail("this unit's eMMC id is not recorded in exactly one folder of %s (found %d): it was not installed "
                 'by this tool from this computer, or with an older version. Nothing was changed' % (self.a.backups, len(found)))
        self.serial, self.cid = found[0], cid
        kept = os.path.join(self.a.backups, self.serial, 'known_hosts')
        if not os.path.exists(kept):
            fail('no SSH host key kept in %s: it cannot be checked that this is the same unit. Nothing was changed' % kept)
        alias = None
        try:
            alias = open(os.path.join(self.a.backups, self.serial, 'host-alias')).read().split()[0]
        except (OSError, IndexError):
            if getattr(self.a, 'host618', None) and self.a.host != self.a.host618:
                alias = self.a.host            # an install made before the alias was recorded: the address it used
        self.pin_host(force=True, update=False, alias=alias)
        if self.finish_probe() != first:
            fail('over the connection checked against the kept host key the unit is not the one first seen (kernel, '
                 'slot or eMMC id differ); nothing was changed')
        note('the unit is the one recorded in backups/%s (eMMC id, SSH host key); it runs %s from slot %s' % (self.serial, k, slot))
        sumtxt = self.read_checked('/store/slots/%s/%s.sha256' % (slot, self.board.slot_boot))
        sha = (sumtxt or '').split()[:1]
        if not sha or not SHA_RE.match(sha[0]):
            fail('slot %s carries no readable %s.sha256; nothing was changed' % (slot, self.board.boot_name))
        state = self.read_checked(KDIR + '/state')
        if state is None:
            fail('the unit has no kernel state: it cannot be told which kernel runs; nothing was changed')
        written, length, shipped = self.parse_kernel_state(state)        # valid before anything uses it
        if shipped != sha[0] or self.boot_head_sha(length) != written:
            fail("the kernel the unit runs (kernel state, boot partition) is not the kernel of slot %s; nothing was "
                 'changed' % slot)
        self.boot_sha = sha[0]
        todo = self.chose_records()
        if not todo:
            note('nothing to clear: no earlier 4.9 choice is recorded for this kernel')
            return
        if self.dry:
            note('dry run: would remove %s' % '; '.join(todo))
            return
        if not self.clear_chose_records():
            fail('the earlier 4.9 choice could not be cleared whole; nothing else was changed')

    def go(self):
        a = self.a
        if a.abort:
            self.abort()
            return
        if getattr(a, 'finish_choice', False):
            self.finish_choice()
            return
        step('checks')
        self.resolve_assets()
        self.check_unit()
        if self.dry:
            print('\nDry run: nothing will be written on the unit or in %s. The steps below say what a real run does.' % a.backups)
        else:
            confirm_go(a.yes, [
                'This unit (%s) goes from TECHO5 on Linux 4.9 to TECHO5 on Linux 6.18, with a plain reboot at the end.' % self.serial,
                'It will keep the 4.9 boot image in %s and on the unit, add the 618 slot, and write the' % os.path.join(a.backups, self.serial),
                'boot partition. Slots a and b stay. The unit can go back to 4.9 (see --help).'], word='INSTALL')
            # The answer may have taken a while: the slots must still be what the checks saw, before any write.
            if self.store_record() != self.record:
                fail('slots a/b or /store/active changed while this waited for the answer; nothing was written')
        self.tester = self.untested and not self.dry
        try:
            self.backup()
            self.vendor()
            self.fpga()
            self.slot()
            self.seed()
            self.flash()
            self.reboot()
            self.wait()
            self.check()
        except KeyboardInterrupt:
            if self.rebooting:
                fail('stopped while waiting: the unit has been rebooted. Look at its screen. If it is back on 4.9, '
                     'run %s; if it is dark or restarting: %s' % (self.abort_command(), self.board.rescue))
            if self.wrote:
                fail('stopped. The unit may be part way through the install: do NOT reboot it. Put it back with: %s'
                     % self.abort_command())
            raise
        finally:
            if self.tmp:
                self.tmp.cleanup()
        if self.dry:
            print('\nDry run done: every check passed. Run again without --dry-run to install.')


def parse_args(argv=None, board=CRONOS, doc=None):
    ap = argparse.ArgumentParser(description=doc or __doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument('--host', required=True, help="the unit's address (it must run TECHO5 on 4.9 with SSH on)")
    ap.add_argument('--ssh-key', help='the private key whose public half the unit accepts (%s --ssh-key)' % board.installer)
    ap.add_argument('--ssh-host-key', help='the unit\'s SSH host key, "<type> <base64>" (read it off the unit), to trust it from the first connection')
    ap.add_argument('--host618', help='where to look for the unit on 6.18 (default: the same address)')
    ap.add_argument('--release', default='latest', help='a release tag, or latest')
    ap.add_argument('--boot-image', help="a 6.18 boot image you built (needs --boot-sha256) instead of the release's " + board.boot_asset % '<version>')
    ap.add_argument('--boot-sha256', help='the SHA-256 you expect of --boot-image')
    ap.add_argument('--rootfs', help="a 6.18 root filesystem .tar.gz you built (needs --rootfs-sha256) instead of the release's")
    ap.add_argument('--rootfs-sha256', help='the SHA-256 you expect of --rootfs')
    ap.add_argument('--dry-run', action='store_true', help='run every read-only check and say what would be written; write nothing')
    ap.add_argument('--yes', action='store_true', help='do not ask before the first write (for scripts)')
    ap.add_argument('--choose-618', action='store_true',
                    help='answers the CHOOSE-6.18 question for a script. A unit that chose 4.9 before (or on which '
                         'this 6.18 kernel failed) is always asked; going on is the choice of 6.18, and those records '
                         'are cleared once 6.18 answers after the reboot (kept if it never does)')
    ap.add_argument('--untested-parts', action='store_true',
                    help='answers the question asked when the unit has a part that 6.18 has but no real unit has run, '
                         'for a script (--yes does not answer it)')
    ap.add_argument('--finish-choice', action='store_true',
                    help='on 6.18, after an install that was asked about an earlier 4.9 choice: clear that choice (the '
                         'chose-4.9 mark and this kernel in the bad list) once the unit is verified to be the one this '
                         'computer installed; with --dry-run it only says what it would remove')
    ap.add_argument('--abort', action='store_true', help='on 4.9: put the verified 4.9 boot image back and remove the kernel trial')
    ap.add_argument('--wait-seconds', type=int, default=WAIT_SECONDS, help='how long to wait for 6.18 after the reboot (default %d)' % WAIT_SECONDS)
    ap.add_argument('--backups', default=default_dir('TECHO5_BACKUPS', 'backups'))
    ap.add_argument('--work', default=default_dir('TECHO5_WORK', 'build'))
    ap.add_argument('--ssh', default='ssh', help='the ssh program')
    a = ap.parse_args(argv)
    if a.finish_choice and a.abort:
        ap.error('--finish-choice and --abort do not go together')
    if bool(a.boot_image) != bool(a.boot_sha256):
        ap.error('--boot-image and --boot-sha256 go together')
    if bool(a.rootfs) != bool(a.rootfs_sha256):
        ap.error('--rootfs and --rootfs-sha256 go together')
    if a.ssh_key:
        a.ssh_key = os.path.expanduser(a.ssh_key)
    return a


def main(argv=None, board=CRONOS, doc=None):
    a = parse_args(argv, board, doc)
    unit = SshUnit(a.host, a.ssh_key, a.ssh, host_key=a.ssh_host_key)
    # Another address after the reboot has no key of its own to check: it is trusted on first sight, and the
    # eMMC id read there must be the unit's.
    # With --host618 the cleanup of an earlier 4.9 choice writes over this accept-new connection, but only after
    # the eMMC id read there matched this unit's (check()).
    unit618 = (SshUnit(a.host618, a.ssh_key, a.ssh, host_key=a.ssh_host_key if a.finish_choice else None)
               if a.host618 else unit)
    install = None
    try:
        install = Install(a, unit, unit618, board=board)
        install.go()
    except BaseException as e:
        if install and install.tester:
            if isinstance(e, Fail):
                e.args = ('%s\n%s' % (e, tester_ask(install)),)
            else:
                print(tester_ask(install), flush=True)
        raise
    else:
        if install.tester:
            print(tester_ask(install), flush=True)
    finally:
        unit.close()
        unit618.close()


if __name__ == '__main__':
    run_main(main)
