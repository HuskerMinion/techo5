#!/usr/bin/env python3
"""Offline tests for tools/linux/thinksmart/release-images.sh. No builds, no git mutations.

    python3 tools/test_thinksmart_release.py

Stand-ins for git (on PATH) and for deploy-rootfs.sh, mkstore.sh, mkimage.sh and kernel/pack.py
(via test-only environment overrides) record what release-images.sh asks for and produce small
placeholder files. The expected asset names and release.ps1 parameter names are parsed directly
from tools/release.ps1 and tools/install-thinksmart.py.
"""
import gzip
import hashlib
import importlib.util
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(HERE)
SCRIPT = os.path.join(REPO, 'tools', 'linux', 'thinksmart', 'release-images.sh')
RELEASE_PS1 = os.path.join(HERE, 'release.ps1')
INSTALL_TS = os.path.join(HERE, 'install-thinksmart.py')

sys.path.insert(0, HERE)
sys.dont_write_bytecode = True
_spec = importlib.util.spec_from_file_location('install_thinksmart', INSTALL_TS)
install_ts = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(install_ts)


def parse_release_ps1(version, kver, lk2nd_tag):
    """Parse the six ThinkSmart asset names and parameter names directly from tools/release.ps1."""
    with open(RELEASE_PS1, 'r', encoding='utf-8') as f:
        text = f.read()

    params = re.findall(r'\[string\]\$(ThinkSmart\w+)\s*=', text)
    if len(params) != 6:
        raise AssertionError('expected 6 ThinkSmart parameters in release.ps1, found %r' % (params,))

    patterns = {
        'rootfs': r'\$thinkSmartRootfsNamed\s*=\s*Join-Path\s+\$bin\s+"([^"]+)"',
        'boot': r'\$named\s*=\s*Join-Path\s+\$bin\s+"(techo5-boot-thinksmart-[^"]+)"',
        'ksrc': r'\$thinkSmartSourceName\s*=\s*"([^"]+)"',
        'system': r'\$named\s*=\s*Join-Path\s+\$bin\s+"(techo5-system-thinksmart-[^"]+)"',
        'lk2nd': r'\$named\s*=\s*Join-Path\s+\$bin\s+"(techo5-lk2nd-thinksmart-[^"]+)"',
        'lsrc': r'\$thinkSmartLk2ndSourceName\s*=\s*"([^"]+)"',
    }
    names = {}
    for key, pat in patterns.items():
        m = re.search(pat, text)
        if not m:
            raise AssertionError('could not parse %s asset name from release.ps1' % key)
        tmpl = m.group(1)
        names[key] = (tmpl
                      .replace('$Version', version)
                      .replace('$kver', kver)
                      .replace('$lk2ndTag', lk2nd_tag))
    return params, names


def parse_installer_names(version):
    """Asset names tools/install-thinksmart.py fetches from a release."""
    return {
        'system': install_ts.system_name(version),
        'lk2nd': install_ts.lk2nd_name(version),
    }


def sha256_file(path):
    h = hashlib.sha256()
    with open(path, 'rb') as f:
        for chunk in iter(lambda: f.read(1 << 20), b''):
            h.update(chunk)
    return h.hexdigest()


FAKE_GIT = r'''#!/usr/bin/env bash
set -euo pipefail
# Skip -C <dir>
if [ "${1:-}" = "-C" ]; then
	shift 2
fi
cmd="${1:-}"
shift || true
case "$cmd" in
status)
	if [ -n "${FAKE_GIT_STATUS_FAIL:-}" ]; then
		echo "fatal: not a git repository" >&2
		exit 128
	fi
	if [ -n "${FAKE_GIT_DIRTY:-}" ]; then
		printf '%s\n' "$FAKE_GIT_DIRTY"
	fi
	exit 0
	;;
rev-parse)
	if [ "${1:-}" = "--verify" ]; then
		shift
	fi
	ref="${1:-}"
	if [ "$ref" = "HEAD" ]; then
		printf '%s\n' "${FAKE_GIT_HEAD:-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa}"
		exit 0
	fi
	case "$ref" in
	refs/tags/*^{commit})
		if [ -n "${FAKE_GIT_NO_TAG:-}" ]; then
			echo "fatal: Needed a single revision" >&2
			exit 128
		fi
		printf '%s\n' "${FAKE_GIT_TAG:-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa}"
		exit 0
		;;
	esac
	echo "unexpected git rev-parse ref: $ref" >&2
	exit 2
	;;
*)
	echo "unexpected git command: $cmd" >&2
	exit 2
	;;
esac
'''

