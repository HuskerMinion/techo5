#!/usr/bin/env python3
"""Offline tests for tools/check-tailscale-pin.py, which release.ps1 runs before it publishes a root
filesystem, and for what tools/linux/build-tailscaled.sh must always leave out and leave in. GitHub's
and tailscale.com's answers are made up here; nothing is fetched.

    python3 tools/test_tailscale_pin.py
"""
import contextlib
import datetime
import importlib.util
import io
import json
import os
import re
import tempfile
import unittest
import urllib.error

HERE = os.path.dirname(os.path.abspath(__file__))
BUILD_SH = os.path.join(HERE, 'linux', 'build-tailscaled.sh')
RELEASE_PS1 = os.path.join(HERE, 'release.ps1')


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


pin = load('check_tailscale_pin', os.path.join(HERE, 'check-tailscale-pin.py'))


def release_json(version, day, **more):
    return json.dumps(dict({'tag_name': 'v' + version, 'published_at': day + 'T05:58:52Z',
                            'draft': False, 'prerelease': False}, **more)).encode()


def feed(*bulletins):
    """An RSS feed shaped like tailscale.com/security-bulletins/index.xml: (title, RFC 822 date)."""
    items = ''.join('<item><title>%s</title><link>https://tailscale.com/security-bulletins/#x</link>'
                    '<pubDate>%s</pubDate><description>&lt;p&gt;text&lt;/p&gt;</description></item>' % b
                    for b in bulletins)
    return ('<?xml version="1.0" encoding="utf-8"?><rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom">'
            '<channel><title>Security Bulletins on Tailscale</title>%s</channel></rss>' % items).encode()


OLD_BULLETIN = ('TS-2026-019', 'Wed, 02 Dec 2026 00:00:00 GMT')


class Net:
    """Stands in for check-tailscale-pin.py's fetch."""

    def __init__(self, latest='1.106.4', pinned_day='2026-12-04', bulletins=(OLD_BULLETIN,), fail=None):
        self.latest, self.pinned_day, self.bulletins, self.fail = latest, pinned_day, bulletins, fail
        self.asked = []

    def __call__(self, url):
        self.asked.append(url)
        if self.fail and self.fail in url:
            raise pin.CheckError('cannot fetch %s: no network' % url)
        if url == pin.API + 'latest':
            return release_json(self.latest, '2026-12-04')
        if url.startswith(pin.API + 'tags/v'):
            return release_json(url.rsplit('/v', 1)[1], self.pinned_day)
        if url == pin.FEED:
            return self.bulletins if isinstance(self.bulletins, bytes) else feed(*self.bulletins)
        raise AssertionError('unexpected fetch: ' + url)


