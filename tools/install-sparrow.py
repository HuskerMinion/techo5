#!/usr/bin/env python3
"""Install TECHO5 on a Lenovo Smart Clock (1st gen, CD-24501F, sparrow, MediaTek MT8167) in one command,
over the SoC's boot ROM (BROM) with bkerler's mtkclient.

    python3 tools/install-sparrow.py --name Bedroom
    python3 tools/install-sparrow.py --name Bedroom --wifi MyNetwork --ssh-key ~/.ssh/id_ed25519.pub
    python3 tools/install-sparrow.py --for-someone-else
    python3 tools/install-sparrow.py --dry-run
    python3 tools/install-sparrow.py --system system_a.img --dry-run
    python3 tools/install-sparrow.py --build-only          (Linux or WSL: the store image alone)
    python3 tools/install-sparrow.py --restore             (the backup back: the way back to Android)

The clock keeps Lenovo's own kernel (boot_a) and every partition but three: system_a becomes TECHO5's
slot store, vbmeta_a gets a linear table in place of the verity one, and Android's userdata starts with
this installer's archive, which the store's /init reads at the first boot and then formats userdata.
See tools/linux/sparrow/README.md.

Before this: the clock's bootloader unlocked (seccfg, docs) and its verified boot unlocked (AVB, the XDA
thread the docs link: none of that is in TECHO5). This installer checks the first and asks about the
second, which nothing here can read.

The image carries no Lenovo files. The unit's own (its Wi-Fi driver, from stock system_a, and
the amplifier and microphone tables, from Lenovo's OEM app on oem_a) are taken here from the backup and
go back onto this unit only, in the archive. Each step is checked before the next:

  1. checks    mtkclient reaches the clock in BROM; its partition table is the Smart Clock's; seccfg says
               unlocked (if not, the XDA thread's unlock comes first: the installer only checks)
  2. image     TECHO5's store image, built here (releases carry no Smart Clock image yet): the release's
               Show root filesystem, checked against its signed manifest, made the clock's
               (linux/sparrow/rootfs-from-release.sh), then mkstore.sh -u none -k none, with the
               build's inputs (tools/fetch-inputs.py, linux/sparrow/build-inputs.sh). That part needs
               Linux (or WSL, with --build-only, then --system on Windows). Or yours with --system
  3. backup    system_a, vbmeta_a, oem_a, misc, seccfg, boot_a and the partition table, into
               backups/sparrow-<id>/ (<id> from the eMMC's CID), each checked by size and SHA-256.
               --full-backup reads every partition but userdata. Without a verified backup holding a
               stock system_a nothing is written (--backup points at one made before)
  4. unit      the Wi-Fi driver and the OEM app out of the backup (pure Python, no debugfs), the tables
               out of the app (linux/sparrow/oem-tables.py), vbmeta_a with the linear table
               (linux/sparrow/vbmeta-linear.py)
  5. confirm   says exactly what is erased and how to go back, and asks once
  6. write     the backup checked against its SHA256SUMS again; the store image into system_a,
               vbmeta_a and the archive at the start of userdata, each read back whole; then slot a
               made the active one in misc, only once the rest read back as written. A failed write
               stops the run, and every connection must reach the clock the first one did (eMMC CID)
  7. start     unplug the USB cable, then the power, and plug the power back in: the clock starts TECHO5

--dry-run runs every check and prints every command that would write, and writes nothing.
--for-someone-else and --let-home-assistant-add are as on the other boards.

The install itself runs on Windows, Linux and macOS, with Python 3 and mtkclient at the commit the docs
name; building the image needs Linux or WSL (qemu-user-static with binfmt for arm, uidmap, e2fsprogs, git). BROM: with the
clock's power adapter unplugged, plug the USB cable from the computer into it (nothing shows: the cable
alone does not start it), start this, then hold Vol+ and plug the power adapter in. The clock shows on
the computer as a MediaTek (MT65xx) port for a few seconds, and mtkclient catches it there; missed, it
goes on to fastboot (Android Bootloader Interface): unplug the power and try again.
"""
import argparse
import glob
import hashlib
import io
import json
import os
import re
import shutil
import struct
import subprocess
import sys
import tarfile
import time
import wave
import zlib

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from techo5lib import (LET_ADD_HELP, LET_ADD_MARKER, Release, ask_name, ask_wifi,  # noqa: E402
                       check_gift, check_let_add, check_let_add_release, confirm, default_dir,
                       fail, interactive, let_add_done, new_api_key, note, run_main, step,
                       valid_api_key, wifi_conf, write_private)
from sparrow_ext4 import Ext4, Ext4Error  # noqa: E402

REPO = 'HuskerMinion/techo5'
# Where the clock's unlocks are (bootloader and verified boot): neither is in TECHO5.
XDA = ('https://xdaforums.com/t/lenovo-smart-clock-bootloader-avb-unlock-firmware-region-changer-kernel-source.'
       '4130295/')
# bkerler's mtkclient at the commit docs/install-sparrow.md was done with.
MTK_COMMIT = 'f591dcffa90684ea6e6973c373dd06a8a0a5c640'
BOARD_NAME = 'Lenovo Smart Clock (1st gen, CD-24501F)'
DEFAULT_NAME = 'Smart Clock'
HERE = os.path.dirname(os.path.abspath(__file__))
SPARROW = os.path.join(HERE, 'linux', 'sparrow')
# What install-ivy.py changes for its board, besides the partition lists below, check_layout, first_reads,
# check_unit, unit_files, restore_misc and restore_text: the names of the files and folders, the board's own scripts,
# and what the person at the clock is told to do.
BOARD = 'sparrow'
BOARD_DIR = SPARROW
Parser = argparse.ArgumentParser
CATCH = ("Connect the clock:",
         "1. Unplug the clock's power adapter.",
         "2. Plug the USB cable from this computer into the clock.",
         "3. Hold Vol+ and plug the power adapter back in. Keep holding.",
         "If this does not say \"found the clock\" within 20 seconds, you missed it. Nothing",
         "was written: unplug the power, wait 10 seconds and do step 3 again. (On Windows a",
         "missed clock shows in Device Manager as \"Android Bootloader Interface\".)")
UNPLUG_AGAIN = ("The clock did not answer. Catch it again:",
                "1. Unplug the clock's power adapter now. Leave the USB cable in.")
CATCH_AGAIN = ("3. Now hold Vol+ and plug the power adapter back in. Keep holding.",
               "If this does not say \"connected\" within 20 seconds, you missed it. Nothing",
               "was written: unplug the power, wait 10 seconds and do step 3 again. (On Windows a",
               "missed clock shows in Device Manager as \"Android Bootloader Interface\".)")
START = ('Start the clock:',
         '1. Unplug the USB cable from the clock first. Never leave it in while the clock runs: the',
         "   clock's port powers the cable too.",
         "2. Unplug the clock's power adapter, then plug it back in (without Vol+). The first start",
         '   formats userdata and takes a minute or two. Do not unplug it until the clock face shows:',
         '   a power cut in that time means running this installer again.')
START_RESTORED = ('Start the clock:',
                  '1. Unplug the USB cable from the clock first.',
                  "2. Unplug the clock's power adapter, then plug it back in (without Vol+).",
                  'Android formats userdata and sets itself up as a new clock. On an unlocked clock it may stay',
                  "on Google's coloured dots: Android has started, but the Cast app that draws the setup screen",
                  'stops on an unlocked bootloader.')

SECTOR = 512
# The partitions the install reads or writes, and the stock layout's (29 entries, userdata last).
STOCK_COUNT = 29
NEEDED = ('misc', 'seccfg', 'boot_a', 'system_a', 'vbmeta_a', 'oem_a', 'userdata')
BACKUP_PARTS = ('misc', 'seccfg', 'boot_a', 'vbmeta_a', 'system_a', 'oem_a')
# dm-0 (vbmeta's dm= table) on both tested units: the store image has to fit in it.
DM_SECTORS = 1031864
# The archive /init reads from the start of userdata (tools/linux/sparrow/init: head -c 4194304).
ARCHIVE_BYTES = 4 << 20
# The first read: the partition table, and misc and seccfg where the Smart Clock has them.
HEAD_BYTES = 16 << 20
STORE_LABEL = b'techo5-store'

KO = ('/system/lib/modules/4.4.95+/kernel/drivers/misc/mediatek/connectivity/wlan/gen4-mt7668/'
      'wlan_drv_gen4_mt7668.ko')
