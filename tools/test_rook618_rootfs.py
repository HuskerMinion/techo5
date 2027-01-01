#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Offline checks for the Echo Spot 6.18 root filesystem variant (tools/linux/rook618, stages S5 and S6).

    python3 -B tools/test_rook618_rootfs.py

Covers: device.conf (board, update key, built-in Wi-Fi and Bluetooth, partitions by name), the mdev rules,
build-rootfs.sh's refusals, deploy-rootfs.sh's rook618 checks (run before anything is built) and its KERNEL_IMAGE
step (run alone, on a synthetic boot image), the mkrootfs.sh kernel-id step (run on a synthetic tarball), and that the
other boards' build paths are untouched.
Nothing here builds a daemon, touches the network or a device.
"""
import gzip
import hashlib
import io
import os
import re
import shutil
import struct
import subprocess
import tarfile
import tempfile
import unittest
from pathlib import Path

LINUX = Path(__file__).resolve().parent / "linux"
OVER = LINUX / "rook618" / "overlay"


def sh(script, env=None, cwd=None):
    return subprocess.run(["sh", "-c", script], capture_output=True, text=True, env=env, cwd=cwd)


def kid_tar(path, files, prefix=""):
    with tarfile.open(path, "w:gz") as t:
        for name, data in files.items():
            ti = tarfile.TarInfo(prefix + name)
            b = data.encode()
            ti.size = len(b)
            t.addfile(ti, io.BytesIO(b))


GOOD = {"etc/techo5/kernel-release": "6.18.56-mt8163\n", "etc/techo5/kernel-build": "4242\n"}


class Rook618(unittest.TestCase):
    def test_device_conf(self):
        conf = OVER / "etc/techo5/device.conf"
        txt = conf.read_text()
        self.assertIn("\nT5_BOARD=rook618\n", txt)
        self.assertIn("\nT5_ROOTFS_KEY=arm-rook618\n", txt)  # the line the 6.18 init checks, verbatim
        self.assertNotIn("\r", txt)
        for absent in ("VENDOR_VDEC_STORE", "WIFI_DRIVER_CONF", "BT_UART", "BT_HCD", "BT_BAUD"):
            self.assertNotRegex(txt, r"(?m)^" + absent + "=", absent)
        # S6: the kernel is on trial like a slot and goes with the 618/618b pair, as on cronos618
        self.assertIn("\nKERNEL_UPDATE=1\n", txt)
        self.assertIn("\nKERNEL_SLOT_PAIR=1\n", txt)
        self.assertNotIn("No KERNEL_UPDATE", txt)
        self.assertRegex(txt, r"(?m)^RTC_GUARD=1$")
        # proven on the desk Spot: 6.18 writes the RTC after NTP (the guard stays for a board that is not)
        self.assertTrue((LINUX / "rook618/overlay/etc/techo5/rtc-proven").is_file())
        # sourced the way boot.sh does, with sysfs's partition names faked
        with tempfile.TemporaryDirectory() as td:
            for n, name in ((9, "boot"), (11, "system"), (13, "userdata")):
                d = Path(td) / f"mmcblk0p{n}"
                d.mkdir()
                (d / "uevent").write_text(f"MAJOR=179\nPARTN={n}\nPARTNAME={name}\n")
            c = txt.replace("/sys/class/block/", f"{td}/")
            self.assertEqual(c.count(td), 1)
            Path(td, "conf").write_text(c)
            r = sh(f'. {td}/conf\necho "$T5_BOARD|$T5_ROOTFS_KEY|$STORE_DEV|$DATA_DEV|$WIFI_MODULE|$BT_MODULE|$HW_WAIT|$WIFI_POWER_SAVE"')
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(r.stdout.strip(), "rook618|arm-rook618|/dev/mmcblk0p11|/dev/mmcblk0p13|builtin|builtin|"
                         "/dev/snd/controlC0 /sys/class/backlight/display-backlight/brightness|off")
        # the key differs from the Spot's 4.9 one (plain arm) and the Show 5's 6.18 one
        self.assertNotIn("arm-rook618", (LINUX / "cronos618/overlay/etc/techo5/device.conf").read_text())
        # the 6.18 library checks this very key on the Spot
        lib = (LINUX / "mt8163/kernel/sysinit/sysinit-lib.sh").read_text()
        self.assertIn("SL_ROOTFS_KEY=arm-rook618", lib)
        # boot.sh's builtin paths exist for both
        tl = (LINUX / "techo5-lib.sh").read_text()
        self.assertIn('if [ "$mod" = builtin ]; then', tl)
        self.assertIn('[ "$mod" = builtin ] || [ -d "${T5_SYS_BT:-/sys/class/bluetooth}/hci0" ]', tl)

    def test_mdev(self):
        base = (LINUX / "rootfs/etc/mdev.conf").read_text()
        mine = (OVER / "etc/mdev.conf").read_text()
        self.assertTrue(mine.startswith(base), "the rook618 mdev.conf must start with the shared one")
        for rule in ("dri/.*", "video[0-9]*", "media[0-9]*", "snd/.*"):
            self.assertRegex(mine, r"(?m)^" + re.escape(rule) + r"\s+0:0 \d+$")
        self.assertRegex(mine, r"(?m)^mali0\s+0:0 600$")
        self.assertNotRegex(mine, r"(?m)^Vcodec")  # no hardware video decoder on the Spot's 6.18 kernel

    def test_overlay_has_no_blobs(self):
        files = sorted(str(p.relative_to(OVER)) for p in OVER.rglob("*") if p.is_file())
        self.assertEqual(files, ["etc/mdev.conf", "etc/techo5/device.conf", "etc/techo5/rtc-proven"])

    def test_build_rootfs_refusals(self):
        env = {k: v for k, v in os.environ.items() if k not in ("KERNEL_IMAGE", "KERNEL_ID_TGZ", "ALLOW_NO_KERNEL", "HOST")}
        script = LINUX / "rook618" / "build-rootfs.sh"
        r = subprocess.run(["bash", str(script), "/nonexistent/out.tar.gz"], env=env, capture_output=True, text=True)
        self.assertEqual(r.returncode, 2, r.stderr)
        self.assertIn("KERNEL_ID_TGZ", r.stderr)
        # S6: the release boot image is needed, as on cronos618, unless told
        r = subprocess.run(["bash", str(script), "/nonexistent/out.tar.gz"], env=dict(env, KERNEL_ID_TGZ="/x/k.tgz"),
                           capture_output=True, text=True)
        self.assertEqual(r.returncode, 2, r.stderr)
        self.assertIn("KERNEL_IMAGE=<out>/boot-rook.img is needed", r.stderr)
        # with it (or ALLOW_NO_KERNEL=1) the script goes on to deploy-rootfs.sh, which refuses the missing kernel id
        for extra in ({"KERNEL_IMAGE": "/x/boot-rook.img"}, {"ALLOW_NO_KERNEL": "1"}):
            r = subprocess.run(["bash", str(script), "/nonexistent/out.tar.gz"], env=dict(env, KERNEL_ID_TGZ="/x/k.tgz", **extra),
                               capture_output=True, text=True)
            self.assertEqual(r.returncode, 1, (extra, r.stderr))
            self.assertIn("needs KERNEL_ID_TGZ", r.stderr)
        txt = script.read_text()
        self.assertIn("export BUILD_TAGS=spot", txt)
        self.assertIn("export DEVICE_OVERLAY=$HERE/overlay", txt)

    def _deploy(self, td, **env_over):
        """deploy-rootfs.sh up to its first build step; TECHO5_INPUTS has no models, so a run that passes the
        rook618 checks stops at the models check of --out, before any build or network use."""
        env = {k: v for k, v in os.environ.items() if k not in ("KERNEL_IMAGE", "KERNEL_ID_TGZ", "MODULES_TGZ", "HOST")}
        env.update(DEVICE_OVERLAY=str(OVER), TECHO5_INPUTS=str(Path(td) / "no-inputs"), GO="/nonexistent/go")
        env.update(env_over)
        return subprocess.run(["bash", str(LINUX / "deploy-rootfs.sh"), "--out", str(Path(td) / "out.tar.gz")],
                              env=env, capture_output=True, text=True)

    def test_deploy_rootfs_checks_first(self):
        with tempfile.TemporaryDirectory() as td:
            r = self._deploy(td)
            self.assertEqual(r.returncode, 1)
            self.assertIn("needs KERNEL_ID_TGZ", r.stderr)
            good = Path(td) / "kid.tgz"
            kid_tar(good, GOOD)
            # S6: KERNEL_IMAGE is taken (checked later, against the kernel id): the run goes on to the models
            r = self._deploy(td, KERNEL_ID_TGZ=str(good), KERNEL_IMAGE=str(Path(td) / "boot-rook.img"))
            self.assertEqual(r.returncode, 1)
            self.assertNotIn("KERNEL_IMAGE", r.stderr)
            self.assertIn("no wake word models", r.stderr)
            bad = Path(td) / "bad.tgz"
            kid_tar(bad, dict(GOOD, **{"lib/modules/x/extra/y.ko": "ko"}))
            r = self._deploy(td, KERNEL_ID_TGZ=str(bad))
            self.assertEqual(r.returncode, 1)
            self.assertIn("must hold exactly", r.stderr)
            r = self._deploy(td, KERNEL_ID_TGZ=str(Path(td) / "missing.tgz"))
            self.assertIn("needs KERNEL_ID_TGZ", r.stderr)
            # a good tarball passes: the run goes on to the (missing) models, nothing was built
            r = self._deploy(td, KERNEL_ID_TGZ=str(good))
            self.assertEqual(r.returncode, 1)
            self.assertIn("no wake word models", r.stderr)
            self.assertNotIn("building", r.stdout)
            # never --install: slotctl writes slots a and b only (checked before HOST is used)
            r = subprocess.run(["bash", str(LINUX / "deploy-rootfs.sh"), "--install"],
                               env=dict(os.environ, DEVICE_OVERLAY=str(OVER), KERNEL_ID_TGZ=str(good),
                                        HOST="nohost.invalid", TECHO5_INPUTS=str(Path(td) / "no-inputs"),
                                        GO="/nonexistent/go"), capture_output=True, text=True)
            self.assertEqual(r.returncode, 1)
            self.assertIn("--install is not for the rook618 image", r.stderr)
            # the Show 5 on 6.18 is not asked for a kernel id
            r = self._deploy(td, DEVICE_OVERLAY=str(LINUX / "cronos618" / "overlay"))
            self.assertIn("no wake word models", r.stderr)

    def test_deploy_rootfs_stages_the_kernel_id(self):
        dep = (LINUX / "deploy-rootfs.sh").read_text()
        m = re.search(r'\nelif \[ "\$board" = rook618 \]; then\n(.*?)\nelse\n\trm -rf "\$STAGE/overlay/usr/share/licenses/wireless-regdb"\nfi', dep, re.S)
        self.assertIsNotNone(m, "the rook618 staging branch moved")
        self.assertIn('cp "$KERNEL_ID_TGZ" "$STAGE/inputs/kernel-id.tar.gz"', m.group(1))
        self.assertIn("wireless-regdb", m.group(1))
        self.assertNotIn("MODULES_TGZ", m.group(1))
        # no 64-bit ffmpeg and no video decoder for rook618 yet; the panfrost GPU helper as on cronos618, never the kbase one
        f64 = re.search(r'^([a-z0-9|]+)\)\n\tF64=', dep, re.M)
        self.assertNotIn("rook618", f64.group(1).split("|"))
        gpu = re.search(r'^if (.*); then\n\tG=\$ROOT/bin/techo5-gpu-arm M=\$ROOT/bin/techo5-mesa-arm\.tar\.gz', dep, re.M)
        self.assertIsNotNone(gpu, "the panfrost Mesa branch moved")
        self.assertIn('"$board" = rook618', gpu.group(1))
        self.assertIn('if [ -z "$board" ]; then\n\tG=$ROOT/bin/techo5-gpu-arm M=$ROOT/bin/techo5-mesa-arm-kbase.tar.gz', dep)
        # the late KERNEL_IMAGE board list takes the Spot on 6.18 too (S6)
        self.assertIn("athena|skylight|thinksmart|cronos618|checkers618|crown618|rook618) ;;", dep)

    def _kernel_step(self, td, board, kid_build="4242", img_build="4242", check_rc=0, kid_name="kernel-build"):
        """deploy-rootfs.sh's KERNEL_IMAGE step alone: a synthetic boot image, the kernel id (rook618) or module
        tarball (cronos618), a fake check-boot.py that records its arguments, the real kernel-build-id.py."""
        dep = (LINUX / "deploy-rootfs.sh").read_text()
        step = dep[dep.index("# The kernel goes in after the line endings are fixed too"):dep.index("\nOUT=/data/techo5-linux/")]
        td = Path(td)
        root = td / "root"
        kdir = root / "tools/linux/mt8163/kernel"
        kdir.mkdir(parents=True)
        shutil.copy(LINUX / "mt8163/kernel/kernel-build-id.py", kdir / "kernel-build-id.py")
        (kdir / "check-boot.py").write_text(f"import sys\nopen({str(td / 'checks')!r}, 'a').write(' '.join(sys.argv[1:]) + '\\n')\n"
                                            f"sys.exit({check_rc})\n")
        stage = td / "stage"
        (stage / "overlay/etc/techo5").mkdir(parents=True)
        (stage / "overlay/etc/techo5/device.conf").write_text(f"T5_BOARD={board}\n")
        k = gzip.compress(b"\0" * 9 + f"Linux version 6.18.56-x (a@b) (clang) #{img_build} SMP PREEMPT 2026\n".encode()) + b"DTB"
        hdr = bytearray(2048)
        hdr[0:8] = b"ANDROID!"
        struct.pack_into("<I", hdr, 8, len(k))
        struct.pack_into("<I", hdr, 36, 2048)
        img = td / "boot.img"
        img.write_bytes(bytes(hdr) + k)
        tgz = td / "k.tgz"
        kid_tar(tgz, {"etc/techo5/kernel-release": "6.18.56-x\n", f"etc/techo5/{kid_name}": kid_build + "\n"})
        var = "KERNEL_ID_TGZ" if board == "rook618" else "MODULES_TGZ"
        script = f"set -euo pipefail\nSTAGE={stage}\nROOT={root}\nKERNEL_IMAGE={img}\n{var}={tgz}\n{step}\necho STEP-DONE\n"
        r = subprocess.run(["bash", "-c", script], capture_output=True, text=True)
        checks = (td / "checks").read_text() if (td / "checks").exists() else ""
        return r, checks, img, stage

    def test_deploy_rootfs_kernel_image_step(self):
        with tempfile.TemporaryDirectory() as td:
            r, checks, img, stage = self._kernel_step(td, "rook618")
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertIn("STEP-DONE", r.stdout)
            # checked as a released Spot image with the release init, against the LLVM baseline first
            self.assertEqual(checks.splitlines()[0].split()[:3], ["--board", "rook", "--system"])
            self.assertIn("hardening-baseline-rook-llvm.json", checks)
            kd = stage / "overlay/usr/share/techo5/kernel"
            self.assertEqual((kd / "boot-rook.img").read_bytes(), img.read_bytes())
            self.assertEqual((kd / "boot-rook.img.sha256").read_text(),
                             hashlib.sha256(img.read_bytes()).hexdigest() + "  boot-rook.img\n")
            self.assertEqual(sorted(p.name for p in kd.iterdir()), ["boot-rook.img", "boot-rook.img.sha256"])
        with tempfile.TemporaryDirectory() as td:   # the kernel id of another build: refused before the check
            r, checks, _, stage = self._kernel_step(td, "rook618", kid_build="4243")
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("KERNEL_ID_TGZ is for kernel build #4243 but KERNEL_IMAGE is build #4242", r.stderr)
            self.assertEqual(checks, "")
            self.assertFalse((stage / "overlay/usr/share/techo5/kernel").exists())
        with tempfile.TemporaryDirectory() as td:   # no kernel-build in the id tarball
            r, _, _, _ = self._kernel_step(td, "rook618", kid_name="kernel-other")
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("KERNEL_ID_TGZ has no etc/techo5/kernel-build", r.stderr)
        with tempfile.TemporaryDirectory() as td:   # not a released rook image (both baselines refuse)
            r, checks, _, stage = self._kernel_step(td, "rook618", check_rc=1)
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("not a released rook 6.18 boot image", r.stderr)
            self.assertEqual(len(checks.splitlines()), 2)
            self.assertIn("hardening-baseline-rook.json", checks.splitlines()[1])
            self.assertFalse((stage / "overlay/usr/share/techo5/kernel").exists())
        with tempfile.TemporaryDirectory() as td:   # cronos618 is as it was: MODULES_TGZ, --board cronos, boot-cronos.img
            r, checks, _, stage = self._kernel_step(td, "cronos618")
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertEqual(checks.splitlines()[0].split()[:3], ["--board", "cronos", "--system"])
            self.assertIn("hardening-baseline-cronos-llvm.json", checks)
            self.assertTrue((stage / "overlay/usr/share/techo5/kernel/boot-cronos.img").is_file())
        with tempfile.TemporaryDirectory() as td:
            r, _, _, _ = self._kernel_step(td, "cronos618", kid_build="1")
            self.assertIn("MODULES_TGZ is for kernel build #1 but KERNEL_IMAGE is build #4242", r.stderr)

    def test_mkrootfs_kernel_id_step(self):
        txt = (LINUX / "mkrootfs.sh").read_text()
        m = re.search(r'\nif \[ -f "\$IN/inputs/kernel-id.tar.gz" \]; then\n.*?\nfi\n', txt, re.S)
        self.assertTrue(m, "mkrootfs.sh lost the kernel-id step")
        self.assertLess(txt.index('if [ -f "$IN/inputs/modules.tar.gz" ]; then'), m.start())
        with tempfile.TemporaryDirectory() as td:
            td = Path(td)

            def run(files, prefix="", regdb=True, modules=False):
                (td / "in/inputs").mkdir(parents=True, exist_ok=True)
                kid_tar(td / "in/inputs/kernel-id.tar.gz", files, prefix)
                mt = td / "in/inputs/modules.tar.gz"
                if modules:
                    mt.write_bytes(b"x")
                elif mt.exists():
                    mt.unlink()
                R = td / "root"
                shutil.rmtree(R, ignore_errors=True)
                (R / "etc/techo5").mkdir(parents=True)
                if regdb:
                    (R / "lib/firmware").mkdir(parents=True)
                    for f in ("regulatory.db", "regulatory.db.p7s"):
                        (R / "lib/firmware" / f).write_text("x")
                    (R / "usr/share/licenses/wireless-regdb").mkdir(parents=True)
                    (R / "usr/share/licenses/wireless-regdb/LICENSE").write_text("ISC")
                return sh(f'set -e\nsay() {{ :; }}\nIN={td}/in\nR={R}\n{m.group(0)}\n'), R

            r, R = run(GOOD)
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertEqual((R / "etc/techo5/kernel-release").read_text(), "6.18.56-mt8163\n")
            self.assertEqual((R / "etc/techo5/kernel-build").read_text(), "4242\n")
            self.assertFalse((R / "lib/modules").exists())
            r, R = run(GOOD, prefix="./")  # a tarball made with -C dir . works too
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertEqual((R / "etc/techo5/kernel-build").read_text(), "4242\n")
            for bad, why in (
                (dict(GOOD, **{"etc/techo5/kernel-build": "12a\n"}), "not a kernel kernel-build"),
                (dict(GOOD, **{"etc/techo5/kernel-build": "1\n2\n"}), "not one line"),
                (dict(GOOD, **{"etc/techo5/kernel-release": "six\n"}), "not a kernel kernel-release"),
                ({"etc/techo5/kernel-release": "6.18.56\n"}, "must hold exactly"),
                (dict(GOOD, **{"etc/techo5/device.conf": "T5_BOARD=x\n"}), "must hold exactly"),
            ):
                r, _ = run(bad)
                self.assertNotEqual(r.returncode, 0, why)
                self.assertIn(why, r.stderr)
            r, _ = run(GOOD, regdb=False)
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("regulatory.db", r.stderr)
            r, _ = run(GOOD, modules=True)
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("do not go together", r.stderr)

    def test_other_boards_untouched(self):
        # nothing in the shared overlay mentions the new board or key
        for p in (LINUX / "rootfs").rglob("*"):
            if p.is_file():
                self.assertNotIn("rook618", p.read_text(errors="ignore"), p)
        # the cronos618 build is as it was: modules, its own key
        dep = (LINUX / "deploy-rootfs.sh").read_text()
        self.assertIn('if [ "$board" = cronos618 ] || [ "$board" = checkers618 ] || [ "$board" = crown618 ]; then\n\t[ -n "${MODULES_TGZ:-}" ]', dep)
        self.assertIn("T5_ROOTFS_KEY=arm-cronos618", (LINUX / "cronos618/overlay/etc/techo5/device.conf").read_text())


if __name__ == "__main__":
    unittest.main(verbosity=1)
