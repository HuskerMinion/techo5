#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Check that the Tailscale a release is about to ship has not fallen behind Tailscale's own.

    check-tailscale-pin.py [--allow-stale]
    check-tailscale-pin.py [--allow-stale] --stamp-only --binary FILE...

tools/linux/build-tailscaled.sh pins the version (TS_VERSION) every image's tailscaled is built from,
and a device never updates tailscaled by itself: it gets a newer one only with a TECHO5 release. So
release.ps1 runs this before it publishes a root filesystem. It asks:

  - GitHub for Tailscale's latest release (api.github.com, repos/tailscale/tailscale/releases/latest)
    and for the day the pinned one was published;
  - Tailscale for its security bulletins, the RSS feed https://tailscale.com/security-bulletins/index.xml
    that the bulletins page names as its alternate: one <item> per bulletin, with its day in <pubDate>.

and decides:

  - the pin is in the latest stable series (1.106.x against 1.106.y): OK, with a note when a newer
    patch release is out;
  - one stable series behind: a warning, and the release goes on. Tailscale's stable series are the
    even minors (1.104, 1.106; the odd ones are its unstable track), so 1.104 against 1.106 is one
    behind and 1.102 against 1.106 is two;
  - two or more behind: stop;
  - a security bulletin dated after the day the pinned release was published, while a release newer
    than the pinned one is out (a newer patch or series): stop. The feed does not say which versions
    or products a bulletin is about in a form a program can trust, so every bulletin counts, also one
    about a part the images leave out: read it, then bump the pin or pass --allow-stale;
  - such a bulletin while the pin is Tailscale's latest release: a warning that names it, and the
    release goes on. Tailscale usually publishes a bulletin some days after the release that carries
    the fix, so there is nothing newer to move to; the warning is there so that it gets read;
  - GitHub or the feed cannot be reached or read, or the feed holds no dated bulletin: stop, since
    nothing was checked.

--binary FILE (a tailscaled taken from a root filesystem) also stops when the file is not a build of
the pinned version: build-tailscaled.sh stamps it "<TS_VERSION>-techo5", and a bin/ that was copied
before the pin moved would otherwise ship the old one under the new pin. With --stamp-only that is
all that is checked, and nothing is fetched.

--allow-stale (release.ps1 -AllowStaleTailscale) ships anyway: every reason to stop is printed as
overridden, and the exit status is 0.

GitHub allows few questions an hour from one address without a token: with GH_TOKEN (or GITHUB_TOKEN)
set, it is sent to api.github.com, and to nothing else, as the Authorization header. It is never
printed.

Prints what it found. Exits 0 to go on, 1 on a stale pin or binary, 2 when it could not check.
"""
import argparse
import datetime
import email.utils
import json
import os
import re
import sys
import urllib.error
import urllib.request
import xml.etree.ElementTree as ET

HERE = os.path.dirname(os.path.abspath(__file__))
BUILD_SH = os.path.join(HERE, 'linux', 'build-tailscaled.sh')
API = 'https://api.github.com/repos/tailscale/tailscale/releases/'
FEED = 'https://tailscale.com/security-bulletins/index.xml'
TIMEOUT = 30
LIMIT = 16 << 20  # no answer here is anywhere near this

OK, WARN, STOP = 'OK', 'WARN', 'STOP'


class CheckError(Exception):
    """The check could not be made (not: the pin is stale)."""


def parse_version(s):
    m = re.fullmatch(r'v?(\d+)\.(\d+)\.(\d+)', s.strip())
    if not m:
        raise CheckError('not a Tailscale release version: %r' % s)
    return tuple(int(x) for x in m.groups())


def pinned_version(path=BUILD_SH):
    try:
        with open(path, encoding='utf-8') as f:
            found = re.findall(r'^TS_VERSION=(\S+)$', f.read(), re.M)
    except OSError as e:
        raise CheckError('cannot read %s: %s' % (path, e))
    if len(found) != 1:
        raise CheckError('%s does not set TS_VERSION exactly once' % path)
    parse_version(found[0])
    return found[0]


def series_behind(pinned, latest):
    """How many stable series the pinned version is behind the latest (0 when level or ahead)."""
    p, l = parse_version(pinned), parse_version(latest)
    if p[0] != l[0]:
        return 99 if p[0] < l[0] else 0
    return max(0, l[1] // 2 - p[1] // 2)


def compare_versions(pinned, latest):
    """(level, message) for the pinned version against Tailscale's latest release."""
    n = series_behind(pinned, latest)
    if n == 0:
        if parse_version(pinned) < parse_version(latest):
            return OK, 'Tailscale %s is pinned; %s is out in the same series' % (pinned, latest)
        return OK, 'Tailscale %s is pinned, the latest release is %s' % (pinned, latest)
    if n == 1:
        return WARN, ('Tailscale %s is pinned, one stable series behind the latest, %s: '
                      'bump tools/linux/build-tailscaled.sh soon' % (pinned, latest))
    return STOP, ('Tailscale %s is pinned, two or more stable series behind the latest, %s: '
                  'bump tools/linux/build-tailscaled.sh' % (pinned, latest))


