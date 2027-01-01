#!/usr/bin/env python3
"""Offline tests for techo5-lib.sh's userdata ext4 boot check (t5_ext4_sb_errors, t5_fsck_dev,
t5_fsck_flush_log, and t5_data_fsck). No root, no Docker, no network.

    python3 tools/test_data_fsck.py
"""
import os
import shutil
import subprocess
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
LINUX = os.path.join(HERE, 'linux')
LIB = os.path.join(LINUX, 'techo5-lib.sh')


class DataFsck(unittest.TestCase):
    def run_sh(self, script):
        path = '/usr/sbin:/sbin:' + os.environ.get('PATH', '')
        for tool in ('e2fsck', 'mkfs.ext4', 'debugfs'):
            if not shutil.which(tool, path=path):
                self.skipTest('needs %s on host' % tool)
        env = dict(os.environ, PATH=path, LIB=LIB)
        r = subprocess.run(['sh', '-c', script], env=env, capture_output=True, text=True)
        return r.returncode, r.stdout + r.stderr

    def test_clean_superblock_writes_no_fsck_log(self):
        rc, out = self.run_sh(r'''
            set -e
            d=$(mktemp -d)
            trap 'rm -rf "$d"' EXIT
            dd if=/dev/zero of="$d/data.ext4" bs=1M count=16 2>/dev/null
            mkfs.ext4 -q -F "$d/data.ext4"
            log() { echo "log: $*"; }
            T5_RUN="$d/run" T5_FSCK_ALLOW_FILE=1
            . "$LIB"
            t5_ext4_sb_errors "$d/data.ext4" && echo "SB_ERR" || echo "SB_CLEAN"
            t5_fsck_dev "$d/data.ext4"
            echo "status=$(cat "$d/run/fsck-status")"
            t5_fsck_flush_log "$d/log"
            [ -e "$d/log/fsck.log" ] && echo "LOG_WRITTEN" || echo "NO_LOG"
        ''')
        self.assertEqual(rc, 0, out)
        self.assertIn('SB_CLEAN\n', out)
        self.assertIn('status=clean\n', out)
        self.assertIn('NO_LOG\n', out)

    def test_superblock_error_count_escalates_to_fy_and_clears_count(self):
        rc, out = self.run_sh(r'''
            set -e
            d=$(mktemp -d)
            trap 'rm -rf "$d"' EXIT
            dd if=/dev/zero of="$d/data.ext4" bs=1M count=16 2>/dev/null
            mkfs.ext4 -q -F "$d/data.ext4"
            debugfs -w -R "set_super_value state 1" "$d/data.ext4" 2>/dev/null
            debugfs -w -R "set_super_value error_count 332" "$d/data.ext4" 2>/dev/null
            log() { echo "log: $*"; }
            T5_RUN="$d/run" T5_FSCK_ALLOW_FILE=1
            . "$LIB"
            t5_ext4_sb_errors "$d/data.ext4" && echo "BEFORE=ERR" || echo "BEFORE=CLEAN"
            t5_fsck_dev "$d/data.ext4"
            echo "status=$(cat "$d/run/fsck-status")"
            t5_ext4_sb_errors "$d/data.ext4" && echo "AFTER=ERR" || echo "AFTER=CLEAN"
            mkdir -p "$d/log"
            ln -s "$d/victim" "$d/log/fsck.log"
            t5_fsck_flush_log "$d/log"
            [ ! -L "$d/log/fsck.log" ] && [ -f "$d/log/fsck.log" ] && echo "LOG_SAFE"
            [ ! -e "$d/victim" ] && echo "VICTIM_UNTOUCHED"
            echo "mode=$(stat -c %a "$d/log/fsck.log")"
        ''')
        self.assertEqual(rc, 0, out)
        self.assertIn('BEFORE=ERR\n', out)
        self.assertIn('status=repaired\n', out)
        self.assertIn('AFTER=CLEAN\n', out)
        self.assertIn('LOG_SAFE\n', out)
        self.assertIn('VICTIM_UNTOUCHED\n', out)
        self.assertIn('mode=600\n', out)

    def test_uncorrected_preen_error_escalates_to_fy(self):
        rc, out = self.run_sh(r'''
            set -e
            d=$(mktemp -d)
            trap 'rm -rf "$d"' EXIT
            dd if=/dev/zero of="$d/data.ext4" bs=1M count=16 2>/dev/null
            mkfs.ext4 -q -F "$d/data.ext4"
            echo hello > "$d/hello"
            debugfs -w -R "write $d/hello /hello" "$d/data.ext4" 2>/dev/null
            # Mark not cleanly unmounted (state 0) and corrupt /hello's inode mode so e2fsck -p scans
            # inodes, exits with bit 4 (uncorrected), and t5_fsck_dev escalates to -fy.
            debugfs -w -R "set_super_value state 0" "$d/data.ext4" 2>/dev/null
            debugfs -w -R "set_inode_field /hello mode 0170000" "$d/data.ext4" 2>/dev/null
            log() { echo "log: $*"; }
            T5_RUN="$d/run" T5_FSCK_ALLOW_FILE=1
            . "$LIB"
            t5_ext4_sb_errors "$d/data.ext4" && echo "SB_ERR" || echo "SB_CLEAN"
            t5_fsck_dev "$d/data.ext4"
            echo "status=$(cat "$d/run/fsck-status")"
            e2fsck -fn "$d/data.ext4" >/dev/null 2>&1 && echo "HEALED"
        ''')
        self.assertEqual(rc, 0, out)
        self.assertIn('SB_CLEAN\n', out)
        self.assertIn('status=repaired\n', out)
        self.assertIn('HEALED\n', out)

    def test_log_rotates_past_64_kib(self):
        rc, out = self.run_sh(r'''
            set -e
            d=$(mktemp -d)
            trap 'rm -rf "$d"' EXIT
            mkdir -p "$d/run" "$d/log"
            dd if=/dev/zero bs=1024 count=70 2>/dev/null | tr '\0' x > "$d/log/fsck.log"
            printf 'fresh line\n' > "$d/run/fsck.out"
            T5_RUN="$d/run"
            . "$LIB"
            t5_fsck_flush_log "$d/log"
            [ -f "$d/log/fsck.log.1" ] && echo "ROTATED"
            cat "$d/log/fsck.log"
        ''')
        self.assertEqual(rc, 0, out)
        self.assertIn('ROTATED\n', out)
        self.assertIn('fresh line\n', out)

    def test_already_mounted_data_and_store_userdata_repair(self):
        rc, out = self.run_sh(r'''
            set -e
            d=$(mktemp -d)
            trap 'rm -rf "$d"' EXIT
            dd if=/dev/zero of="$d/data.ext4" bs=1M count=16 2>/dev/null
            mkfs.ext4 -q -F "$d/data.ext4"
            mkdir -p "$d/sys/fake0" "$d/ld" "$d/run"
            printf '%s /store/userdata ext4 ro,noatime,nosuid,nodev 0 0\n%s /data ext4 ro,noatime,nosuid,nodev 0 0\n' \
                "$d/data.ext4" "$d/data.ext4" > "$d/mounts"
            echo 0 > "$d/sys/fake0/errors_count"
            calls=""
            mountpoint() { return 0; }
            readlink() { echo "/dev/fake0"; }
            umount() { calls="${calls}umount:$1;"; awk -v mp="$1" '$2 != mp' "$d/mounts" > "$d/mounts.tmp"; mv "$d/mounts.tmp" "$d/mounts"; }
            mkdir() { [ "$2" = "/store/userdata/techo5" ] && return 0; command mkdir "$@"; }
            mount() {
                calls="${calls}mount:$*;"
                if [ "$1" = "--bind" ]; then
                    printf '%s %s ext4 rw,noatime,nosuid,nodev 0 0\n' "$d/data.ext4" "$3" >> "$d/mounts"
                else
                    printf '%s %s ext4 %s 0 0\n' "$5" "$6" "$4" >> "$d/mounts"
                fi
            }
            log() { echo "log: $*"; }
            T5_RUN="$d/run" T5_MOUNTS="$d/mounts" T5_EXT4_SYS="$d/sys" T5_FSCK_ALLOW_FILE=1
            . "$LIB"
            # 1. Clean + no marker -> touches nothing.
            t5_data_fsck "$d/ld"
            echo "clean_calls=$calls"
            # 2. errors_count > 0 -> unmounts /data and /store/userdata, repairs, remounts both.
            echo 332 > "$d/sys/fake0/errors_count"
            t5_data_fsck "$d/ld"
            echo "err_calls=$calls"
            echo "err_status=$(cat "$d/run/fsck-status")"
            # 3. Same boot with fsck-ran already present and no marker -> does not loop.
            calls=""
            t5_data_fsck "$d/ld"
            echo "repeat_calls=$calls"
            # 4. Explicit fsck-next-boot marker -> runs full check and removes marker.
            echo 0 > "$d/sys/fake0/errors_count"
            : > "$d/ld/fsck-next-boot"
            t5_data_fsck "$d/ld"
            echo "marker_calls=$calls"
            [ ! -e "$d/ld/fsck-next-boot" ] && echo "MARKER_GONE"
            echo "marker_status=$(cat "$d/run/fsck-status")"
        ''')
        self.assertEqual(rc, 0, out)
        self.assertIn('clean_calls=\n', out)
        self.assertIn('umount:/data;umount:/store/userdata;', out)
        self.assertIn('mount:-t ext4 -o rw,noatime,nosuid,nodev,commit=60 ', out)
        self.assertNotIn('-o ro,', out)
        self.assertIn('mount:--bind /store/userdata/techo5 /data;', out)
        self.assertIn('err_status=repaired\n', out)
        self.assertIn('repeat_calls=\n', out)
        self.assertIn('MARKER_GONE\n', out)
        self.assertIn('marker_status=checked\n', out)

    def test_timeout_exit_code_does_not_escalate_to_second_run(self):
        rc, out = self.run_sh(r'''
            set -e
            d=$(mktemp -d)
            trap 'rm -rf "$d"' EXIT
            dd if=/dev/zero of="$d/data.ext4" bs=1M count=16 2>/dev/null
            mkfs.ext4 -q -F "$d/data.ext4"
            runs=0
            _t5_e2fsck_calls="$d/calls"
            log() { echo "log: $*"; }
            T5_RUN="$d/run" T5_FSCK_ALLOW_FILE=1
            . "$LIB"
            _t5_e2fsck() { echo "$1" >> "$_t5_e2fsck_calls"; return 124; }
            t5_fsck_dev "$d/data.ext4" || true
            wc -l < "$_t5_e2fsck_calls" | tr -d ' '
            cat "$d/run/fsck-status"
        ''')
        self.assertEqual(rc, 0, out)
        self.assertIn('\n1\nfailed (rc=124)\n', '\n' + out)

    def test_already_mounted_device_returns_early_without_writing_capable(self):
        rc, out = self.run_sh(r'''
            set -e
            d=$(mktemp -d)
            trap 'rm -rf "$d"' EXIT
            dd if=/dev/zero of="$d/mmcblk0p16" bs=1M count=16 2>/dev/null
            mkfs.ext4 -q -F "$d/mmcblk0p16"
            printf '%s / ext4 rw,noatime 0 0\n' "$d/mmcblk0p16" > "$d/mounts"
            T5_RUN="$d/run" T5_MOUNTS="$d/mounts" T5_FSCK_ALLOW_FILE=1
            . "$LIB"
            _t5_e2fsck() { echo "CALLED"; return 8; }
            t5_fsck_dev "$d/mmcblk0p16"
            [ -e "$d/run/fsck-capable" ] && echo "CAPABLE" || echo "NO_CAPABLE"
            [ -e "$d/run/fsck-status" ] && echo "STATUS" || echo "NO_STATUS"
        ''')
        self.assertEqual(rc, 0, out)
        self.assertNotIn('CALLED', out)
        self.assertIn('NO_CAPABLE\nNO_STATUS\n', out)


if __name__ == '__main__':
    unittest.main()
