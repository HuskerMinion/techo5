"""Host tests for the Echo Dot 4 (brownie) 6.18 ramdisk return mode (INSTALLER-618 section 9, stage 1b): the phase machine, the
attempts-out dispatch, the records-started replay and the refusals. Fake stores in a temporary directory; mount-like tools,
reboot and the boot_b writer are PATH fakes. A "cut" is modeled by the store as it was at each sync (the fake sync copies it),
then a fresh boot of the hook on that copy. Nothing here touches a device.
Run: python3 -m unittest tools/test_brownie618_return.py"""
import base64
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import test_brownie618_init as T  # noqa: E402

TREE = {'bin/busybox': b'bb', 'etc/techo5-release': b'4.9', 'etc/x': b'x', 'usr/lib/y': b'yy'}
LINK = ('sbin/init', '../bin/busybox')
FIT = b'FIT' * 3000
STRAY = '__stray__'


def sha(b):
    return hashlib.sha256(b).hexdigest()


def tree_list():
    rows = {}
    for p, d in TREE.items():
        rows['./' + p] = '%s  %s' % (sha(d), p)
    rows['./' + LINK[0]] = 'l  %s  %s' % LINK
    return ''.join(rows[k] + '\n' for k in sorted(rows)).encode()


# ed25519 signing (RFC 8032, 5.1.6) with a key made up here, so that the real t5-sigverify can be run on made-up releases
P = 2 ** 255 - 19
L = 2 ** 252 + 27742317777372353535851937790883648493
D = -121665 * pow(121666, P - 2, P) % P
BASE = (15112221349535400772501151409588531511454012693041857206046113283949847762202,
        46316835694926478169428394003475163141307993866256225615783033603165251855960)
SEED = hashlib.sha256(b'made up for the tests').digest()


def ed_mul(k, q):
    out = (0, 1)
    while k:
        if k & 1:
            out = ed_add(out, q)
        q, k = ed_add(q, q), k >> 1
    return out


def ed_add(a, b):
    t = D * a[0] * b[0] * a[1] * b[1]
    return ((a[0] * b[1] + b[0] * a[1]) * pow(1 + t, P - 2, P) % P, (a[1] * b[1] + a[0] * b[0]) * pow(1 - t, P - 2, P) % P)


def ed_enc(q):
    return (q[1] | (q[0] & 1) << 255).to_bytes(32, 'little')


def ed_num(*parts):
    return int.from_bytes(hashlib.sha512(b''.join(parts)).digest(), 'little')


def ed_secret():
    h = hashlib.sha512(SEED).digest()
    return int.from_bytes(h[:32], 'little') & ((1 << 254) - 8) | (1 << 254), h[32:]


def ed_sign(msg):
    a, prefix = ed_secret()
    pub, n = ed_enc(ed_mul(a, BASE)), ed_num(prefix, msg) % L
    big = ed_enc(ed_mul(n, BASE))
    return big + ((n + ed_num(big, pub, msg) * a) % L).to_bytes(32, 'little')


GO = os.environ.get('GO') or shutil.which('go')
FLOOR = 'v1.0.113'


