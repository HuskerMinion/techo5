#!/usr/bin/env python3
"""Move an Echo Spot 1st gen (board "rook") from TECHO5 on Linux 4.9 to TECHO5 on Linux 6.18.

    python3 tools/install-spot618.py --host 198.51.100.7 --ssh-key ~/.ssh/techo5 --dry-run
    python3 tools/install-spot618.py --host 198.51.100.7 --ssh-key ~/.ssh/techo5
    python3 tools/install-spot618.py --host 198.51.100.7 --ssh-key ~/.ssh/techo5 --abort

The Spot must already run TECHO5 on its 4.9 kernel (installed with install-spot.py), with SSH switched on so that
this computer can reach it as root with that key. Nothing is erased: the 4.9 system stays on its slots a and b,
and the 6.18 system goes into a third slot, 618.

Before anything is written, also in a dry run, the screen and its glass, board revision, CPU supply, speaker codec,
microphone ADCs, light sensor, camera and touch chip are read from 4.9 and shown. A part 6.18 has but no real unit has
run asks for a typed UNTESTED (--untested-parts in a script). A part 6.18 does not support stops the run. A real run
saves backups/<serial>/parts-report.txt, without serials, addresses or names.

Run it with --dry-run first. It makes every check and writes nothing. A real run then:

  1. checks the Spot, the release files and the free space
  2. keeps the Spot's 4.9 boot image in backups/<serial>/ on this computer and on the Spot. Each Spot has its own
     4.9 boot image, so its SHA-256 is recorded on the Spot too: 6.18 puts back only that image
  3. checks the Spot's own speaker tuning, Wi-Fi and Bluetooth firmware in /store/vendor
  4. cuts the microphone FPGA program out of the Spot's own 4.9 boot image and stores it on the Spot. It is
     Amazon's and is never part of a TECHO5 release
  5. unpacks the 6.18 system into slot 618
  6. writes the 6.18 boot image to the boot partition, reads it back, restarts, and waits for 6.18

The new kernel is on trial. It is kept after about 5 minutes of a healthy run (daemon up, hardware found, a
network route). If the system starts but never settles, three tries later the 4.9 image comes back by itself. A
dark or restarting screen is not counted and does not fix itself: use the rescue below.

Ways back:

  * 4.9 still answers:            this tool with --abort
  * 6.18 runs and you want 4.9:   on the Spot, techo5 tools kernel restore --to-4.9
  * 4.9 again, and you want 6.18: run this tool again
  * the screen stays dark or keeps restarting: connect the micro-USB cable to the computer, unplug the power, hold
    the volume-down button alone and plug the power back in until the screen shows FASTBOOT mode. Then
    `fastboot flash boot backups/<serial>/way-back-4.9.img` and `fastboot continue`, and run this tool with --abort

Only the boot partition, slot 618 on /store and /data/techo5-linux are written. The steps are those of
install-cronos618.py, which this tool shares; only the board's table is here.
"""
import importlib.util
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
from techo5lib import run_main  # noqa: E402


def load_shared():
    """install-cronos618.py as a module (its name has a dash, so import cannot say it)."""
    spec = importlib.util.spec_from_file_location('install_cronos618', os.path.join(HERE, 'install-cronos618.py'))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


shared = load_shared()

FW = '/store/vendor/firmware'
T, B = shared.TESTED, shared.BUILT
# One table a part (see install-cronos618.py). The names and places are what the Spot's 4.9 device trees give.
ROOK_HARDWARE = (
    shared.Part('panel', 'screen', shared.lcm_name, {'hx8379c_wvga_dsi_vdo': T}, 'panel'),
    # One name for four makers' glass; the straps tell them apart. The bootloader puts the id on the command line
    # (nt35521_id=), and the 4.9 driver logs it. 6.18 reads them itself and has
    # all four (patch 0029). The tested unit has id 3; id 1 has worked on three Spots in hardware reports (#1264,
    # techo5-spot#25). A log without the line is not guessed to be a tested one. If the command line and this start's
    # log disagree, neither is taken as tested.
    shared.Part('glass', 'screen glass', shared.panel_glass,
                dict({'panel id 0': B, 'panel id 1': T, 'panel id 2': B, 'panel id 3': T},
                     **{'panel id %d on the command line, %d in the log' % (a, b): B
                        for a in range(4) for b in range(4) if a != b}), 'glass', missing=B),
    # The tested unit is an evt. hvt, dvt, pvt and proto differ from it in names and in the two volume keys, which are
    # on each other's pins; nobody has pressed those keys on 6.18 on such a unit.
    shared.Part('revision', 'board revision', shared.board_revision,
                {'evt': T, 'hvt': B, 'dvt': B, 'pvt': B, 'proto': B}, 'revision'),
    shared.CPU_SUPPLY,
    shared.Part('speaker', 'speaker codec', shared.i2c_chips('2-0018'), {'tlv320aic32x4': T}, 'chip'),
    shared.Part('mic', 'microphone ADCs', shared.i2c_chips('0-0018', '0-001a'),
                {'tlv320aic3101 + tlv320aic3101': T}, 'chip'),
    shared.Part('light', 'light sensor (OPT3001)', shared.i2c_chips('0-0044'), {'alsps': T}, 'chip'),
    shared.Part('touch', 'touch (Goodix)', shared.i2c_chips('0-005d'), {'goodix_touch': T}, 'chip'),
    # Amazon's code has one sensor; 4.9 lists it only as MediaTek's imgsensor.
    shared.Part('camera', 'camera', lambda facts: 'gc0312' if '0-0021' in facts['i2c'] else None, {'gc0312': T}, 'chip'),
)

ROOK = shared.Board(
    key='rook', name='Echo Spot 1st gen', script='tools/install-spot618.py', installer='install-spot.py',
    repo='HuskerMinion/techo5-spot', boot_asset='techo5-boot-rook618-%s.img', rootfs_key='arm-rook618',
    rescue_link='tools/install-spot618.py --help', data_part='mmcblk0p13', fpga_name='i2s_to_spi_6ch_v183.bin',
    # The file the daemon reads this unit's own 4.9 image from: a daemon without it could not go back.
    daemon_mark=shared.OWN_49.encode(),
    modules=(),                                     # Wi-Fi and Bluetooth are built into the Spot's kernel
    # The three files 6.18 asks for: Wi-Fi firmware, its settings, and the Bluetooth patch.
    # Each kind counts once, so a second .hcd file cannot stand in for a missing one of the others.
    wifi_count='{ ls %s/bcm43569a2-firmware.bin; ls %s/bcm43569a2.nvm; ls %s/BCM43569A2*.hcd | head -n 1; } '
               '2>/dev/null | wc -l' % (FW, FW, FW),
    wifi_need=3, wifi_what='complete BCM43569A2 set (bcm43569a2-firmware.bin, bcm43569a2.nvm, BCM43569A2*.hcd)',
    to618=False,                                    # that command is the Show 5's: a Spot is moved by this tool again
    pins=None,                                      # install-spot.py builds each Spot's 4.9 image from its own
    hardware=ROOK_HARDWARE,
    panel_ok=lambda w: 'hx8379c' in w, product='Echo Spot Linux')


def main(argv=None):
    shared.main(argv, ROOK, __doc__)


if __name__ == '__main__':
    run_main(main)
