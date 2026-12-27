#!/usr/bin/env python3
"""Install TECHO5 on a Lenovo Smart Display 8 (SD-8501F, "amber", Qualcomm APQ8053) from Lenovo's own
software, in one command: the stock backup over the SoC's emergency download mode (EDL) with bkerler's
edl, the verified-boot unlock and the images over fastboot.

    python3 tools/install-amber.py --system system_a.img --lk2nd lk2nd-amber.img --name Kitchen
    python3 tools/install-amber.py --system system_a.img --lk2nd lk2nd-amber.img --name Kitchen --wifi MyNetwork
    python3 tools/install-amber.py --system system_a.img --lk2nd lk2nd-amber.img --dry-run

TECHO5 takes two of Lenovo's A/B partitions and one more: lk2nd and the unit's own boot image go into
boot_a, TECHO5's slot store into system_a, and userdata (Android's, encrypted on a stock unit) becomes
TECHO5's. Slot B keeps Lenovo's Android Things. The partition table, the bootloaders, vbmeta and the
firmware partitions are never written. See tools/linux/amber/README.md and docs/install-amber.md.

The steps up to the unlock follow lenovo-display-ha-kiosk by Tristyn Russelo (MIT,
https://github.com/TRusselo/lenovo-display-ha-kiosk: its backup, unlock and slot checks, and the
downloads and checksums below); see the notice at the end of this file. The firehose loader and
Lenovo's unlock tool with its credentials are not ours and never in this repository: they are
downloaded here from where that project takes them, and checked by sha256.

  1. checks    edl reaches a unit in EDL; its partition table read (both copies, by CRC) and checked
               against the Smart Display 8's (56 partitions, the names and sizes this relies on);
               which slot it starts
  2. images    TECHO5's store image (with /format-data: tools/linux/amber/mkstore.sh -F) and lk2nd
               (tools/linux/amber/lk2nd/build.sh); releases don't carry this board yet
  3. backup    every partition but userdata, into backups/amber-<disk>/ (partitions/*.bin, the
               partition table, SHA256SUMS: lenovo-display-ha-kiosk's layout, whose backup this also
               takes with --backup); a backup is this unit's only if its partition table is the unit's
  4. unit      from the backup: the model (Lenovo's oem.prop), the speaker's tuning (Lenovo's app on the
               stock oem partition) and the GPU's firmware (the stock system image); boot_a packed with
               lk2nd, sized by the unit's vbmeta_a
  5. confirm   says exactly what is erased and how to go back, and asks once
  6. unlock    over fastboot: the unit's verified boot (AVB) unlocked with Lenovo's tool, or its legacy
               command on the original 2018 bootloader; checked. The unlock erases userdata
  7. settings  in the same fastboot session: an archive at the start of userdata (name, Home Assistant
               key, Wi-Fi, SSH key, the unit's Lenovo files), which TECHO5 reads at its first start before
               it formats userdata
  8. write     boot_a and system_a; slot a made active only on a unit that started slot b (and whose
               bootloaders are the same in both slots); then the unit restarts into TECHO5

--dry-run runs every check and prints every command that would write, and writes nothing (it still
reads the backup over EDL, unless --backup names one).

Linux and macOS. Needs Python 3, fastboot (Android platform-tools), debugfs (e2fsprogs; on macOS
`brew install e2fsprogs`), bkerler's edl at the commit the docs name
(pip install git+https://github.com/bkerler/edl@1cda1a616748d608667b2d13b73a28d3197ceb45) and, for the
unlock, pycryptodome (pip install pycryptodome). Stop ModemManager on Linux while it runs.
"""
import argparse
import importlib.util
import io
import os
import re
import shutil
import struct
import subprocess
import sys
import tarfile
import time
import uuid
import zipfile
import zlib

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from techo5lib import (LET_ADD_HELP, LET_ADD_MARKER, ask_name, ask_wifi, check_gift, check_let_add,  # noqa: E402
                       confirm, default_dir, download_checked, fail, hash_file, let_add_done, need, new_api_key,
                       note, repo_root, run_main, step, tool, valid_api_key, wifi_conf, write_private)

EDL_COMMIT = '1cda1a616748d608667b2d13b73a28d3197ceb45'
BOARD_NAME = 'Lenovo Smart Display 8 (SD-8501F)'
DEFAULT_NAME = 'Smart Display'
OEM_MODEL = 'Lenovo Smart Display 8'

# What lenovo-display-ha-kiosk downloads for the backup and the unlock (its manifest.json): Lenovo's
# files, hosted where that project takes them, never here.
FIREHOSE = ('https://s3.us-east-1.wasabisys.com/filestash-buk/lenovo-solutions/'
            'amber_bluebbery_prog_emmc_firehose_8953_ddr.zip',
            'e5abaec6fca5e0dc3a79c050fc06aa047f1b521ffb2e7ec8cb0f2140f09a06b1',
            'amber_bluebbery_prog_emmc_firehose_8953_ddr.mbn')
AVB_UNLOCK = ('https://s3.us-east-1.wasabisys.com/filestash-buk/lenovo-solutions/Lenovo-Android-Things-avb-unlock.zip',
              '8e2ae30844961614cff7e4aeb1ed0d4d08d1f617aaf27d0835b79ed91d0c8be3')