# The Bluetooth half of the same chip (/dev/stpbt).
BT_KO = '/system/lib/modules/4.4.95+/kernel/drivers/misc/mediatek/connectivity/bt/mt76xx/sdio/btmtksdio.ko'
OEM_APK = '/app/com.google.android.things.sparrow.oem/app.apk'

WIFI_CONF = 'ctrl_interface=/run/wpa\nupdate_config=0\nnetwork={\n\tssid=%s\n\tscan_ssid=1\n\tpsk=%s\n}\n'


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, 'rb') as f:
        for chunk in iter(lambda: f.read(1 << 20), b''):
            h.update(chunk)
    return h.hexdigest()


def read_file(path):
    with open(path, 'rb') as f:
        return f.read()


def write_bytes(path, data):
    with open(path, 'wb') as f:
        f.write(data.encode('utf-8') if isinstance(data, str) else data)


# ------------------------------------------------------------------------------------------ mtkclient

# Runs mtkclient's own "multi" command (several commands over one connection to the clock) with its
# reconnect at high speed switched off, which "multi" has no switch for: on the clock's USB-A to USB-A
# link that reconnect hangs (the clock's first port, docs/04). It also holds three checks that mtkclient
# does not make, before the command they guard and inside the one connection:
#   - the eMMC's CID, once the download agent has it, against the one the first connection saw, so a
#     batch never runs on another clock (or one that answered without it);
#   - a failed write stops the run (at the pinned commit "multi" goes on to the next command);
#   - a write named in the gates runs only once the files read back before it hash as they should (the
#     A/B record in misc is written only after every other write has read back as written).
# argv: mtk.py (or '' for the installed package), the commands, then the checks as JSON.
MTK_RUNNER = r"""
import binascii, hashlib, json, os, runpy, sys
mtk_py, cmds, conf = sys.argv[1], sys.argv[2], json.loads(sys.argv[3])
if mtk_py:
    sys.path.insert(0, os.path.dirname(os.path.abspath(mtk_py)))
import mtkclient.Library.mtk_main as mm
from mtkclient.Library.DA.mtk_da_handler import DaHandler
def stop(code, why):
    print('TECHO5 STOP: ' + why, flush=True)
    os._exit(code)
def cid_of(mtk):
    try:
        c = mtk.daloader.da.emmc.cid
    except AttributeError:
        c = getattr(getattr(mtk, 'config', None), 'cid', None)
    if isinstance(c, (bytes, bytearray)):
        c = binascii.hexlify(c).decode()
    return (c or '').lower()
def sha(path):
    h = hashlib.sha256()
    with open(path, 'rb') as f:
        for b in iter(lambda: f.read(1 << 20), b''):
            h.update(b)
    return h.hexdigest()
seen = []
handle = DaHandler.handle_da_cmds
def checked(self, mtk, cmd, args):
    if not seen:
        seen.append(1)
        want, got = conf.get('cid', ''), cid_of(mtk)
        if want and got != want:
            stop(3, 'this is not the clock the first connection reached (eMMC CID %s)' % ('differs' if got else 'not given'))
    if cmd == 'wo':
        for path, want in conf.get('gates', {}).get(args.filename, []):
            if not os.path.exists(path) or sha(path) != want:
                stop(5, '%s did not read back as written, so %s was not written' % (os.path.basename(path), args.filename))
    return handle(self, mtk, cmd, args)
DaHandler.handle_da_cmds = checked
wo = DaHandler.da_wo
def da_wo(self, start, length, filename, parttype):
    if not wo(self, start=start, length=length, filename=filename, parttype=parttype):
        stop(4, 'writing %s at %d failed' % (filename, start))
    return True
DaHandler.da_wo = da_wo
class NoReconnect(mm.ArgHandler):
    def __init__(self, args, config):
        super().__init__(args, config)
        config.reconnect = False
mm.ArgHandler = NoReconnect
if mtk_py:
    sys.argv = [mtk_py, 'multi', cmds]
    runpy.run_path(mtk_py, run_name='__main__')
else:
    import mtkclient.mtk
    sys.argv = ['mtk', 'multi', cmds]
    sys.exit(mtkclient.mtk.main() or 0)
"""


def action(*lines):
    """Something the person at the clock has to do now, set apart from everything else on screen."""
    bar = '   ' + '-' * 72
    print('\n' + bar)
    print('   >>> ACTION NEEDED')
    for line in lines:
        print('       ' + line)
    print(bar, flush=True)


# A connection has reached the clock once mtkclient says so, or once a command is running on it (a clock
# still in download mode from the connection before is taken up without the "detected" line).
CONNECTED = re.compile(r'Device detected|EMMC CID:|DaHandler - Writing|Dumped offset|Wrote ')
PROGRESS = re.compile(r'(\d+(?:\.\d+)?)% (Read|Write)')
DONE_OP = re.compile(r'(?:Wrote|Dumped offset .* as) (\S+?)(?: to offset|\.?\r?$)', re.M)


def friendly(name):
    """What a batch's file is, for the progress line."""
    n = re.sub(r'^%s-(?:[wr]-)?' % BOARD, '', name)
    n = re.sub(r'(?:-rb)?(?:\.bin)?(?:\.img)?(?:\.partial)?$', '', n)
    if n.startswith('techo5-system') or n == 'system':
        return 'the TECHO5 image'
    return {'head': 'the partition table', 'archive': 'the settings', 'vbmeta': 'vbmeta_a',
            'userdata': 'the start of userdata'}.get(n, n)


def mask_cid(path):
    """mtkclient prints the eMMC's CID, the unit's own number; people post this log when they ask for help."""
    with open(path, encoding='utf-8', newline='') as f:
        text = f.read()
    clean = re.sub(r'(EMMC CID:\s*)[0-9a-fA-F]{32}', r'\1<hidden>', text)
    if clean != text:
        with open(path, 'w', encoding='utf-8', newline='') as f:
            f.write(clean)


