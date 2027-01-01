#!/usr/bin/env python3
"""Install TECHO5 on a Lenovo Smart Display 7 (CD-17302F, ivy, MediaTek MT8167) in one command, over the
SoC's boot ROM (BROM) with bkerler's mtkclient.

    python3 tools/install-ivy.py --dry-run
    python3 tools/install-ivy.py --system system_a.img
    python3 tools/install-ivy.py --system system_a.img --name Kitchen --wifi MyNetwork
    python3 tools/install-ivy.py --build-only          (Linux or WSL: the store image alone)
    python3 tools/install-ivy.py --restore             (the backup back: the way back to Android)
    python3 tools/install-ivy.py --start               (a display that stopped in fastboot)

This is the Smart Clock's installer (install-sparrow.py) with what differs on the display, and it goes
through the same steps: checks, image, backup, the unit's own files, confirm (ERASE), write with every part
read back, start. docs/install-ivy.md is the guide. What differs:

  - The partition table has to be the display's own, every partition at Lenovo's place and size. The
    clock's has the same names at other sizes, and a display carrying it does not start.
  - TECHO5 goes into slot a and keeps the kernel there (boot_a), but a display with Lenovo's retail firmware
    may run from slot b, and slot a can then be an old or half-written update. So slot a is checked from the
    backup before anything is written: its kernel, system, vendor and OEM partitions against the checksums
    in its own vbmeta_a, its loader and TrustZone by their headers, and its Wi-Fi and Bluetooth drivers
    against its own kernel. Slot b is never written.
  - The amplifier and microphone tables come from the firmware in slot a: Lenovo's factory test app
    (factory firmware), or else its OEM app (retail firmware). Anything else stops the install.
  - The backup is of every partition but userdata, unless --small-backup says otherwise.
  - --restore makes the slot that was active before the active one again.

It writes system_a, vbmeta_a, the first 4 MiB of userdata and the A/B record in misc, and nothing else:
never the preloader, the partition table, the loader (lk), TrustZone (tee) or a kernel.

Releases up to v1.6.90 don't know this display: with one of those, put the path of a daemon built from this tree
in ECHOD to build the image (docs/install-ivy.md).
"""
import glob
import hashlib
import importlib.util
import json
import os
import re
import shutil
import struct
import subprocess
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))
IVY = os.path.join(HERE, 'linux', 'ivy')


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    return m


# A copy of the clock's installer of our own: what is set on it below reaches nothing else.
base = load('install_sparrow_for_ivy', os.path.join(HERE, 'install-sparrow.py'))
import techo5lib  # noqa: E402  (install-sparrow.py puts tools/ on the path)
from sparrow_ext4 import Ext4, Ext4Error  # noqa: E402

SECTOR = base.SECTOR
DEVICE = b'ro.product.device=mt8167s_xl'
VDEX = '/system/app/FactoryKit-debug/oat/arm/FactoryKit-debug.vdex'
DAEMON = '/slots/a/usr/local/bin/techo5'
MODEL = b'Lenovo Smart Display 7 (ivy)'  # what a daemon that knows the display has in it (layout/ivy.go)
MIC_WIDTH = b"which is neither firmware's"  # and one that takes both firmwares' microphones (mic/ivy.go)
BT_DIR = '/slots/a/lib/modules/4.4.95+/%s/extra/'
BT_SETS = ('factory', 'retail')  # one for each of Lenovo's kernels (tools/linux/ivy/build-bt-modules.sh)
BT_MODULES = ('bluetooth.ko', 'hci_vhci.ko', 'rfcomm.ko')

# Lenovo's partition table for the display (partition-table.img in its firmware): name, offset and size in
# bytes. userdata takes what is left of the eMMC.
LAYOUT = (
    ('proinfo', 0x5000, 0x300000), ('nvram', 0x305000, 0x500000), ('misc', 0x805000, 0x100000),
    ('kb', 0x905000, 0x200000), ('dkb', 0xb05000, 0x200000), ('seccfg', 0xd05000, 0x40000),
    ('para', 0xd45000, 0x80000), ('frp', 0xdc5000, 0x100000), ('metadata', 0xec5000, 0x2000000),
    ('logo', 0x2ec5000, 0x800000), ('lk_a', 0x36c5000, 0x800000), ('lk_b', 0x3ec5000, 0x800000),
    ('tee_a', 0x46c5000, 0x500000), ('tee_b', 0x4bc5000, 0x500000), ('boot_a', 0x50c5000, 0x2000000),
    ('boot_b', 0x70c5000, 0x2000000), ('system_a', 0x90c5000, 0x20000000), ('system_b', 0x290c5000, 0x20000000),
    ('vbmeta_a', 0x490c5000, 0x10000), ('vbmeta_b', 0x490d5000, 0x10000), ('vendor_a', 0x490e5000, 0x10000000),
    ('vendor_b', 0x590e5000, 0x10000000), ('oem_bootloader_a', 0x690e5000, 0x400000),
    ('oem_bootloader_b', 0x694e5000, 0x400000), ('factory', 0x698e5000, 0x2000000),
    ('factory_bootloader', 0x6b8e5000, 0x1000000), ('oem_a', 0x6c8e5000, 0x40000000),
    ('oem_b', 0xac8e5000, 0x40000000), ('userdata', 0xec8e5000, None))
# lk_a's size in the Smart Clock's table, which has all the same names.
CLOCK_LK = 0x60000
CLOCK_TABLE = ("it is the Smart Clock's. This is either a clock (tools/install-sparrow.py) or a display that was\n"
               "   given the clock's firmware, which has to be put right first")


def check_layout(parts):
    """'' when this is Lenovo's table for the display, else why not."""
    by = {p.name: p for p in parts}
    if 'lk_a' in by and by['lk_a'].size == CLOCK_LK:
        return CLOCK_TABLE
    if [p.name for p in parts] != [n for n, _, _ in LAYOUT]:
        return 'its partitions are not the ones Lenovo made'
    for name, offset, size in LAYOUT:
        p = by[name]
        if p.offset != offset or size not in (None, p.size):
            return '%s is at %#x with %#x bytes, not where Lenovo put it' % (name, p.offset, p.size)
    if by['userdata'].size < base.ARCHIVE_BYTES:
        return 'userdata is too small'
    return ''


# ------------------------------------------------------------------------------------------ one connection

