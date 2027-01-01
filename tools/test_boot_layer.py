#!/usr/bin/env python3
"""Offline tests for the OS side of the boot layer: bootctl, slotctl, the command line checks in
techo5-lib.sh and boot.sh's trial check. No unit, no network.

    python3 tools/test_boot_layer.py

The scripts run under busybox, as on the units, in an Alpine container (Docker). Without Docker the
test is skipped and says so (SKIPPED, and a warning on GitHub Actions); in CI (CI set) with Docker
there, a run that cannot start fails instead. Each case runs twice where it matters: on a unit without the boot layer (no A/B record
in misc, no ab.slot= on the command line), where nothing may change, and on one with it.

The A/B record is checked here with Python's own decoding (struct, zlib.crc32), not with bootctl.
"""
import hashlib
import os
import re
import shutil
import struct
import subprocess
import sys
import unittest
import uuid
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
LINUX = os.path.join(HERE, 'linux')
# Alpine 3.24.2, the release the rootfs is built from (tools/fetch-inputs.py), pinned by digest.
IMAGE = os.environ.get('TECHO5_TEST_ALPINE',
                       'alpine:3.24.2@sha256:294b683cb724975bec92580e1e685676bd4b50bda910ddb8c51d4cabeaec77e6')
C = None  # the container


def skip(reason):
    msg = 'test_boot_layer: SKIPPED: ' + reason
    print(msg, file=sys.stderr)
    if os.environ.get('GITHUB_ACTIONS'):
        print('::warning::' + msg)
    raise unittest.SkipTest(reason)


def setUpModule():
    global C
    if not shutil.which('docker'):
        skip('needs Docker')
    r = subprocess.run(['docker', 'run', '-d', '--rm', IMAGE, 'sleep', '1800'], capture_output=True, text=True)
    if r.returncode != 0:
        why = 'docker run %s failed: %s' % (IMAGE, r.stderr.strip())
        if os.environ.get('CI'):
            raise RuntimeError(why)  # Docker is there in CI: a run that cannot start is a failure
        skip(why)
    C = r.stdout.strip()
    for name in ('bootctl', 'slotctl', 'techo5-lib.sh'):
        with open(os.path.join(LINUX, name), 'rb') as f:
            put('/src/' + name, f.read().replace(b'\r\n', b'\n'))
    with open(os.path.join(LINUX, 'mt8163', 'kernel', 'sysinit', 'sysinit-lib.sh'), 'rb') as f:
        put('/src/sysinit-lib.sh', f.read().replace(b'\r\n', b'\n'))
    with open(os.path.join(LINUX, 'rootfs', 'etc', 'techo5', 'boot.sh'), 'rb') as f:
        put('/src/boot.sh', f.read().replace(b'\r\n', b'\n'))
    with open(os.path.join(LINUX, 'rootfs', 'etc', 'techo5', 'shutdown.sh'), 'rb') as f:
        put('/src/shutdown.sh', f.read().replace(b'\r\n', b'\n'))


def tearDownModule():
    if C:
        subprocess.run(['docker', 'rm', '-f', C], capture_output=True)


def sh(script, stdin=None):
    """Run a busybox sh script in the container: (exit status, stdout and stderr as text)."""
    r = subprocess.run(['docker', 'exec', '-i', C, 'sh', '-c', script], input=stdin, capture_output=True)
    return r.returncode, (r.stdout + r.stderr).decode(errors='replace')


def put(path, data):
    rc, out = sh('mkdir -p "$(dirname "%s")" && cat > "%s"' % (path, path), stdin=data)
    assert rc == 0, out


def get(path):
    r = subprocess.run(['docker', 'exec', C, 'cat', path], capture_output=True)
    assert r.returncode == 0, r.stderr
    return r.stdout


def sha(path):
    return hashlib.sha256(get(path)).hexdigest()


# ------------------------------------------------------------------------------------------ the record

MAGIC = 0x42414342


def record(a, b, last=b'a'):
    """A valid A/B record (AOSP's struct bootloader_control), a and b as (priority, tries, successful)."""
    r = bytearray(32)
    r[0:2] = b'_' + last
    struct.pack_into('<I', r, 4, MAGIC)
    r[8] = 1
    r[9] = 2
    for i, (p, t, s) in enumerate((a, b)):
        r[12 + 2 * i] = p | t << 4 | s << 7
    struct.pack_into('<I', r, 28, zlib.crc32(bytes(r[:28])))
    return bytes(r)


def misc(rec=None):
    """A 512 KB misc partition with something in every area around the record."""
    m = bytearray(512 * 1024)
    m[0:13] = b'boot-recovery'
    m[4096:4110] = b'TECHO5 01 init'
    m[0x10000:0x10008] = b'snapshot'
    if rec:
        m[2048:2080] = rec
    return bytes(m)


def decode(m):
    """The record in misc as {slot: (priority, tries, successful)}, its CRC checked."""
    r = m[2048:2080]
    assert struct.unpack_from('<I', r, 4)[0] == MAGIC, 'no record'
    assert struct.unpack_from('<I', r, 28)[0] == zlib.crc32(r[:28]), 'bad CRC'
    assert r[20:28] == bytes(8), 'reserved1 not zero'
    return {s: (r[12 + 2 * i] & 15, r[12 + 2 * i] >> 4 & 7, r[12 + 2 * i] >> 7) for i, s in enumerate('ab')}


def outside(m):
    return m[:2048] + m[2080:]


# ------------------------------------------------------------------------------------------ bootctl

class Bootctl(unittest.TestCase):
    def setUp(self):
        self.d = '/t/bootctl-' + self._testMethodName
        sh('rm -rf %s' % self.d)

    def bc(self, cmdline, args):
        put(self.d + '/cmdline', cmdline.encode() + b'\n')
        return sh('BOOTCTL_MISC={d}/misc BOOTCTL_CMDLINE={d}/cmdline BOOTCTL_CONF=/nonexistent '
                  'sh /src/bootctl {a}'.format(d=self.d, a=args))

    def test_no_record_changes_nothing(self):
        put(self.d + '/misc', misc())
        before = sha(self.d + '/misc')
        for c in ('status', 'set-active a', 'mark-good b', 'mark-bad a', 'set a priority=1'):
            rc, out = self.bc('ab.slot=a', c)
            self.assertEqual(rc, 3, c + ': ' + out)
            self.assertIn('no A/B record', out)
        rc, out = self.bc('', '-q mark-good a')
        self.assertEqual((rc, out), (3, ''))
        self.assertEqual(sha(self.d + '/misc'), before)

    def test_init_writes_the_default_record_into_an_empty_area_only(self):
        put(self.d + '/misc', misc())
        rc, out = self.bc('', 'init')
        self.assertEqual(rc, 0, out)
        m = get(self.d + '/misc')
        self.assertEqual(m[2048:2080].hex(), '5f61000042434142010200003f003e000000000000000000000000005a0fd7c0')
        self.assertEqual(decode(m), {'a': (15, 3, 0), 'b': (14, 3, 0)})
        self.assertEqual(outside(m), outside(misc()))
        o = bytearray(misc())
        o[3000] = 1
        put(self.d + '/misc', bytes(o))
        rc, out = self.bc('', 'init')
        self.assertEqual(rc, 1, out)
        self.assertEqual(get(self.d + '/misc'), bytes(o))

    def test_edits(self):
        put(self.d + '/misc', misc(record((15, 2, 1), (14, 0, 1))))
        rc, out = self.bc('ab.slot=a', 'status')
        self.assertEqual(rc, 0, out)
        self.assertIn('slot a: priority 15, tries 2, successful 1 (good)', out)
        self.assertIn('booted: a', out)
        steps = [
            ('ab.slot=a', 'set-active b', {'a': (14, 2, 1), 'b': (15, 3, 0)}),
            ('ab.slot=b ab.kernel=b', 'mark-good', {'a': (14, 2, 1), 'b': (15, 3, 1)}),
            ('ab.slot=b', 'mark-bad a', {'a': (0, 0, 0), 'b': (15, 3, 1)}),
            ('', 'set a priority=14 tries=3', {'a': (14, 3, 0), 'b': (15, 3, 1)}),
        ]
        for cmdline, args, want in steps:
            rc, out = self.bc(cmdline, args)
            self.assertEqual(rc, 0, args + ': ' + out)
            m = get(self.d + '/misc')
            self.assertEqual(decode(m), want, args)
            self.assertEqual(outside(m), outside(misc()), args)
        before = sha(self.d + '/misc')
        rc, out = self.bc('ab.slot=b', 'mark-good')
        self.assertEqual(rc, 0, out)
        self.assertEqual(sha(self.d + '/misc'), before, 'an edit that changes nothing wrote')
        rc, out = self.bc('', 'mark-good')
        self.assertEqual(rc, 1, 'mark-good with no slot booted: ' + out)
        rc, out = self.bc('', 'set a priority=16')
        self.assertEqual(rc, 2, out)

    def test_a_broken_record_is_not_written(self):
        m = bytearray(misc(record((15, 2, 1), (14, 0, 1))))
        m[2060] ^= 0xff
        put(self.d + '/misc', bytes(m))
        rc, out = self.bc('', 'set-active b')
        self.assertEqual(rc, 3, out)
        self.assertEqual(get(self.d + '/misc'), bytes(m))

    def test_current_is_ab_slot_only(self):
        for cmdline, want in (('console=ttyS0 ab.slot=b ab.kernel=a', (0, 'b\n')),
                              ('console=ttyS0 root=/dev/mmcblk0p12', (1, '')),
                              ('ab.kernel=rescue', (1, ''))):
            self.assertEqual(self.bc(cmdline, 'current'), want, cmdline)


# ------------------------------------------------------------------------------------------ bootctl on systemd-boot

ENTRY = 'title Slot %s (%s) 2026-10-30 12:00\nsort-key slot-%s\nlinux /%s/vmlinuz\noptions root=PARTUUID=x rw ab.slot=%s ab.kernel=%s\n'


