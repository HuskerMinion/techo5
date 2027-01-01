#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Offline checks for the cronos 6.18 root filesystem variant (tools/linux/cronos618).

    python3 -B tools/test_cronos618_rootfs.py

Covers: device.conf (board, update key, Bluetooth as modules), the mdev rules, t5_bt_up's modules mode
(nothing loads before wlan0; btmtk before btmtksdio), the mkrootfs.sh module-tree step (run on a
synthetic tree with a fake depmod), and that the 4.9 Shows' build paths are untouched.
"""
import os
import re
import shutil
import subprocess
import tarfile
import tempfile
import time
import unittest
from pathlib import Path

LINUX = Path(__file__).resolve().parent / "linux"
OVER = LINUX / "cronos618" / "overlay"


def sh(script, env=None, cwd=None):
    return subprocess.run(["sh", "-c", script], capture_output=True, text=True, env=env, cwd=cwd)


class Cronos618(unittest.TestCase):
    def test_device_conf(self):
        conf = OVER / "etc/techo5/device.conf"
        txt = conf.read_text()
        self.assertIn("\nT5_BOARD=cronos618\n", txt)
        self.assertIn("\nT5_ROOTFS_KEY=arm-cronos618\n", txt)  # the line the 6.18 init checks, verbatim
        self.assertIn("\nKERNEL_UPDATE=1\n", txt)  # kernel trial/settle on; apply is a no-op for cronos
        self.assertIn("\nKERNEL_SLOT_PAIR=1\n", txt)  # boot.sh's fallback: the writing mark and prev-slot
        for other in ("athena", "skylight", "thinksmart"):  # no other board opts in
            self.assertNotIn("KERNEL_SLOT_PAIR", (LINUX / other / "overlay/etc/techo5/device.conf").read_text())
        self.assertNotIn("\r", txt)
        # sourced the way boot.sh does, with the kernel release faked
        r = sh(f'uname() {{ echo 6.18.56-mt8163-show; }}\n. {conf}\n'
               'echo "$T5_BOARD|$T5_ROOTFS_KEY|$WIFI_MODULE|$BT_MODULE|$HW_WAIT"')
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(r.stdout.strip(),
                         "cronos618|arm-cronos618|/lib/modules/6.18.56-mt8163-show/extra/mt76x8_wlan.ko|modules|"
                         "/dev/snd/controlC0 /sys/class/backlight/display-backlight/brightness")
        # the key the 4.9 Shows' rootfs update uses is plain "arm": this one differs
        self.assertNotEqual("arm-cronos618", "arm")

    def test_mdev(self):
        base = (LINUX / "rootfs/etc/mdev.conf").read_text()
        mine = (OVER / "etc/mdev.conf").read_text()
        self.assertTrue(mine.startswith(base), "the cronos618 mdev.conf must start with the shared one")
        for rule in ("dri/.*", "video[0-9]*", "media[0-9]*", "snd/.*"):
            self.assertRegex(mine, r"(?m)^" + re.escape(rule) + r"\s+0:0 \d+$")
        self.assertRegex(mine, r"(?m)^mali0\s+0:0 600$")
        self.assertRegex(mine, r"(?m)^Vcodec\s+0:0 600$")  # the hardware video decoder: root's only

    def _bt(self, wlan, files, with_stub_native=True):
        with tempfile.TemporaryDirectory() as td:
            d = Path(td) / "lib/modules/6.18.56-x/extra"
            d.mkdir(parents=True)
            for f in files:
                (d / f).write_text("ko")
            lib = (LINUX / "techo5-lib.sh").read_text().replace("d=/lib/modules/$(uname -r)/extra", f"d={d}")
            Path(td, "lib.sh").write_text(lib)
            # the library first, then the stubs (they replace its functions and the commands it calls)
            script = f'''
. {td}/lib.sh
log() {{ echo "LOG: $*"; }}
t5_tmp() {{ echo {td}; }}
uname() {{ echo 6.18.56-x; }}
sleep() {{ :; }}
ip() {{ [ "{wlan}" = yes ]; }}
insmod() {{ echo "INSMOD ${{1##*/}}"; }}
t5_bt_native() {{ echo NATIVE; }}
t5_bt_stack() {{ echo STACK; }}
t5_bt_bridge() {{ echo BRIDGE; return 1; }}
BT_WIFI_WAIT=2
T5_SYS_BT={td}/nosys
'''
            return sh(script + "\nt5_bt_up modules /tmp; echo rc=$?")

    def test_bt_modules_after_wifi(self):
        r = self._bt("yes", ["btmtk.ko", "btmtksdio.ko"])
        out = r.stdout.splitlines()
        self.assertEqual([l for l in out if l.startswith("INSMOD")], ["INSMOD btmtk.ko", "INSMOD btmtksdio.ko"], r)
        self.assertIn("NATIVE", out)
        self.assertIn("STACK", out)
        self.assertIn("rc=0", out)
        # no wlan0: nothing is loaded, Bluetooth stays off, no stack, no vendor bridge
        r = self._bt("no", ["btmtk.ko", "btmtksdio.ko"])
        self.assertNotIn("INSMOD", r.stdout)
        self.assertIn("no wlan0", r.stdout)
        self.assertIn("rc=1", r.stdout)
        self.assertNotIn("BRIDGE", r.stdout)
        # a module missing: nothing loaded
        r = self._bt("yes", ["btmtksdio.ko"])
        self.assertNotIn("INSMOD", r.stdout)
        self.assertIn("rc=1", r.stdout)

    def test_mkrootfs_module_step(self):
        txt = (LINUX / "mkrootfs.sh").read_text()
        m = re.search(r'\nif \[ -f "\$IN/inputs/modules.tar.gz" \]; then\n.*?\nfi\n', txt, re.S)
        self.assertTrue(m, "mkrootfs.sh lost the module-tree step")
        with tempfile.TemporaryDirectory() as td:
            td = Path(td)
            krel = "6.18.56-mt8163-show"

            def make_tar(files):
                src = td / "src"
                shutil.rmtree(src, ignore_errors=True)
                for f in files:
                    p = src / f
                    p.parent.mkdir(parents=True, exist_ok=True)
                    p.write_text("x")
                (td / "in/inputs").mkdir(parents=True, exist_ok=True)
                with tarfile.open(td / "in/inputs/modules.tar.gz", "w:gz") as t:
                    t.add(src / "lib", arcname="lib")

            fakebin = td / "bin"
            fakebin.mkdir()
            (fakebin / "depmod").write_text('#!/bin/sh\necho "$@" > "$FAKE_DEPMOD_LOG"\nexit 0\n')
            (fakebin / "depmod").chmod(0o755)

            def run(mods, regdb=True):
                make_tar(mods)
                R = td / "root"
                shutil.rmtree(R, ignore_errors=True)
                (R / "etc/techo5").mkdir(parents=True)
                (R / "usr/share/licenses/wireless-regdb").mkdir(parents=True)
                if regdb:
                    (R / "lib/firmware").mkdir(parents=True)
                    for f in ("regulatory.db", "regulatory.db.p7s"):
                        (R / "lib/firmware" / f).write_text("x")
                    (R / "usr/share/licenses/wireless-regdb/LICENSE").write_text("ISC")
                env = dict(os.environ, PATH=f"{fakebin}:{os.environ['PATH']}", FAKE_DEPMOD_LOG=str(td / "depmod.log"))
                script = f'set -e\nsay() {{ :; }}\nIN={td}/in\nR={R}\n{m.group(0)}\n'
                return sh(script, env=env), R

            good = [f"lib/modules/{krel}/extra/{n}" for n in ("mt76x8_wlan.ko", "btmtk.ko", "btmtksdio.ko")]
            r, R = run(good)
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertEqual((R / "etc/techo5/kernel-release").read_text(), krel + "\n")
            self.assertIn(krel, (td / "depmod.log").read_text())
            r, _ = run([f"lib/modules/{krel}/extra/btmtk.ko"])
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("mt76x8_wlan.ko", r.stderr)
            r, _ = run(good + ["lib/modules/6.99/extra/mt76x8_wlan.ko"])
            self.assertNotEqual(r.returncode, 0)
            r, _ = run(good, regdb=False)
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("regulatory.db", r.stderr)

    def test_other_boards_untouched(self):
        dep = (LINUX / "deploy-rootfs.sh").read_text()
        self.assertIn('if [ "$board" = cronos618 ] || [ "$board" = checkers618 ] || [ "$board" = crown618 ]; then', dep)
        # the wireless-regdb license directory only stays in a cronos618 image
        self.assertRegex(dep, r'else\n\trm -rf "\$STAGE/overlay/usr/share/licenses/wireless-regdb"\nfi')
        # the 4.9 Shows have no overlay: no board, so the kbase GPU branch still runs for them
        self.assertIn('if [ -z "$board" ]; then', dep)
        # nothing in the shared overlay or lib mentions the new key
        for p in (LINUX / "rootfs").rglob("*"):
            if p.is_file():
                self.assertNotIn("cronos618", p.read_text(errors="ignore"), p)
        # a mode the 4.9 devices never use: t5_bt_up changes only for BT_MODULE=modules
        lib = (LINUX / "techo5-lib.sh").read_text()
        self.assertIn('if [ "$mod" = modules ]; then', lib)
        for conf in (LINUX / "athena/overlay/etc/techo5/device.conf", LINUX / "thinksmart/overlay/etc/techo5/device.conf"):
            self.assertNotIn("BT_MODULE=modules", conf.read_text())
        # the overlay installs no key, no firmware blob and no Amazon file
        for p in OVER.rglob("*"):
            if p.is_file():
                self.assertNotRegex(p.name, r"\.(bin|ko|fw|hcd)$")


class KernelInRootfs(unittest.TestCase):
    """The rootfs carries the release boot image its modules belong to (an update writes it with the slot)."""

    def test_deploy_carries_boot_cronos_img_for_this_board_only(self):
        dep = (LINUX / "deploy-rootfs.sh").read_text()
        self.assertIn("athena|skylight|thinksmart|cronos618|checkers618|crown618|rook618) ;;", dep)
        # the 6.18 boards (cronos618, and rook618 since S6) carry boot-<board>.img: cronos for cronos618
        self.assertIn('if [ "$kboard" = cronos618 ] || [ "$kboard" = checkers618 ] || [ "$kboard" = crown618 ] || [ "$kboard" = rook618 ]; then', dep)
        self.assertIn('kname=${kboard%618}', dep)
        self.assertIn('cronos618|checkers618|crown618) ktgz=$MODULES_TGZ kvar=MODULES_TGZ ;;', dep)
        # the 6.18 image is checked as a released image with the release init, and against a hardening baseline
        # (run on a synthetic image for both boards in test_rook618_rootfs.py)
        self.assertIn('--board "$kname" --system --baseline "$kdir/hardening-baseline-$kname-llvm.json"', dep)
        self.assertIn('boot-$kname.img.sha256', dep)
        # the other boards keep their own name and checker
        self.assertIn('check=$ROOT/tools/linux/$kboard/kernel/check-boot.py how=', dep)

    def test_kernel_build_id_travels_with_the_modules(self):
        b = (LINUX / "mt8163/kernel/build.sh").read_text()
        self.assertIn("RELEASE_KBUILD_ID=$(kernel_build_id", b)  # the id comes from the final .config, then is exported
        self.assertIn("export KBUILD_BUILD_VERSION=$RELEASE_KBUILD_ID", b)
        self.assertIn('"$RMOD/etc/techo5/kernel-build"', b)
        self.assertIn('echo "$RELEASE_KBUILD_ID" > "$RMOD/etc/techo5/kernel-build"', b)
        self.assertIn('-C "$RMOD" etc lib', b)
        self.assertIn("etc/techo5/kernel-build", (LINUX / "mkrootfs.sh").read_text())
        self.assertIn("kernel-build", (LINUX / "deploy-rootfs.sh").read_text())

    def test_build_id_hashes_the_final_config_and_is_deterministic(self):
        import re as _re
        b = (LINUX / "mt8163/kernel/build.sh").read_text()
        fn = _re.search(r"kernel_build_id\(\) \{.*?\n\}\n", b, _re.S).group(0)
        with tempfile.TemporaryDirectory() as td:
            td = Path(td)
            (td / "patches").mkdir(); (td / "dts").mkdir(); (td / "amz").mkdir()
            (td / "patches/0001.patch").write_text("p1")
            (td / "dts/a.dts").write_text("d1")
            (td / "dts/a.dtsi").write_text("d2")
            (td / "amz/f.c").write_text("src")
            cfg = td / "cfg"
            cfg.write_text("CONFIG_A=y\n")

            def ident(cfg_text=None, amz="amz", board="cronos"):
                if cfg_text is not None:
                    cfg.write_text(cfg_text)
                sh = (f'HERE={td} REPO={td} KSHA256=abc BOARD={board} USE_LLVM=1 AMZSRC={td / amz}\n'
                      f'PATCHES=({td}/patches/0001.patch)\n{fn}\nkernel_build_id {cfg}\n')  # the board\'s applied patches
                r = subprocess.run(["bash", "-c", sh], capture_output=True, text=True)
                self.assertEqual(r.returncode, 0, r.stderr)
                n = int(r.stdout)
                self.assertTrue(1000 <= n < 4000001000)
                return n
            a = ident()
            self.assertEqual(a, ident())                       # deterministic
            self.assertNotEqual(a, ident("CONFIG_A=n\n"))      # the final .config is in the hash
            (td / "amz/f.c").write_text("src2")
            self.assertNotEqual(a, ident("CONFIG_A=y\n"))      # so is the out-of-tree Wi-Fi source
            (td / "amz/f.c").write_text("src")
            self.assertEqual(a, ident("CONFIG_A=y\n"))
            (td / "dts/a.dts").write_text("d1-changed")       # a device tree changes only the DTBs:
            (td / "dts/b.dts").write_text("another board")    # neither it nor another board's is in the id
            self.assertEqual(a, ident())
            (td / "patches/0001.patch").write_text("p2")
            self.assertNotEqual(a, ident())
        # the source tarball carries the id and the rebuild uses it (old tarballs: 1)
        self.assertIn('techo5-kernel-build', b)
        rb = (LINUX / "mt8163/kernel/rebuild-from-source.sh").read_text()
        self.assertIn('KBID=1', rb)
        self.assertIn('KBUILD_BUILD_VERSION="$KBID"', rb)

    def test_kernel_build_id_is_read_from_a_boot_image(self):
        import gzip, struct, importlib.util
        spec = importlib.util.spec_from_file_location("kbi", LINUX / "mt8163/kernel/kernel-build-id.py")
        m = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(m)
        k = gzip.compress(b"\0" * 9 + b"Linux version 6.18.56-x (a@b) (clang) #4711 SMP PREEMPT 2026\n") + b"DTBDTB"
        hdr = bytearray(2048)
        hdr[0:8] = b"ANDROID!"
        struct.pack_into("<I", hdr, 8, len(k))
        struct.pack_into("<I", hdr, 36, 2048)
        self.assertEqual(m.build_id(bytes(hdr) + k), "4711")
        with self.assertRaises(ValueError):
            m.build_id(b"nope" * 1000)
        dep = (LINUX / "deploy-rootfs.sh").read_text()
        self.assertIn("kernel-build-id.py", dep)
        self.assertIn("are not from the same build", dep)

    def test_build_rootfs_needs_the_kernel_unless_told(self):
        env = {k: v for k, v in os.environ.items() if k not in ("KERNEL_IMAGE", "ALLOW_NO_KERNEL")}
        r = subprocess.run(["bash", str(LINUX / "cronos618" / "build-rootfs.sh"), "/nonexistent/out.tar.gz"],
                           env=env, capture_output=True, text=True)
        self.assertEqual(r.returncode, 2, r.stderr)
        self.assertIn("KERNEL_IMAGE", r.stderr)


class GpuAndVideoInRootfs(unittest.TestCase):
    """The 6.18 Show 5 2nd gen carries the GPU helper with the panfrost Mesa and the 64-bit ffmpeg: a merge
    once dropped cronos618 from both branches of deploy-rootfs.sh without any test noticing."""

    def test_deploy_rootfs_names_cronos618_for_gpu_and_ffmpeg64(self):
        src = (Path(__file__).resolve().parent / 'linux' / 'deploy-rootfs.sh').read_text()
        f64 = re.search(r'^([a-z0-9|]+)\)\n\tF64=', src, re.M)
        self.assertIsNotNone(f64, 'the ffmpeg64 case branch moved')
        self.assertIn('cronos618', f64.group(1).split('|'))
        # An ffmpeg that cannot unpack a stream for the decoder stops the build, before it is copied.
        m = re.search(r'if \[ "\$board" = cronos618 \] && ! \{ grep -aq h264_mp4toannexb "\$F64" && grep -aq hevc_mp4toannexb "\$F64"; \}; then\n'
                      r'\t\techo "[^"]*" >&2; exit 1\n\tfi\n\tcp "\$F64"', src)
        self.assertIsNotNone(m, 'an old ffmpeg no longer stops the build')
        gpu = re.search(r'^if (.*); then\n\tG=\$ROOT/bin/techo5-gpu-arm M=\$ROOT/bin/techo5-mesa-arm\.tar\.gz', src, re.M)
        self.assertIsNotNone(gpu, 'the panfrost Mesa branch moved')
        self.assertIn('"$board" = cronos618', gpu.group(1))


class HardwareVideoDecoder(unittest.TestCase):
    """Boot and image side of the hardware video decoder (tools/vdec): the store copy of the unit's own
    libraries, the module, the helper's user and where the binary goes."""

    def test_device_conf_and_boot_gate(self):
        self.assertRegex((OVER / "etc/techo5/device.conf").read_text(), r"(?m)^VENDOR_VDEC_STORE=1$")
        boot = (LINUX / "rootfs/etc/techo5/boot.sh").read_text()
        m = re.search(r'if \[ "\$\{VENDOR_VDEC_STORE:-0\}" = 1 \]; then\n(.*?)\nfi\n', boot, re.S)
        self.assertIsNotNone(m, "the VENDOR_VDEC_STORE block moved")
        self.assertIn("t5_adopt_vdec_libs || true", m.group(1))  # not fatal
        self.assertRegex(m.group(1), r"modprobe mtk-vcodec-legacy [^\n]*\|\| log")  # not fatal either
        # after the vendor tree is in the store, whose lib/ the adoption reads
        self.assertGreater(m.start(), boot.index("vendor tree: /vendor is the store's"))
        # only the Shows on 6.18 name it
        for p in LINUX.glob("*/overlay/etc/techo5/device.conf"):
            if p.parts[-5] not in ("cronos618", "checkers618", "crown618"):
                self.assertNotIn("VENDOR_VDEC_STORE", p.read_text(), p)

    def test_module_is_in_the_tree_modprobe_indexes(self):
        build = (LINUX / "mt8163/kernel/build.sh").read_text()
        self.assertIn('"$RMOD/lib/modules/$KREL/extra/mtk-vcodec-legacy.ko"', build)  # extra/, which mkrootfs.sh depmods

    def test_helper_user_and_shipping(self):
        mk = (LINUX / "mkrootfs.sh").read_text()
        self.assertIn("techo5-gpu techo5-vdec techo5-jpeg", mk)  # installed to /usr/local/bin/techo5-vdec
        m = re.search(r"'(techo5-vdec:x:(\d+):(\d+):[^']*)'", mk)
        self.assertIsNotNone(m)
        self.assertEqual(m.group(2), m.group(3))
        uids = re.findall(r"echo '[a-z0-9-]+:x:(\d+):\d+:", mk)
        self.assertEqual(uids.count(m.group(2)), 1, "the helper's uid is another user's too")
        self.assertIn("techo5-vdec:x:%s:'" % m.group(2), mk)
        self.assertNotIn("techo5-vdec", re.search(r"inet:.*", mk).group(0))  # no network group
        dep = (LINUX / "deploy-rootfs.sh").read_text()
        d = re.search(r'if \[ "\$board" = cronos618 \] \|\| \[ "\$board" = checkers618 \] \|\| \[ "\$board" = crown618 \]; then\n\tV=\$ROOT/bin/techo5-vdec-arm\n(.*?)\nfi\n', dep, re.S)
        self.assertIsNotNone(d, "the vdec branch of deploy-rootfs.sh moved")
        self.assertIn('cp "$V" "$STAGE/bin/techo5-vdec"', d.group(1))
        self.assertIn("-j18 -N2", d.group(1))  # checked to be an ELF32 for ARM, static
        # Missing stops the build: v1.6.85 and v1.6.86 went out without it, and only a line in the log said so.
        self.assertRegex(d.group(1), r'^\t\[ -e "\$V" \] \|\| \{ echo "[^"]*is missing[^"]*" >&2; exit 1; \}')
        self.assertRegex(dep, r'elif \[ "\$board" = cronos618 \]; then\n(?:\t\t#.*\n)*\t\techo "[^"]*are missing[^"]*" >&2\n\t\texit 1')
        self.assertNotIn("techo5-vdec", "".join(l for l in dep.splitlines() if "athena" in l and "board" in l))


