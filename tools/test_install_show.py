#!/usr/bin/env python3
"""Offline tests for install-show.py: no unit, no network.

    python3 tools/test_install_show.py

The unlock check before the flash (#168) and what the wait for the rescue console says about where
the unit is (#166), with adb and fastboot stood in for.
"""
import contextlib
import errno
import hashlib
import http.client
import importlib.util
import io
import os
import socket
import ssl
import sys
import tempfile
import time
import types
import unittest
import urllib.error
from unittest import mock

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location('install_show', os.path.join(HERE, 'install-show.py'))
inst = importlib.util.module_from_spec(spec)
spec.loader.exec_module(inst)
lib = sys.modules.get('techo5lib') or __import__('techo5lib')

IDS = ('1d6b', '0104')


class Getvar(unittest.TestCase):
    def test_answer(self):
        out = 'kaeru-version: 2.0.0\nFinished. Total time: 0.001s'
        self.assertEqual(inst.getvar(out, 'kaeru-version'), '2.0.0')

    def test_bootloader_prefix(self):
        self.assertEqual(inst.getvar('(bootloader) unlock_status: true\nOKAY', 'unlock_status'), 'true')

    def test_no_answer(self):
        out = "getvar:kaeru-version FAILED (remote: 'GetVar Variable Not found')\nFinished. Total time: 0.001s"
        self.assertEqual(inst.getvar(out, 'kaeru-version'), '')
        self.assertEqual(inst.getvar('kaeru-version:\nFinished.', 'kaeru-version'), '')


class ScriptFastboot:
    """A fastboot stood in for by a short Python script, run as the real one would be."""
    serial = 'SERIAL1'

    def __init__(self, script):
        self.base = [sys.executable, '-c', script]


class FastbootGetvar(unittest.TestCase):
    def test_answer(self):
        fb = ScriptFastboot('import sys; print("kaeru-version: 2.0.0"); print("Finished.")')
        self.assertEqual(inst.fastboot_getvar(fb, 'kaeru-version'), '2.0.0')

    def test_asked_of_the_unit(self):
        fb = ScriptFastboot('import sys; print("unlock_status: " + " ".join(sys.argv[1:]))')
        self.assertEqual(inst.fastboot_getvar(fb, 'unlock_status'), '-s SERIAL1 getvar unlock_status')

    def test_no_answer_in_time_is_not_reported(self):
        # A bootloader that sits on the question must not hold up the install for good.
        fb = ScriptFastboot('import time; time.sleep(30)')
        with contextlib.redirect_stdout(io.StringIO()) as out:
            self.assertEqual(inst.fastboot_getvar(fb, 'kaeru-version', seconds=1), '')
        self.assertIn('no answer', out.getvalue())


class FastbootNudge(unittest.TestCase):
    """A continue sent to a unit that left fastboot between the check and the command waits for it
    forever; the nudge gives up after its time and the install carries on (#257)."""

    def test_a_continue_nobody_answers_gives_up(self):
        fb = lib.Fastboot.__new__(lib.Fastboot)
        fb.serial, fb.base = 'SERIAL1', [sys.executable, '-c', 'import time; time.sleep(30)']
        start = time.time()
        code, out = fb.run('continue', timeout=1)
        self.assertEqual(code, -1)
        self.assertIn('no answer', out)
        self.assertLess(time.time() - start, 10)

    def test_an_answer_comes_back(self):
        fb = lib.Fastboot.__new__(lib.Fastboot)
        fb.serial, fb.base = 'SERIAL1', [sys.executable, '-c', 'print("resuming boot")']
        self.assertEqual(fb.run('continue', timeout=10), (0, 'resuming boot'))


class UnlockProblem(unittest.TestCase):
    def test_tested_unlock_passes(self):
        self.assertEqual(inst.unlock_problem('cronos', '2.0.0', 'true'), '')

    def test_no_answer_passes(self):
        # The tested unlock not naming itself is no reason to stop.
        self.assertEqual(inst.unlock_problem('cronos', '', ''), '')
        self.assertEqual(inst.unlock_problem('cronos', '', 'true'), '')

    def test_tested_unlock_with_a_build_tag_passes(self):
        # The genuine amonet-cronos v2.0.1 reports its version with a build tag (#257).
        self.assertEqual(inst.unlock_problem('cronos', '2.0.0-g7b11500', 'true'), '')
        self.assertIn('kaeru-version 2.0.01', inst.unlock_problem('cronos', '2.0.01', 'true'))

    def test_other_kaeru_stops(self):
        self.assertIn('kaeru-version 1.3', inst.unlock_problem('cronos', '1.3', 'true'))

    def test_old_unlock_stops(self):
        self.assertIn('unlock_status: false', inst.unlock_problem('cronos', '', 'false'))

    def test_help_says_what_was_written(self):
        self.assertIn('Nothing has been written', inst.unlock_help('S'))
        self.assertIn('refused the image', inst.unlock_help('S', refused=True))
        self.assertIn('fastboot -s S continue', inst.unlock_help('S'))

    def test_other_boards_not_checked(self):
        for dev in ('checkers', 'crown'):
            self.assertEqual(inst.unlock_problem(dev, '1.3', 'false'), '')


class FakeAdb:
    def __init__(self, state):
        self._state = state

    def state(self):
        return self._state