class SystemdBoot(unittest.TestCase):
    """bootctl's systemd-boot backend (the Surface RT): the record kept as loader entries with boot
    counters and loader.conf's default and preferred, on a copy of an ESP."""

    def setUp(self):
        self.d = '/t/sdboot-' + self._testMethodName
        self.n = 0
        sh('rm -rf %s; mkdir -p %s/esp/loader/entries %s/efivars' % (self.d, self.d, self.d))

    def esp(self, entries, default, preferred=None):
        """entries: {file name: word in its title}."""
        for name, word in entries.items():
            s = name[len('slot-')]
            put('%s/esp/loader/entries/%s' % (self.d, name), (ENTRY % (s.upper(), word, s, s.upper(), s, s)).encode())
        put(self.d + '/esp/loader/loader.conf', ('timeout 5\nauto-entries no\ndefault %s\n' % default +
                                                 ('preferred %s\n' % preferred if preferred else '')).encode())

    def bc(self, cmdline, args, env='BOOTCTL_ESP={d}/esp'):
        self.n += 1
        put('%s/cmdline.%d' % (self.d, self.n), cmdline.encode() + b'\n')
        return sh(('BOOTCTL_CMDLINE={d}/cmdline.{n} BOOTCTL_CONF=/nonexistent BOOTCTL_EFIVARS={d}/efivars ' + env +
                   ' sh /src/bootctl {a}').format(d=self.d, n=self.n, a=args))

    def entries(self):
        rc, out = sh('ls %s/esp/loader/entries' % self.d)
        return out.split()

    def loader(self):
        """loader.conf's default and preferred, the rest checked to be kept."""
        lines = get(self.d + '/esp/loader/loader.conf').decode().splitlines()
        self.assertEqual(lines[:2], ['timeout 5', 'auto-entries no'])
        kv = dict(l.split(None, 1) for l in lines[2:])
        return kv.get('default'), kv.get('preferred')

    def title(self, name):
        return get('%s/esp/loader/entries/%s' % (self.d, name)).decode().splitlines()[0]

    def tree(self):
        return sh('cd %s/esp && find . | sort | while read f; do [ -f "$f" ] && sha256sum "$f" || echo "$f"; done'
                  % self.d)[1]

    def try_boot(self, name):
        """What systemd-boot does when it boots a counted entry: one try, by renaming it."""
        stem, c = name[:-len('.conf')].rsplit('+', 1)
        left, done = (c.split('-') + ['0'])[:2]
        new = '%s+%d-%d.conf' % (stem, max(int(left) - 1, 0), int(done) + 1)
        sh('cd %s/esp/loader/entries && mv %s %s' % (self.d, name, new))
        return new

    def test_status_reads_the_entries_as_the_record(self):
        self.esp({'slot-a.conf': 'good', 'slot-b+2-1.conf': 'trial'}, 'slot-a.conf', 'slot-b.conf')
        rc, out = self.bc('console=ttyS0 ab.slot=b ab.kernel=b', 'status')
        self.assertEqual(rc, 0, out)
        self.assertIn('slot a: priority 14, tries 0, successful 1 (good)', out)
        self.assertIn('slot b: priority 15, tries 2, successful 0 (trial)', out)
        self.assertIn('booted: b (kernel b)', out)
        # tries used up: systemd-boot skips the preferred entry, the default boots
        sh('mv {d}/esp/loader/entries/slot-b+2-1.conf {d}/esp/loader/entries/slot-b+0-3.conf'.format(d=self.d))
        rc, out = self.bc('ab.slot=a ab.kernel=a', 'status')
        self.assertIn('slot a: priority 15, tries 0, successful 1 (good)', out)
        self.assertIn('slot b: priority 0, tries 0, successful 0 (bad)', out)
        sh('rm %s/esp/loader/entries/slot-b+0-3.conf' % self.d)
        rc, out = self.bc('', 'status')
        self.assertIn('slot b: priority 0, tries 0, successful 0, no entry (bad)', out)
        self.assertIn('booted: - (kernel )', out)

    def test_the_os_side_of_a_slot_update(self):
        """SPEC.md's "What the OS does", step by step, as systemd-boot's files."""
        self.esp({'slot-a.conf': 'good', 'slot-b.conf': 'good'}, 'slot-a.conf')
        steps = [
            # installing into b (a runs): marked bad before its files change, then on trial
            ('ab.slot=a ab.kernel=a', 'mark-bad b', ['slot-a.conf', 'slot-b+0.conf'], ('slot-a.conf', None)),
            ('ab.slot=a ab.kernel=a', 'set-active b', ['slot-a.conf', 'slot-b+3.conf'], ('slot-a.conf', 'slot-b.conf')),
        ]
        for cmdline, args, ents, ldr in steps:
            rc, out = self.bc(cmdline, args)
            self.assertEqual(rc, 0, args + ': ' + out)
            self.assertEqual((self.entries(), self.loader()), (ents, ldr), args)
        self.assertEqual(self.title('slot-b+3.conf'), 'title Slot B (trial) 2026-10-30 12:00')
        self.try_boot('slot-b+3.conf')  # b boots: systemd-boot takes a try
        rc, out = self.bc('ab.slot=b ab.kernel=b', 'status')
        self.assertIn('slot b: priority 15, tries 2, successful 0 (trial)', out)
        # the OS's health check: b works
        rc, out = self.bc('ab.slot=b ab.kernel=b', 'mark-good')
        self.assertEqual(rc, 0, out)
        self.assertEqual((self.entries(), self.loader()), (['slot-a.conf', 'slot-b.conf'], ('slot-b.conf', None)))
        self.assertEqual(self.title('slot-b.conf'), 'title Slot B (good) 2026-10-30 12:00')
        before = self.tree()
        rc, out = self.bc('ab.slot=b ab.kernel=b', 'mark-good')
        self.assertEqual((rc, out), (0, 'bootctl: slot b already so\n'))
        self.assertEqual(self.tree(), before, 'an edit that changes nothing wrote')
        # the user wants the other slot: on trial again
        self.bc('ab.slot=b ab.kernel=b', 'set-active a')
        self.assertEqual((self.entries(), self.loader()), (['slot-a+3.conf', 'slot-b.conf'], ('slot-b.conf', 'slot-a.conf')))
        self.try_boot('slot-a+3.conf')
        # the running slot is known broken: the other boots next
        rc, out = self.bc('ab.slot=a ab.kernel=a', 'mark-bad a')
        self.assertEqual(rc, 0, out)
        self.assertEqual((self.entries(), self.loader()), (['slot-a+0-1.conf', 'slot-b.conf'], ('slot-b.conf', None)))
        self.assertEqual(self.title('slot-a+0-1.conf'), 'title Slot A (bad) 2026-10-30 12:00')
        # slotctl install --keep-active: on trial, not first
        rc, out = self.bc('ab.slot=b ab.kernel=b', 'set a priority=14 tries=3 successful=0')
        self.assertEqual(rc, 0, out)
        self.assertEqual((self.entries(), self.loader()), (['slot-a+3-1.conf', 'slot-b.conf'], ('slot-b.conf', None)))
        self.assertIn('slot a: priority 14, tries 3, successful 0 (trial)', out)
        rc, out = self.bc('', 'mark-good')
        self.assertEqual(rc, 1, 'mark-good with no slot booted: ' + out)
        self.assertEqual(self.bc('', 'set a priority=16')[0], 2)

    def test_a_trial_without_a_good_slot_has_no_preferred(self):
        self.esp({'slot-a+0-3.conf': 'trial', 'slot-b.conf': 'good'}, 'slot-b.conf')
        rc, out = self.bc('ab.slot=b ab.kernel=b', 'mark-bad b')
        self.assertEqual(rc, 0, out)
        self.assertEqual(self.loader(), ('slot-b.conf', None))
        rc, out = self.bc('ab.slot=b ab.kernel=b', 'set-active a')
        self.assertEqual((self.entries(), self.loader()), (['slot-a+3.conf', 'slot-b+0.conf'], ('slot-a.conf', None)))

    def test_entries_it_cannot_read_are_left_alone(self):
        self.esp({'slot-a.conf': 'good', 'slot-a+1.conf': 'trial', 'slot-b.conf': 'good'}, 'slot-a.conf')
        before = self.tree()
        for args in ('status', 'mark-bad b', 'set-active a'):
            rc, out = self.bc('ab.slot=a', args)
            self.assertEqual(rc, 1, args + ': ' + out)
            self.assertIn('slot a has 2 entries', out)
        self.assertEqual(self.tree(), before)
        rc, out = self.bc('ab.slot=a', 'set-active b', env='BOOTCTL_BACKEND=systemd-boot BOOTCTL_ESP=%s/nowhere' % self.d)
        self.assertEqual(rc, 3, out)
        self.assertIn('no slot-a or slot-b entries', out)

    def test_which_backend(self):
        """The record where misc holds one, systemd-boot's entries where only the ESP has them, as
        configured where /etc/bootctl.conf says; a unit with neither stays as it was."""
        self.esp({'slot-a.conf': 'good', 'slot-b.conf': 'good'}, 'slot-a.conf')
        put(self.d + '/misc', misc(record((15, 2, 1), (14, 0, 1))))
        esp = 'BOOTCTL_ESP=%s/esp ' % self.d
        rc, out = self.bc('ab.slot=a', 'status', env=esp + 'BOOTCTL_MISC=%s/misc' % self.d)
        self.assertIn('misc: ', out)
        rc, out = self.bc('ab.slot=a', 'status', env=esp)
        self.assertIn('esp: %s/esp (systemd-boot' % self.d, out)
        rc, out = self.bc('ab.slot=a', '-e %s/esp status' % self.d, env='')
        self.assertIn('esp: ', out)
        put(self.d + '/bootctl.conf', b'BACKEND=misc\n')
        rc, out = sh('BOOTCTL_CONF={d}/bootctl.conf BOOTCTL_ESP={d}/esp sh /src/bootctl status'.format(d=self.d))
        self.assertEqual(rc, 3, out)
        self.assertIn('no partition named', out)
        put(self.d + '/bootctl.conf', ('BACKEND=systemd-boot\nESP=%s/esp\n' % self.d).encode())
        rc, out = sh('BOOTCTL_CONF={d}/bootctl.conf BOOTCTL_CMDLINE=/nonexistent sh /src/bootctl status'.format(d=self.d))
        self.assertEqual(rc, 0, out)
        rc, out = self.bc('ab.slot=a', 'status', env='BOOTCTL_ESP=%s/nowhere' % self.d)
        self.assertEqual(rc, 3, out)
        self.assertIn('no partition named', out)

    def test_init_writes_nothing(self):
        self.esp({'slot-a.conf': 'good', 'slot-b+1.conf': 'trial'}, 'slot-a.conf', 'slot-b.conf')
        before = self.tree()
        rc, out = self.bc('', 'init')
        self.assertEqual(rc, 0, out)
        self.assertIn('already holds', out)
        self.assertEqual(self.tree(), before)

    def test_current_is_ab_slot_else_the_entry_systemd_boot_booted(self):
        self.esp({'slot-a.conf': 'good', 'slot-b.conf': 'good'}, 'slot-a.conf')
        self.assertEqual(self.bc('console=ttyS0 ab.slot=b ab.kernel=b', 'current'), (0, 'b\n'))
        self.assertEqual(self.bc('console=ttyS0', 'current'), (1, ''))
        # LoaderEntrySelected: 4 bytes of attributes, then the id in UTF-16, NUL ended
        put(self.d + '/efivars/LoaderEntrySelected-4a67b082-0a4c-41cf-b6c7-440b29bb8c4f',
            b'\x06\0\0\0' + 'slot-a.conf\0'.encode('utf-16-le'))
        self.assertEqual(self.bc('console=ttyS0', 'current'), (0, 'a\n'))


# ------------------------------------------------------------------------------------------ slotctl

