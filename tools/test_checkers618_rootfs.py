#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Offline checks for the Echo Show 5 1st gen (checkers) 6.18 root filesystem (tools/linux/checkers618).

    python3 -B tools/test_checkers618_rootfs.py

Covers: device.conf and the mdev rules, build-rootfs.sh's refusals, and whole deploy-rootfs.sh runs on a copy of the
tree with made-up programs: a checkers618 build stops for every missing part and checks the finished tarball, while
the other boards' builds still go on without their optional parts.
Nothing here builds a daemon, touches the network or a device.
"""
import gzip
import hashlib
import io
import json
import os
import re
import shutil
import struct
import subprocess
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path

LINUX = Path(__file__).resolve().parent / "linux"
OVER = LINUX / "checkers618" / "overlay"


def sh(script, env=None):
    return subprocess.run(["sh", "-c", script], capture_output=True, text=True, env=env)


def write_tar(path, files):
    with tarfile.open(path, "w:gz") as t:
        for name, data in files.items():
            ti = tarfile.TarInfo(name)
            ti.size = len(data)
            t.addfile(ti, io.BytesIO(data))


def write_mesa(path, files):
    """As build-mesa.sh packs it: "./" itself and the directories are entries of their own."""
    with tarfile.open(path, "w:gz") as t:
        for d in ("./", "./usr/", "./usr/lib/"):
            ti = tarfile.TarInfo(d)
            ti.type = tarfile.DIRTYPE
            ti.mode = 0o755
            t.addfile(ti)
        for name, data in files.items():
            ti = tarfile.TarInfo("./" + name)
            ti.size = len(data)
            t.addfile(ti, io.BytesIO(data))


def names(path):
    with tarfile.open(path) as t:
        return sorted(m.name[2:] if m.name.startswith("./") else m.name for m in t if not m.isdir())


class Conf(unittest.TestCase):
    def test_device_conf(self):
        conf = OVER / "etc/techo5/device.conf"
        txt = conf.read_text()
        self.assertNotIn("\r", txt)
        for line in ("T5_BOARD=checkers618", "T5_ROOTFS_KEY=arm-checkers618", "KERNEL_UPDATE=1", "KERNEL_SLOT_PAIR=1",
                     "RTC_GUARD=1", "VENDOR_VDEC_STORE=1", "WATCHDOG_HANDOVER=1"):
            self.assertIn("\n%s\n" % line, txt)
        self.assertFalse((OVER / "etc/techo5/rtc-proven").exists(), "no checkers has shown its clock yet")
        r = sh(f'uname() {{ echo 6.18.56-mt8163-show; }}\n. {conf}\n'
               'echo "$T5_BOARD|$T5_ROOTFS_KEY|$WIFI_MODULE|$BT_MODULE|$HW_WAIT"')
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(r.stdout.strip(),
                         "checkers618|arm-checkers618|/lib/modules/6.18.56-mt8163-show/extra/mt76x8_wlan.ko|modules|"
                         "/dev/snd/controlC0 /sys/class/backlight/display-backlight/brightness")
        # the key the 6.18 init of this board checks, and the node the backlight really has
        self.assertIn("SL_ROOTFS_KEY=arm-checkers618", (LINUX / "mt8163/kernel/sysinit/sysinit-lib.sh").read_text())
        self.assertIn("display-backlight {", (LINUX / "mt8163/kernel/dts/mt8163-amazon-checkers.dtsi").read_text())

    def test_mdev(self):
        base = (LINUX / "rootfs/etc/mdev.conf").read_text()
        mine = (OVER / "etc/mdev.conf").read_text()
        self.assertTrue(mine.startswith(base), "the checkers618 mdev.conf must start with the shared one")
        for rule in ("dri/.*", "video[0-9]*", "media[0-9]*", "snd/.*", "Vcodec"):
            self.assertRegex(mine, r"(?m)^" + re.escape(rule) + r"\s+0:0 \d+$")

    def test_overlay_has_no_blobs(self):
        files = sorted(str(p.relative_to(OVER)) for p in OVER.rglob("*") if p.is_file())
        self.assertEqual(files, ["etc/mdev.conf", "etc/techo5/device.conf"])

    def test_build_rootfs_refusals(self):
        drop = ("KERNEL_IMAGE", "MODULES_TGZ", "ALLOW_NO_KERNEL", "HOST")
        env = {k: v for k, v in os.environ.items() if k not in drop}
        script = str(LINUX / "checkers618" / "build-rootfs.sh")
        self.assertTrue(os.access(script, os.X_OK))
        r = subprocess.run(["bash", script, "/nonexistent/out.tar.gz"], env=env, capture_output=True, text=True)
        self.assertEqual(r.returncode, 2, r.stderr)
        self.assertIn("rootfs-modules-checkers.tar.gz", r.stderr)
        r = subprocess.run(["bash", script, "/nonexistent/out.tar.gz"], env=dict(env, MODULES_TGZ="/x/m.tgz"),
                           capture_output=True, text=True)
        self.assertEqual(r.returncode, 2, r.stderr)
        self.assertIn("boot-checkers.img", r.stderr)


def elf(bits, machine):
    b = bytearray(64)
    b[:4] = b"\x7fELF"
    b[4] = 1 if bits == 32 else 2
    struct.pack_into("<H", b, 18, machine)
    return bytes(b)


ELF32, ELF64 = elf(32, 40), elf(64, 183)
FFMPEG64 = ELF64 + b"h264_mp4toannexb\0hevc_mp4toannexb\0"
MODELS = ("okay_nabu", "hey_jarvis", "hey_mycroft", "alexa", "computer", "jarvis", "hey_friday", "glados", "hal",
          "marvin", "home_assistant")
# bin/ of a tree with everything built.
BINS = {
    "techo5-aec-arm": ELF32, "techo5-librespot-arm": ELF32, "techo5-shairport-sync-arm": ELF32,
    "techo5-nqptp-arm": ELF32, "techo5-ffmpeg-arm": ELF32, "techo5-ffmpeg-arm64": FFMPEG64,
    "tailscaled-arm64": ELF64, "tailscaled-arm64.LICENSE": b"BSD\n", "pryon_stream-arm": ELF32,
    "techo5-gpu-arm": ELF32, "techo5-vdec-arm": ELF32, "techo5-mesa-arm.tar.gz": None,
}
MODS = ("mt76x8_wlan.ko", "btmtk.ko", "btmtksdio.ko", "mtk-vcodec-legacy.ko")
# The JPEG encoder and what it depends on: of the checkers kernel alone.
JPEG = ("mtk_jpeg.ko", "mtk-jpeg-enc-hw.ko", "mtk-jpeg-dec-hw.ko", "v4l2-mem2mem.ko")
KREL = "6.18.56-mt8163-show"

# Stands for WSL: it lays out the staged files with mkrootfs.sh's own steps (binaries, wake helpers, overlay, Mesa,
# modules), without Alpine. T5_LOSE names a path that goes missing on the way.
FAKE_WSL = r'''#!/usr/bin/env python3
import os, re, shutil, subprocess, sys
args = sys.argv[1:]
if "-c" in args:
    sys.exit(0)
stage, version = args[-3], args[-2]
txt = open(os.path.join(stage, "tools/mkrootfs.sh")).read()
bins = txt[txt.index("# Our binaries and scripts."):txt.index("# The sign-in hotspot's DHCP and DNS")]
mods = re.search(r'\nif \[ -f "\$IN/inputs/modules.tar.gz" \]; then\n.*?\nfi\n', txt, re.S).group(0)
R = os.path.join(os.environ["T5_FAKE"], "root")
shutil.rmtree(R, ignore_errors=True)
for d in ("etc/techo5", "usr/share/licenses/wireless-regdb", "lib/firmware"):
    os.makedirs(os.path.join(R, d))
for f in ("lib/firmware/regulatory.db", "lib/firmware/regulatory.db.p7s", "usr/share/licenses/wireless-regdb/LICENSE",
          "etc/group", "etc/passwd"):
    open(os.path.join(R, f), "w").write("data" if f.endswith(".db") else "")
script = """set -e
say() { :; }
IN=%s
R=%s
%s
cp -r "$IN/overlay/." "$R/"
[ ! -f "$IN/inputs/techo5-mesa.tar.gz" ] || tar -xzf "$IN/inputs/techo5-mesa.tar.gz" -C "$R"
%s
""" % (stage, R, bins, mods)
r = subprocess.run(["sh", "-c", script], stdout=sys.stderr)
if r.returncode:
    sys.exit(r.returncode)
lose = os.environ.get("T5_LOSE")
if lose:
    os.remove(os.path.join(R, lose))
empty = os.environ.get("T5_EMPTY")
if empty:
    open(os.path.join(R, empty), "w").close()
old = os.environ.get("T5_OLD")
if old:
    open(os.path.join(R, old), "w").write("an old build")
out = os.path.join(os.environ["T5_FAKE"], "rootfs.tar.gz")
subprocess.run(["tar", "-czf", out, "-C", R, "."], check=True)
print(out)
'''

FAKE_GO = r'''#!/bin/sh
if [ "$1" = env ]; then echo "$T5_FAKE/goroot"; exit 0; fi
while [ $# -gt 0 ]; do
	[ "$1" = -o ] && { echo "go $GOARCH" > "$2"; exit 0; }
	shift
done
exit 1
'''


class Tree:
    """A copy of the parts of the repository deploy-rootfs.sh reads, with made-up programs in bin/."""

    def __init__(self, td, deploy=None):
        self.td = Path(td)
        self.root = self.td / "repo"
        L = self.root / "tools/linux"
        L.mkdir(parents=True)
        for d in ("checkers618", "crown618", "cronos618", "rook618", "athena", "rootfs", "licenses"):
            shutil.copytree(LINUX / d, L / d, symlinks=True)
        for f in ("deploy-rootfs.sh", "slotctl", "bootctl", "techo5-lib.sh", "mkrootfs.sh", "packages-rootfs.txt",
                  "wsl-build.sh"):
            shutil.copy(LINUX / f, L / f)
        if deploy is not None:
            (L / "deploy-rootfs.sh").write_text(deploy)
        (self.root / "tools/vendorwake").mkdir()
        for f in ("build-exec.sh", "exec-flags.txt"):
            shutil.copy(LINUX.parent / "vendorwake" / f, self.root / "tools/vendorwake" / f)
        k = L / "mt8163/kernel"
        k.mkdir(parents=True)
        shutil.copy(LINUX / "mt8163/kernel/kernel-build-id.py", k / "kernel-build-id.py")
        (k / "check-boot.py").write_text("import json, os, sys\n"
                                         "open(os.environ['T5_FAKE'] + '/checks', 'a').write(json.dumps(sys.argv[1:]) + '\\n')\n")
        (self.root / "NOTICE").write_text("notice\n")
        (self.root / "bin").mkdir()
        (self.root / "echod").mkdir()
        inputs = self.root / "inputs"
        (inputs / "models").mkdir(parents=True)
        for m in MODELS:
            (inputs / "models" / (m + ".tflite")).write_bytes(b"model " + m.encode())
            (inputs / "models" / (m + ".json")).write_bytes(b"{}")
        (inputs / "apks312").mkdir()
        for n in ("wpa_supplicant-2.9-r0.apk", "libssl1.1-1.apk", "libcrypto1.1-1.apk"):
            (inputs / "apks312" / n).write_bytes(b"apk")
        (inputs / "alpine-minirootfs-3-armv7.tar.gz").write_bytes(b"alpine")
        for n, data in BINS.items():
            if data is None:
                write_mesa(self.root / "bin" / n, {"usr/lib/libEGL.so.1": b"egl", "usr/lib/libgbm.so.1": b"gbm"})
            else:
                (self.root / "bin" / n).write_bytes(data)
        fake = self.td / "fakebin"
        fake.mkdir()
        for name, text in (("uname", "#!/bin/sh\necho MINGW64_NT-10.0\n"), ("cygpath", '#!/bin/sh\necho "$2"\n'),
                           ("wsl.exe", FAKE_WSL), ("go", FAKE_GO), ("git", "#!/bin/sh\necho abc1234\n"),
                           ("depmod", "#!/bin/sh\nexit 0\n")):
            (fake / name).write_text(text)
            (fake / name).chmod(0o755)
        (self.td / "goroot/lib/wasm").mkdir(parents=True)
        (self.td / "goroot/lib/wasm/wasm_exec.js").write_text("js")
        self.modules(MODS)
        self.img = self.td / "boot.img"
        self.boot_image(b"watchdog armed for the restart (%u s)\n")
        self.out = self.td / "out.tar.gz"
        kid = self.td / "kid.tgz"
        write_tar(kid, {"etc/techo5/kernel-release": (KREL + "\n").encode(), "etc/techo5/kernel-build": b"4242\n"})
        self.kid = kid

    def boot_image(self, more):
        k = gzip.compress(b"\0" * 9 + b"Linux version %s (a@b) (clang) #4242 SMP PREEMPT 2026\n" % KREL.encode() + more) + b"DTB"
        hdr = bytearray(2048)
        hdr[0:8] = b"ANDROID!"
        struct.pack_into("<I", hdr, 8, len(k))
        struct.pack_into("<I", hdr, 36, 2048)
        self.img.write_bytes(bytes(hdr) + k)

    def modules(self, mods, build=True):
        files = {"lib/modules/%s/extra/%s" % (KREL, m): b"ko" for m in mods}
        if build:
            files["etc/techo5/kernel-build"] = b"4242\n"
        self.mtgz = self.td / "modules.tgz"
        write_tar(self.mtgz, files)

    def run(self, board, args=None, **env_over):
        env = {k: v for k, v in os.environ.items()
               if k not in ("HOST", "KERNEL_IMAGE", "KERNEL_ID_TGZ", "MODULES_TGZ", "BUILD_TAGS", "PREBUILT_DAEMON",
                            "VENDOR_TGZ", "EXTRA_PACKAGES", "TECHO5_INPUTS", "T5_LOSE", "T5_EMPTY", "T5_OLD", "GO")}
        env.update(PATH="%s:%s" % (self.td / "fakebin", env["PATH"]), T5_FAKE=str(self.td), GO="go",
                   VERSION="v9.9.9", BUILD_DATE="2026-01-01T00:00:00Z")
        if board:
            env["DEVICE_OVERLAY"] = str(self.root / "tools/linux" / board / "overlay")
        if board in ("checkers618", "crown618", "cronos618"):
            env.update(MODULES_TGZ=str(self.mtgz), KERNEL_IMAGE=str(self.img))
        if board == "rook618":
            env.update(KERNEL_ID_TGZ=str(self.kid), KERNEL_IMAGE=str(self.img), BUILD_TAGS="spot")
        env.update(env_over)
        if self.out.exists():
            self.out.unlink()
        return subprocess.run(["bash", str(self.root / "tools/linux/deploy-rootfs.sh")] +
                              (args if args is not None else ["--out", str(self.out)]),
                              env=env, capture_output=True, text=True, timeout=120)


class CheckersBuild(unittest.TestCase):
    BOARD = "checkers618"
    KO = MODS + JPEG

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.t = Tree(self.tmp.name)
        self.t.modules(self.KO)

    def tearDown(self):
        self.tmp.cleanup()

    def stops(self, text, board=None, **env):
        r = self.t.run(board or self.BOARD, **env)
        self.assertNotEqual(r.returncode, 0, r.stdout)
        self.assertIn(text, r.stderr)
        self.assertFalse(self.t.out.exists(), "an image was left behind")
        return r

    def test_the_wifi_guard_needs_a_kernel_with_the_watchdog_patch(self):
        self.t.boot_image(b"")
        self.t.modules(MODS + JPEG)
        for board in ("checkers618", "crown618", "cronos618"):
            self.stops("KERNEL_IMAGE lacks patch 0080", board=board)
        self.assertEqual(self.t.run("rook618").returncode, 0)  # no guard there
        conf = self.t.root / "tools/linux/checkers618/overlay/etc/techo5/device.conf"
        conf.write_text(conf.read_text().replace("\nWIFI_GUARD=1\n", "\n"))
        r = self.t.run("checkers618")
        self.assertEqual(r.returncode, 0, r.stderr)

    def test_the_whole_image(self):
        r = self.t.run("checkers618")
        self.assertEqual(r.returncode, 0, r.stderr + r.stdout)
        have = names(self.t.out)
        for f in ("usr/local/bin/techo5-vdec", "usr/local/bin/techo5-gpu", "usr/lib/libEGL.so.1",
                  "usr/local/bin/techo5-ffmpeg64", "usr/local/bin/techo5-aec", "usr/local/bin/techo5-librespot",
                  "usr/local/lib/techo5/pryon_stream", "usr/share/techo5/kernel/boot-checkers.img",
                  "usr/share/techo5/kernel/boot-checkers.img.sha256", "lib/modules/%s/extra/mtk-vcodec-legacy.ko" % KREL,
                  "etc/techo5/kernel-release", "etc/techo5/kernel-build"):
            self.assertIn(f, have)
        self.assertTrue([n for n in have if n.startswith("usr/share/licenses/mesa/")], have)
        with tarfile.open(self.t.out) as tar:
            conf = tar.extractfile("./etc/techo5/device.conf").read().decode()
        self.assertIn("\nT5_BOARD=checkers618\n", conf)
        # checked as a released checkers image, with its own baseline
        first = json.loads((self.t.td / "checks").read_text().splitlines()[0])
        self.assertEqual(first[:3], ["--board", "checkers", "--system"])
        self.assertTrue(first[4].endswith("hardening-baseline-checkers-llvm.json"), first)

    def test_every_missing_program_stops_the_build(self):
        for n in BINS:
            with self.subTest(n):
                p = self.t.root / "bin" / n
                kept = p.read_bytes()
                p.unlink()
                r = self.stops("bin/%s (" % n)
                self.assertNotIn("== building", r.stdout, "found only after the build had started")
                p.write_bytes(kept)

    def test_several_missing_parts_are_all_named(self):
        for n in ("techo5-vdec-arm", "techo5-gpu-arm", "techo5-mesa-arm.tar.gz"):
            (self.t.root / "bin" / n).unlink()
        r = self.stops("no optional parts")
        for n in ("tools/vdec/build.sh", "tools/gpu/build.sh", "tools/linux/build-mesa.sh"):
            self.assertIn(n, r.stderr)

    def test_missing_models_and_modules_stop_the_build(self):
        for f in ("okay_nabu.tflite", "marvin.tflite", "alexa.json"):
            with self.subTest(f):
                p = self.t.root / "inputs/models" / f
                kept = p.read_bytes()
                p.unlink()
                self.stops("wake word model %s" % f)
                p.write_bytes(b"")
                self.stops("wake word model %s" % f)
                p.write_bytes(kept)
        for m in self.KO:
            with self.subTest(m):
                self.t.modules([x for x in self.KO if x != m])
                self.stops("extra/%s in MODULES_TGZ" % m)
        self.t.modules(self.KO, build=False)
        self.stops("kernel's id")
        self.stops("rootfs-modules-%s.tar.gz" % self.BOARD[:-3], MODULES_TGZ=str(self.t.td / "no-such.tgz"))
        self.t.modules(self.KO)
        self.stops("KERNEL_IMAGE=", KERNEL_IMAGE=str(self.t.td / "no-such.img"))

    def test_a_part_lost_while_the_image_is_made_stops_the_build(self):
        for f in ("usr/local/bin/techo5-vdec", "usr/local/bin/techo5-gpu", "usr/lib/libgbm.so.1",
                  "usr/local/lib/techo5/vendorwake-exec", "usr/share/techo5/kernel/boot-%s.img" % self.BOARD[:-3],
                  "lib/modules/%s/extra/btmtk.ko" % KREL):
            with self.subTest(f):
                r = self.stops("the built %s image lacks:" % self.BOARD, T5_LOSE=f)
                self.assertIn(f.split("/")[-1], r.stderr)

    def test_empty_parts_stop_the_build(self):
        for n in BINS:
            with self.subTest(n):
                p = self.t.root / "bin" / n
                kept = p.read_bytes()
                p.write_bytes(b"")
                self.stops("bin/%s (" % n)
                p.write_bytes(kept)
        files = {"lib/modules/%s/extra/%s" % (KREL, m): b"ko" for m in self.KO}
        files["etc/techo5/kernel-build"] = b"4242\n"
        files["lib/modules/%s/extra/btmtk.ko" % KREL] = b""
        write_tar(self.t.mtgz, files)
        self.stops("lacks")

    def test_a_part_left_empty_while_the_image_is_made_stops_the_build(self):
        for f in ("usr/local/bin/techo5-vdec", "usr/lib/libgbm.so.1", "usr/local/lib/techo5/pryon_stream",
                  "lib/firmware/regulatory.db", "usr/share/techo5/models/hal.tflite",
                  "lib/modules/%s/extra/mt76x8_wlan.ko" % KREL):
            with self.subTest(f):
                r = self.stops("the built %s image lacks:" % self.BOARD, T5_EMPTY=f)
                self.assertIn(f.split("/")[-1], r.stderr)

    def test_an_ffmpeg64_without_the_hardware_video_filter_stops_the_build(self):
        r = self.stops("h264_mp4toannexb", T5_OLD="usr/local/bin/techo5-ffmpeg64")
        self.assertIn("tools/linux/build-ffmpeg-arm64.sh", r.stderr)
        (self.t.root / "bin/techo5-ffmpeg-arm64").write_bytes(ELF64)
        r = self.stops("h264_mp4toannexb")
        self.assertIn("tools/linux/build-ffmpeg-arm64.sh", r.stderr)
        self.assertNotIn("== building", r.stdout)
        # one of the two is not enough
        (self.t.root / "bin/techo5-ffmpeg-arm64").write_bytes(ELF64 + b"h264_mp4toannexb\0")
        r = self.stops("hevc_mp4toannexb")
        self.assertNotIn("== building", r.stdout)
        (self.t.root / "bin/techo5-ffmpeg-arm64").write_bytes(ELF64)
        # nor does the 2nd gen's go on
        r = self.t.run("cronos618")
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("h264_mp4toannexb", r.stderr)

    def test_without_a_kernel_image_when_told(self):
        r = self.t.run(self.BOARD, KERNEL_IMAGE="")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertFalse([n for n in names(self.t.out) if n.startswith("usr/share/techo5/kernel/boot-")])

    def test_only_a_tarball_kept_here(self):
        for args in (["--install"], ["--on-device"], ["--out", str(self.t.out), "--install"]):
            r = self.t.run(self.BOARD, args=args, HOST="nohost.invalid")
            self.assertEqual(r.returncode, 1, args)
            self.assertIn("--out only", r.stderr)

    def test_the_spot_daemon_is_refused(self):
        self.stops("BUILD_TAGS must be empty", BUILD_TAGS="spot")

    def test_another_boards_kernel_id_is_refused(self):
        k = self.t.td / "other.tgz"
        write_tar(k, dict({"lib/modules/%s/extra/%s" % (KREL, m): b"ko" for m in self.KO},
                          **{"etc/techo5/kernel-build": b"4243\n"}))
        self.stops("not from the same build", MODULES_TGZ=str(k))

    def test_an_unknown_618_board_is_refused(self):
        conf = self.t.root / "tools/linux" / self.BOARD / "overlay/etc/techo5/device.conf"
        conf.write_text(conf.read_text().replace("T5_BOARD=" + self.BOARD, "T5_BOARD=rookie618"))
        self.stops("unknown 6.18 board 'rookie618'")


class TrialSlot(unittest.TestCase):
    """The one-shot full-system run: build.sh makes a module archive for the trial kernel, the rootfs takes it
    without a boot image, and the slot is taken by that kernel's build alone."""

    def make_archive(self, t, trial_id="7777", release_id="4242"):
        bsh = (LINUX / "mt8163/kernel/build.sh").read_text()
        fn = re.search(r"\ntrial_rootfs_modules\(\) \{.*?\n\}\n", bsh, re.S)
        self.assertTrue(fn, "build.sh has no trial_rootfs_modules")
        work = t.td / "kwork"
        shutil.rmtree(work, ignore_errors=True)
        extra = work / "out/modules-trial/lib/modules" / KREL / "extra"
        (extra / "checkers").mkdir(parents=True)
        (extra / "checkers/mt76x8_wlan.ko").write_bytes(b"trial wifi")
        for n in ("btmtk.ko", "btmtksdio.ko"):
            (extra / n).write_bytes(b"trial " + n.encode())
        vdir = work / "ktree/drivers/media/platform/mediatek/vcodec-legacy"
        vdir.mkdir(parents=True)
        (vdir / "mtk-vcodec-legacy.ko").write_bytes(b"trial vcodec")
        for n in JPEG:
            d = work / "ktree/drivers/media" / ("v4l2-core" if n.startswith("v4l2") else "platform/mediatek/jpeg")
            d.mkdir(parents=True, exist_ok=True)
            (d / n).write_bytes(b"trial " + n.encode())
        kern = gzip.compress(b"Linux version %s (a@b) (clang) #%s SMP PREEMPT\n" % (KREL.encode(), trial_id.encode()))
        hdr = bytearray(2048)
        hdr[0:8] = b"ANDROID!"
        struct.pack_into("<I", hdr, 8, len(kern))
        struct.pack_into("<I", hdr, 36, 2048)
        (work / "system.img").write_bytes(bytes(hdr) + kern)
        out = work / "rootfs-modules-checkers-trial.tar.gz"
        r = subprocess.run(["bash", "-c", "set -euo pipefail\nfstrip() { cp \"$3\" \"$2\"; }\nSTRIP_KO=(fstrip)\n"
                            "HERE=%s\nBOARD=checkers\nWORK=%s\nOUT=%s/out\nKREL=%s\nRELEASE_KBUILD_ID=%s\n"
                            "KBUILD_BUILD_TIMESTAMP='2026-12-12 10:00:00 UTC'\ncd %s/ktree\n%s\ntrial_rootfs_modules %s %s\n"
                            % (LINUX / "mt8163/kernel", work, work, KREL, release_id, work, fn.group(0),
                               work / "system.img", out)], capture_output=True, text=True)
        return r, out

    def test_the_slot_fits_the_trial_kernel_only(self):
        with tempfile.TemporaryDirectory() as td:
            t = Tree(td)
            r, out = self.make_archive(t)
            self.assertEqual(r.returncode, 0, r.stderr)
            x = "lib/modules/%s/extra/" % KREL
            self.assertEqual(names(out), sorted(["etc/techo5/kernel-build"] + [x + m for m in MODS + JPEG]))
            with tarfile.open(out) as tar:
                self.assertEqual(tar.extractfile("etc/techo5/kernel-build").read(), b"7777\n")
                self.assertEqual(tar.extractfile(x + "mt76x8_wlan.ko").read(), b"trial wifi")
            t.mtgz = out
            # with the release boot image the two are not one build
            res = t.run("checkers618", MODULES_TGZ=str(out))
            self.assertNotEqual(res.returncode, 0)
            self.assertIn("not from the same build", res.stderr)
            res = t.run("checkers618", MODULES_TGZ=str(out), KERNEL_IMAGE="", ALLOW_NO_KERNEL="1")
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertNotIn("usr/share/techo5/kernel/boot-checkers.img", names(t.out))
            # the 6.18 init's own slot check
            slot = Path(td) / "slot"
            with tarfile.open(t.out) as tar:
                tar.extractall(slot, filter="tar")
            (slot / "sbin").mkdir(exist_ok=True)
            (slot / "sbin/init").write_text("#!/bin/sh\n")
            (slot / "sbin/init").chmod(0o755)
            (slot / "lib/modules" / KREL / "modules.dep").write_text("")
            lib = LINUX / "mt8163/kernel/sysinit/sysinit-lib.sh"
            fn = re.search(r"\nsl_kernel_build_fits\(\) \{.*?\n\}\n.*?\nsl_slot_check\(\) \{.*?\n\}\n",
                           lib.read_text(), re.S).group(0)
            for build, ok in (("7777", True), ("4242", False)):
                got = sh('uname() { case "$1" in -r) echo %s ;; -v) echo "#%s SMP" ;; esac; }\nSL_BOARD=checkers\n'
                         'SL_ROOTFS_KEY=arm-checkers618\n%s\nsl_slot_check %s || { echo "$SL_WHY"; exit 1; }\n'
                         % (KREL, build, fn, slot))
                self.assertEqual(got.returncode == 0, ok, got.stdout + got.stderr)

    def test_a_trial_kernel_with_the_release_id_is_refused(self):
        with tempfile.TemporaryDirectory() as td:
            r, out = self.make_archive(Tree(td), trial_id="4242")
            self.assertNotEqual(r.returncode, 0)
            self.assertFalse(out.exists())

    def test_build_sh_makes_it_with_the_system_trial_image(self):
        bsh = (LINUX / "mt8163/kernel/build.sh").read_text()
        step9 = bsh[bsh.index("# 9. Show first-boot trial image"):bsh.index("# 10. Optional screen-diagnostic")]
        self.assertIn('trial_rootfs_modules "$OUT/$SYSTEM_IMG" "$OUT/rootfs-modules-$BOARD-trial.tar.gz"', step9)
        self.assertIn('EXTRA_SUM_FILES+=("rootfs-modules-$BOARD-trial.tar.gz")', step9)