# The clock's runner ends its connection after each batch, and the next batch takes the clock up again where
# it was left. On Windows that needs a driver nobody has, so on the display it would be another catch for each
# batch. This keeps the first connection open instead: after the commands it was started with, the runner
# waits for the next batch on stdin (one line of JSON) and reads a sector every KEEP seconds, which keeps
# the display's download agent busy and shows when it has gone. It says READY after each batch, GO when the
# display has answered right before one, and WRITING before each write, so that the installer knows whether a
# lost connection can have changed anything.
SESSION = r"""
import copy, queue, threading
def say(what):
    print('\nTECHO5 ' + what, flush=True)
def alive(mtk):
    data = b''
    try:
        data = mtk.daloader.readflash(addr=0, length=512, filename='', parttype='user', display=False)
    except (Exception, SystemExit) as e:
        print(repr(e))
    if not data or len(data) != 512:
        stop(6, 'the display does not answer any more')
one, ran = DaHandler.handle_da_cmds, []
def session(self, mtk, cmd, args):
    one(self, mtk, cmd, args)
    ran.append(1)
    if len(ran) != cmds.count(';') + 1:
        return
    lines = queue.Queue()
    def listen():
        for line in sys.stdin:
            lines.put(line)
        lines.put('')
    threading.Thread(target=listen, daemon=True).start()
    say('READY')
    while True:
        try:
            line = lines.get(timeout=conf['keep'])
        except queue.Empty:
            alive(mtk)
            continue
        if not line.strip():
            return
        job = json.loads(line)
        conf['gates'] = job['gates']
        os.chdir(job['folder'])
        alive(mtk)
        say('GO')
        for op in job['cmds'].split(';'):
            a = copy.copy(args)
            a.cmd, a.offset, a.length, a.filename = op.split(' ')
            one(self, mtk, a.cmd, a)
        say('READY')
DaHandler.handle_da_cmds = session
checked_wo = DaHandler.da_wo
def marked_wo(self, start, length, filename, parttype):
    say('WRITING')
    return checked_wo(self, start=start, length=length, filename=filename, parttype=parttype)
DaHandler.da_wo = marked_wo
"""
RUNNER = base.MTK_RUNNER.replace('class NoReconnect', SESSION + 'class NoReconnect')

RESUME = ('The writing did not finish, so the display may not start now. That can be put right: its kernel, boot\n'
          '   loader and backup are untouched. Unplug both cables, check them, wait 15 seconds and run the same\n'
          '   command again; it writes everything from the beginning.\n'
          '   (%s; all of mtkclient\'s output: %s)')


class Mtk(base.Mtk):
    """One mtkclient, and so one catch, for the whole run (see SESSION). Where the connection is lost before
    anything was written, the person is asked to catch the display again and the batch starts over; where it is
    lost in the middle of writing, the run stops and says how to go on."""

    KEEP = 10     # seconds between the reads that keep an idle connection alive
    ANSWER = 30   # seconds the display has to answer before a batch, before it counts as gone
    STALL = 180   # seconds without a word from mtkclient in the middle of a batch, before it counts as gone
    CATCHES = 5   # for one batch
    live = []

    def __init__(self, mtk_py, *args, **kw):
        super().__init__(os.path.abspath(mtk_py) if mtk_py else mtk_py, *args, **kw)
        self.p = self.q = None
        self.live.append(self)

    def start(self, folder, cmds, conf):
        import queue
        import threading
        conf['keep'] = self.KEEP
        self.p = subprocess.Popen([self.python, '-u', '-c', RUNNER, self.mtk_py or '', cmds, json.dumps(conf)],
                                  cwd=folder, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                  stderr=subprocess.STDOUT)
        self.q = queue.Queue()

        def pump(out, q):
            while True:
                chunk = out.read1(4096)
                q.put(chunk)
                if not chunk:
                    return
        threading.Thread(target=pump, args=(self.p.stdout, self.q), daemon=True).start()

    def close(self, kill=False):
        """End the connection, and be sure mtkclient is gone: it must not find the display on its own later."""
        p, self.p = self.p, None
        if not p:
            return
        try:
            if kill:
                p.kill()
            p.stdin.close()
        except OSError:
            pass
        try:
            p.wait(timeout=20)
        except subprocess.TimeoutExpired:
            p.kill()
            p.wait()

    def follow(self, log, ops, fresh):
        """Read what mtkclient says until the batch is done or it has ended: (whether done, its output)."""
        import queue
        text, since, shown, heard = '', None, '', time.time()
        killed = False

        def ours():
            return text if fresh else text.partition('TECHO5 GO')[2]

        def done():
            return re.search(r'(?m)^TECHO5 READY', ours())
        while not done():
            try:
                chunk = self.q.get(timeout=0.5)
            except queue.Empty:
                chunk = None
            if chunk == b'':
                break
            if chunk:
                piece = chunk.decode('utf-8', 'replace')
                text += piece
                heard = time.time()
                log.write(piece)
                log.flush()
                if self.verbose:
                    sys.stdout.write(piece)
                    sys.stdout.flush()
            if since is None and (base.CONNECTED.search(text) if fresh else 'TECHO5 GO' in text):
                since = time.time()
                if fresh:
                    base.note('found the clock. Let go of Vol+, and leave both cables in.')
                if any(op[0] == 'wo' for op in ops):
                    base.print('\n   !!! WRITING TO THE CLOCK: DO NOT UNPLUG ANYTHING until this says it is done.\n',
                               flush=True)
            limit = self.STALL if since else None if fresh else self.ANSWER
            if limit and not killed and time.time() - heard > limit:
                # What it says until it is gone is still read, WRITING above all.
                killed = True
                self.p.kill()
            if since and not self.verbose:
                shown = self.progress(ours(), ops, since, shown)
        ok = bool(done())
        if shown:
            if ok:
                sys.stdout.write('\r' + ('   [%s] 100%%  done' % ('#' * 20)).ljust(78))
            sys.stdout.write('\n')
            sys.stdout.flush()
        return ok, text

    def batch(self, folder, ops, what, gates=None):
        for op in ops:
            if not re.match(r'^[A-Za-z0-9_.-]+$', op[3]):
                raise ValueError('mtkclient file name %r' % op[3])
            old = os.path.join(folder, op[3])
            if op[0] == 'ro' and os.path.exists(old):
                os.remove(old)  # an old copy must not pass for what is read now
        cmds = ';'.join('%s %d %d %s' % op for op in ops)
        conf = {'cid': self.cid or '',
                'gates': {w: [[os.path.join(folder, n), h] for n, h in g] for w, g in (gates or {}).items()}}
        path = os.path.join(folder, 'mtkclient.log')
        for _ in range(self.CATCHES):
            fresh = not self.p
            if fresh:
                self.ask()
                self.start(folder, cmds, conf)
                base.note('waiting for the clock ...')
            else:
                try:
                    job = {'cmds': cmds, 'gates': conf['gates'], 'folder': folder}
                    self.p.stdin.write((json.dumps(job) + '\n').encode())
                    self.p.stdin.flush()
                except OSError:
                    pass  # it has ended: follow() reads what it said last
            with open(path, 'a', encoding='utf-8') as log:
                log.write('\n==== %s  %s %s\n' % (time.strftime('%Y-%m-%d %H:%M:%S'),
                                                  'mtk multi' if fresh else 'same connection:', cmds))
                try:
                    ok, out = self.follow(log, ops, fresh)
                except BaseException:
                    self.close(kill=True)
                    raise
                finally:
                    log.flush()
                    base.mask_cid(path)
            reached = not fresh or base.CONNECTED.search(out)
            self.batches += 1 if reached else 0
            m = re.search(r'EMMC CID:\s*([0-9a-fA-F]{32})', out)
            if m:
                cid = m.group(1).lower()
                if self.cid and cid != self.cid:
                    self.close(kill=True)
                    base.fail('mtkclient reached another clock than the first time (%s)' % what)
                self.cid = cid
            short = [op for op in ops if op[0] == 'ro' and self.size(folder, op[3]) != op[2]]
            if ok and not short:  # mtkclient goes on after a read that broke off
                if any(op[0] == 'wo' for op in ops):
                    self.close()  # the writes are the last thing a run does: the display can be unplugged
                return out
            self.close(kill=True)
            stopped = re.search(r'TECHO5 STOP: (.*)', out)
            why = stopped.group(1).strip() if stopped else 'a read broke off' if ok else 'mtkclient ended'
            if 'TECHO5 WRITING' in out:
                base.fail(RESUME % (why, path))
            if not reached or (stopped and 'does not answer any more' not in why):
                tail = '\n   '.join(x for x in out.replace('\r', '\n').splitlines()[-8:] if x.strip())
                base.fail('stopped in the middle of %s: %s. Nothing was written.\n   %s\n   (all of its output: %s)'
                          % (what, why, tail, path))
            base.note('the connection to the clock was lost (%s). Nothing was written.' % what)
        base.fail('the connection was lost %d times (%s). Nothing was written. Try another cable or USB port.'
                  % (self.CATCHES, what))

    @staticmethod
    def size(folder, name):
        path = os.path.join(folder, name)
        return os.path.getsize(path) if os.path.exists(path) else 0

    def ask(self):
        """Ask for a catch, with nothing on USB when mtkclient starts: one that starts while the display is
        still there from an earlier run hangs on it on Windows, and misses the catch."""
        if not base.interactive() and not self.batches:
            base.action(*base.CATCH)
            return
        base.action(*(base.UNPLUG_AGAIN if self.batches else UNPLUG),
                    '2. Press Enter here once both are unplugged.' if base.interactive() else
                    '2. Wait: this goes on in %d seconds.' % self.replug_wait)
        if base.interactive():
            input('')
            for left in range(self.replug_wait, 0, -1):
                sys.stdout.write('\r   Leave both unplugged: %2d seconds ' % left)
                sys.stdout.flush()
                time.sleep(1)
            sys.stdout.write('\r' + ' ' * 60 + '\r')
        else:
            time.sleep(self.replug_wait)
        base.action(*base.CATCH_AGAIN)