@unittest.skipUnless(os.path.exists(T.SLOTCTL), 'slotctl (techo5-dot) not found; set TECHO5_SLOTCTL')
class Return(T.Base):
    @classmethod
    def setUpClass(cls):
        """The real verifier, for this computer, with the made-up key."""
        super().setUpClass()
        cls.tool = None
        if GO:
            d = tempfile.mkdtemp(prefix='t5-sigverify-')
            cls.addClassCleanup(shutil.rmtree, d, True)
            cls.tool = os.path.join(d, 't5-sigverify')
            key = base64.b64encode(ed_enc(ed_mul(ed_secret()[0], BASE))).decode()
            subprocess.run([GO, 'build', '-buildvcs=false', '-ldflags', '-X main.releaseKey=%s -X main.floor=%s' % (key, FLOOR),
                            '-o', cls.tool, './cmd/t5-sigverify'], check=True,
                           cwd=os.path.join(os.path.dirname(os.path.abspath(__file__)), '..', 'echod'), env=dict(os.environ, CGO_ENABLED='0'))

    def setUp(self):
        super().setUp()
        e = self.e
        text = open(T.INIT).read()
        region = text[text.index('# --- t5-image-slots begin'):text.index('# --- t5-return end')]
        self.region = os.path.join(self.d.name, 'region.sh')
        open(self.region, 'w').write(region)
        self.log = os.path.join(self.d.name, 'calls.log')
        self.bootb = os.path.join(self.d.name, 'bootb')
        open(self.bootb, 'wb').write(b'OLD6.18')
        self.untouched = e.dump
        def fake(name, body):
            p = os.path.join(e.fakes, name)
            open(p, 'w').write('#!/bin/sh\n' + body)
            os.chmod(p, 0o755)
        fake('bb', 'exec "$@"\n')
        fake('reboot', 'echo "reboot $*" >> "%s"\nexit 0\n' % self.log)
        # like t5-ubiwrite: only boot_b is accepted; FAKE_MODE=mismatch exits non-zero (its own read-back found a difference),
        # FAKE_MODE=silentbad writes wrong bytes and exits 0 (the init's own read-back must catch it)
        fake('ubiwrite', 'echo "ubiwrite $*" >> "%s"\n[ "$1" = boot_b ] && [ -f "$2" ] || exit 2\n'
             '[ "$FAKE_MODE" = mismatch ] && exit 7\ncp "$2" "%s"\n'
             '[ "$FAKE_MODE" = silentbad ] && printf X | dd of="%s" conv=notrunc 2>/dev/null\nexit 0\n'
             % (self.log, self.bootb, self.bootb))
        fake('slotctl', 'echo "slotctl $*" >> "%s"\nexec sh "%s" "$@"\n' % (self.log, T.SLOTCTL))
        if self.tool:
            fake('sigverify', 'echo "sigverify $1" >> "%s"\nexec "%s" "$@"\n' % (self.log, self.tool))
        fake('chan', 'exit 0\n')
        self.bb = os.path.join(e.fakes, 'bb')

    # ---- store builders
    def tree(self, extra=None):
        root = os.path.join(self.e.store, 'slots', 'a')
        shutil.rmtree(root, ignore_errors=True)
        for p, d in dict(TREE, **(extra or {})).items():
            os.makedirs(os.path.dirname(os.path.join(root, p)), exist_ok=True)
            open(os.path.join(root, p), 'wb').write(d)
        os.makedirs(os.path.join(root, 'sbin'), exist_ok=True)
        os.symlink(LINK[1], os.path.join(root, LINK[0]))

    def fresh(self):
        shutil.rmtree(self.e.store)
        os.makedirs(os.path.join(self.e.store, 'slots'))
        open(os.path.join(self.e.store, '.techo5-store'), 'w').close()
        self.e.put('slot-volumes-618', 'system_b')

    def build(self, phase, entry='wireless', reuse='verified', attempts=0, active='b', astate='good', tar=False, b_good=True,
              mode=None, gate=True):
        e = self.e
        self.fresh()
        self.tree()
        if astate is not None:
            e.put('slots/a.state', astate)
        if b_good:
            e.slot('b', 'good')
        e.put('active', active)
        e.put('tries', '1')
        rd = os.path.join(e.store, 'return-49')
        os.makedirs(rd, exist_ok=True)
        open(os.path.join(rd, 'fit.img'), 'wb').write(FIT)
        open(os.path.join(rd, 'tree.list'), 'wb').write(tree_list())
        if tar:
            subprocess.run(['tar', '-czf', os.path.join(rd, 'tree.tar'), '-C', os.path.join(e.store, 'slots', 'a'), '.'], check=True)
            if not self.tool:
                self.skipTest('needs Go, for the real t5-sigverify (set GO)')
            self.release()
        else:
            e.put('return-49/auth', 'kind=local\nid=t1\nfit_sha256=%s\nfit_size=%d\ntree_list_sha256=%s' % (sha(FIT), len(FIT), sha(tree_list())))
        line = '%s id=t1 entry=%s' % (phase, entry)
        if phase not in ('armed',):
            line += ' reuse=%s' % reuse
        e.put('return-49/phase', line)
        if attempts:
            e.put('return-49/attempts', str(attempts))
        if gate:
            e.put('migrating-618', 'id=t1\ndirection=return\nstate=active')
        if mode is not None:
            e.put('return-49-mode', mode)

    def release(self, version=FLOOR, flash=1, expires='2020-01-01T00:00:00Z', key='arm-brownie'):
        """The staged release: its manifest signed over the staged tar as it is now, and auth naming that manifest"""
        rd = os.path.join(self.e.store, 'return-49')
        tar = open(os.path.join(rd, 'tree.tar'), 'rb').read()
        m = json.dumps({'version': version, 'expires': expires, 'rootfs': {key: {
            'url': 'x', 'sha256': sha(tar), 'size': len(tar), 'tree_flash_bytes': flash}}}).encode()
        open(os.path.join(rd, 'manifest.json'), 'wb').write(m)
        open(os.path.join(rd, 'manifest.json.sig'), 'wb').write(base64.b64encode(ed_sign(m)) + b'\n')
        self.e.put('return-49/auth', 'kind=manifest\nid=t1\nboard=brownie\nmanifest_sha256=%s\nfit_sha256=%s\nfit_size=%d\ntree_list_sha256=%s'
                   % (sha(m), sha(FIT), len(FIT), sha(tree_list())))

    def edit(self, name, old, new):
        p = os.path.join(self.e.store, name)
        b = open(p, 'rb').read()
        self.assertIn(old, b)
        open(p, 'wb').write(b.replace(old, new, 1))

    def to_replacement_start(self, **kw):
        """a-installing start of the download branch: slot a is an a.img slot with its image state, the tree is only in the tar"""
        self.build('armed', reuse='replacement', tar=True, astate=None, **kw)
        e = self.e
        shutil.rmtree(os.path.join(e.store, 'slots', 'a'))
        e.slot('a', 'good')

    # ---- running the hook
    def sh(self, script='return_mode_hook; echo "ret=$? handback=[$RETURN_HANDBACK]"', store_env=None):
        e = self.e
        pre = ('BB=%s\nS=%s\nsay() { echo "$*" >> %s.say; }\nrescue() { echo "RESCUE: $1"; exit 77; }\nvolnode() { echo %s; }\nvolbytes() { if [ -n "${T5_VOLBYTES:-}" ]; then echo $T5_VOLBYTES; else wc -c < $1 2>/dev/null | tr -d " "; fi; }\n'
               'SLOTCTL=%s\nKABI_FILE=%s\nTRIES_MAX=5\nRP_MARGIN=0\nTIME_TRUSTED=/nonexistent\nFIT_WRITER=%s\nSIG_VERIFIER=%s\nCHANNEL_TOOL=%s\n. %s\n%s\n'
               % (self.bb, e.store, self.log, self.bootb, os.path.join(e.fakes, 'slotctl'), e.abi,
                  os.path.join(e.fakes, 'ubiwrite'), os.path.join(e.fakes, 'sigverify'),
                  os.path.join(e.fakes, 'chan'), self.region, getattr(self, 'extra_pre', '')))
        env = dict(e.env(snap=False), PATH=e.fakes + ':' + os.environ['PATH'], LC_ALL='C', TMPDIR=self.d.name)
        return subprocess.run(['sh', '-c', pre + script], env=env, capture_output=True, text=True)

    def calls(self):
        return open(self.log).read() if os.path.exists(self.log) else ''

    def phase(self):
        p = self.e.get('return-49/phase')
        return p.split(' ')[0] if p else None

    def fit_on_bootb(self):
        return open(self.bootb, 'rb').read() == FIT

    def records(self):
        e = self.e
        return e.get('active'), (e.get('slots/a.state') or '').split(' ')[0], e.get('tries')

    def assertRescueUntouched(self, r, before, strict=False):
        """rescued, and nothing written but (unless strict) the attempt count the machine bumps first"""
        self.assertEqual(r.returncode, 77, r.stdout + r.stderr)
        after = self.e.dump()
        if not strict:
            after.pop('return-49/attempts', None)
            before = dict(before)
            before.pop('return-49/attempts', None)
        self.assertEqual(after, before)

    # ---- tests
    def test_no_phase_file_is_a_no_op(self):
        self.assertIn('ret=0', self.sh().stdout)

    def test_full_run_reused_tree_reaches_the_fit_then_reboots_and_never_calls_next(self):
        self.build('armed')
        r = self.sh()
        self.assertEqual(r.returncode, 77)
        self.assertIn('reboot did not happen', r.stdout)
        self.assertIn('reboot -f', self.calls())
        self.assertEqual(self.phase(), 'boot-written')
        self.assertEqual(self.records(), ('a', 'good', '0 back49'))
        self.assertTrue(self.fit_on_bootb())
        self.assertNotIn('slotctl next', self.calls())
        self.assertEqual(self.e.get('return-49/attempts'), '1')
        self.assertTrue(os.path.exists(os.path.join(self.e.store, 'migrating-618')))

    def test_mark_carries_the_old_tuple_and_comes_before_every_record_change(self):
        self.build('armed', active='b', astate='good')
        self.sh()
        snaps = self.e.snapshots()
        seen = []
        for s in snaps:
            ph = open(os.path.join(s, 'return-49/phase')).read().split(' ')[0]
            act = open(os.path.join(s, 'active')).read().strip()
            seen.append((ph, act))
        first_a = next(i for i, (ph, act) in enumerate(seen) if act == 'a')
        mark = next(i for i, (ph, act) in enumerate(seen) if ph == 'records-started')
        self.assertLess(mark, first_a)
        line = open(os.path.join(snaps[mark], 'return-49/phase')).read().strip()
        self.assertEqual(line, 'records-started id=t1 entry=wireless reuse=verified old_active=b old_astate=good old_tries=1')

    def test_fit_is_written_only_after_the_records_are_synced(self):
        self.build('armed')
        self.sh()
        for s in self.e.snapshots():
            ph = open(os.path.join(s, 'return-49/phase')).read().split(' ')[0]
            if ph == 'boot-written':
                self.assertEqual(open(os.path.join(s, 'active')).read().strip(), 'a')
                self.assertEqual(open(os.path.join(s, 'tries')).read().strip(), '0 back49')
                self.assertEqual(open(os.path.join(s, 'slots/a.state')).read().strip(), 'good')

    def resume_from_every_snapshot(self, scenario_build, final_check, attempts_override=None, min_snaps=5):
        """Run the hook from the start, then from the store as it was at every sync (a cut there), junk aside files included"""
        scenario_build()
        self.sh()
        snaps = self.e.snapshots()
        keep = os.path.join(self.d.name, 'keep')
        shutil.rmtree(keep, ignore_errors=True)
        os.makedirs(keep)
        for i, s in enumerate(snaps):
            shutil.copytree(s, os.path.join(keep, str(i)), symlinks=True)
        self.assertGreater(len(snaps), min_snaps)
        for i in range(len(snaps)):
            shutil.rmtree(self.e.store)
            shutil.copytree(os.path.join(keep, str(i)), self.e.store, symlinks=True)
            # a cut between the aside write and the rename leaves a junk .new next to the record
            for name in ('return-49/phase.new', 'active.new', 'tries.new'):
                open(os.path.join(self.e.store, name), 'w').write('junk\n')
            if attempts_override is not None:
                self.e.put('return-49/attempts', str(attempts_override))
            self.e.clear_snaps()
            ph = open(os.path.join(keep, str(i), 'return-49/phase')).read().split(' ')[0]
            # boot_b holds the FIT once the phase says so; a cut right after the last LEB (phase still records) may hold it too
            with open(self.bootb, 'wb') as f:
                f.write(FIT if ph == 'boot-written' or (ph == 'records' and i % 2) else b'OLD6.18')
            r = self.sh()
            with self.subTest(cut=i):
                self.assertEqual(r.returncode, 77, r.stdout)
                final_check(r)

    def test_bootb_ok_needs_the_fit_an_erased_tail_and_a_whole_read(self):
        self.build('armed')
        def ok(data=None, node=None):
            if data is not None:
                open(self.bootb, 'wb').write(data)
            r = self.sh('rp_bootb_ok; echo ok=$?')
            return r.stdout.strip().endswith('ok=0'), r
        self.assertTrue(ok(FIT)[0])
        self.assertTrue(ok(FIT + b'\xff' * 5000)[0])
        self.assertFalse(ok(FIT + b'\xff' * 100 + b'\x00' + b'\xff' * 10)[0])    # non-erased tail
        self.assertFalse(ok(FIT + b'\x01')[0])
        self.assertFalse(ok(FIT[:-1])[0])                                          # short read
        self.assertFalse(ok(b'')[0])
        # the volume is longer than what reads back (a read that stops part way through the tail)
        open(self.bootb, 'wb').write(FIT + b'\xff' * 100)
        r = self.sh('T5_VOLBYTES=%d; rp_bootb_ok; echo ok=$?' % (len(FIT) + 150))
        self.assertTrue(r.stdout.strip().endswith('ok=1'), r.stdout + r.stderr)
        r = self.sh('T5_VOLBYTES=%d; rp_bootb_ok; echo ok=$?' % (len(FIT) + 100))
        self.assertTrue(r.stdout.strip().endswith('ok=0'), r.stdout + r.stderr)
        # a non-0xFF byte right after the FIT (where a pipe over-read by head would hide it)
        self.assertFalse(ok(FIT + b'\x00' + b'\xff' * 70000)[0])
        # a read that fails after the matching FIT prefix
        os.remove(self.bootb)
        self.assertFalse(ok()[0])

    def test_every_cut_of_the_reuse_path_resumes_to_the_fit_and_a_reboot(self):
        def check(r):
            self.assertIn('reboot did not happen', r.stdout)
            self.assertEqual(self.phase(), 'boot-written')
            self.assertEqual(self.records(), ('a', 'good', '0 back49'))
            self.assertTrue(self.fit_on_bootb())
        self.resume_from_every_snapshot(lambda: self.build('armed'), check)

    def marked(self):
        self.build('records-started', reuse='verified')
        self.e.put('return-49/phase', 'records-started id=t1 entry=wireless reuse=verified old_active=b old_astate=good old_tries=1')

    def test_the_last_allowed_attempt_and_the_records_rule_past_it(self):
        # attempts at RP_MAX-1: one more bump is allowed; from records-started on even an exhausted count finishes
        def check(r):
            self.assertIn('reboot did not happen', r.stdout)
            self.assertTrue(self.fit_on_bootb())
        self.resume_from_every_snapshot(self.marked, check, attempts_override=2, min_snaps=2)
        self.resume_from_every_snapshot(self.marked, check, attempts_override=3, min_snaps=2)

    def test_cuts_at_each_prefix_of_the_three_records_with_attempts_exhausted(self):
        for ph in ('records-started', 'records'):
            for active, astate, tries in (('b', 'good', '4'), ('a', 'good', '4'), ('a', 'good', '0 back49'), ('b', 'good', '0 back49')):
                with self.subTest(ph=ph, active=active, tries=tries):
                    self.build(ph, attempts=3, active=active, astate=astate)
                    self.e.put('tries', tries)
                    if ph == 'records-started':
                        self.e.put('return-49/phase', 'records-started id=t1 entry=wireless reuse=verified old_active=b old_astate=good old_tries=%s' % tries.replace(' ', '+'))
                    else:
                        # the records phase comes after the replay: the three records are already at their targets
                        self.e.put('active', 'a')
                        self.e.put('tries', '0 back49')
                    open(self.bootb, 'wb').write(b'OLD6.18')
                    r = self.sh()
                    self.assertEqual(r.returncode, 77)
                    self.assertIn('reboot did not happen', r.stdout)
                    self.assertEqual(self.records(), ('a', 'good', '0 back49'))
                    self.assertTrue(self.fit_on_bootb())

    def test_stray_values_leave_the_store_untouched_before_any_replay_write(self):
        mark = 'records-started id=t1 entry=wireless reuse=verified old_active=b old_astate=good old_tries=1'
        cases = [
            ('stray last field', mark + ' extra=1', 'b', 'good'),
            ('stray active', mark, 'x', 'good'),
            ('stray a.state', mark, 'b', 'bad'),          # a.state is neither the old (good) nor the target... it is bad
            ('missing field', mark.rsplit(' ', 1)[0], 'b', 'good'),
            ('bad entry', mark.replace('wireless', 'carrier'), 'b', 'good'),
            ('empty old', mark.replace('old_active=b', 'old_active='), 'b', 'good'),
        ]
        for name, line, active, astate in cases:
            with self.subTest(name):
                self.build('records-started', active=active, astate=astate)
                self.e.put('return-49/phase', line)
                before = self.e.dump()
                r = self.sh()
                self.assertRescueUntouched(r, before)

    def test_replay_after_a_partial_write_is_idempotent(self):
        mark = 'records-started id=t1 entry=wireless reuse=verified old_active=b old_astate=good old_tries=1'
        for active, astate in (('b', 'good'), ('a', 'good')):
            self.build('records-started', active=active, astate=astate)
            self.e.put('return-49/phase', mark)
            self.sh()
            self.assertEqual(self.records(), ('a', 'good', '0 back49'))
        # an a.state that was `installing` at the mark (the replacement path) is written good
        self.build('records-started', reuse='replacement', active='b', astate='installing')
        self.e.put('return-49/phase', mark.replace('verified', 'replacement').replace('old_astate=good old_tries=1', 'old_astate=installing old_tries=1'))
        self.sh()
        self.assertEqual(self.records(), ('a', 'good', '0 back49'))

    def test_a_tree_that_no_longer_verifies_stops_everything_before_any_record(self):
        for ph in ('a-valid', 'records-started', 'records'):
            self.build(ph)
            open(os.path.join(self.e.store, 'slots/a/etc/x'), 'wb').write(b'tampered')
            before = self.e.dump()
            self.assertRescueUntouched(self.sh(), before)
            self.build(ph)
            open(os.path.join(self.e.store, 'slots/a/etc/extra'), 'wb').write(b'more')   # an extra file counts too
            before = self.e.dump()
            self.assertRescueUntouched(self.sh(), before)

    def test_boot_written_always_reboots_even_with_attempts_used_up(self):
        for n in (0, 1, 3, 9):
            self.build('boot-written', attempts=n)
            open(self.log, 'w').close()
            r = self.sh()
            self.assertEqual(r.returncode, 77)
            self.assertIn('reboot did not happen', r.stdout)
            self.assertIn('reboot -f', self.calls())
            self.assertNotIn('slotctl', self.calls())

    def test_the_phase_is_synced_before_any_slot_a_mutation_on_the_replacement_path(self):
        self.to_replacement_start()
        self.e.put('return-49/phase', 'armed id=t1 entry=wireless')
        orig_state = self.e.get('slots/a.state')
        self.sh()
        snaps = self.e.snapshots()
        first = next(s for s in snaps if open(os.path.join(s, 'return-49/phase')).read().startswith('a-installing'))
        self.assertEqual(open(os.path.join(first, 'slots/a.state')).read().strip(), orig_state)
        self.assertTrue(os.path.exists(os.path.join(first, 'slots/a.img')))
        self.assertEqual(self.phase(), 'boot-written')
        self.assertEqual(self.e.get('return-49/attempts'), '1')
        self.assertFalse(os.path.exists(os.path.join(self.e.store, 'slots/a.img')))
        self.assertEqual(self.records(), ('a', 'good', '0 back49'))
        self.assertTrue(self.fit_on_bootb())

    def test_every_cut_of_the_replacement_path_resumes(self):
        def check(r):
            self.assertIn('reboot did not happen', r.stdout)
            self.assertEqual(self.phase(), 'boot-written')
            self.assertEqual(self.records(), ('a', 'good', '0 back49'))
            self.assertTrue(self.fit_on_bootb())
        def scen():
            self.to_replacement_start()
            self.e.put('return-49/phase', 'armed id=t1 entry=wireless')
        self.resume_from_every_snapshot(scen, check)

    def bad_releases(self):
        """What is staged wrongly, by name: each one must stop the return, in armed and in a-installing"""
        rd = 'return-49/'
        path = lambda n: os.path.join(self.e.store, rd + n)

        def swapped():
            subprocess.run(['tar', '-czf', path('tree.tar'), '-C', self.e.fakes, '.'], check=True)
        return {
            'missing tar': lambda: os.remove(path('tree.tar')),
            'longer tar': lambda: open(path('tree.tar'), 'ab').write(b'x'),
            'another tar': swapped,
            'no signature': lambda: os.remove(path('manifest.json.sig')),
            'manifest changed': lambda: self.edit(rd + 'manifest.json', b'v1.0.113', b'v1.0.114'),
            'manifest changed and named': lambda: (self.edit(rd + 'manifest.json', b'v1.0.113', b'v1.0.114'), self.edit(
                rd + 'auth', self.e.get(rd + 'auth').split('manifest_sha256=')[1].split('\n')[0].encode(), sha(open(path('manifest.json'), 'rb').read()).encode())),
            'another transaction': lambda: self.edit(rd + 'auth', b'id=t1', b'id=t2'),
            'another board': lambda: self.release(key='arm-cannoli'),
            'another file list': lambda: self.edit(rd + 'auth', b'tree_list_sha256=', b'tree_list_sha256=0'),
        }

    def test_a_download_that_does_not_verify_is_canceled_at_armed(self):
        for name, spoil in self.bad_releases().items():
            with self.subTest(name):
                self.to_replacement_start()
                self.e.put('return-49/phase', 'armed id=t1 entry=wireless')
                spoil()
                before = self.slot_files()
                self.assertCancelled(self.sh())
                self.assertIn('does not verify (t5-sigverify: ', open(self.log + '.say').read())
                self.assertEqual(self.slot_files(), before)       # nothing destroyed: a.img and the state are as they were

    def test_a_download_that_does_not_verify_never_empties_slot_a(self):
        for name, spoil in self.bad_releases().items():
            with self.subTest(name):
                self.to_replacement_start()
                self.e.put('return-49/phase', 'a-installing id=t1 entry=wireless reuse=replacement')
                spoil()
                before = self.e.dump()
                r = self.sh()
                self.assertIn('RESCUE: the staged 4.9 system does not verify', r.stdout)
                self.assertRescueUntouched(r, before)

    def test_an_older_release_stops_only_before_slot_a(self):
        for phase, done in (('armed', False), ('a-installing', True)):
            self.to_replacement_start()
            self.release(version='v1.0.112')
            self.e.put('return-49/phase', phase + ' id=t1 entry=wireless reuse=replacement')
            before = self.slot_files()
            r = self.sh()
            if done:
                self.assertEqual(self.phase(), 'boot-written', r.stdout)
            else:
                self.assertCancelled(r)
                self.assertIn('older than', open(self.log + '.say').read())
                self.assertEqual(self.slot_files(), before)

    def test_a_verifier_that_takes_no_release_is_not_offered(self):
        if not self.tool:
            self.skipTest('needs Go, for the real t5-sigverify (set GO)')
        self.assertIn('sig_verifier', self.sh('return_tools_list').stdout)
        bare = os.path.join(self.d.name, 'bare')
        subprocess.run([GO, 'build', '-buildvcs=false', '-o', bare, './cmd/t5-sigverify'], check=True,
                       cwd=os.path.join(os.path.dirname(os.path.abspath(__file__)), '..', 'echod'), env=dict(os.environ, CGO_ENABLED='0'))
        self.assertEqual(self.sh('SIG_VERIFIER=%s; return_tools_list' % bare).stdout.split(), ['boot_b_writer', 'channel_tool'])

    def test_the_space_check_goes_by_the_signed_size(self):
        img = os.path.join(self.e.fakes, 'df')
        for avail, image, flash, ok in ((100, 0, 100 * 1024, True), (100, 0, 100 * 1024 + 1, False),
                                        (60, 40 * 1024, 100 * 1024, True), (60, 40 * 1024 - 1, 100 * 1024, False), (100, 0, 10 ** 15, False)):
            with self.subTest(avail=avail, image=image, flash=flash):
                self.to_replacement_start()
                self.release(flash=flash)
                self.e.put('return-49/phase', 'armed id=t1 entry=wireless')
                open(img, 'w').write('#!/bin/sh\necho head\necho "ubi0:userdata 999 9 %d 9%% /data"\n' % avail)
                os.chmod(img, 0o755)
                with open(os.path.join(self.e.store, 'slots/a.img'), 'wb') as f:
                    f.truncate(image)
                before = self.slot_files()
                r = self.sh()
                os.remove(img)
                if ok:
                    self.assertEqual(self.phase(), 'boot-written', r.stdout)
                else:
                    self.assertCancelled(r)
                    self.assertIn('not enough free space', open(self.log + '.say').read())
                    self.assertEqual(self.slot_files(), before)

    def test_an_expired_release_stops_only_before_slot_a_and_only_on_trusted_time(self):
        clock = os.path.join(self.d.name, 'time-trusted')
        open(clock, 'w').close()
        for phase, trusted, done in (('armed', False, True), ('armed', True, False), ('a-installing', False, True), ('a-installing', True, True)):
            with self.subTest(phase=phase, trusted=trusted):
                self.to_replacement_start()                         # the release of build() expired in 2020
                self.e.put('return-49/phase', phase + ' id=t1 entry=wireless reuse=replacement')
                self.extra_pre = 'TIME_TRUSTED=' + clock if trusted else ''
                r = self.sh()
                if done:
                    self.assertEqual(self.phase(), 'boot-written', r.stdout)
                else:
                    self.assertCancelled(r)

    def test_an_unpack_that_was_cut_starts_over(self):
        self.to_replacement_start()
        self.e.put('return-49/phase', 'a-installing id=t1 entry=wireless reuse=replacement')
        self.e.put('slots/a.state', 'installing')
        os.remove(os.path.join(self.e.store, 'slots/a.img'))
        self.tree({'half': b'x', 'etc/x': b'cut'})
        self.sh()
        self.assertEqual(self.phase(), 'boot-written')
        self.assertFalse(os.path.exists(os.path.join(self.e.store, 'slots/a/half')))
        self.assertEqual(open(os.path.join(self.e.store, 'slots/a/etc/x'), 'rb').read(), b'x')
        self.assertEqual(self.e.get('return-49/tree.list'), tree_list().decode().strip())

    def test_a_staged_file_list_does_not_vouch_for_a_downloaded_tree(self):
        # slot a changed after the unpack, and tree.list and auth changed to match it: the tarball still decides
        for phase in ('a-valid', 'records-started'):
            self.to_replacement_start()
            self.tree({'etc/x': b'evil'})
            self.e.put('slots/a.state', 'installing')
            lst = tree_list().replace(sha(b'x').encode(), sha(b'evil').encode())
            open(os.path.join(self.e.store, 'return-49/tree.list'), 'wb').write(lst)
            self.edit('return-49/auth', sha(tree_list()).encode(), sha(lst).encode())
            self.e.put('return-49/phase', phase + ' id=t1 entry=wireless reuse=replacement')
            before = self.e.dump()
            r = self.sh()
            self.assertIn('does not verify', r.stdout)
            self.assertRescueUntouched(r, before)

    def test_a_download_is_never_taken_for_a_kept_tree(self):
        self.build('armed', tar=True)           # slot a holds a good 4.9 tree that equals the staged list
        self.e.put('return-49/phase', 'armed id=t1 entry=wireless')
        self.sh()
        self.assertEqual(self.phase(), 'boot-written')
        self.assertIn('reuse=replacement', self.e.get('return-49/phase'))
        self.assertIn('sigverify unpack', self.calls())

    def test_streamed_entry_stubs_fail_safe(self):
        # armed streamed: no hello answered (TODO(U31)): nothing but the attempt count is written, a normal boot follows
        self.build('armed', entry='streamed')
        before = self.e.dump()
        r = self.sh()
        self.assertIn('handback=[1]', r.stdout)
        after = self.e.dump()
        self.assertEqual(after.pop('return-49/attempts'), b'1\n')
        self.assertEqual(after, before)
        # a-installing streamed with attempts left: the stream does not exist: rescue, nothing written but the count
        self.build('a-installing', entry='streamed', reuse='replacement', astate='installing')
        before = self.e.dump()
        r = self.sh()
        self.assertEqual(r.returncode, 77)
        self.assertIn('TODO(U31)', r.stdout)
        after = self.e.dump()
        after.pop('return-49/attempts', None)
        before.pop('return-49/attempts', None)
        self.assertEqual(after, before)

    # ---- the attempts-out dispatch
    def exhausted(self, phase, entry, reuse, **kw):
        self.build(phase, entry=entry, reuse=reuse, attempts=3, **kw)
        before = self.e.dump()
        r = self.sh()
        return r, before

    def assertCancelled(self, r):
        self.assertIn('ret=0 handback=[1]', r.stdout)
        self.assertFalse(os.path.exists(os.path.join(self.e.store, 'return-49')))
        self.assertFalse(os.path.exists(os.path.join(self.e.store, 'migrating-618')))

    def assertHeld(self, r, before):
        self.assertIn('ret=0 handback=[1]', r.stdout)
        self.assertEqual(self.e.dump(), before)

    def test_armed_attempts_out_cancels_for_every_entry_gate_last(self):
        for entry in ('wireless', 'streamed'):
            with self.subTest(entry):
                r, before = self.exhausted('armed', entry, 'verified')
                self.assertCancelled(r)
                self.assertEqual(self.e.get('return-49-mode'), None)
                self.assertEqual(self.records(), ('b', 'good', '1'))
        # gate last: the first removal snapshot shows state cancelling with the phase file still there
        self.build('armed', attempts=3)
        self.e.clear_snaps()
        self.sh()
        states = []
        for s in self.e.snapshots():
            g = os.path.join(s, 'migrating-618')
            states.append((os.path.exists(os.path.join(s, 'return-49/phase')), open(g).read().split('state=')[1].strip() if os.path.exists(g) else None))
        self.assertEqual(states[0], (True, 'cancelling'))
        self.assertEqual(states[-1][1], None)
        self.assertTrue(all(g is not None for ph, g in states[:-1]))

    def test_verified_reuse_attempts_out_cancels_both_entries_only_with_b_verified_good(self):
        for entry in ('wireless', 'streamed'):
            with self.subTest(entry=entry, b='good'):
                r, before = self.exhausted('a-valid', entry, 'verified', active='b')
                self.assertCancelled(r)
                self.assertEqual(self.records(), ('b', 'good', '1'))        # active and records untouched
            for why, kw in (('active is a', dict(active='a')), ('b missing', dict(b_good=False))):
                with self.subTest(entry=entry, b=why):
                    r, before = self.exhausted('a-valid', entry, 'verified', **kw)
                    self.assertRescueUntouched(r, before)
            with self.subTest(entry=entry, b='bad state'):
                self.build('a-valid', entry=entry, reuse='verified', attempts=3)
                self.e.put('slots/b.state', 'bad')
                before = self.e.dump()
                self.assertRescueUntouched(self.sh(), before)

    def test_replacement_attempts_out_never_cancels(self):
        for phase in ('a-valid', 'a-installing'):
            for entry, outcome in (('streamed', 'handback'), ('wireless', 'rescue')):
                with self.subTest(phase=phase, entry=entry):
                    r, before = self.exhausted(phase, entry, 'replacement', astate='installing')
                    if outcome == 'handback':
                        self.assertHeld(r, before)     # gate and phase held; the normal steps follow, `next` takes b
                    else:
                        self.assertRescueUntouched(r, before)
                    self.assertTrue(os.path.exists(os.path.join(self.e.store, 'migrating-618')))
                    self.assertTrue(os.path.exists(os.path.join(self.e.store, 'return-49/phase')))

    def test_missing_reuse_counts_as_replacement(self):
        self.build('a-valid', attempts=3)
        self.e.put('return-49/phase', 'a-valid id=t1 entry=streamed')
        before = self.e.dump()
        self.assertHeld(self.sh(), before)

    def test_handback_leaves_slotctl_next_to_take_b_while_a_installs(self):
        # after the hand-back the init runs slotctl next: a installing -> b, which is the one `active` write allowed (6.2 item 3)
        self.build('a-installing', entry='streamed', reuse='replacement', attempts=3, astate='installing', active='a')
        self.assertIn('handback=[1]', self.sh().stdout)
        r = self.e.ctl('next')
        self.assertEqual(r.stdout.strip(), 'b')
        self.assertEqual(self.e.get('active'), 'b')

    def test_attempts_are_bumped_durably_before_the_machine_runs(self):
        self.build('armed')
        self.e.clear_snaps()
        self.sh()
        first = self.e.snapshots()[0]
        self.assertEqual(open(os.path.join(first, 'return-49/attempts')).read().strip(), '1')
        self.assertEqual(open(os.path.join(first, 'return-49/phase')).read().split(' ')[0], 'armed')

    def test_unreadable_attempts_count_as_used_up(self):
        self.build('armed')
        self.e.put('return-49/attempts', 'garbage')
        self.assertCancelled(self.sh())

    # ---- the mode refusals
    def test_usb_only_and_installer_only_refuse_the_wireless_entry_and_write_nothing(self):
        for mode, entry, refused in (('installer-only', 'wireless', True), ('usb-only', 'wireless', True), ('usb-only', 'streamed', True),
                                     ('installer-only', 'streamed', False),
                                     ('mode=installer-only id=t1 measured=1', 'wireless', True),
                                     ('mode=usb-only id=t1 measured=1', 'streamed', True),
                                     ('id=t1\nmode=usb-only', 'wireless', True),
                                     ('id=t1\nmode=installer-only\nx=1', 'wireless', True),
                                     ('id=t1\nmode=installer-only\nx=1', 'streamed', False),
                                     ('junk', 'wireless', True), ('junk', 'streamed', True),
                                     ('id=t1\nsomething=else', 'wireless', True), ('mode=', 'streamed', True),
                                     ('', 'wireless', True)):
            with self.subTest(mode=mode, entry=entry):
                self.build('armed', entry=entry, mode=mode)
                before = self.e.dump()
                r = self.sh()
                if refused:
                    self.assertCancelled(r)
                    self.assertIn('return-49-mode refuses', open(self.log + '.say').read())
                    self.assertEqual({k: v for k, v in self.e.dump().items() if k.startswith(('slots/', 'return-49-mode'))},
                                     {k: v for k, v in before.items() if k.startswith(('slots/', 'return-49-mode'))})
                else:
                    self.assertIn('handback=[1]', r.stdout)

    def test_a_cancelling_gate_finishes_only_before_destruction(self):
        cases = [('armed', 'wireless', 'verified', True), ('a-valid', 'wireless', 'verified', True), ('a-valid', 'streamed', 'replacement', False),
                 ('a-installing', 'streamed', 'replacement', False), ('records-started', 'wireless', 'verified', False),
                 ('records', 'wireless', 'verified', False), ('boot-written', 'wireless', 'verified', False)]
        for ph, entry, reuse, finishes in cases:
            with self.subTest(ph=ph, reuse=reuse):
                self.build(ph, entry=entry, reuse=reuse)
                if ph == 'records-started':
                    self.e.put('return-49/phase', 'records-started id=t1 entry=wireless reuse=verified old_active=b old_astate=good old_tries=1')
                self.e.put('migrating-618', 'id=t1\ndirection=return\nstate=cancelling')
                before = self.e.dump()
                r = self.sh()
                if finishes:
                    self.assertCancelled(r)
                else:
                    self.assertEqual(r.returncode, 77)
                    self.assertIn('preserved', r.stdout)
                    self.assertEqual(self.e.dump(), before)

    def test_a_started_return_is_not_refused_by_the_mode(self):
        self.build('records', mode='usb-only')
        self.e.put('active', 'a')
        self.e.put('tries', '0 back49')
        r = self.sh()
        self.assertIn('reboot did not happen', r.stdout)

    def test_requested_boots_normally_and_other_modes_do_not_matter(self):
        self.build('requested', mode='usb-only')
        self.assertIn('ret=0 handback=[]', self.sh().stdout)

    def slot_files(self):
        return {k: v for k, v in self.e.dump().items() if k.startswith('slots/') or k in ('active', 'tries')}

    def test_failures_at_armed_before_any_write_cancel_and_hand_back(self):
        cases = {
            'missing fit': lambda: os.remove(os.path.join(self.e.store, 'return-49/fit.img')),
            'wrong fit': lambda: open(os.path.join(self.e.store, 'return-49/fit.img'), 'ab').write(b'x'),
        }
        for name, f in cases.items():
            with self.subTest(name):
                self.build('armed')
                f()
                before = self.slot_files()
                self.assertCancelled(self.sh())
                self.assertEqual(self.slot_files(), before)
        with self.subTest('b not good'):
            self.build('armed', b_good=False)
            before = self.slot_files()
            r = self.sh()
            self.assertCancelled(r)
            self.assertEqual(self.slot_files(), before)
            self.assertIn('slot b is not good', open(self.log + '.say').read())

    def test_without_the_boot_b_writer_the_records_stay_and_the_unit_goes_to_the_rescue(self):
        self.build('records')
        self.e.put('active', 'a')
        self.e.put('tries', '0 back49')
        self.extra_pre = 'FIT_WRITER=/nonexistent'
        r = self.sh()
        self.assertEqual(r.returncode, 77)
        self.assertIn('no boot_b writer', r.stdout)
        self.assertEqual(self.phase(), 'records')
        self.assertFalse(self.fit_on_bootb())

    def test_the_writer_gets_the_volume_name_and_the_staged_fit(self):
        self.build('records')
        self.e.put('active', 'a')
        self.e.put('tries', '0 back49')
        r = self.sh()
        self.assertIn('boot_b %s/return-49/fit.img' % self.e.store, self.calls())
        self.assertTrue(self.fit_on_bootb())
        self.assertEqual(self.phase(), 'boot-written')

    def test_a_writer_failure_or_a_read_back_mismatch_never_reaches_boot_written(self):
        for mode in ('mismatch', 'silentbad'):
            with self.subTest(mode=mode):
                self.build('records')
                self.e.put('active', 'a')
                self.e.put('tries', '0 back49')
                open(self.bootb, 'wb').write(b'OLD6.18')
                self.extra_pre = 'FAKE_MODE=%s; export FAKE_MODE' % mode
                r = self.sh()
                self.assertEqual(r.returncode, 77, r.stdout)
                self.assertIn('USB recovery', r.stdout)
                self.assertEqual(self.phase(), 'records')
                self.assertFalse(self.fit_on_bootb())
                self.assertNotIn('reboot', self.calls())

    def test_a_missing_tool_cancels_at_armed_with_slot_a_and_the_records_untouched(self):
        for entry, reuse_path, tool in (('wireless', True, 'FIT_WRITER'), ('wireless', False, 'FIT_WRITER'),
                                        ('wireless', False, 'SIG_VERIFIER'), ('streamed', False, 'CHANNEL_TOOL')):
            with self.subTest(entry=entry, reuse=reuse_path, tool=tool):
                if reuse_path:
                    self.build('armed', entry=entry)
                else:
                    self.to_replacement_start(entry=entry)
                    self.e.put('return-49/phase', 'armed id=t1 entry=%s' % entry)
                self.extra_pre = 'rp_hello() { return 0; }\n%s=/nonexistent' % tool
                slots = {k: v for k, v in self.e.dump().items() if k.startswith('slots/') or k in ('active', 'tries')}
                r = self.sh()
                self.assertIn('lacks the', open(self.log + '.say').read())
                self.assertCancelled(r)
                after = {k: v for k, v in self.e.dump().items() if k.startswith('slots/') or k in ('active', 'tries')}
                self.assertEqual(after, slots)
                self.extra_pre = ''

    def cancel_prefixes(self):
        self.build('armed', attempts=3)
        self.sh()
        out = [os.path.join(self.d.name, 'c%d' % i) for i in range(len(self.e.snapshots()))]
        for s, o in zip(self.e.snapshots(), out):
            shutil.copytree(s, o, symlinks=True)
        return out

    def test_a_cut_inside_the_cancel_never_becomes_a_return(self):
        variants = self.cancel_prefixes()
        self.assertGreaterEqual(len(variants), 3)
        # the reviewer's repro: gate cancelling, attempts unlinked first, phase and staged files still there
        self.build('armed', attempts=0)
        self.e.put('migrating-618', 'id=t1\ndirection=return\nstate=cancelling')
        v = os.path.join(self.d.name, 'repro')
        shutil.copytree(self.e.store, v, symlinks=True)
        variants.append(v)
        for i, src in enumerate(variants):
            with self.subTest(prefix=i):
                shutil.rmtree(self.e.store)
                shutil.copytree(src, self.e.store, symlinks=True)
                with open(self.bootb, 'wb') as f:
                    f.write(b'OLD6.18')
                before = self.slot_files()
                r = self.sh()
                self.assertRegex(r.stdout, r'ret=0 handback=\[1?\]')   # [] only when the cancel had already finished
                self.assertFalse(os.path.exists(os.path.join(self.e.store, 'return-49')))
                self.assertFalse(os.path.exists(os.path.join(self.e.store, 'migrating-618')))
                self.assertFalse(self.fit_on_bootb())
                self.assertEqual(self.slot_files(), before)

    def test_the_phase_file_goes_first_and_the_gate_only_after_it(self):
        self.build('armed', attempts=3)
        self.sh()
        order = []
        for s in self.e.snapshots():
            order.append((os.path.exists(os.path.join(s, 'return-49/phase')), os.path.exists(os.path.join(s, 'migrating-618'))))
        self.assertEqual(order[0], (True, True))
        first_no_phase = next(i for i, (ph, g) in enumerate(order) if not ph)
        first_no_gate = next(i for i, (ph, g) in enumerate(order) if not g)
        self.assertLess(first_no_phase, first_no_gate)
        self.assertTrue(all(not ph for ph, g in order[first_no_phase:]))

    def test_a_phase_that_cannot_be_removed_keeps_the_gate(self):
        self.build('armed', attempts=3)
        self.extra_pre = 'rm() { return 1; }'
        os.environ['T5_NORM'] = '1'
        fk = os.path.join(self.e.fakes, 'rm')
        open(fk, 'w').write('#!/bin/sh\nexit 1\n')
        os.chmod(fk, 0o755)
        r = self.sh()
        os.remove(fk)
        self.assertEqual(r.returncode, 77)
        self.assertTrue(os.path.exists(os.path.join(self.e.store, 'migrating-618')))
        self.assertTrue(os.path.exists(os.path.join(self.e.store, 'return-49/phase')))

    def test_the_ramdisk_publishes_the_tools_it_has(self):
        self.assertEqual(self.sh('return_tools_list').stdout.split(), ['boot_b_writer', 'sig_verifier', 'channel_tool'])
        r = self.sh('FIT_WRITER=/nonexistent; SIG_VERIFIER=/nonexistent; return_tools_list')
        self.assertEqual(r.stdout.split(), ['channel_tool'])

    def test_the_tree_hash_is_computed_once_per_boot(self):
        self.build('armed')
        self.sh('rp_tree_check() { echo c >> %s.hashes; return 0; }; rp_tree_ok; rp_tree_ok; rp_tree_ok' % self.log)
        self.assertEqual(open(self.log + '.hashes').read().count('c'), 1)

    def test_init_calls_the_hook_once_and_the_region_parses(self):
        text = open(T.INIT).read()
        self.assertEqual(text.count('\nreturn_mode_hook\n'), 1)
        self.assertEqual(subprocess.run(['sh', '-n', T.INIT]).returncode, 0)
        self.assertNotIn('TODO(U16): the ramdisk return mode', text)


    # ---- fix round 2
    def test_a_requested_cancel_that_was_cut_finishes(self):                      # B1
        self.build('requested')
        self.e.put('migrating-618', 'id=t1\ndirection=return\nstate=cancelling')
        r = self.sh()
        self.assertEqual(r.returncode, 0, r.stdout)
        self.assertIn('handback=[1]', r.stdout)
        self.assertFalse(os.path.exists(os.path.join(self.e.store, 'return-49')))
        self.assertFalse(os.path.exists(os.path.join(self.e.store, 'migrating-618')))

    def fail_rm(self, pattern):
        fk = os.path.join(self.e.fakes, 'rm')
        open(fk, 'w').write('#!/bin/sh\nfor a; do case "$a" in *%s*) exit 1;; esac; done\nexec /bin/rm "$@"\n' % pattern)
        os.chmod(fk, 0o755)
        return fk

    def test_a_cancel_whose_cleanup_fails_keeps_the_gate_and_retries(self):       # B2
        for victim in ('fit.img', 'auth'):
            with self.subTest(victim):
                self.build('armed', attempts=3)
                fk = self.fail_rm(victim)
                r = self.sh()
                self.assertEqual(r.returncode, 77, r.stdout)
                st = self.e.get('migrating-618')
                self.assertIn('state=cancelling', st)
                self.assertTrue(os.path.exists(os.path.join(self.e.store, 'return-49', victim)))
                self.assertFalse(os.path.exists(os.path.join(self.e.store, 'return-49/phase')))
                # normal boot must not resume: the next boot retries the deletion, still failing -> still held
                r = self.sh()
                self.assertEqual(r.returncode, 77, r.stdout)
                self.assertIn('state=cancelling', self.e.get('migrating-618'))
                os.remove(fk)
                r = self.sh()
                self.assertRegex(r.stdout, r'ret=0 handback=\[1\]')
                self.assertFalse(os.path.exists(os.path.join(self.e.store, 'return-49')))
                self.assertFalse(os.path.exists(os.path.join(self.e.store, 'migrating-618')))

    def test_a_cancel_whose_rmdir_fails_keeps_the_gate(self):                    # B2
        self.build('armed', attempts=3)
        fk = os.path.join(self.e.fakes, 'rmdir')
        open(fk, 'w').write('#!/bin/sh\nexit 1\n')
        os.chmod(fk, 0o755)
        r = self.sh()
        os.remove(fk)
        self.assertEqual(r.returncode, 77, r.stdout)
        self.assertIn('state=cancelling', self.e.get('migrating-618'))
        r = self.sh()
        self.assertRegex(r.stdout, r'ret=0 handback=\[1\]')
        self.assertFalse(os.path.exists(os.path.join(self.e.store, 'migrating-618')))

    def test_the_whole_record_must_equal_the_old_or_the_target(self):             # B3
        mark = 'records-started id=t1 entry=wireless reuse=replacement old_active=b old_astate=installing old_tries=1'
        cases = [('a.state with a stray word', 'b', 'installing unexpected', '1'),
                 ('a.state target with a stray word', 'a', 'good extra', '1'),
                 ('active with a stray word', 'a x', 'installing', '1'),
                 ('tries stray', 'b', 'installing', '9 stray')]
        for name, active, astate, tries in cases:
            with self.subTest(name):
                self.build('records-started', reuse='replacement', active=active, astate=astate)
                self.e.put('tries', tries)
                self.e.put('return-49/phase', mark)
                before = self.e.dump()
                r = self.sh()
                self.assertRescueUntouched(r, before)
                self.assertNotIn('ubiwrite', self.calls())

    def test_the_records_phase_checks_the_whole_records_too(self):               # B3
        for name, astate in (('stray a.state', 'good extra'), ('trial', 'trial 2')):
            with self.subTest(name):
                self.build('records', active='a', astate=astate)
                self.e.put('tries', '0 back49')
                before = self.e.dump()
                r = self.sh()
                self.assertRescueUntouched(r, before)
                self.assertNotIn('ubiwrite', self.calls())

    def test_a_multiword_old_state_is_captured_whole_and_replays(self):          # B3
        self.build('armed', reuse='verified')
        self.e.put('slots/a.state', 'trial 2 txn=t9')
        self.e.put('return-49/phase', 'records-started id=t1 entry=wireless reuse=verified old_active=b old_astate=trial+2+txn=t9 old_tries=1')
        r = self.sh()
        self.assertEqual(self.records(), ('a', 'good', '0 back49'))
        self.assertEqual(self.e.get('slots/a.state'), 'good')
        # and rp_mark writes it that way
        self.build('a-valid', reuse='verified')
        self.e.put('slots/a.state', 'trial 2 txn=t9')
        self.sh('rp_mark')
        self.assertEqual(self.e.get('return-49/phase'),
                         'records-started id=t1 entry=wireless reuse=verified old_active=b old_astate=trial+2+txn=t9 old_tries=1')
        # a state with characters the mark cannot carry is not written
        self.e.put('return-49/phase', 'a-valid id=t1 entry=wireless reuse=verified')
        self.e.put('slots/a.state', 'trial 2 txn=t9;x')
        r = self.sh('rp_mark')
        self.assertEqual(r.returncode, 77)
        self.assertTrue(self.e.get('return-49/phase').startswith('a-valid'))