class HeldStart(unittest.TestCase):
    """A marker on /data holds the daemon at every start of a 1st gen Show 5 on 6.18 until a person lifts the
    hold; boot.sh's own restarts and a power cut do not use it up, and a kernel on trial still runs out of tries."""

    MARK = "data/techo5-linux/hold-until-lifted"

    def parts(self):
        """boot.sh's hold, display restart, busy check, slot trial and kernel trial, in the order the file has them."""
        boot = (LINUX / "rootfs/etc/techo5/boot.sh").read_text()
        patterns = (r'\nif \{ \[ "\$\{T5_BOARD:-\}" = checkers618 \] \|\| \[ "\$\{T5_BOARD:-\}" = crown618 \]; \} && \[ -e "\$LOGDIR/hold-until-lifted" \]; then\n.*?\nfi\n',
                    r"\nif grep -qE 'amazon,\(cronos\|checkers\)' /proc/device-tree/compatible 2>/dev/null &&\n"
                    r"\t\[ -d /sys/bus/platform/drivers/mediatek-drm \]; then\n.*?\nfi\n",
                    r"\nBUSY_LIMIT=[^\n]*\n.*?\nt5_busy\(\) \{\n.*?\n\}\n",
                    r"\nTRIAL_SETTLE=\$\{TRIAL_SETTLE:-300\}\n.*?\n\) &\n",
                    r'\nt5_hw_there\(\) \{\n.*?\nif \[ -n "\$\{KERNEL_UPDATE:-\}" \]; then\n.*?\nfi\n')
        found = [list(re.finditer(p, boot, re.S)) for p in patterns]
        self.assertEqual([len(f) for f in found], [1, 1, 1, 1, 1], "boot.sh: hold, display, busy, slot and kernel blocks")
        self.assertEqual(found, sorted(found, key=lambda f: f[0].start()))
        self.assertLess(boot.index("\nmkdir -p /run/lock /run/techo5 $LOGDIR"), found[0][0].start())
        self.assertLess(boot.index("\nt5_data_commit\n"), found[0][0].start())
        return "".join(f[0].group(0) for f in found)

    def unit(self, td, board="checkers618"):
        for d in ("data/techo5-linux/kernel", "proc/sys/kernel", "proc/device-tree", "sys/class/mmcblk0p9",
                  "sys/bus/platform/drivers/mediatek-drm", "store/slots", "dev", "etc/techo5", "bin"):
            (td / d).mkdir(parents=True)
        (td / "proc/uptime").write_text("1000.00 1.00\n")
        (td / "proc/device-tree/compatible").write_bytes(b"amazon,checkers\0mediatek,mt8163\0")
        (td / "proc/cmdline").write_text("console=tty0\n")
        (td / "etc/techo5/device.conf").write_text("T5_BOARD=%s\n" % board)
        (td / "sys/class/mmcblk0p9/uevent").write_text("PARTNAME=boot\n")
        (td / "sys/class/mmcblk0p9/size").write_text("2048\n")
        (td / "bin/techo5").write_text("#!/bin/sh\nexit 1\n")        # no `tools kernel` for this board
        (td / "bin/reboot").write_text('#!/bin/sh\necho kernel-fallback >> "%s/reboots"\n' % td)
        (td / "bin/slotctl").write_text("#!/bin/sh\n")
        for n in ("techo5", "reboot", "slotctl"):
            (td / "bin" / n).chmod(0o755)

    def start(self, td, board="checkers618"):
        """One start of the unit: /run is new, /data is what it was. Returns (held, reboots of this start)."""
        run = td / "run/techo5"
        shutil.rmtree(td / "run", ignore_errors=True)
        run.mkdir(parents=True)
        (run / "slot").write_text("618\n")
        (td / "reboots").write_text("")
        body = re.sub(r"(?<![\w}])/(proc|sys|data|run|store)/", lambda m: "%s/%s/" % (td, m.group(1)), self.parts())
        fakes = ('log() { echo "$*"; }\nsync() { :; }\nuname() { echo 6.18.56; }\npidof() { return 1; }\nip() { return 1; }\n'
                 't5_ab_slot() { return 1; }\nbootctl() { return 1; }\nrounds=0\n'
                 'sleep() { rounds=$((rounds+1)); [ $rounds -lt 4 ] || exit 0; }\n'
                 'reboot() { echo restart >> "%s/reboots"; exit 0; }\n' % td)
        env = ('LOGDIR=%(td)s/data/techo5-linux\nT5_BOARD=%(board)s\nKERNEL_UPDATE=1\nKERNEL_SLOT_PAIR=1\nT5_TEST=1\n'
               'T5_KERNEL_DIR=%(td)s/data/techo5-linux/kernel\nT5_DAEMON=%(td)s/bin/techo5\nT5_BOOT_LOG=%(td)s/boot.log\n'
               'T5_SYS_BLOCK=%(td)s/sys/class\nT5_DEV_DIR=%(td)s/dev\nT5_DROP_CACHES=%(td)s/drop\n'
               'T5_SLOT_FILE=%(td)s/run/techo5/slot\nT5_SLOTCTL=%(td)s/bin/slotctl\nT5_REBOOT=%(td)s/bin/reboot\n'
               'T5_REBOOT_FORCE=%(td)s/bin/reboot\nT5_KTMP=%(td)s/kread\n') % {"td": td, "board": board}
        r = sh(fakes + env + body + "\nwait\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        return (run / "hold").exists(), (td / "reboots").read_text().split()

    def run_daemon_script(self, td, lift):
        """techo5-run as it is, up to the daemon; with lift, a person removes the hold while it waits."""
        run = (LINUX / "rootfs/usr/local/sbin/techo5-run").read_text()
        last = "exec /usr/local/bin/techo5 run >> $LOG 2>&1\n"
        self.assertIn(last, run)
        run = run.replace(last, "echo DAEMON\n").replace("\nPATH=/usr/local/sbin", "\n: PATH=/usr/local/sbin")
        run = run.replace("/usr/local/bin/techo5", "%s/bin/techo5" % td)
        run = re.sub(r"(?<![\w}])/(data|run|etc)/", lambda m: "%s/%s/" % (td, m.group(1)), run)
        wait = "rm %s/run/techo5/hold" % td if lift else "exit 7"
        r = sh("sleep() { [ ! -e %s/run/techo5/hold ] || { %s; }; }\nip() { echo inet; }\nsync() { :; }\n%s" % (td, wait, run))
        return r.returncode, "DAEMON" in r.stdout

    def test_every_start_is_held_and_the_tries_still_run_out(self):
        old, new = b"ANDROID!" + b"4.9 kernel " * 100, b"6.18 kernel " * 100
        sha = lambda b: hashlib.sha256(b).hexdigest()
        with tempfile.TemporaryDirectory() as td:
            td = Path(td)
            self.unit(td)
            kd = td / "data/techo5-linux/kernel"
            (td / "dev/mmcblk0p9").write_bytes(new.ljust(1 << 20, b"\0"))
            (kd / "prev.img").write_bytes(old)
            (kd / "prev.sha256").write_text(sha(old) + "\n")
            (kd / "state").write_text("trial 3 %s %d %s\n" % (sha(new), len(new), sha(new)))
            (td / "store/slots/618.state").write_text("good\n")
            (td / self.MARK).write_text("")
            # the display restart boot.sh makes itself, before anything else
            (td / "proc/cmdline").write_text("console=tty0 fps=6000\n")
            for n in (1, 2):
                self.assertEqual(self.start(td), (True, ["restart"]), "display restart %d" % n)
                self.assertTrue((td / self.MARK).exists())
            (td / "proc/cmdline").write_text("console=tty0\n")
            # those two starts ended before the kernel's count; then 900 s restarts take the three tries
            for left in (2, 1, 0):
                self.assertEqual(self.start(td), (True, ["restart"]), "%d tries left" % left)
                self.assertTrue((kd / "state").read_text().startswith("trial %d " % left), (kd / "state").read_text())
                self.assertTrue((td / self.MARK).exists())
            held, reboots = self.start(td)
            self.assertTrue(held)
            self.assertIn("kernel-fallback", reboots)
            self.assertEqual((td / "dev/mmcblk0p9").read_bytes()[:len(old)], old, "4.9 is not back")
            self.assertTrue((td / self.MARK).exists())
            # a slot on trial restarts at 900 s held too
            (td / "store/slots/618.state").write_text("trial 2\n")
            self.assertEqual(self.start(td), (True, ["restart"]))
            self.assertTrue((td / self.MARK).exists())

    def test_only_a_person_lifting_the_hold_removes_the_marker(self):
        with tempfile.TemporaryDirectory() as td:
            td = Path(td)
            self.unit(td)
            (td / self.MARK).write_text("")
            self.assertEqual(self.start(td), (True, []))
            self.assertEqual(self.run_daemon_script(td, lift=False), (7, False))
            self.assertTrue((td / self.MARK).exists(), "used up while still held")
            self.assertEqual(self.run_daemon_script(td, lift=True), (0, True))
            self.assertFalse((td / self.MARK).exists())
            self.assertEqual(self.start(td), (False, []))
            # made while the system runs: a restart of the daemon does not use it up
            (td / self.MARK).write_text("")
            self.assertEqual(self.run_daemon_script(td, lift=False), (0, True))
            self.assertTrue((td / self.MARK).exists())
            self.assertEqual(self.start(td), (True, []))

    def test_other_boards_and_4_9_are_as_before(self):
        for board in ("cronos618", "rook618", ""):
            with self.subTest(board or "no T5_BOARD"), tempfile.TemporaryDirectory() as td:
                td = Path(td)
                self.unit(td, board)
                (td / self.MARK).write_text("")
                self.assertEqual(self.start(td, board), (False, []))
                (td / "run/techo5/hold").write_text("")          # held by hand, then lifted
                self.assertEqual(self.run_daemon_script(td, lift=True), (0, True))
                self.assertTrue((td / self.MARK).exists())


class Crown(CheckersBuild):
    """The Echo Show 8 1st gen's image (crown618) is built and checked as checkers618's is."""

    BOARD = "crown618"
    KO = MODS

    def test_the_whole_image(self):
        r = self.t.run("crown618")
        self.assertEqual(r.returncode, 0, r.stderr + r.stdout)
        have = names(self.t.out)
        for f in ("usr/local/bin/techo5-vdec", "usr/local/bin/techo5-gpu", "usr/local/bin/techo5-ffmpeg64",
                  "usr/local/lib/techo5/pryon_stream", "usr/share/techo5/kernel/boot-crown.img",
                  "usr/share/techo5/kernel/boot-crown.img.sha256", "lib/modules/%s/extra/mtk-vcodec-legacy.ko" % KREL):
            self.assertIn(f, have)
        self.assertFalse([n for n in have if "checkers" in n])
        with tarfile.open(self.t.out) as tar:
            conf = tar.extractfile("./etc/techo5/device.conf").read().decode()
        self.assertIn("\nT5_BOARD=crown618\n", conf)
        first = json.loads((self.t.td / "checks").read_text().splitlines()[0])
        self.assertEqual(first[:3], ["--board", "crown", "--system"])
        self.assertTrue(first[4].endswith("hardening-baseline-crown-llvm.json"), first)

    def test_the_overlay_is_checkers_with_its_own_names(self):
        files = sorted(str(p.relative_to(LINUX / "crown618")) for p in (LINUX / "crown618").rglob("*") if p.is_file())
        self.assertEqual(files, ["build-rootfs.sh", "overlay/etc/mdev.conf", "overlay/etc/techo5/device.conf"])
        for f in files:
            mine, theirs = ((LINUX / b / f).read_text() for b in ("crown618", "checkers618"))
            self.assertNotIn("checkers", mine)
            code = lambda s: [ln for ln in s.splitlines() if ln and not ln.startswith("#")]
            # The JPEG encoder is the Show 5's alone: the Show 8's kernel does not have it on.
            self.assertEqual(code(mine), [ln.replace("checkers", "crown").replace("Show 5 1st gen", "Show 8 1st gen")
                                          for ln in code(theirs) if ln != "JPEG_ENC_MODULE=mtk_jpeg"])
        self.assertTrue(os.access(LINUX / "crown618/build-rootfs.sh", os.X_OK))
        self.assertIn("SL_ROOTFS_KEY=arm-crown618", (LINUX / "mt8163/kernel/sysinit/sysinit-lib.sh").read_text())
        self.assertIn("display-backlight {", (LINUX / "mt8163/kernel/dts/mt8163-amazon-crown.dtsi").read_text())


class CrownHold(HeldStart):
    """The first start of a system is held on crown618 as on checkers618."""

    def unit(self, td, board="crown618"):
        super().unit(td, board)

    def start(self, td, board="crown618"):
        return super().start(td, board)


class SharedBootScript(unittest.TestCase):
    """boot.sh's three settings for a Show 5 on a mainline kernel run on both; the 1st gen Show 8 has the cpufreq
    one alone (its RCU stall panic is on the command line, pack.py), and no other board has any."""

    ALL, NONE = (True, "10000", True, "1"), (False, "1000", False, "")
    BOARDS = {"cronos": ALL, "checkers": ALL, "crown": (False, "10000", False, ""),
              "rook": NONE, "athena": NONE, "biscuit": NONE}

    def run_blocks(self, board, cmdline="console=tty0 fps=6000", stalls=0):
        boot = (LINUX / "rootfs/etc/techo5/boot.sh").read_text()
        blocks = re.findall(r"\nif grep -qE? 'amazon,[^\n]*/proc/device-tree/compatible[^\n]*&&\n.*?\nfi\n", boot, re.S)
        show5 = [b for b in blocks if "athena" not in b]
        self.assertEqual(len(show5), 3)
        with tempfile.TemporaryDirectory() as td:
            td = Path(td)
            (td / "proc/sys/kernel").mkdir(parents=True)
            (td / "proc/device-tree").mkdir()
            (td / "proc/device-tree/compatible").write_bytes(b"amazon,%s\0mediatek,mt8163\0" % board.encode())
            (td / "proc/cmdline").write_text(cmdline + "\n")
            policy = td / "sys/devices/system/cpu/cpufreq/policy0"
            (policy / "schedutil").mkdir(parents=True)
            (policy / "scaling_driver").write_text("mtk-cpufreq\n")
            (policy / "schedutil/rate_limit_us").write_text("1000\n")
            (td / "sys/bus/platform/drivers/mediatek-drm").mkdir(parents=True)
            (td / "data/techo5-linux").mkdir(parents=True)
            count = td / "data/techo5-linux/display-stall-reboots"
            if stalls:
                count.write_text("%d\n" % stalls)
            body = "".join(show5)
            body = re.sub(r"(?<![\w}])/(proc|sys|data)/", lambda m: "%s/%s/" % (td, m.group(1)), body)
            r = sh("LOGDIR=%s\nlog() { echo \"$*\"; }\nuname() { echo 6.18.56; }\nsync() { :; }\nsleep() { :; }\n"
                   "reboot() { echo REBOOT; }\n%s" % (td, body))
            self.assertEqual(r.returncode, 0, r.stderr)
            stall = td / "proc/sys/kernel/panic_on_rcu_stall"
            return (stall.exists(), (policy / "schedutil/rate_limit_us").read_text().strip(), "REBOOT" in r.stdout,
                    count.read_text().strip() if count.exists() else "")

    def test_each_board(self):
        for board, want in self.BOARDS.items():
            with self.subTest(board):
                self.assertEqual(self.run_blocks(board), want)

    def test_the_stall_restart_stops_after_two_and_a_good_boot_clears_it(self):
        for board in ("cronos", "checkers"):
            self.assertEqual(self.run_blocks(board, stalls=2)[2:], (False, "2"))
            self.assertEqual(self.run_blocks(board, cmdline="fps=5893", stalls=1)[2:], (False, ""))


class OtherBoardsUnchanged(unittest.TestCase):
    """The boards that were here before treat their parts as they did."""

    def test_rook618_goes_on_without_optional_parts_and_cronos618_stops(self):
        optional = ("techo5-aec-arm", "techo5-librespot-arm", "techo5-gpu-arm", "techo5-mesa-arm.tar.gz",
                    "techo5-vdec-arm")
        with tempfile.TemporaryDirectory() as td:
            t = Tree(td)
            for n in optional:
                (t.root / "bin" / n).unlink()
            r = t.run("cronos618")
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("techo5-gpu-arm", r.stderr)
            r = t.run("rook618")
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertIn("== no GPU helper", r.stdout)
            self.assertIn("usr/share/techo5/kernel/boot-rook.img", names(t.out))

    def test_cronos618_stops_without_the_video_decoder_helper(self):
        with tempfile.TemporaryDirectory() as td:
            t = Tree(td)
            (t.root / "bin/techo5-vdec-arm").unlink()
            r = t.run("cronos618")
            self.assertNotEqual(r.returncode, 0)
            self.assertIn("techo5-vdec-arm is missing", r.stderr)

    def test_cronos618_still_takes_its_parts(self):
        with tempfile.TemporaryDirectory() as td:
            t = Tree(td)
            r = t.run("cronos618")
            self.assertEqual(r.returncode, 0, r.stderr)
            have = names(t.out)
            for f in ("usr/local/bin/techo5-vdec", "usr/local/bin/techo5-gpu", "usr/local/bin/techo5-ffmpeg64",
                      "usr/local/lib/techo5/pryon_stream"):
                self.assertIn(f, have)
            checks = json.loads((t.td / "checks").read_text().splitlines()[0])
            self.assertEqual(checks[:3], ["--board", "cronos", "--system"])


if __name__ == "__main__":
    unittest.main(verbosity=1)