class Slotctl(unittest.TestCase):
    """slotctl on a store with a (good) and b (good), b active."""

    KERNEL = bytes(range(256)) * 300

    def setUp(self):
        self.d = '/t/slotctl-' + self._testMethodName
        self.n = 0
        rc, out = sh('''set -e; d={d}; rm -rf $d; mkdir -p $d/store/slots/a/store $d/store/slots/b/store
            echo board=athena > $d/store/.techo5-store; echo b > $d/store/active
            echo good > $d/store/slots/a.state; echo good > $d/store/slots/b.state
            mkdir -p $d/bin; cp /src/slotctl /src/bootctl $d/bin/'''.format(d=self.d))
        self.assertEqual(rc, 0, out)
        self.tarball('rootfs.tar.gz')

    def tarball(self, name, kernel=KERNEL, header_args=None, init=True):
        r = self.d + '/root-' + name
        if kernel is not None:
            put(r + '/usr/share/techo5/kernel/boot-athena.img', kernel)
        if header_args:
            put(r + '/usr/share/techo5/kernel/boot-header-args', header_args.encode() + b'\n')
        rc, out = sh('''set -e; r={r}; mkdir -p $r/sbin $r/usr/local/bin $r/etc/techo5 $r/store
            {init}: > $r/usr/local/bin/techo5; : > $r/etc/techo5/boot.sh; : > $r/etc/inittab
            echo T5_BOARD=athena > $r/etc/techo5/device.conf
            echo "techo5 rootfs v1.2.19 built 2026-10-08T20:15Z, daemon echod version v1.2.19" > $r/etc/techo5-release
            cd $r && tar -czf {d}/{name} .'''.format(r=r, d=self.d, name=name, init=': > $r/sbin/init; ' if init else ''))
        self.assertEqual(rc, 0, out)
        return self.d + '/' + name

    def slotctl(self, booted, args, cmdline=None, env='', ok=True, bootctl=True):
        """slotctl <args> with the slot <booted> running, booted by the boot layer unless cmdline says."""
        self.n += 1
        if cmdline is None:
            cmdline = 'ab.slot=%s ab.kernel=%s' % (booted, booted)
        put('%s/cmdline.%d' % (self.d, self.n), b'console=ttyS0 ' + cmdline.encode() + b'\n')
        rc, out = sh('''mkdir -p /run/techo5; echo {b} > /run/techo5/slot; {nobc}
            {env} BOOTCTL_CMDLINE={d}/cmdline.{n} BOOTCTL_CONF=/nonexistent STORE={d}/store SLOTCTL_MISC={d}/misc \
            sh {d}/bin/slotctl {a}'''.format(b=booted, d=self.d, n=self.n, a=args, env=env,
                                             nobc='' if bootctl else 'rm -f %s/bin/bootctl;' % self.d))
        if ok:
            self.assertEqual(rc, 0, 'slotctl %s: %s' % (args, out))
        return rc, out

    def state(self, s):
        return get('%s/store/slots/%s.state' % (self.d, s)).decode().strip()

    def active(self):
        return get(self.d + '/store/active').decode().strip()

    def field(self):
        return decode(get(self.d + '/misc'))

    def tree(self):
        """Every file of the store with its contents' hash, and the outputs: what slotctl left."""
        rc, out = sh('cd %s/store && find . | sort | while read f; do [ -f "$f" ] && sha256sum "$f" || echo "$f"; done'
                     % self.d)
        return out

    def run_sequence(self, **kw):
        outs = []
        for booted, args in (('b', 'install %s/rootfs.tar.gz' % self.d), ('a', 'commit'), ('a', 'commit'),
                             ('a', 'switch b'), ('b', 'rollback'), ('a', 'install --keep-active %s/rootfs.tar.gz' % self.d),
                             ('a', 'status')):
            outs.append(self.slotctl(booted, args, **kw)[1])
        return outs

    def test_a_root_that_is_no_pair_writes_nothing(self):
        """A root that is none of a, b, 618, 618b names no pair: nothing is written."""
        before = self.tree()
        for args in ('install %s/rootfs.tar.gz' % self.d, 'switch a', 'rollback', 'commit', 'next'):
            rc, out = self.slotctl('x9', args, cmdline='console=ttyS0', ok=False)
            self.assertNotEqual(rc, 0, args + ': ' + out)
            self.assertIn('not a, b, 618 or 618b', out)
        self.assertEqual(self.tree(), before)

    # --- The 6.18 pair of the 2nd gen Show 5: 618, 618b, active618.

    def tarball618(self, name, key='arm-cronos618', board='cronos618', krel='6.18.56-x', version='v2.0.0'):
        r = self.d + '/root-' + name
        rc, out = sh('''set -e; r={r}; mkdir -p $r/sbin $r/usr/local/bin $r/etc/techo5
            : > $r/sbin/init; : > $r/usr/local/bin/techo5; : > $r/etc/techo5/boot.sh; : > $r/etc/inittab
            printf 'T5_BOARD={board}\\nT5_ROOTFS_KEY={key}\\n' > $r/etc/techo5/device.conf
            [ -z "{krel}" ] || echo {krel} > $r/etc/techo5/kernel-release
            echo "techo5 rootfs {v} built 2026-12-13T09:12Z, daemon echod version {v}" > $r/etc/techo5-release
            cd $r && tar -czf {d}/{name} .'''.format(r=r, d=self.d, name=name, board=board, key=key, krel=krel, v=version))
        self.assertEqual(rc, 0, out)
        return self.d + '/' + name

    def pair(self, booted='618', active=None, s618='good', s618b=None, board='cronos618'):
        """A store that also has the 6.18 pair; a, b and active (b) are the 4.9 way back. Both slots are roots
        for <board> (their etc/techo5/device.conf, which slotctl reads from the running one)."""
        cmd = 'set -e; s={d}/store; mkdir -p $s/slots/618/etc/techo5 $s/slots/618b/etc/techo5; ' \
              'echo "techo5 rootfs v1.9.0 built 2026-12-01T09:12Z" > $s/slots/618/etc/techo5-release; ' \
              'echo "techo5 rootfs v1.9.1 built 2026-12-02T09:12Z" > $s/slots/618b/etc/techo5-release; '
        if board:
            for sl in ('618', '618b'):
                cmd += "printf 'T5_BOARD=%s\\nT5_ROOTFS_KEY=arm-%s\\n' > $s/slots/%s/etc/techo5/device.conf; " % (board, board, sl)
        if s618:
            cmd += 'echo "%s" > $s/slots/618.state; ' % s618
        if s618b:
            cmd += 'echo "%s" > $s/slots/618b.state; ' % s618b
        if active:
            cmd += 'echo %s > $s/active618; ' % active
        rc, out = sh(cmd.format(d=self.d))
        self.assertEqual(rc, 0, out)

    def ab_untouched(self):
        self.assertEqual((self.state('a'), self.state('b'), self.active()), ('good', 'good', 'b'))

    def pc(self, booted, args, **kw):
        """slotctl on the pair: the 6.18 init booted <booted>; no boot layer."""
        rc, out = sh('rm -f /run/techo5/slot-next-done')
        return self.slotctl(booted, args, cmdline='console=ttyS0', **kw)

    def a618(self):
        return get(self.d + '/store/active618').decode().strip()

    def test_use618_from_4_9_names_a_good_618_slot_and_writes_only_active618(self):
        """restore --to-6.18 (4.9 side): slotctl use618 sets active618, never a, b or active."""
        self.pair(s618='good', s618b='trial 2', active='618')
        before = (self.state('a'), self.state('b'), self.active())
        rc, out = self.slotctl('a', 'use618 618', cmdline='console=ttyS0')
        self.assertEqual(self.a618(), '618')
        for bad in ('618b', 'a', 'x'):
            rc, out = self.slotctl('a', 'use618 %s' % bad, cmdline='console=ttyS0', ok=False)
            self.assertNotEqual(rc, 0, bad)
        self.assertIn('not good', self.slotctl('a', 'use618 618b', cmdline='console=ttyS0', ok=False)[1])
        self.assertEqual(self.a618(), '618')
        self.assertEqual((self.state('a'), self.state('b'), self.active()), before)
        # from the 6.18 pair itself it is refused
        rc, out = self.pc('618', 'use618 618', ok=False)
        self.assertNotEqual(rc, 0)
        self.assertIn('not from the 6.18 pair', out)

    def test_use618_fails_and_leaves_the_old_selector_when_the_write_cannot_land(self):
        """a directory where active618.tmp goes: put fails, use618 must exit non-zero, old slot kept."""
        self.pair(s618='good', s618b='good', active='618')
        self.slotctl('a', 'use618 618', cmdline='console=ttyS0')
        sh('mkdir -p %s/store/active618.tmp' % self.d)
        rc, out = self.slotctl('a', 'use618 618b', cmdline='console=ttyS0', ok=False)
        self.assertNotEqual(rc, 0, out)
        self.assertIn('could not make slot 618b', out)
        self.assertEqual(self.a618(), '618')

    def test_the_pair_install_goes_to_the_other_slot_and_never_touches_a_b(self):
        self.pair()
        tgz = self.tarball618('r618.tar.gz')
        ab = sh('cd %s/store && find slots/a slots/b active slots/a.state slots/b.state -type f | sort | xargs sha256sum' % self.d)[1]
        rc, out = self.pc('618', 'install %s' % tgz)
        self.assertIn('slot 618b', out)
        self.assertEqual(self.state('618b'), 'trial 3')
        self.assertEqual(self.state('618'), 'good')
        self.assertEqual(self.a618(), '618b')
        self.assertEqual(sh('cd %s/store && find slots/a slots/b active slots/a.state slots/b.state -type f | sort | xargs sha256sum' % self.d)[1], ab)
        self.ab_untouched()
        # the next one goes back into 618 once 618b is running and good
        self.pc('618b', 'commit')
        self.assertEqual(self.state('618b'), 'good')
        rc, out = self.pc('618b', 'install %s' % self.tarball618('r618b.tar.gz', version='v2.0.1'))
        self.assertEqual((self.state('618'), self.a618()), ('trial 3', '618'))
        self.assertIn('v2.0.1', get(self.d + '/store/slots/618/etc/techo5-release').decode())
        self.ab_untouched()

    def test_the_pair_install_keep_active_and_switch(self):
        self.pair(active='618')
        self.pc('618', 'install --keep-active %s' % self.tarball618('r.tar.gz'))
        self.assertEqual((self.state('618b'), self.a618()), ('trial 3', '618'))
        self.pc('618', 'switch 618b')
        self.assertEqual(self.a618(), '618b')
        rc, out = self.pc('618', 'switch a', ok=False)
        self.assertNotEqual(rc, 0)
        self.assertEqual(self.a618(), '618b')
        self.ab_untouched()

    def test_the_pair_install_refuses_what_is_unexpected(self):
        """Not an arm-cronos618 root, no kernel release, the board of another device, the running slot
        on trial or bad, a pending switch: nothing written."""
        self.pair(s618b='good')
        before = self.tree()
        for name, kw in (('k.tgz', dict(key='arm')), ('b.tgz', dict(board='athena')), ('n.tgz', dict(krel=''))):
            tgz = self.tarball618(name, **kw)
            rc, out = self.pc('618', 'install %s' % tgz, ok=False)
            self.assertNotEqual(rc, 0, out)
            self.assertEqual(self.state('618b'), 'good')
        good = self.tarball618('g.tgz')
        before = self.tree()
        self.pair(s618='trial 2')
        rc, out = self.pc('618', 'install %s' % good, ok=False)
        self.assertIn('not good', out)
        self.pair(s618='bad')
        rc, out = self.pc('618', 'install %s' % good, ok=False)
        self.assertNotEqual(rc, 0)
        self.pair(s618='good', active='618b')
        rc, out = self.pc('618', 'install %s' % good, ok=False)
        self.assertIn('running root', out)
        self.assertEqual(self.state('618b'), 'good')
        self.ab_untouched()

    def test_the_pair_install_takes_the_running_boards_root_only(self):
        """The Spot on 6.18 (rook618) takes an arm-rook618 root into its pair, as the Show 5 takes an arm-cronos618
        one; neither takes the other's, and a running root that names no 6.18 board takes none."""
        self.pair(board='rook618')
        rook = self.tarball618('rook.tgz', key='arm-rook618', board='rook618')
        cronos = self.tarball618('cronos.tgz')
        before = self.tree()
        for tgz, why in ((cronos, 'not an arm-rook618 root'),
                         (self.tarball618('rk.tgz', key='arm-rook618', board='cronos618'), 'not for board rook618'),
                         (self.tarball618('rn.tgz', key='arm-rook618', board='rook618', krel=''), 'kernel-release')):
            rc, out = self.pc('618', 'install %s' % tgz, ok=False)
            self.assertNotEqual(rc, 0, out)
            self.assertIn(why, out)
            self.assertEqual(self.tree(), before)
        rc, out = self.pc('618', 'install %s' % rook)
        self.assertIn('slot 618b', out)
        self.assertEqual((self.state('618b'), self.state('618'), self.a618()), ('trial 3', 'good', '618b'))
        self.assertIn('T5_BOARD=rook618', get(self.d + '/store/slots/618b/etc/techo5/device.conf').decode())
        self.ab_untouched()
        # the Show 5's pair refuses the Spot's root
        self.setUp()
        self.pair()
        before = self.tree()
        rc, out = self.pc('618', 'install %s' % self.tarball618('rook.tgz', key='arm-rook618', board='rook618'), ok=False)
        self.assertNotEqual(rc, 0, out)
        self.assertIn('not an arm-cronos618 root', out)
        self.assertEqual(self.tree(), before)
        # a running root that names no 6.18 board (none, or a 4.9 one) installs nothing
        for board in (None, 'rook', 'athena'):
            self.setUp()
            self.pair(board=board)
            before = self.tree()
            for tgz in (self.tarball618('c.tgz'), self.tarball618('r.tgz', key='arm-rook618', board='rook618')):
                rc, out = self.pc('618', 'install %s' % tgz, ok=False)
                self.assertNotEqual(rc, 0, out)
                self.assertIn('names no 6.18 board', out)
                self.assertEqual(self.tree(), before)

    def test_the_ab_pair_refuses_a_618_root(self):
        """A cronos on 4.9 (its store names no board) does not take a root made for the 6.18 slots into a or b."""
        tgz = self.tarball618('c.tgz')
        sh(': > %s/store/.techo5-store' % self.d)
        before = self.tree()
        rc, out = self.slotctl('b', 'install %s' % tgz, ok=False)
        self.assertNotEqual(rc, 0, out)
        self.assertIn('6.18 slots', out)
        self.assertEqual(self.tree(), before)
        # An ordinary root still goes in.
        self.slotctl('b', 'install %s/rootfs.tar.gz' % self.d)

    def test_the_ab_pair_refuses_any_618_root(self):
        """The Spot's store names no board either: a rook618 root (by key or by board alone) and a cronos618 root
        named only by its board stay out of a and b too."""
        sh(': > %s/store/.techo5-store' % self.d)
        before = self.tree()
        for name, key, board in (('r.tgz', 'arm-rook618', 'rook618'), ('rk.tgz', 'arm-rook618', 'rook'),
                                 ('rb.tgz', 'arm', 'rook618'), ('cb.tgz', 'arm', 'cronos618')):
            tgz = self.tarball618(name, key=key, board=board)
            rc, out = self.slotctl('b', 'install %s' % tgz, ok=False)
            self.assertNotEqual(rc, 0, out)
            self.assertIn('6.18 slots', out)
            self.assertEqual(self.tree(), before)
        # Roots whose names only contain 618 elsewhere are not 6.18 roots.
        tgz = self.tarball618('x.tgz', key='arm', board='athena')
        self.slotctl('b', 'install %s' % tgz)

    def test_the_pair_an_install_that_fails_leaves_the_slot_bad(self):
        self.pair(s618b='good')
        sh('cd {d} && printf "not a tar" > bad.tgz'.format(d=self.d))
        rc, out = self.pc('618', 'install %s/bad.tgz' % self.d, ok=False)
        self.assertNotEqual(rc, 0)
        self.assertEqual(self.state('618b'), 'good')   # refused before anything was emptied
        self.ab_untouched()

    def test_the_pair_next_takes_tries_and_commit_ends_them(self):
        self.pair(s618b='trial 3', active='618b')
        for want in ('trial 2', 'trial 1', 'trial 0'):
            self.pc('618b', 'next')
            self.assertEqual(self.state('618b'), want)
        # once per boot
        rc, out = self.slotctl('618b', 'next', cmdline='console=ttyS0')
        self.assertEqual(self.state('618b'), 'trial 0')
        # the boot that is allowed to settle: trial 0 commits
        self.pc('618b', 'commit')
        self.assertEqual(self.state('618b'), 'good')
        self.pc('618b', 'next')
        self.assertEqual((self.state('618b'), self.a618()), ('good', '618b'))
        self.ab_untouched()

    def test_the_pair_install_of_the_1st_gen_show5(self):
        """checkers618 takes an arm-checkers618 root and neither sibling's; cronos618 and rook618 take none of its."""
        boards = ('cronos618', 'checkers618', 'crown618', 'rook618')
        tars = {b: self.tarball618(b + '.tgz', key='arm-' + b, board=b) for b in boards}
        mixed = [self.tarball618('mk.tgz', key='arm-checkers618', board='cronos618'),
                 self.tarball618('mb.tgz', key='arm-cronos618', board='checkers618'),
                 self.tarball618('mn.tgz', key='arm-checkers618', board='checkers618', krel='')]
        for running in boards:
            self.pair(board=running)
            before = self.tree()
            for tgz in [t for b, t in tars.items() if b != running] + mixed:
                rc, out = self.pc('618', 'install %s' % tgz, ok=False)
                self.assertNotEqual(rc, 0, (running, tgz, out))
                self.assertEqual(self.tree(), before, (running, tgz))
        for board in ('checkers618', 'crown618'):
            self.pair(board=board, active='618')
            rc, out = self.pc('618', 'install %s' % tars[board])
            self.assertIn('slot 618b', out)
            self.assertEqual((self.state('618b'), self.state('618'), self.a618()), ('trial 3', 'good', '618b'))
        self.ab_untouched()

    def test_a_1st_gen_618_root_never_goes_into_a_4_9_slot(self):
        for name, key, board in (('c.tgz', 'arm-checkers618', 'checkers618'), ('k.tgz', 'arm', 'checkers618'),
                                 ('b.tgz', 'arm-checkers618', 'checkers')):
            tgz = self.tarball618(name, key=key, board=board)
            before = self.tree()
            rc, out = self.slotctl('b', 'install %s' % tgz, cmdline='console=ttyS0', ok=False)
            self.assertNotEqual(rc, 0, out)
            self.assertIn('6.18 slots', out)
            self.assertEqual(self.tree(), before)

    def test_the_pair_next_after_the_init_skipped_the_active_slot(self):
        """The init booted 618 because 618b (active) had no tries left: 618b is marked bad, 618 active."""
        self.pair(s618b='trial 0', active='618b')
        rc, out = self.pc('618', 'next')
        self.assertIn('skipped slot 618b', out)
        self.assertEqual((self.state('618b'), self.state('618'), self.a618()), ('bad', 'good', '618'))
        self.ab_untouched()

    def choose(self):
        """The init's slot chooser (sysinit-lib.sh) over this store, every slot passing the kernel check."""
        # The library takes its board from /board and defines nothing without one.
        rc, out = sh('echo cronos > {d}/board && sed -e "s|/store/|{d}/store/|g" -e "s| /board | {d}/board |" '
                     '/src/sysinit-lib.sh > {d}/sysinit-lib.sh && '
                     '. {d}/sysinit-lib.sh && sl_slot_check() {{ return 0; }} && sl_choose_slot && echo "$SL_SLOT_NAME"'
                     .format(d=self.d))
        self.assertEqual(rc, 0, out)
        return out.strip().splitlines()[-1]

    def test_the_pair_switch_by_hand_rearms_a_slot_without_tries(self):
        """kernel restore's advice: 'slotctl switch 618' boots 618 next even when its tries ran out and
        618b, of the same build, is good; a slot with tries left keeps them, a good one stays good."""
        self.pair(s618='trial 0', s618b='good', active='618b')
        self.assertEqual(self.choose(), '618b')
        self.pc('618b', 'switch 618')
        self.assertEqual((self.state('618'), self.a618()), ('trial 3', '618'))
        self.assertEqual(self.choose(), '618')
        for before, after in (('trial 2', 'trial 2'), ('good', 'good'), ('bad', 'trial 3')):
            self.pair(s618=before, s618b='good', active='618b')
            self.pc('618b', 'switch 618')
            self.assertEqual((self.state('618'), self.a618()), (after, '618'), before)
            self.assertEqual(self.choose(), '618', before)
        self.ab_untouched()

    def test_the_pair_rollback_and_commit(self):
        self.pair(s618b='good', active='618b')
        self.pc('618b', 'rollback')
        self.assertEqual((self.state('618b'), self.a618()), ('bad', '618'))
        self.ab_untouched()
        # nothing good to go back to: refused
        self.pair(s618='bad', s618b='good', active='618b')
        rc, out = self.pc('618b', 'rollback', ok=False)
        self.assertNotEqual(rc, 0)
        self.assertEqual(self.state('618b'), 'good')
        # a bad slot goes back on trial with switch
        self.pc('618b', 'switch 618')
        self.assertEqual((self.state('618'), self.a618()), ('trial 3', '618'))
        rc, out = self.pc('618b', 'status')
        self.assertIn('slot 618: trial 3', out)
        self.ab_untouched()

    def test_the_4_9_system_is_not_the_pair(self):
        """No booted root (4.9's initramfs) or a/b: the a/b semantics and files, as before; 618 untouched."""
        self.pair(active='618')
        t = self.tree()
        rc, out = self.slotctl('b', 'install %s/rootfs.tar.gz' % self.d, cmdline='console=ttyS0')
        self.assertEqual(self.state('a'), 'trial 3')
        self.assertEqual(self.active(), 'a')
        self.assertEqual((self.state('618'), self.a618()), ('good', '618'))

    # --- Without the boot layer.

    def test_without_the_boot_layer_slotctl_works_on_its_files_alone(self):
        put(self.d + '/misc', misc())
        before = sha(self.d + '/misc')
        outs = self.run_sequence(cmdline='root=/dev/mmcblk0p12')
        self.assertEqual(sha(self.d + '/misc'), before, 'misc written without a record')
        self.assertEqual((self.state('a'), self.state('b'), self.active()), ('good', 'trial 3', 'a'))
        rc, out = sh('ls -d %s/store/slots/*/boot 2>&1' % self.d)
        self.assertNotEqual(rc, 0, 'boot files made without the boot layer: ' + out)
        for o in outs:
            self.assertNotIn('bootctl', o)
            self.assertNotIn('boot layer', o)

    def test_without_a_record_bootctl_makes_no_difference(self):
        """The same steps with bootctl beside slotctl (and no record) and with no bootctl at all."""
        put(self.d + '/misc', misc())
        outs = self.run_sequence(cmdline='root=/dev/mmcblk0p12')
        with_bootctl = self.tree()
        self.setUp()
        put(self.d + '/misc', misc())
        outs2 = self.run_sequence(cmdline='root=/dev/mmcblk0p12', bootctl=False)
        self.assertEqual(outs, outs2)
        self.assertEqual(with_bootctl, self.tree())

    # --- With the boot layer: a record in misc.

    def test_with_a_record_slotctl_tells_the_boot_layer(self):
        put(self.d + '/misc', misc(record((14, 0, 1), (15, 0, 1), last=b'b')))
        self.slotctl('b', 'install %s/rootfs.tar.gz' % self.d)  # into a: on trial, first
        self.assertEqual(self.field(), {'a': (15, 3, 0), 'b': (14, 0, 1)})
        self.assertEqual(get(self.d + '/store/slots/a/boot/label'), b'8 Oct 2026\n')
        rc, out = sh('stat -c %%i %s/store/slots/a/boot/boot.img %s/store/slots/a/usr/share/techo5/kernel/boot-athena.img'
                     % (self.d, self.d))
        self.assertEqual(len(set(out.split())), 1, 'boot/boot.img is not a hard link to the slot\'s kernel: ' + out)
        rc, out = self.slotctl('a', 'status')
        self.assertIn('boot layer', out)
        self.assertIn('slot a: priority 15, tries 3, successful 0 (trial)', out)
        self.slotctl('a', 'commit')
        self.assertEqual(self.field(), {'a': (15, 3, 1), 'b': (14, 0, 1)})
        before = sha(self.d + '/misc')
        self.slotctl('a', 'commit')
        self.assertEqual(sha(self.d + '/misc'), before, 'a second commit wrote misc')
        self.slotctl('a', 'switch b')
        self.assertEqual(self.field(), {'a': (14, 3, 1), 'b': (15, 3, 0)})
        self.slotctl('b', 'rollback')
        self.assertEqual(self.field(), {'a': (14, 3, 1), 'b': (0, 0, 0)})
        self.slotctl('a', 'install --keep-active %s/rootfs.tar.gz' % self.d)  # into b, a stays first
        self.assertEqual(self.field(), {'a': (14, 3, 1), 'b': (14, 3, 0)})
        m = get(self.d + '/misc')
        self.assertEqual(outside(m), outside(misc()), 'misc changed outside the record')

    def test_a_rootfs_with_its_own_kernel_brings_it(self):
        put(self.d + '/misc', misc(record((14, 0, 1), (15, 0, 1), last=b'b')))
        put(self.d + '/store/slots/b/boot/boot.img', b'the kernel b runs with')
        self.slotctl('b', 'install %s/rootfs.tar.gz' % self.d)
        self.assertEqual(get(self.d + '/store/slots/a/boot/boot.img'), self.KERNEL)

    def test_a_rootfs_without_a_kernel_keeps_the_one_running_now(self):
        put(self.d + '/misc', misc(record((14, 0, 1), (15, 0, 1), last=b'b')))
        put(self.d + '/store/slots/b/boot/boot.img', b'the kernel b runs with')
        tar = self.tarball('nokernel.tar.gz', kernel=None)
        rc, out = self.slotctl('b', 'install ' + tar)
        self.assertIn("boot/boot.img: slot b's", out)
        self.assertEqual(get(self.d + '/store/slots/a/boot/boot.img'), b'the kernel b runs with')
        self.assertEqual(get(self.d + '/store/slots/a/boot/label'), b'8 Oct 2026\n')
        self.assertEqual(self.field(), {'a': (15, 3, 0), 'b': (14, 0, 1)})

    def test_no_kernel_anywhere_says_so_and_breaks_nothing(self):
        put(self.d + '/misc', misc(record((14, 0, 1), (15, 0, 1), last=b'b')))
        tar = self.tarball('nokernel.tar.gz', kernel=None)
        rc, out = self.slotctl('b', 'install ' + tar)
        self.assertIn('no kernel in this rootfs or in the other slot', out)
        rc, ls = sh('ls %s/store/slots/a/boot/boot.img' % self.d)
        self.assertNotEqual(rc, 0, 'a boot.img out of nowhere')
        self.assertEqual((self.state('a'), self.state('b')), ('trial 3', 'good'))
        self.assertEqual(self.field()['b'], (14, 0, 1))

    def test_an_install_marks_the_slot_bad_before_changing_it(self):
        put(self.d + '/misc', misc(record((14, 0, 1), (15, 0, 1), last=b'b')))
        bad = self.tarball('broken.tar.gz', init=False)
        rc, out = self.slotctl('b', 'install ' + bad, ok=False)
        self.assertNotEqual(rc, 0)
        self.assertEqual(self.field(), {'a': (0, 0, 0), 'b': (15, 0, 1)})

    def test_commit_on_the_rescue_kernel_leaves_the_record_alone(self):
        put(self.d + '/misc', misc(record((15, 0, 0), (14, 0, 0))))
        put(self.d + '/store/slots/a.state', b'trial 2\n')
        before = sha(self.d + '/misc')
        self.slotctl('a', 'commit', cmdline='ab.kernel=rescue')
        self.assertEqual(self.state('a'), 'good')
        self.assertEqual(sha(self.d + '/misc'), before)

    def test_follow_after_the_boot_layer_fell_back(self):
        """b was on trial and used up its tries; the boot layer booted a. The store follows, and the
        next install goes into b instead of being refused as the running root."""
        put(self.d + '/misc', misc(record((14, 3, 1), (0, 0, 0))))
        put(self.d + '/store/slots/b.state', b'trial 1\n')
        before = sha(self.d + '/misc')
        rc, out = self.slotctl('a', 'follow')
        self.assertIn('marks slot b bad', out)
        self.assertEqual((self.active(), self.state('a'), self.state('b')), ('a', 'good', 'bad'))
        self.assertEqual(sha(self.d + '/misc'), before, 'follow wrote misc')
        self.slotctl('a', 'install %s/rootfs.tar.gz' % self.d)
        self.assertEqual((self.active(), self.state('b')), ('b', 'trial 3'))

    def test_follow_after_a_slot_chosen_in_the_menu(self):
        """The person picked a in the boot menu while b, good, was active: a is named active, b stays good."""
        put(self.d + '/misc', misc(record((14, 3, 1), (15, 3, 1))))
        self.slotctl('a', 'follow')
        self.assertEqual((self.active(), self.state('b')), ('a', 'good'))

    def test_follow_changes_nothing_otherwise(self):
        """Without the boot layer, when the store agrees, or on the rescue kernel, the store is left as it is."""
        put(self.d + '/misc', misc())
        before = self.tree()
        self.slotctl('a', 'follow', cmdline='root=/dev/mmcblk0p12')
        self.assertEqual(self.tree(), before)
        put(self.d + '/misc', misc(record((14, 3, 1), (15, 3, 1), last=b'b')))
        self.slotctl('b', 'follow')
        self.slotctl('a', 'follow', cmdline='ab.kernel=rescue')
        self.assertEqual(self.tree(), before)

    def test_a_broken_record_is_left_alone(self):
        m = bytearray(misc(record((14, 0, 1), (15, 0, 1))))
        m[2060] ^= 0xff
        put(self.d + '/misc', bytes(m))
        self.slotctl('b', 'switch a')
        self.assertEqual(get(self.d + '/misc'), bytes(m))
        self.assertEqual(self.active(), 'a')

    def test_header_args_put_the_root_in_the_slots_boot_image(self):
        """A rootfs asking for header words: boot/boot.img is a copy of its kernel with them, the store's
        GUID read from the disk's GPT (a disk image here, the store partition 3); the rootfs's own image
        is left as released. A slot installed without them gets them when it commits."""
        guid = uuid.UUID('46f0c0bb-f227-4eb6-b82f-66408e13e36d')
        disk = bytearray(34 * 512)
        disk[512:520] = b'EFI PART'
        struct.pack_into('<Q', disk, 512 + 72, 2)    # the entries at LBA 2
        struct.pack_into('<I', disk, 512 + 84, 128)  # 128 bytes each
        disk[1024 + 2 * 128 + 16:1024 + 2 * 128 + 32] = guid.bytes_le
        put(self.d + '/disk', bytes(disk))
        img = bytearray(70000)
        img[0:8] = b'ANDROID!'
        img[64:90] = b'bootopt=64S3 console=ttyS0'
        img[2048:2056] = b'payload!'
        tar = self.tarball('args.tar.gz', kernel=bytes(img),
                           header_args='skip_initramfs rootwait ro init=/init root=PARTUUID=@STORE_PARTUUID@')
        put(self.d + '/misc', misc(record((14, 0, 1), (15, 0, 1), last=b'b')))
        env = 'SLOTCTL_STORE_DISK=%s/disk SLOTCTL_STORE_PARTN=3' % self.d
        self.slotctl('b', 'install ' + tar, env=env)
        want = ('bootopt=64S3 console=ttyS0 skip_initramfs rootwait ro init=/init root=PARTUUID=%s' % guid).encode()
        got = get(self.d + '/store/slots/a/boot/boot.img')
        self.assertEqual(got[64:576].rstrip(b'\0'), want)
        self.assertEqual(got[:64] + got[576:], bytes(img[:64] + img[576:]))
        self.assertEqual(get(self.d + '/store/slots/a/usr/share/techo5/kernel/boot-athena.img'), bytes(img))
        # installed before the words (a hard link to the image as released): commit puts them in
        sh('cd {d}/store/slots/a && ln -f usr/share/techo5/kernel/boot-athena.img boot/boot.img && echo "trial 3" > ../a.state'
           .format(d=self.d))
        self.slotctl('a', 'commit', env=env)
        self.assertEqual(get(self.d + '/store/slots/a/boot/boot.img')[64:576].rstrip(b'\0'), want)