# ------------------------------------------------------------------------------------------ slot a

class SlotError(Exception):
    pass


def vbmeta_descriptors(data):
    """The hash and hashtree descriptors of a vbmeta image, by partition name, once its own checksum holds:
    ('hash', size, algorithm, salt, digest) or ('tree', size, algorithm, salt, root digest)."""
    if data[:4] != b'AVB0':
        raise SlotError('vbmeta_a is not a vbmeta image')
    auth, aux = struct.unpack_from('>QQ', data, 12)
    alg, hash_at, hash_len = struct.unpack_from('>IQQ', data, 28)
    if 256 + auth + aux > len(data) or alg not in range(1, 7) or hash_at + hash_len > auth:
        raise SlotError('vbmeta_a is cut off or not signed')
    body = data[256 + auth:256 + auth + aux]
    kind = hashlib.sha256 if alg < 4 else hashlib.sha512
    if kind(data[:256] + body).digest() != data[256 + hash_at:256 + hash_at + hash_len]:
        raise SlotError('vbmeta_a does not match its own checksum')
    at, size = struct.unpack_from('>QQ', data, 96)
    end, found = at + size, {}
    while at + 16 <= end:
        tag, n = struct.unpack_from('>QQ', body, at)
        d = body[at + 16:at + 16 + n]
        if tag == 2:
            image, algorithm, name, salt, digest = struct.unpack_from('>Q32sIII', d)
            p, what = 116, 'hash'
        elif tag == 1:
            _, image, _, _, data_block, hash_block, _, _, _, algorithm, name, salt, digest = \
                struct.unpack_from('>IQQQIIIQQ32sIII', d)
            if (data_block, hash_block) != (4096, 4096):
                raise SlotError('vbmeta_a uses a block size this does not know')
            p, what = 164, 'tree'
        if tag in (1, 2):
            algorithm = algorithm.rstrip(b'\0').decode('ascii', 'replace')
            if algorithm not in ('sha1', 'sha256'):
                raise SlotError('vbmeta_a uses %s, which this does not know' % algorithm)
            found[d[p:p + name].decode('ascii', 'replace')] = (
                what, image, algorithm, d[p + name:p + name + salt], d[p + name + salt:p + name + salt + digest])
        at += 16 + n
    return found


def verity_root(f, size, algorithm, salt):
    """The root digest of a dm-verity hash tree over the first size bytes of f, in 4 KiB blocks."""
    start = hashlib.new(algorithm, salt)
    width = 32  # a digest's slot: SHA-1's 20 bytes are padded to the next power of two

    def digest(block):
        h = start.copy()
        h.update(block)
        return h.digest()
    level = bytearray()
    left = size
    while left:
        chunk = f.read(min(left, 4 << 20))
        if not chunk or len(chunk) % 4096:
            raise SlotError('the partition ends early')
        left -= len(chunk)
        for i in range(0, len(chunk), 4096):
            level += digest(chunk[i:i + 4096]).ljust(width, b'\0')
    while len(level) > 4096:
        level += bytes(-len(level) % 4096)
        level = bytearray(b''.join(digest(level[i:i + 4096]).ljust(width, b'\0')
                                   for i in range(0, len(level), 4096)))
    return digest(bytes(level.ljust(4096, b'\0')))


