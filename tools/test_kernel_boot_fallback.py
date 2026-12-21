#!/usr/bin/env python3
"""boot.sh's t5_kernel_boot: the kernel trial is counted, and put back at the end, even when the daemon
cannot run (tools/linux/rootfs/etc/techo5/boot.sh)."""
import hashlib
import os
import pathlib
import subprocess
import tempfile
import unittest

REPO = pathlib.Path(__file__).resolve().parent.parent
BOOT_SH = REPO / "tools" / "linux" / "rootfs" / "etc" / "techo5" / "boot.sh"

PART_SIZE = 1 << 20


def sha(b):
    return hashlib.sha256(b).hexdigest()


class KernelBootFallback(unittest.TestCase):
    def setUp(self):
        self.td = tempfile.TemporaryDirectory()
        self.t = pathlib.Path(self.td.name)
        (self.t / "sys" / "mmcblk0p20").mkdir(parents=True)
        (self.t / "sys" / "mmcblk0p20" / "uevent").write_text("MAJOR=179\nPARTNAME=boot\n")
        (self.t / "sys" / "mmcblk0p8").mkdir(parents=True)
        (self.t / "sys" / "mmcblk0p8" / "uevent").write_text("MAJOR=179\nPARTNAME=recovery\n")
        for n in ("mmcblk0p20", "mmcblk0p8"):
            (self.t / "sys" / n / "size").write_text(str(PART_SIZE // 512) + "\n")
        (self.t / "dev").mkdir()
        self.kd = self.t / "kernel"
        self.kd.mkdir()
        self.logdir = self.t / "logdir"
        self.logdir.mkdir()
        self.trial = b"TRIAL-KERNEL" * 1000
        self.prev = b"ANDROID!" + b"PREVIOUS-KERNEL" * 900
        part = bytearray(b"\xee" * PART_SIZE)
        part[: len(self.trial)] = self.trial
        self.part = self.t / "dev" / "mmcblk0p20"
        self.part.write_bytes(bytes(part))
        (self.kd / "prev.img").write_bytes(self.prev)
        (self.kd / "prev.sha256").write_text(sha(self.prev) + "  prev.img\n")
        self.calls = self.t / "calls.log"
        self.slotfile = self.t / "slot"
        self.slotfile.write_text("618b\n")

    def tearDown(self):
        self.td.cleanup()

    def state(self, tries, shipped="5" * 64):
        (self.kd / "state").write_text(f"trial {tries} {sha(self.trial)} {len(self.trial)} {shipped}\n")

    def daemon(self, body):
        d = self.t / "techo5"
        d.write_text("#!/bin/sh\n" + body)
        d.chmod(0o755)
        return d

    def run_boot(self, daemon=None, board="cronos618", extra=""):
        fake = self.t / "fakebin"
        fake.mkdir(exist_ok=True)
        for name in ("slotctl", "reboot"):
            f = fake / name
            f.write_text(f'#!/bin/sh\necho "{name} $*" >> "{self.calls}"\n')
            f.chmod(0o755)
        script = f"""
        LOGDIR="{self.logdir}"
        T5_LOGDIR="{self.logdir}"
        log() {{ echo "$*" >> "{self.t}/boot.log"; }}
        eval "$(sed -n '/^t5_kv() {{/,/^}}/p' "{BOOT_SH}")"
        eval "$(sed -n '/^t5_kernel_part_dev() {{/,/^}}/p' "{BOOT_SH}")"
        eval "$(sed -n '/^t5_kstate_write() {{/,/^}}/p' "{BOOT_SH}")"
        eval "$(sed -n '/^t5_kread() {{/,/^}}/p' "{BOOT_SH}")"
        eval "$(sed -n '/^t5_ksha() {{/,/^}}/p' "{BOOT_SH}")"
        eval "$(sed -n '/^t5_klen() {{/,/^}}/p' "{BOOT_SH}")"
        eval "$(sed -n '/^t5_kernel_boot() {{/,/^}}/p' "{BOOT_SH}")"
        T5_TEST=1
        T5_KERNEL_DIR="{self.kd}"
        T5_DAEMON="{daemon or (self.t / 'no-such-techo5')}"
        T5_BOOT_LOG="{self.t}/boot.log"
        T5_SYS_BLOCK="{self.t}/sys"
        T5_DEV_DIR="{self.t}/dev"
        T5_DROP_CACHES="{self.t}/drop_caches"
        T5_SLOT_FILE="{self.slotfile}"
        T5_SLOTCTL="{fake}/slotctl"
        T5_REBOOT="{fake}/reboot"
        T5_REBOOT_FORCE="{fake}/reboot -f"  # never the real one, whatever happens to the fake above
        T5_BOARD={board}
        {"KERNEL_SLOT_PAIR=1" if board in ("cronos618", "rook618") else ""}
        T5_KTMP="{self.t}/kread"
        {extra}
        t5_kernel_boot
        """
        return subprocess.run(["sh", "-c", script], capture_output=True, text=True, timeout=60)

    def calls_made(self):
        return self.calls.read_text().split("\n") if self.calls.exists() else []

    def test_daemon_that_works_is_left_alone(self):
        self.state(2)
        res = self.run_boot(self.daemon(f'echo "trial 1 {sha(self.trial)} {len(self.trial)} {"5"*64}" > "{self.kd}/state"\nexit 0\n'))
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertTrue((self.kd / "state").read_text().startswith("trial 1 "))

    def test_missing_daemon_counts_the_try_here(self):
        self.state(2)
        res = self.run_boot()
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertTrue((self.kd / "state").read_text().startswith("trial 1 "), (self.kd / "state").read_text())
        self.assertNotIn("reboot", "".join(self.calls_made()))

    def test_crashing_daemon_counts_the_try_here(self):
        self.state(1)
        res = self.run_boot(self.daemon("kill -SEGV $$\n"))
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertTrue((self.kd / "state").read_text().startswith("trial 0 "))

    def test_daemon_that_counted_then_failed_is_not_counted_twice(self):
        self.state(2)
        res = self.run_boot(self.daemon(f'echo "trial 1 {sha(self.trial)} {len(self.trial)} {"5"*64}" > "{self.kd}/state"\nexit 1\n'))
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertTrue((self.kd / "state").read_text().startswith("trial 1 "))

    def test_no_tries_left_puts_the_previous_kernel_back(self):
        self.state(0, shipped="b" * 64)
        (self.kd / "prev-slot").write_text("618\n")
        res = self.run_boot()
        self.assertEqual(res.returncode, 0, res.stderr)
        part = self.part.read_bytes()
        self.assertEqual(part[: len(self.prev)], self.prev)
        self.assertEqual(len(part), PART_SIZE, "the partition file grew or shrank")
        end = max(len(self.trial), len(self.prev))
        self.assertEqual(part[end:], b"\xee" * (PART_SIZE - end), "bytes past the images changed")
        self.assertFalse((self.kd / "state").exists())
        self.assertFalse((self.kd / "writing").exists())
        self.assertFalse((self.kd / "prev-slot").exists())
        self.assertIn("b" * 64, (self.kd / "bad").read_text().split())
        self.assertEqual((self.logdir / "restart-reason").read_text().strip(), "recovery")
        calls = self.calls_made()
        self.assertIn("slotctl rollback", calls)
        self.assertIn("reboot ", calls)

    def test_previous_kernel_not_matching_its_sum_is_not_written(self):
        self.state(0)
        (self.kd / "prev.sha256").write_text("0" * 64 + "\n")
        before = self.part.read_bytes()
        res = self.run_boot()
        self.assertEqual(self.part.read_bytes(), before)
        self.assertTrue((self.kd / "state").read_text().startswith("failed "))
        self.assertNotIn("reboot ", self.calls_made())
        self.assertNotEqual(res.returncode, 0)

    def test_partition_not_holding_the_trial_drops_the_trial_and_writes_nothing(self):
        self.state(0)
        other = bytearray(self.part.read_bytes())
        other[:4] = b"XXXX"
        self.part.write_bytes(bytes(other))
        res = self.run_boot()
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertEqual(self.part.read_bytes(), bytes(other))
        self.assertFalse((self.kd / "state").exists())
        self.assertNotIn("reboot ", self.calls_made())

    def test_skylight_uses_the_recovery_partition(self):
        rec = self.t / "dev" / "mmcblk0p8"
        part = bytearray(b"\xee" * PART_SIZE)
        part[: len(self.trial)] = self.trial
        rec.write_bytes(bytes(part))
        self.part.write_bytes(b"\x00" * PART_SIZE)  # boot holds something else: never touched
        self.state(0)
        res = self.run_boot(board="skylight")
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertEqual(rec.read_bytes()[: len(self.prev)], self.prev)
        self.assertEqual(self.part.read_bytes(), b"\x00" * PART_SIZE)
        self.assertNotIn("slotctl rollback", self.calls_made())

    def test_rook618_uses_the_boot_partition_and_its_slot_pair(self):
        """The Echo Spot on 6.18 (device.conf KERNEL_SLOT_PAIR=1, as cronos618): the previous kernel goes back to
        boot, under the writing mark, recovery (TWRP on the Spot) is never touched, and prev-slot is rolled back."""
        rec = self.t / "dev" / "mmcblk0p8"
        rec_bytes = b"\x5a" * PART_SIZE
        rec.write_bytes(rec_bytes)
        self.state(0, shipped="d" * 64)
        (self.kd / "prev-slot").write_text("618\n")
        res = self.run_boot(board="rook618")
        self.assertEqual(res.returncode, 0, res.stderr)
        part = self.part.read_bytes()
        self.assertEqual(part[: len(self.prev)], self.prev)
        self.assertEqual(len(part), PART_SIZE)
        self.assertEqual(rec.read_bytes(), rec_bytes, "recovery must not be touched")
        self.assertFalse((self.kd / "writing").exists())
        self.assertFalse((self.kd / "prev-slot").exists())
        self.assertFalse((self.kd / "state").exists())
        self.assertIn("d" * 64, (self.kd / "bad").read_text().split())
        calls = self.calls_made()
        self.assertIn("slotctl rollback", calls)
        self.assertIn("reboot ", calls)

    def test_rook618_half_write_under_the_mark_is_restored(self):
        self.state(2)
        (self.kd / "writing").write_text("x\n")
        other = bytearray(self.part.read_bytes())
        other[:8] = b"ANDROID?"
        self.part.write_bytes(bytes(other))
        res = self.run_boot(board="rook618")
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertEqual(self.part.read_bytes()[: len(self.prev)], self.prev)
        self.assertIn("reboot ", self.calls_made())

    def test_rook618_device_conf_opts_in_like_cronos618(self):
        """The flags the fallback reads are in the Spot's 6.18 device.conf, as in cronos618's."""
        for board in ("rook618", "cronos618"):
            conf = (REPO / "tools" / "linux" / board / "overlay" / "etc" / "techo5" / "device.conf").read_text()
            self.assertIn("\nKERNEL_SLOT_PAIR=1\n", conf, board)
            self.assertIn("\nKERNEL_UPDATE=1\n", conf, board)
            self.assertIn("\nT5_BOARD=%s\n" % board, conf, board)

    def test_not_on_trial_does_nothing(self):
        (self.kd / "state").write_text(f"good {sha(self.trial)} {len(self.trial)} {'5'*64}\n")
        before = self.part.read_bytes()
        res = self.run_boot()
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertEqual(self.part.read_bytes(), before)
        self.assertTrue((self.kd / "state").read_text().startswith("good "))

    def test_missing_device_node_keeps_the_trial(self):
        self.state(0)
        self.part.unlink()
        res = self.run_boot()
        self.assertNotEqual(res.returncode, 0)
        self.assertTrue((self.kd / "state").read_text().startswith("trial 0 "))
        self.assertNotIn("reboot ", self.calls_made())

    def test_short_read_keeps_the_trial(self):
        self.state(0)
        self.part.write_bytes(self.trial[:100])  # shorter than the image on trial
        res = self.run_boot()
        self.assertNotEqual(res.returncode, 0)
        self.assertTrue((self.kd / "state").read_text().startswith("trial 0 "))

    def test_writing_mark_that_cannot_be_made_stops_the_write(self):
        self.state(0)
        (self.kd / "writing.tmp").mkdir()  # the mark cannot be written
        before = self.part.read_bytes()
        res = self.run_boot()
        self.assertNotEqual(res.returncode, 0)
        self.assertEqual(self.part.read_bytes(), before)
        self.assertNotIn("reboot ", self.calls_made())

    def test_previous_kernel_too_big_for_the_partition_is_not_written(self):
        self.prev = b"ANDROID!" + b"\x01" * PART_SIZE
        (self.kd / "prev.img").write_bytes(self.prev)
        (self.kd / "prev.sha256").write_text(sha(self.prev) + "\n")
        self.state(0)
        before = self.part.read_bytes()
        res = self.run_boot()
        self.assertNotEqual(res.returncode, 0)
        self.assertEqual(self.part.read_bytes(), before)
        self.assertTrue((self.kd / "state").read_text().startswith("failed "))

    def test_previous_kernel_not_a_boot_image_is_not_written(self):
        self.prev = b"NOTABOOT" * 100
        (self.kd / "prev.img").write_bytes(self.prev)
        (self.kd / "prev.sha256").write_text(sha(self.prev) + "\n")
        self.state(0)
        before = self.part.read_bytes()
        res = self.run_boot()
        self.assertNotEqual(res.returncode, 0)
        self.assertEqual(self.part.read_bytes(), before)

    def test_failed_write_is_not_success(self):
        self.state(0)
        res = self.run_boot(extra='T5_DD=false')
        self.assertNotEqual(res.returncode, 0)
        self.assertTrue((self.kd / "state").read_text().startswith("failed "))
        self.assertTrue((self.kd / "writing").exists(), "the mark stays after a failed write, as the daemon leaves it")
        self.assertNotIn("reboot ", self.calls_made())

    def test_write_that_did_not_reach_the_partition_is_not_success(self):
        # dd "succeeds" but nothing lands (as a write left in a cache that is then dropped).
        self.state(0)
        res = self.run_boot(extra='T5_DD=true')
        self.assertNotEqual(res.returncode, 0)
        self.assertTrue((self.kd / "state").read_text().startswith("failed "))
        self.assertNotIn("reboot ", self.calls_made())

    def test_cache_that_cannot_be_dropped_is_not_success(self):
        self.state(0)
        res = self.run_boot(extra=f'T5_DROP_CACHES="{self.t}/no/such/dir/drop"')
        self.assertNotEqual(res.returncode, 0)
        self.assertNotIn("reboot ", self.calls_made())

    def broken_tool(self, name):
        # A shell function: it wins over PATH and over busybox's own applets alike.
        return f"{name}() {{ return 1; }}"

    def test_failing_sha256sum_keeps_the_trial(self):
        self.state(0)
        before = self.part.read_bytes()
        res = self.run_boot(extra=self.broken_tool("sha256sum"))
        self.assertNotEqual(res.returncode, 0)
        self.assertTrue((self.kd / "state").read_text().startswith("trial 0 "))
        self.assertEqual(self.part.read_bytes(), before)

    def test_unreadable_previous_kernel_length_writes_nothing(self):
        # Only the previous image's length fails (the trial's read works): no write, the trial marked failed.
        self.state(0)
        before = self.part.read_bytes()
        res = self.run_boot(extra="t5_klen() { return 1; }")
        self.assertNotEqual(res.returncode, 0)
        self.assertTrue((self.kd / "state").read_text().startswith("failed "))
        self.assertIn("length could not be read", (self.t / "boot.log").read_text())
        self.assertEqual(self.part.read_bytes(), before)

    def test_failed_reboot_is_forced_and_said(self):
        self.state(0)
        res = self.run_boot(extra='T5_REBOOT=false; T5_REBOOT_FORCE=false')
        self.assertNotEqual(res.returncode, 0)
        self.assertEqual(self.part.read_bytes()[: len(self.prev)], self.prev)
        self.assertIn("COULD NOT BE REBOOTED", (self.t / "boot.log").read_text())
    def test_athena_restores_boot_without_cronos_mark_or_slot(self):
        self.state(0)
        (self.kd / "prev-slot").write_text("618\n")  # a cronos file: athena ignores it
        res = self.run_boot(board="athena")
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertEqual(self.part.read_bytes()[: len(self.prev)], self.prev)
        self.assertFalse((self.kd / "writing").exists())
        self.assertNotIn("slotctl rollback", self.calls_made())
        self.assertIn("reboot ", self.calls_made())
    def test_empty_or_odd_prev_slot_rolls_nothing_back(self):
        for content in ("", "\n", "garbage\n"):
            self.setUp()
            self.state(0)
            (self.kd / "prev-slot").write_text(content)
            res = self.run_boot()
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertNotIn("slotctl rollback", self.calls_made(), repr(content))
            self.tearDown()
        self.setUp()

    def test_prev_slot_with_a_carriage_return_is_read(self):
        self.state(0)
        (self.kd / "prev-slot").write_text("618\r\n")
        res = self.run_boot()
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertIn("slotctl rollback", self.calls_made())

    def raw_state(self, line):
        (self.kd / "state").write_text(line + "\n")

    def test_kernel_marked_bad_before_the_write(self):
        self.state(0, shipped="c" * 64)
        res = self.run_boot(extra='T5_DD=false')
        self.assertNotEqual(res.returncode, 0)
        self.assertIn("c" * 64, (self.kd / "bad").read_text().split())

    def test_bad_that_cannot_be_marked_stops_the_write(self):
        self.state(0)
        (self.kd / "bad").mkdir()
        before = self.part.read_bytes()
        res = self.run_boot()
        self.assertNotEqual(res.returncode, 0)
        self.assertEqual(self.part.read_bytes(), before)
        self.assertNotIn("reboot ", self.calls_made())

    def test_half_write_under_the_mark_is_restored_not_dropped(self):
        self.state(2)
        (self.kd / "writing").write_text("x\n")
        other = bytearray(self.part.read_bytes())
        other[:8] = b"ANDROID?"  # half written: no longer the image on trial
        self.part.write_bytes(bytes(other))
        res = self.run_boot()
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertEqual(self.part.read_bytes()[: len(self.prev)], self.prev)
        self.assertFalse((self.kd / "state").exists())
        self.assertIn("reboot ", self.calls_made())

    def test_state_validation(self):
        w, l = sha(self.trial), len(self.trial)
        for line, ok in [
            (f"trial 02 {w} {l} {'5'*64}", True),
            (f"trial 08 {w} {l} {'5'*64}", False),
            (f"trial 4 {w} {l} {'5'*64}", False),
            (f"trial 1 {w} 99999999999999999999 {'5'*64}", False),
            (f"trial 1 {w} 0 {'5'*64}", False),
            (f"trial 1 {w} {l} {'S'*64}", False),
            (f"trial 1 {w[:63]} {l} {'5'*64}", False),
        ]:
            self.setUp()
            self.raw_state(line)
            res = self.run_boot()
            got = (self.kd / "state").read_text().strip()
            if ok:
                self.assertEqual(res.returncode, 0, line + res.stderr)
                self.assertTrue(got.startswith("trial 1 "), (line, got))
            else:
                self.assertNotEqual(res.returncode, 0, line)
                self.assertEqual(got, line, "an unreadable state must be left as it is")
                self.assertNotIn("Syntax error", res.stderr + res.stdout, line)
            self.tearDown()
        self.setUp()

    def test_failed_write_is_tried_once_more(self):
        self.state(0)
        flaky = self.t / "flakydd"
        flaky.write_text(f'#!/bin/sh\nif [ ! -e "{self.t}/dd-once" ]; then : > "{self.t}/dd-once"; exit 1; fi\nexec dd "$@"\n')
        flaky.chmod(0o755)
        res = self.run_boot(extra=f'T5_DD="{flaky}"')
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertEqual(self.part.read_bytes()[: len(self.prev)], self.prev)

    def test_overrides_ignored_outside_tests(self):
        # Without T5_TEST=1 the fallback uses the device's own paths, whatever T5_* says.
        out = subprocess.run(["sh", "-c", f"""
            eval "$(sed -n '/^t5_kv() {{/,/^}}/p' "{BOOT_SH}")"
            T5_KERNEL_DIR=/elsewhere; T5_TEST=; t5_kv T5_KERNEL_DIR /data/techo5-linux/kernel
            T5_TEST=1; t5_kv T5_KERNEL_DIR /data/techo5-linux/kernel
            """], capture_output=True, text=True).stdout.split()
        self.assertEqual(out, ["/data/techo5-linux/kernel", "/elsewhere"])


if __name__ == "__main__":
    unittest.main()