# ------------------------------------------------------------------------------------------ the RTC after NTP

class RtcAfterNtp(unittest.TestCase):
    """ntp-event.sh writes the RTC on every board but one whose device.conf says RTC_GUARD=1 (the Show 5
    2nd gen on 6.18, which can go back to 4.9), which waits for its rtc-proven marker."""

    def run_it(self, conf, proven):
        with open(os.path.join(LINUX, 'rootfs', 'etc', 'techo5', 'ntp-event.sh'), 'rb') as f:
            put('/src/ntp-event.sh', f.read().replace(b'\r\n', b'\n'))
        put('/t/bin/hwclock', b'#!/bin/sh\necho "hwclock $*"\n')
        sh('chmod +x /t/bin/hwclock; mkdir -p /run/techo5; rm -f /etc/techo5/device.conf /etc/techo5/rtc-proven')
        if conf is not None:
            put('/etc/techo5/device.conf', conf.encode())
        if proven:
            put('/etc/techo5/rtc-proven', b'')
        try:
            return sh('PATH=/t/bin:$PATH sh /src/ntp-event.sh step')[1]
        finally:
            sh('rm -f /etc/techo5/device.conf /etc/techo5/rtc-proven')

    def test_writes_on_other_boards(self):
        for conf in (None, 'T5_ROOTFS_KEY=arm-athena\n', 'WIFI_MODULE=x\nT5_ROOTFS_KEY=arm-skylight\n', 'RTC_GUARD=0\n'):
            self.assertIn('hwclock -w -u', self.run_it(conf, False), conf)

    def test_cronos_618_waits_for_the_marker(self):
        conf = '# x\nT5_ROOTFS_KEY=arm-cronos618\nRTC_GUARD=1\n'
        self.assertNotIn('hwclock', self.run_it(conf, False))
        self.assertIn('hwclock -w -u', self.run_it(conf, True))


# ------------------------------------------------------------------------------------------ the Wi-Fi address