# The partitions a start from slot a uses that its vbmeta_a vouches for, and how.
VOUCHED = (('boot', 'hash'), ('system', 'tree'), ('vendor', 'tree'), ('oem', 'tree'))
# MediaTek's header on the loader and on TrustZone.
MTK_MAGIC = bytes.fromhex('88168858')


def check_slot_a(folder):
    """Raise SlotError unless slot a in this backup is one whole Lenovo system, as its own vbmeta_a has it."""
    path = lambda n: os.path.join(folder, n + '_a.bin')  # noqa: E731
    for n, what in (('lk', 'the loader'), ('tee', 'TrustZone')):
        with open(path(n), 'rb') as f:
            magic, size = struct.unpack('<4sI', f.read(8))
        if magic != MTK_MAGIC or not 0 < size <= os.path.getsize(path(n)) - 512:
            raise SlotError('%s_a does not hold %s' % (n, what))
    want = vbmeta_descriptors(base.read_file(path('vbmeta')))
    for name, kind in VOUCHED:
        if name not in want or want[name][0] != kind:
            raise SlotError('vbmeta_a has no checksum for %s_a' % name)
        _, size, algorithm, salt, digest = want[name]
        if size > os.path.getsize(path(name)):
            raise SlotError('%s_a is smaller than its vbmeta_a says' % name)
        with open(path(name), 'rb') as f:
            if kind == 'tree':
                got = verity_root(f, size, algorithm, salt)
            else:
                h, left = hashlib.new(algorithm, salt), size
                while left:
                    chunk = f.read(min(left, 1 << 20))
                    h.update(chunk)
                    left -= len(chunk)
                got = h.digest()
        if got != digest:
            raise SlotError('%s_a is not the one its vbmeta_a was made for' % name)