FAKE_PACK_PY = r'''#!/usr/bin/env python3
import json, os, sys
with open(os.environ['FAKE_LOG'], 'a') as f:
    f.write(json.dumps({'tool': 'pack.py', 'args': sys.argv[1:]}) + '\n')
if os.environ.get('FAKE_PACK_FAIL'):
    print('bad boot image', file=sys.stderr)
    sys.exit(1)
print('OK: %s is a ThinkSmart boot image' % sys.argv[-1])
'''

FAKE_DEPLOY_ROOTFS = r'''#!/usr/bin/env bash
set -euo pipefail
python3 - "$FAKE_LOG" "$@" <<'PY'
import json, os, sys
keys = ('HOST', 'PREBUILT_DAEMON', 'DEVICE_OVERLAY', 'KERNEL_IMAGE', 'TECHO5_BUILD_DIR',
        'TZ_NAME', 'BUILD_TAGS', 'EXTRA_PACKAGES', 'VENDOR_TGZ')
rec = {'tool': 'deploy-rootfs.sh', 'args': sys.argv[2:], 'env': {k: os.environ.get(k) for k in keys}}
with open(sys.argv[1], 'a') as f:
    f.write(json.dumps(rec) + '\n')
PY
out=
while [ $# -gt 0 ]; do
	case "$1" in
	--out) out=$2; shift 2;;
	*) shift;;
	esac
done
[ -n "$out" ] || { echo "fake deploy-rootfs: missing --out" >&2; exit 2; }
printf 'FAKE-ROOTFS-%s\n' "${PREBUILT_DAEMON:-none}" > "$out"
'''

FAKE_MKSTORE = r'''#!/usr/bin/env bash
set -euo pipefail
python3 - "$FAKE_LOG" "$@" <<'PY'
import json, sys
with open(sys.argv[1], 'a') as f:
    f.write(json.dumps({'tool': 'mkstore.sh', 'args': sys.argv[2:]}) + '\n')
PY
out=
while [ $# -gt 0 ]; do
	case "$1" in
	-o) out=$2; shift 2;;
	*) shift;;
	esac
done
[ -n "$out" ] || { echo "fake mkstore: missing -o" >&2; exit 2; }
printf 'FAKE-STORE-IMAGE\n' > "$out"
'''

FAKE_MKIMAGE = r'''#!/usr/bin/env bash
set -euo pipefail
python3 - "$FAKE_LOG" "$@" <<'PY'
import json, sys
with open(sys.argv[1], 'a') as f:
    f.write(json.dumps({'tool': 'mkimage.sh', 'args': sys.argv[2:]}) + '\n')
PY
out=
while [ $# -gt 0 ]; do
	case "$1" in
	-o) out=$2; shift 2;;
	*) shift;;
	esac
done
[ -n "$out" ] || { echo "fake mkimage: missing -o" >&2; exit 2; }
printf 'FAKE-SYSTEM-IMAGE-PAYLOAD-0123456789\n' > "$out"
'''