class WifiCfgMac(unittest.TestCase):
    """techo5-lib.sh's t5_wifi_cfg_mac: the factory address from IDME goes into the MT7668 driver's
    wifi.cfg before the driver loads (cronos on 6.18)."""

    CFG = b'# a comment\nDbdcMode 0\nMacAddr 00:0c:e7:66:32:e1\nRegP2pIfAtProbe 0\n'

    def run_it(self, idme, mod='/lib/modules/x/extra/mt76x8_wlan.ko', cfg=CFG):
        sh('rm -rf /t/fw; mkdir -p /t/fw')
        if cfg is not None:
            put('/t/fw/wifi.cfg', cfg)
        return sh('log() { echo "log: $*"; }; . /src/techo5-lib.sh; t5_idme_mac() { echo "%s"; }; '
                  'T5_FW_CFG=/t/fw/wifi.cfg t5_wifi_cfg_mac %s; echo rc=$?; cat /t/fw/wifi.cfg 2>/dev/null; '
                  'ls /t/fw' % (idme, mod))

    def test_adds_the_address_and_keeps_the_rest(self):
        rc, out = self.run_it('0E11223344A5')
        self.assertIn('log: wifi: factory address in wifi.cfg\nrc=0\n', out)
        self.assertIn('# a comment\nDbdcMode 0\nRegP2pIfAtProbe 0\nMacOverride 1\nMacAddr 0e:11:22:33:44:a5\n', out)
        self.assertEqual(out.count('MacAddr'), 1, out)
        self.assertNotIn('wifi.cfg.tmp', out)

    def test_once_only(self):
        sh('rm -rf /t/fw; mkdir -p /t/fw')
        put('/t/fw/wifi.cfg', self.CFG)
        rc, out = sh('log() { echo "log: $*"; }; . /src/techo5-lib.sh; t5_idme_mac() { echo 0e1122334455; }; '
                     'export T5_FW_CFG=/t/fw/wifi.cfg; t5_wifi_cfg_mac mt76x8_wlan.ko; t5_wifi_cfg_mac mt76x8_wlan.ko; '
                     'cat /t/fw/wifi.cfg')
        self.assertEqual(out.count('log: wifi: factory address'), 1, out)
        self.assertEqual(out.count('MacOverride 1'), 1, out)

    def test_a_vendor_override_is_replaced(self):
        rc, out = self.run_it('0e11223344a5', cfg=b'MacOverride 1\nMacAddr 00:0c:e7:66:32:e1\nDbdcMode 0\n')
        self.assertIn('log: wifi: factory address in wifi.cfg\n', out)
        self.assertIn('DbdcMode 0\nMacOverride 1\nMacAddr 0e:11:22:33:44:a5\n', out)
        self.assertEqual(out.count('MacOverride'), 1, out)

    def test_called_before_the_driver_loads(self):
        # t5_wifi_up gives the module path it will load, after the swap to the running kernel's.
        rc, out = sh('log() { :; }; . /src/techo5-lib.sh; ip() { [ "$1 $2" = "link show" ] && return 1; return 0; }; '
                     't5_wifi_cfg_mac() { echo "cfg_mac $1"; }; t5_wifi_load() { echo "load $1"; return 0; }; '
                     'touch /t/m.ko; t5_wifi_up /t/m.ko /nonexistent 2>/dev/null')
        self.assertIn('cfg_mac /t/m.ko\nload /t/m.ko\n', out)

    def test_left_alone(self):
        for idme, mod, cfg, why in (('', 'mt76x8_wlan.ko', self.CFG, 'no address in IDME'),
                                    ('000000000000', 'mt76x8_wlan.ko', self.CFG, 'all zeros'),
                                    ('0111223344a5', 'mt76x8_wlan.ko', self.CFG, 'a group address'),
                                    ('0e11223344a5', 'bcmdhd.ko', self.CFG, 'another driver'),
                                    ('0e11223344a5', 'mt76x8_wlan.ko', None, 'no wifi.cfg (4.9)')):
            rc, out = self.run_it(idme, mod, cfg)
            self.assertIn('rc=0\n', out, why)
            self.assertNotIn('MacOverride', out, why)
            if cfg is None:
                self.assertNotIn('wifi.cfg', out, why)
            else:
                self.assertIn('MacAddr 00:0c:e7:66:32:e1\n', out, why)


# ------------------------------------------------------------------------------------------ the command line

class NetworkKeeper(unittest.TestCase):
    """boot.sh's network keeper, unchanged but for where it finds /proc, against a clock that jumps a
    minute at each sleep: its reboot after 15 minutes without a network waits while the daemon's
    marker says a reboot would cut something off (t5_busy, #1220)."""

    def run_keeper(self, minute, minutes=200):
        """The minutes the reboot came at (none for no reboot) and the log. `minute` runs at every minute m,
        and may call busy REASON, idle, up and gone (the network)."""
        rc, out = sh(r"""
            rm -rf /t /run/techo5; mkdir -p /t/proc/42 /run/techo5; cd /t
            echo techo5 > /t/proc/42/comm; echo '0.0 0.0' > /t/proc/uptime
            printf 'network={\n}\n' > /t/wpa_supplicant.conf
            LOGDIR=/t; WIFI_MODULE=none; T5_RUN=/run/techo5
            . /src/techo5-lib.sh
            log() { echo "$m $*" >> /t/log; }
            at() { cut -d. -f1 /t/proc/uptime; }
            busy() { printf 'pid 42\nat %%s\n%%s\n' "$(at)" "$1" > /run/techo5/busy; }
            idle() { rm -f /run/techo5/busy; }
            up() { : > /t/net; }
            gone() { rm -f /t/net; }
            t5_wifi_reloading() { return 1; }
            t5_wifi_joined() { [ -e /t/net ]; }
            t5_ip() { [ ! -e /t/net ] || echo 198.51.100.7; }
            t5_ipv6_only() { return 1; }
            t5_clock_keep() { :; }
            t5_wifi_prefer5() { :; }
            t5_wifi_up() { echo "$m" >> /t/joins; }
            ip() { echo 'default via 198.51.100.1 dev wlan0'; }
            pidof() { return 1; }
            killall() { :; }
            sync() { :; }
            reboot() { echo "$m" >> /t/reboots; exit 0; }
            m=0
            sleep() {
                m=$((m+1)); [ $m -le %d ] || exit 0
                echo "$((m*60)).0 0.0" > /t/proc/uptime
                %s
            }
            sed 's,/proc/,/t/proc/,g; s,/usr/local/sbin/techo5-net,/t/none,g' /src/boot.sh > /t/boot.sh
            eval "$(sed -n '/^BUSY_LIMIT=/p; /^t5_busy() {/,/^}/p' /t/boot.sh)"
            sed -n '/^# --- Network keeper/,/^) &$/p' /t/boot.sh | sed 's/^) &$/)/' > /t/keeper.sh
            grep -q 'network: rebooting' /t/keeper.sh || { echo NO KEEPER; exit 9; }
            . /t/keeper.sh
        """ % (minutes, minute))
        self.assertEqual(rc, 0, out)
        self.assertEqual(out, '')
        rc, text = sh('cat /t/reboots 2>/dev/null; echo --; cat /t/log; echo --; wc -l < /t/joins')
        reboots, log, joins = text.split('--\n')
        return [int(x) for x in reboots.split()], log, int(joins)

    def test_it_reboots_after_15_minutes_when_idle(self):
        reboots, log, _ = self.run_keeper(':')
        self.assertEqual(len(reboots), 1)
        self.assertIn(reboots[0], (15, 16, 17))
        self.assertNotIn('waiting', log)

    def test_a_ringing_alarm_is_not_cut_off_and_wifi_is_still_tried(self):
        reboots, log, joins = self.run_keeper('if [ $m -ge 10 ] && [ $m -lt 40 ]; then busy ring; else idle; fi')
        self.assertEqual(reboots, [40], log)
        self.assertEqual(log.count('network: waiting to reboot, the unit is busy: ring\n'), 1, log)
        self.assertGreaterEqual(joins, 38)

    def test_the_network_back_meanwhile_ends_it(self):
        reboots, log, _ = self.run_keeper('if [ $m -lt 40 ]; then busy ring; else idle; up; fi')
        self.assertEqual(reboots, [], log)

    def test_music_holds_it_for_two_hours_at_most_a_ring_for_as_long_as_it_lasts(self):
        first = self.run_keeper(':')[0][0]
        self.assertEqual(self.run_keeper('busy media')[0], [first + 120])
        self.assertEqual(self.run_keeper('busy ring')[0], [])
        self.assertEqual(self.run_keeper('busy soon')[0], [])

    def test_an_earlier_outage_does_not_use_up_the_limit(self):
        first = self.run_keeper(':')[0][0]
        reboots, log, _ = self.run_keeper(
            'busy media; if [ $m -gt 30 ] && [ $m -le 160 ]; then up; else gone; fi', minutes=320)
        self.assertEqual(len(reboots), 1, log)
        self.assertGreaterEqual(reboots[0], 160 + first + 120 - 3, log)

    def test_a_marker_left_behind_holds_nothing(self):
        first = self.run_keeper(':')[0][0]
        for left in ('[ $m -ne 5 ] || busy ring', 'busy ring; echo sh > /t/proc/42/comm', 'busy ring; rm -rf /t/proc/42'):
            self.assertEqual(self.run_keeper(left)[0], [first], left)


class WifiPrefer5(unittest.TestCase):
    """techo5-lib.sh's t5_wifi_prefer5 and t5_wifi_unpin against a made-up supplicant and driver. The
    network has one 2.4 GHz radio, and two 5 GHz radios on one channel. A driver that takes the channel
    list moves on freq_list alone; the Smart Clock's needs the radio's address (WIFI_PIN_BSSID)."""

    FAKES = r"""
        rm -rf /t /run/techo5; mkdir -p /t /run/techo5
        echo 2412 > /t/freq
        log() { echo "log: $*"; }
        sleep() { :; }
        . /src/techo5-lib.sh
        iw() { echo "	freq: $(cat /t/freq)"; echo "	signal: -40 dBm"; }
        wpa_cli() {
            shift 4
            case "$1" in
            status) echo ssid=Home; echo wpa_state=COMPLETED ;;
            list_networks) printf 'id\tssid\tbssid\tflags\n0\tHome\tany\t[CURRENT]\n' ;;
            scan_results)
                printf 'bssid\tfrequency\tsignal\tflags\tssid\n'
                printf '02:00:00:00:00:01\t2412\t-36\t[ESS]\tHome\n'
                printf '02:00:00:00:00:02\t5180\t-64\t[ESS]\tHome\n'
                printf '02:00:00:00:00:03\t5180\t-50\t[ESS]\tHome\n'
                printf '02:00:00:00:00:04\t5180\t-30\t[ESS]\tOther\n'
                [ -z "$NEW" ] || [ ! -e /t/scans ] || printf '02:00:00:00:00:05\t5745\t%s\t[ESS]\tHome\n' "$NEW" ;;
            scan) echo scan >> /t/scans; [ -z "$SEES" ] || echo 1 > /t/age ;;
            bss)
                [ -z "$GONE" ] || { echo FAIL; return; }
                echo id=3
                case "$2" in
                *:03) [ ! -e /t/age ] || echo "age=$(cat /t/age)" ;;
                *) echo age=0 ;;
                esac ;;
            set_network) echo "set $3 $4" >> /t/calls; echo "$4" > "/t/$3" ;;
            reassociate)
                echo reassociate >> /t/calls
                case "$DRIVER $(cat /t/bssid 2>/dev/null)" in
                "list "* | "name 02:00:00:00:00:03") cat /t/freq_list > /t/freq ;;
                esac ;;
            esac
        }
    """

    def run_keeper(self, script):
        rc, out = sh(self.FAKES + script + '\necho "freq $(cat /t/freq)"; cat /t/calls')
        self.assertEqual(rc, 0, out)
        return out

    def test_a_driver_that_takes_the_channel_list_gets_no_address(self):
        out = self.run_keeper('DRIVER=list; t5_wifi_prefer5; t5_wifi_unpin')
        self.assertIn('freq 5180\n', out)
        self.assertNotIn('set bssid', out)

    def test_the_strongest_radio_on_the_channel_is_pinned_and_unpinned(self):
        out = self.run_keeper('DRIVER=name; WIFI_PIN_BSSID=1; t5_wifi_prefer5; cat /run/techo5/prefer5-pin; t5_wifi_unpin')
        self.assertIn('0 5180\n', out)
        self.assertTrue(out.endswith('freq 5180\nset freq_list 5180\nset bssid 02:00:00:00:00:03\nreassociate\n'
                                     'set freq_list \nset bssid any\n'), out)

    def test_a_radio_a_new_scan_does_not_see_is_left_alone(self):
        out = self.run_keeper(': > /t/calls; echo 72 > /t/age; DRIVER=list; t5_wifi_prefer5; '
                              'after=$(cat /run/techo5/prefer5-after); up=$(cut -d. -f1 /proc/uptime); '
                              '[ $after -gt $((up+200)) ] && echo later; ls /run/techo5')
        self.assertIn('a new scan does not see 5180 MHz; staying on 2412 MHz', out)
        self.assertIn('later\n', out)
        self.assertNotIn('prefer5-pin', out)
        self.assertTrue(out.endswith('freq 2412\n'), 'the link and the supplicant are not touched: ' + out)

    def test_an_old_entry_a_new_scan_sees_again_is_moved_to(self):
        out = self.run_keeper('echo 72 > /t/age; SEES=1; DRIVER=list; t5_wifi_prefer5')
        self.assertIn('wifi: on 5180 MHz', out)
        self.assertTrue(out.endswith('freq 5180\nset freq_list 5180\nreassociate\n'), out)

    def test_a_link_that_moved_during_the_scan_is_left_alone(self):
        """The supplicant took a radio of its own choice on the new scan: the older choice is not carried out."""
        for on in ('5745', ''):
            out = self.run_keeper('t5_wifi_seen() { echo "%s" > /t/freq; }; : > /t/calls; DRIVER=list; '
                                  't5_wifi_prefer5; ls /run/techo5' % on)
            self.assertIn('the new scan changed the choice of 5180 MHz', out)
            self.assertNotIn('prefer5-pin', out)
            self.assertNotIn('prefer5-after', out)
            self.assertTrue(out.endswith('freq %s\n' % on), out)

    def test_a_clearly_stronger_radio_the_scan_found_is_chosen_at_the_next_check(self):
        more = 't5_wifi_seen() { echo x > /t/scans; }; '
        out = self.run_keeper(more + 'NEW=-40; '
                              'echo $(( $(cut -d. -f1 /proc/uptime) + 99 )) > /run/techo5/prefer5-scan; '
                              ': > /t/calls; DRIVER=list; t5_wifi_prefer5; echo again; t5_wifi_prefer5')
        first, second = out.split('again\n')
        self.assertIn('the new scan changed the choice of 5180 MHz; now on 2412 MHz', first)
        self.assertTrue(second.endswith('freq 5745\nset freq_list 5745\nreassociate\n'), second)
        out = self.run_keeper(more + 'NEW=-46; DRIVER=list; '
                              'echo $(( $(cut -d. -f1 /proc/uptime) + 99 )) > /run/techo5/prefer5-scan; t5_wifi_prefer5')
        self.assertIn('wifi: on 5180 MHz', out, 'a little stronger is no reason to wait')

    def test_a_weaker_radio_on_the_channel_does_not_stand_in(self):
        """The stronger of the channel's two radios is not seen by the new scan, the weaker one is."""
        for pin in ('', 'WIFI_PIN_BSSID=1; '):
            out = self.run_keeper(': > /t/calls; echo 72 > /t/age; DRIVER=list; %st5_wifi_prefer5' % pin)
            self.assertTrue(out.endswith('freq 2412\n'), out)

    def test_a_radio_the_supplicant_no_longer_lists_is_not_seen(self):
        out = self.run_keeper(': > /t/calls; GONE=1; DRIVER=list; t5_wifi_prefer5; '
                              't5_wifi_seen "" && echo seen; ls /t')
        self.assertIn('staying on 2412 MHz', out)
        self.assertNotIn('seen\n', out)
        self.assertTrue(out.endswith('freq 2412\n'), out)

    def test_a_radio_just_seen_needs_no_scan(self):
        out = self.run_keeper('echo 2 > /t/age; DRIVER=list; t5_wifi_prefer5; '
                              'echo "scans $(cat /t/scans 2>/dev/null | wc -l)"')
        self.assertIn('scans 1\n', out)  # the five-minute one alone
        self.assertIn('freq 5180\n', out)

    def test_a_move_that_fails_takes_the_address_off(self):
        out = self.run_keeper('DRIVER=never; WIFI_PIN_BSSID=1; t5_wifi_prefer5; ls /run/techo5')
        self.assertIn('back to every band for 30 minutes', out)
        self.assertIn('freq 2412\n', out)
        self.assertNotIn('prefer5-pin', out)
        self.assertTrue(out.endswith('set freq_list \nset bssid any\nreassociate\n'), out)

    def test_a_pinned_radio_that_is_gone_is_let_go(self):
        out = self.run_keeper('DRIVER=name; WIFI_PIN_BSSID=1; echo "0 5180" > /run/techo5/prefer5-pin; '
                              't5_wifi_joined() { return 1; }; : > /t/freq; t5_wifi_prefer5; ls /run/techo5; '
                              'echo again; t5_wifi_prefer5; ls /run/techo5')
        first, out = out.split('again\n')
        self.assertIn('prefer5-pin.miss', first)
        self.assertIn('not associated while pinned to 5180 MHz', out)
        self.assertNotIn('prefer5-pin', out)
        self.assertTrue(out.endswith('set freq_list \nset bssid any\nreassociate\n'), out)