class FakeFastboot:
    serial = 'SERIAL1'

    def __init__(self, present):
        self._present = present

    def present(self):
        return self._present


def usb_tree(root, name, ids, tty=False):
    d = os.path.join(root, name)
    os.makedirs(d)
    for f, v in zip(('idVendor', 'idProduct'), ids):
        with open(os.path.join(d, f), 'w') as fh:
            fh.write(v + '\n')
    if tty:
        os.makedirs(os.path.join(d, name + '-1.0', 'tty', 'ttyACM0'))


class Whereabouts(unittest.TestCase):
    def test_twrp(self):
        self.assertIn('TWRP', inst.unit_whereabouts(FakeAdb('recovery'), FakeFastboot(False), IDS))

    def test_android(self):
        self.assertIn('LineageOS', inst.unit_whereabouts(FakeAdb('device'), FakeFastboot(False), IDS))

    def test_fastboot(self):
        h = inst.unit_whereabouts(FakeAdb(''), FakeFastboot(True), IDS)
        self.assertIn('fastboot -s SERIAL1 continue', h)

    @unittest.skipUnless(sys.platform.startswith('linux'), 'reads /sys/bus/usb on Linux')
    def test_nothing(self):
        if inst.usb_without_port(IDS):
            self.skipTest('a console without a port is plugged into this computer')
        self.assertEqual(inst.unit_whereabouts(FakeAdb(''), FakeFastboot(False), IDS), '')

    def test_usb_without_port(self):
        with tempfile.TemporaryDirectory() as root:
            self.assertFalse(inst.usb_without_port(IDS, root))
            usb_tree(root, '1-1', ('18d1', '4ee7'))
            self.assertFalse(inst.usb_without_port(IDS, root))
            usb_tree(root, '1-2', IDS, tty=True)
            self.assertFalse(inst.usb_without_port(IDS, root))
            usb_tree(root, '1-3', IDS)
            self.assertTrue(inst.usb_without_port(IDS, root))

    def test_screen_hint_covers_both_screens(self):
        self.assertIn('color bars', inst.SCREEN_HINT)
        self.assertIn('RESCUE', inst.SCREEN_HINT)


class FakeRelease:
    def __init__(self, version, names):
        self.version = version
        self.names = names

    def signed(self, name):
        return {'sha256': 'x'} if name in self.names else None

    def asset(self, name):
        return '/work/' + name


class BootImage(unittest.TestCase):
    def setUp(self):
        self.saved = (inst.fetch_json, inst.Release)
        self.pages = {}
        self.urls = []

        def fetch_json(url):
            self.urls.append(url)
            page = int(url.split('&page=')[1])
            if isinstance(self.pages.get(page), Exception):
                raise self.pages[page]
            return self.pages.get(page, [])
        inst.fetch_json = fetch_json
        inst.Release = lambda repo, tag, work: FakeRelease(tag, ['techo5-boot-crown-%s.img' % tag])

    def tearDown(self):
        inst.fetch_json, inst.Release = self.saved

    def test_walks_past_the_first_page(self):
        self.pages[1] = [{'tag_name': 'v1.2.%d' % n, 'assets': []} for n in range(30, 10, -1)]
        self.pages[2] = [{'tag_name': 'v1.2.10', 'assets': [{'name': 'techo5-boot-crown-v1.2.10.img'}]}]
        got = inst.boot_image(FakeRelease('v1.2.40', []), '/work', 'crown')
        self.assertEqual(got, '/work/techo5-boot-crown-v1.2.10.img')
        self.assertEqual(len(self.urls), 3)

    def test_own_image_needs_no_list(self):
        rel = FakeRelease('v1.2.40', ['techo5-boot-crown-v1.2.40.img'])
        self.assertEqual(inst.boot_image(rel, '/work', 'crown'), '/work/techo5-boot-crown-v1.2.40.img')
        self.assertEqual(self.urls, [])

    def test_unreadable_list_says_so(self):
        self.pages[1] = lib.urllib.error.HTTPError('u', 403, 'rate limit exceeded', {}, None)
        with self.assertRaises(lib.Fail) as c:
            inst.boot_image(FakeRelease('v1.2.40', []), '/work', 'crown')
        self.assertIn('could not be read', str(c.exception))
        self.assertIn('60 requests an hour', str(c.exception))
        self.assertIn('--boot', str(c.exception))


class LockedBootloader(unittest.TestCase):
    def test_the_text_fastboot_prints(self):
        self.assertTrue(inst.locked_bootloader("FAILED (remote: 'the command you input is restricted on locked hw')"))
        self.assertFalse(inst.locked_bootloader('FAILED (remote: image is not a boot image)'))
        self.assertFalse(inst.locked_bootloader(None))

    def test_help_points_to_the_unlock(self):
        text = inst.locked_help('Echo Show 5 1st gen')
        self.assertIn('unlock is not done, or did not take', text)
        self.assertIn('docs/install.md#unlock-the-bootloader-first', text)
        self.assertIn('Nothing has been written', text)


class FakeConsole:
    """A console stood in for: answers is what each run gives in turn (None for no answer), gone what
    the first run leaves in console.gone."""
    waiting_hint = staticmethod(lambda: '')
    blocked = ''

    def __init__(self, answers, gone=''):
        self.answers, self.asked, self.gone = list(answers), [], gone

    def run(self, command, wait=8):
        self.asked.append(command)
        self.gone = ''
        return self.answers.pop(0) if self.answers else None