# fastboot's at-vboot-state on an SD-8501F (the 10" shares the product name msm8x53): some report none.
PERM_ATTR_HASH = '802e273eca8ccaaa69b1623f96cd7e11'

SECTOR = 512
GPT_SECTORS = 34
PARTITIONS = 56
# The partitions this relies on, with their sizes in sectors where they matter.
NEEDED = {'boot_a': 65536, 'boot_b': 65536, 'system_a': 1048576, 'system_b': 1048576, 'vbmeta_a': 128,
          'oem_a': None, 'oem_b': None, 'modem_a': None, 'bluetooth_a': None, 'userdata': None}
# The bootloader chain and the radio firmware, one per slot (lenovo-display-ha-kiosk's slots.py).
BOOT_CHAIN = ('sbl1', 'aboot', 'tz', 'rpm', 'keymaster', 'cmnlib', 'devcfg', 'oem_bootloader')
RADIO = ('dsp', 'modem', 'drm', 'bluetooth')
# Qualcomm's A/B bits in a boot_X entry's attributes.
ATTR_ACTIVE, ATTR_SUCCESSFUL, ATTR_UNBOOTABLE = 1 << 50, 1 << 54, 1 << 55
SKIP = {'userdata'}
GPT_FILE = 'gpt_main0.bin'
SETTINGS_BYTES = 4 << 20

GPU_FILES = ('a530_pm4.fw', 'a530_pfp.fw', 'a530v3_gpmu.fw2', 'a506_zap.mdt', 'a506_zap.b00', 'a506_zap.b01',
             'a506_zap.b02')
WIFI_CONF = 'ctrl_interface=/run/wpa\nupdate_config=0\nnetwork={\n\tssid=%s\n\tscan_ssid=1\n\tpsk=%s\n}\n'

FASTBOOT_HOW = ("unplug the unit's power for about 5 seconds, hold VOLUME DOWN, plug the power back in, "
                "and let go after 3 to 5 seconds (the screen stays blank; the Lenovo logo means it is starting "
                "normally: unplug and try again)")
EDL_HOW = ("unplug the unit's power for about 5 seconds, hold VOLUME UP and VOLUME DOWN together, plug the "
           "power back in, and let go after 3 to 5 seconds (the screen stays blank)")


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, os.path.join(repo_root(), path))
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    return m


def read_file(path):
    with open(path, 'rb') as f:
        return f.read()


def write_bytes(path, data):
    with open(path, 'wb') as f:
        f.write(data)


# ------------------------------------------------------------------------------------------ edl