class BtEarly(unittest.TestCase):
    """techo5-lib.sh's t5_bt_early: Bluetooth beside the daemon, which waits for the marker to go (#1348)."""

    def run_it(self, up):
        return sh('rm -rf /run/techo5-bt-again.busy /e; log() { :; }; . /src/techo5-lib.sh; '
                  't5_bt_up() { echo "up $*" > /e; sleep 1; ' + up + '; }; '
                  't5_bt_early builtin /var/log; echo rc=$?; cat /run/techo5-bt-again.busy; wait; cat /e; '
                  '[ -e /run/techo5-bt-again.busy ] && echo left; echo end')[1].split('\n')

    def test_the_marker_is_there_first_and_goes_with_the_start(self):
        for up in ('return 0', 'return 1'):  # a Bluetooth that did not come up holds nothing either
            self.assertEqual([x for x in self.run_it(up) if x], ['rc=0', 'boot', 'up builtin /var/log', 'end'])

    def test_another_markers_owner_keeps_it(self):
        self.assertIn('left', self.run_it('echo 3 > /run/techo5-bt-again.busy'))

    def test_the_view_alone(self):
        on = []
        for board in sorted(os.listdir(LINUX)):
            conf = os.path.join(LINUX, board, 'overlay/etc/techo5/device.conf')
            if os.path.exists(conf):
                with open(conf, encoding='utf-8') as f:
                    if '\nBT_EARLY=' in f.read():
                        on.append(board)
        self.assertEqual(on, ['thinksmart'])


class BtStackModules(unittest.TestCase):
    """techo5-lib.sh's t5_bt_stack_modules and t5_bt_wifi_addr (sparrow: a stock kernel without Bluetooth)."""

    def run_it(self, driver=True, modules=('bluetooth', 'hci_vhci', 'rfcomm'), wlan=True, loaded='', fail=''):
        sh('rm -rf /b; mkdir -p /b/m/extra /b/run')
        put('/b/loaded', loaded.encode())
        for m in modules:
            put('/b/m/extra/%s.ko' % m, b'x')
        if driver:
            put('/b/btmtksdio.ko', b'x')
        return sh('log() { echo "log: $*"; }; . /src/techo5-lib.sh; t5_tmp() { echo /b/run; }; mdev() { echo mdev; }; '
                  'ip() { %s; }; insmod() { echo "insmod $1"; case "$1" in *"/%s.ko") echo no >&2; return 1;; esac; }; '
                  't5_bt_guard_set() { echo marker; }; '
                  'BT_WIFI_WAIT=0 T5_VHCI=/b/vhci T5_MODULES=/b/m T5_PROC_MODULES=/b/loaded; '
                  't5_bt_stack_modules /b/btmtksdio.ko; echo rc=$?' % ('true' if wlan else 'false', fail or '-'))[1]

    def test_loaded_in_order_once_wifi_is_there(self):
        out = self.run_it()
        self.assertEqual([x.split('/')[-1] for x in out.splitlines() if x.startswith('insmod')],
                         ['bluetooth.ko', 'hci_vhci.ko', 'rfcomm.ko'])
        self.assertLess(out.index('marker'), out.index('insmod'))
        self.assertIn('mdev', out)
        self.assertIn('rc=0', out)

    def test_nothing_loads_without_the_driver_the_modules_or_wifi(self):
        for kw in ({'driver': False}, {'modules': ('bluetooth', 'hci_vhci')}, {'wlan': False}):
            out = self.run_it(**kw)
            self.assertNotIn('insmod', out, kw)
            self.assertNotIn('marker', out, kw)
            self.assertIn('rc=1', out, kw)

    def test_a_loaded_module_is_not_loaded_again(self):
        out = self.run_it(loaded='bluetooth 400000 0 - Live 0x0\n')
        self.assertNotIn('extra/bluetooth.ko', out)
        self.assertIn('hci_vhci.ko', out)

    def test_a_refused_module_stops_it(self):
        out = self.run_it(fail='bluetooth')
        self.assertIn('insmod bluetooth.ko failed: no', out)
        self.assertNotIn('hci_vhci.ko', out)
        self.assertIn('rc=1', out)

    def guard(self, setup='', disk='/dev/x', settle=0):
        return sh('rm -rf /b/g; mkdir -p /b/g; echo this > /b/boot; %s; log() { echo "log: $*"; }; . /src/techo5-lib.sh; '
                  'df() { printf "h\\n%s 1 1 1 1%% /\\n"; }; sleep() { :; }; pidof() { echo 7; }; '
                  'T5_BT_GUARD_DIR=/b/g T5_BOOT_ID=/b/boot T5_BT_SETTLE=%d; t5_bt_guard && t5_bt_guard_set; echo rc=$?; '
                  '[ -e /b/g/bluetooth-loading ] && echo marked; wait; [ -e /b/g/bluetooth-loading ] || echo cleared'
                  % (setup or ':', disk, settle))[1]

    def test_the_guard_marks_the_start_and_clears_once_it_settled(self):
        out = self.guard(settle=20)
        self.assertIn('rc=0', out)
        self.assertIn('marked', out)
        self.assertIn('cleared', out)

    def test_a_stuck_start_logo_is_not_the_daemon(self):
        # Process 7 is the logo's program. Alone it never settles (the 50th look ends the wait); beside a daemon it is skipped.
        look = ('cat() { case "$1" in /proc/7/comm) echo boot-mark;; *) command cat "$@";; esac; }; '
                'pidof() { echo %s; }; n=0; sleep() { n=$((n+1)); [ $n -lt 50 ] || { echo gave up; exit 0; }; }')
        for pids, want in (('7', 'gave up'), ('9 7', 'cleared')):
            out = sh('rm -rf /b/g; mkdir -p /b/g; : > /b/g/bluetooth-loading; log() { echo "log: $*"; }; . /src/techo5-lib.sh; '
                     'sync() { :; }; %s; T5_BT_SETTLE=20; (t5_bt_guard_clear /b/g/bluetooth-loading) 2>&1; '
                     '[ -e /b/g/bluetooth-loading ] || echo cleared' % (look % pids))[1]
            self.assertIn(want, out, pids)
            self.assertEqual('cleared' in out, pids != '7', out)

    def test_a_marker_from_an_earlier_start_means_no_bluetooth_this_time(self):
        out = self.guard('echo earlier > /b/g/bluetooth-loading', settle=20)
        self.assertIn('rc=1', out)
        self.assertIn('goes without it', out)
        self.assertIn('cleared', out)

    def test_no_bluetooth_without_a_marker_that_lasts(self):
        for kw in ({'disk': 'tmpfs'}, {'setup': 'rmdir /b/g'}):
            self.assertIn('rc=1', self.guard(**kw), kw)

    def test_no_marker_until_a_module_is_about_to_load(self):
        # t5_bt_up itself, as boot.sh calls it: nothing on userdata from a unit that has no wlan0 or lacks a module.
        def up(modules='bluetooth hci_vhci rfcomm', wlan='true'):
            return sh('rm -rf /b; mkdir -p /b/g /b/m/extra /b/run; echo this > /b/boot; : > /b/loaded; : > /b/drv.ko; '
                      'for m in %s; do : > /b/m/extra/$m.ko; done; log() { echo "log: $*"; }; . /src/techo5-lib.sh; '
                      't5_tmp() { echo /b/run; }; t5_private_logs() { :; }; mdev() { :; }; ip() { %s; }; '
                      't5_bt_guard_clear() { :; }; df() { printf "h\\n/dev/x 1 1 1 1%% /\\n"; }; '
                      'insmod() { echo "insmod ${1##*/} with $(cat /b/g/bluetooth-loading 2>&1)"; return 1; }; '
                      'BT_STACK=modules BT_WIFI_WAIT=0 T5_VHCI=/b/vhci T5_MODULES=/b/m T5_PROC_MODULES=/b/loaded; '
                      'T5_SYS_BT=/b/bt T5_BT_GUARD_DIR=/b/g T5_BOOT_ID=/b/boot; t5_bt_up /b/drv.ko /b/run; echo rc=$?; '
                      'echo "files:" $(ls /b/g)' % (modules, wlan))[1]
        for kw in ({'modules': 'bluetooth hci_vhci'}, {'wlan': 'false'}):
            out = up(**kw)
            self.assertNotIn('insmod bluetooth.ko with', out, kw)
            self.assertTrue(out.endswith('rc=1\nfiles:\n'), (kw, out))
        out = up()
        self.assertIn('insmod bluetooth.ko with this\n', out)
        self.assertIn('files: bluetooth-loading', out)

    def test_a_restart_on_purpose_takes_this_starts_marker_off(self):
        # shutdown.sh up to where it stops everything else, with the marker as its first sync finds it.
        def down(marker, daemon=True):
            return sh('m=/data/techo5-linux/bluetooth-loading; mkdir -p /data/techo5-linux; rm -f $m /tmp/techo5; %s; %s; '
                      'pidof() { [ -e /tmp/techo5 ] && echo 7; }; kill() { rm /tmp/techo5; }; killall() { :; }; '
                      'sync() { if [ -e $m ]; then echo kept; else echo gone; fi; }; '
                      'sed "/^sync$/q" /src/shutdown.sh > /tmp/down.sh; PATH_=$PATH; . /tmp/down.sh; PATH=$PATH_; '
                      'rm -rf /data/techo5-linux' % (marker, ': > /tmp/techo5' if daemon else ':'))[1].strip()
        ours = 'cat /proc/sys/kernel/random/boot_id > $m'
        self.assertEqual(down(ours), 'gone')
        self.assertEqual(down(ours, daemon=False), 'kept')
        self.assertEqual(down('echo earlier > $m'), 'kept')
        self.assertEqual(down(': > $m'), 'kept')

    def test_the_address_from_wifi(self):
        for wifi, want in (('00:0c:43:26:60:1f', '020c4326601f'), ('a4:12:00:00:00:01', 'a61200000001'),
                           ('02:00:00:00:00:01', '000000000001'), ('00:00:00:00:00:00', ''), ('junk', '')):
            put('/b/net/wlan0/address', (wifi + '\n').encode())
            out = sh('. /src/techo5-lib.sh; T5_SYS_NET=/b/net t5_bt_wifi_addr')[1]
            self.assertEqual(out.strip(), want, wifi)