class StoreFailed(unittest.TestCase):
    def fail_text(self, console, erased, o=None, seconds=180):
        with tempfile.TemporaryDirectory() as d, contextlib.redirect_stdout(io.StringIO()):
            with self.assertRaises(lib.Fail) as c:
                inst.store_failed(console, d, 'making the slot store', o, erased, 'WAY-BACK', seconds)
            text = str(c.exception)
            saved = os.path.exists(os.path.join(d, 'slot-store-restart.txt'))
        return text, saved

    def test_a_restart_is_said_as_one_and_the_evidence_saved(self):
        console = FakeConsole(['pstore lines\n----- rescue.log\nlog'], gone='port went away')
        text, saved = self.fail_text(console, 'yes')
        self.assertIn('the unit restarted, or its USB went away, while making the slot store (port went away)', text)
        self.assertIn('is erased', text)
        self.assertIn('#if-the-install-stops-at-the-slot-store', text)
        self.assertIn('slot-store-restart.txt', text)
        self.assertNotIn('None', text)
        self.assertTrue(saved)
        self.assertIn('console-ramoops', console.asked[0])
        self.assertIn('/data/techo5-linux/rescue.log', console.asked[0])

    def test_nothing_erased_says_how_to_go_back(self):
        text, _ = self.fail_text(FakeConsole([], gone='gone'), '', seconds=0)
        self.assertIn('Nothing was erased yet', text)
        self.assertIn('WAY-BACK', text)
        self.assertNotIn('finish the install by hand', text)

    def test_the_erasing_step_may_have_erased(self):
        text, _ = self.fail_text(FakeConsole([], gone='gone'), 'maybe', seconds=0)
        self.assertIn('may already be erased', text)

    def test_a_unit_that_never_comes_back_gets_the_by_hand_commands(self):
        text, saved = self.fail_text(FakeConsole([], gone='gone'), 'yes', seconds=0)
        self.assertIn('did not come back', text)
        self.assertIn('mount -t pstore', text)
        self.assertFalse(saved)

    def test_a_failure_without_a_restart_shows_the_output(self):
        text, _ = self.fail_text(FakeConsole([]), 'yes', o='mkfs said no')
        self.assertIn('making the slot store failed:\nmkfs said no', text)
        self.assertIn('finish the install by hand', text)


class NoFastboot:
    @staticmethod
    def present():
        return False


class RescueTimeout(unittest.TestCase):
    """A rescue console that never answers (#729): the install has erased nothing by then, and the
    message says so, with the cause when the console could not be opened and the two ways on."""

    def fail_text(self, console, los_boot):
        with self.assertRaises(lib.Fail) as c, contextlib.redirect_stdout(io.StringIO()):
            inst.wait_for_rescue(console, FakeAdb(''), NoFastboot, [False], los_boot, seconds=0)
        return str(c.exception)

    def test_a_console_that_cannot_be_opened_names_the_cause_and_says_nothing_was_erased(self):
        console = lib.Console('SERIAL1', IDS)
        console.blocked = '/dev/ttyACM0: Permission denied'
        with tempfile.TemporaryDirectory() as d:
            los_boot = os.path.join(d, 'boot-lineage.img')
            open(los_boot, 'wb').close()
            text = self.fail_text(console, los_boot)
        self.assertIn('timed out after 0 s waiting for the rescue console on USB', text)
        self.assertIn('/dev/ttyACM0: Permission denied', text)
        self.assertIn("'dialout'", text)
        self.assertIn('ModemManager', text)
        self.assertIn('Nothing was erased', text)
        self.assertIn('#if-the-install-stops-at-the-slot-store', text)
        self.assertIn('fastboot flash boot ' + los_boot, text)
        self.assertEqual(text.count('dialout'), 1)

    def test_without_the_backup_it_points_to_where_backups_go(self):
        text = self.fail_text(FakeConsole([]), '/nonexistent/boot-lineage.img')
        self.assertIn('Nothing was erased', text)
        self.assertIn('backups/<serial>/boot-lineage.img', text)
        self.assertNotIn('/nonexistent/', text)


class FirstBoot(unittest.TestCase):
    def watch(self, answers):
        console = FakeConsole(answers)
        with contextlib.redirect_stdout(io.StringIO()):
            return inst.first_boot(console, NoFastboot, [False], seconds=1, every=0)

    def test_daemon_seen_is_up(self):
        self.assertFalse(self.watch(['slot=- daemon=-', 'slot=a- daemon=123-']))

    def test_slot_started_then_console_gone_is_probably_up(self):
        self.assertTrue(self.watch(['slot=- daemon=-', 'slot=a- daemon=-']))

    def test_back_in_rescue_is_a_failure(self):
        with self.assertRaises(lib.Fail):
            self.watch(['slot=a- daemon=-', 'slot=- daemon=-'])

    def test_never_seen_is_a_failure(self):
        with self.assertRaises(lib.Fail):
            self.watch([])

    def test_slot_a_without_its_daemon_to_the_end_is_a_failure(self):
        # The console answers to the end, so it did not go away: the daemon never started.
        class Stuck(FakeConsole):
            def run(self, command, wait=8):
                return 'slot=a- daemon=-'
        with self.assertRaises(lib.Fail), contextlib.redirect_stdout(io.StringIO()):
            inst.first_boot(Stuck([]), NoFastboot, [False], seconds=1, every=0)