class ReleaseImages(unittest.TestCase):
    VERSION = 'v1.6.72'
    KVER = '7.1.3'
    LK2ND_TAG = '23.1'

    def setUp(self):
        self.d = tempfile.mkdtemp(prefix='thinksmart-release-')
        self.fake_bin = os.path.join(self.d, 'bin')
        self.fake_tools = os.path.join(self.d, 'tools')
        self.fake_home = os.path.join(self.d, 'home')
        self.fake_tmp = os.path.join(self.d, 'tmp')
        self.kdir = os.path.join(self.d, 'kernel-out')
        self.ldir = os.path.join(self.d, 'lk2nd-out')
        self.out = os.path.join(self.d, 'release-out')
        self.log = os.path.join(self.d, 'calls.jsonl')
        for p in (self.fake_bin, self.fake_tools, self.fake_home, self.fake_tmp, self.kdir, self.ldir):
            os.makedirs(p)

        self.write_exec(os.path.join(self.fake_bin, 'git'), FAKE_GIT)
        self.pack_py = self.write_exec(os.path.join(self.fake_tools, 'pack.py'), FAKE_PACK_PY)
        self.deploy = self.write_exec(os.path.join(self.fake_tools, 'deploy-rootfs.sh'), FAKE_DEPLOY_ROOTFS)
        self.mkstore = self.write_exec(os.path.join(self.fake_tools, 'mkstore.sh'), FAKE_MKSTORE)
        self.mkimage = self.write_exec(os.path.join(self.fake_tools, 'mkimage.sh'), FAKE_MKIMAGE)

        self.bin_src = os.path.join(self.d, 'bin-src')
        self.bin_dir = os.path.join(self.d, 'checkout-bin')
        os.makedirs(self.bin_src)
        self.write_bytes(os.path.join(self.bin_src, 'techo5-librespot-arm'), b'FAKE-HELPER')

        self.apk_static = self.write_exec(os.path.join(self.d, 'apk.static'), '#!/bin/sh\n')

        self.daemon = os.path.join(self.d, 'echod-arm')
        self.write_bytes(self.daemon, b'FAKE-CI-ATTESTED-ECHOD-ARM')

        self.write_bytes(os.path.join(self.kdir, 'boot-thinksmart.img'), b'FAKE-BOOT-IMG')
        self.write_bytes(os.path.join(self.kdir, 'vmlinuz'), b'FAKE-VMLINUZ')
        self.write_bytes(os.path.join(self.kdir, 'apq8053-lenovo-cd-18781y.dtb'), b'FAKE-DTB')
        self.write_bytes(os.path.join(self.kdir, 'kernel.config'), b'CONFIG_LOCALVERSION="-techo5-thinksmart"\n')
        self.ksrc_name = 'linux-%s-techo5-thinksmart-source.tar.xz' % self.KVER
        self.write_bytes(os.path.join(self.kdir, self.ksrc_name), b'FAKE-KERNEL-SOURCE-XZ')

        self.write_bytes(os.path.join(self.ldir, 'lk2nd-thinksmart.img'), b'FAKE-LK2ND-IMG')
        self.lsrc_name = 'lk2nd-%s-source.tar.gz' % self.LK2ND_TAG
        self.write_bytes(os.path.join(self.ldir, self.lsrc_name), b'FAKE-LK2ND-SOURCE-GZ')

    def tearDown(self):
        shutil.rmtree(self.d, ignore_errors=True)

    def write_bytes(self, path, data):
        with open(path, 'wb') as f:
            f.write(data)
        return path

    def write_exec(self, path, text):
        with open(path, 'w', encoding='utf-8') as f:
            f.write(text)
        os.chmod(path, 0o755)
        return path

    def base_env(self, **extra):
        env = dict(os.environ)
        env.update({
            'PATH': self.fake_bin + os.pathsep + env.get('PATH', ''),
            'HOME': self.fake_home,
            'TMPDIR': self.fake_tmp,
            'FAKE_LOG': self.log,
            'PREBUILT_DAEMON': self.daemon,
            'BIN_SRC': self.bin_src,
            'APK_STATIC': self.apk_static,
            'TECHO5_THINKSMART_BIN_DIR': self.bin_dir,
            'TECHO5_THINKSMART_DEPLOY_ROOTFS': self.deploy,
            'TECHO5_THINKSMART_MKSTORE': self.mkstore,
            'TECHO5_THINKSMART_MKIMAGE': self.mkimage,
            'TECHO5_THINKSMART_PACK_PY': self.pack_py,
        })
        for k, v in extra.items():
            if v is None:
                env.pop(k, None)
            else:
                env[k] = v
        return env

    def run_script(self, args=None, env_extra=None):
        if args is None:
            args = [
                '--version', self.VERSION,
                '--kernel-dir', self.kdir,
                '--lk2nd-dir', self.ldir,
                '--out', self.out,
            ]
        return subprocess.run(
            ['bash', SCRIPT] + list(args),
            env=self.base_env(**(env_extra or {})),
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )

    def calls(self):
        if not os.path.exists(self.log):
            return []
        with open(self.log, 'r', encoding='utf-8') as f:
            return [json.loads(line) for line in f if line.strip()]

    def test_builds_all_assets_matching_release_ps1_and_installer(self):
        r = self.run_script()
        self.assertEqual(r.returncode, 0, r.stderr)

        params, want = parse_release_ps1(self.VERSION, self.KVER, self.LK2ND_TAG)
        inst = parse_installer_names(self.VERSION)
        self.assertEqual(want['system'], inst['system'])
        self.assertEqual(want['lk2nd'], inst['lk2nd'])

        # Exactly the 6 assets + SHA256SUMS in --out, and kernel.config beside the boot image for
        # release.ps1's source check (not an asset).
        expected_files = set(want.values()) | {'SHA256SUMS', 'kernel.config'}
        self.assertEqual(set(os.listdir(self.out)), expected_files)

        # Verify each copied file matches its source byte for byte, and system.img.gz decompresses cleanly.
        self.assertEqual(open(os.path.join(self.out, want['boot']), 'rb').read(), b'FAKE-BOOT-IMG')
        self.assertEqual(open(os.path.join(self.out, want['ksrc']), 'rb').read(), b'FAKE-KERNEL-SOURCE-XZ')
        self.assertEqual(open(os.path.join(self.out, want['lk2nd']), 'rb').read(), b'FAKE-LK2ND-IMG')
        self.assertEqual(open(os.path.join(self.out, want['lsrc']), 'rb').read(), b'FAKE-LK2ND-SOURCE-GZ')
        sys_gz = os.path.join(self.out, want['system'])
        with open(sys_gz, 'rb') as f:
            hdr = f.read(10)
        self.assertEqual(hdr[:2], b'\x1f\x8b')
        # gzip -n leaves FNAME (bit 3) clear and mtime 0, so no local path leaks into the header.
        self.assertEqual(hdr[3] & 0x08, 0)
        self.assertEqual(hdr[4:8], b'\x00\x00\x00\x00')
        with gzip.open(sys_gz, 'rb') as f:
            self.assertEqual(f.read(), b'FAKE-SYSTEM-IMAGE-PAYLOAD-0123456789\n')

        # Verify SHA256SUMS lines: 6 lines, lowercase 64-hex, two spaces, bare basename, accurate hashes.
        with open(os.path.join(self.out, 'SHA256SUMS'), 'r', encoding='utf-8') as f:
            lines = f.read().splitlines()
        self.assertEqual(len(lines), 6)
        seen = {}
        for line in lines:
            m = re.fullmatch(r'([0-9a-f]{64})  ([^/\s]+)', line)
            self.assertIsNotNone(m, 'bad SHA256SUMS line: %r' % line)
            digest, name = m.group(1), m.group(2)
            seen[name] = digest
        self.assertEqual(set(seen), set(want.values()))
        for name, digest in seen.items():
            self.assertEqual(digest, sha256_file(os.path.join(self.out, name)), name)

        # Verify call sequence and options passed to each tool.
        calls = self.calls()
        self.assertEqual([c['tool'] for c in calls], ['pack.py', 'deploy-rootfs.sh', 'mkstore.sh', 'mkimage.sh'])

        pack_call, deploy_call, mkstore_call, mkimage_call = calls
        self.assertEqual(pack_call['args'], ['check', os.path.join(self.kdir, 'boot-thinksmart.img')])

        self.assertEqual(deploy_call['env']['PREBUILT_DAEMON'], self.daemon)
        self.assertEqual(deploy_call['env']['DEVICE_OVERLAY'],
                         os.path.join(REPO, 'tools', 'linux', 'thinksmart', 'overlay'))
        self.assertEqual(deploy_call['env']['KERNEL_IMAGE'], os.path.join(self.kdir, 'boot-thinksmart.img'))
        self.assertEqual(deploy_call['env']['TZ_NAME'], 'UTC')
        self.assertEqual(deploy_call['env']['VENDOR_TGZ'], '')
        self.assertEqual(deploy_call['env']['EXTRA_PACKAGES'], '')
        self.assertEqual(deploy_call['env']['BUILD_TAGS'], '')
        self.assertTrue(deploy_call['env']['TECHO5_BUILD_DIR'].startswith(self.out + os.sep + '.thinksmart-work.'))
        self.assertIn('--version', deploy_call['args'])
        self.assertEqual(deploy_call['args'][deploy_call['args'].index('--version') + 1], self.VERSION)
        self.assertIn('--out', deploy_call['args'])
        rootfs_tmp = deploy_call['args'][deploy_call['args'].index('--out') + 1]
        self.assertTrue(rootfs_tmp.startswith(self.out + os.sep + '.thinksmart-work.'))

        # mkstore.sh: -r <rootfs> -k none -S 2048 -w <temp> -o <store>, no -F, no -W.
        ms = mkstore_call['args']
        self.assertEqual(ms[ms.index('-r') + 1], rootfs_tmp)
        self.assertEqual(ms[ms.index('-k') + 1], 'none')
        self.assertEqual(ms[ms.index('-S') + 1], '2048')
        self.assertTrue(ms[ms.index('-w') + 1].startswith(self.out + os.sep + '.thinksmart-work.'))
        store_tmp = ms[ms.index('-o') + 1]
        self.assertTrue(store_tmp.startswith(self.out + os.sep + '.thinksmart-work.'))
        self.assertNotIn('-F', ms)
        self.assertNotIn('-W', ms)

        # mkimage.sh: -K <kernel-dir> -s <store> -w <temp> -o <system.img>.
        mi = mkimage_call['args']
        self.assertEqual(mi[mi.index('-K') + 1], self.kdir)
        self.assertEqual(mi[mi.index('-s') + 1], store_tmp)
        self.assertTrue(mi[mi.index('-w') + 1].startswith(self.out + os.sep + '.thinksmart-work.'))
        self.assertTrue(mi[mi.index('-o') + 1].startswith(self.out + os.sep + '.thinksmart-work.'))

        # Stdout prints every release.ps1 parameter parsed from release.ps1 with its matching filename.
        param_to_key = {
            'ThinkSmartRootfs': 'rootfs',
            'ThinkSmartBoot': 'boot',
            'ThinkSmartKernelSource': 'ksrc',
            'ThinkSmartSystem': 'system',
            'ThinkSmartLk2nd': 'lk2nd',
            'ThinkSmartLk2ndSource': 'lsrc',
        }
        self.assertEqual(set(params), set(param_to_key))
        for param in params:
            expected_path = os.path.join(self.out, want[param_to_key[param]])
            self.assertIn('-%s "%s"' % (param, expected_path), r.stdout)

        # Temp dir cleaned up and nothing written to fake HOME.
        self.assertEqual(os.listdir(self.fake_tmp), [])
        self.assertEqual(os.listdir(self.fake_home), [])

    def test_prerelease_version(self):
        ver = 'v1.6.72-rc.1'
        r = self.run_script(['--version', ver, '--kernel-dir', self.kdir, '--lk2nd-dir', self.ldir, '--out', self.out])
        self.assertEqual(r.returncode, 0, r.stderr)
        _, want = parse_release_ps1(ver, self.KVER, self.LK2ND_TAG)
        inst = parse_installer_names(ver)
        self.assertEqual(want['system'], inst['system'])
        self.assertEqual(want['lk2nd'], inst['lk2nd'])
        self.assertEqual(set(os.listdir(self.out)), set(want.values()) | {'SHA256SUMS', 'kernel.config'})

    def test_argument_errors(self):
        cases = [
            ([], '--version is required'),
            (['--version', self.VERSION], '--kernel-dir is required'),
            (['--version', self.VERSION, '--kernel-dir', self.kdir], '--lk2nd-dir is required'),
            (['--version', self.VERSION, '--kernel-dir', self.kdir, '--lk2nd-dir', self.ldir], '--out is required'),
            (['--version'], '--version needs a value'),
            (['--version', self.VERSION, '--kernel-dir', self.kdir, '--lk2nd-dir', self.ldir, '--out', self.out, '--bogus'],
             'unknown argument'),
            (['--version', '1.6.72', '--kernel-dir', self.kdir, '--lk2nd-dir', self.ldir, '--out', self.out],
             'invalid --version'),
            (['--version', 'spot-v1.6.72', '--kernel-dir', self.kdir, '--lk2nd-dir', self.ldir, '--out', self.out],
             'invalid --version'),
            (['--version', 'v1.6', '--kernel-dir', self.kdir, '--lk2nd-dir', self.ldir, '--out', self.out],
             'invalid --version'),
            (['--version', self.VERSION, '--kernel-dir', os.path.join(self.d, 'missing'), '--lk2nd-dir', self.ldir,
              '--out', self.out], '--kernel-dir not found'),
            (['--version', self.VERSION, '--kernel-dir', self.kdir, '--lk2nd-dir', os.path.join(self.d, 'missing'),
              '--out', self.out], '--lk2nd-dir not found'),
            (['--version', self.VERSION, '--kernel-dir', self.kdir, '--lk2nd-dir', self.ldir, '--out', self.kdir],
             'same directory as --kernel-dir'),
            (['--version', self.VERSION, '--kernel-dir', self.kdir, '--lk2nd-dir', self.ldir, '--out', self.ldir],
             'same directory as --lk2nd-dir'),
        ]
        for args, msg in cases:
            with self.subTest(args=args):
                r = self.run_script(args)
                self.assertNotEqual(r.returncode, 0)
                self.assertIn(msg, r.stderr)
        self.assertEqual(self.calls(), [])
        self.assertFalse(os.path.exists(self.out))

        # Missing or nonexistent PREBUILT_DAEMON.
        r = self.run_script(env_extra={'PREBUILT_DAEMON': None})
        self.assertNotEqual(r.returncode, 0)
        self.assertIn('PREBUILT_DAEMON', r.stderr)

        r = self.run_script(env_extra={'PREBUILT_DAEMON': os.path.join(self.d, 'no-daemon')})
        self.assertNotEqual(r.returncode, 0)
        self.assertIn('PREBUILT_DAEMON not found', r.stderr)

        # --out pointing to an existing regular file.
        file_out = self.write_bytes(os.path.join(self.d, 'not-a-dir'), b'x')
        r = self.run_script(['--version', self.VERSION, '--kernel-dir', self.kdir, '--lk2nd-dir', self.ldir,
                             '--out', file_out])
        self.assertNotEqual(r.returncode, 0)
        self.assertIn('not a directory', r.stderr)
        self.assertEqual(self.calls(), [])

    def test_refuses_dirty_tree(self):
        r = self.run_script(env_extra={'FAKE_GIT_DIRTY': ' M tools/release.ps1'})
        self.assertNotEqual(r.returncode, 0)
        self.assertIn('dirty', r.stderr)
        self.assertEqual(self.calls(), [])
        self.assertFalse(os.path.exists(self.out))

    def test_refuses_non_tag_checkout(self):
        r = self.run_script(env_extra={
            'FAKE_GIT_HEAD': '1111111111111111111111111111111111111111',
            'FAKE_GIT_TAG': '2222222222222222222222222222222222222222',
        })
        self.assertNotEqual(r.returncode, 0)
        self.assertIn('not at tag ' + self.VERSION, r.stderr)
        self.assertEqual(self.calls(), [])
        self.assertFalse(os.path.exists(self.out))

    def test_refuses_missing_tag(self):
        r = self.run_script(env_extra={'FAKE_GIT_NO_TAG': '1'})
        self.assertNotEqual(r.returncode, 0)
        self.assertIn('tag %s does not exist' % self.VERSION, r.stderr)
        self.assertEqual(self.calls(), [])
        self.assertFalse(os.path.exists(self.out))

    def test_refuses_pack_check_failure_before_building(self):
        r = self.run_script(env_extra={'FAKE_PACK_FAIL': '1'})
        self.assertNotEqual(r.returncode, 0)
        self.assertIn('pack.py check', r.stderr)
        self.assertEqual([c['tool'] for c in self.calls()], ['pack.py'])
        self.assertFalse(os.path.exists(self.out))

    def test_refuses_missing_or_ambiguous_inputs(self):
        # Missing each required kernel file.
        for name in ('boot-thinksmart.img', 'vmlinuz', 'apq8053-lenovo-cd-18781y.dtb', 'kernel.config'):
            p = os.path.join(self.kdir, name)
            saved = pathlib.Path(p).read_bytes()
            os.remove(p)
            try:
                r = self.run_script()
                self.assertNotEqual(r.returncode, 0)
                self.assertIn('missing ' + name, r.stderr)
            finally:
                self.write_bytes(p, saved)

        # Two kernel source tarballs -> refused.
        extra_ksrc = self.write_bytes(os.path.join(self.kdir, 'linux-7.1.4-techo5-thinksmart-source.tar.xz'), b'extra')
        try:
            r = self.run_script()
            self.assertNotEqual(r.returncode, 0)
            self.assertIn('found 2', r.stderr)
        finally:
            os.remove(extra_ksrc)

        # Missing lk2nd image.
        lp = os.path.join(self.ldir, 'lk2nd-thinksmart.img')
        saved = pathlib.Path(lp).read_bytes()
        os.remove(lp)
        try:
            r = self.run_script()
            self.assertNotEqual(r.returncode, 0)
            self.assertIn('missing lk2nd-thinksmart.img', r.stderr)
        finally:
            self.write_bytes(lp, saved)

        # Two lk2nd source tarballs -> refused.
        extra_lsrc = self.write_bytes(os.path.join(self.ldir, 'lk2nd-24.0-source.tar.gz'), b'extra')
        try:
            r = self.run_script()
            self.assertNotEqual(r.returncode, 0)
            self.assertIn('found 2', r.stderr)
        finally:
            os.remove(extra_lsrc)

        self.assertEqual(self.calls(), [])
        self.assertFalse(os.path.exists(self.out))

    def test_strips_caller_env_overrides_for_release_rootfs(self):
        r = self.run_script(env_extra={
            'HOST': '198.51.100.1',
            'VENDOR_TGZ': '/tmp/vendor.tar.gz',
            'EXTRA_PACKAGES': 'busybox-extras',
            'BUILD_TAGS': 'spot',
            'TZ_NAME': 'America/Chicago',
        })
        self.assertEqual(r.returncode, 0, r.stderr)
        deploy_call = [c for c in self.calls() if c['tool'] == 'deploy-rootfs.sh'][0]
        self.assertEqual(deploy_call['env']['HOST'], '')
        self.assertEqual(deploy_call['env']['VENDOR_TGZ'], '')
        self.assertEqual(deploy_call['env']['EXTRA_PACKAGES'], '')
        self.assertEqual(deploy_call['env']['BUILD_TAGS'], '')
        self.assertEqual(deploy_call['env']['TZ_NAME'], 'UTC')


    def test_helpers_are_copied_and_bin_src_is_required(self):
        r = self.run_script()
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(pathlib.Path(self.bin_dir, 'techo5-librespot-arm').read_bytes(), b'FAKE-HELPER')
        r = self.run_script(env_extra={'BIN_SRC': None})
        self.assertNotEqual(r.returncode, 0)
        self.assertIn('--bin-src is required', r.stderr)

    def test_refuses_a_helper_in_bin_that_is_not_the_releases(self):
        os.makedirs(self.bin_dir, exist_ok=True)
        self.write_bytes(os.path.join(self.bin_dir, 'techo5-aec-arm'), b'DEV-BUILD')
        r = self.run_script()
        self.assertNotEqual(r.returncode, 0)
        self.assertIn('is not one of the release', r.stderr)
        self.assertEqual([c['tool'] for c in self.calls() if c['tool'] == 'deploy-rootfs.sh'], [])

if __name__ == '__main__':
    unittest.main()