class BootSplash(unittest.TestCase):
    """The boot mark's program is stopped before boot.sh ends, whatever it is doing: the daemon draws next."""

    def run_blocks(self, program, middle, fb=True):
        boot = (LINUX / "rootfs/etc/techo5/boot.sh").read_text()
        start = re.search(r"^SPLASH_PID=\n.*?^fi\n", boot, re.S | re.M).group(0)
        stop = re.search(r'^if \[ -n "\$SPLASH_PID" \]; then\n.*?^fi\n', boot, re.S | re.M).group(0)
        self.assertLess(boot.index(stop), boot.index('log "boot script done"'))
        with tempfile.TemporaryDirectory() as d:
            d = Path(d)
            tool = d / "techo5"
            tool.write_text("#!/bin/sh\necho $$ > %s/pid\ncat /proc/$$/comm > %s/comm\n%s\n" % (d, d, program))
            tool.chmod(0o755)
            if fb:
                (d / "fb0").touch()
            text = (start + middle + "\n" + stop).replace("/dev/fb0", str(d / "fb0"))
            text = text.replace("/usr/local/bin/techo5", str(tool)).replace("/run/boot-splash.out", str(d / "out"))
            text = text.replace("/run/techo5/boot-mark", str(d / "boot-mark"))
            script = 'log() { echo "$*" >> %s/log; }\nBOOT_SPLASH=1\n%s' % (d, text)
            began = time.monotonic()
            subprocess.run(["sh", "-c", script], check=True, timeout=30)
            took = time.monotonic() - began
            pid = (d / "pid").read_text().strip() if (d / "pid").exists() else ""
            alive = bool(pid) and Path("/proc/%s" % pid).exists()
            log = (d / "log").read_text() if (d / "log").exists() else ""
            if pid:  # the name t5_daemon_pid leaves out
                self.assertEqual((d / "comm").read_text().strip(), "boot-mark")
            return took, pid, alive, log

    def test_a_stuck_program_never_counts_as_the_daemon(self):
        boot = (LINUX / "rootfs/etc/techo5/boot.sh").read_text()
        self.assertEqual(boot.count("pid=$(t5_daemon_pid)"), 2)  # the slot's trial and the kernel's
        func = re.search(r"^t5_daemon_pid\(\) \{\n.*?^\}\n", boot, re.S | re.M).group(0)
        with tempfile.TemporaryDirectory() as d:
            procs = []
            try:
                for name in ("boot-mark", "techo5"):
                    p = Path(d) / name
                    p.write_text("#!/bin/sh\nsleep 20 & trap 'kill $!; exit' TERM; echo up; wait\n")
                    p.chmod(0o755)
                    procs.append(subprocess.Popen([str(p)], stdout=subprocess.PIPE))
                    procs[-1].stdout.readline()
                mark, daemon = (p.pid for p in procs)
                for pids, want in (("%d" % mark, ""), ("%d %d" % (mark, daemon), str(daemon)),
                                   ("%d %d" % (daemon, mark), str(daemon)), ("", "")):
                    r = subprocess.run(["sh", "-c", 'pidof() { echo "%s"; }\n%st5_daemon_pid' % (pids, func)],
                                       capture_output=True, text=True, timeout=10)
                    self.assertEqual(r.stdout.strip(), want, pids)
            finally:
                for p in procs:
                    p.terminate()
                    p.wait()
                    p.stdout.close()

    def test_a_running_program_is_killed_at_the_end(self):
        took, pid, alive, log = self.run_blocks("exec sleep 20", "sleep 1")
        self.assertTrue(pid)
        self.assertFalse(alive)
        self.assertNotIn("did not stop", log)
        self.assertLess(took, 6)

    def test_waiting_for_the_framebuffer_is_stopped_too(self):
        took, pid, _, log = self.run_blocks("exit 0", "sleep 1", fb=False)
        self.assertEqual(pid, "")
        self.assertNotIn("did not stop", log)
        self.assertLess(took, 5)

    def test_a_program_that_is_done_is_left_alone(self):
        _, pid, alive, log = self.run_blocks("exit 0", "sleep 3")
        self.assertTrue(pid)
        self.assertFalse(alive)
        self.assertIn("the boot mark is up", log)
        self.assertNotIn("did not stop", log)

    def test_a_program_that_hangs_is_stopped_and_logged(self):
        took, pid, alive, log = self.run_blocks("echo opening the screen; exec sleep 40", "sleep 13")
        self.assertTrue(pid)
        self.assertFalse(alive)
        self.assertIn("was stopped after 10 s: opening the screen", log)
        self.assertNotIn("did not stop", log)
        self.assertLess(took, 20)

    def test_a_failure_says_why(self):
        _, _, _, log = self.run_blocks("echo no screen >&2; exit 1", "sleep 3")
        self.assertIn("could not be shown: no screen", log)


if __name__ == "__main__":
    unittest.main(verbosity=1)