class DownloadChecked(unittest.TestCase):
    """A download that comes out wrong is tried once more, and the error says how much arrived (#393)."""

    def fetch_with(self, bodies, want):
        served = list(bodies)
        old = lib._open
        lib._open = lambda url: contextlib.closing(io.BytesIO(served.pop(0)))
        self.addCleanup(setattr, lib, '_open', old)
        out = os.path.join(tempfile.mkdtemp(), 'image.gz')
        with contextlib.redirect_stdout(io.StringIO()):
            lib.download_checked('https://example.invalid/image.gz', out, hashlib.sha256(want).hexdigest())
        return out

    def test_a_second_try_that_comes_out_right_is_kept(self):
        out = self.fetch_with([b'cut', b'whole image'], b'whole image')
        with open(out, 'rb') as f:
            self.assertEqual(f.read(), b'whole image')

    def test_two_wrong_says_how_much_arrived(self):
        with self.assertRaises(lib.Fail) as e:
            self.fetch_with([b'cut', b'cut'], b'whole image')
        self.assertIn('3 bytes arrived', str(e.exception))


class TrustedRoots(unittest.TestCase):
    """GitHub's certificate passes beside an expired copy of its root (techo5-dot#215)."""

    # SHA-256 of ISRG Root X1 and X2, from letsencrypt.org/certificates.
    ROOTS = {'96bcec06264976f37460779acf28c5a7cfe8a3c0aae11a8ffcee05c0bddf08c6',
             '69729b8e15a86efc177a57afb7171dfc64add28c2fca8cf1507e34453ccb1470'}

    def test_downloads_trust_the_good_roots_and_still_check(self):
        with mock.patch.object(lib.ssl, 'create_default_context', lambda: ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)):
            context = lib._trust()  # a computer with no certificates of its own
        self.assertEqual({hashlib.sha256(c).hexdigest() for c in context.get_ca_certs(binary_form=True)}, self.ROOTS)
        self.assertEqual(context.verify_mode, ssl.CERT_REQUIRED)
        self.assertTrue(context.check_hostname)

    def test_a_download_uses_them(self):
        with mock.patch.object(lib.urllib.request, 'urlopen') as urlopen:
            lib._open('https://example.com/x')
        self.assertEqual(urlopen.call_args.kwargs['context'].verify_mode, ssl.CERT_REQUIRED)
        self.assertGreaterEqual(len(urlopen.call_args.kwargs['context'].get_ca_certs()), 2)


class DownloadRetries(unittest.TestCase):
    """A download that fails on the way is tried again, then ends with a plain message."""

    URL = 'https://example.invalid/model.tflite'

    def setUp(self):
        self.asked, self.waited = 0, []
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        self.out = os.path.join(self.dir.name, 'model.tflite')

    def serve(self, answers, call):
        """call() with each answer served in turn, the last one for good: bytes, or an error to raise."""
        def answer(url):
            a = answers[min(self.asked, len(answers) - 1)]
            self.asked += 1
            if isinstance(a, Exception):
                raise a
            return contextlib.closing(a if hasattr(a, 'read') else io.BytesIO(a))
        with mock.patch.object(lib, '_open', answer), mock.patch.object(lib.time, 'sleep', self.waited.append), \
                contextlib.redirect_stdout(io.StringIO()):
            return call()

    def http(self, code):
        e = urllib.error.HTTPError(self.URL, code, 'no', {}, io.BytesIO())
        self.addCleanup(e.close)
        return e

    def checked(self):
        lib.download_checked(self.URL, self.out, hashlib.sha256(b'model').hexdigest())

    def test_a_passing_failure_is_tried_again(self):
        for e in (self.http(503), self.http(429), TimeoutError('timed out'), socket.timeout('timed out'),
                  ConnectionResetError('reset'), http.client.IncompleteRead(b'mo'),
                  urllib.error.URLError(socket.gaierror('no name')),
                  urllib.error.URLError(OSError(errno.ENETUNREACH, 'Network is unreachable')),
                  urllib.error.URLError(OSError(errno.EHOSTUNREACH, 'No route to host'))):
            with self.subTest(e=repr(e)):
                self.asked, self.waited = 0, []
                self.assertEqual(self.serve([e, b'model'], lambda: lib.fetch(self.URL)), b'model')
                self.assertEqual((self.asked, self.waited), (2, [lib.DOWNLOAD_WAITS[0]]))

    def test_a_busy_server_ends_with_a_plain_message(self):
        for call in (lambda: lib.fetch(self.URL), lambda: lib.download(self.URL, self.out), self.checked):
            self.asked, self.waited = 0, []
            with self.assertRaises(lib.Fail) as e:
                self.serve([self.http(503)], call)
            self.assertIn('run this again', str(e.exception))
            self.assertIn('503', str(e.exception))
            self.assertEqual(e.exception.code, 503)
            self.assertEqual(self.waited, list(lib.DOWNLOAD_WAITS))
            self.assertEqual(self.asked, len(lib.DOWNLOAD_WAITS) + 1)
            self.assertFalse(os.path.exists(self.out))

    def test_a_missing_file_a_refused_certificate_or_a_wrong_address_is_not(self):
        for e in (self.http(404), self.http(403), urllib.error.URLError(ssl.SSLCertVerificationError('refused')),
                  urllib.error.URLError('unknown url type: htps')):
            self.asked = 0
            with self.assertRaises(type(e)):
                self.serve([e], lambda: lib.fetch(self.URL))
            self.assertEqual((self.asked, self.waited), (1, []))

    def test_a_connection_that_drops_partway_starts_the_file_over(self):
        class Drops(io.BytesIO):
            def read(self, n=-1):
                got = super().read(n)
                if not got:
                    raise ConnectionResetError('reset')
                return got
        self.serve([Drops(b'mod'), b'model'], self.checked)
        with open(self.out, 'rb') as f:
            self.assertEqual(f.read(), b'model')
        self.assertEqual(self.asked, 2)

    def test_a_full_disk_is_not_the_servers_fault(self):
        with mock.patch.object(lib.shutil, 'copyfileobj', side_effect=OSError(28, 'No space left on device')):
            with self.assertRaises(OSError):
                self.serve([b'model'], lambda: lib.download(self.URL, self.out))
        self.assertEqual((self.asked, self.waited), (1, []))