class CommandLine(unittest.TestCase):
    """techo5-lib.sh's t5_ab_slot and t5_boot_layer (the inits' and boot.sh's switch), t5_watchdog, and
    boot.sh's on_trial."""

    def lib(self, cmdline, call):
        put('/t/cmdline', cmdline.encode() + b'\n')
        return sh('log() { echo "log: $*"; }; . /src/techo5-lib.sh; T5_CMDLINE=/t/cmdline; ' + call)

    def test_ab_slot(self):
        for cmdline, want in (('console=ttyS0 lcm=cronos root=/dev/ram', (1, '')),
                              ('console=ttyS0 ab.slot=b ab.kernel=b watchdog.open_timeout=120', (0, 'b\n')),
                              ('ab.slot=a', (0, 'a\n')),
                              ('ab.kernel=rescue', (1, '')),
                              ('ab.slot=c xab.slot=a', (1, ''))):
            self.assertEqual(self.lib(cmdline, 't5_ab_slot'), want, cmdline)

    def test_boot_layer(self):
        for cmdline, want in (('console=ttyS0 lcm=cronos root=/dev/ram', 1),
                              ('ab.slot=b ab.kernel=b', 0),
                              ('ab.kernel=rescue', 0)):
            self.assertEqual(self.lib(cmdline, 't5_boot_layer')[0], want, cmdline)

    def test_watchdog_without_a_device_does_nothing(self):
        rc, out = self.lib('ab.slot=a', 't5_watchdog; echo rc=$?; pidof watchdog || echo none')
        self.assertEqual(out, 'log: watchdog: no /dev/watchdog\nrc=0\nnone\n')

    def on_trial(self, state, cmdline, rec):
        put('/t/misc', misc(rec))
        put('/store/slots/a.state', state.encode() + b'\n')
        put('/t/cmdline', cmdline.encode() + b'\n')
        rc, out = sh('''mkdir -p /t/bin; cp /src/bootctl /t/bin/bootctl; chmod 755 /t/bin/bootctl
            export PATH=/t/bin:$PATH BOOTCTL_MISC=/t/misc BOOTCTL_CMDLINE=/t/cmdline BOOTCTL_CONF=/nonexistent
            log() { :; }; . /src/techo5-lib.sh; T5_CMDLINE=/t/cmdline
            eval "$(sed -n '/^on_trial() {/,/^}/p' /src/boot.sh)"
            on_trial a''')
        return rc

    def test_on_trial(self):
        good = record((15, 3, 1), (14, 0, 1))
        trial = record((15, 2, 0), (14, 0, 1))
        self.assertEqual(self.on_trial('trial 2', 'root=/dev/ram', None), 0)
        self.assertEqual(self.on_trial('good', 'root=/dev/ram', None), 1, 'without the boot layer: as before')
        self.assertEqual(self.on_trial('good', 'root=/dev/ram', trial), 1, 'not booted by the boot layer')
        self.assertEqual(self.on_trial('good', 'ab.slot=a ab.kernel=a', trial), 0)
        self.assertEqual(self.on_trial('good', 'ab.slot=a ab.kernel=a', good), 1)

    def test_on_trial_on_systemd_boot(self):
        """boot.sh's check, unchanged, on a board with no store whose bootctl reads systemd-boot's entries."""
        def check(cmdline, entry):
            put('/t/cmdline', cmdline.encode() + b'\n')
            rc, out = sh('''rm -rf /t/esp /store/slots/a.state; mkdir -p /t/esp/loader/entries /t/bin
                printf 'default slot-b.conf\\npreferred slot-a.conf\\n' > /t/esp/loader/loader.conf
                : > /t/esp/loader/entries/{e}; : > /t/esp/loader/entries/slot-b.conf
                cp /src/bootctl /t/bin/bootctl; chmod 755 /t/bin/bootctl
                export PATH=/t/bin:$PATH BOOTCTL_ESP=/t/esp BOOTCTL_CMDLINE=/t/cmdline BOOTCTL_CONF=/nonexistent
                log() {{ :; }}; . /src/techo5-lib.sh; T5_CMDLINE=/t/cmdline
                eval "$(sed -n '/^on_trial() {{/,/^}}/p' /src/boot.sh)"
                on_trial a'''.format(e=entry))
            return rc
        self.assertEqual(check('ab.slot=a ab.kernel=a', 'slot-a+2-1.conf'), 0)
        self.assertEqual(check('ab.slot=a ab.kernel=a', 'slot-a.conf'), 1)
        self.assertEqual(check('root=PARTUUID=x', 'slot-a+2-1.conf'), 1, 'not booted by the boot layer')

    def test_the_scripts_parse_under_busybox(self):
        for f in ('bootctl', 'slotctl', 'techo5-lib.sh', 'boot.sh'):
            self.assertEqual(sh('sh -n /src/' + f), (0, ''), f)
        for f in ('init', os.path.join('athena', 'init'), os.path.join('skylight', 'init'), os.path.join('thinksmart', 'init')):
            with open(os.path.join(LINUX, f), 'rb') as fh:
                put('/src/init.check', fh.read().replace(b'\r\n', b'\n'))
            self.assertEqual(sh('sh -n /src/init.check'), (0, ''), f)


class WifiConf(unittest.TestCase):
    """techo5-lib.sh's t5_wifi_conf and t5_wifi_from_store."""

    STORE = ('<WifiConfigStoreData><NetworkList>'
             '<Network><WifiConfiguration>'
             '<string name="ConfigKey">&quot;Cafe&quot;WPA_EAP</string>'
             '<string name="SSID">&quot;Cafe&quot;</string>'
             '</WifiConfiguration></Network>'
             '<Network><WifiConfiguration>'
             '<string name="ConfigKey">&quot;Hidden&quot;WPA_PSK</string>'
             '<string name="SSID">&quot;Hidden&quot;</string>'
             '<string name="PreSharedKey">&quot;hunter2hunter&quot;</string>'
             '</WifiConfiguration></Network>'
             '<Network><WifiConfiguration>'
             '<string name="ConfigKey">&quot;Open&quot;NONE</string>'
             '<string name="SSID">&quot;Open&quot;</string>'
             '</WifiConfiguration></Network>'
             '</NetworkList></WifiConfigStoreData>')
    ONLY_EAP = ('<WifiConfigStoreData><NetworkList><Network><WifiConfiguration>'
                '<string name="ConfigKey">&quot;Cafe&quot;WPA_EAP</string>'
                '<string name="SSID">&quot;Cafe&quot;</string>'
                '</WifiConfiguration></Network></NetworkList></WifiConfigStoreData>')

    def conf(self, store, existing=None):
        sh('rm -rf /w; mkdir -p /w')
        put('/w/store.xml', store.encode())
        if existing is not None:
            put('/w/out/wpa.conf', existing.encode())
        rc, out = sh('log() { echo "log: $*"; }; . /src/techo5-lib.sh; WIFI_STORES=/w/store.xml; '
                     't5_wifi_conf /w/out/wpa.conf; echo rc=$?; ls /w/out')
        return rc, out

    def test_every_network_probes_for_its_name(self):
        self.conf(self.STORE)
        text = get('/w/out/wpa.conf').decode()
        self.assertEqual(text.count('network={'), 2)
        self.assertEqual(text.count('\tscan_ssid=1\n'), 2)

    def test_a_store_with_nothing_joinable_still_leaves_a_configuration(self):
        rc, out = self.conf(self.ONLY_EAP)
        self.assertIn('rc=1', out)
        self.assertEqual(get('/w/out/wpa.conf'), b'ctrl_interface=/run/wpa\nupdate_config=0\n')
        self.assertNotIn('wpa.conf.tmp', out)

    def test_nothing_joinable_leaves_an_existing_configuration_alone(self):
        self.conf(self.ONLY_EAP, existing='ctrl_interface=/run/wpa\nupdate_config=0\n# mine\n')
        self.assertIn(b'# mine', get('/w/out/wpa.conf'))


# ------------------------------------------------------------------------------------------ the watchdog hand-over

# A stand-in for the daemon: notes what it finds as it starts (busybox's watchdog daemons still running, the
# last byte written to the watchdog), opens the watchdog unless FAKE_OPENS is empty, and stays (`run` only).
FAKE_DAEMON = b"""#!/bin/sh
[ "$1" = run ] || { echo "techo5 test"; exit 0; }
echo $$ > /t/fake.pid
. /lib/techo5-lib.sh
echo "busybox=$(t5_wdog_busybox | tr '\\n' ' ')" > /t/fake.seen
echo "last=$(tail -c 1 /t/wd | od -An -c | tr -d ' ')" >> /t/fake.seen
[ -n "$FAKE_OPENS" ] && exec 3>>/t/wd
exec sleep 600
"""


