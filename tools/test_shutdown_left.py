#!/usr/bin/env python3
"""Offline tests for shutdown.sh's left(): whether a process killall5 signals still runs. A process
that ends between the listing of /proc and the read of its stat is skipped without a word: the
shell's "can't open /proc/513/stat: no such file" went to the console at most shutdowns. No root, no
Docker: /proc is a folder (T5_PROC).

    python3 tools/test_shutdown_left.py
"""
import os
import re
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SHUTDOWN = os.path.join(HERE, 'linux', 'rootfs', 'etc', 'techo5', 'shutdown.sh')


def left_source():
    with open(SHUTDOWN) as f:
        m = re.search(r'^left\(\) \{\n.*?^\}\n', f.read(), re.S | re.M)
    assert m, 'no left() in shutdown.sh'
    return m.group(0)


def stat(pid, state='S', ppid=1, session=100, comm='proc'):
    return '%d (%s) %s %d %d %d 0 -1 4194560 0 0\n' % (pid, comm, state, ppid, pid, session)


class Left(unittest.TestCase):
    def left(self, procs, gone=()):
        """Runs left() over a /proc with procs (pid -> stat line) and, for each pid in gone, a stat
        that is listed and cannot be opened. Returns (whether a process is left, what was printed)."""
        with tempfile.TemporaryDirectory() as d:
            os.mkdir(os.path.join(d, 'self'))
            with open(os.path.join(d, 'self', 'stat'), 'w') as f:
                f.write(stat(999, session=7, comm='sh'))
            for pid, line in procs.items():
                os.mkdir(os.path.join(d, str(pid)))
                with open(os.path.join(d, str(pid), 'stat'), 'w') as f:
                    f.write(line)
            for pid in gone:
                os.mkdir(os.path.join(d, str(pid)))
                os.symlink(os.path.join(d, 'nothing'), os.path.join(d, str(pid), 'stat'))
            r = subprocess.run(['sh', '-c', left_source() + 'left'], env=dict(os.environ, T5_PROC=d),
                               capture_output=True, text=True)
            return r.returncode == 0, r.stdout + r.stderr

    def test_a_process_that_ended_meanwhile_is_skipped_in_silence(self):
        left, out = self.left({1: stat(1, ppid=0, session=1, comm='init')}, gone=(513, 696))
        self.assertEqual(out, '')
        self.assertFalse(left)

    def test_a_process_still_running_is_left(self):
        left, out = self.left({1: stat(1, ppid=0, session=1), 640: stat(640, comm='a b) c')}, gone=(513,))
        self.assertEqual(out, '')
        self.assertTrue(left)

    def test_init_kernel_threads_zombies_and_this_session_are_not(self):
        left, out = self.left({
            1: stat(1, ppid=0, session=1, comm='init'),
            2: stat(2, ppid=0, session=0, comm='kthreadd'),
            33: stat(33, ppid=2, session=0, comm='kworker/0:1'),
            700: stat(700, state='Z'),
            998: stat(998, session=7, comm='shutdown.sh'),
        })
        self.assertEqual(out, '')
        self.assertFalse(left)


if __name__ == '__main__':
    unittest.main()