class GiftInstall(unittest.TestCase):
    def run_main(self, *argv):
        old = sys.argv
        sys.argv = ['install-show.py'] + list(argv)
        try:
            inst.main()
        except lib.Fail as e:
            return str(e)
        finally:
            sys.argv = old

    def test_cannot_be_combined_with_name_wifi_or_key(self):
        for extra in (['--name', 'Kitchen'], ['--wifi', 'Net'], ['--wifi-passphrase-file', 'p.txt'],
                      ['--key-file', 'k.key']):
            err = self.run_main('--for-someone-else', *extra)
            self.assertIn('--for-someone-else', err or '', extra)
            self.assertIn(extra[0], err, extra)

    def test_gift_writes_the_marker_and_no_name_key_or_wifi(self):
        cmd = inst.provision_command(True, None, None, None, None)
        self.assertIn('/data/misc/techo5/firstrun', cmd)   # echod's layout.StateDir on the Shows
        # an earlier install's name, key and networks are removed; the configuration holds no network
        self.assertIn('rm -f /data/misc/techo5/name /data/misc/techo5/psk /data/techo5-linux/wifi.conf', cmd)
        self.assertIn('/data/techo5-linux/wpa_supplicant.conf', cmd)
        self.assertIn('ctrl_interface=/run/wpa update_config=0', cmd)
        self.assertNotIn('network={', cmd)
        self.assertNotIn('> /data/misc/techo5/name', cmd)
        self.assertNotIn('> /data/misc/techo5/psk', cmd)

    def test_usual_install_writes_name_and_key_and_no_marker(self):
        cmd = inst.provision_command(False, 'Kitchen', 'KEY', None, None)
        self.assertIn('/data/misc/techo5/name', cmd)
        self.assertIn('/data/misc/techo5/psk', cmd)
        self.assertNotIn('firstrun', cmd)

    def test_gift_still_takes_an_ssh_key(self):
        cmd = inst.provision_command(True, None, None, 'ssh-ed25519 AAAA', None)
        self.assertIn('firstrun', cmd)
        self.assertIn('authorized_keys', cmd)



class LetHomeAssistantAdd(unittest.TestCase):
    run_main = GiftInstall.run_main

    def test_cannot_be_combined_with_a_key_or_a_gift(self):
        for extra in (['--key-file', 'k.key'], ['--for-someone-else']):
            err = self.run_main('--let-home-assistant-add', *extra)
            self.assertIn('--let-home-assistant-add', err or '', extra)
            self.assertIn(extra[0], err, extra)

    def test_writes_the_name_and_the_marker_and_no_key(self):
        cmd = inst.provision_command(False, 'Kitchen', None, 'ssh-ed25519 AAAA', ('6e6574', '00'), let_add=True)
        self.assertIn('> /data/misc/techo5/name', cmd)
        self.assertIn(': > /data/misc/techo5/adopt-on-first-start', cmd)   # api/adopt_first.go's marker
        # a key from an earlier install would make echod ignore the marker
        self.assertIn('rm -f /data/misc/techo5/psk', cmd)
        self.assertNotIn('> /data/misc/techo5/psk', cmd)
        self.assertNotIn('firstrun', cmd)
        self.assertIn('authorized_keys', cmd)
        self.assertIn('wpa_supplicant.conf', cmd)

    def test_usual_install_writes_no_marker(self):
        cmd = inst.provision_command(False, 'Kitchen', 'KEY', None, None)
        self.assertNotIn('adopt-on-first-start', cmd)

    def test_needs_a_release_whose_daemon_knows_the_marker(self):
        on, off = types.SimpleNamespace(let_home_assistant_add=True), types.SimpleNamespace(let_home_assistant_add=False)
        least = 'v%d.%d.%d' % lib.LET_ADD_MIN_RELEASE
        older = 'v%d.%d.%d' % (lib.LET_ADD_MIN_RELEASE[:2] + (lib.LET_ADD_MIN_RELEASE[2] - 1,))
        for v in (older, 'v1.2.22', 'v0.0.0-dev', 'spot-v9.9.9'):
            with self.assertRaisesRegex(lib.Fail, least, msg=v):
                lib.check_let_add_release(on, v)
        lib.check_let_add_release(on, least)
        lib.check_let_add_release(on, 'v%d.%d.%d' % (lib.LET_ADD_MIN_RELEASE[0] + 1, 0, 0))
        lib.check_let_add_release(on, None)       # images of one's own: a note, not a stop
        lib.check_let_add_release(off, older)     # without the switch any release will do