def script(*args):
    """One of the board's own scripts; (exit code, what it said)."""
    r = subprocess.run([sys.executable, '-I', '-B'] + list(args), stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    return r.returncode, r.stdout.decode('utf-8', 'replace').strip()


def scratch(work, name):
    out = os.path.join(work, name)
    shutil.rmtree(out, ignore_errors=True)
    os.makedirs(out)
    return out


def check_drivers(folder, work, system):
    """The Wi-Fi and Bluetooth drivers in slot a's system against the kernel in boot_a, by the version of
    every symbol; then the image's sets of Bluetooth modules, to pick the one that fits. None costs only
    Bluetooth."""
    del bt_fits[:]
    out = scratch(work, 'ivy-kernel')
    try:
        stock = os.path.join(folder, 'system_a.bin')
        drivers = [os.path.join(out, 'wlan.ko')]
        base.write_bytes(drivers[0], base.stock_system(stock))
        bt = base.stock_bluetooth(stock)
        if bt:
            drivers.append(os.path.join(out, 'btmtksdio.ko'))
            base.write_bytes(drivers[1], bt)
        code, said = script(os.path.join(IVY, 'kernel-info.py'), os.path.join(folder, 'boot_a.bin'), out, *drivers)
        if code:
            raise SlotError("slot a's drivers do not belong to its kernel (%s)" % (said.splitlines() or ['?'])[-1])
        sets = {}
        with open(system, 'rb') as f:
            image = Ext4(f)
            for s in BT_SETS:
                for n in BT_MODULES:
                    try:
                        data = image.read(BT_DIR % s + n)
                    except Ext4Error:
                        continue
                    sets.setdefault(s, []).append(os.path.join(out, s + '-' + n))
                    base.write_bytes(sets[s][-1], data)
        if not sets:
            base.note('the image has no Bluetooth modules: the display will run without Bluetooth')
            return
        magic = re.search(rb'vermagic=([^\0]*)', base.read_file(drivers[0])).group(1).decode().strip()
        for s, mods in sets.items():
            code, _ = script(os.path.join(base.SPARROW, 'check-modules.py'), os.path.join(out, 'symvers.txt'), magic, *mods)
            if len(mods) == len(BT_MODULES) and code == 0:
                bt_fits.append(s)
                base.note("the image's %s Bluetooth modules fit this display's kernel" % s)
                return
        base.note("the image's Bluetooth modules were built for another kernel than this display's: it will\n"
                  '   run without Bluetooth until they are built for this one (docs/install-ivy.md)')
    finally:
        shutil.rmtree(out, ignore_errors=True)


bt_fits = []  # the set check_drivers found, for unit_files


BOOT_NOW = 'ivy-boot_a.bin'  # the kernel on the display now, in the work folder


def first_reads(a, work):
    """The kernel on the display, read along with the partition table. It is read where Lenovo put it, and
    check_layout then says whether that was the right place. Only an install that may use a backup made
    before needs it."""
    now = os.path.join(work, BOOT_NOW)
    if os.path.exists(now):
        os.remove(now)
    made = os.path.isdir(a.backups) and any(n.startswith('ivy-') for n in os.listdir(a.backups))
    if a.restore or not (a.backup or made):
        return []
    return [('ro', offset, size, BOOT_NOW) for n, offset, size in LAYOUT if n == 'boot_a']


def check_unit(mtk, by, folder, work, system, fresh):
    """Slot a, which TECHO5 starts from, whole and Lenovo's, before anything is written."""
    if not folder:
        base.note('NOT CHECKED YET: slot a and the sound tables. They are checked from the backup, which a dry run\n'
                  '   does not make; the real run makes it, checks them, and only then asks before it writes')
        return
    try:
        with open(os.path.join(folder, 'system_a.bin'), 'rb') as f:
            prop = Ext4(f).read('/system/build.prop')
        if DEVICE not in prop.split(b'\n'):
            base.fail('the system in slot a is not for a Smart Display 7. Nothing was written.')
        base.note("checking slot a against Lenovo's checksums (a minute or so)")
        check_slot_a(folder)
        check_drivers(folder, work, system)
    except (SlotError, Ext4Error, OSError, struct.error) as e:
        base.fail('slot a is not a whole Lenovo system: %s.\n'
                  '   TECHO5 starts from slot a. A display with the retail firmware can run from slot b, with an old or\n'
                  '   half-written update in slot a. Nothing was written.' % e)
    base.note("slot a: kernel, system, vendor and OEM partitions as Lenovo's checksums have them")
    if not fresh:
        # An older backup: the kernel that will start is the one on the display now.
        now = os.path.join(work, BOOT_NOW)
        if not os.path.exists(now):
            mtk.batch(work, [('ro', by['boot_a'].offset, by['boot_a'].size, BOOT_NOW)], 'reading boot_a')
        same = base.sha256_file(now) == base.sha256_file(os.path.join(folder, 'boot_a.bin'))
        os.remove(now)
        if not same:
            base.fail('the kernel on the display (boot_a) is not the one in the backup, so the drivers in the backup\n'
                      '   may not be for it. Nothing was written.')
        base.note('the kernel on the display is the one in the backup')


# ------------------------------------------------------------------------------------------ a backup made by hand

CHIP = 'hwparam.json'  # mtkclient writes it where it is run, with the CID of the storage chip in it


def made_by_hand(folder):
    return os.path.isdir(folder) and not os.path.exists(os.path.join(folder, 'verified'))


def backup_chip(folder):
    """The CID of the display a hand-made backup is from, or None. The partition table does not tell displays
    apart: its GUIDs come with Lenovo's firmware. proinfo can be blank."""
    try:
        with open(os.path.join(folder, CHIP), encoding='utf-8') as f:
            cid = json.load(f)['cid'].lower()
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        return None
    return cid if re.fullmatch('[0-9a-f]{32}', cid) and cid.strip('0') else None


def confirm_backup(a):
    """Before the display is caught: a hand-made backup that does not say which display it is from."""
    folder = os.path.abspath(a.backup) if a.backup else ''
    if not folder or not made_by_hand(folder) or backup_chip(folder):
        return
    base.step('the backup')
    for line in ("I can't confirm that this backup came from this display:", folder,
                 'Use it only if you made it from this same display. A backup of another one can leave this one',
                 'without Wi-Fi or sound, and is not a way back for it.'):
        base.print('   ' + line)
    if a.force:
        base.print('   Going on because of --force.')
        return
    if not base.interactive() or input('   Did you make it from this display? Type YES to go on: '
                                       ).strip().upper() != 'YES':
        base.fail('stopped; nothing was changed on the display')


def backup_verified(folder, parts, cid, gpt_head, by_hand=False):
    why = clock_backup_verified(folder, parts, cid, gpt_head, by_hand)
    if not why and by_hand and made_by_hand(folder):
        chip = backup_chip(folder)
        if chip and chip != cid.lower():
            return 'the backup in %s was made from another display' % folder
        base.note("backup: made by hand, and it's from this display" if chip else
                  'backup: made by hand; this cannot tell whether it is from this display')
    return why


# ------------------------------------------------------------------------------------------ the display's own files

def unit_files(folder, work):
    """name -> bytes for the archive's lenovo/, from slot a in the backup."""
    files = {}
    out = scratch(work, 'ivy-tables')
    try:
        stock = os.path.join(folder, 'system_a.bin')
        files['modules/wlan_drv_gen4_mt7668.ko'] = base.stock_system(stock)
        bt = base.stock_bluetooth(stock)
        if bt:
            files['modules/btmtksdio.ko'] = bt
            if bt_fits:
                files['modules/bt-set'] = bt_fits[0].encode() + b'\n'
        else:
            base.note('the stock system has no Bluetooth driver for its kernel: no Bluetooth')
        app = os.path.join(out, 'app')
        try:
            with open(stock, 'rb') as f:
                base.write_bytes(app, Ext4(f).read(VDEX))
            firmware, reader = 'factory', 'factory-tables.py'
        except Ext4Error:
            with open(os.path.join(folder, 'oem_a.bin'), 'rb') as f:
                base.write_bytes(app, Ext4(f).read(base.OEM_APK))
            firmware, reader = 'retail', 'oem-tables.py'
        code, said = script(os.path.join(IVY, reader), app, out)
        if code:
            base.fail("the amplifier and microphone tables are not in Lenovo's %s firmware as expected:\n   %s\n"
                      '   Nothing was written.' % (firmware, said))
        for n in ('amp_hiz.bin', 'amp_init.bin', 'mic_init.bin'):
            files[n] = base.read_file(os.path.join(out, n))
    except (Ext4Error, OSError) as e:
        base.fail('slot a has neither the factory nor the retail firmware this knows (%s).\n'
                  '   Nothing was written.' % e)
    finally:
        shutil.rmtree(out, ignore_errors=True)
    bits = mic_bits(files['mic_init.bin'])
    if not bits:
        base.fail('the microphone table sets a sample format TECHO5 does not know. Nothing was written.')
    base.note("Lenovo's %s firmware: %d-bit microphones" % (firmware, bits))
    if firmware == 'retail':
        base.note("TECHO5 has run with this firmware's kernel and tables on one display, but this installer has not been\n"
                  '   tried on one that came with it')
    return files


def mic_bits(table):
    """The sample width the microphone converter's table sets, as echod reads it (mic/ivy.go), or None."""
    page = value = 0
    found = False
    for reg, val in zip(table[::2], table[1::2]):
        if reg == 0:
            page = val
        elif page == 0 and reg == 0x1b:
            value, found = val >> 4, True
    return {4: 16, 3: 32}.get(value) if found else None


# ------------------------------------------------------------------------------------------ the way back

def restore_misc(misc):
    """misc for --restore: the slot that was the active one before is it again, with its tries full, since the
    starts before the backup may have used some up. One marked successful has no tries and needs none: libavb
    takes a slot with both for a broken one and does not start it. Slot b was never written, so it is as it was
    too."""
    rec = bytearray(misc[2048:2080])
    if rec[:4] != b'\0AB0' or base.ab_crc(rec) != bytes(rec[28:32]):
        return None
    a, b = rec[8], rec[12]
    if a == b == 0:
        return base.ab_active_a(misc)
    slot = 8 if a >= b else 12
    rec[slot + 1] = 0 if rec[slot + 2] else 7
    rec[28:32] = base.ab_crc(rec)
    out = bytearray(misc)
    out[2048:2080] = rec
    base.START_RESTORED = start_restored('b' if slot == 12 else 'a')
    return bytes(out)


def restore_text(parts):
    by = {p.name: p for p in parts}
    return '\n'.join([
        "The way back to Lenovo's Android for this display (docs/install-ivy.md, \"The way back\").",
        '',
        'The installer does it, each part read back, from this folder:',
        '',
        '    python3 tools/install-ivy.py --restore --backup <this folder>',
        '',
        'By hand: catch the display as the installer says, and in this folder:',
        '',
        '    mtk w system_a,vbmeta_a,misc system_a.bin,vbmeta_a.bin,misc.bin --noreconnect',
        '',
        'If it then stops in fastboot, `python3 tools/install-ivy.py --start` starts it (`--start b`, if it ran',
        'from slot b before). By hand: `fastboot set_active a` (or b), `fastboot reboot-bootloader` and',
        '`fastboot reboot`.',
        '',
        'Never write the preloader, lk, tee or the partition table: nothing here changed them.',
        '',
        'Offsets, for mtk wo: system_a %d, vbmeta_a %d, misc %d (bytes).'
        % (by['system_a'].offset, by['vbmeta_a'].offset, by['misc'].offset),
        ''])


# ------------------------------------------------------------------------------------------ the image

def check_daemon(data, where):
    if MODEL not in data or MIC_WIDTH not in data:
        base.fail('%s does not have all the Smart Display 7 needs. Build the program from this\n'
                  '   tree (docs/install-ivy.md, "Build TECHO5") and put its path in ECHOD' % where)


def build_store(rel, work, inputs):
    echod = os.environ.get('ECHOD', '')
    if echod:
        if not os.path.isfile(echod):
            base.fail('ECHOD names %s, and there is no such file' % echod)
        os.environ['ECHOD'] = os.path.abspath(echod)
        check_daemon(base.read_file(echod), echod)
    else:
        check_daemon(techo5lib.tar_read(rel.rootfs('arm'), 'usr/local/bin/techo5') or b'',
                     "TECHO5 %s's own program" % rel.version)
    return clock_build_store(rel, work, inputs)


def check_store_image(path, dm_sectors):
    clock_check_store_image(path, dm_sectors)
    with open(path, 'rb') as f:
        try:
            daemon = Ext4(f).read(DAEMON)
        except Ext4Error as e:
            base.fail('%s has no TECHO5 in its slot a: %s' % (path, e))
    check_daemon(daemon, 'the TECHO5 in %s' % path)


# ------------------------------------------------------------------------------------------ what it says

OURS = (('tools/install-sparrow.py', 'tools/install-ivy.py'), ('docs/install-sparrow.md', 'docs/install-ivy.md'),
        ('linux/sparrow/mkstore', 'linux/ivy/mkstore'), ('linux/sparrow/rootfs', 'linux/ivy/rootfs'),
        ('The XDA thread', 'The guide'), ('the XDA thread', 'the guide'), ('XDA thread', 'the guide'))
# What the person typed or named, where this runs, and the one line that is about the clock: shown as they are.
KEEP = {os.getcwd(), os.path.dirname(HERE), CLOCK_TABLE}
PATH = r'[^\s\'"]*[/\\][^\s\'"]*'


def words(text):
    """The clock installer's lines, about the display. Paths, and what the person typed, stay as they are."""
    if not isinstance(text, str):
        return text

    def about(part):
        for find, put in OURS:
            part = part.replace(find, put)
        bits = re.split('(%s)' % PATH, part)
        for i in range(0, len(bits), 2):
            bit = bits[i].replace('Smart Clock', 'Smart Display 7').replace('THE CLOCK', 'THE DISPLAY')
            bits[i] = re.sub(r'\bclock\b', 'display', bit)
        return ''.join(bits)
    # Whole words only: a display named K does not cut other words in two.
    keep = '|'.join(re.escape(k) for k in sorted(KEEP, key=len, reverse=True))
    parts = re.split(r'(?<!\w)(%s)(?!\w)' % keep, text)
    parts[::2] = [about(p) for p in parts[::2]]
    return ''.join(parts)


def about_the_display(f):
    def said(*args, **kw):
        return f(*[[words(x) for x in a] if isinstance(a, list) else words(a) for a in args], **kw)
    return said


class Parser(base.Parser):
    def add_argument(self, *args, **kw):
        if 'help' in kw:
            kw['help'] = words(kw['help'])
        if args[0] == '--full-backup':
            kw['help'] = 'the default here: back up every partition but userdata'
            kw['default'] = True
        return super().add_argument(*args, **kw)

    def parse_args(self, args=None, namespace=None):
        a = super().parse_args(args, namespace)
        KEEP.update(v for v in vars(a).values() if isinstance(v, str) and v)
        if a.start:
            start_display(a.start)
            raise SystemExit(0)
        if not a.build_only:
            confirm_backup(a)
        if base.interactive() and not (a.restore or a.build_only):
            ask_first(a)
        return a

    def __init__(self, *args, **kw):
        super().__init__(*args, **kw)
        super().add_argument('--small-backup', action='store_false', dest='full_backup',
                             help='back up only the partitions the install reads or writes, which is faster')
        super().add_argument('--start', nargs='?', const='a', choices=('a', 'b'), metavar='SLOT',
                             help='only start a display that stopped in fastboot: from slot a, or the one given')


MISSED = ('Nothing after 20 seconds? Then you missed it, and nothing was written: unplug both, wait 15',
          'seconds and hold Vol+ while you plug them in again. This keeps waiting for the display.')
HOLD = ('Hold Vol+ and keep holding.',
        'Plug the USB cable from this computer in, then the power adapter.',
        'Keep holding until this says "found the display", about 10 seconds.')


def ask_first(a):
    """Every question but the last one (ERASE) before the display is caught, so that it is not left waiting
    and the person can leave the rest to run. What is wrong with the options is left for main to say."""
    if a.for_someone_else or (a.force and not a.avb_unlocked):
        return
    if not a.avb_unlocked and not a.dry_run:
        base.confirm_avb()
        a.avb_unlocked = True
    a.name = base.ask_name(a.name, base.DEFAULT_NAME)
    if not (a.wifi or a.force or a.dry_run):
        a.wifi = ask_network()
    if a.wifi and not a.wifi_passphrase_file:
        KEEP.add(a.wifi)
        conf = ask_password(a.wifi)
        base.ask_wifi = lambda ssid: conf


def ssid_ok(ssid):
    return 1 <= len(ssid.encode('utf-8')) <= 32


def this_network():
    """The Wi-Fi network this computer is on, to suggest it; '' when it is on a cable or does not say."""
    for cmd, find in ((['netsh.exe', 'wlan', 'show', 'interfaces'], r'(?m)^\s*SSID\s*: (.+?)\s*$'),  # WSL has it too
                      (['iwgetid', '-r'], r'^(.+?)\s*$'),
                      (['nmcli', '-t', '-f', 'active,ssid', 'dev', 'wifi'], r'(?m)^yes:(.+?)\s*$'),
                      (['networksetup', '-getairportnetwork', 'en0'], r'^Current Wi-Fi Network: (.+?)\s*$')):
        if not shutil.which(cmd[0]):
            continue
        try:
            r = subprocess.run(cmd, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                               timeout=5)
        except (OSError, subprocess.SubprocessError):
            continue
        m = re.search(find, r.stdout.decode('ascii', 'replace')) if r.returncode == 0 else None
        # Another alphabet comes in whatever code page the tool has: better no suggestion than a wrong one.
        if m and '\ufffd' not in m.group(1) and '\\' not in m.group(1) and ssid_ok(m.group(1)):
            return m.group(1)
    return ''


def ask_network():
    """The network the display joins; None when the person will choose it on the display."""
    here = this_network()
    base.print('   The display needs a home Wi-Fi network with a password (WPA2). Type its name exactly as it is')
    base.print('   written, or type skip to choose the network on the display later.')
    if here:
        KEEP.add(here)
        base.print("   This computer is on '%s'. Press Enter to use that one." % here)
    while True:
        ssid = input('   Wi-Fi network for the display%s: ' % (' [%s]' % here if here else '')).strip() or here
        if ssid.lower() == 'skip':
            return None
        if ssid_ok(ssid):
            return ssid
        base.print('   A network name has 1 to 32 characters.')


def ask_password(ssid):
    base.print("   Now the password of '%s'. It stays hidden while you type." % ssid)
    while True:
        try:
            return clock_ask_wifi(ssid)
        except techo5lib.Fail as e:
            if '8 to 63' not in str(e):
                raise
            base.print('   A Wi-Fi password has 8 to 63 characters. Please try again.')


# ------------------------------------------------------------------------------------------ out of fastboot

PLATFORM_TOOLS = 'https://developer.android.com/tools/releases/platform-tools'
FASTBOOT_WAIT = 40  # seconds for the display to come back from reboot-bootloader


def again(args):
    """The command line that runs this installer again, for the terminal it runs in now."""
    windows = os.name == 'nt'
    me = sys.executable or 'python3'
    for name in ('python',) if windows else ('python3', 'python'):
        found = shutil.which(name)
        if found and os.path.realpath(found) == os.path.realpath(me):
            me = name
            break
    quoted = ['"%s"' % x if ' ' in x else x for x in (me, sys.argv[0] or 'tools/install-ivy.py')]
    # PowerShell runs a quoted path only after &, and Command Prompt, which sets PROMPT, takes no &.
    call = '& ' if windows and quoted[0][0] == '"' and 'PROMPT' not in os.environ else ''
    return call + ' '.join(quoted + [args])


def find_fastboot():
    exe = 'fastboot.exe' if os.name == 'nt' else 'fastboot'
    for root in dict.fromkeys((os.path.dirname(HERE), os.getcwd())):
        for deep in ('', '*'):
            for path in sorted(glob.glob(os.path.join(glob.escape(root), 'platform-tools*', deep, exe))):
                if os.path.isfile(path):
                    return path
    return shutil.which('fastboot')


def fastboot(exe, *args, seconds=20):
    """What fastboot printed, and whether it went well."""
    try:
        r = subprocess.run(techo5lib.tool(exe) + list(args), stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                           stderr=subprocess.STDOUT, timeout=seconds)
    except subprocess.TimeoutExpired:
        return 'no answer in %d seconds' % seconds, False
    except OSError as e:
        base.fail('%s does not run (%s)' % (exe, e))
    return r.stdout.decode('utf-8', 'replace').strip(), r.returncode == 0


def in_fastboot(exe):
    return [ln.split(None, 1) for ln in fastboot(exe, 'devices')[0].splitlines()
            if re.match(r'\S+\s+(fastboot|no permissions)', ln)]


def start_display(slot):
    """The three commands that start a display its boot loader gave up on. Nothing on it is written but the
    record of which slot starts, and that by the boot loader itself."""
    base.step('start a display that stopped in fastboot')
    exe = find_fastboot()
    if not exe:
        rerun = again('--start b' if slot == 'b' else '--start')
        base.fail("this needs fastboot, a small program of Google's that is not on this computer.\n"
                  '   1. Download "SDK Platform-Tools" for your system: %s\n'
                  '   2. Unzip it into this folder, so that there is a folder platform-tools in it:\n'
                  '      %s\n'
                  '   3. Run this again: %s' % (PLATFORM_TOOLS, os.path.dirname(HERE), rerun))
    found = in_fastboot(exe)
    if not found:
        base.fail('no device in fastboot was found. Leave the display on, connect its USB cable to this computer and\n'
                  '   run this again. Still nothing?\n'
                  '   - If the display shows TECHO5, Android or a moving picture, it is starting: give it a few minutes.\n'
                  '   - If it stays dark or on the logo, unplug the USB cable, then turn its power off and on once.\n'
                  '   - On Windows, look in Device Manager for a device with a warning sign. That is the display without\n'
                  '     a driver: Windows Update, "Optional updates", can have one.\n'
                  '   - In WSL, run this in Windows instead: WSL does not see USB devices.')
    if len(found) > 1:
        base.fail('%d devices are in fastboot. Unplug the others, so that only the display is left.' % len(found))
    serial, state = found[0]
    if not state.startswith('fastboot'):
        base.fail('the display is there, but this user may not talk to it. Run the same command with sudo.')
    m = re.search(r'(?m)^(?:\(bootloader\) )?product:\s*(\S+)', fastboot(exe, '-s', serial, 'getvar', 'product')[0])
    if not (m and m.group(1).lower().startswith('mt8167')):
        base.fail('the device in fastboot is not a Smart Display 7 (it says %s). Nothing was changed on it.'
                  % (m.group(1) if m else 'nothing about itself'))
    base.note('found the display in fastboot')

    def do(*args):
        said, ok = fastboot(exe, '-s', serial, *args)
        if not ok:
            base.fail('fastboot %s did not work: %s\n   Unplug the display, plug it back in, and run this again.'
                      % (' '.join(args), said.replace(serial, '<display>').splitlines()[-1] if said else 'no answer'))
    do('set_active', slot)
    do('reboot-bootloader')
    base.note('slot %s is set to start; the display restarts, which takes a moment' % slot)
    end = time.monotonic() + FASTBOOT_WAIT
    time.sleep(min(3, FASTBOOT_WAIT))  # it is still listed for a moment after the command
    while serial not in [x for x, _ in in_fastboot(exe)]:
        if time.monotonic() > end:
            base.note('it has not come back to fastboot. It may be starting already: look at the display')
            break
        time.sleep(1)
    else:
        do('reboot')
    base.print('\nThe display should start now. Unplug the USB cable and give it five minutes. If it comes back to\n'
               'fastboot, say so in the port\'s issue; the backup is the way back.')


def confirm_avb():
    base.step('before you start')
    for line in ("Two locks have to be open on the display: the boot loader's and verified boot's (AVB).",
                 'docs/install-ivy.md, "Before you start", links the steps and says how to check both. This checks',
                 'the first one itself, but cannot see the second. With that one locked, the display does not start',
                 'after the install.'):
        base.print('   ' + line)
    for _ in range(2):
        if input('   Is verified boot unlocked? Type UNLOCKED to go on: ').strip().upper() == 'UNLOCKED':
            return
        base.print('   That was not UNLOCKED.')
    base.fail('stopped; nothing was changed on the display')


def confirm(force, lines, word='ERASE'):
    """The last question, in plain words; RESTORE.txt and the docs have the partitions by name."""
    where = re.search(r'(?:in|from) (.*?),(?: written|$)', '\n'.join(lines), re.M)
    where = where.group(1) if where else 'the backup folder'
    if word == 'ERASE':
        lines = [lines[0], '', 'This ERASES what is on the display now, with its apps, accounts and settings.',
                 'It takes about 15 minutes. Do not unplug anything in that time.',
                 'The way back is the backup in %s' % where, '']
    else:
        lines = ["About to put this display's backup back, from %s" % where, '',
                 'This ERASES TECHO5 and its settings. Android then starts as on a new display.',
                 'It takes about 30 minutes. Do not unplug anything in that time.', '']
    KEEP.add(where)
    clock_confirm(force, lines, word=word)


# The clock installer's lines about how it works inside, for somebody who only wants to know what goes on.
PLAIN = ((r'\w+: \d+ MiB$', ''),  # the backup's 28 partitions, one by one
         (r'--backup: .* was not made by this installer', ''),  # backup_verified has said it
         (r'(backup: .*) \(made by hand: its gpt.bin.*', r'\1 (no SHA256SUMS, so only the sizes are checked)'),
         (r'vbmeta_a: the linear table', ''),
         (r'writing the store image.*\(about (\d+) minutes?\).*',
          r'writing TECHO5, then reading all of it back to check it: about \1 min'),
         (r'writing system_a.*\(about (\d+) minutes?\).*',
          r"writing Lenovo's system, then reading all of it back to check it: about \1 min"),
         (r'(?:the store image|system_a): written and read back', 'the system: written and checked'),
         (r'vbmeta_a: written and read back', 'the table that goes with it (vbmeta_a): written and checked'),
         (r'the archive at the start of userdata: written and read back',
          "your settings and this display's own files: written and checked"),
         (r'the start of userdata, blanked: written and read back', 'the user storage: emptied and checked'),
         (r'(?:the A/B record in misc|misc): written and read back',
          'the record of which system starts (misc): written and checked'),
         (r'slot a is the active slot.*', ''),
         (r'Wi-Fi driver, amplifier and microphone tables taken.*',
          "took the Wi-Fi driver and the sound tables from the backup; they stay on this display"))


def note(text):
    for find, put in PLAIN:
        m = re.match(find, text, re.S)
        if m:
            text = m.expand(put)
            break
    if text:
        clock_note(text)


def ask_name(*args):
    name = clock_ask_name(*args)
    KEEP.add(name)
    return name


def linear_vbmeta(folder, work):
    """The clock's, which takes a vbmeta_a that is linear already as it is. Here it also has to name the board:
    without that TECHO5 takes the display for a Smart Clock, whose kernel gives the same compatible string."""
    out, sectors = clock_linear_vbmeta(folder, work)
    if b' techo5.board=ivy' not in base.read_file(out):
        base.fail("the backup's vbmeta_a has a linear table already, without the name of this board (techo5.board=ivy).\n"
             "   TECHO5 would take it for another device. Use a backup made before that table was put\n"
                  "   on (--backup). Nothing was written.")
    return out, sectors


clock_ask_name, clock_ask_wifi, clock_confirm, clock_note = base.ask_name, base.ask_wifi, base.confirm, base.note
clock_backup_verified, clock_linear_vbmeta = base.backup_verified, base.linear_vbmeta
clock_build_store, clock_check_store_image = base.build_store, base.check_store_image
base.__doc__ = __doc__
base.BOARD, base.BOARD_DIR, base.Parser, base.Mtk = 'ivy', IVY, Parser, Mtk
base.BOARD_NAME, base.DEFAULT_NAME = 'Lenovo Smart Display 7 (CD-17302F)', 'Smart Display'
base.XDA = 'docs/install-ivy.md, "Before you start"'
base.BACKUP_PARTS = ('misc', 'seccfg', 'lk_a', 'tee_a', 'boot_a', 'vbmeta_a', 'system_a', 'vendor_a', 'oem_a')
for _f in (ask_name, check_layout, first_reads, check_unit, unit_files, restore_misc, restore_text, build_store,
           backup_verified, linear_vbmeta, check_store_image, confirm_avb, confirm, note):
    setattr(base, _f.__name__, _f)
for _n in ('note', 'step', 'fail', 'action', 'confirm', 'print'):
    setattr(base, _n, about_the_display(getattr(base, _n, print)))
base.CATCH = ('Connect the display:', '1. Unplug the power adapter and the USB cable, and wait 15 seconds.',
              '2. ' + HOLD[0], '3. ' + HOLD[1], '4. ' + HOLD[2]) + MISSED
UNPLUG = ('Connect the display. First:', '1. Unplug the power adapter and the USB cable.')
base.UNPLUG_AGAIN = ('The display did not answer. Catch it again:',
                     '1. Unplug the power adapter and the USB cable now.')
base.CATCH_AGAIN = ('Now:', '3. ' + HOLD[0], '4. ' + HOLD[1], '5. ' + HOLD[2]) + MISSED
STUCK = ('If it has not started after 5 minutes (this is rare): leave it on, connect the USB cable again and',
         'run the command below. It looks for the display and starts it, or says what else to try.')
base.START = ('Start the display:',
              '1. Unplug the USB cable.',
              '2. Unplug the power adapter, then plug it back in, without holding Vol+.',
              'An "Orange State" notice comes first: that is normal on an unlocked display. TECHO5 shows after a',
              'minute or two. Do not unplug the display before that.') + STUCK + ('   ' + again('--start'),)


def start_restored(slot):
    """What to do after --restore, for the slot that starts then."""
    return ('Start the display:',
            '1. Unplug the USB cable.',
            '2. Unplug the power adapter, then plug it back in, without holding Vol+.',
            'Android now sets up its storage. For a few minutes the display can show the "Orange State"',
            'notice and restart several times. That is normal: leave it plugged in and wait.',
            "On an unlocked display Google's app may not start.") + STUCK + (
                '   ' + again('--start b' if slot == 'b' else '--start'),)


base.START_RESTORED = start_restored('a')


def main(argv=None):
    try:
        return base.main(argv)
    finally:
        while Mtk.live:
            Mtk.live.pop().close()


if __name__ == '__main__':
    base.run_main(main)