class Main(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)

    def build_sh(self, version):
        p = os.path.join(self.dir.name, 'build-tailscaled.sh')
        with open(p, 'w', encoding='utf-8') as f:
            f.write('#!/bin/bash\nOUT=x\nTS_VERSION=%s\nTS_SHA256=00\n' % version)
        return p

    def run_main(self, pinned, net, *args):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            rc = pin.main(['check-tailscale-pin.py'] + list(args), fetch=net, build_sh=self.build_sh(pinned))
        return rc, out.getvalue()

    def test_same_series(self):
        rc, out = self.run_main('1.106.4', Net())
        self.assertEqual(rc, 0)
        self.assertIn('OK: Tailscale 1.106.4 is pinned, the latest release is 1.106.4', out)
        self.assertNotIn('STOP', out)
        self.assertNotIn('WARN', out)

    def test_same_series_older_patch(self):
        rc, out = self.run_main('1.106.1', Net())
        self.assertEqual(rc, 0)
        self.assertIn('OK: Tailscale 1.106.1 is pinned; 1.106.4 is out in the same series', out)

    def test_one_behind_warns_and_goes_on(self):
        rc, out = self.run_main('1.104.2', Net())
        self.assertEqual(rc, 0)
        self.assertIn('WARN: Tailscale 1.104.2 is pinned, one stable series behind the latest, 1.106.4', out)
        self.assertNotIn('STOP', out)

    def test_two_behind_stops(self):
        rc, out = self.run_main('1.102.4', Net(pinned_day='2026-12-03'))
        self.assertEqual(rc, 1)
        self.assertIn('STOP: Tailscale 1.102.4 is pinned, two or more stable series behind the latest, 1.106.4', out)
        self.assertIn('-AllowStaleTailscale', out)

    def test_two_behind_overridden(self):
        rc, out = self.run_main('1.102.4', Net(pinned_day='2026-12-03'), '--allow-stale')
        self.assertEqual(rc, 0)
        self.assertIn('OVERRIDDEN (-AllowStaleTailscale): Tailscale 1.102.4 is pinned, two or more', out)
        self.assertNotIn('STOP', out)

    def test_newer_bulletin_and_newer_release_stops(self):
        # A newer patch in the same series is out: the version check alone is OK, the bulletin stops.
        net = Net(latest='1.104.3', pinned_day='2026-10-25',
                  bulletins=(OLD_BULLETIN, ('TS-2026-018', 'Thu, 12 Nov 2026 00:00:00 GMT'),
                             ('TS-2026-012', 'Tue, 13 Oct 2026 00:00:00 GMT')))
        rc, out = self.run_main('1.104.1', net)
        self.assertEqual(rc, 1)
        self.assertIn('OK: Tailscale 1.104.1 is pinned; 1.104.3 is out in the same series', out)
        self.assertIn('STOP: Tailscale 1.104.1 was published 2026-10-25, and 2 security bulletins are newer: '
                      'TS-2026-018 (2026-11-12), TS-2026-019 (2026-12-02), and 1.104.3 is out. '
                      'Read https://tailscale.com/security-bulletins, then bump', out)
        self.assertNotIn('TS-2026-012', out)
        # And a newer series: both the warning about the series and the stop.
        rc, out = self.run_main('1.104.1', Net(pinned_day='2026-11-30'))
        self.assertEqual(rc, 1)
        self.assertIn('WARN: Tailscale 1.104.1 is pinned, one stable series behind', out)
        self.assertIn('STOP: Tailscale 1.104.1 was published 2026-11-30, and 1 security bulletin is newer: '
                      'TS-2026-019 (2026-12-02), and 1.106.4 is out.', out)

    def test_newer_bulletin_and_newer_release_overridden(self):
        net = Net(pinned_day='2026-11-30')
        rc, out = self.run_main('1.106.1', net, '--allow-stale')
        self.assertEqual(rc, 0)
        self.assertIn('OVERRIDDEN (-AllowStaleTailscale): Tailscale 1.106.1 was published 2026-11-30, '
                      'and 1 security bulletin is newer: TS-2026-019 (2026-12-02), and 1.106.4 is out.', out)
        self.assertNotIn('STOP', out)

    def test_newer_bulletin_on_the_latest_release_warns_and_goes_on(self):
        # The bulletin about a fix comes out some days after the release that carries it.
        for args in ((), ('--allow-stale',)):
            rc, out = self.run_main('1.106.4', Net(pinned_day='2026-11-30'), *args)
            self.assertEqual(rc, 0)
            self.assertIn('WARN: Tailscale 1.106.4 was published 2026-11-30, and 1 security bulletin is newer: '
                          'TS-2026-019 (2026-12-02). 1.106.4 is Tailscale\'s latest release, so there is none to '
                          'move to: read https://tailscale.com/security-bulletins', out)
            self.assertNotIn('STOP', out)
            self.assertNotIn('OVERRIDDEN', out)

    def test_bulletin_of_the_release_day_is_not_newer(self):
        rc, out = self.run_main('1.106.4', Net(pinned_day='2026-12-02'))
        self.assertEqual(rc, 0)
        self.assertIn('OK: the newest Tailscale security bulletin, TS-2026-019 (2026-12-02), is not newer', out)

    def test_api_failure_stops(self):
        for fail in ('releases/latest', 'releases/tags', 'security-bulletins'):
            rc, out = self.run_main('1.106.4', Net(fail=fail))
            self.assertEqual(rc, 2, fail)
            self.assertIn('STOP: the Tailscale check could not be made: cannot fetch', out)
            self.assertIn('-AllowStaleTailscale', out)

    def test_api_failure_overridden(self):
        for fail in ('releases/latest', 'releases/tags', 'security-bulletins'):
            rc, out = self.run_main('1.106.4', Net(fail=fail), '--allow-stale')
            self.assertEqual(rc, 0, fail)
            self.assertIn('OVERRIDDEN (-AllowStaleTailscale): the Tailscale check could not be made', out)
            self.assertNotIn('STOP', out)

    def test_unreadable_answers_stop(self):
        for bad in (b'<html>Not found</html>', b'not xml', feed(), feed(('TS-2026-019', 'soon')),
                    feed(('A blog post', 'Wed, 02 Dec 2026 00:00:00 GMT')),
                    b'<!DOCTYPE rss [<!ENTITY a "b">]><rss version="2.0"/>'):
            rc, out = self.run_main('1.106.4', Net(bulletins=bad))
            self.assertEqual(rc, 2, bad)
            self.assertIn('could not be made', out)

        def junk(url):
            return b'{"message": "API rate limit exceeded"}'
        rc, out = self.run_main('1.106.4', junk)
        self.assertEqual(rc, 2)
        self.assertIn('could not be read', out)

    def test_github_refusal_names_the_token(self):
        secret = 'ghp_' + 'x' * 36
        seen = []

        def refuse(code, reason):
            def urlopen(req, timeout=None):
                seen.append((req.full_url, req.get_header('Authorization')))
                raise urllib.error.HTTPError(req.full_url, code, reason, {}, None)
            return urlopen

        def answer(req, timeout=None):
            seen.append((req.full_url, req.get_header('Authorization')))
            return io.BytesIO(b'ok')

        old = {k: os.environ.pop(k, None) for k in ('GH_TOKEN', 'GITHUB_TOKEN')}
        try:
            for code, reason in ((403, 'rate limit exceeded'), (429, 'Too Many Requests')):
                net = lambda url: pin.fetch(url, urlopen=refuse(code, reason))
                rc, out = self.run_main('1.106.4', net)
                self.assertEqual(rc, 2)
                self.assertIn('STOP: the Tailscale check could not be made: cannot fetch '
                              'https://api.github.com/repos/tailscale/tailscale/releases/latest: '
                              'GitHub answered %d (%s). Without a token' % (code, reason), out)
                self.assertIn('set GH_TOKEN to a GitHub token', out)
                rc, out = self.run_main('1.106.4', net, '--allow-stale')
                self.assertEqual(rc, 0)
                self.assertIn('OVERRIDDEN (-AllowStaleTailscale): the Tailscale check could not be made', out)
                self.assertIn('set GH_TOKEN', out)
            self.assertEqual(set(a for _, a in seen), {None})

            # With a token: sent to GitHub's API only, as the Authorization header, and never printed.
            os.environ['GH_TOKEN'] = secret
            del seen[:]
            self.assertEqual(pin.fetch(pin.API + 'latest', urlopen=answer), b'ok')
            self.assertEqual(pin.fetch(pin.FEED, urlopen=answer), b'ok')
            self.assertEqual(seen, [(pin.API + 'latest', 'Bearer ' + secret), (pin.FEED, None)])
            rc, out = self.run_main('1.106.4', lambda url: pin.fetch(url, urlopen=refuse(403, 'Forbidden')))
            self.assertEqual(rc, 2)
            self.assertIn('GitHub answered 403 (Forbidden). GH_TOKEN (or GITHUB_TOKEN) was sent and not accepted', out)
            self.assertNotIn(secret, out)
            del os.environ['GH_TOKEN']
            os.environ['GITHUB_TOKEN'] = secret
            del seen[:]
            pin.fetch(pin.API + 'latest', urlopen=answer)
            self.assertEqual(seen, [(pin.API + 'latest', 'Bearer ' + secret)])

            # tailscale.com refusing is not GitHub's limit: no word about a token.
            with self.assertRaises(pin.CheckError) as e:
                pin.fetch(pin.FEED, urlopen=refuse(403, 'Forbidden'))
            self.assertNotIn('GH_TOKEN', str(e.exception))
            self.assertNotIn(secret, str(e.exception))
        finally:
            for k, v in old.items():
                os.environ.pop(k, None)
                if v is not None:
                    os.environ[k] = v

    def test_pin_unreadable(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            rc = pin.main(['check-tailscale-pin.py'], fetch=Net(), build_sh=os.path.join(self.dir.name, 'none.sh'))
        self.assertEqual(rc, 2)

    def test_binary_stamp(self):
        good = os.path.join(self.dir.name, 'tailscaled')
        with open(good, 'wb') as f:
            f.write(b'\x7fELF' + bytes(64) + b'1.106.4\x001.106.4-techo5\x00' + bytes(64))
        old = os.path.join(self.dir.name, 'tailscaled-old')
        with open(old, 'wb') as f:
            f.write(b'\x7fELF' + bytes(64) + b'1.102.4\x001.102.4-techo5\x00' + bytes(64))
        other = os.path.join(self.dir.name, 'other')
        with open(other, 'wb') as f:
            f.write(b'\x7fELF' + bytes(64) + b'1.106.4')
        net = Net()
        rc, out = self.run_main('1.106.4', net, '--stamp-only', '--binary', good)
        self.assertEqual((rc, net.asked), (0, []))
        self.assertIn('OK: %s is tailscaled 1.106.4' % good, out)
        rc, out = self.run_main('1.106.4', net, '--stamp-only', '--binary', good, '--binary', old)
        self.assertEqual((rc, net.asked), (1, []))
        self.assertIn('STOP: %s is tailscaled 1.102.4, not the pinned 1.106.4' % old, out)
        rc, out = self.run_main('1.106.4', net, '--stamp-only', '--binary', other)
        self.assertEqual(rc, 1)
        self.assertIn('not a TECHO5 build of tailscaled', out)
        rc, out = self.run_main('1.106.4', net, '--stamp-only', '--allow-stale', '--binary', old)
        self.assertEqual(rc, 0)
        self.assertIn('OVERRIDDEN (-AllowStaleTailscale): %s is tailscaled 1.102.4' % old, out)
        rc, out = self.run_main('1.106.4', net, '--stamp-only', '--binary', os.path.join(self.dir.name, 'gone'))
        self.assertEqual(rc, 2)


class Parts(unittest.TestCase):
    def test_series_behind(self):
        for pinned, latest, want in (('1.106.4', '1.106.4', 0), ('1.106.0', '1.106.9', 0),
                                     ('1.104.9', '1.106.0', 1), ('1.102.4', '1.106.4', 2),
                                     ('1.100.0', '1.106.4', 3), ('1.108.0', '1.106.4', 0),
                                     ('1.105.3', '1.106.4', 1), ('1.106.4', 'v2.0.0', 99),
                                     ('2.0.0', '1.106.4', 0)):
            self.assertEqual(pin.series_behind(pinned, latest), want, (pinned, latest))
        self.assertEqual(pin.compare_versions('1.106.4', '1.106.4')[0], pin.OK)
        self.assertEqual(pin.compare_versions('1.104.0', '1.106.4')[0], pin.WARN)
        self.assertEqual(pin.compare_versions('1.102.4', '1.106.4')[0], pin.STOP)
        for bad in ('1.106', 'latest', '1.106.4-pre', ''):
            with self.assertRaises(pin.CheckError):
                pin.parse_version(bad)

    def test_release(self):
        self.assertEqual(pin.release(release_json('1.106.4', '2026-12-04')), ('1.106.4', datetime.date(2026, 12, 4)))
        for bad in (release_json('1.107.3', '2026-12-04', prerelease=True), b'[]', b'{}', b'<html>',
                    json.dumps({'tag_name': 'v1.106.4', 'published_at': None}).encode()):
            with self.assertRaises(pin.CheckError):
                pin.release(bad)

    def test_parse_feed(self):
        got = pin.parse_feed(feed(OLD_BULLETIN, ('TS-2026-018', 'Thu, 12 Nov 2026 00:00:00 GMT')))
        self.assertEqual(got, [(datetime.date(2026, 12, 2), 'TS-2026-019'), (datetime.date(2026, 11, 12), 'TS-2026-018')])


class Repo(unittest.TestCase):
    """The pin and release.ps1 as they are in this checkout."""

    def test_build_script(self):
        version = pin.pinned_version()
        pin.parse_version(version)
        with open(BUILD_SH, encoding='utf-8') as f:
            text = f.read()
        self.assertEqual(len(re.findall(r'^TS_SHA256=[0-9a-f]{64}$', text, re.M)), 1)
        tags = re.findall(r'^TAGS=(\S+)$', text, re.M)
        self.assertEqual(len(tags), 1)
        tags = tags[0].split(',')
        self.assertEqual(tags, sorted(set(tags)))
        for t in tags:
            self.assertRegex(t, r'^ts_omit_[a-z0-9_]+$')
        # A device never updates tailscaled by itself: the root filesystem is read-only and signed.
        self.assertIn('ts_omit_clientupdate', tags)
        for t in ('ssh', 'taildrop', 'advertiseexitnode', 'useexitnode', 'advertiseroutes', 'useroutes', 'dns',
                  'webclient', 'logtail'):
            self.assertIn('ts_omit_' + t, tags)
        # What joining the tailnet and reaching Home Assistant directly need.
        for t in ('osrouter', 'nattraversal', 'udptransport', 'portmapper', 'ipnbus', 'unixsocketidentity'):
            self.assertNotIn('ts_omit_' + t, tags)

    def test_release_ps1_runs_the_check(self):
        with open(RELEASE_PS1, encoding='utf-8') as f:
            text = f.read()
        self.assertIn('[switch]$AllowStaleTailscale', text)
        self.assertIn("if ($AllowStaleTailscale) { $a += '--allow-stale' }", text)
        self.assertIn("Join-Path $PSScriptRoot 'check-tailscale-pin.py'", text)
        # Every root filesystem the script takes, also one of a board added later: a release of that one alone is
        # checked too, and so is the tailscaled in it. The Dots' image has no Tailscale.
        images = set(re.findall(r'(?m)^    \[string\]\$(\w*Rootfs) = ', text)) - {'DotRootfs'}
        self.assertIn('Cronos618Rootfs', images)
        guard = re.search(r'(?m)^if \(@\(([^)]*)\) \| Where-Object \{ \$_ \}\) \{ Test-TailscalePin \}', text)
        self.assertEqual(set(re.findall(r'\$(\w+)', guard.group(1))), images)
        builds = re.search(r"(?m)^foreach \(\$b in 'tailscaled'.*\n +\$sums = @\(foreach \(\$t in @\(([^)]*)\)", text)
        self.assertEqual(set(re.findall(r'\$(\w+)', builds.group(1))), images)
        self.assertIn("if ($b -eq 'tailscaled') { Test-TailscalePin -Binary", text)


if __name__ == '__main__':
    unittest.main()