class MdevConfParity(unittest.TestCase):
    def test_mdev_conf_and_shared_devices(self):
        here = os.path.dirname(os.path.abspath(__file__))
        with open(os.path.join(here, 'linux', 'rootfs', 'etc', 'mdev.conf'), encoding='utf-8') as f:
            rules = {line.split()[0]: line.split()[1:] for line in f if line.strip() and not line.startswith('#')}
        for dev in ('null', 'zero', 'full', 'random', 'urandom', 'tty', 'ptmx'):
            self.assertEqual(rules.get(dev), ['0:0', '666'], dev)
        # The kbase GPU node stays root's only, and first, as mdev applies the first rule that matches.
        self.assertEqual(rules.get('mali0'), ['0:0', '600'])
        self.assertEqual(next(iter(rules)), 'mali0')
        for script in (('linux', 'rootfs', 'etc', 'techo5', 'boot.sh'), ('linux', 'techo5-lib.sh')):
            with open(os.path.join(here, *script), encoding='utf-8') as f:
                self.assertIn('chmod 666 /dev/null /dev/zero /dev/full /dev/random /dev/urandom /dev/tty /dev/ptmx',
                              f.read())
        for builder in (('linux', 'build-image.sh'), ('linux', 'athena', 'mkstore.sh'),
                        ('linux', 'skylight', 'mkstore.sh'), ('linux', 'thinksmart', 'mkstore.sh')):
            with open(os.path.join(here, *builder), encoding='utf-8') as f:
                self.assertIn('mdev.conf', f.read(), builder)

    def test_builders_clear_dev_after_apk(self):
        here = os.path.dirname(os.path.abspath(__file__))
        for store in (('linux', 'athena', 'mkstore.sh'), ('linux', 'skylight', 'mkstore.sh'),
                      ('linux', 'thinksmart', 'mkstore.sh')):
            with open(os.path.join(here, *store), encoding='utf-8') as f:
                src = f.read()
            apk_at = src.rfind('"$APK"')
            clear_at = src.find('rm -rf "$R/dev" && install -d "$R/dev"')
            mkfs_at = src.find('\nmke2fs ')
            self.assertGreater(apk_at, 0, store)
            self.assertGreater(clear_at, apk_at, store)
            self.assertGreater(mkfs_at, clear_at, store)
        with open(os.path.join(here, 'linux', 'mkrootfs.sh'), encoding='utf-8') as f:
            src = f.read()
        apk_at = src.rfind('$APK')
        clear_at = src.find('rm -rf "$R/dev"\nmkdir -p "$R/store"')
        self.assertGreater(apk_at, 0)
        self.assertGreater(clear_at, apk_at)

    def test_fetch_inputs_prunes_stale_apks(self):
        import importlib.util
        here = os.path.dirname(os.path.abspath(__file__))
        spec = importlib.util.spec_from_file_location('fetch_inputs', os.path.join(here, 'fetch-inputs.py'))
        fi = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(fi)
        with tempfile.TemporaryDirectory() as d:
            apks = os.path.join(d, 'apks')
            apks312 = os.path.join(d, 'apks312')
            os.makedirs(apks)
            os.makedirs(apks312)
            for p in (os.path.join(apks, 'stale-1.0-r0.apk'), os.path.join(apks312, 'old-1.0-r0.apk')):
                open(p, 'wb').close()
            lst = os.path.join(d, 'packages.txt')
            with open(lst, 'w') as f:
                f.write('dropbear-2026.91-r0.apk\nwpa_supplicant-2.9-r8.apk\n')

            def fake_get_apk(filename, dest, branch='v3.24', arch='armv7'):
                os.makedirs(dest, exist_ok=True)
                out = os.path.join(dest, filename)
                open(out, 'wb').close()
                return out

            fi.get_apk = fake_get_apk
            keep = {}
            fi.get_list(lst, apks, d, keep)
            fi.keep_apk(keep, fi.get_apk('libgcc-15.2.0-r5.apk', apks))
            fi.prune_apks(keep)
            self.assertEqual(sorted(os.listdir(apks)), ['dropbear-2026.91-r0.apk', 'libgcc-15.2.0-r5.apk'])
            self.assertEqual(sorted(os.listdir(apks312)), ['wpa_supplicant-2.9-r8.apk'])