class Edl:
    """bkerler's edl with the amber's firehose loader, one command per call."""

    def __init__(self, exe, loader, extra=()):
        self.cmd = tool(exe) + ['--memory=eMMC', '--loader=%s' % loader] + list(extra)

    def run(self, *args, what=''):
        r = subprocess.run(self.cmd + [str(a) for a in args], stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        out = r.stdout.decode('utf-8', 'replace')
        if r.returncode != 0 or re.search(r'(?i)\b(error|failed)\b', out.split('Progress')[-1][-400:]):
            tail = '\n   '.join(l for l in out.replace('\r', '\n').splitlines()[-6:] if l.strip())
            fail('edl %s failed%s:\n   %s' % (args[0], (' (%s)' % what) if what else '', tail))
        return out

    def read_sectors(self, start, count, path):
        self.run('rs', start, count, path, what='reading sectors %d to %d' % (start, start + count - 1))
        if not os.path.exists(path) or os.path.getsize(path) != count * SECTOR:
            fail('edl read sectors %d+%d short' % (start, count))
        return read_file(path)

    def read_part(self, name, path):
        self.run('r', name, path, what='reading %s' % name)

    def reset(self):
        r = subprocess.run(self.cmd + ['reset'], stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        return r.stdout.decode('utf-8', 'replace')


# ------------------------------------------------------------------------------------------ GPT

class Entry:
    def __init__(self, raw):
        self.type = uuid.UUID(bytes_le=raw[0:16])
        self.guid = uuid.UUID(bytes_le=raw[16:32])
        self.first, self.last, self.attrs = struct.unpack_from('<QQQ', raw, 32)
        self.name = raw[56:128].decode('utf-16-le').rstrip('\0')

    @property
    def sectors(self):
        return self.last - self.first + 1


def read_gpt(primary):
    """The entries of a GPT read from sector 0 on (34 sectors), checked by CRC. Entries with a type but no
    sectors and no name are left out: Lenovo's aboot leaves such entries behind when it switches slots."""
    hdr = primary[SECTOR:2 * SECTOR]
    if hdr[:8] != b'EFI PART':
        raise ValueError('no GPT header at sector 1')
    size = struct.unpack_from('<I', hdr, 12)[0]
    crc = struct.unpack_from('<I', hdr, 16)[0]
    if zlib.crc32(hdr[:16] + b'\0\0\0\0' + hdr[20:size]) & 0xffffffff != crc:
        raise ValueError('the GPT header fails its CRC')
    lba, n, esize, ecrc = struct.unpack_from('<QIII', hdr, 72)
    table = primary[lba * SECTOR:lba * SECTOR + n * esize]
    if len(table) < n * esize or zlib.crc32(table) & 0xffffffff != ecrc:
        raise ValueError('the GPT entries fail their CRC')
    disk = uuid.UUID(bytes_le=hdr[56:72])
    entries = [Entry(table[i * esize:(i + 1) * esize]) for i in range(n)]
    return disk, [e for e in entries if e.type.int and (e.last or e.name)]


def gpt_signature(primary):
    """The disk and its partitions, without the A/B attributes and CRCs that change at every boot. The
    partitions' own GUIDs are compared as a set: aboot swaps them between each _a and _b partition when it
    switches slots."""
    disk, entries = read_gpt(primary)
    return (disk, [(e.name, e.first, e.last) for e in entries], sorted(e.guid for e in entries))


def check_layout(entries):
    names = {e.name: e for e in entries}
    problems = []
    if len(entries) != PARTITIONS:
        problems.append('%d partitions, not %d' % (len(entries), PARTITIONS))
    for n, size in NEEDED.items():
        if n not in names:
            problems.append('no %s' % n)
        elif size and names[n].sectors != size:
            problems.append('%s is %d sectors, not %d' % (n, names[n].sectors, size))
    for b in BOOT_CHAIN + RADIO:
        for s in 'ab':
            if '%s_%s' % (b, s) not in names:
                problems.append('no %s_%s' % (b, s))
    if entries and entries[-1].name != 'userdata':
        problems.append('userdata is not the last partition')
    return names, problems


def slot_state(names):
    """Which slot the bootloader starts, from the boot_X entries' attributes."""
    a, b = names['boot_a'].attrs, names['boot_b'].attrs
    active = 'a' if a & ATTR_ACTIVE else 'b' if b & ATTR_ACTIVE else '?'
    return active, bool(a & ATTR_SUCCESSFUL), bool(a & ATTR_UNBOOTABLE)


# ------------------------------------------------------------------------------------------ backup

def backup_missing(parts, entries):
    return [e.name for e in entries if e.name not in SKIP and
            (not os.path.exists(os.path.join(parts, e.name + '.bin')) or
             os.path.getsize(os.path.join(parts, e.name + '.bin')) != e.sectors * SECTOR)]


def write_sums(folder, parts):
    lines = ['%s  %s' % (hash_file(os.path.join(parts, f)), f) for f in sorted(os.listdir(parts)) if f.endswith('.bin')]
    with open(os.path.join(folder, 'SHA256SUMS'), 'w') as f:
        f.write('\n'.join(lines) + '\n')


def backup_problems(folder, primary):
    """Why the backup in folder is not a whole, checked backup of the unit whose GPT is primary ('' if it is)."""
    parts = os.path.join(folder, 'partitions')
    if not os.path.exists(os.path.join(parts, GPT_FILE)):
        return 'no backup in %s' % folder
    try:
        if gpt_signature(read_file(os.path.join(parts, GPT_FILE))) != gpt_signature(primary):
            return "the backup in %s is of another unit (its partition table isn't this unit's)" % folder
    except ValueError as e:
        return 'the backup\'s partition table cannot be read: %s' % e
    _, entries = read_gpt(primary)
    left = backup_missing(parts, entries)
    if left:
        return 'the backup in %s is missing %s' % (folder, ', '.join(left))
    sums = os.path.join(folder, 'SHA256SUMS')
    if not os.path.exists(sums):
        return 'the backup in %s has no SHA256SUMS: it never finished' % folder
    with open(sums) as f:
        lines = f.read().splitlines()
    for line in lines:
        if line.strip():
            digest, name = line.split(None, 1)
            if hash_file(os.path.join(parts, name.strip())) != digest:
                return '%s in the backup does not match its checksum' % name.strip()
    return ''


def unpack_backup(path, work):
    """--backup may be a folder or lenovo-display-ha-kiosk's zip of one."""
    if os.path.isdir(path):
        return os.path.abspath(path)
    dest = os.path.join(work, 'amber-backup-' + os.path.splitext(os.path.basename(path))[0])
    if not os.path.exists(os.path.join(dest, 'SHA256SUMS')):
        note('unpacking %s' % path)
        with zipfile.ZipFile(path) as z:
            for i in z.infolist():
                p = i.filename
                if p.startswith('/') or '..' in p.split('/'):
                    fail('%s holds a path outside its folder (%s)' % (path, p))
            z.extractall(dest)
    return dest


def make_backup(edl, primary, entries, folder):
    parts = os.path.join(folder, 'partitions')
    os.makedirs(parts, exist_ok=True)
    write_bytes(os.path.join(parts, GPT_FILE), primary)
    todo = backup_missing(parts, entries)
    for i, name in enumerate(todo, 1):
        note('%d of %d: %s' % (i, len(todo), name))
        edl.read_part(name, os.path.join(parts, name + '.bin'))
    left = backup_missing(parts, entries)
    if left:
        fail('the backup is still missing %s; run this again to go on with it' % ', '.join(left))
    write_sums(folder, parts)


def restore_text(folder):
    return """The way back to Lenovo's software, from this folder (%s)

Put the unit in EDL (%s) and write every partition back, but userdata, with bkerler's edl and the
firehose loader this installer used:

  for f in partitions/*.bin; do n=$(basename $f .bin); [ $n = gpt_main0 ] && continue
    edl w $n $f --memory=eMMC --loader=<amber_bluebbery_prog_emmc_firehose_8953_ddr.mbn>; done
  edl e userdata --memory=eMMC --loader=<...>

Never write the partition table back. Then enter fastboot (%s) and lock verified boot again,
which Lenovo's Android Things needs to start: fastboot oem at-lock-vboot. Only after writing this
stock backup, never with TECHO5 or another system on the unit.

lenovo-display-ha-kiosk's `lhk restore <this folder>` does the same (its backup layout is this one).
The backup holds data unique to this unit (persist, modemst, devinfo, keymaster): keep it private.
""" % (folder, EDL_HOW, FASTBOOT_HOW)


# ------------------------------------------------------------------------------------------ unit files

def ext4_file(image, path):
    """A file from an ext4 image, or None."""
    out = image + '.extract'
    if os.path.exists(out):
        os.remove(out)
    subprocess.run(tool('debugfs') + ['-R', 'dump %s %s' % (path, out), image],
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    if not os.path.exists(out) or os.path.getsize(out) == 0:
        return None
    data = read_file(out)
    os.remove(out)
    return data


def first_file(image, paths):
    for p in paths:
        d = ext4_file(image, p)
        if d is not None:
            return d
    return None


def oem_model(image):
    prop = ext4_file(image, '/oem.prop') or b''
    m = re.search(rb'^ro\.oem\.product\.model=(.*)$', prop, re.M)
    return m.group(1).decode('utf-8', 'replace').strip() if m else ''


def unit_files(parts):
    """The unit's Lenovo files, as unit-files.sh makes them, from its backup: name -> bytes."""
    oem = [s for s in ('b', 'a') if oem_model(os.path.join(parts, 'oem_%s.bin' % s)) == OEM_MODEL]
    if not oem:
        fail("neither oem partition in the backup says it is a %s (Lenovo's oem.prop): oem_a %r, oem_b %r.\n"
             '   This installer is for the 8" only. Nothing was written.'
             % (OEM_MODEL, oem_model(os.path.join(parts, 'oem_a.bin')), oem_model(os.path.join(parts, 'oem_b.bin'))))
    apk = ext4_file(os.path.join(parts, 'oem_%s.bin' % oem[0]), '/app/com.google.android.things.sparrow.oem/app.apk')
    if apk is None:
        fail("Lenovo's app is not on oem_%s in the backup" % oem[0])
    try:
        amp = load('tools/linux/amber/amp-table.py', 'amp_table').table(apk)
    except (ValueError, zipfile.BadZipFile) as e:
        fail("the speaker's tuning cannot be read from Lenovo's app: %s" % e)
    files = {'amp-registers.bin': amp}
    for s in ('b', 'a'):
        img = os.path.join(parts, 'system_%s.bin' % s)
        found = {}
        for f in GPU_FILES:
            found['gpu/' + f] = first_file(img, ['/system/etc/firmware/' + f, '/etc/firmware/' + f])
        if any(v is None for v in found.values()):
            continue
        files.update(found)
        return files, oem[0], s
    fail("neither system partition in the backup has the GPU's firmware this needs. Nothing was written.")


# ------------------------------------------------------------------------------------------ images

def check_store(path, total_sectors):
    size = os.path.getsize(path)
    if size > total_sectors * SECTOR:
        fail('%s (%d MiB) is larger than system_a (%d MiB)' % (path, size >> 20, total_sectors >> 11))
    with open(path, 'rb') as f:
        f.seek(1080)
        if f.read(2) != b'\x53\xef':
            fail('%s is not an ext4 image' % path)
    for p, why in (('/init', 'it is not a TECHO5 store'), ('/.techo5-store', 'it is not a TECHO5 store'),
                   ('/extlinux/extlinux.conf', 'it has no mainline kernel (MAINLINE_KERNEL, MAINLINE_DTB)')):
        if ext4_file(path, p) is None:
            fail('%s has no %s: %s' % (path, p, why))
    if subprocess.run(tool('debugfs') + ['-R', 'stat /format-data', path], stdout=subprocess.PIPE,
                      stderr=subprocess.STDOUT).stdout.find(b'Inode:') < 0:
        fail('%s has no /format-data: it was not made for an install (build it with mkstore.sh -F)' % path)
    marker = ext4_file(path, '/.techo5-store') or b''
    if b'board=amber' not in marker:
        fail('%s is not a Smart Display 8 store (its .techo5-store says %r)' % (path, marker.strip()))


def check_lk2nd(path):
    data = read_file(path)
    if data[:8] != b'ANDROID!':
        fail('%s is not an Android boot image (lk2nd)' % path)
    if len(data) > 512 * 1024:
        fail('%s is larger than the 512 KiB lk2nd may take' % path)
    return data


# ------------------------------------------------------------------------------------------ settings

def settings_files(gift, name, psk, wifi, let_add=False, ssh_key=None):
    """What the store's /init puts into the unit's state directory at the first start, as name -> text:
    as the other installers stage them."""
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


def settings_image(files, lenovo):
    """The tar archive /init reads from the start of userdata, zero-padded to whole sectors."""
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode='w', format=tarfile.USTAR_FORMAT) as t:
        def add(name, data, mode):
            info = tarfile.TarInfo(name)
            info.size, info.mode, info.mtime = len(data), mode, 0
            t.addfile(info, io.BytesIO(data))
        for n, text in sorted(files.items()):
            add('settings/' + n, text.encode('utf-8'), 0o600)
        for n, data in sorted(lenovo.items()):
            add('lenovo/' + n, data, 0o644)
    data = buf.getvalue()
    if len(data) > SETTINGS_BYTES:
        fail('the settings come to %d bytes, more than the %d the first start reads' % (len(data), SETTINGS_BYTES))
    return data.ljust(-(-len(data) // SECTOR) * SECTOR + SECTOR, b'\0')


# ------------------------------------------------------------------------------------------ USB modes

# What the unit shows on USB in each mode (vendor:product).
USB_MODES = {('05c6', '9008'): 'EDL', ('18d1', 'd00d'): 'fastboot', ('18d1', '4ee0'): 'fastboot',
             ('18d1', '4ee2'): 'Android', ('18d1', '4ee7'): 'Android', ('18d1', '4ee1'): 'Android',
             ('1d6b', '0104'): 'TECHO5'}
USB_SYSFS = '/sys/bus/usb/devices'
NOT_YET = ("nothing yet. If the screen shows the Lenovo logo, the unit is starting normally: the buttons weren't "
           "held as it powered on. If it stays blank, it didn't take either. Unplug its power for about 5 seconds "
           "and try again, holding the buttons before you plug it back in.")


def usb_mode(sysfs=USB_SYSFS):
    """The mode the unit is in, from the USB devices the computer sees: EDL, fastboot, Android, TECHO5 or
    none; None where there is no sysfs to tell (not Linux)."""
    if not os.path.isdir(sysfs):
        return None
    found = 'none'
    for d in os.listdir(sysfs):
        try:
            ids = tuple(read_file(os.path.join(sysfs, d, f)).decode().strip() for f in ('idVendor', 'idProduct'))
        except (OSError, UnicodeDecodeError):
            continue
        found = USB_MODES.get(ids, found)
    return found


def wait_mode(want, how, late, minutes=5, sysfs=USB_SYSFS, clock=time.time, sleep=time.sleep):
    """Says how to put the unit in a mode (EDL or fastboot) and waits for it there: says each mode it shows
    up in, what to do when it doesn't come or comes up in another, and to let go of the buttons once it is
    there. Where the computer can't tell (no sysfs), it only says how, and the tool that talks to the unit
    waits for it."""
    note('put the unit in %s: %s' % (want, how))
    if usb_mode(sysfs) is None:
        return
    start = since = clock()
    seen, hinted = None, False
    while clock() - start < minutes * 60:
        mode = usb_mode(sysfs)
        if mode != seen:
            note('the unit is in: %s' % mode)
            seen, since, hinted = mode, clock(), False
        if mode == want:
            note('found it. Let go of the buttons if you are still holding them.')
            return
        # The other mode is often the one the unit is just leaving (restarted out of EDL): give it a moment.
        if not hinted and mode in ('EDL', 'fastboot') and clock() - since >= 10:
            note('that is still %s, not %s: unplug its power and try again, as above.' % (mode, want))
            hinted = True
        elif not hinted and mode not in ('EDL', 'fastboot') and (mode != 'none' or clock() - since >= 20):
            note(NOT_YET)
            hinted = True
        sleep(0.5)
    fail('the unit did not show up in %s within %d minutes. %s' % (want, minutes, late))


# ------------------------------------------------------------------------------------------ fastboot

def fastboot_serials(fb):
    r = subprocess.run(tool(fb) + ['devices'], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
    return [l.split()[0] for l in r.stdout.decode('utf-8', 'replace').splitlines() if l.strip()]


def wait_fastboot(fb, minutes=5):
    wait_mode('fastboot', FASTBOOT_HOW, 'Nothing was written yet: run this again with --backup and\n'
              '   the backup folder, and it goes on from there.', minutes)
    start = said = time.time()
    while time.time() - start < minutes * 60:
        s = fastboot_serials(fb)
        if len(s) == 1:
            return s[0]
        if len(s) > 1:
            fail('more than one device in fastboot (%s): leave only this unit plugged in' % ', '.join(s))
        if time.time() - said >= 30:
            note('still waiting (%d s)' % (time.time() - start))
            said = time.time()
        time.sleep(2)
    fail('no unit in fastboot within %d minutes. Nothing was written yet: run this again with --backup and\n'
         '   the backup folder, and it goes on from there.' % minutes)


def getvar(fb, serial, name):
    try:
        r = subprocess.run(tool(fb) + ['-s', serial, 'getvar', name], stdout=subprocess.PIPE,
                           stderr=subprocess.STDOUT, timeout=20)
    except subprocess.TimeoutExpired:
        return ''
    return r.stdout.decode('utf-8', 'replace')


def value(out, key):
    m = re.search(r'^(?:\(bootloader\)\s*)?%s[:=]\s*(\S*)' % re.escape(key), out, re.M)
    return m.group(1) if m else ''


def fastboot(fb, serial, *args, timeout=600):
    # Never these: they can leave the unit unable to start, or relock it with TECHO5 on it.
    bad = ' '.join(args)
    if re.search(r'\b(at-lock-vboot|flashing lock|erase|format)\b', bad) or (args[:1] == ('flash',) and args[1] not in
                                                                              ('boot_a', 'system_a', 'userdata')):
        fail('refusing to run fastboot %s' % bad)
    r = subprocess.run(tool(fb) + ['-s', serial] + list(args), stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                       timeout=timeout)
    out = r.stdout.decode('utf-8', 'replace')
    if r.returncode != 0 or 'FAILED' in out:
        fail('fastboot %s failed:\n   %s' % (bad, '\n   '.join(out.strip().splitlines()[-4:])))
    return out


def unlock(fb, serial, tooldir, force):
    """Lenovo's authenticated unlock (at_auth_unlock.py and the amber's credentials), or the legacy
    command the original 2018 bootloader knows; as lenovo-display-ha-kiosk does it (unlock.py)."""
    env = dict(os.environ)
    fbpath = shutil.which(fb) or fb
    env['PATH'] = os.pathsep.join([os.path.dirname(os.path.abspath(fbpath)), env.get('PATH', '')])
    r = subprocess.run([sys.executable, os.path.join(tooldir, 'at_auth_unlock.py'), '-s', serial,
                        os.path.join(tooldir, 'creds')], stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                       env=env, timeout=300)
    out = r.stdout.decode('utf-8', 'replace')
    if r.returncode != 0:
        if 'at-get-vboot-unlock-challenge' in out and 'unknown command' in out:
            note("this unit still has Lenovo's original 2018 bootloader, which doesn't know that unlock. Lenovo's\n"
                 '   own tool has a legacy unlock for it: fastboot oem at-unlock-vboot default_credential.')
            confirm(force, ['Run the legacy unlock? It unlocks verified boot and changes nothing else.'], 'unlock')
            subprocess.run(tool(fb) + ['-s', serial, 'oem', 'at-unlock-vboot', 'default_credential'], timeout=60)
        else:
            fail("Lenovo's unlock tool failed:\n   %s" % '\n   '.join(out.strip().splitlines()[-6:]))


def avb_locked(fb, serial):
    vb = getvar(fb, serial, 'at-vboot-state')
    if 'avb-locked' in vb:
        return value(vb, 'avb-locked') != '0'
    return value(getvar(fb, serial, 'unlocked'), 'unlocked') != 'yes'


# ------------------------------------------------------------------------------------------ main

def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument('--system', required=True, help='TECHO5\'s store image for system_a (tools/linux/amber/mkstore.sh '
                    '-u none -k none -F, with the mainline kernel)')
    ap.add_argument('--lk2nd', required=True, help='lk2nd (tools/linux/amber/lk2nd/build.sh: lk2nd-amber.img)')
    ap.add_argument('--backup', help='a backup of this unit made before, by this installer or lenovo-display-ha-kiosk '
                    '(its folder, or that project\'s zip)')
    ap.add_argument('--name', help='the name Home Assistant shows, e.g. Kitchen')
    ap.add_argument('--key-file', help='where the Home Assistant key is kept (default: in the backup folder)')
    ap.add_argument('--ssh-key', help='an SSH public key the unit accepts from the start (SSH is switched on)')
    ap.add_argument('--wifi', help='a Wi-Fi network to join (its passphrase is asked for); otherwise pick one '
                    'on the screen')
    ap.add_argument('--wifi-passphrase-file', help='a file holding the --wifi passphrase, for running from a script')
    ap.add_argument('--for-someone-else', action='store_true',
                    help='a gift install: no Wi-Fi, name or key is asked for or written; the unit starts its own '
                    'setup')
    ap.add_argument('--let-home-assistant-add', action='store_true', help=LET_ADD_HELP)
    ap.add_argument('--dry-run', action='store_true', help='run every check, print every command that would write; '
                    'write nothing')
    ap.add_argument('--force', action='store_true', help='do not ask before writing')
    ap.add_argument('--backups', default=default_dir('TECHO5_BACKUPS', 'backups'))
    ap.add_argument('--work', default=default_dir('TECHO5_WORK', 'build'))
    ap.add_argument('--edl', default='edl', help="bkerler's edl (default: edl on the PATH)")
    ap.add_argument('--edl-arg', action='append', default=[], help='an argument for every edl call (repeat for more)')
    ap.add_argument('--fastboot', default='fastboot')
    a = ap.parse_args(argv)
    check_gift(a, **{'--name': a.name, '--wifi': a.wifi, '--wifi-passphrase-file': a.wifi_passphrase_file,
                     '--key-file': a.key_file, '--ssh-key': a.ssh_key})
    check_let_add(a, **{'--key-file': a.key_file, '--for-someone-else': a.for_someone_else})
    gift, let_add = a.for_someone_else, a.let_home_assistant_add

    # ------------------------------------------------------------------------------------ 1. checks
    step('checks')
    need(a.edl, "install bkerler's edl, at the commit the docs use: "
         "pip install git+https://github.com/bkerler/edl@%s" % EDL_COMMIT)
    need(a.fastboot, 'install Android platform-tools (fastboot)')
    need('debugfs', 'install e2fsprogs (debugfs; on macOS: brew install e2fsprogs, then put its sbin on the PATH)')
    try:
        import Crypto.Signature  # noqa: F401  (Lenovo's unlock tool needs it)
    except ImportError:
        fail("Lenovo's unlock tool needs pycryptodome: pip install pycryptodome")
    for path in [x for x in (a.system, a.lk2nd, a.backup) if x]:
        if not os.path.exists(path):
            fail('nothing at %s' % path)
    pub = None
    if a.ssh_key:
        with open(os.path.expanduser(a.ssh_key)) as f:
            pub = f.read().strip()
        if not pub.startswith(('ssh-', 'ecdsa-', 'sk-')) or '\n' in pub:
            fail('%s does not look like one SSH public key' % a.ssh_key)
    os.makedirs(a.work, exist_ok=True)
    zips = os.path.join(a.work, 'amber-downloads')
    os.makedirs(zips, exist_ok=True)
    fh_zip = os.path.join(zips, os.path.basename(FIREHOSE[0]))
    download_checked(FIREHOSE[0], fh_zip, FIREHOSE[1])
    loader = os.path.join(zips, FIREHOSE[2])
    if not os.path.exists(loader):
        with zipfile.ZipFile(fh_zip) as z:
            write_bytes(loader, z.read(FIREHOSE[2]))
    edl = Edl(a.edl, loader, a.edl_arg)
    wait_mode('EDL', EDL_HOW, 'Nothing was written.')
    primary = edl.read_sectors(0, GPT_SECTORS, os.path.join(a.work, 'amber-gpt.bin'))
    try:
        disk, entries = read_gpt(primary)
    except ValueError as e:
        fail("this unit's partition table cannot be read: %s. Nothing was written." % e)
    names, problems = check_layout(entries)
    if problems:
        fail('this is not the partition table of a %s: %s.\n   Nothing was written.' % (BOARD_NAME, '; '.join(problems)))
    active, successful, unbootable = slot_state(names)
    note('eMMC: disk %s, %d partitions; it starts slot %s' % (disk, len(entries), active))
    folder = os.path.abspath(unpack_backup(a.backup, a.work) if a.backup else
                             os.path.join(a.backups, 'amber-%s' % str(disk)[:8]))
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
        note("Wi-Fi: '%s' (only its key goes to the unit)" % a.wifi)
    if not gift:
        a.name = ask_name(a.name, DEFAULT_NAME)

    # ------------------------------------------------------------------------------------ 2. images
    step('the images')
    check_store(a.system, names['system_a'].sectors)
    lk = check_lk2nd(a.lk2nd)
    note('store: %s (%d MiB); lk2nd: %s (%d KiB)' % (a.system, os.path.getsize(a.system) >> 20, a.lk2nd, len(lk) >> 10))

    # ------------------------------------------------------------------------------------ 3. backup
    step('backup')
    why = backup_problems(folder, primary)
    if not why:
        note('a checked backup of this unit is there: %s' % folder)
    elif a.backup:
        fail('--backup: %s. Without a checked backup nothing is written.' % why)
    else:
        note('reading every partition but userdata (about 2.5 GB) into %s; it takes several minutes' % folder)
        make_backup(edl, primary, entries, folder)
        why = backup_problems(folder, primary)
        if why:
            fail(why)
        note('the backup is complete and checked. Keep it private: it holds data unique to this unit')
    with open(os.path.join(folder, 'RESTORE.txt'), 'w') as f:
        f.write(restore_text(folder))
    parts = os.path.join(folder, 'partitions')

    # ------------------------------------------------------------------------------------ 4. unit
    step("the unit's own files")
    lenovo, oem_slot, sys_slot = unit_files(parts)
    note('a %s: the speaker\'s tuning from Lenovo\'s app on oem_%s (%d writes); the GPU\'s firmware from system_%s'
         % (OEM_MODEL, oem_slot, len(lenovo['amp-registers.bin']) // 2, sys_slot))
    set_a = False
    if active == 'b':
        differ = [b for b in BOOT_CHAIN if hash_file(os.path.join(parts, b + '_a.bin')) !=
                  hash_file(os.path.join(parts, b + '_b.bin'))]
        if differ:
            fail('this unit starts slot b, and slot a holds other bootloaders (%s). TECHO5 goes on slot a, whose\n'
                 '   bootloaders might not start it; this installer stops here. Nothing was written.' % ', '.join(differ))
        set_a = True
        note('it starts slot b, with the same bootloaders in both slots: slot a is made active after the write')
    elif unbootable:
        set_a = True
    pack = load('tools/linux/amber/lk2nd/pack.py', 'pack')
    try:
        boot_img, total, _ = pack.pack(lk, read_file(os.path.join(parts, 'boot_a.bin')),
                                       read_file(os.path.join(parts, 'vbmeta_a.bin')))
    except ValueError as e:
        fail('boot_a cannot be packed: %s' % e)
    boot_path = os.path.join(a.work, 'amber-boot_a.img')
    write_bytes(boot_path, boot_img)
    note('boot_a: lk2nd and the unit\'s boot image, declaring %d bytes as vbmeta_a asks' % total)

    psk = None
    if not (gift or let_add):
        if os.path.exists(key_file):
            psk = read_file(key_file).decode('ascii', 'replace').strip()
            if not valid_api_key(psk):
                fail('the key in %s is not 32 bytes of base64' % key_file)
        else:
            psk = new_api_key()
    settings_data = settings_image(settings_files(gift, a.name or '', psk or '', wifi, let_add, pub), lenovo)
    settings = os.path.join(a.work, 'amber-settings.bin')

    if a.dry_run:
        print('\nDry run: every check passed. A real run would then do this (after the confirm):')
        print('   would ask for fastboot, then unlock verified boot if it is locked')
        print('   would run: fastboot flash userdata <the settings, %d KiB> (the start of userdata)' % (len(settings_data) >> 10))
        print('   would run: fastboot flash boot_a %s' % boot_path)
        print('   would run: fastboot flash system_a %s' % a.system)
        if set_a:
            print('   would run: fastboot set_active a')
        print('   would run: fastboot reboot')
        print('\nNothing was written to the unit.')
        return

    # ------------------------------------------------------------------------------------ 5. confirm
    lines = ['About to install TECHO5 on this %s%s.' % (BOARD_NAME, " as '%s'" % a.name if a.name else ' as a gift'),
             'This ERASES userdata: everything Android kept on the unit. On the eMMC it changes:',
             '  - userdata: TECHO5\'s settings now, formatted for TECHO5 at its first start',
             '  - boot_a: lk2nd, with the unit\'s own boot image behind it',
             '  - system_a: TECHO5',
             '  - verified boot is unlocked (if it is not already)' + ('; slot a is made active' if set_a else ''),
             'Slot b (Lenovo\'s Android Things), the partition table and every other partition are not written.',
             'The way back: the backup in %s (RESTORE.txt there, and docs/install-amber.md).' % folder]
    confirm(a.force, lines)

    if not (gift or let_add) and not os.path.exists(key_file):
        write_private(key_file, psk)
        note('Home Assistant key: new, in %s' % key_file)
    edl.reset()

    # ------------------------------------------------------------------------------------ 6. unlock
    step('unlock')
    serial = wait_fastboot(a.fastboot)
    product = value(getvar(a.fastboot, serial, 'product'), 'product')
    if product != 'msm8x53':
        fail('the unit in fastboot says product %r, not msm8x53' % product)
    vb = getvar(a.fastboot, serial, 'at-vboot-state')
    h = value(vb, 'at-perm-attr-hash')
    if h and h != PERM_ATTR_HASH:
        fail('this unit\'s verified-boot attributes are not a %s\'s (%s)' % (BOARD_NAME, h))
    if avb_locked(a.fastboot, serial):
        zpath = os.path.join(zips, os.path.basename(AVB_UNLOCK[0]))
        download_checked(AVB_UNLOCK[0], zpath, AVB_UNLOCK[1])
        tooldir = os.path.join(zips, 'avb-unlock')
        if not os.path.exists(os.path.join(tooldir, 'at_auth_unlock.py')):
            with zipfile.ZipFile(zpath) as z:
                z.extractall(tooldir)
        unlock(a.fastboot, serial, tooldir, a.force)
        if avb_locked(a.fastboot, serial):
            fail('the unlock ran, but verified boot is still locked. boot_a and system_a were not written.')
        note('verified boot unlocked')
    else:
        note('verified boot is unlocked already')

    # ------------------------------------------------------------------------------------ 7. settings
    # After the unlock, which erases userdata (seen 2026-12-27: settings written before it were gone at
    # the first start), and in the same fastboot session: the archive goes at the start of userdata.
    step('settings')
    write_private(settings, settings_data)
    try:
        fastboot(a.fastboot, serial, 'flash', 'userdata', settings)
    finally:
        os.remove(settings)
    note('the settings and the unit\'s Lenovo files are at the start of userdata')

    # ------------------------------------------------------------------------------------ 8. write
    step('write')
    fastboot(a.fastboot, serial, 'flash', 'boot_a', boot_path)
    note('boot_a written')
    note('writing system_a (%d MiB)' % (os.path.getsize(a.system) >> 20))
    fastboot(a.fastboot, serial, 'flash', 'system_a', a.system)
    note('system_a written')
    if set_a:
        fastboot(a.fastboot, serial, 'set_active', 'a')
        note('slot a is active')
    fastboot(a.fastboot, serial, 'reboot', timeout=60)
    note('the unit restarts into TECHO5: the logo within a second, the clock in about half a minute. The first\n'
         '   start formats userdata')
    if gift:
        print('\nTECHO5 is installed. This unit starts its own setup.')
    else:
        print("\nTECHO5 starts as '%s'." % a.name)
        if not wifi:
            print("Pick the Wi-Fi network on the unit's screen.")
        if let_add:
            print(let_add_done(a.name))
        else:
            print('Home Assistant finds it as an ESPHome device (Settings, Devices & services, Discovered). When it\n'
                  'asks for the encryption key, paste:\n\n    %s\n\n(kept in %s)' % (psk, key_file))
    print("\nThe way back to Lenovo's software is in %s (RESTORE.txt) and in docs/install-amber.md." % folder)


if __name__ == '__main__':
    run_main(main)

# The backup, unlock and slot checks above follow lenovo-display-ha-kiosk, under this notice:
#
# MIT License
#
# Copyright (c) 2026 Tristyn Russelo
#
# Permission is hereby granted, free of charge, to any person obtaining a copy of this software and
# associated documentation files (the "Software"), to deal in the Software without restriction,
# including without limitation the rights to use, copy, modify, merge, publish, distribute,
# sublicense, and/or sell copies of the Software, and to permit persons to whom the Software is
# furnished to do so, subject to the following conditions:
#
# The above copyright notice and this permission notice shall be included in all copies or
# substantial portions of the Software.
#
# THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT
# NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND
# NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES
# OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN
# CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