class Mtk:
    """bkerler's mtkclient. Each batch is one connection: the clock is caught in BROM (USB cable in, Vol+
    held while the power adapter goes in), its download agent loaded, and every read and write of the
    batch done over it, by byte offset on the eMMC's user area, so nothing depends on mtkclient's reading
    of the partition table.

    After a batch the clock stays on USB in download mode, and the next batch takes it up there without
    a new catch. Where that does not answer within RECONNECT seconds, nothing has been sent to the clock:
    mtkclient is stopped, the person is asked to catch the clock again, and a new one is started only
    then, so no write can begin while they are told to unplug it.

    mtkclient's own output goes to mtkclient.log in the work folder (--verbose shows it too); the screen
    gets one line saying what is being done, and how far along it is."""

    RECONNECT = 45

    def __init__(self, mtk_py, python=None, verbose=False):
        self.mtk_py, self.python, self.verbose = mtk_py, python or sys.executable, verbose
        self.cid = None
        self.batches = 0
        self.replug_wait = int(os.environ.get('TECHO5_REPLUG_WAIT', '15'))

    def run(self, folder, cmds, conf, ops, timeout):
        """One mtkclient connection. Returns (exit code, output), or None when it reached no clock within
        timeout seconds (then it was stopped before anything was sent)."""
        import queue
        import threading
        p = subprocess.Popen([self.python, '-u', '-c', MTK_RUNNER, self.mtk_py or '', cmds, json.dumps(conf)],
                             cwd=folder, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        q = queue.Queue()

        def pump():
            while True:
                chunk = p.stdout.read1(4096) if hasattr(p.stdout, 'read1') else p.stdout.read(4096)
                q.put(chunk)
                if not chunk:
                    return
        threading.Thread(target=pump, daemon=True).start()
        log = open(os.path.join(folder, 'mtkclient.log'), 'a', encoding='utf-8')
        log.write('\n==== %s  mtk multi %s\n' % (time.strftime('%Y-%m-%d %H:%M:%S'), cmds))
        text, connected, started, shown = '', False, time.time(), ''
        try:
            while True:
                try:
                    chunk = q.get(timeout=1)
                except queue.Empty:
                    chunk = None
                if chunk == b'':
                    break
                if chunk:
                    piece = chunk.decode('utf-8', 'replace')
                    text += piece
                    log.write(piece)
                    log.flush()
                    if self.verbose:
                        sys.stdout.write(piece)
                        sys.stdout.flush()
                if not connected and CONNECTED.search(text):
                    connected, since = True, time.time()
                    if self.verbose:
                        pass
                    elif self.batches:
                        note('connected.')
                    else:
                        note('found the clock. Let go of Vol+, and leave both cables in.')
                    if any(op[0] == 'wo' for op in ops):
                        print('\n   !!! WRITING TO THE CLOCK: DO NOT UNPLUG ANYTHING until this says it is done.\n',
                              flush=True)
                if not connected and timeout and time.time() - started > timeout:
                    # What mtkclient said before the deadline may still wait in the queue: read it all, and
                    # if it reached the clock after all, go on with it rather than stop it mid-write.
                    ended = False
                    while True:
                        try:
                            more = q.get_nowait()
                        except queue.Empty:
                            break
                        if more == b'':
                            ended = True
                            break
                        piece = more.decode('utf-8', 'replace')
                        text += piece
                        log.write(piece)
                        log.flush()
                    if CONNECTED.search(text):
                        if ended:
                            break
                        continue
                    if ended:
                        p.stdout.close()
                        p.wait()
                        return None
                    p.kill()
                    p.wait()
                    while q.get() != b'':
                        pass
                    p.stdout.close()
                    return None
                if connected and not self.verbose and ops:
                    shown = self.progress(text, ops, since, shown)
            p.stdout.close()
            p.wait()
            if shown:
                if p.returncode == 0 and 'TECHO5 STOP' not in text:
                    sys.stdout.write('\r' + ('   [%s] 100%%  done' % ('#' * 20)).ljust(78))
                sys.stdout.write('\n')
            return p.returncode, text
        finally:
            log.close()
            mask_cid(log.name)

    def progress(self, text, ops, since, shown):
        """The one line that says what is being done and how far along it is; shown is what it says now."""
        done = min(len(DONE_OP.findall(text)), len(ops))
        tail = text[-400:].replace('\r', '\n')
        m = list(PROGRESS.finditer(tail))
        part = float(m[-1].group(1)) / 100 if m and done < len(ops) else 0.0
        total = sum(op[2] for op in ops) or 1
        got = sum(op[2] for op in ops[:done]) + (ops[done][2] * part if done < len(ops) else 0)
        pct = 100.0 * got / total
        if done < len(ops):
            kind, name = ops[done][0], ops[done][3]
            what = ('writing ' if kind == 'wo' else 'checking ' if name.endswith('-rb.bin')
                    else 'reading ') + friendly(name)
        else:
            what = 'done'
        spent = time.time() - since
        left = ' about %d min left' % max(1, round(spent * (100 - pct) / pct / 60)) \
            if 3 < pct < 100 and spent > 20 else ''
        line = '   [%-20s] %3d%%  %s%s' % ('#' * int(pct / 5), pct, what, left)
        if line != shown:
            sys.stdout.write('\r' + line.ljust(78))
            sys.stdout.flush()
        return line

    def batch(self, folder, ops, what, gates=None):
        """ops: ('ro', offset, length, name) or ('wo', offset, length, name), name a file in folder (whose
        own path may hold spaces: mtkclient splits its commands at spaces, so it runs from there).
        gates: {name of a 'wo': [(name of an earlier 'ro', its SHA-256), ...]}, checked in the connection
        before that write runs. From the second batch on, the clock must be the one the first reached."""
        for op in ops:
            if not re.match(r'^[A-Za-z0-9_.-]+$', op[3]):
                raise ValueError('mtkclient file name %r' % op[3])
        cmds = ';'.join('%s %d %d %s' % op for op in ops)
        conf = {'cid': self.cid or '',
                'gates': {w: [[os.path.join(folder, n), h] for n, h in g] for w, g in (gates or {}).items()}}
        if self.batches:
            note('connecting to the clock again (it is still connected: leave both cables in)')
            got = self.run(folder, cmds, conf, ops, self.RECONNECT)
            if got is None:
                action(*UNPLUG_AGAIN,
                       *(["2. Press Enter here once it is unplugged."] if interactive() else
                         ["2. Wait: this goes on in %d seconds." % self.replug_wait]))
                if interactive():
                    input('')
                else:
                    time.sleep(self.replug_wait)
                action(*CATCH_AGAIN)
                got = self.run(folder, cmds, conf, ops, 0)
        else:
            action(*CATCH)
            note('waiting for the clock ...')
            got = self.run(folder, cmds, conf, ops, 0)
        self.batches += 1
        code, out = got
        stopped = re.search(r'TECHO5 STOP: (.*)', out)
        if stopped:
            fail('stopped in the middle of %s: %s' % (what, stopped.group(1).strip()))
        m = re.search(r'EMMC CID:\s*([0-9a-fA-F]{32})', out)
        if m:
            cid = m.group(1).lower()
            if self.cid and cid != self.cid:
                fail('mtkclient reached another clock than the first time (%s)' % what)
            self.cid = cid
        # Not every line with "error" in it is one (mtkclient logs retries and harmless warnings): a
        # failed write stops the runner above, every read is checked by its size below, and the writes
        # by their read back. Only a crash or a non-zero exit is taken from the output itself.
        if code != 0 or re.search(r'(?m)^Traceback \(most recent call last\)', out):
            tail = '\n   '.join(l for l in out.replace('\r', '\n').splitlines()[-8:] if l.strip())
            fail('mtkclient failed (%s):\n   %s\n   (all of its output: %s)'
                 % (what, tail, os.path.join(folder, 'mtkclient.log')))
        for op in ops:
            if op[0] == 'ro':
                path = os.path.join(folder, op[3])
                got = os.path.getsize(path) if os.path.exists(path) else 0
                if got != op[2]:
                    fail('mtkclient read %d bytes at %d, not %d (%s)' % (got, op[1], op[2], what))
        return out


# ------------------------------------------------------------------------------------------ GPT

class GPTError(Exception):
    pass


class Entry:
    def __init__(self, name, first, last, guid):
        self.name, self.first, self.last, self.guid = name, first, last, guid

    @property
    def sectors(self):
        return self.last - self.first + 1

    @property
    def offset(self):
        return self.first * SECTOR

    @property
    def size(self):
        return self.sectors * SECTOR


def read_gpt(head):
    """The partitions in the primary table (sectors 0 to 33), checked by both CRCs."""
    if len(head) < 2 * SECTOR or head[SECTOR:SECTOR + 8] != b'EFI PART':
        raise GPTError('no GPT header at sector 1')
    hdr = bytearray(head[SECTOR:SECTOR + 92])
    hsize = struct.unpack_from('<I', hdr, 12)[0]
    crc = struct.unpack_from('<I', hdr, 16)[0]
    hdr[16:20] = bytes(4)
    if hsize != 92 or zlib.crc32(bytes(hdr)) != crc:
        raise GPTError('the GPT header fails its CRC')
    lba, count, esize, ecrc = struct.unpack_from('<QIII', hdr, 72)
    raw = head[lba * SECTOR:lba * SECTOR + count * esize]
    if lba != 2 or esize != 128 or len(raw) != count * esize or zlib.crc32(raw) != ecrc:
        raise GPTError('the partition entries fail their CRC')
    parts = []
    for i in range(count):
        e = raw[i * esize:(i + 1) * esize]
        if e[:16] == bytes(16):
            continue
        first, last = struct.unpack_from('<QQ', e, 32)
        name = e[56:128].decode('utf-16-le').rstrip('\0')
        parts.append(Entry(name, first, last, e[16:32]))
    return parts


def check_layout(parts):
    """'' when this is the Smart Clock's table, else why not."""
    names = [p.name for p in parts]
    missing = [n for n in NEEDED if n not in names]
    if missing:
        return 'no %s partition' % ', '.join(missing)
    if len(parts) != STOCK_COUNT or names[-1] != 'userdata':
        return '%d partitions, userdata %s (the Smart Clock has %d, userdata last)' % (
            len(parts), 'last' if names[-1] == 'userdata' else 'not last', STOCK_COUNT)
    by = {p.name: p for p in parts}
    if by['system_a'].sectors < DM_SECTORS:
        return 'system_a is smaller than dm-0 (%d sectors)' % by['system_a'].sectors
    return ''


def seccfg_unlocked(data):
    """seccfg v4: magic MMMM, lock_state at 0x0C (3 unlocked, 1 locked), end magic EEEE at 0x18."""
    if data[:4] != b'MMMM' or data[0x18:0x1C] != b'EEEE':
        return None
    return struct.unpack_from('<I', data, 0x0C)[0] == 3


# ------------------------------------------------------------------------------------------ A/B record

def ab_crc(rec):
    return struct.pack('>I', zlib.crc32(bytes(rec[:28])))


def ab_active_a(misc):
    """misc with slot a the one the bootloader starts: libavb's AvbABData at byte 2048 (magic "\\0AB0",
    version 1.0, slots a and b as {priority, tries left, successful, reserved}, 12 reserved bytes,
    CRC-32 big-endian over the first 28), as `fastboot set_active a` leaves it: a priority 15 with 7
    tries, b below it. The store's /init marks a successful at its first start. None when the record is
    not one this knows."""
    rec = bytearray(misc[2048:2080])
    if rec[:4] != b'\0AB0' or ab_crc(rec) != bytes(rec[28:32]):
        return None
    rec[8:12] = bytes([15, 7, 0, 0])
    rec[12] = min(rec[12], 14)
    rec[28:32] = ab_crc(rec)
    out = bytearray(misc)
    out[2048:2080] = rec
    return bytes(out)


# ------------------------------------------------------------------------------------------ backup

def unit_id(cid):
    """The backup folder's name: from the eMMC's CID, hashed, so the folder name does not carry it."""
    return hashlib.sha256(bytes.fromhex(cid)).hexdigest()[:12]


def disk_guid(gpt):
    """The disk GUID in a primary GPT's header (sector 1), set when the eMMC was partitioned and kept by
    every write this installer or mtkclient makes; None if there is no header."""
    if len(gpt) < 2 * SECTOR or gpt[SECTOR:SECTOR + 8] != b'EFI PART':
        return None
    return gpt[SECTOR + 56:SECTOR + 72]


def restore_misc(misc):
    """misc for --restore: only slot a is written back, so it must start that one, whichever slot the
    backup's record had active. None when the record is not one this knows."""
    return ab_active_a(misc)


def backup_verified(folder, parts, cid, gpt_head, by_hand=False):
    """'' when folder holds a verified backup of this unit (its CID, and every part the size the
    partition table says), else why not. by_hand takes a folder of <partition>.bin files made some other
    way (mtkclient's rl, as docs/04 of the clock's first port did), which says which clock it came from
    only through its gpt.bin: its disk GUID must be this clock's."""
    try:
        marker = read_file(os.path.join(folder, 'verified')).decode('ascii', 'replace')
    except OSError:
        marker = None
        if not by_hand:
            return 'no verified backup in %s' % folder
    if marker is not None:
        m = re.search(r'unit=([0-9a-f]{12})', marker)
        if not m or (cid and m.group(1) != unit_id(cid)):
            return 'the backup in %s is of another unit' % folder
    else:
        try:
            theirs = disk_guid(read_file(os.path.join(folder, 'gpt.bin')))
        except OSError:
            theirs = None
        if theirs is None:
            return ('%s has no gpt.bin (mtkclient\'s rl writes one) to tell which clock it came from' % folder)
        if theirs != disk_guid(gpt_head):
            return 'the backup in %s is of another clock (its gpt.bin\'s disk GUID is not this one\'s)' % folder
    by = {p.name: p for p in parts}
    for n in BACKUP_PARTS:
        path = os.path.join(folder, n + '.bin')
        if not os.path.exists(path) or os.path.getsize(path) != by[n].size:
            return '%s in %s is missing or not the size of the partition' % (n + '.bin', folder)
    return ''


def make_backup(mtk, parts, gpt_head, folder, full):
    os.makedirs(folder, mode=0o700, exist_ok=True)
    if os.name != 'nt':
        os.chmod(folder, 0o700)
    take = [p for p in parts if p.name != 'userdata'] if full else [p for p in parts if p.name in BACKUP_PARTS]
    total = sum(p.size for p in take)
    free = shutil.disk_usage(folder).free
    if free < total + (256 << 20):
        fail('the backup needs %d MiB free in %s, and there are %d MiB' % ((total >> 20) + 256, folder, free >> 20))
    note('reading %d partitions (%d MiB) over USB: about %d minutes on the BROM link'
         % (len(take), total >> 20, max(1, total // (600 << 10) // 60)))
    sums = []
    write_bytes(os.path.join(folder, 'gpt.bin'), gpt_head)
    sums.append('%s  gpt.bin' % hashlib.sha256(gpt_head).hexdigest())
    mtk.batch(folder, [('ro', p.offset, p.size, p.name + '.bin.partial') for p in take], 'the backup')
    for p in take:
        path = os.path.join(folder, p.name + '.bin')
        os.replace(path + '.partial', path)
        sums.append('%s  %s' % (sha256_file(path), p.name + '.bin'))
        note('%s: %d MiB' % (p.name, p.size >> 20))
    write_bytes(os.path.join(folder, 'SHA256SUMS'), '\n'.join(sums) + '\n')
    write_bytes(os.path.join(folder, 'RESTORE.txt'), restore_text(parts))
    # Last, so a backup that stopped anywhere above is never taken as verified.
    write_bytes(os.path.join(folder, 'verified'), 'verified %s unit=%s full=%d\n'
                % (time.strftime('%Y-%m-%dT%H:%M:%S'), unit_id(mtk.cid), int(full)))


def restore_text(parts):
    by = {p.name: p for p in parts}
    return '\n'.join([
        "The way back to Lenovo's Android for this clock (docs/install-sparrow.md, \"The way back\").",
        '',
        'The installer does it, each part read back, from this folder:',
        '',
        '    python3 tools/install-sparrow.py --restore --backup <this folder>',
        '',
        'By hand: power adapter out, USB cable from the computer in, start mtkclient, then hold Vol+ and',
        "plug the power adapter in. In this folder (--noreconnect: mtkclient's reconnect hangs on the",
        "clock's USB link):",
        '',
        '    mtk w system_a,vbmeta_a,misc system_a.bin,vbmeta_a.bin,misc.bin --noreconnect',
        '',
        'misc.bin starts the slot that was active when the backup was made: if that was b, run',
        '`fastboot set_active a` afterwards (the installer\'s --restore makes a the active one itself).',
        '',
        'Then unplug the USB cable, then the power, and plug the power back in. Android starts as a new',
        'clock: its userdata was formatted by TECHO5, so it sets itself up again. On an unlocked clock it',
        "may stay on Google's dots: Android has started, but the Cast app that draws the setup screen",
        'stops on an unlocked bootloader.',
        '',
        'Offsets, for mtk wo: system_a %d, vbmeta_a %d, misc %d (bytes).'
        % (by['system_a'].offset, by['vbmeta_a'].offset, by['misc'].offset),
        ''])


def stock_bluetooth(path):
    """The Bluetooth driver out of a stock system_a image, or None: the clock runs without it."""
    try:
        with open(path, 'rb') as f:
            ko = Ext4(f).read(BT_KO)
    except Ext4Error:
        return None
    return ko if b'vermagic=4.4.95+ ' in ko else None


def stock_system(path):
    """The Wi-Fi driver out of a stock system_a image, or raise Ext4Error (TECHO5's store has none)."""
    with open(path, 'rb') as f:
        ko = Ext4(f).read(KO)
    if b'vermagic=4.4.95+ ' not in ko:
        raise Ext4Error('the driver in %s is not for the 4.4.95+ kernel' % path)
    return ko


# ------------------------------------------------------------------------------------------ unit files

def first_reads(a, work):
    """More to read in the first connection, as batch() takes it, for check_unit. Nothing for the clock."""
    return []


def check_unit(mtk, by, folder, work, system, fresh):
    """What else has to hold before anything is written, with the backup read (fresh: just now, else in an
    earlier run; folder is None in a dry run that has no backup yet). Nothing for the clock."""


def silence_wav():
    buf = io.BytesIO()
    w = wave.open(buf, 'wb')
    w.setnchannels(2)
    w.setsampwidth(2)
    w.setframerate(48000)
    w.writeframes(bytes(48000 * 4 * 8))
    w.close()
    return buf.getvalue()


def unit_files(folder, work):
    """name -> bytes for the archive's lenovo/, from the backup: as unit-files.sh makes them."""
    files = {}
    try:
        files['modules/wlan_drv_gen4_mt7668.ko'] = stock_system(os.path.join(folder, 'system_a.bin'))
        with open(os.path.join(folder, 'oem_a.bin'), 'rb') as f:
            apk = Ext4(f).read(OEM_APK)
    except Ext4Error as e:
        fail("the backup's stock partitions do not hold what TECHO5 needs: %s" % e)
    bt = stock_bluetooth(os.path.join(folder, 'system_a.bin'))
    if bt:
        files['modules/btmtksdio.ko'] = bt
    else:
        note("the stock system has no Bluetooth driver for its kernel: the clock will run without Bluetooth")
    out = os.path.join(work, BOARD + '-tables')
    os.makedirs(out, exist_ok=True)
    write_bytes(os.path.join(out, 'oem.apk'), apk)
    r = subprocess.run([sys.executable, '-I', os.path.join(SPARROW, 'oem-tables.py'), os.path.join(out, 'oem.apk'), out],
                       stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    if r.returncode != 0:
        fail("the amplifier and microphone tables are not in Lenovo's OEM app as expected:\n   %s"
             % r.stdout.decode('utf-8', 'replace').strip())
    for n in ('amp_hiz.bin', 'amp_init.bin', 'mic_init.bin'):
        files[n] = read_file(os.path.join(out, n))
    shutil.rmtree(out)
    files['silence.wav'] = silence_wav()
    return files


def linear_vbmeta(folder, work):
    """vbmeta_a with the linear table, from the backup's (vbmeta-linear.py), or the backup's as it is when
    it has one already (a clock that ran the hand-built images)."""
    src = os.path.join(folder, 'vbmeta_a.bin')
    data = read_file(src)
    if re.search(rb'dm="1 vroot none rw 1,0 \d+ linear ', data):
        out = src
    else:
        out = os.path.join(work, BOARD + '-vbmeta_a.img')
        r = subprocess.run([sys.executable, '-I', os.path.join(BOARD_DIR, 'vbmeta-linear.py'), src, out],
                           stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        if r.returncode != 0:
            fail('vbmeta_a cannot be given the linear table:\n   %s' % r.stdout.decode('utf-8', 'replace').strip())
    m = re.search(rb'dm="1 vroot none rw 1,0 (\d+) linear ', read_file(out))
    return out, int(m.group(1))


def settings_files(gift, name, psk, wifi, let_add=False, ssh_key=None):
    """What the store's /init puts into the unit's state directory at the first boot, as name -> text:
    as the other boards' installers stage them."""
    if gift:
        return {'firstrun': ''}
    files = {'name': name + '\n'}
    if let_add:
        files[LET_ADD_MARKER] = ''
    else:
        files['psk'] = psk + '\n'
    if ssh_key:
        files['ssh/authorized_keys'] = ssh_key + '\n'
        files['state.json'] = '{"security":{"ssh":true}}\n'
    if wifi:
        files['wpa_supplicant.conf'] = wifi
    return files


def archive(settings, lenovo):
    """The tar archive /init reads from the start of userdata, zero-padded to ARCHIVE_BYTES."""
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode='w', format=tarfile.USTAR_FORMAT) as t:
        def add(name, data, mode):
            info = tarfile.TarInfo(name)
            info.size, info.mode, info.mtime = len(data), mode, 0
            t.addfile(info, io.BytesIO(data))
        for n, text in sorted(settings.items()):
            add('settings/' + n, text.encode('utf-8'), 0o600)
        for n, data in sorted(lenovo.items()):
            add('lenovo/' + n, data, 0o644)
    data = buf.getvalue()
    if len(data) > ARCHIVE_BYTES:
        fail('the archive comes to %d bytes, more than the %d the first boot reads' % (len(data), ARCHIVE_BYTES))
    return data.ljust(ARCHIVE_BYTES, b'\0')


def check_store_image(path, dm_sectors):
    """A store image made by mkstore.sh: ext4 labeled techo5-store, no Lenovo files in /lenovo, within
    dm-0."""
    size = os.path.getsize(path)
    if size % SECTOR or size > dm_sectors * SECTOR:
        fail('%s is %d bytes: not whole sectors, or larger than dm-0 (%d sectors)' % (path, size, dm_sectors))
    with open(path, 'rb') as f:
        f.seek(1024)
        sb = f.read(1024)
    if len(sb) < 1024 or struct.unpack_from('<H', sb, 0x38)[0] != 0xEF53 or sb[0x78:0x88].rstrip(b'\0') != STORE_LABEL:
        fail('%s is not a TECHO5 store image (ext4 labeled techo5-store)' % path)
    with open(path, 'rb') as f:
        e = Ext4(f)
        try:
            e.read('/init')
            marker = e.read('/.techo5-store')
        except Ext4Error as err:
            fail('%s is not a store image: %s' % (path, err))
        if ('board=%s' % BOARD).encode() not in marker:
            fail('%s is a store for another board' % path)
        try:
            e.read('/lenovo/modules/wlan_drv_gen4_mt7668.ko')
            fail('%s carries a unit\'s Lenovo files: make the image with mkstore.sh -u none' % path)
        except Ext4Error:
            pass


USERNS_SYSCTL = '/proc/sys/kernel/apparmor_restrict_unprivileged_userns'


def check_userns():
    """The build sets file owners as root inside a user namespace. Ubuntu 23.10 and newer can make one that
    holds no rights (AppArmor), and the build would then stop in the middle of unpacking."""
    try:
        r = subprocess.run(['unshare', '-Ur', 'chroot', '/', '/bin/true'], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    except FileNotFoundError:
        fail('building the image needs the unshare command (package util-linux), and this computer does not have it')
    if r.returncode == 0:
        return
    try:
        with open(USERNS_SYSCTL) as f:
            restricted = f.read().strip() == '1'
    except OSError:
        restricted = False
    if restricted:
        fail('this computer does not let the image build work in a user namespace (Ubuntu\'s AppArmor rule).\n'
             '   Build the image on another Linux computer with\n'
             '   python3 tools/install-sparrow.py --build-only\n'
             '   then run the install here with --system and the image it names. Or lift the rule until the next restart:\n'
             '   sudo sysctl kernel.apparmor_restrict_unprivileged_userns=0')
    fail('building the image needs user namespaces, and this computer does not allow them (unshare -Ur failed)')


def build_store(rel, work, inputs):
    """TECHO5's store image for the clock, built on this computer from the release's Show root filesystem.
    Linux only (WSL counts): the build runs Alpine's armv7 tools under qemu in a user namespace."""
    if not sys.platform.startswith('linux'):
        fail('building the Smart Clock\'s image needs Linux, and this is %s. In WSL (or on a Linux computer) run\n'
             '   python3 tools/install-sparrow.py --build-only\n'
             '   then run the install here with --system and the image it names.' % sys.platform)
    for exe, pkg in (('unshare', 'util-linux'), ('mke2fs', 'e2fsprogs'), ('git', 'git'), ('bash', 'bash')):
        if not shutil.which(exe):
            fail('building the image needs %s (%s)' % (exe, pkg))
    if not os.path.exists('/proc/sys/fs/binfmt_misc/qemu-arm'):
        fail('building the image runs armv7 programs, and this computer has no qemu-arm binfmt: install\n'
             '   qemu-user-static (Debian and Ubuntu: sudo apt install qemu-user-static binfmt-support)')
    check_userns()
    env = dict(os.environ, APK=os.path.join(inputs, 'apk.static'), PATH='/usr/bin:/bin:' + os.environ.get('PATH', ''))

    def sh(what, *cmd):
        note(what)
        r = subprocess.run(list(cmd), env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        if r.returncode != 0:
            tail = '\n   '.join(r.stdout.decode('utf-8', 'replace').strip().splitlines()[-8:])
            fail('%s failed:\n   %s' % (what, tail))
    have = lambda *names: all(glob.glob(os.path.join(inputs, n)) for n in names)  # noqa: E731
    if not have('alpine-minirootfs-*-armv7.tar.gz', 'busybox.static', 'apk.static', 'apks312/wpa_supplicant-2.9-*.apk'):
        sh('fetching the build inputs into %s (tools/fetch-inputs.py)' % inputs,
           sys.executable, os.path.join(HERE, 'fetch-inputs.py'), '--device', 'show', '--out', inputs)
    if not have('sparrow/tinymix', 'sparrow/tinyplay', 'sparrow/i2cseq'):
        sh('building tinymix, tinyplay and i2cseq (linux/sparrow/build-inputs.sh, a few minutes)',
           'bash', os.path.join(SPARROW, 'build-inputs.sh'), '-i', inputs, '-w', os.path.join(work, 'sparrow-inputs'))
    src = rel.rootfs('arm')
    note('root filesystem %s checked against the signed manifest' % os.path.basename(src))
    rootfs = os.path.join(work, BOARD + '-rootfs-%s.tar.gz' % rel.version)
    sh("making it the clock's (linux/sparrow/rootfs-from-release.sh)",
       'bash', os.path.join(BOARD_DIR, 'rootfs-from-release.sh'), src, rootfs, '-i', inputs)
    img = os.path.join(work, 'techo5-system-%s-%s.img' % (BOARD, rel.version))
    sh('building the store image (linux/sparrow/mkstore.sh -u none -k none)',
       'bash', os.path.join(BOARD_DIR, 'mkstore.sh'), '-r', rootfs, '-u', 'none', '-k', 'none', '-o', img,
       '-i', inputs, '-w', os.path.join(work, BOARD + '-store'))
    return img


def unpack_system(path, work):
    if not path.endswith('.gz'):
        return path
    import gzip
    out = os.path.join(work, os.path.basename(path)[:-3])
    with gzip.open(path, 'rb') as src, open(out, 'wb') as dst:
        shutil.copyfileobj(src, dst, 1 << 20)
    return out


def mtkclient_commit(mtk_py):
    """The commit of the mtkclient this runs with, or None when nothing says: a checkout's git HEAD, or
    the commit pip recorded for an install from git (direct_url.json)."""
    if mtk_py:
        d = os.path.dirname(os.path.abspath(mtk_py))
        if not os.path.exists(os.path.join(d, '.git')) or not shutil.which('git'):
            return None
        r = subprocess.run(['git', '-C', d, 'rev-parse', 'HEAD'], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
        return r.stdout.decode().strip() or None if r.returncode == 0 else None
    try:
        from importlib import metadata
        info = json.loads(metadata.distribution('mtkclient').read_text('direct_url.json') or '{}')
    except Exception:
        return None
    return info.get('vcs_info', {}).get('commit_id')


def check_sums(folder):
    """Every file SHA256SUMS in a backup names still hashes as it did when it was read, checked again just
    before anything is written: the unit's files come out of it, and it is the way back. '' when it
    does, None when the folder has no SHA256SUMS (a backup made by hand), else what differs."""
    try:
        lines = read_file(os.path.join(folder, 'SHA256SUMS')).decode('ascii').split('\n')
    except OSError:
        return None
    for line in [x for x in lines if x.strip()]:
        want, name = line.split(None, 1)
        path = os.path.join(folder, name.strip())
        if not os.path.exists(path) or sha256_file(path) != want:
            return '%s in %s is not as SHA256SUMS says' % (name.strip(), folder)
    return ''


def write_checked(mtk, work, plan, what, gated):
    """plan: (offset, a file in work, what it is), in order. Each is written and read back whole in one
    connection; gated (the A/B record in misc) is written only once every write before it has read back
    as written, so a write that fails or is cut off never ends with the clock pointed at it."""
    ops, checks, gate = [], [], []
    for off, n, label in plan:
        path = os.path.join(work, n)
        rb = n.rsplit('.', 1)[0] + '-rb.bin'
        want = sha256_file(path)
        ops += [('wo', off, os.path.getsize(path), n), ('ro', off, os.path.getsize(path), rb)]
        checks.append((label, rb, want))
        if n == gated:
            gates = {n: list(gate)}
        gate.append((rb, want))
    # mtkclient makes the read-back copies, and one holds the Home Assistant key and the Wi-Fi settings.
    old = os.umask(0o077)
    try:
        mtk.batch(work, ops, what, gates=gates)
        for label, rb, want in checks:
            if sha256_file(os.path.join(work, rb)) != want:
                fail('%s did not read back as written; run this again (the backup is kept)' % label)
            note('%s: written and read back' % label)
    finally:
        os.umask(old)
        for _, rb, _ in checks:
            try:
                os.remove(os.path.join(work, rb))
            except OSError:
                pass


def confirm_avb():
    """Asks once (a second time after a typo) whether the clock's verified boot is unlocked, which
    nothing here can read; any case of UNLOCKED goes on. --avb-unlocked answers it beforehand."""
    if not interactive():
        fail('nobody is at the terminal to say whether AVB is unlocked: pass --avb-unlocked once it is')
    for line in ["The clock's verified boot (AVB) has to be unlocked as well, from the XDA thread:",
                 '  ' + XDA,
                 'Nothing here can read that. Without it the clock does not start TECHO5, and the way back',
                 'is the backup.']:
        print('   ' + line)
    for _ in range(2):
        if input('   Type UNLOCKED to go on: ').strip().upper() == 'UNLOCKED':
            return
        print('   That was not UNLOCKED.')
    fail('stopped; nothing was changed on the unit (--avb-unlocked skips this question)')


def restore(a, mtk, parts, gpt_head, work):
    """--restore: this clock's backup written back (system_a, vbmeta_a, misc), and the start of userdata
    blanked as the AVB unlock leaves it, so Android formats it and sets itself up again. Each part is read
    back whole; misc, with slot a made the active one (a backup can hold slot b active, and only slot a
    is written back), goes only once system_a and vbmeta_a have read back as written, and userdata is
    blanked after it."""
    step('restore')
    by = {p.name: p for p in parts}
    folder = os.path.abspath(a.backup or os.path.join(a.backups, BOARD + '-' + unit_id(mtk.cid)))
    why = backup_verified(folder, parts, mtk.cid, gpt_head, by_hand=bool(a.backup))
    if why:
        fail('%s. Nothing was written.' % why)
    sums = check_sums(folder)
    if sums:
        fail('%s. Nothing was written.' % sums)
    note('backup: %s (%s)' % (folder, 'checked against its SHA256SUMS' if sums == '' else
                              'made by hand: its gpt.bin is this clock\'s; no SHA256SUMS, so its files are\n'
                              '   checked by size only'))
    try:
        stock_system(os.path.join(folder, 'system_a.bin'))
    except (Ext4Error, OSError) as e:
        fail("the backup's system_a is not stock Android (%s). Nothing was written." % e)
    misc = restore_misc(read_file(os.path.join(folder, 'misc.bin')))
    if misc is None:
        fail("the backup's misc has no A/B record this knows, so slot a cannot be made the one that\n"
             'starts. Nothing was written.')
    # misc before userdata is blanked: a cut after it leaves Android pointed at and whole, with a
    # userdata it formats anyway when it does not recognise it.
    plan = [(by['system_a'].offset, BOARD + '-r-system_a.bin', 'system_a', 'system_a.bin'),
            (by['vbmeta_a'].offset, BOARD + '-r-vbmeta_a.bin', 'vbmeta_a', 'vbmeta_a.bin'),
            (by['misc'].offset, BOARD + '-r-misc.bin', 'misc', 'misc.bin'),
            (by['userdata'].offset, BOARD + '-r-userdata.bin', 'the start of userdata, blanked', None)]
    if a.dry_run:
        print('\nDry run: every check passed. A real run would then do this (after the confirm):')
        for off, n, label, src in plan:
            print('   would run: mtk wo %d <%s>' % (off, src or 'zeros, %d MiB' % (ARCHIVE_BYTES >> 20)))
        print('\nNothing was written to the clock.')
        return
    confirm(a.force, ["About to write this clock's backup back: system_a, vbmeta_a and misc from %s," % folder,
                      'and blank the start of userdata. TECHO5 and everything it kept are gone after this;',
                      "Android starts as a new clock."], word='RESTORE')
    try:
        for off, n, label, src in plan:
            if src == 'misc.bin':
                write_bytes(os.path.join(work, n), misc)
            elif src:
                shutil.copyfile(os.path.join(folder, src), os.path.join(work, n))
            else:
                write_bytes(os.path.join(work, n), bytes(ARCHIVE_BYTES))
        note('writing system_a (%d MiB), vbmeta_a, misc and the start of userdata, and reading each back whole,\n'
             '   in one go (about %d minutes)' % (by['system_a'].size >> 20,
                                                   max(1, 2 * by['system_a'].size // (600 << 10) // 60)))
        write_checked(mtk, work, [x[:3] for x in plan], 'restoring', BOARD + '-r-misc.bin')
    finally:
        for _, n, _, _ in plan:
            try:
                os.remove(os.path.join(work, n))
            except OSError:
                pass
    step('start')
    print('\nDONE: the backup is back on the clock.')
    action(*START_RESTORED)


# ------------------------------------------------------------------------------------------ main

def main(argv=None):
    ap = Parser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument('--release', default='latest', help='a release tag, or latest, whose Show root filesystem the '
                    'image is built from')
    ap.add_argument('--system', help='a store image you built (--build-only, or tools/linux/sparrow/mkstore.sh -u none -k none), .img or .img.gz')
    ap.add_argument('--build-only', action='store_true', help='build the store image and stop (Linux or WSL); no clock needed')
    ap.add_argument('--inputs', default=default_dir('TECHO5_INPUTS', 'inputs'), help='the build inputs (default: inputs/)')
    ap.add_argument('--backup', help='a verified backup of this clock made before by this installer (its folder)')
    ap.add_argument('--full-backup', action='store_true', help='back up every partition but userdata (about an hour)')
    ap.add_argument('--avb-unlocked', action='store_true', help="say the clock's verified boot is unlocked (XDA thread "
                    'the docs link), so this does not ask')
    ap.add_argument('--name', help='the name Home Assistant shows, e.g. Bedroom')
    ap.add_argument('--key-file', help='where the Home Assistant key is kept (default: in the backup folder)')
    ap.add_argument('--ssh-key', help='an SSH public key the clock accepts from the start (SSH is switched on)')
    ap.add_argument('--wifi', help='a Wi-Fi network to join (its passphrase is asked for)')
    ap.add_argument('--wifi-passphrase-file', help='a file holding the --wifi passphrase, for running from a script')
    ap.add_argument('--for-someone-else', action='store_true',
                    help='a gift install: no Wi-Fi, name or key is asked for or written')
    ap.add_argument('--let-home-assistant-add', action='store_true', help=LET_ADD_HELP)
    ap.add_argument('--dry-run', action='store_true', help='run every check, print every command that would write; '
                    'write nothing')
    ap.add_argument('--force', action='store_true', help='do not ask before writing (needs --avb-unlocked)')
    ap.add_argument('--restore', action='store_true', help="write this clock's backup back (system_a, vbmeta_a, "
                    'misc; userdata blanked so Android sets it up again): the way back to Android')
    ap.add_argument('--backups', default=default_dir('TECHO5_BACKUPS', 'backups'))
    ap.add_argument('--work', default=default_dir('TECHO5_WORK', 'build'))
    ap.add_argument('--verbose', action='store_true', help="show mtkclient's own output too (it always goes to "
                    'mtkclient.log in the work folder)')
    ap.add_argument('--mtk', default='', help="mtkclient's mtk.py, in a checkout of bkerler's mtkclient (default: the "
                    'mtkclient package installed in the Python this runs with)')
    a = ap.parse_args(argv)
    check_gift(a, **{'--name': a.name, '--wifi': a.wifi, '--wifi-passphrase-file': a.wifi_passphrase_file,
                     '--key-file': a.key_file, '--ssh-key': a.ssh_key})
    check_let_add(a, **{'--key-file': a.key_file, '--for-someone-else': a.for_someone_else})
    gift, let_add = a.for_someone_else, a.let_home_assistant_add

    if a.build_only:
        step('the image')
        os.makedirs(a.work, exist_ok=True)
        rel = Release(REPO, a.release, a.work)
        img = build_store(rel, os.path.abspath(a.work), os.path.abspath(a.inputs))
        check_store_image(img, DM_SECTORS)
        print('\nThe store image is %s (%d MiB). Install it with:' % (img, os.path.getsize(img) >> 20))
        print('   python3 tools/install-sparrow.py --system <that file> ...')
        return

    # ------------------------------------------------------------------------------------ 1. checks
    step('checks')
    if a.force and not a.avb_unlocked and not a.restore:
        fail("--force does not answer the AVB question: pass --avb-unlocked as well, once the clock's verified\n"
             '   boot is unlocked (the XDA thread: %s)' % XDA)
    if a.mtk and not os.path.exists(a.mtk):
        fail('nothing at %s' % a.mtk)
    if not a.mtk and subprocess.run([sys.executable, '-c', 'import mtkclient.mtk'], stdout=subprocess.DEVNULL,
                                    stderr=subprocess.DEVNULL).returncode != 0:
        fail("bkerler's mtkclient is not installed in this Python (%s): pip install "
             'git+https://github.com/bkerler/mtkclient@%s, or pass --mtk with a checkout\'s mtk.py' % (sys.executable, MTK_COMMIT))
    commit = mtkclient_commit(a.mtk)
    if commit and commit != MTK_COMMIT:
        fail('mtkclient is at %s, not %s, the commit this installer was checked with (the docs say how to\n'
             '   install that one)' % (commit[:12], MTK_COMMIT[:12]))
    note('mtkclient at %s' % (commit[:12] if commit else 'a commit nothing records (an install not from git): '
                              'make sure it is %s' % MTK_COMMIT[:12]))
    for path in [x for x in (a.system, a.backup) if x]:
        if not os.path.exists(path):
            fail('nothing at %s' % path)
    pub = None
    if a.ssh_key:
        ssh_path = os.path.expanduser(a.ssh_key)
        if not os.path.exists(ssh_path):
            fail('nothing at %s' % a.ssh_key)
        with open(ssh_path) as f:
            pub = f.read().strip()
        if not pub.startswith(('ssh-', 'ecdsa-', 'sk-')) or '\n' in pub:
            fail('%s does not look like one SSH public key' % a.ssh_key)
        note('SSH key: %s (SSH is switched on)' % a.ssh_key)
    os.makedirs(a.work, exist_ok=True)
    mtk = Mtk(a.mtk, verbose=a.verbose)
    work = os.path.abspath(a.work)
    # The start of the eMMC, in one go: the partition table, and on the Smart Clock misc and seccfg too
    # (both within the first 16 MiB); read again after the table if a layout puts them further out.
    mtk.batch(work, [('ro', 0, HEAD_BYTES, BOARD + '-head.bin')] + first_reads(a, work), 'reading the partition table')
    head = read_file(os.path.join(work, BOARD + '-head.bin'))
    gpt_head = head[:34 * SECTOR]
    try:
        parts = read_gpt(gpt_head)
    except GPTError as e:
        fail("this clock's partition table cannot be read: %s. Nothing was written." % e)
    why = check_layout(parts)
    if why:
        fail('this is not the partition table of a %s: %s. Nothing was written.' % (BOARD_NAME, why))
    by = {p.name: p for p in parts}
    if not mtk.cid:
        fail("mtkclient did not say the eMMC's CID, which tells this clock's backup from another's. A clock\n"
             '   left in download mode by an earlier run answers without it: unplug its power adapter for ten\n'
             '   seconds, then run this again. Nothing was written.')
    uid = unit_id(mtk.cid)
    note('clock: eMMC %d MiB, %d partitions; backups under the id %s' % (
        (parts[-1].last + 34) >> 11, len(parts), uid))
    if by['seccfg'].offset + SECTOR > HEAD_BYTES or by['misc'].offset + 4096 > HEAD_BYTES:
        mtk.batch(work, [('ro', by['seccfg'].offset, SECTOR, BOARD + '-seccfg.bin'),
                         ('ro', by['misc'].offset, 4096, BOARD + '-misc-now.bin')], 'reading seccfg and misc')
        seccfg_data = read_file(os.path.join(work, BOARD + '-seccfg.bin'))
        misc_now = read_file(os.path.join(work, BOARD + '-misc-now.bin'))
    else:
        seccfg_data = head[by['seccfg'].offset:by['seccfg'].offset + SECTOR]
        misc_now = head[by['misc'].offset:by['misc'].offset + 4096]
    if a.restore:
        restore(a, mtk, parts, gpt_head, work)
        return
    unlocked = seccfg_unlocked(seccfg_data)
    if unlocked is None:
        fail('seccfg is not one this installer knows. Nothing was written.')
    if not unlocked:
        fail('the bootloader is locked (seccfg). Unlock it first, as the XDA thread says:\n   %s\n'
             '   (docs/install-sparrow.md, "Before you start"). Nothing was written.' % XDA)
    note('bootloader unlocked (seccfg)')
    if not a.avb_unlocked and not a.dry_run:
        confirm_avb()
    folder = os.path.abspath(a.backup or os.path.join(a.backups, BOARD + '-' + uid))
    key_file = a.key_file or os.path.join(folder, 'home-assistant.key')
    wifi = None
    if a.wifi:
        if a.wifi_passphrase_file:
            with open(a.wifi_passphrase_file, encoding='utf-8-sig') as f:
                wifi = wifi_conf(a.wifi, f.read().rstrip('\r\n'))
        else:
            wifi = ask_wifi(a.wifi)
        kv = dict(line.split('=', 1) for line in wifi.strip().split('\n'))
        wifi = WIFI_CONF % (kv['ssid'], kv['psk'])
        note("Wi-Fi: '%s'" % a.wifi)
    if gift:
        note('gift install: no name, Wi-Fi network or Home Assistant key is asked for or written')
    else:
        a.name = ask_name(a.name, DEFAULT_NAME)
    as_name = "as '%s'" % a.name if a.name else 'as a gift'

    # ------------------------------------------------------------------------------------ 2. image
    step('the image')
    if a.system:
        version = 'your image'
        check_let_add_release(a, None)
        system = unpack_system(os.path.abspath(a.system), a.work)
    else:
        rel = Release(REPO, a.release, a.work)
        version = rel.version
        check_let_add_release(a, version)
        system = build_store(rel, os.path.abspath(a.work), os.path.abspath(a.inputs))
    check_store_image(system, DM_SECTORS)
    note('store image: %s (%s), %d MiB' % (os.path.basename(system), version, os.path.getsize(system) >> 20))

    # ------------------------------------------------------------------------------------ 3. backup
    step('backup')
    why = backup_verified(folder, parts, mtk.cid, gpt_head, by_hand=bool(a.backup))
    fresh = bool(why)
    if not why and a.backup and not os.path.exists(os.path.join(folder, 'verified')):
        note('--backup: %s was not made by this installer; its partitions are the right sizes, but nothing\n'
             '   in it says it is this clock\'s. Its unit files go onto this clock.' % folder)
    elif not why:
        note('a verified backup of this clock is there already: %s' % folder)
        if a.full_backup and any(p.name != 'userdata' and not os.path.exists(os.path.join(folder, p.name + '.bin'))
                                 for p in parts):
            # Never written over: it may be the only copy of the clock's Android.
            note('--full-backup: that backup holds only some partitions, and it is kept as it is. For a full\n'
                 '   one, move that folder somewhere safe and run this again.')
    elif a.backup:
        fail('--backup: %s. Without a verified backup nothing is written.' % why)
    elif a.dry_run:
        note('dry run: %s; the real run reads %s into %s first' % (
            why, 'every partition but userdata' if a.full_backup else ', '.join(BACKUP_PARTS), folder))
        folder = None
    else:
        make_backup(mtk, parts, gpt_head, folder, a.full_backup)
        note('backed up and checked: %s' % folder)
    if a.backup:
        # The usual reason for --backup: TECHO5 or a hand-built image is on the clock now. The first
        # start formats userdata, so what that install kept there goes.
        note('if TECHO5 is on this clock now, its settings (alarms, screens, wake words you added) are\n'
             '   not kept: the first start formats userdata. Save wake words of your own first; add\n'
             '   them again on the setup page after. The name and the Home Assistant key are kept.')
    if folder:
        try:
            stock_system(os.path.join(folder, 'system_a.bin'))
        except (Ext4Error, OSError) as e:
            fail('the backup\'s system_a is not stock Android (%s). TECHO5 takes the clock\'s Wi-Fi driver from\n'
                 '   it. If TECHO5 or a hand-built image is on the clock already, pass --backup with the folder\n'
                 '   of a backup made before that.' % e)

    # ------------------------------------------------------------------------------------ 4. unit files
    step("the clock's own files")
    check_unit(mtk, by, folder, work, system, fresh)
    if folder:
        lenovo = unit_files(folder, a.work)
        vbmeta, dm = linear_vbmeta(folder, a.work)
        if dm * SECTOR < os.path.getsize(system):
            fail("the store image is larger than this clock's dm-0 (%d sectors)" % dm)
        # misc as it is on the clock now, not the backup's: a backup made before (--backup) is older.
        misc_new = ab_active_a(misc_now)
        if misc_new is None:
            fail("misc holds no A/B record this installer knows. Nothing was written.")
        note('Wi-Fi driver, amplifier and microphone tables taken from the backup; they go to this clock only')
        note('vbmeta_a: the linear table over %d sectors' % dm)
    else:
        note('dry run: the real run takes them from the backup')

    psk = None
    if not (gift or let_add):
        if os.path.exists(key_file):
            psk = read_file(key_file).decode('ascii', 'replace').strip()
            if not valid_api_key(psk):
                fail('the key in %s is not 32 bytes of base64' % key_file)
        else:
            psk = new_api_key()

    ud, sa, vb, mi = by['userdata'], by['system_a'], by['vbmeta_a'], by['misc']
    if a.dry_run:
        print('\nDry run: every check passed. A real run would then do this (after the confirm):')
        print('   would run: mtk wo %d %s' % (sa.offset, system))
        print('   would run: mtk wo %d <vbmeta_a with the linear table>' % vb.offset)
        print('   would run: mtk wo %d <the archive: settings and this clock\'s files, %d MiB>' % (ud.offset, ARCHIVE_BYTES >> 20))
        print('   would run: mtk wo %d <misc, slot a active>' % mi.offset)
        print('\nNothing was written to the clock.')
        return

    # ------------------------------------------------------------------------------------ 5. confirm
    lines = ["About to install TECHO5 (%s) on this %s %s." % (version, BOARD_NAME, as_name),
             'This ERASES Android: its system (system_a) and its user data (userdata: apps, accounts, settings).',
             'It writes vbmeta_a (a linear table in place of verity) and slot a\'s record in misc.',
             "Lenovo's kernel (boot_a), vendor_a, oem_a and every other partition are not written.",
             'The way back: the backup in %s, written back with --restore (RESTORE.txt there).' % folder]
    confirm(a.force, lines)
    sums = check_sums(folder)
    if sums:
        fail('%s: it is the way back, so nothing is written. Nothing was written.' % sums)
    if sums is None:
        note("the backup was made by hand: its gpt.bin is this clock's; no SHA256SUMS, so its files are\n"
             '   checked by size only')

    # ------------------------------------------------------------------------------------ 6. write
    step('write')
    if gift:
        pass
    elif let_add:
        note('Home Assistant key: none; Home Assistant sets one when it adds the clock')
    elif not os.path.exists(key_file):
        write_private(key_file, psk)
        note('Home Assistant key: new, in %s' % key_file)
    else:
        note('Home Assistant key: the one in %s' % key_file)
    # Every write and its read back in one connection; checked once it is done.
    files = {BOARD + '-w-vbmeta.bin': read_file(vbmeta),
             BOARD + '-w-archive.bin': archive(settings_files(gift, a.name or '', psk or '', wifi, let_add, pub), lenovo),
             BOARD + '-w-misc.bin': misc_new[:4096]}
    for n, data in list(files.items()):
        write_private(os.path.join(work, n), data)
    sys_name = os.path.basename(system)
    if os.path.dirname(os.path.abspath(system)) != work or not re.match(r'^[A-Za-z0-9_.-]+$', sys_name):
        sys_name = BOARD + '-w-system.img'
        shutil.copyfile(system, os.path.join(work, sys_name))
        files[sys_name] = None
    sys_path = os.path.join(work, sys_name)
    # system_a before vbmeta_a, as the review asked: the short vbmeta_a write then comes right before
    # the archive and misc, so the time with a new vbmeta_a over an unfinished system_a is none.
    plan = [(sa.offset, sys_name, 'the store image'),
            (vb.offset, BOARD + '-w-vbmeta.bin', 'vbmeta_a'),
            (ud.offset, BOARD + '-w-archive.bin', 'the archive at the start of userdata'),
            (mi.offset, BOARD + '-w-misc.bin', 'the A/B record in misc')]
    note('writing the store image (%d MiB), vbmeta_a, the archive and misc, and reading each back whole, in\n'
         '   one go (about %d minutes); misc is written only once the others read back as written'
         % (os.path.getsize(sys_path) >> 20, max(1, 2 * os.path.getsize(sys_path) // (600 << 10) // 60)))
    try:
        write_checked(mtk, work, plan, 'writing', BOARD + '-w-misc.bin')
    finally:
        for n in files:
            try:
                os.remove(os.path.join(work, n))
            except OSError:
                pass
    note('slot a is the active slot, with its tries')

    # ------------------------------------------------------------------------------------ 7. start
    step('start')
    print('\nDONE: TECHO5 is installed.')
    action(*START)
    if gift:
        print("This clock starts its own setup; its owner's Home Assistant can add it with nothing typed.")
    elif let_add:
        print(let_add_done(a.name))
    else:
        print("Add '%s' in Home Assistant (ESPHome) with the key in %s." % (a.name, key_file))
    print('The way back is in %s (RESTORE.txt).' % folder)


if __name__ == '__main__':
    run_main(main)