class Busybox(unittest.TestCase):
    BB = os.environ.get('TECHO5_BUSYBOX', '')

    @unittest.skipUnless(os.path.exists(BB), 'set TECHO5_BUSYBOX to the ramdisk busybox')
    def test_every_applet_option_the_return_mode_uses_exists_in_the_ramdisk_busybox(self):
        text = open(T.INIT).read()
        region = text[text.index('# --- t5-return begin'):text.index('# --- t5-return end')]
        for cmd in ('sed -n 1p /dev/null', 'sed -n s/a/b/p /dev/null', 'grep -Eq x /dev/null', 'cmp -s /dev/null /dev/null',
                    'sort /dev/null', 'find . ! -type d', 'readlink /nonexistent', 'wc -c /dev/null', 'tr -d x /dev/null',
                    'cut -d x -f1 /dev/null', 'head -c 1 /dev/null', 'dd if=/dev/null bs=4096 count=0',
                    'sha256sum /dev/null', 'rmdir /nonexistent'):
            r = subprocess.run([self.BB] + cmd.split(), capture_output=True, text=True, stdin=subprocess.DEVNULL)
            self.assertNotIn('unrecognized option', r.stderr, cmd)
            self.assertNotIn('invalid option', r.stderr, cmd)
        for word in ('reboot -f', 'grep -Eq', 'cmp -s', 'find . ! -type d'):
            self.assertIn(word, region)
        # the marker regex also works with the ramdisk grep
        line = 'records-started id=t1 entry=wireless reuse=verified old_active=b old_astate=good old_tries=1'
        rx = '^records-started( id=[A-Za-z0-9._-]+)? entry=(wireless|streamed) reuse=(verified|replacement) old_active=(a|b|none) old_astate=[A-Za-z0-9._=+-]+ old_tries=[A-Za-z0-9._=+-]+$'
        self.assertEqual(subprocess.run([self.BB, 'grep', '-Eq', rx], input=line + '\n', text=True).returncode, 0)
        self.assertNotEqual(subprocess.run([self.BB, 'grep', '-Eq', rx], input=line + ' x=1\n', text=True).returncode, 0)


if __name__ == '__main__':
    unittest.main()