def check_bulletins(pinned, pinned_day, bulletins, latest):
    """(level, message) for the bulletins dated after the day the pinned release came out: STOP when
    a release newer than the pinned one is out, WARN when the pin is the latest there is.

    bulletins is a list of (date, title); a bulletin's title in the feed is its number."""
    if not bulletins:
        raise CheckError('the security bulletin feed holds no dated bulletin')
    newer = sorted((d, t) for d, t in bulletins if d > pinned_day)
    newest = max(bulletins)
    if newer:
        what = ('Tailscale %s was published %s, and %d security bulletin%s newer: %s'
                % (pinned, pinned_day, len(newer), ' is' if len(newer) == 1 else 's are',
                   ', '.join('%s (%s)' % (t, d) for d, t in newer)))
        page = FEED.rsplit('/', 1)[0]
        if parse_version(pinned) < parse_version(latest):
            return STOP, ('%s, and %s is out. Read %s, then bump tools/linux/build-tailscaled.sh'
                          % (what, latest, page))
        return WARN, ('%s. %s is Tailscale\'s latest release, so there is none to move to: read %s'
                      % (what, pinned, page))
    return OK, ('the newest Tailscale security bulletin, %s (%s), is not newer than %s (%s)'
                % (newest[1], newest[0], pinned, pinned_day))


def parse_feed(data):
    """The (date, title) of every bulletin in the RSS feed."""
    if b'<!DOCTYPE' in data or b'<!ENTITY' in data:
        raise CheckError('the security bulletin feed is not plain RSS')
    try:
        root = ET.fromstring(data)
    except ET.ParseError as e:
        raise CheckError('the security bulletin feed is not XML: %s' % e)
    if root.tag != 'rss':
        raise CheckError('the security bulletin feed is not RSS (%s)' % root.tag[:40])
    out = []
    for item in root.iter('item'):
        title = (item.findtext('title') or '').strip()
        if not re.fullmatch(r'TS-\d{4}-\d{3}', title):
            raise CheckError('the security bulletin feed has an item that is not a bulletin: %r' % title[:40])
        try:
            day = email.utils.parsedate_to_datetime((item.findtext('pubDate') or '').strip()).date()
        except (TypeError, ValueError):
            raise CheckError('the security bulletin feed has no date for %s' % title)
        out.append((day, title))
    return out


def fetch(url, urlopen=urllib.request.urlopen):
    headers = {'User-Agent': 'release-check', 'Accept': 'application/vnd.github+json'}
    token = os.environ.get('GH_TOKEN') or os.environ.get('GITHUB_TOKEN')
    if token and url.startswith(API):
        headers['Authorization'] = 'Bearer ' + token
    try:
        with urlopen(urllib.request.Request(url, headers=headers), timeout=TIMEOUT) as r:
            return r.read(LIMIT)
    except urllib.error.HTTPError as e:
        if url.startswith(API) and e.code in (401, 403, 429):
            # GitHub answers 403 or 429 past its hourly limit, and 401 or 403 to a token it does not take.
            raise CheckError('cannot fetch %s: GitHub answered %d (%s). %s'
                             % (url, e.code, e.reason,
                                'GH_TOKEN (or GITHUB_TOKEN) was sent and not accepted: set one that is valid, '
                                'or unset it' if token else
                                'Without a token GitHub allows few questions an hour from one address: set '
                                'GH_TOKEN to a GitHub token (`gh auth token` prints one) and run it again'))
        raise CheckError('cannot fetch %s: %s' % (url, e))
    except (OSError, ValueError) as e:  # URLError is an OSError
        raise CheckError('cannot fetch %s: %s' % (url, e))


