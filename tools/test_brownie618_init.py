"""Host tests for the Echo Dot 4 (brownie) 6.18 ramdisk init's image-slot checks (INSTALLER-618 6.2, 10.2). They use
slotctl from techo5-dot (set TECHO5_SLOTCTL); without it they are skipped. Everything runs against fake stores in a
temporary directory; mount, ubiblock and losetup are PATH fakes that only log. Nothing here mounts anything.
Run: python3 -m unittest tools/test_brownie618_boot.py"""
import hashlib
import os
import shutil
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
KERNEL = os.path.join(HERE, 'linux', 'mt8512', 'kernel')
SLOTCTL = os.environ.get('TECHO5_SLOTCTL', '')
INIT = os.path.join(KERNEL, 'initramfs', 'init-brownie')
CONFIG = os.path.join(KERNEL, 'mt8512.config')
TXN = 'u1'


def other(s):
    return 'b' if s == 'a' else 'a'


def image(slot, seed=''):
    return b'hsqs' + (slot + seed).encode() * 64


def sha(data):
    return hashlib.sha256(data).hexdigest()


class Env:
    """A fake image-mode store. Slot a's image is slots/a.img, slot b's is the file named by SLOT_B_DEV."""

    def __init__(self, tmp):
        self.tmp = tmp
        self.store = os.path.join(tmp, 'store')
        self.snap = os.path.join(tmp, 'snap')
        self.fakes = os.path.join(tmp, 'fakes')
        self.bdev = os.path.join(tmp, 'bdev')
        self.slotfile = os.path.join(tmp, 'slot')
        self.abi = os.path.join(tmp, 'abi')
        for d in (self.store + '/slots', self.snap, self.fakes):
            os.makedirs(d)
        open(os.path.join(self.store, '.techo5-store'), 'w').close()
        self.put('slot-volumes-618', 'system_b')
        open(self.abi, 'w').write('T5_KERNEL_ABI=5\n')
        with open(os.path.join(self.fakes, 'sync'), 'w') as f:
            f.write('#!/bin/sh\nn=$(cat "$T5_SNAP/n" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$T5_SNAP/n"\n'
                    'cp -a "$T5_STORE" "$T5_SNAP/s$n"\n')
        os.chmod(os.path.join(self.fakes, 'sync'), 0o755)
        self.booted('b')

    def env(self, snap=False):
        e = dict(os.environ, SLOT_FILE=self.slotfile, SLOT_B_DEV=self.bdev, ABI_FILE=self.abi,
                 T5_STORE=self.store, T5_SNAP=self.snap)
        if snap:
            e['PATH'] = self.fakes + ':' + e['PATH']
        return e

    def put(self, name, text):
        p = os.path.join(self.store, name)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        open(p, 'w').write(text + '\n')

    def get(self, name):
        try:
            return open(os.path.join(self.store, name)).read().strip()
        except OSError:
            return None

    def booted(self, s):
        open(self.slotfile, 'w').write(s + '\n')

    def write_image(self, slot, data):
        p = os.path.join(self.store, 'slots', 'a.img') if slot == 'a' else self.bdev
        with open(p, 'wb') as f:
            f.write(data)
            if slot == 'b':
                f.write(b'STALE' * 20)  # the volume's tail past the image is stale bytes, never hashed

    def write_meta(self, slot, data, **kw):
        kw = dict(dict(release='r1', key='arm64-brownie618', min_kernel_abi='1', image_sha256=sha(data),
                       image_size=str(len(data)), installed_at='1'), **kw)
        self.put('slots/%s.meta' % slot, '\n'.join('%s=%s' % kv for kv in kw.items() if kv[1] is not None))

    def slot(self, slot, state, seed='', **meta):
        data = image(slot, seed)
        self.write_image(slot, data)
        self.write_meta(slot, data, **meta)
        if state is not None:
            self.put('slots/%s.state' % slot, state)
        return data

    def txn(self, slot, stage, data, tid=TXN):
        self.put('update-618/txn', 'id=%s\nslot=%s\ndigest=%s\nsize=%d\nstage=%s' % (tid, slot, sha(data), len(data), stage))

    def dump(self):
        out = {}
        for root, _, files in os.walk(self.store):
            for f in files:
                p = os.path.join(root, f)
                out[os.path.relpath(p, self.store)] = open(p, 'rb').read()
        return out

    def ctl(self, *args, snap=False):
        return subprocess.run(['sh', SLOTCTL, '-s', self.store, *args], env=self.env(snap), capture_output=True, text=True)

    def snapshots(self):
        n = int(open(os.path.join(self.snap, 'n')).read()) if os.path.exists(os.path.join(self.snap, 'n')) else 0
        return [os.path.join(self.snap, 's%d' % i) for i in range(1, n + 1)]

    def clear_snaps(self):
        shutil.rmtree(self.snap)
        os.makedirs(self.snap)


