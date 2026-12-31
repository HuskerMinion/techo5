#!/usr/bin/env python3
"""Offline tests for techo5-lib.sh's t5_mounted, and for boot.sh asking it about the store: a store
the init moved under a slot's root is mounted, though busybox's mountpoint says it is not, and is not
mounted a second time. No root, no Docker: the mount list is a file.

    python3 tools/test_store_mounted.py
"""
import os
import subprocess
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
LIB = os.path.join(HERE, 'linux', 'techo5-lib.sh')
BOOT = os.path.join(HERE, 'linux', 'rootfs', 'etc', 'techo5', 'boot.sh')

# /proc/mounts of a 2nd gen Show 5 booted from slot b (2026-12-22): the root is the store's
# slots/b bound as /, and the store itself is at /store, the same filesystem as its parent.
SLOT = '''rootfs / rootfs rw 0 0
devtmpfs /dev devtmpfs rw,relatime,size=441060k,nr_inodes=110265,mode=755 0 0
proc /proc proc rw,relatime 0 0
sysfs /sys sysfs rw,relatime 0 0
tmpfs /run tmpfs rw,relatime,mode=755 0 0
tmpfs /tmp tmpfs rw,relatime 0 0
/dev/mmcblk0p16 /data ext4 rw,noatime,resgid=1065,commit=60 0 0
/dev/mmcblk0p12 /store ext4 ro,noatime 0 0
/dev/mmcblk0p12 / ext4 ro,noatime 0 0
/dev/mmcblk0p16 /var/lib/bluetooth ext4 rw,noatime,resgid=1065,commit=60 0 0
'''
# The same unit with no store mounted: only a path under another mount, and a longer name, have
# "/store" in them.
BARE = '''rootfs / rootfs rw 0 0
proc /proc proc rw,relatime 0 0
/dev/mmcblk0p16 /data ext4 rw,noatime 0 0
/dev/mmcblk0p16 /store/userdata ext4 rw,noatime 0 0
/dev/mmcblk0p13 /storefront ext4 ro 0 0
'''


class StoreMounted(unittest.TestCase):
    def mounted(self, mounts, path):
        with tempfile.TemporaryDirectory() as d:
            m = os.path.join(d, 'mounts')
            if mounts is not None:
                with open(m, 'w') as f:
                    f.write(mounts)
            r = subprocess.run(['sh', '-c', '. "$LIB"; t5_mounted "$1"', 'sh', path],
                               env=dict(os.environ, LIB=LIB, T5_MOUNTS=m), capture_output=True, text=True)
            self.assertEqual(r.stdout + r.stderr, '')
            return r.returncode == 0

    def test_the_store_under_a_slots_root_is_mounted(self):
        self.assertTrue(self.mounted(SLOT, '/store'))
        self.assertTrue(self.mounted(SLOT, '/data'))
        self.assertTrue(self.mounted(SLOT, '/'))

    def test_what_is_not_in_the_list_is_not_mounted(self):
        self.assertFalse(self.mounted(BARE, '/store'))
        self.assertFalse(self.mounted(SLOT, '/vendor'))
        self.assertFalse(self.mounted(SLOT, '/var/lib'))

    def test_a_list_that_cannot_be_read_says_not_mounted_and_nothing_else(self):
        self.assertFalse(self.mounted(None, '/store'))

    def test_boot_sh_asks_the_mount_list_about_the_store(self):
        with open(BOOT) as f:
            lines = [l for l in f.read().splitlines() if 'mount -t ext4' in l and '/store' in l]
        self.assertEqual(len(lines), 1, lines)
        self.assertTrue(lines[0].startswith('t5_mounted /store || '), lines[0])


if __name__ == '__main__':
    unittest.main()