def release(data):
    """(version, day published) from GitHub's answer for one release."""
    try:
        j = json.loads(data)
        tag, at = j['tag_name'], j['published_at']
        if j.get('draft') or j.get('prerelease'):
            raise CheckError('GitHub named a draft or prerelease: %r' % tag)
        day = datetime.datetime.strptime(at, '%Y-%m-%dT%H:%M:%SZ').date()
    except (ValueError, KeyError, TypeError, AttributeError) as e:
        raise CheckError('GitHub\'s answer about the release could not be read: %s' % e)
    parse_version(tag)
    return tag.lstrip('v'), day


def check_binary(path, pinned):
    """(level, message): STOP unless the file carries build-tailscaled.sh's stamp for the pin."""
    try:
        with open(path, 'rb') as f:
            data = f.read()
    except OSError as e:
        raise CheckError('cannot read %s: %s' % (path, e))
    stamps = sorted(set(m.decode() for m in re.findall(rb'(?<![0-9.])(\d+\.\d+\.\d+)-techo5', data)))
    if stamps == [pinned]:
        return OK, '%s is tailscaled %s' % (path, pinned)
    return STOP, ('%s is %s, not the pinned %s: build bin/tailscaled-arm64 with '
                  'tools/linux/build-tailscaled.sh and build the root filesystem again'
                  % (path, 'tailscaled ' + ' and '.join(stamps) if stamps else 'not a TECHO5 build of tailscaled',
                     pinned))


def run(binaries=(), fetch=fetch, build_sh=BUILD_SH, stamp_only=False):
    """Every finding as (level, message); raises CheckError when a check could not be made."""
    pinned = pinned_version(build_sh)
    found = [check_binary(b, pinned) for b in binaries]
    if stamp_only:
        return found
    latest, _ = release(fetch(API + 'latest'))
    found.append(compare_versions(pinned, latest))
    got, pinned_day = release(fetch(API + 'tags/v' + pinned))
    if got != pinned:
        raise CheckError('GitHub answered for %s when asked about %s' % (got, pinned))
    found.append(check_bulletins(pinned, pinned_day, parse_feed(fetch(FEED)), latest))
    return found


def main(argv, fetch=fetch, build_sh=BUILD_SH):
    ap = argparse.ArgumentParser(description='Check the pinned Tailscale against Tailscale\'s releases and bulletins.')
    ap.add_argument('--allow-stale', action='store_true', help='print every reason to stop as overridden and exit 0')
    ap.add_argument('--binary', action='append', default=[], metavar='FILE',
                    help='a tailscaled that must be a build of the pinned version')
    ap.add_argument('--stamp-only', action='store_true', help='check only the --binary files, fetch nothing')
    args = ap.parse_args(argv[1:])
    if args.stamp_only and not args.binary:
        ap.error('--stamp-only needs --binary')
    override = 'OVERRIDDEN (-AllowStaleTailscale): '
    try:
        found = run(args.binary, fetch, build_sh, args.stamp_only)
    except CheckError as e:
        if args.allow_stale:
            print(override + 'the Tailscale check could not be made: %s' % e)
            return 0
        print('STOP: the Tailscale check could not be made: %s' % e)
        print('Try again when GitHub and tailscale.com answer (with GH_TOKEN set if GitHub refused), '
              'or pass -AllowStaleTailscale to ship without the check.')
        return 2
    stop = False
    for level, msg in found:
        if level == STOP and args.allow_stale:
            print(override + msg)
        else:
            print('%s: %s' % (level, msg))
            stop = stop or level == STOP
    if stop:
        print('Pass -AllowStaleTailscale to ship anyway.')
        return 1
    return 0


if __name__ == '__main__':
    sys.exit(main(sys.argv))