class ResolveLineageZip(unittest.TestCase):
    def test_expands_tilde_and_direct_path(self):
        with tempfile.TemporaryDirectory() as d:
            z = os.path.join(d, 'lineage-18.1-20260904-UNOFFICIAL-cronos.zip')
            open(z, 'wb').close()
            old_home = os.environ.get('HOME')
            os.environ['HOME'] = d
            try:
                self.assertEqual(inst.resolve_lineage_zip('~/lineage-18.1-20260904-UNOFFICIAL-cronos.zip', search_dirs=[]), z)
            finally:
                if old_home is None:
                    os.environ.pop('HOME', None)
                else:
                    os.environ['HOME'] = old_home

    def test_bare_filename_single_match_in_downloads_or_parent(self):
        with tempfile.TemporaryDirectory() as d:
            dl = os.path.join(d, 'Downloads')
            parent = os.path.join(d, 'parent')
            os.makedirs(dl)
            os.makedirs(parent)
            name = 'lineage-18.1-20260904-UNOFFICIAL-cronos.zip'
            target = os.path.join(dl, name)
            open(target, 'wb').close()
            with contextlib.redirect_stdout(io.StringIO()) as out:
                got = inst.resolve_lineage_zip(name, search_dirs=[dl, parent])
            self.assertEqual(got, target)
            self.assertIn('found ' + name, out.getvalue())

    def test_bare_filename_ambiguous_matches_stops(self):
        with tempfile.TemporaryDirectory() as d:
            dl = os.path.join(d, 'Downloads')
            parent = os.path.join(d, 'parent')
            os.makedirs(dl)
            os.makedirs(parent)
            name = 'lineage-18.1-20260904-UNOFFICIAL-cronos.zip'
            open(os.path.join(dl, name), 'wb').close()
            open(os.path.join(parent, name), 'wb').close()
            with self.assertRaises(lib.Fail) as ctx:
                inst.resolve_lineage_zip(name, search_dirs=[dl, parent])
            self.assertIn('more than one', str(ctx.exception))
            self.assertIn('--lineage-zip', str(ctx.exception))

    def test_missing_placeholder_hints_found_20260904_and_warns_20261014(self):
        with tempfile.TemporaryDirectory() as d:
            dl = os.path.join(d, 'Downloads')
            os.makedirs(dl)
            good = os.path.join(dl, 'lineage-18.1-20260904-UNOFFICIAL-cronos.zip')
            newer = os.path.join(dl, 'lineage-18.1-20261014-UNOFFICIAL-cronos.zip')
            open(good, 'wb').close()
            open(newer, 'wb').close()
            with self.assertRaises(lib.Fail) as ctx:
                inst.resolve_lineage_zip('lineage-18.1-XXXXXXXX-UNOFFICIAL-cronos.zip', search_dirs=[dl])
            msg = str(ctx.exception)
            self.assertIn('--lineage-zip', msg)
            self.assertIn(good, msg)
            self.assertIn('20261014 build (too new', msg)
            self.assertIn('lineage-18.1-cronos-v0.4', msg)


