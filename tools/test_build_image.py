#!/usr/bin/env python3
"""Offline tests for tools/linux/build-image.sh and mkimage.py. Nothing is built.

    python3 tools/test_build_image.py

Stand-ins for go and python record what build-image.sh asks of them. The script runs under the bash
on PATH, so on macOS this is bash 3.2, where "${a[@]}" of an empty array stops a set -u script
("unbound variable"); bash 4.4 and later let it pass, so the test also reads the script for the form.
"""
import importlib.util
import io
import os
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPT = os.path.join(HERE, 'linux', 'build-image.sh')
BASH = shutil.which('bash')

RECORD = '#!/bin/sh\nfor a in "$@"; do printf \'%s\\n\' "$a"; done >> "$RECORD"\n'


@unittest.skipUnless(BASH and os.name == 'posix', 'needs bash on a POSIX system')
class BuildImage(unittest.TestCase):
    def run_script(self, *args, **env):
        with tempfile.TemporaryDirectory() as tmp:
            inputs = os.path.join(tmp, 'inputs')
            os.mkdir(inputs)
            open(os.path.join(inputs, 'alpine-minirootfs-3.19.0-armv7.tar.gz'), 'w').close()
            go = os.path.join(tmp, 'go')
            py = os.path.join(tmp, 'python')
            with open(go, 'w') as f:
                f.write('#!/bin/sh\nexit 0\n')
            with open(py, 'w') as f:
                f.write(RECORD)
            os.chmod(go, 0o755)
            os.chmod(py, 0o755)
            record = os.path.join(tmp, 'args')
            e = dict(os.environ, TECHO5_INPUTS=inputs, GO=go, PYTHON=py, RECORD=record)
            for k in ('KERNEL', 'KERNEL_IMAGE'):
                e.pop(k, None)
            e.update(env)
            p = subprocess.run([BASH, SCRIPT, '-o', os.path.join(tmp, 'out', 'boot.img')] + list(args),
                               env=e, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
            self.assertEqual(p.returncode, 0, p.stdout)
            self.assertNotIn('unbound variable', p.stdout)
            with open(record, encoding='utf-8') as f:
                return f.read().split('\n')[:-1]

    def test_no_key_and_no_kernel_pass_nothing(self):
        # Both arrays empty: the build published with releases, and the one bash 3.2 stopped on.
        got = self.run_script('--no-key')
        self.assertNotIn('', got)
        self.assertNotIn('--kernel', got)
        self.assertFalse([a for a in got if 'authorized_keys' in a], got)
        self.assertIn('--apk', got)
        self.assertEqual(got[-2], '-o')

    def test_key_and_kernel_are_passed_whole(self):
        got = self.run_script(KERNEL='/tmp/a kernel/Image.gz-dtb')
        self.assertNotIn('', got)
        self.assertEqual(got[got.index('--kernel') + 1], '/tmp/a kernel/Image.gz-dtb')
        keys = [i for i, a in enumerate(got) if a.endswith('techo5_ed25519.pub=/root/.ssh/authorized_keys')]
        self.assertEqual(len(keys), 1, got)
        self.assertEqual(got[keys[0] - 1], '--copy')

    def test_every_array_expansion_survives_set_u_on_bash_3(self):
        with open(SCRIPT, encoding='utf-8') as f:
            src = '\n'.join(line for line in f.read().split('\n') if not line.lstrip().startswith('#'))
        self.assertIn('set -euo pipefail', src)
        guarded = re.sub(r'\$\{(\w+)\[@\]\+"\$\{\1\[@\]\}"\}', '', src)
        self.assertEqual(re.findall(r'\$\{\w+\[[@*]\][^}]*\}', guarded), [])

    def test_the_guarded_form_in_this_bash(self):
        # The form itself, under this machine's bash and set -u: nothing from an empty array, each
        # element whole from a full one.
        script = ('set -u; e=(); f=("a b" c); n() { echo $#; }; '
                  'n ${e[@]+"${e[@]}"}; n ${f[@]+"${f[@]}"}; n x ${e[@]+"${e[@]}"} y')
        p = subprocess.run([BASH, '-c', script], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        self.assertEqual((p.returncode, p.stdout), (0, '0\n2\n2\n'))


class AddTar(unittest.TestCase):
    def names(self, skip):
        spec = importlib.util.spec_from_file_location('mkimage', os.path.join(HERE, 'linux', 'mkimage.py'))
        mk = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mk)
        with tempfile.TemporaryDirectory() as tmp:
            apk = os.path.join(tmp, 'a.apk')
            with tarfile.open(apk, 'w:gz') as tf:
                for name in ('.PKGINFO', './.SIGN.RSA.key.rsa.pub', '/.post-upgrade', './sbin/foo', 'etc/.keep'):
                    info = tarfile.TarInfo(name)
                    info.size = 1
                    tf.addfile(info, io.BytesIO(b'x'))
                for name in ('.', './'):
                    info = tarfile.TarInfo(name)
                    info.type = tarfile.DIRTYPE
                    tf.addfile(info)
            c = mk.Cpio()
            c.add_tar(apk, skip_dotfiles=skip)
            return sorted(mk.verify_cpio(c.finish()))

    def test_a_packages_own_files_stay_out(self):
        self.assertEqual(self.names(True), ['etc/.keep', 'sbin/foo'])

    def test_a_root_filesystem_keeps_its_dotfiles_as_they_are_named(self):
        self.assertEqual(self.names(False),
                         ['.PKGINFO', '.SIGN.RSA.key.rsa.pub', '.post-upgrade', 'etc/.keep', 'sbin/foo'])


if __name__ == '__main__':
    unittest.main()