def read_dir(path):
    out = {}
    for root, _, files in os.walk(path):
        for f in files:
            p = os.path.join(root, f)
            out[os.path.relpath(p, path)] = open(p, 'rb').read()
    return out


class Base(unittest.TestCase):
    def setUp(self):
        self.d = tempfile.TemporaryDirectory()
        self.addCleanup(self.d.cleanup)
        self.e = Env(self.d.name)


@unittest.skipUnless(os.path.exists(SLOTCTL), 'slotctl (techo5-dot) not found; set TECHO5_SLOTCTL')
class InitImage(Base):
    """The init's image-slot functions (the region between the t5-image-slots markers), with PATH fakes for the
    commands that would mount or attach anything; the fakes only log."""

    def setUp(self):
        super().setUp()
        e = self.e
        text = open(INIT).read()
        region = text[text.index('# --- t5-image-slots begin'):text.index('# --- t5-return end')]
        self.region = os.path.join(self.d.name, 'region.sh')
        open(self.region, 'w').write(region)
        self.log = os.path.join(self.d.name, 'calls.log')
        for name in ('mount', 'umount', 'ubiblock', 'losetup', 'mdev'):
            p = os.path.join(e.fakes, name)
            open(p, 'w').write('#!/bin/sh\necho "%s $*" >> "%s"\nexit 0\n' % (name, self.log))
            os.chmod(p, 0o755)
        # like the ramdisk's busybox 1.37 losetup: no --show; `-f` alone prints the next free device
        p = os.path.join(e.fakes, 'losetup')
        open(p, 'w').write('#!/bin/sh\necho "losetup $*" >> "%s"\n'
                           'case "$*" in *--show*) echo "losetup: unrecognized option" >&2; exit 1;; esac\n'
                           '[ "$*" = -f ] && { echo /dev/loop0; exit 0; }\n'
                           '[ "$1" = -r ] && [ "$2" = /dev/loop0 ] && [ -n "$3" ] && exit 0\n'
                           '[ "$1" = -d ] && exit 0\nexit 1\n' % self.log)
        os.chmod(p, 0o755)
        bb = os.path.join(e.fakes, 'bb')
        open(bb, 'w').write('#!/bin/sh\nexec "$@"\n')
        os.chmod(bb, 0o755)
        wrapper = os.path.join(e.fakes, 'slotctl')
        open(wrapper, 'w').write('#!/bin/sh\nexec sh "%s" "$@"\n' % SLOTCTL)
        os.chmod(wrapper, 0o755)
        self.bb = bb

    def sh(self, script, **env):
        e = self.e
        pre = ('BB=%s\nS=%s\nsay() { echo "$*" >> %s.say; }\nrescue() { echo "RESCUE: $1"; exit 77; }\n'
               'volnode() { return 1; }\nSLOTCTL=%s\nKABI_FILE=%s\nTRIES_MAX=5\n. %s\n'
               % (self.bb, e.store, self.log, os.path.join(e.fakes, 'slotctl'), e.abi, self.region))
        full = dict(e.env(snap=False), PATH=e.fakes + ':' + os.environ['PATH'], **env)
        return subprocess.run(['sh', '-c', pre + script], env=full, capture_output=True, text=True)

    def calls(self):
        return open(self.log).read() if os.path.exists(self.log) else ''

    def test_slot_a_attaches_read_only_with_the_plain_busybox_losetup(self):
        self.e.write_image('a', image('a'))
        r = self.sh('image_device a; echo "dev=$IMGDEV loop=$LOOPDEV"')
        self.assertIn('dev=/dev/loop0 loop=/dev/loop0', r.stdout)
        self.assertIn('losetup -r /dev/loop0 %s/slots/a.img' % self.e.store, self.calls())
        self.assertNotIn('--show', open(INIT).read().replace('no --show', ''))

    def block_sh(self, mode):
        # fake t5-ubiattach: --block system_b makes the ubiblock node (mode ok), says it exists (exists: still exit 0), or fails
        d = os.path.join(self.d.name, 'blk')
        os.makedirs(d, exist_ok=True)
        p = os.path.join(self.e.fakes, 'ubiattach')
        open(p, 'w').write('#!/bin/sh\necho "ubiattach $*" >> "%s"\n[ "$1 $2" = "--block system_b" ] || exit 2\n'
                           '[ "%s" = fail ] && exit 5\n[ "%s" = ok ] && : > "%s/ubiblock0_3"\nexit 0\n'
                           % (self.log, mode, mode, d))
        os.chmod(p, 0o755)
        return self.sh('volnode() { echo /dev/ubi0_3; }\nUBIATTACH=%s\nUBIBLK_DIR=%s\nimage_device b; echo "rc=$? dev=[$IMGDEV]"'
                       % (p, d)), d

    def test_slot_b_creates_the_ubiblock_with_t5_ubiattach_and_uses_the_mdev_node(self):
        r, d = self.block_sh('ok')
        self.assertIn('rc=0 dev=[%s/ubiblock0_3]' % d, r.stdout)
        self.assertIn('ubiattach --block system_b', self.calls())

    def test_slot_b_stops_when_the_block_tool_fails_or_the_node_never_appears(self):
        r, _ = self.block_sh('fail')
        self.assertIn('rc=1 dev=[]', r.stdout)
        r, _ = self.block_sh('nonode')
        self.assertIn('rc=1 dev=[]', r.stdout)

    def test_a_failed_attach_leaves_no_loop_device_to_clean_up(self):
        r = self.sh('losetup() { return 1; }\nPATH=/nonexistent:$PATH; BB=false; image_device a; echo "rc=$? loop=[$LOOPDEV]"')
        self.assertIn('loop=[]', r.stdout)

    def test_a_failed_second_losetup_step_leaves_nothing_attached(self):
        # `losetup -f` names a free device, then `losetup -r DEV FILE` fails: no device is attached and none is detached later
        p = os.path.join(self.e.fakes, 'losetup')
        open(p, 'w').write('#!/bin/sh\necho "losetup $*" >> "%s"\n[ "$*" = -f ] && { echo /dev/loop0; exit 0; }\nexit 1\n' % self.log)
        self.e.write_image('a', image('a'))
        r = self.sh('image_device a; echo "rc=$? loop=[$LOOPDEV] dev=[$IMGDEV]"; unmount_slot')
        self.assertIn('rc=1 loop=[] dev=[]', r.stdout)
        self.assertNotIn('losetup -d', self.calls())

    def test_build_writes_the_kernel_abi_into_the_techo5_ramdisk(self):
        # static check: build.sh is not run here
        b = open(os.path.join(os.path.dirname(INIT), '..', 'build.sh')).read()
        self.assertIn('printf \'T5_KERNEL_ABI=%s\\n\' "$T5_KERNEL_ABI" > "$RFT/etc/t5-kernel-abi"', b)
        self.assertLess(b.index('RFT=$WORK/ramdisk-techo5'), b.index('"$RFT/etc/t5-kernel-abi"'))
        self.assertLess(b.index('"$RFT/etc/t5-kernel-abi"'), b.index('cpio_xz "$RFT"'))

    def test_cleanup_unmounts_the_moved_mounts_innermost_first_and_every_failure_cleans_up(self):
        text = open(INIT).read()
        body = text[text.index('unmount_slot() {'):text.index('# mount_slot SLOT')]
        loop = [l for l in body.splitlines() if l.strip().startswith('for _m in')][0]
        self.assertIn('/newroot/.t5/upper /newroot/.t5/lower /newroot /.t5/upper /.t5/lower;', loop)
        self.assertIn('kernel-abi &&\n\t\treturn_tools_list > /newroot/run/techo5/return-tools || { unmount_slot; return 1; }', text)

    def test_marker_absent_present_garbage(self):
        os.remove(os.path.join(self.e.store, 'slot-volumes-618'))
        self.assertNotEqual(self.sh('marker618').returncode, 0)
        self.e.put('slot-volumes-618', 'system_b')
        self.assertEqual(self.sh('marker618').returncode, 0)
        self.e.put('slot-volumes-618', 'system_a')
        self.assertNotEqual(self.sh('marker618').returncode, 0)
        os.remove(os.path.join(self.e.store, 'slot-volumes-618'))
        self.e.put('slot-volumes', 'system_b')   # the old name is never read
        self.assertNotEqual(self.sh('marker618').returncode, 0)

    def test_a_meta_mismatch_is_refused_before_anything_is_mounted(self):
        e = self.e
        e.slot('a', 'trial 2')
        e.slot('b', 'good')
        e.put('active', 'a')
        e.write_image('a', image('a', 'tampered'))      # same size, other bytes: the trial hash catches it
        r = self.sh('mount_slot() { echo MOUNT $1; return 0; }\nchoose_slot a; echo "chosen=$CHOSEN"')
        self.assertIn('chosen=b', r.stdout)             # only the good b may stand in, and a was never mounted
        self.assertNotIn('MOUNT a', r.stdout)
        self.assertEqual(self.calls(), '')
        e.slot('b', 'good', image_sha256='1' * 64)
        e.put('slots/b.state', 'good')
        r = self.sh('mount_slot() { echo MOUNT $1; return 0; }\nchoose_slot a; echo "chosen=$CHOSEN rc=$?"')
        self.assertIn('chosen=b', r.stdout)             # a good slot is checked by size and header, not hashed
        e.write_image('b', b'XXXX' + b'\0' * 50)
        e.put('slots/b.state', 'good')
        r = self.sh('mount_slot() { echo MOUNT $1; return 0; }\nchoose_slot a || echo none; echo "chosen=$CHOSEN"')
        self.assertIn('none', r.stdout)
        self.assertNotIn('MOUNT', r.stdout)
        self.assertEqual(self.calls(), '')

    def test_installing_and_bad_slots_are_never_mounted_and_a_meta_less_slot_neither(self):
        e = self.e
        for st in ('installing txn=x', 'bad', 'none'):
            e.slot('a', st if st != 'none' else None)
            if st == 'none':
                os.remove(os.path.join(e.store, 'slots', 'a.state')) if os.path.exists(os.path.join(e.store, 'slots', 'a.state')) else None
            r = self.sh('mount_slot() { echo MOUNT $1; return 0; }\nchoose_slot a || echo none')
            self.assertIn('none', r.stdout, st)
        e.slot('a', 'good')
        os.remove(os.path.join(e.store, 'slots', 'a.meta'))
        r = self.sh('mount_slot() { echo MOUNT $1; return 0; }\nchoose_slot a || echo none')
        self.assertIn('none', r.stdout)
        self.assertEqual(self.calls(), '')

    def test_a_good_slot_passes_and_is_the_one_mounted(self):
        self.e.slot('a', 'trial 1')
        r = self.sh('mount_slot() { echo MOUNT $1; return 0; }\nchoose_slot a; echo "chosen=$CHOSEN"')
        self.assertIn('MOUNT a', r.stdout)
        self.assertIn('chosen=a', r.stdout)

    def test_covered_b_redirect_is_skipped_while_a_return_phase_exists(self):
        e = self.e
        def setup():
            e.slot('b', 'trial 2')
            e.write_image('b', image('b', 'tampered'))   # b fails the trial hash: covered
            e.slot('a', 'good')
            e.put('active', 'b')
        setup()
        self.sh('covered_b_redirect')
        self.assertEqual(e.get('active'), 'a')           # no phase: the redirect writes active=a
        setup()
        e.put('return-49/phase', 'a-valid')
        self.sh('covered_b_redirect')
        self.assertEqual(e.get('active'), 'b')           # a phase file: the prepared active stays
        os.remove(os.path.join(e.store, 'return-49', 'phase'))
        setup()
        self.sh('RETURN_HANDBACK=1; covered_b_redirect')
        self.assertEqual(e.get('active'), 'b')           # after the return mode handed back: also skipped
        # and the mount-failure fallback never tries the other slot under a phase either
        e.put('return-49/phase', 'a-valid')
        r = self.sh('mount_slot() { echo MOUNT $1; return 0; }\nchoose_slot b || echo none')
        self.assertIn('none', r.stdout)
        self.assertNotIn('MOUNT', r.stdout)

    def test_the_return_hook_lets_requested_boot_and_unknown_phases_keep_the_store(self):
        e = self.e
        self.assertEqual(self.sh('return_mode_hook; echo ok').stdout.strip(), 'ok')
        e.put('return-49/phase', 'requested')
        self.assertEqual(self.sh('return_mode_hook; echo ok').stdout.strip(), 'ok')
        for ph in ('on-49', 'done', 'bogus'):
            e.put('return-49/phase', ph)
            before = e.dump()
            r = self.sh('return_mode_hook; echo ok')
            self.assertEqual(r.returncode, 77)
            self.assertEqual(e.dump(), before)

    def test_init_orders_the_hook_before_the_rescue_marker_tries_redirect_and_next(self):
        text = open(INIT).read()
        i = lambda s: text.index(s)
        hook = i('\nreturn_mode_hook\n')
        self.assertLess(hook, i('if [ -e $S/rescue ]'))
        self.assertLess(i('if [ -e $S/rescue ]'), i('tries=$($BB sed'))
        self.assertLess(i('{ echo "$((tries + 1))"'), i('\ncovered_b_redirect\n'))
        self.assertLess(i('\ncovered_b_redirect\n'), i('slot=$(STORE=$S $SLOTCTL next'))
        self.assertLess(i('slot=$(STORE=$S $SLOTCTL next'), i('choose_slot $slot'))
        self.assertNotIn('inplace-apply', text)
        self.assertNotIn('/run/techo5/inplace', text)
        self.assertNotIn('$S/slot-volumes ', text)

    def lower_tree(self, **kw):
        root = os.path.join(self.d.name, 'lower')
        shutil.rmtree(root, ignore_errors=True)
        elf = bytes([0x7f, 0x45, 0x4c, 0x46, 2, 1, 1, 0]) + bytes(10) + bytes([0xb7, 0]) + bytes(40)
        files = {'etc/techo5/device.conf': b'T5_ROOTFS_KEY=%s\nT5_MIN_KERNEL_ABI=%s\n' % (
                     kw.get('key', 'arm64-brownie618').encode(), kw.get('min', '3').encode()),
                 'bin/busybox.static': kw.get('bb', elf), 'usr/local/bin/echod': elf,
                 'sbin/init': b'#!/bin/sh\n', 'etc/techo5/boot.sh': b'#!/bin/sh\n'}
        if kw.get('payload'):
            files['etc/techo5-payload'] = b'x'
        for f, data in files.items():
            os.makedirs(os.path.dirname(os.path.join(root, f)), exist_ok=True)
            open(os.path.join(root, f), 'wb').write(data)
        os.chmod(os.path.join(root, 'sbin/init'), 0o755)
        if not kw.get('no_mountpoints'):
            os.makedirs(os.path.join(root, '.t5', 'lower'))
            os.makedirs(os.path.join(root, '.t5', 'upper'))
        return root

    def test_identity_check(self):
        ok = lambda root: self.sh('identity_ok %s' % root).returncode == 0
        self.assertTrue(ok(self.lower_tree()))
        self.assertFalse(ok(self.lower_tree(key='arm64-brownie')))
        self.assertFalse(ok(self.lower_tree(min='9')))                 # ABI above the running kernel's 5
        self.assertFalse(ok(self.lower_tree(bb=b'#!/bin/sh\n')))       # not an ELF
        self.assertFalse(ok(self.lower_tree(payload=True)))
        self.assertFalse(ok(self.lower_tree(no_mountpoints=True)))
        self.assertFalse(ok(self.lower_tree(bb=bytes([0x7f, 0x45, 0x4c, 0x46, 1, 1, 1, 0]) + bytes(10) + bytes([0x28, 0]) + bytes(40))))


class Shipped(unittest.TestCase):
    def test_config_turns_on_loop_and_tmpfs_xattr(self):
        lines = [l.strip() for l in open(CONFIG)]
        self.assertIn('CONFIG_BLK_DEV_LOOP=y', lines)
        self.assertIn('CONFIG_TMPFS_XATTR=y', lines)

    def test_init_parses(self):
        self.assertEqual(subprocess.run(['sh', '-n', INIT], capture_output=True).returncode, 0)


if __name__ == '__main__':
    unittest.main()
