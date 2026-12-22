#!/usr/bin/env python3
"""Move an Echo Show 5 1st gen (board "checkers") from TECHO5 on Linux 4.9 to TECHO5 on Linux 6.18.

    python3 tools/install-checkers618.py --host 198.51.100.7 --ssh-key ~/.ssh/techo5 --dry-run
    python3 tools/install-checkers618.py --host 198.51.100.7 --ssh-key ~/.ssh/techo5
    python3 tools/install-checkers618.py --host 198.51.100.7 --ssh-key ~/.ssh/techo5 --abort

This is for the 1st gen Show 5 only. The 2nd gen has tools/install-cronos618.py; neither takes the other's unit
or files.

The Show must already run TECHO5 on its 4.9 kernel (installed with install-show.py), with SSH switched on so that
this computer can reach it as root with that key. Nothing is erased: the 4.9 system stays on its slots a and b,
and the 6.18 system goes into a third slot, 618.

Run it with --dry-run first. It makes every check and writes nothing.

FOR NOW ONLY --dry-run WORKS. Every other run is refused until the way back to 4.9 has been proven on a
1st gen Show 5 (RESCUE_PROVEN below). Once it has, a real run:

  1. checks the Show, the release files and the free space. A root filesystem without the video decoder helper,
     the GPU helper or any other of its programs is refused
  2. keeps the Show's 4.9 boot image in backups/<serial>/ on this computer and on the Show. Its SHA-256 is
     recorded on the Show too: 6.18 puts back only that image
  3. checks the Show's own speaker tuning and Wi-Fi firmware in /store/vendor
  4. cuts the microphone FPGA program out of the Show's own 4.9 boot image and stores it on the Show. It is
     Amazon's and is never part of a TECHO5 release
  5. unpacks the 6.18 system into slot 618
  6. writes the 6.18 boot image to the boot partition, reads it back, restarts, and waits for 6.18

The new kernel is on trial. It is kept after about 5 minutes of a healthy run (daemon up, hardware found, a
network route). If the system starts but never settles, three tries later the 4.9 image comes back by itself. A
dark or restarting screen is not counted and does not fix itself.

Ways back:

  * 4.9 still answers:            this tool with --abort
  * 6.18 runs and you want 4.9:   on the Show, techo5 tools kernel restore --to-4.9
  * 4.9 again, and you want 6.18: run this tool again
  * the screen stays dark or keeps restarting: NOT PROVEN YET on a 1st gen Show 5. Keep
    backups/<serial>/way-back-4.9.img and boot-p9-full.img. The 2nd gen's button steps have not been checked on
    this board, so do not count on them.

Only the boot partition, slot 618 on /store and /data/techo5-linux are written. The steps are those of
install-cronos618.py, which this tool shares.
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

# Set only when the way back by hand has been proven on a unit of this model.
RESCUE_PROVEN = False


def main(argv=None):
    a = shared.parse_args(argv, shared.CHECKERS, __doc__)
    if not (RESCUE_PROVEN or a.dry_run):
        shared.fail('nothing was done: the rescue (the way back when a 1st gen Show 5 stays dark or keeps restarting) '
                    'is not proven on this model yet, so only --dry-run runs')
    shared.main(argv, shared.CHECKERS, __doc__)


if __name__ == '__main__':
    run_main(main)