class BootLogoMultiEntryAndRestore(unittest.TestCase):
    def _make_kaeru(self, length=8192, offset=1024, fill=b'\x11'):
        with open(inst.LOGO_FILE, 'rb') as f:
            logo = f.read()
        stock = bytearray(fill * length)
        stock[offset:offset + len(logo)] = b'\x22' * len(logo)
        patched = bytearray(stock)
        patched[offset:offset + len(logo)] = logo
        entry = dict(offset=offset, length=length,
                     stock=hashlib.sha256(bytes(stock)).hexdigest(),
                     logo=hashlib.sha256(bytes(patched)).hexdigest())
        return bytes(stock), bytes(patched), entry

    def test_put_logo_matches_second_entry_and_verifies_flash(self):
        stock1, _, e1 = self._make_kaeru(fill=b'\x33')
        stock2, patched2, e2 = self._make_kaeru(fill=b'\x44')
        expdb = bytearray(stock2 + b'\x00' * 4096)

        class MemAdb:
            def __init__(self):
                self.flash = bytearray(expdb)
                self.files = {}

            def sh(self, cmd):
                if 'PARTNAME=expdb' in cmd:
                    return '/sys/class/block/mmcblk0p7/uevent'
                if cmd.startswith('test -d /data/local/tmp'):
                    return 'yes'
                if cmd.startswith('sha256sum /dev/block/mmcblk0p7'):
                    return hashlib.sha256(bytes(self.flash)).hexdigest() + '  /dev/block/mmcblk0p7'
                if cmd.startswith('sha256sum /data/local/tmp/techo5-logo.bin'):
                    return hashlib.sha256(self.files['/data/local/tmp/techo5-logo.bin']).hexdigest() + '  logo'
                if cmd.startswith('dd if=') and ' seek=' in cmd:
                    assert 'conv=' not in cmd, 'TWRP dd refuses conv=: %r' % cmd
                    logo = self.files.pop('/data/local/tmp/techo5-logo.bin')
                    self.flash[e2['offset']:e2['offset'] + len(logo)] = logo
                    return ''
                return ''

            def push(self, src, dst):
                with open(src, 'rb') as f:
                    self.files[dst] = f.read()

            def exec_out_to_file(self, cmd, out):
                assert 'drop_caches' not in cmd
                with open(out, 'wb') as f:
                    f.write(bytes(self.flash[:8192]))

        with tempfile.TemporaryDirectory() as d:
            with open(os.path.join(d, 'p7-expdb.img'), 'wb') as f:
                f.write(bytes(expdb))
            old = inst.LOGO_KAERU.get('cronos')
            inst.LOGO_KAERU['cronos'] = (e1, e2)
            try:
                adb = MemAdb()
                res = inst.put_logo(adb, d, 'cronos')
                self.assertIn('written into expdb (p7) and read back', res)
                self.assertEqual(bytes(adb.flash[:e2['length']]), patched2)
            finally:
                inst.LOGO_KAERU['cronos'] = old

    def test_put_logo_restores_saved_expdb_on_bad_readback(self):
        stock, _, e = self._make_kaeru(fill=b'\x55')
        expdb = bytearray(stock + b'\x00' * 4096)

        class BadWriteAdb:
            def __init__(self):
                self.flash = bytearray(expdb)
                self.files = {}
                self.restored = False

            def sh(self, cmd):
                if 'PARTNAME=expdb' in cmd:
                    return '/sys/class/block/mmcblk0p7/uevent'
                if cmd.startswith('test -d /data/local/tmp'):
                    return ''
                if cmd.startswith('sha256sum /dev/block/mmcblk0p7'):
                    return hashlib.sha256(bytes(self.flash)).hexdigest() + '  /dev/block/mmcblk0p7'
                if cmd.startswith('sha256sum /tmp/techo5-logo.bin'):
                    return hashlib.sha256(self.files['/tmp/techo5-logo.bin']).hexdigest() + '  logo'
                if cmd.startswith('sha256sum /tmp/expdb.img'):
                    return hashlib.sha256(self.files['/tmp/expdb.img']).hexdigest() + '  expdb'
                if cmd.startswith('dd if=') and ' seek=' in cmd:
                    assert 'conv=' not in cmd, 'TWRP dd refuses conv=: %r' % cmd
                    self.flash[e['offset']] ^= 0xff  # corrupt flash write
                    return ''
                if 'if=/tmp/expdb.img' in cmd:
                    self.flash[:] = self.files.pop('/tmp/expdb.img')
                    self.restored = True
                    return ''
                return ''

            def push(self, src, dst):
                with open(src, 'rb') as f:
                    self.files[dst] = f.read()

            def exec_out_to_file(self, cmd, out):
                with open(out, 'wb') as f:
                    f.write(bytes(self.flash[:8192]))

        with tempfile.TemporaryDirectory() as d:
            with open(os.path.join(d, 'p7-expdb.img'), 'wb') as f:
                f.write(bytes(expdb))
            old = inst.LOGO_KAERU.get('cronos')
            inst.LOGO_KAERU['cronos'] = (e,)
            try:
                adb = BadWriteAdb()
                res = inst.put_logo(adb, d, 'cronos')
                self.assertIn('saved expdb was put back', res)
                self.assertTrue(adb.restored)
                self.assertEqual(bytes(adb.flash), bytes(expdb))
            finally:
                inst.LOGO_KAERU['cronos'] = old

    def test_put_logo_console_writes_and_restores_safely(self):
        stock, patched, e = self._make_kaeru(fill=b'\x66')

        class MemConsole:
            def __init__(self, corrupt=False):
                self.flash = bytearray(stock + b'\x00' * 4096)
                self.backup = None
                self.b64 = ''
                self.logo = b''
                self.corrupt = corrupt

            def run(self, cmd, timeout=10):
                if 'PARTNAME=expdb' in cmd:
                    return '/sys/class/block/mmcblk0p7/uevent'
                if cmd.startswith('dd if=/dev/mmcblk0p7') and 'head -c' in cmd:
                    return hashlib.sha256(bytes(self.flash[:e['length']])).hexdigest() + '  -'
                if 'EXPDB-SAVED' in cmd:
                    self.backup = bytearray(self.flash)
                    return 'EXPDB-SAVED'
                if cmd.startswith('rm -f /tmp/techo5-logo.b64'):
                    self.b64 = ''
                    return ''
                if cmd.startswith("printf '%s' '"):
                    chunk = cmd.split("'")[3]
                    self.b64 += chunk
                    return ''
                if cmd.startswith('base64 -d /tmp/techo5-logo.b64'):
                    import base64
                    self.logo = base64.b64decode(self.b64)
                    return hashlib.sha256(self.logo).hexdigest() + '  /tmp/techo5-logo.bin'
                if 'conv=notrunc' in cmd:
                    assert 'drop_caches' in cmd
                    if self.corrupt:
                        self.flash[e['offset']] ^= 0xff
                    else:
                        self.flash[e['offset']:e['offset'] + len(self.logo)] = self.logo
                    return hashlib.sha256(bytes(self.flash[:e['length']])).hexdigest() + '  -'
                if 'of=/dev/mmcblk0p7 bs=4096' in cmd:
                    self.flash[:] = self.backup
                    return hashlib.sha256(bytes(self.flash[:e['length']])).hexdigest() + '  -'
                return ''

        old = inst.LOGO_KAERU.get('cronos')
        inst.LOGO_KAERU['cronos'] = (e,)
        try:
            ok_con = MemConsole(corrupt=False)
            self.assertIn('written into expdb (p7) and read back', inst.put_logo_console(ok_con, 'cronos'))
            self.assertEqual(bytes(ok_con.flash[:e['length']]), patched)

            bad_con = MemConsole(corrupt=True)
            self.assertIn('saved expdb was put back', inst.put_logo_console(bad_con, 'cronos'))
            self.assertEqual(bytes(bad_con.flash[:e['length']]), stock)
        finally:
            inst.LOGO_KAERU['cronos'] = old


if __name__ == '__main__':
    unittest.main(verbosity=2)