class WifiGuard(unittest.TestCase):
    """boot.sh's Wi-Fi guard: a chip reset stuck in the kernel. The stuck write is a FIFO nothing reads, standing
    in for the SDIO host's unbind. reboot, sync, dmesg and rmmod are stand-ins."""

    # A fake board and clock. Each sleep of 60 is a minute of the fake uptime, up to END.
    BOARD = r"""
        rm -rf /t /run/techo5; mkdir -p /t/proc/42 /t/drv/11250000.mmc /run/techo5; cd /t
        echo techo5 > /t/proc/42/comm; echo '1000.0 0.0' > /t/proc/uptime
        printf 'network={\n}\n' > /t/wpa_supplicant.conf
        mkfifo /t/drv/unbind; : > /t/drv/bind
        LOGDIR=/t; T5_RUN=/run/techo5; T5_KERNEL_BUILD=/t/kernel-build; echo 7 > $T5_KERNEL_BUILD
        uname() { echo '#7 SMP PREEMPT 2026'; }
        WIFI_GUARD=1; WIFI_SDIO_HOST=/t/drv/11250000.mmc; WIFI_MODULE=/t/mt76x8_wlan.ko
        . /src/techo5-lib.sh
        log() { echo "$*" >> /t/log; }
        reboot() { echo "reboot $* at $(now)" >> /t/reboots; exit 0; }
        sync() { :; }; dmesg() { echo 'made-up kernel log'; }; rmmod() { :; }
        now() { cut -d. -f1 /t/proc/uptime; }
        sleep() {
            [ "$1" != 10 ] || [ -n "${HUNG:-}" ] || wait  # the guard's writes, done before the restart
            [ "$1" = 60 ] || return 0
            t=$(($(now)+60)); [ $t -le ${END:-4000} ] || exit 0
            echo "$t.0 0.0" > /t/proc/uptime
        }
        sed 's,/proc/,/t/proc/,g; s,/usr/local/sbin/techo5-net,/t/none,g' /src/boot.sh > /t/boot.sh
        eval "$(sed -n '/^BUSY_LIMIT=/p; /^t5_busy() {/,/^}/p' /t/boot.sh)"
        sed -n '/^# --- Wi-Fi guard/,/^) &$/p' /t/boot.sh | sed 's/^) &$/)/' > /t/guard.sh
        sed -n '/^# --- Network keeper/,/^) &$/p' /t/boot.sh | sed 's/^) &$/)/' > /t/keeper.sh
    """

    def run_it(self, script):
        rc, out = sh(self.BOARD + script)
        self.assertEqual(rc, 0, out)
        return out

    def test_a_reset_stuck_in_the_kernel_is_still_restarted(self):
        out = self.run_it(r"""
            rm -rf /data/techo5-linux/wifi-fail
            t5_wifi_joined() { return 1; }; t5_ip() { :; }; t5_ipv6_only() { return 1; }
            t5_wifi_up() { t5_wifi_reset "$1"; }; pidof() { return 1; }; killall() { :; }
            . /t/keeper.sh >/dev/null 2>&1 &
            k=$!
            n=0; while [ ! -e /data/techo5-linux/wifi-fail/.count ] && [ $n -lt 50 ]; do /bin/sleep 0.1; n=$((n+1)); done
            /bin/sleep 0.5
            echo "stuck_at=$(now) beat=$(cat /run/techo5/keeper-beat)"
            . /t/guard.sh
            echo "keeper_alive=$(kill -0 $k && echo 1)"
            cat /t/reboots /t/restart-reason /t/wifi-fail/stuck.txt /t/log
            kill -9 $k
        """)
        self.assertIn('stuck_at=1060 beat=1000\n', out)
        self.assertIn('keeper_alive=1\n', out)
        self.assertIn('reboot -n -f at 1900\nrecovery\nmade-up kernel log\n', out)
        self.assertIn('wifi: the network keeper has been stuck for 15 min; forcing a restart\n', out)

    def test_a_write_that_hangs_does_not_hold_the_restart(self):
        out = self.run_it(r"""
            HUNG=1; mkfifo /t/restart-reason
            echo 1000 > /run/techo5/keeper-beat
            . /t/guard.sh
            cat /t/reboots; cat /t/restart-reason
        """)
        self.assertEqual(out, 'reboot -n -f at 1900\nrecovery\n')

    def test_only_a_kernel_whose_watchdog_ends_a_hung_restart(self):
        have = [b for b in sorted(os.listdir(LINUX))
                if os.path.exists(os.path.join(LINUX, b, 'overlay', 'etc', 'techo5', 'device.conf'))
                and re.search(r'^WIFI_GUARD=1$', open(os.path.join(LINUX, b, 'overlay', 'etc', 'techo5', 'device.conf'),
                                                      encoding='utf-8').read(), re.M)]
        self.assertEqual(have, ['checkers618', 'cronos618', 'crown618'])  # another only once its released kernel has patch 0080

    def guard(self, setup, beat='echo 1000 > /run/techo5/keeper-beat'):
        return self.run_it(r"""
            %s
            %s
            . /t/guard.sh
            cat /t/reboots 2>/dev/null; true
        """ % (beat, setup))

    def test_the_keepers_rules_hold(self):
        self.assertEqual(self.guard(':'), 'reboot -n -f at 1900\n')
        for why, setup in (
                ('a network is being chosen', ': > /run/techo5/wifi-setup'),
                ('quiet hours', ': > /run/techo5/wifi-quiet'),
                ('no saved network', ': > /t/wpa_supplicant.conf'),
                ('a driver reload', 'mkdir /run/techo5/wifi-reload.lock; '
                                    'echo "$$ $(cut -d. -f1 /proc/uptime)" > /run/techo5/wifi-reload.lock/owner'),
                ('a ringing alarm', 't5_busy() { return 0; }'),
                ('a kernel on trial', 'KERNEL_UPDATE=1; grep() { case "$*" in *kernel/state*) return 0;; esac; '
                                      'command grep "$@"; }')):
            self.assertEqual(self.guard(setup), '', why)

    def test_the_boots_join_is_ended_on_a_trial_and_with_no_saved_network(self):
        boot = 'echo "1000 boot" > /run/techo5/keeper-beat'
        trial = 'KERNEL_UPDATE=1; grep() { case "$*" in *kernel/state*) return 0;; esac; command grep "$@"; }'
        for setup in (trial, ': > /t/wpa_supplicant.conf'):
            self.assertEqual(self.guard(setup, beat=boot), 'reboot -n -f at 1900\n', setup)
        self.assertEqual(self.guard(': > /run/techo5/wifi-setup', beat=boot), '')

    def test_quiet_hours_do_not_count_as_busy(self):
        # Busy from the start, quiet from 2000 to 9000: the two hours of busy start again after it.
        self.assertEqual(self.guard(
            'END=20000; sleep() { [ "$1" = 60 ] || return 0; t=$(($(now)+60)); [ $t -le $END ] || exit 0; '
            'echo "$t.0 0.0" > /t/proc/uptime; printf "pid 42\\nat %s\\nmusic\\n" $t > /run/techo5/busy; '
            'if [ $t -ge 2000 ] && [ $t -le 9000 ]; then : > /run/techo5/wifi-quiet; '
            'else rm -f /run/techo5/wifi-quiet; fi; }'), 'reboot -n -f at 16240\n')

    def test_busy_is_the_daemons_marker(self):
        busy = ('sleep() { [ "$1" = 60 ] || return 0; t=$(($(now)+60)); [ $t -le 4000 ] || exit 0; '
                'echo "$t.0 0.0" > /t/proc/uptime; '
                '[ $t -ge 2500 ] || printf "pid 42\\nat %s\\nring\\n" $t > /run/techo5/busy; }')
        self.assertEqual(self.guard(busy), 'reboot -n -f at 2560\n')

    def test_no_beat_a_fresh_beat_or_another_board(self):
        self.assertEqual(self.guard(':', beat=':'), '')
        for beat in ('echo', 'echo x', 'echo 10x boot'):
            self.assertEqual(self.guard(':', beat=beat + ' > /run/techo5/keeper-beat'), '', beat)
        self.assertEqual(self.guard('sleep() { t=$(($(now)+60)); [ $t -le 4000 ] || exit 0; '
                                    'echo "$t.0 0.0" > /t/proc/uptime; echo $t > /run/techo5/keeper-beat; }'), '')
        for other in ('WIFI_GUARD=', 'WIFI_SDIO_HOST=', 'WIFI_SDIO_HOST=/t/none', 'WIFI_MODULE=builtin',
                      "uname() { echo '#71 SMP PREEMPT 2026'; }", 'rm $T5_KERNEL_BUILD', ': > $T5_KERNEL_BUILD'):
            self.assertEqual(self.guard(other), '', other)

    def test_the_boots_own_join_is_covered(self):
        with open(os.path.join(LINUX, 'rootfs', 'etc', 'techo5', 'boot.sh')) as f:
            s = f.read()
        join = s.index('\nt5_wifi_up $WIFI_MODULE $LOGDIR/wpa_supplicant.conf\n')
        for before in ('\n# --- Wi-Fi guard', '\necho "$(cut -d. -f1 /proc/uptime) boot" > /run/techo5/keeper-beat\n'):
            self.assertLess(s.index(before), join + 1, before)
        self.assertLess(join, s.index('\nrm -f /run/techo5/keeper-beat\n'))

    def test_the_boots_bluetooth_is_covered(self):
        # As boot.sh has it, with a driver that sticks in the kernel, then with one that loads.
        with open(os.path.join(LINUX, 'rootfs', 'etc', 'techo5', 'boot.sh')) as f:
            s = f.read()
        self.assertLess(s.index('\nt5_wifi_up $WIFI_MODULE'), s.index('\n# --- Bluetooth'))
        bt = r"""
            sed -n '/^# --- Bluetooth/,/^# --- Network keeper/p' /t/boot.sh > /t/bt.sh
            BT_MODULE=modules; t5_bt_up() { %s; }
            %s
            . /t/guard.sh
            [ -z "$p" ] || kill -9 $p
            cat /t/reboots /t/log 2>/dev/null; ls /run/techo5; true
        """
        out = self.run_it(bt % ('echo > /t/stuck', """mkfifo /t/stuck; . /t/bt.sh >/dev/null 2>&1 &
            p=$!; n=0; while [ ! -s /run/techo5/keeper-beat ] && [ $n -lt 50 ]; do /bin/sleep 0.1; n=$((n+1)); done"""))
        self.assertIn('reboot -n -f at 1900\n', out)
        self.assertIn('or the start of Wi-Fi or Bluetooth, has been stuck for 15 min', out)
        out = self.run_it(bt % (':', 'p=; . /t/bt.sh'))
        self.assertNotIn('reboot', out)
        self.assertNotIn('keeper-beat', out)

    def test_the_views_early_bluetooth_leaves_the_beat_alone(self):
        # BT_EARLY runs beside the keeper, whose beat it must not write or remove.
        out = self.run_it(r"""
            sed -n '/^# --- Bluetooth/,/^# --- Network keeper/p' /t/boot.sh > /t/bt.sh
            BT_EARLY=1; BT_MODULE=modules
            t5_bt_early() { echo "early $* beat=$(cat /run/techo5/keeper-beat 2>/dev/null)"; }
            t5_bt_up() { echo waited; }
            rm -f /run/techo5/keeper-beat; . /t/bt.sh; ls /run/techo5
            echo 1000 > /run/techo5/keeper-beat; . /t/bt.sh; echo "after=$(cat /run/techo5/keeper-beat)"
        """)
        self.assertEqual(out, 'early modules /var/log beat=\nearly modules /var/log beat=1000\nafter=1000\n')

    def keeper(self, setup):
        return self.run_it(r"""
            END=2500
            t5_wifi_joined() { return 1; }; t5_ip() { :; }; t5_ipv6_only() { return 1; }
            t5_wifi_up() { :; }; pidof() { return 1; }; killall() { :; }
            %s
            . /t/keeper.sh
            echo "beat=$(cat /run/techo5/keeper-beat) now=$(now)"
            cat /t/reboots 2>/dev/null; true
        """ % setup)

    def test_the_keeper_reboots_as_before(self):
        self.assertIn('reboot  at 1900\n', self.keeper(':'))

    def test_a_reboot_that_stalls_leaves_the_beat_to_age(self):
        out = self.keeper('reboot() { echo asked >> /t/reboots; }')
        self.assertIn('beat=1840 now=2500\n', out)  # the round that asked was its last

class WatchdogHandover(unittest.TestCase):
    """techo5-run and techo5-lib.sh's t5_wdog_*: on the 6.18 roots (WATCHDOG_HANDOVER=1) busybox's watchdog
    daemon is stopped right before the daemon is exec'd and comes back whenever nobody holds the device. The
    watchdog is a plain file here (/t/wd): busybox's daemon writes 'V' on opening, a NUL per feed and a 'V' as it
    stops on SIGTERM."""

    @classmethod
    def setUpClass(cls):
        with open(os.path.join(LINUX, 'rootfs', 'usr', 'local', 'sbin', 'techo5-run'), 'rb') as f:
            put('/usr/local/sbin/techo5-run', f.read().replace(b'\r\n', b'\n'))
        put('/usr/local/bin/techo5', FAKE_DAEMON)
        rc, out = sh('cp /src/techo5-lib.sh /lib/techo5-lib.sh && chmod 755 /usr/local/sbin/techo5-run '
                     '/usr/local/bin/techo5 && mkdir -p /data/techo5-linux /data/misc /t')
        assert rc == 0, out

    def tearDown(self):
        self.stop_all()
        sh('rm -f /etc/techo5/device.conf /run/techo5/hold /run/techo5/run-started /t/fake.pid /t/fake.seen '
           '/data/techo5-linux/techo5.log')

    def stop_all(self):
        # the stand-in, its sleep, techo5-run if it never exec'd, and busybox's daemons (by pid, never by pattern)
        sh('. /lib/techo5-lib.sh; T5_WDOG_DEV=/t/wd; '
           'for p in $(cat /t/fake.pid 2>/dev/null) $(cat /t/run.pid 2>/dev/null); do '
           '  for c in $(cat /proc/$p/task/*/children 2>/dev/null); do kill -9 $c; done; kill -9 $p; done; '
           'kill -9 $(t5_wdog_busybox) 2>/dev/null; rm -f /t/run.pid; true')

    def run_it(self, conf, wait, opens=True):
        """busybox's watchdog started as the release init does, then techo5-run; the state after wait seconds."""
        sh('mkdir -p /etc/techo5 /run/techo5 && : > /t/wd')
        put('/etc/techo5/device.conf', conf.encode())
        rc, out = sh(
            'busybox watchdog -T 31 -t 5 /t/wd; sleep 0.3\n'
            'T5_WDOG_DEV=/t/wd T5_WDOG_GRACE=1 FAKE_OPENS=%s /usr/local/sbin/techo5-run </dev/null >/dev/null 2>&1 &\n'
            'echo $! > /t/run.pid\n'
            'sleep %s\n'
            '. /lib/techo5-lib.sh; T5_WDOG_DEV=/t/wd\n'
            'cat /t/fake.seen 2>/dev/null\n'
            'echo "busybox_now=$(t5_wdog_busybox | wc -l)"\n'
            'echo "holders=$(t5_wdog_holders | tr \'\\n\' \' \')"\n'
            'echo "fake=$(cat /t/fake.pid 2>/dev/null)"\n' % ('1' if opens else '', wait))
        self.assertEqual(rc, 0, out)
        return dict(l.split('=', 1) for l in out.splitlines() if '=' in l)

    def log(self):
        return get('/data/techo5-linux/techo5.log').decode()

    def test_busybox_is_stopped_right_before_the_daemon_starts(self):
        st = self.run_it('T5_BOARD=rook618\nWATCHDOG_HANDOVER=1\n', 2.5)
        self.assertEqual(st['busybox'].strip(), '', 'busybox still fed it as the daemon started')
        self.assertEqual(st['last'], 'V', "busybox's daemon closed without the magic 'V'")
        self.assertEqual(st['busybox_now'], '0', 'the guard came back although the daemon held it')
        self.assertEqual(st['holders'].split(), [st['fake']])
        log = self.log()
        self.assertLess(log.index('techo5-run: starting'), log.index("busybox's daemon stopped"))
        self.assertNotIn('feeds it again', log)

    def test_a_daemon_that_never_opens_it_gets_busybox_back(self):
        st = self.run_it('T5_BOARD=cronos618\nWATCHDOG_HANDOVER=1\n', 3, opens=False)
        self.assertEqual(st['busybox'].strip(), '')
        self.assertEqual(st['busybox_now'], '1', 'nobody guards the board')
        self.assertEqual(len(st['holders'].split()), 1)
        self.assertNotEqual(st['holders'].split(), [st['fake']])
        self.assertIn("nobody held it; busybox's daemon feeds it again", self.log())

    def test_a_restart_with_nobody_holding_it_is_guarded_while_it_waits(self):
        # after a crash or a stop on purpose: no busybox daemon, nobody holds it, and the daemon is held back
        sh('mkdir -p /etc/techo5 /run/techo5 && : > /t/wd && : > /run/techo5/hold')
        put('/etc/techo5/device.conf', b'T5_BOARD=rook618\nWATCHDOG_HANDOVER=1\n')
        rc, out = sh(
            'T5_WDOG_DEV=/t/wd T5_WDOG_GRACE=1 FAKE_OPENS=1 /usr/local/sbin/techo5-run </dev/null >/dev/null 2>&1 &\n'
            'echo $! > /t/run.pid; sleep 1\n'
            '. /lib/techo5-lib.sh; T5_WDOG_DEV=/t/wd\n'
            'echo "held=$(t5_wdog_busybox | wc -l) fake=$(cat /t/fake.pid 2>/dev/null)"\n'
            'rm /run/techo5/hold; sleep 7\n'
            'cat /t/fake.seen; echo "holders=$(t5_wdog_holders | tr \'\\n\' \' \')fake=$(cat /t/fake.pid)"\n')
        self.assertEqual(rc, 0, out)
        self.assertIn('held=1 fake=\n', out, 'not guarded while held back')
        self.assertIn('busybox=\nlast=V\n', out)
        fake = out.rsplit('fake=', 1)[1].strip()
        self.assertIn('holders=%s fake=' % fake, out)

    def test_other_boards_are_untouched(self):
        for conf in ('', 'T5_BOARD=skylight\nKERNEL_UPDATE=1\n', 'T5_BOARD=rook618\nWATCHDOG_HANDOVER=0\n'):
            with self.subTest(conf=conf):
                st = self.run_it(conf, 2.5)
                self.assertNotEqual(st['busybox'].strip(), '', 'busybox was stopped')
                self.assertEqual(st['last'], '\\0')
                self.assertEqual(st['busybox_now'], '1')
                self.assertNotIn('watchdog', self.log())
                self.tearDown()

    def test_only_the_618_pair_roots_hand_it_over(self):
        have = set()
        for root, _, files in os.walk(LINUX):
            if 'device.conf' in files:
                with open(os.path.join(root, 'device.conf')) as f:
                    if 'WATCHDOG_HANDOVER=1\n' in f.read():
                        have.add(os.path.relpath(root, LINUX).split(os.sep)[0])
        self.assertEqual(have, {'cronos618', 'checkers618', 'crown618', 'rook618'})

    def test_the_hand_over_is_the_last_step_before_the_exec(self):
        with open(os.path.join(LINUX, 'rootfs', 'usr', 'local', 'sbin', 'techo5-run')) as f:
            lines = [l.strip() for l in f.read().splitlines() if l.strip() and not l.strip().startswith('#')]
        self.assertEqual(lines[-5:], ['if [ -n "$WDOG" ]; then', 't5_wdog_handover',
                                      't5_wdog_guard_later "${T5_WDOG_GRACE:-30}" "$$"', 'fi',
                                      'exec /usr/local/bin/techo5 run >> $LOG 2>&1'])

if __name__ == '__main__':
    unittest.main()
