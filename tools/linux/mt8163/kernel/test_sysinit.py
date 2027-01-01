#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Tests for the cronos 6.18 release init (sysinit/), the trial's system mode and the FPGA program
extraction (extract_fpga.py, install-fpga-fw.sh). Imported by test_recipe.py; runs alone too:

    python3 tools/linux/mt8163/kernel/test_sysinit.py

Everything uses synthetic data: no Amazon file is in the repository or needed to run this.
"""
from __future__ import annotations

import hashlib
import importlib.util
import os
import re
import stat
import struct
import subprocess
import sys
import tempfile
import zlib
from pathlib import Path

sys.dont_write_bytecode = True
HERE = Path(__file__).resolve().parent
PIN_SHA = "0c07cb13b0656a326edc8023511903c7a7111ca013c94e9594057081afd6408b"
PIN_LEN = 30962
# The Echo Spot's (rook) program: i2s_to_spi_6ch_v183.bin, an iCE40UL1K bitstream.
ROOK_SHA = "58d6afad21d97e87f8d996aec9ea6293943ab9135d2f3dba719eebd047d854b8"
ROOK_LEN = 30964
CHK_SHA = "d0afcb0543f09040e75c4176b36adaf3367e060c71d21b3b9de792d5823ee145"
CHK_LEN = 30961


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, str(path))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def fake_bitstream(n=700, seed=b"x", part=b"iCE40UL640-SWG16"):
    """A made-up iCE40-looking file: the header an extractor looks for, then filler."""
    head = b"\xff\x00Lattice\x00iCEcube2 fake\x00Part: " + part + b"\x00Date: fake\x00"
    body = hashlib.sha256(seed).digest() * (n // 32 + 1)
    return (head + body)[:n]


def android_img(kernel_raw, gz=True, page=2048):
    kern = zlib.compress(kernel_raw, 9)
    if gz:
        c = zlib.compressobj(9, zlib.DEFLATED, 31)
        kern = c.compress(kernel_raw) + c.flush()
    else:
        kern = kernel_raw
    hdr = b"ANDROID!" + struct.pack("<10I", len(kern), 0x40080000, 0, 0x44000000, 0, 0, 0x48000000, page, 0, 0)
    hdr = hdr.ljust(page, b"\0")
    return hdr + kern + b"\0" * (-len(kern) % page)


def test_extract_and_install() -> None:
    ef = load("extract_fpga", HERE / "extract_fpga.py")
    # The pinned program is the same everywhere it is named.
    assert ef.KNOWN["i2s_to_spi_4ch_v208.bin"] == (PIN_LEN, PIN_SHA)
    lib = (HERE / "sysinit" / "sysinit-lib.sh").read_text()
    inst = (HERE / "install-fpga-fw.sh").read_text()
    bench = (HERE / "bench" / "init").read_text()
    for name, txt in (("sysinit-lib.sh", lib), ("install-fpga-fw.sh", inst), ("bench/init", bench)):
        assert PIN_SHA in txt, f"{name} lost the pinned FPGA hash"
    assert f"SL_FPGA_LEN={PIN_LEN}" in lib and f"LEN={PIN_LEN}" in inst
    # No firmware blob in the kernel recipe directory.
    assert not [p for p in HERE.rglob("*.bin")], "a .bin file is in the kernel recipe directory"

    bits = fake_bitstream()
    sha = hashlib.sha256(bits).hexdigest()
    ef.KNOWN = {"fake_v1.bin": (len(bits), sha)}
    pad = b"\x55" * 4001
    # found inside a gzip kernel, next to a decoy with the right header and different bytes
    decoy = fake_bitstream(seed=b"decoy")
    for kernel in (pad + decoy + pad + bits + pad, pad + bits + pad, bits):
        name, data = ef.extract(android_img(kernel))
        assert name == "fake_v1.bin" and data == bits
    # a kernel that is not gzip (raw Image) works too
    assert ef.extract(android_img(pad + bits, gz=False))[1] == bits

    def refused(img, why):
        try:
            ef.extract(img)
        except ef.Refused as e:
            assert why in str(e), (why, str(e))
            return
        raise AssertionError("extract_fpga accepted: " + why)

    refused(android_img(pad + decoy + pad), "none matches")
    refused(android_img(pad * 3), "no iCE40UL640")
    refused(android_img(pad + bits[:-1]), "none matches")  # cut short at the end of the kernel
    refused(android_img(pad + bits[:100] + b"Z" + bits[101:]), "none matches")  # one byte changed
    refused(b"not a boot image" * 200, "not an Android boot image")
    bad = bytearray(android_img(pad + bits))
    struct.pack_into("<I", bad, 8, 10 ** 8)
    refused(bytes(bad), "bad kernel size")
    refused(android_img(pad + bits)[:2048 + 20], "bad kernel size")
    # the header without the part name is not a candidate
    no_part = b"\xff\x00Lattice\x00" + b"\0" * 200
    refused(android_img(no_part), "no iCE40UL640")

    with tempfile.TemporaryDirectory(prefix="techo5-fpga-") as td:
        out = Path(td) / "fw"
        path, got = ef.write_out(str(out), "fake_v1.bin", bits)
        assert got == sha and Path(path).read_bytes() == bits
        assert stat.S_IMODE(Path(path).stat().st_mode) == 0o644
        assert (out / "fake_v1.bin.sha256").read_text() == f"{sha}  fake_v1.bin\n"
        assert not list(out.glob("*.part"))
        # the command line: nothing is written on a refusal, exit status says so
        img = Path(td) / "boot.img"
        img.write_bytes(android_img(pad * 2))
        out2 = Path(td) / "fw2"
        r = subprocess.run([sys.executable, "-I", str(HERE / "extract_fpga.py"), str(img), str(out2)], capture_output=True, text=True)
        assert r.returncode == 1 and "REFUSED" in r.stderr and not out2.exists(), r
        r = subprocess.run([sys.executable, "-I", str(HERE / "extract_fpga.py")], capture_output=True, text=True)
        assert r.returncode == 2

        # on-device installer, with the pin replaced for a synthetic file (T5_FPGA_TEST only)
        src = Path(td) / "src.bin"
        src.write_bytes(bits)
        env = dict(os.environ, T5_FPGA_TEST="1", T5_FPGA_NAME="fake_v1.bin", T5_FPGA_LEN=str(len(bits)),
                   T5_FPGA_SHA=sha, T5_FW_DIR=str(Path(td) / "data" / "fw"))
        r = subprocess.run(["sh", str(HERE / "install-fpga-fw.sh"), str(src)], capture_output=True, text=True, env=env)
        assert r.returncode == 0 and "OK" in r.stdout, r
        fw = Path(td) / "data" / "fw"
        assert (fw / "fake_v1.bin").read_bytes() == bits and not list(fw.glob("*.part"))
        assert (fw / "fake_v1.bin.sha256").read_text() == f"{sha}  fake_v1.bin\n"
        # a file that is not the pinned program: refused, the installed one stays
        other = Path(td) / "other.bin"
        other.write_bytes(fake_bitstream(seed=b"other"))
        r = subprocess.run(["sh", str(HERE / "install-fpga-fw.sh"), str(other)], capture_output=True, text=True, env=env)
        assert r.returncode == 1 and "REFUSED" in r.stderr and (fw / "fake_v1.bin").read_bytes() == bits, r
        short = Path(td) / "short.bin"
        short.write_bytes(bits[:-1])
        r = subprocess.run(["sh", str(HERE / "install-fpga-fw.sh"), str(short)], capture_output=True, text=True, env=env)
        assert r.returncode == 1 and "bytes" in r.stderr
        # without the test switch the real pin applies: a synthetic file is refused
        env2 = {k: v for k, v in env.items() if k != "T5_FPGA_TEST"}
        r = subprocess.run(["sh", str(HERE / "install-fpga-fw.sh"), str(src)], capture_output=True, text=True, env=env2)
        assert r.returncode == 1, r
        r = subprocess.run(["sh", str(HERE / "install-fpga-fw.sh")], capture_output=True, text=True, env=env2)
        assert r.returncode == 1
    print("PASS: FPGA program extraction (synthetic bitstream), pinned hash, device-side install")


def board_check(init: str) -> None:
    """The release init's board check, run: /board cronos, checkers, crown or rook, and the device tree's compatible agrees."""
    blk = init[init.index("# Board check:"):init.index("# Partitions by name")]
    with tempfile.TemporaryDirectory(prefix="techo5-board-") as td:
        bf, cf = Path(td) / "board", Path(td) / "compatible"
        blk_t = blk.replace("/board", str(bf)).replace("/proc/device-tree/compatible", str(cf))
        assert blk_t.count(td) == 3, blk_t

        def run(board, compat):
            bf.unlink(missing_ok=True)
            if board is not None:
                bf.write_bytes(board)
            cf.write_bytes(compat)
            sh = 'fail() { echo "FAIL: $*"; exit 1; }\n' + blk_t + 'echo "OK $BAKED_BOARD"\n'
            r = subprocess.run(["sh", "-c", sh], capture_output=True, text=True)
            return r.stdout.strip()

        assert run(b"cronos\n", b"amazon,cronos\0mediatek,mt8163\0") == "OK cronos"
        assert run(b"rook\n", b"amazon,rook\0mediatek,mt8163\0") == "OK rook"
        assert run(b"checkers\n", b"amazon,checkers\0mediatek,mt8163\0") == "OK checkers"
        assert "not a checkers" in run(b"checkers\n", b"amazon,cronos\0mediatek,mt8163\0")
        assert "not a cronos" in run(b"cronos\n", b"amazon,checkers\0mediatek,mt8163\0")
        assert run(b"rook\r\n", b"amazon,rook\0mediatek,mt8163\0") == "OK rook"
        assert "not a rook" in run(b"rook\n", b"amazon,cronos\0mediatek,mt8163\0")
        assert "not a cronos" in run(b"cronos\n", b"amazon,rook\0mediatek,mt8163\0")
        assert run(b"crown\n", b"amazon,crown\0mediatek,mt8163\0") == "OK crown"
        assert "not a crown" in run(b"crown\n", b"amazon,checkers\0mediatek,mt8163\0")
        assert "for cronos, checkers, crown or rook" in run(b"athena\n", b"amazon,athena\0")
        assert "image says: nothing" in run(None, b"amazon,cronos\0")
        assert "for cronos, checkers, crown or rook" in run(b"\n", b"amazon,cronos\0")


def test_init_static_and_lib() -> None:
    chk = load("mt8163_check_boot_s", HERE / "check-boot.py")
    init_p = HERE / "sysinit" / "init"
    lib_p = HERE / "sysinit" / "sysinit-lib.sh"
    for p in (init_p, lib_p, HERE / "install-fpga-fw.sh"):
        assert subprocess.run(["sh", "-n", str(p)], capture_output=True).returncode == 0, p
        assert b"\r" not in p.read_bytes(), f"{p} has CRLF"
    init = init_p.read_text()
    lib = lib_p.read_text()
    assert init.startswith("#!/bin/busybox sh\n")
    # no debug shell, no serial login, no listener, no key
    assert chk.system_code_errors("init", init) == [], chk.system_code_errors("init", init)
    assert chk.system_code_errors("lib", lib) == [], chk.system_code_errors("lib", lib)
    assert chk.system_code_errors("x", "setsid sh -c 'exec sh -i </dev/ttyGS0'") != []
    code = "\n".join(ln.split("#", 1)[0] for ln in init.splitlines())
    # the eMMC protections: store and userdata read-only without replay, noatime, RAM for run and tmp
    assert "-o ro,noatime,nosuid,nodev \"$STORE_DEV\" /store" in code
    # the store must stay remountable rw for slotctl and the kernel package: never noload, never setro
    for ln in code.splitlines():
        if "STORE_DEV" in ln:
            assert "noload" not in ln and "setro" not in ln and "norecovery" not in ln, ln
    assert 'blockdev --setrw "$STORE_DEV"' in code
    assert "-o ro,noload,noatime,nosuid,nodev \"$DATA_DEV\" /data" in code
    assert "mount -t tmpfs -o mode=0755 tmpfs /run" in code and "tmpfs -o mode=1777,size=32m tmpfs /tmp" in code
    assert "remount,ro,bind /newroot" in code
    assert "swap" not in code and "discard" not in code and "mkswap" not in code
    assert not re.search(r"\bdd\b|\bmkfs|\bmke2fs|of=/dev/", code), "release init writes to a block device"
    assert not re.search(r"(^|[;&|(]\s*|\bthen\s|\bdo\s)reboot\b", code, re.M)
    # hand-over order: slot check, firmware view, modules, then the kill, the watchdog and the move
    for a, b in (("sl_choose_slot", "sl_stage_fw"), ("sl_stage_fw", "sl_load_modules"),
                 ("sl_load_modules", "kill -9 -1"), ("kill -9 -1", "watchdog -T 31 -t 5"),
                 ("watchdog -T 31 -t 5", "mount --move"), ("mount --move", "exec $BB switch_root")):
        assert code.index(a) < code.index(b), f"{a} must come before {b}"
    assert "/run/wdt.hb" in code and "WDT_STALL_MAX" in code
    # the board: cronos or rook, from /board, and the device tree must say the same
    assert "cronos|checkers|crown|rook) ;;" in code and '"amazon,$BAKED_BOARD" /proc/device-tree/compatible' in code
    # the Spot's radios get their nudge after the firmware view and the userdata release, before the hand-over;
    # only on the Spot
    for a, b in (("sl_stage_fw", "sl_rook_radios"), ('blockdev --setrw "$DATA_DEV"', "sl_rook_radios"),
                 ("sl_rook_radios", "kill -9 -1")):
        assert code.index(a) < code.index(b), f"{a} must come before {b}"
    assert code.count("sl_rook_radios") == 1
    assert 'if [ "$BAKED_BOARD" = rook ]; then\n\tsl_rook_radios\nfi' in code
    board_check(init)
    # Wi-Fi and Bluetooth are not loaded here: boot.sh loads wlan first, Bluetooth after wlan0
    assert "insmod" not in code and "mt76x8_wlan" not in code and "btmtk" not in code
    assert "slotctl" not in code, "the init only reads the slot states; boot.sh takes the try (slotctl next)"
    assert "sl_choose_slot" in code and "/store/slots/618" not in code
    for ln in (init + lib).splitlines():
        if not ln.lstrip().startswith("#") and "mount " in ln and "ext4" in ln:
            assert "discard" not in ln and ",rw" not in ln

    # sl_slot_check: only a 6.18 slot for this kernel with its own key passes
    with tempfile.TemporaryDirectory(prefix="techo5-slot-") as td:
        root = Path(td) / "618"

        KBV = ["#1 SMP PREEMPT 2026-12-12 10:00:00 UTC"]   # the running kernel's `uname -v`

        def make(kb=None, krel="6.18.56-test", key="T5_ROOTFS_KEY=arm-cronos618", ko=True, dep=True, init_=True):
            import shutil
            shutil.rmtree(root, ignore_errors=True)
            (root / "etc/techo5").mkdir(parents=True)
            (root / "sbin").mkdir()
            if init_:
                (root / "sbin/init").write_text("x")
                (root / "sbin/init").chmod(0o755)
            (root / "etc/techo5/kernel-release").write_text(krel + "\n")
            (root / "etc/techo5/device.conf").write_text("T5_BOARD=cronos\n" + key + "\n")
            if kb is not None:
                (root / "etc/techo5/kernel-build").write_text(kb + "\n")
            m = root / "lib/modules/6.18.56-test"
            (m / "extra").mkdir(parents=True)
            if ko:
                (m / "extra/mt76x8_wlan.ko").write_text("ko")
            if dep:
                (m / "modules.dep").write_text("")

        board_f = Path(td) / "board"
        board_f.write_text("cronos\n")

        def lib_at(name, board, extra=()):
            """The library with /board pointed at a file in the temp tree."""
            txt = (HERE / "sysinit" / "sysinit-lib.sh").read_text()
            assert "head -n 1 /board " in txt
            txt = txt.replace("head -n 1 /board ", f"head -n 1 {board} ")
            for a, b in extra:
                txt = txt.replace(a, b)
            lp = Path(td) / name
            lp.write_text(txt)
            return lp

        lib_c = lib_at("lib-cronos.sh", board_f)

        def run(expect_ok):
            sh = (f'uname() {{ case "$1" in -v) echo "$KB";; *) echo 6.18.56-test;; esac; }}\nKB="{KBV[0]}"\nlog() {{ :; }}\n. {lib_c}\n'
                  f'if sl_slot_check "{root}"; then echo OK; else echo "NO: $SL_WHY"; fi\n')
            r = subprocess.run(["sh", "-c", sh], capture_output=True, text=True)
            ok = r.stdout.startswith("OK")
            assert ok == expect_ok, (expect_ok, r.stdout, r.stderr)
            return r.stdout

        make(); run(True)
        make(krel="4.9.337"); assert "not for kernel" in run(False)
        make(key="T5_ROOTFS_KEY=arm"); assert "arm-cronos618" in run(False)
        make(ko=False); assert "mt76x8_wlan" in run(False)
        make(dep=False); assert "modules.dep" in run(False)
        make(init_=False); assert "/sbin/init" in run(False)
        # the kernel build id: the "#N" of uname -v against etc/techo5/kernel-build
        make(); run(True)                                            # no file, old kernel (#1): fits
        KBV[0] = "#4242 SMP PREEMPT 2026-12-12 10:00:00 UTC"
        make(); assert "predates kernel build ids" in run(False)     # no file, a kernel with an id: no
        make(kb="4242"); run(True)
        make(kb="4243"); assert "#4243" in run(False) and "#4242" in run(False)
        KBV[0] = "#1 SMP PREEMPT 2026-12-12 10:00:00 UTC"
        make(kb="4242"); assert "this kernel is #1" in run(False)     # a new slot on the old kernel: no
        KBV[0] = "#1 SMP"
        # sl_choose_slot: the pair 618/618b, /store/active618, states good | trial n | bad (read only)
        chose = Path(td) / "choose"

        def pair(active, s618, s618b, ok618=True, ok618b=True, krel="6.18.56-test"):
            import shutil
            shutil.rmtree(chose, ignore_errors=True)
            (chose / "slots").mkdir(parents=True)
            for name, st, okk in (("618", s618, ok618), ("618b", s618b, ok618b)):
                if st:
                    (chose / "slots" / f"{name}.state").write_text(st + "\n")
                r = chose / "slots" / name
                (r / "etc/techo5").mkdir(parents=True)
                (r / "sbin").mkdir()
                (r / "sbin/init").write_text("x")
                (r / "sbin/init").chmod(0o755)
                (r / "etc/techo5/kernel-release").write_text((krel if okk else "4.9.1") + "\n")
                (r / "etc/techo5/device.conf").write_text("T5_ROOTFS_KEY=arm-cronos618\n")
                m = r / "lib/modules/6.18.56-test"
                (m / "extra").mkdir(parents=True)
                (m / "extra/mt76x8_wlan.ko").write_text("ko")
                (m / "modules.dep").write_text("")
            if active:
                (chose / "active618").write_text(active + "\n")

        def pick():
            lp = lib_at("lib2.sh", board_f, extra=(("/store/", f"{chose}/"),))
            sh = (f'uname() {{ case "$1" in -v) echo "#1 SMP PREEMPT x";; *) echo 6.18.56-test;; esac; }}\nlog() {{ :; }}\n. {lp}\n'
                  'if sl_choose_slot; then echo "$SL_SLOT_NAME"; else echo "NONE: $SL_WHY"; fi\n')
            return subprocess.run(["sh", "-c", sh], capture_output=True, text=True).stdout.strip()

        # the store paths in the library are rewritten to a temp tree
        pair(None, "good", None); assert pick() == "618"                       # no active file: 618, no pair slot
        pair("618b", "good", "good"); assert pick() == "618b"
        pair("618b", "good", "trial 2"); assert pick() == "618b"
        pair("618b", "good", "trial 0"); assert pick() == "618"                # tries used up: the other
        pair("618b", "good", "bad"); assert pick() == "618"
        pair("618b", "good", None); assert pick() == "618"                     # no state: not bootable
        pair("618b", "good", "good", ok618b=False); assert pick() == "618"     # not for this kernel: the other
        pair("618", "trial 0", "good", ok618b=False); assert pick() == "618"   # new kernel, old slot does not fit: last resort
        pair("618b", "trial 0", "good", ok618b=True, ok618=False); assert pick() == "618b"  # the fit one with trial 0
        pair("618b", "bad", "bad"); assert pick().startswith("NONE")
        pair("618b", "good", "good", ok618=False, ok618b=False); assert pick().startswith("NONE")
        pair("zzz", "good", "good"); assert pick() == "618"                    # garbage active: 618
        pair("618b", "good", "trial x"); assert pick() == "618"                # garbage state: not bootable
        # sl_fpga_ok: length and hash; the pin is a plain variable, set here for a synthetic file
        bits = fake_bitstream()
        f = Path(td) / "f.bin"
        f.write_bytes(bits)
        pin = f'SL_FPGA_LEN={len(bits)}\nSL_FPGA_SHA={hashlib.sha256(bits).hexdigest()}\n'
        r = subprocess.run(["sh", "-c", f'log() {{ :; }}\n. {lib_c}\n{pin}sl_fpga_ok {f} && echo OK || echo NO'], capture_output=True, text=True)
        assert r.stdout.strip() == "OK", r
        f.write_bytes(bits[:-1] + b"?")
        r = subprocess.run(["sh", "-c", f'log() {{ :; }}\n. {lib_c}\n{pin}sl_fpga_ok {f} && echo OK || echo NO'], capture_output=True, text=True)
        assert r.stdout.strip() == "NO", r
        r = subprocess.run(["sh", "-c", f'log() {{ :; }}\n. {lib_c}\nsl_fpga_ok {Path(td) / "missing"} && echo OK || echo NO'], capture_output=True, text=True)
        assert r.stdout.strip() == "NO"

    # system mode in the trial init: after restore-first, supervised, window kept, no reboot command
    b = (HERE / "bench" / "init").read_text()
    bcode = "\n".join(ln.split("#", 1)[0] for ln in b.splitlines())
    assert b.index("show_restore_first\n") < b.index("system_mode_main\nfi")
    assert bcode.index("\tshow_restore_first\n") < bcode.index("SYSTEM_MODE=0")
    m = re.search(r"\nsystem_mode_main\(\) \{.*?\n\}\n", b, re.S)
    assert m, "bench/init lost system_mode_main"
    sm = m.group(0)
    for needle in ("sl_slot_check", "sl_stage_fw", '[ "$SL_FPGA" = ok ] || cleanup_and_reboot', "RETURN:", "$RUN/trial-exit",
                   '"$sm_t" -ge "$LIMIT" ] && [ ! -e "$RUN/stay" ]', "chroot /rootfs /etc/techo5/boot.sh",
                   "mount -o remount,ro,bind /rootfs", "sl_load_modules - $SL_AUDIO_MODS"):
        assert needle in sm, f"system mode lost: {needle}"
    assert "slotctl" not in sm and "/store/slots/a" not in sm and "/store/slots/b" not in sm
    assert 'kill -9 "$SYS_PID"' in b, "cleanup_and_reboot must stop the system supervisor"
    with tempfile.TemporaryDirectory(prefix="techo5-boards-") as td:
        td = Path(td)
        board = td / "board"
        txt = lib.replace("head -n 1 /board ", f"head -n 1 {board} ")
        (td / "lib.sh").write_text(txt)

        def load_lib(board_text):
            if board_text is None:
                board.unlink(missing_ok=True)
            else:
                board.write_text(board_text)
            sh = (f'if . {td}/lib.sh; then echo "OK|$SL_FPGA_NAME|$SL_FPGA_LEN|$SL_FPGA_SHA|$SL_ROOTFS_KEY|$SL_FPGA_HOW";\n'
                  'else echo "NO|$SL_WHY"; type sl_stage_fw >/dev/null 2>&1 && echo defined; echo "${SL_FPGA_SHA}${SL_ROOTFS_KEY}"; fi')
            return subprocess.run(["sh", "-c", sh], capture_output=True, text=True).stdout.strip()

        # one case per board, each with its own values
        assert load_lib("cronos\n") == f"OK|i2s_to_spi_4ch_v208.bin|{PIN_LEN}|{PIN_SHA}|arm-cronos618|install-fpga-fw.sh"
        assert load_lib("checkers\n") == (f"OK|i2s_to_spi_4ch_v193.bin|{CHK_LEN}|{CHK_SHA}|arm-checkers618|"
                                          "install-fpga-fw.sh --board checkers")
        assert load_lib("rook\n") == (f"OK|i2s_to_spi_6ch_v183.bin|{ROOK_LEN}|{ROOK_SHA}|arm-rook618|"
                                      "install-fpga-fw.sh --board rook")
        assert load_lib("crown\n") == (f"OK|i2s_to_spi_6ch_v183.bin|{ROOK_LEN}|{ROOK_SHA}|arm-crown618|"
                                       "install-fpga-fw.sh --board crown")
        # an unknown or empty board: a status, a reason, no values, no functions, never cronos's
        for b in ("athena\n", "crownx\n", "", "\n", None, "rookx\n", "checkersx\n"):
            out = load_lib(b)
            assert out.startswith("NO|unknown board") and "defined" not in out and "618" not in out.split("(expected")[0], (b, out)
            assert len(out.splitlines()) == 1, (b, out)
    # every caller checks that status: the release init stops at fail(), the trial init goes back to 4.9
    assert '. /lib/sysinit-lib.sh || fail "' in init
    assert '. /lib/sysinit-lib.sh || cleanup_and_reboot "FALLBACK:' in sm
    assert init.index("\nfail() {") < init.index(". /lib/sysinit-lib.sh ||")
    print("PASS: release init static rules, slot check, trial system mode wiring")


def test_rook_fpga() -> None:
    """The Spot's FPGA program: the v183 pin with its own part (extract_fpga.py), install-fpga-fw.sh --board."""
    ef = load("extract_fpga_rook", HERE / "extract_fpga.py")
    assert ef.KNOWN["i2s_to_spi_6ch_v183.bin"] == (ROOK_LEN, ROOK_SHA)
    assert ef.part_of("i2s_to_spi_6ch_v183.bin") == b"Part: iCE40UL1K-SWG16"
    assert ef.part_of("i2s_to_spi_4ch_v208.bin") == b"Part: iCE40UL640-SWG16"
    inst = (HERE / "install-fpga-fw.sh").read_text()
    lib = (HERE / "sysinit" / "sysinit-lib.sh").read_text()
    build = (HERE / "build.sh").read_text()
    for name, txt in (("install-fpga-fw.sh", inst), ("sysinit-lib.sh", lib), ("build.sh", build)):
        assert ROOK_SHA in txt and str(ROOK_LEN) in txt or name == "build.sh" and ROOK_SHA in txt, name

    # synthetic programs: one per part; each is found only behind a header that names its own part
    ul640 = fake_bitstream(seed=b"a")
    ul1k = fake_bitstream(n=720, seed=b"b", part=b"iCE40UL1K-SWG16")
    ef.KNOWN = {"fake_640.bin": (len(ul640), hashlib.sha256(ul640).hexdigest()),
                "fake_1k.bin": (len(ul1k), hashlib.sha256(ul1k).hexdigest())}
    ef.PARTS = {"fake_1k.bin": b"Part: iCE40UL1K-SWG16"}
    pad = b"\x55" * 3001
    assert ef.extract(android_img(pad + ul1k + pad)) == ("fake_1k.bin", ul1k)
    assert ef.extract(android_img(pad + ul640 + pad)) == ("fake_640.bin", ul640)
    # the UL1K program's bytes behind a header that names the other part: not a match
    relabeled = ul1k.replace(b"iCE40UL1K-SWG16", b"iCE40UL640-SWG16")
    assert relabeled != ul1k
    for img, why in ((android_img(pad + relabeled + pad), "none matches"),
                     (android_img(pad + ul1k[:-1]), "none matches"),
                     (android_img(pad * 3), "no iCE40UL640 or iCE40UL1K")):
        try:
            ef.extract(img)
        except ef.Refused as e:
            assert why in str(e), (why, str(e))
        else:
            raise AssertionError("extract_fpga accepted: " + why)

    with tempfile.TemporaryDirectory(prefix="techo5-fpga-rook-") as td:
        src = Path(td) / "src.bin"
        src.write_bytes(ul1k)
        fw = Path(td) / "fw"
        base = dict(os.environ, T5_FW_DIR=str(fw))

        def inst_run(*args, env=base):
            return subprocess.run(["sh", str(HERE / "install-fpga-fw.sh"), *args], capture_output=True, text=True, env=env)

        # the real pins: a synthetic file is refused for either board, an unknown board and a bare --board too
        for args in (("--board", "rook", str(src)), ("--board", "cronos", str(src)), (str(src),)):
            r = inst_run(*args)
            assert r.returncode == 1 and "REFUSED" in r.stderr, (args, r)
        r = inst_run("--board", "rook", str(Path(td) / "missing.bin"))
        assert r.returncode == 1 and "usage" in r.stderr, r
        r = inst_run("--board", "spot", str(src))
        assert r.returncode == 1 and "unknown board" in r.stderr, r
        r = inst_run("--board")
        assert r.returncode == 1 and "usage" in r.stderr, r
        # the length a refusal names is the board's pin
        r = inst_run("--board", "rook", str(src))
        assert f"not {ROOK_LEN} bytes" in r.stderr, r
        r = inst_run(str(src))
        assert f"not {PIN_LEN} bytes" in r.stderr, r
        assert not fw.exists() or not list(fw.iterdir())
        # with the test switch, --board rook installs under the test name
        env = dict(base, T5_FPGA_TEST="1", T5_FPGA_NAME="fake_1k.bin", T5_FPGA_LEN=str(len(ul1k)),
                   T5_FPGA_SHA=hashlib.sha256(ul1k).hexdigest())
        r = inst_run("--board", "rook", str(src), env=env)
        assert r.returncode == 0 and "OK" in r.stdout, r
        assert (fw / "fake_1k.bin").read_bytes() == ul1k
    print("PASS: Spot FPGA program: v183 pin and part, extraction by part, install-fpga-fw.sh --board")


def test_two_programs_in_one_kernel() -> None:
    """A cronos 4.9 kernel carries v193 (UL1K) before v208 (UL640): the board's name picks its own."""
    ef = load("extract_fpga_two", HERE / "extract_fpga.py")
    ul640 = fake_bitstream(seed=b"6")
    ul1k = fake_bitstream(n=720, seed=b"1", part=b"iCE40UL1K-SWG16")
    ef.KNOWN = {"fake_640.bin": (len(ul640), hashlib.sha256(ul640).hexdigest()),
                "fake_1k.bin": (len(ul1k), hashlib.sha256(ul1k).hexdigest())}
    ef.PARTS = {"fake_1k.bin": b"Part: iCE40UL1K-SWG16"}
    pad = b"\x55" * 2001
    img = android_img(pad + ul1k + pad + ul640 + pad)
    assert ef.extract(img) == ("fake_1k.bin", ul1k)  # no name: the first, as before
    assert ef.extract(img, "fake_640.bin") == ("fake_640.bin", ul640)
    assert ef.extract(img, "fake_1k.bin") == ("fake_1k.bin", ul1k)
    for bad, want, why in ((android_img(pad + ul1k + pad), "fake_640.bin", "none is fake_640.bin"),
                           (img, "other.bin", "not a pinned program")):
        try:
            ef.extract(bad, want)
        except ef.Refused as e:
            assert why in str(e), (why, str(e))
        else:
            raise AssertionError("extract_fpga accepted: " + why)
    # the command line takes the name as a third argument and writes only that program
    with tempfile.TemporaryDirectory(prefix="techo5-fpga-two-") as td:
        boot = Path(td) / "boot.img"
        boot.write_bytes(img)
        out = Path(td) / "out"
        assert ef.main(["extract_fpga.py", str(boot), str(out), "fake_640.bin"]) == 0
        assert sorted(p.name for p in out.iterdir()) == ["fake_640.bin", "fake_640.bin.sha256"]
        assert (out / "fake_640.bin").read_bytes() == ul640
        assert ef.main(["extract_fpga.py", str(boot), str(out), "a", "b"]) == 2
    print("PASS: two FPGA programs in one kernel: the board's name picks its own")


def test_checkers_fpga() -> None:
    """checkers' FPGA program: the v193 pin and part (extract_fpga.py), install-fpga-fw.sh --board checkers."""
    ef = load("extract_fpga_checkers", HERE / "extract_fpga.py")
    assert ef.KNOWN["i2s_to_spi_4ch_v193.bin"] == (CHK_LEN, CHK_SHA)
    assert ef.part_of("i2s_to_spi_4ch_v193.bin") == b"Part: iCE40UL1K-SWG16"
    inst = (HERE / "install-fpga-fw.sh").read_text()
    assert CHK_SHA in inst and f"LEN={CHK_LEN}" in inst
    # a synthetic program behind the part checkers' header names, pinned in v193's place
    bits = fake_bitstream(n=CHK_LEN, seed=b"c", part=b"iCE40UL1K-SWG16")
    ef.KNOWN["i2s_to_spi_4ch_v193.bin"] = (len(bits), hashlib.sha256(bits).hexdigest())
    pad = b"\x55" * 3001
    assert ef.extract(android_img(pad + bits + pad)) == ("i2s_to_spi_4ch_v193.bin", bits)
    with tempfile.TemporaryDirectory(prefix="techo5-chkfpga-") as td:
        src = Path(td) / "src.bin"
        src.write_bytes(bits)
        sha = hashlib.sha256(bits).hexdigest()
        env = dict(os.environ, T5_FW_DIR=str(Path(td) / "fw"), T5_FPGA_TEST="1",
                   T5_FPGA_LEN=str(len(bits)), T5_FPGA_SHA=sha)
        run = ["sh", str(HERE / "install-fpga-fw.sh"), "--board", "checkers", str(src)]
        r = subprocess.run(run, capture_output=True, text=True, env=env)
        assert r.returncode == 0 and "OK " in r.stdout, r
        assert (Path(td) / "fw" / "i2s_to_spi_4ch_v193.bin").read_bytes() == bits
        assert (Path(td) / "fw" / "i2s_to_spi_4ch_v193.bin.sha256").read_text() == f"{sha}  i2s_to_spi_4ch_v193.bin\n"
        # without the test switch the real pin applies
        env2 = {k: v for k, v in env.items() if k != "T5_FPGA_TEST"}
        r = subprocess.run(run, capture_output=True, text=True, env=env2)
        assert r.returncode == 1, r
    print("PASS: checkers FPGA program: v193 pin and part, extraction, install-fpga-fw.sh --board checkers")


def test_bench_fpga() -> None:
    """bench/init stages each Show's own FPGA program: the tree's firmware-name, extract_fpga.py's pin."""
    ef = load("extract_fpga_bench", HERE / "extract_fpga.py")
    bench = (HERE / "bench" / "init").read_text()
    m = re.search(r"\nstage_fpga\(\) \{.*?\n\}\n", bench, re.S)
    assert m, "bench/init has no stage_fpga BOARD (it must choose the program by board)"
    assert 'stage_fpga "$SHOW_BOARD" /data/techo5-linux/fw /run/fw\n' in bench
    lib = (HERE / "sysinit" / "sysinit-lib.sh").read_text()
    for board in ("cronos", "checkers", "crown"):
        dts = (HERE / "dts" / f"mt8163-amazon-{board}.dtsi").read_text()
        (name,) = re.findall(r'\tfirmware-name = "(i2s_to_spi_[^"]+)";', dts)
        sha = ef.KNOWN[name][1]
        with tempfile.TemporaryDirectory(prefix="techo5-benchfpga-") as td:
            data, fw = Path(td) / "data", Path(td) / "fw"
            data.mkdir()
            fw.mkdir()
            for other in ef.KNOWN:
                (data / other).write_bytes(b"x")
            # a sha256sum that answers with this board's pin for its own file only
            fake = f'sha256sum() {{ case "$1" in */{name}) echo "{sha}  $1" ;; *) echo "0  $1" ;; esac; }}\n'
            sh = f'log() {{ echo "$*"; }}\n{fake}{m.group(0)}stage_fpga {board} {data} {fw}\n'
            r = subprocess.run(["sh", "-c", sh], capture_output=True, text=True)
            assert r.returncode == 0 and sorted(os.listdir(fw)) == [name], (board, r, os.listdir(fw))
            assert os.readlink(fw / name) == str(data / name)
            (fw / name).unlink()
            # the same file with other content is not used
            r = subprocess.run(["sh", "-c", sh.replace(fake, 'sha256sum() { echo "0  $1"; }\n')], capture_output=True, text=True)
            assert "does not match the pinned hash" in r.stdout and not os.listdir(fw), (board, r)
            # an unknown board is refused: nothing staged, and it says so
            for bad in ("rook", "biscuit", "''"):
                r = subprocess.run(["sh", "-c", sh.replace(f"stage_fpga {board} ", f"stage_fpga {bad} ")],
                                   capture_output=True, text=True)
                assert r.returncode != 0 and "no FPGA program pinned" in r.stdout and not os.listdir(fw), (bad, r)
        block = lib.split(f"\n{board})\n", 1)[1].split(";;", 1)[0]
        assert f"SL_FPGA_NAME={name}\n" in block and f"SL_FPGA_SHA={sha}\n" in block, board
        # install-fpga-fw.sh pins the same program for this board
        inst = (HERE / "install-fpga-fw.sh").read_text()
        (iblock,) = re.findall(r"\n(?:\w+\|)*%s(?:\|\w+)*\)\n(.*?);;" % board, inst, re.S)
        assert f"NAME={name}\n" in iblock and f"SHA={sha}\n" in iblock and f"LEN={ef.KNOWN[name][0]}\n" in iblock, board
    print("PASS: bench/init FPGA program by board: firmware-name, pinned hash, unknown board refused")


def test_bench_pin_report() -> None:
    """bench/init copies the trial kernel's pin report lines into the trial log and the trial report."""
    bench = (HERE / "bench" / "init").read_text()
    m = re.search(r"\npin_report\(\) \{.*?\n\}\n", bench, re.S)
    assert m, "bench/init has no pin_report"
    fake = ('dmesg() { echo "[    0.10] techo5-pins: early gpio34 mode=1"; echo "[   20.00] techo5-pins: late sym827 vsel0=0x2c";\n'
            'echo "[   21.00] mt8163-a1-trial: techo5-pins: early copied before"; echo "[1.0] other"; }\n')
    for when, want in (("early", "techo5-pins: early gpio34 mode=1\n"), ("late", "techo5-pins: late sym827 vsel0=0x2c\n")):
        r = subprocess.run(["sh", "-c", 'log() { echo "$*"; }\n%s%spin_report %s\n' % (fake, m.group(0), when)],
                           capture_output=True, text=True)
        assert r.returncode == 0 and r.stdout == want, (when, r.stdout, r.stderr)
    assert "\nstage init\n" in bench and bench.index("\npin_report early\n") > bench.index("\nstage init\n")
    report = bench.split("\nwrite_trial_report() {\n", 1)[1].split("\n}\n", 1)[0]
    assert "grep -a 'techo5-pins: '" in report
    idle = [ln for ln in bench.splitlines() if ln.startswith('\t[ "$elapsed" = 30 ] && ( pin_report late;')]
    assert idle, "the bench loop does not copy the late lines"
    system = bench.split("\nsystem_mode_main() {\n", 1)[1].split("\n}\n", 1)[0]
    assert "pin_report late" in system
    print("PASS: bench/init copies the pin report into the trial result")


def test_missing_sourced_file() -> None:
    """A shell ends on "." of a missing file before "|| fail" runs, so every init tests for the file first
    and takes its own failure path."""
    sites = 0
    for p in sorted([*(HERE / "sysinit").iterdir(), *(p for p in (HERE / "bench").rglob("*") if p.is_file())]):
        lines = p.read_text().splitlines()
        for no, ln in enumerate(lines):
            m = re.match(r"\s*\.\s+(\S+)", ln)
            if not m:
                continue
            sites += 1
            path = m.group(1)
            # the statement in front of the "." and the "." itself, with the file gone and the failure paths named
            stub = 'fail() { echo "PLANNED $*"; exit 9; }\ncleanup_and_reboot() { fail "$@"; }\n'
            test = lines[no - 1] if lines[no - 1].lstrip().startswith("[ ") else ""
            code = (test + "\n" + ln).replace(path, "/nonexistent/techo5-lib")
            r = subprocess.run(["sh", "-c", stub + code + "\necho WENT-ON"], capture_output=True, text=True)
            assert r.returncode == 9 and "PLANNED" in r.stdout and "/nonexistent/techo5-lib" in r.stdout, \
                f"{p.name}:{no + 1}: a missing {path} skips the failure path: {r.returncode} {r.stdout!r} {r.stderr!r}"
    assert sites >= 3, sites
    print(f"PASS: a missing library takes each init's failure path ({sites} places)")


def test_rook_lib() -> None:
    """sysinit-lib.sh on the Spot: the pin and key by /board, the slot check, the firmware view, the radios."""
    lib_text = (HERE / "sysinit" / "sysinit-lib.sh").read_text()
    with tempfile.TemporaryDirectory(prefix="techo5-rooklib-") as td:
        td = Path(td)
        board = td / "board"

        def lib_for(board_text, extra=()):
            """The library with /board (and other absolute paths) pointed into the temp tree."""
            txt = lib_text.replace("head -n 1 /board ", f"head -n 1 {board} ")
            for a, b in extra:
                assert a in txt, a
                txt = txt.replace(a, b)
            if board_text is None:
                board.unlink(missing_ok=True)
            else:
                board.write_text(board_text)
            lp = td / "lib.sh"
            lp.write_text(txt)
            return lp

        def sh_out(lp, body, pre=""):
            sh = (f'uname() {{ case "$1" in -v) echo "#4242 SMP PREEMPT x";; *) echo 6.18.56-test;; esac; }}\n'
                  f'log() {{ echo "LOG: $*"; }}\nbeat() {{ :; }}\n{pre}. {lp}\n{body}')
            r = subprocess.run(["sh", "-c", sh], capture_output=True, text=True)
            assert r.returncode == 0, r.stderr
            return r.stdout

        # the pin and key follow /board: rook's only with "rook", cronos' only with "cronos"
        show = 'echo "$SL_BOARD|$SL_FPGA_NAME|$SL_FPGA_LEN|$SL_FPGA_SHA|$SL_ROOTFS_KEY|$SL_FPGA_DATA"'
        assert sh_out(lib_for("rook\n"), show).strip() == (
            f"rook|i2s_to_spi_6ch_v183.bin|{ROOK_LEN}|{ROOK_SHA}|arm-rook618|/data/techo5-linux/fw/i2s_to_spi_6ch_v183.bin")
        assert sh_out(lib_for("rook\r\n"), show).startswith("rook|i2s_to_spi_6ch_v183.bin|")
        out = sh_out(lib_for("cronos\n"), show).strip()
        assert out.split("|")[1:5] == ["i2s_to_spi_4ch_v208.bin", str(PIN_LEN), PIN_SHA, "arm-cronos618"], out

        # sl_slot_check on rook: key arm-rook618, kernel release and build id; no module tree needed
        root = td / "618"

        def make(key="T5_ROOTFS_KEY=arm-rook618", krel="6.18.56-test", kb="4242", ko=False):
            import shutil
            shutil.rmtree(root, ignore_errors=True)
            (root / "etc/techo5").mkdir(parents=True)
            (root / "sbin").mkdir()
            (root / "sbin/init").write_text("x")
            (root / "sbin/init").chmod(0o755)
            (root / "etc/techo5/kernel-release").write_text(krel + "\n")
            (root / "etc/techo5/device.conf").write_text("T5_BOARD=rook618\n" + key + "\n")
            if kb is not None:
                (root / "etc/techo5/kernel-build").write_text(kb + "\n")
            if ko:
                (root / "lib/modules/6.18.56-test/extra").mkdir(parents=True)

        check = f'if sl_slot_check "{root}"; then echo OK; else echo "NO: $SL_WHY"; fi'
        rook_lib = lib_for("rook\n")
        make(); assert sh_out(rook_lib, check).strip() == "OK"
        make(key="T5_ROOTFS_KEY=arm-cronos618"); assert "not an arm-rook618 root" in sh_out(rook_lib, check)
        make(key="T5_ROOTFS_KEY=arm"); assert "not an arm-rook618 root" in sh_out(rook_lib, check)
        make(krel="4.9.337"); assert "not for kernel" in sh_out(rook_lib, check)
        make(kb="4243"); assert "#4243" in sh_out(rook_lib, check)
        make(kb=None); assert "predates kernel build ids" in sh_out(rook_lib, check)
        # a rook slot fails the cronos check (key, and no module tree), a cronos library refuses it
        make(); assert "arm-cronos618" in sh_out(lib_for("cronos\n"), check)

        # sl_stage_fw on rook: the BCM43569A2 directory of the store, linked; no wifi.cfg; the v183 copy
        store, run, data, sysm = td / "store", td / "run", td / "data", td / "sysmod"
        paths = (("/store/", f"{store}/"), ("/run/fw", f"{run}/fw"), ("/data/techo5-linux", f"{data}/techo5-linux"),
                 ("/sys/module/firmware_class/parameters/path", f"{sysm}/path"))

        def stage(vendor_dir="vendor/firmware", files=("bcm43569a2-firmware.bin", "bcm43569a2.nvm",
                                                        "BCM43569A2_001.003.004.0142.0191.hcd", "config.txt"),
                  fpga=None, board_text="rook\n", pin_bits=None):
            import shutil
            for d in (store, run, data, sysm):
                shutil.rmtree(d, ignore_errors=True)
            sysm.mkdir()
            run.mkdir()
            if vendor_dir:
                v = store / vendor_dir
                v.mkdir(parents=True)
                for f in files:
                    (v / f).write_text(f)
            (store / "slots/618/lib/firmware").mkdir(parents=True)
            (store / "slots/618/lib/firmware/regulatory.db").write_text("db")
            if fpga is not None:
                (data / "techo5-linux/fw").mkdir(parents=True)
                (data / "techo5-linux/fw/i2s_to_spi_6ch_v183.bin").write_bytes(fpga)
            lp = lib_for(board_text, extra=paths)
            pb = fpga if pin_bits is None else pin_bits
            pin = "" if pb is None else f"SL_FPGA_LEN={len(pb)}\nSL_FPGA_SHA={hashlib.sha256(pb).hexdigest()}\n"
            return sh_out(lp, f'{pin}if sl_stage_fw {store}/slots/618; then echo "RC=0 $SL_FPGA"; else echo "RC=1 $SL_FPGA"; fi')

        bits = fake_bitstream(n=ROOK_LEN, seed=b"r", part=b"iCE40UL1K-SWG16")
        out = stage(fpga=bits)
        assert "RC=0 ok" in out, out
        fwd = run / "fw"
        for f in ("bcm43569a2-firmware.bin", "bcm43569a2.nvm", "BCM43569A2_001.003.004.0142.0191.hcd", "regulatory.db"):
            assert (fwd / f).is_symlink(), f
        assert os.readlink(fwd / "bcm43569a2.nvm") == f"{store}/vendor/firmware/bcm43569a2.nvm"
        assert not (fwd / "wifi.cfg").exists(), "the Spot's firmware view has no MT7668 wifi.cfg"
        assert (fwd / "i2s_to_spi_6ch_v183.bin").read_bytes() == bits and not (fwd / "i2s_to_spi_6ch_v183.bin").is_symlink()
        assert (sysm / "path").read_text() == str(run / "fw") or (sysm / "path").read_text() == "/run/fw"
        # found in a 4.9 slot's vendor tree when the store has none at the top; brcm/ is linked as brcm/
        out = stage(vendor_dir="slots/b/vendor/firmware/brcm", files=("bcm43569a2-firmware.bin", "bcm43569a2.nvm"))
        assert "RC=0 missing" in out and f"from {store}/slots/b/vendor/firmware;" in out, out
        assert (fwd / "brcm" / "bcm43569a2.nvm").is_symlink()
        # the upstream name in brcm/ is found too (as the bench trial finds it); the vendor name wins in order
        out = stage(vendor_dir="slots/a/vendor/firmware/brcm", files=("brcmfmac43569.bin",))
        assert "RC=0" in out and f"from {store}/slots/a/vendor/firmware;" in out, out
        assert (fwd / "brcm" / "brcmfmac43569.bin").is_symlink()
        lib_now = (HERE / "sysinit" / "sysinit-lib.sh").read_text()
        fw_fn = lib_now.split("sl_rook_fw() {", 1)[1]
        assert fw_fn.index("bcm43569a2-firmware.bin") < fw_fn.index("brcmfmac43569.bin")
        # nothing in the store: RC 1, the FPGA state still reported
        out = stage(vendor_dir=None)
        assert "RC=1 missing" in out and "NOWHERE" in out, out
        # a program of the wrong hash is not copied
        out = stage(fpga=bits[:-1] + b"?", pin_bits=bits)
        assert "RC=0 bad" in out and not (fwd / "i2s_to_spi_6ch_v183.bin").exists(), out
        # the MT7668 files mean nothing on the Spot, and the BCM files nothing on cronos
        out = stage(files=("WIFI_RAM_CODE_MT7668.bin",))
        assert "RC=1" in out, out
        out = stage(board_text="cronos\n")
        assert "RC=1" in out and not (fwd / "bcm43569a2.nvm").exists(), out

        # sl_rook_radios on a fake sysfs: the rfkill pulse only without wlan0, the rebind only on "patchram"
        fsys = td / "sys"

        def radios(wlan, dmesg_lines, rf=True, driver=True, wlan_after_pulse=True, up_after_bind=True):
            import shutil
            shutil.rmtree(fsys, ignore_errors=True)
            (fsys / "class/net").mkdir(parents=True)
            if wlan:
                (fsys / "class/net/wlan0").mkdir()
            if rf:
                r0 = fsys / "class/rfkill/rfkill0"
                r0.mkdir(parents=True)
                (r0 / "type").write_text("wlan\n")
                (r0 / "name").write_text("rfkill-usb-wlan\n")
                (r0 / "state").write_text("1\n")
                r1 = fsys / "class/rfkill/rfkill1"
                r1.mkdir(parents=True)
                (r1 / "type").write_text("bluetooth\n")
                (r1 / "state").write_text("1\n")
            drv = fsys / "bus/serial/drivers/hci_uart_bcm"
            if driver:
                (drv / "serial0-0").mkdir(parents=True)
            trace = td / "trace"
            trace.write_text("")
            dm = td / "dmesg"
            dm.write_text("".join(l + "\n" for l in dmesg_lines))
            pre = (f'dmesg() {{ cat {dm}; }}\n'
                   f'sleep() {{ echo "sleep $1 rf0=$(cat {fsys}/class/rfkill/rfkill0/state 2>/dev/null) rf1=$(cat {fsys}/class/rfkill/rfkill1/state 2>/dev/null)" >> {trace}\n'
                   f'  [ "{int(wlan_after_pulse)}" = 1 ] && [ "$(cat {fsys}/class/rfkill/rfkill0/state 2>/dev/null)" = 1 ] && mkdir -p {fsys}/class/net/wlan0\n'
                   f'  [ "{int(up_after_bind)}" = 1 ] && [ -s {drv}/bind ] && echo "BCM: Bluetooth up: patched" >> {dm}\n'
                   f'  return 0; }}\n')
            out = sh_out(lib_for("rook\n"), f'SL_SYS={fsys}\nsl_rook_radios\nwait\necho "WLAN=$SL_WLAN BT=$SL_BT"', pre=pre)
            bound = (drv / "bind").read_text() if (drv / "bind").exists() else ""
            unbound = (drv / "unbind").read_text() if (drv / "unbind").exists() else ""
            return out, trace.read_text(), bound, unbound

        patchram = ["[ 1.2] Bluetooth: hci0: BCM: chip answered (patchram not loaded yet)"]
        # wlan0 there, the chip patched at its first setup: nothing is touched
        out, tr, b, u = radios(True, ["[ 1.2] Bluetooth: hci0: BCM: Bluetooth up: patched"])
        assert "WLAN=up BT=up" in out and tr == "" and b == "" and u == "", (out, tr)
        # no wlan0: only the wlan rfkill goes 0 then 1 (the Bluetooth one is never touched); wlan0 then comes
        out, tr, b, u = radios(False, [])
        assert tr.startswith("sleep 1 rf0=0 rf1=1\n"), tr
        assert "rf1=0" not in tr and (fsys / "class/rfkill/rfkill0/state").read_text().strip() == "1"
        assert "WLAN=up BT=as-is" in out and b == "", out
        assert "pulsed the wlan rfkill: rfkill-usb-wlan" in out, out
        # no wlan0 and it never comes: 40 half-second waits, not fatal
        out, tr, b, u = radios(False, [], wlan_after_pulse=False)
        assert "WLAN=missing" in out and tr.count("sleep 0.5") == 40, (out, tr)
        # no rfkill at all: said, still waits, not fatal
        out, tr, b, u = radios(False, [], rf=False, wlan_after_pulse=False)
        assert "none found" in out and "WLAN=missing" in out, out
        # "patchram not loaded": the serdev device is bound again, and Bluetooth comes up
        out, tr, b, u = radios(True, patchram)
        assert b.strip() == "serial0-0" and u.strip() == "serial0-0" and "BT=up" in out, (out, b, u)
        # ... and when it does not come up: 15 one-second waits, then on (not fatal)
        out, tr, b, u = radios(True, patchram, up_after_bind=False)
        assert "BT=rebound-not-up" in out and tr.count("sleep 1 ") == 15, (out, tr)
        # the chip never answered: left as it is
        out, tr, b, u = radios(True, ["[ 1.2] Bluetooth: hci0: BCM: something else"])
        assert "BT=as-is" in out and b == "" and tr == "", out
        # no hci_uart_bcm driver
        out, tr, b, u = radios(True, patchram, driver=False)
        assert "BT=no-driver" in out and tr == "", out

    # The library stays free of debug access (check-boot.py --system scans it in every system image).
    chk = load("mt8163_check_boot_rooklib", HERE / "check-boot.py")
    assert chk.system_code_errors("lib", lib_text) == []
    print("PASS: sysinit-lib.sh on the Spot: pin and key by /board, slot check, BCM43569A2 firmware view, radios")


def _shell_fn(text, name):
    m = re.search(r"\n" + name + r"\(\) \{\n.*?\n\}\n", text, re.S)
    assert m, f"init-rook lost {name}()"
    return m.group(0)


def test_rook_system_mode() -> None:
    """bench/init-rook's system mode (stage S5): where it runs, what it may touch, how it ends."""
    path = HERE / "bench" / "init-rook"
    assert subprocess.run(["sh", "-n", str(path)], capture_output=True).returncode == 0
    init = path.read_text()
    code = "\n".join(ln.split("#", 1)[0] if not ln.lstrip().startswith("#!") else "" for ln in init.splitlines())

    # Only with /system-mode, the library and /board = rook; placed after p9 is read-only and the MISC
    # clear, before the bench trial's store stage; it never falls through to the bench trial.
    i_setro = code.index('blockdev --setro "$BOOT_DEV"')
    i_misc = code.index("clear_misc_bcb || MISC_OK=0")
    i_call = code.index('if [ "$SYSTEM_MODE" = 1 ]; then\n\trook_system_main\n\tcleanup_and_reboot "FALLBACK: system mode returned"\nfi')
    i_store = code.index("\nstage store\n")
    assert i_setro < i_misc < i_call < i_store
    # every function system mode calls is defined before the call
    for fn in ("cleanup_and_reboot", "write_trial_report", "start_usb_console", "emmc_parts", "system_unmount",
               "system_save_report", "rook_system_main", "emmc_written", "beat", "log", "now_s"):
        assert code.index(f"\n{fn}() {{") < i_call, fn
    det = re.search(r"\nSYSTEM_MODE=0\n.*?\nif \[ -r /system-mode \].*?\nfi\n", code, re.S)
    assert det, "the system-mode detection moved"
    with tempfile.TemporaryDirectory(prefix="techo5-rooksm-") as td:
        td = Path(td)
        for marker, lib, board, want in ((1, 1, "rook\n", "1"), (1, 1, "rook\r\n", "1"), (0, 1, "rook\n", "0"),
                                         (1, 0, "rook\n", "0"), (1, 1, "cronos\n", "0"), (1, 1, None, "0")):
            for f in ("system-mode", "lib.sh", "board"):
                (td / f).unlink(missing_ok=True)
            if marker:
                (td / "system-mode").write_text("x\n")
            if lib:
                (td / "lib.sh").write_text("x\n")
            if board is not None:
                (td / "board").write_text(board)
            blk = det.group(0).replace("/system-mode", str(td / "system-mode")).replace(
                "/lib/sysinit-lib.sh", str(td / "lib.sh")).replace("/board", str(td / "board"))
            r = subprocess.run(["sh", "-c", blk + 'echo "$SYSTEM_MODE"'], capture_output=True, text=True)
            assert r.stdout.strip() == want, (marker, lib, board, r.stdout, r.stderr)

    sm = _shell_fn(code, "rook_system_main")
    # never the boot partition, slots a and b, the 4.9 active file or a slot state; no raw block writes
    for bad in ("BOOT_DEV", "mmcblk0p9", "/store/slots/a", "/store/slots/b", "/store/active", "slotctl", ".state",
                "dd ", "of=", "mkfs", "mke2fs", "DATA_RW=1", "TRIAL_LOG"):
        assert bad not in sm, f"system mode must not use {bad!r}"
    assert not re.search(r"(^|[;&|(]\s*|\bthen\s|\bdo\s)reboot\b", sm, re.M), "system mode runs no reboot command"
    # the boot partition anywhere in the init: read-only lock, the stat read for the counters, the checks
    for ln in code.splitlines():
        if "BOOT_DEV" in ln or "mmcblk0p9" in ln:
            assert re.search(r'BOOT_DEV=/dev/mmcblk0p9$|-b "\$BOOT_DEV"|blockdev --setro "\$BOOT_DEV"|'
                             r'log "(locked|WARN: blockdev)|boot:"\$BOOT_DEV"', ln), ln
    # store: by name, read-only block device first, then ro,noload; the slot read-only; userdata ro,noload
    # only for the FPGA copy, released before boot.sh; radios after the firmware view; then the system
    order = ("sl_part_by_name system", 'blockdev --setro "$STORE_DEV"', 'mount -t ext4 -o ro,noload,noatime "$STORE_DEV" /store',
             "/store/.techo5-store", 'sl_slot_check "$SL_SLOT_DIR"', 'mount --bind "$SL_SLOT_DIR" /rootfs',
             "mount -o remount,ro,bind /rootfs", 'blockdev --setro "$DATA_DEV"',
             'mount -t ext4 -o ro,noload,noatime,nosuid,nodev "$DATA_DEV" /data', 'sl_stage_fw "$SL_SLOT_DIR"',
             '[ "$SL_FPGA" = ok ] ||', "timeout 10 umount /data", 'blockdev --setrw "$DATA_DEV"', "sl_rook_radios",
             ": > /run/techo5/slot-next-done", 'echo "$SLOT" > /run/techo5/slot', "chroot /rootfs /etc/techo5/boot.sh",
             "chroot /rootfs /usr/local/sbin/techo5-run", "SYS_PID=$!")
    for a, b in zip(order, order[1:]):
        assert sm.index(a) < sm.index(b), f"{a} must come before {b}"
    assert sm.index('[ "$MISC_OK" = 1 ] || cleanup_and_reboot') < sm.index(". /lib/sysinit-lib.sh")
    assert 'sl_part_by_name userdata' in sm and '"$sm_ud" = "$DATA_DEV"' in sm and '"$sm_sys" = "$STORE_DEV"' in sm
    for ln in sm.splitlines():
        if "STORE_DEV" in ln and "mount -" in ln and "cleanup_and_reboot" not in ln:
            assert "ro,noload" in ln and "rw" not in ln.replace("--setrw", ""), ln
    assert "discard" not in sm and "commit=" not in sm
    # the window: LIMIT, /run/stay, both exit files, the hard cap, the route gate; status lines every 30 s
    for needle in ('[ "$sm_t" -ge "$LIMIT" ] && [ ! -e /run/stay ]', "[ -e /run/trial-exit ] || [ -e /run/return ]",
                   '"$sm_now" -ge $((HARD_CAP - 90)) ] && [ ! -e /run/stay ]',
                   '[ "$sm_t" -ge "$SM_ROUTE_GATE" ] && [ $((sm_t - sm_route_t)) -ge 60 ] && [ ! -e /run/stay ]',
                   "sm_route_t=$((SM_ROUTE_GATE - 60))", "$((sm_t - sm_last)) -ge 30", "emmc_parts", "RETURN:"):
        assert needle in sm, f"system mode window lost: {needle}"
    assert re.search(r"^SM_ROUTE_GATE=240$", init, re.M) and re.search(r"^LIMIT=780$", init, re.M)
    # the bench self-check and the bench's network bring-up never run in system mode
    for bench_only in ("add_err", "wpa_supplicant", "dropbear", "udhcpc", "bt_patch", "fw_shim", "try12-checks"):
        assert bench_only not in sm, bench_only
    # cleanup: the supervisor is killed before the chroot processes, system mode unmounts its own way
    cl = _shell_fn(code, "cleanup_and_reboot")
    assert cl.index('kill -9 "$SYS_PID"') < cl.index("for p in /proc/[0-9]*")
    assert cl.index("for p in /proc/[0-9]*") < cl.index("system_unmount") < cl.index('kill -9 "$WDT_PID"')
    assert 'if [ "$SYSTEM_MODE" = 1 ]; then\n\t\tsystem_unmount\n\telse\n\t\tfor m in $CHROOT_MOUNTS; do' in cl
    assert 'if [ "$SYSTEM_MODE" = 1 ]; then\n\t\tsystem_kill_sweep\n\telse\n\t\tfor p in /proc/[0-9]*; do' in cl
    assert cl.index("system_kill_sweep") < cl.index("system_unmount")
    assert "reboot -f" not in cl
    # MISC and recovery read-only while the system runs, after their names are checked; nothing sets them
    # writable again (the return writes neither: no reboot command, TOPRGU resets).
    for a, b in (('"$sm_ud" = "$DATA_DEV"', "grep -qi '^PARTNAME=misc$' \"$MISC_UEVENT\""),
                 ("grep -qi '^PARTNAME=misc$' \"$MISC_UEVENT\"", "sm_rec=$(sl_part_by_name recovery)"),
                 ("sm_rec=$(sl_part_by_name recovery)", 'for sm_ro in "$MISC_DEV" "$RECOVERY_DEV"; do'),
                 ('for sm_ro in "$MISC_DEV" "$RECOVERY_DEV"; do', 'blockdev --setro "$sm_ro"'),
                 ('blockdev --setro "$sm_ro"', 'mount -t ext4 -o ro,noload,noatime "$STORE_DEV" /store')):
        assert sm.index(a) < sm.index(b), (a, b)
    assert re.search(r"^RECOVERY_DEV=/dev/mmcblk0p10$", init, re.M)
    for ln in code.splitlines():
        if "setrw" in ln:
            assert 'blockdev --setrw "$DATA_DEV"' in ln, ln

    # system_kill_sweep with a fake /proc: everything whose root or cwd is under /rootfs, /store or /data is
    # killed, never PID 1's shell or the feeder; a child forked meanwhile is caught by the next pass; at most 3.
    sweep = _shell_fn(init, "system_kill_sweep")
    with tempfile.TemporaryDirectory(prefix="techo5-rookks-") as td:
        td = Path(td)
        fproc = td / "proc"

        def proc(pid, root="/", cwd="/"):
            d = fproc / str(pid)
            d.mkdir(parents=True)
            os.symlink(root, d / "root")
            os.symlink(cwd, d / "cwd")

        def sweep_run(procs, spawn=None, respawn_forever=False):
            import shutil
            shutil.rmtree(fproc, ignore_errors=True)
            fproc.mkdir()
            for pid, root, cwd in procs:
                proc(pid, root, cwd)
            killed = td / "killed"
            killed.write_text("")
            sp = ""
            if spawn:
                sp = f'[ "$2" = {spawn[0]} ] && {{ mkdir -p {fproc}/{spawn[1]}; ln -s /rootfs {fproc}/{spawn[1]}/root; ln -s / {fproc}/{spawn[1]}/cwd; }}\n'
            if respawn_forever:
                sp = (f'n=$(( $2 + 1 )); mkdir -p {fproc}/$n; ln -s /rootfs {fproc}/$n/root; ln -s / {fproc}/$n/cwd\n')
            body = sweep.replace("/proc/", f"{fproc}/").replace('"$$"', '"$MYPID"')
            sh = (f'MYPID=1\nWDT_PID=2\nlog() {{ echo "LOG $*"; }}\nbeat() {{ :; }}\nsleep() {{ echo SLEEP; }}\n'
                  f'kill() {{ echo "$2" >> {killed}; rm -rf {fproc}/$2\n{sp}}}\n{body}system_kill_sweep\n')
            r = subprocess.run(["sh", "-c", sh], capture_output=True, text=True)
            assert r.returncode == 0, r.stderr
            return killed.read_text().split(), r.stdout

        k, out = sweep_run([(1, "/", "/rootfs"), (2, "/rootfs", "/"), (10, "/rootfs", "/"), (11, "/", "/rootfs/data/x"),
                            (12, "/", "/"), (13, "/store", "/"), (14, "/data", "/data"), (15, "/", "/tmp")])
        assert sorted(k, key=int) == ["10", "11", "13", "14"], k
        assert "2 pass(es), 0 process(es)" in out and out.count("SLEEP") == 1, out
        k, out = sweep_run([(20, "/rootfs", "/")], spawn=(20, 21))
        assert k == ["20", "21"] and "3 pass(es), 0 process(es)" in out, (k, out)
        k, out = sweep_run([(30, "/rootfs", "/")], respawn_forever=True)
        assert k == ["30", "31", "32"] and "3 pass(es), 1 process(es)" in out, (k, out)
        k, out = sweep_run([(40, "/", "/")])
        assert k == [] and "1 pass(es), 0 process(es)" in out and "SLEEP" not in out, (k, out)

    # system_unmount with a fake /proc/mounts: the report saved first, every mount under /rootfs taken down
    # deepest first, userdata made read-only when it will not go, other stubborn mounts detached.
    fns = "".join(_shell_fn(init, f) for f in ("system_save_report", "system_unmount", "system_retry", "system_data_off",
                                                    "system_time_left"))
    with tempfile.TemporaryDirectory(prefix="techo5-rooksu-") as td:
        td = Path(td)
        (td / "run").mkdir()
        mounts = td / "mounts"
        trace = td / "trace"
        fns_t = fns.replace("/proc/mounts", str(mounts)).replace("/run/", f"{td}/run/")
        base = ("/dev/mmcblk0p11 /store ext4 ro,noatime,norecovery 0 0\n"
                "/dev/mmcblk0p11 /rootfs ext4 ro,noatime 0 0\n"
                "proc /rootfs/proc proc rw,nosuid 0 0\n"
                "devtmpfs /rootfs/dev devtmpfs rw 0 0\n"
                "devpts /rootfs/dev/pts devpts rw 0 0\n"
                "tmpfs /rootfs/run tmpfs rw 0 0\n"
                "/dev/mmcblk0p11 /rootfs/store ext4 ro,noatime,norecovery 0 0\n"
                "/dev/mmcblk0p13 /rootfs/data ext4 rw,noatime,commit=60 0 0\n"
                "tmpfs /rootfs/var/log tmpfs rw 0 0\n"
                "/dev/mmcblk0p13 /rootfs/var/lib/bluetooth ext4 rw,noatime,commit=60 0 0\n")

        def run(mounts_text, stuck=(), ro_fails=(), busy_twice=()):
            for c in td.glob("cnt-*"):
                c.unlink()
            mounts.write_text(mounts_text)
            trace.write_text("")
            s5 = td / "data" / "techo5-linux" / "spot618-s5.log"
            if s5.exists():
                s5.unlink()
            (td / "run" / "report.tmp").write_text("VERDICT: RETURN: test\n")
            stubs = f'''
DATA_DEV=/dev/mmcblk0p13
S5_LOG={s5}
SM_RETURN_BUDGET=40
now_s() {{ echo 100; }}
SM_RET_START=100
log() {{ echo "LOG $*" >> {trace}; }}
sync() {{ echo "SYNC" >> {trace}; }}
timeout() {{ shift; "$@"; }}
beat() {{ :; }}
sleep() {{ echo "SLEEP" >> {trace}; }}
umount() {{
	if [ "$1" = -l ]; then echo "LAZY $2" >> {trace}; sed -i "\\# $2 #d" {mounts}; return 0; fi
	case " {" ".join(stuck)} " in *" $1 "*) echo "BUSY $1" >> {trace}; return 1 ;; esac
	case " {" ".join(busy_twice)} " in *" $1 "*)
		c={td}/cnt-$(echo "$1" | tr / _); n=$(cat "$c" 2>/dev/null || echo 0); echo $((n + 1)) > "$c"
		[ "$n" -ge 2 ] || {{ echo "BUSY $1" >> {trace}; return 1; }} ;;
	esac
	echo "UMOUNT $1" >> {trace}; sed -i "\\# $1 #d" {mounts}
}}
mount() {{
	[ "$1 $2" = "-o remount,ro" ] || {{ echo "MOUNT?? $*" >> {trace}; return 1; }}
	case " {" ".join(ro_fails)} " in *" $3 "*) echo "ROFAIL $3" >> {trace}; return 1 ;; esac
	echo "REMOUNT-RO $3" >> {trace}; sed -i "\\# $3 #s/ rw,/ ro,/" {mounts}
}}
'''
            r = subprocess.run(["sh", "-c", stubs + fns_t + "system_unmount\n"], capture_output=True, text=True)
            assert r.returncode == 0, r.stderr
            return trace.read_text().splitlines(), mounts.read_text(), s5

        tr, left, s5 = run(base)
        ums = [l.split(" ", 1)[1] for l in tr if l.startswith("UMOUNT ")]
        assert ums == sorted(ums, key=len, reverse=True), ums
        assert set(ums) == {l.split()[1] for l in base.splitlines() if l.split()[1].startswith("/rootfs/")}
        assert ums.index("/rootfs/dev/pts") < ums.index("/rootfs/dev") and ums.index("/rootfs/var/lib/bluetooth") < ums.index("/rootfs/data")
        assert "/rootfs" not in ums and "/store" not in ums  # those are the bench cleanup's, as before
        assert s5.read_text() == "VERDICT: RETURN: test\n" and stat.S_IMODE(s5.stat().st_mode) == 0o600
        assert tr.index("LOG system mode: report saved to /data/techo5-linux/spot618-s5.log") < tr.index("UMOUNT /rootfs/var/lib/bluetooth")
        assert "mmcblk0p13" not in left and tr[-1].startswith("LOG system mode: userdata mounts after the unmount: (none")
        # the final line is in the /run report, not written to /data after userdata went away
        assert (td / "run" / "report.tmp").read_text().splitlines()[-1].startswith("system mode: userdata mounts after the unmount:")
        assert "after the unmount" not in s5.read_text()
        # userdata busy: 3 tries, then made read-only, nothing detached lazily; another busy mount: detached
        tr, left, s5 = run(base, stuck=("/rootfs/data", "/rootfs/run"))
        assert "REMOUNT-RO /rootfs/data" in tr and "LAZY /rootfs/data" not in tr and "LAZY /rootfs/run" in tr, tr
        assert tr.count("BUSY /rootfs/data") == 3 and tr.count("BUSY /rootfs/run") == 1, tr
        assert "/dev/mmcblk0p13 /rootfs/data ext4 ro," in left and " rw," not in left.split("/rootfs/data")[1].split("\n")[0], (tr, left)
        # userdata busy for a moment (a killed process still closing files): unmounted on the third try
        tr, left, s5 = run(base, busy_twice=("/rootfs/data",))
        assert tr.count("BUSY /rootfs/data") == 2 and "UMOUNT /rootfs/data" in tr and "REMOUNT-RO /rootfs/data" not in tr, tr
        assert "mmcblk0p13" not in left
        # a bind of userdata that will not go either: read-only too (the filesystem goes read-only with it)
        tr, left, s5 = run(base, stuck=("/rootfs/var/lib/bluetooth", "/rootfs/data"))
        assert "REMOUNT-RO /rootfs/var/lib/bluetooth" in tr and "REMOUNT-RO /rootfs/data" in tr, tr
        # read-only refused: said in the log
        tr, left, s5 = run(base, stuck=("/rootfs/data",), ro_fails=("/rootfs/data",))
        assert any("could neither be unmounted nor made read-only" in l for l in tr), tr
        # given up on: not tried again in the second pass
        assert tr.count("ROFAIL /rootfs/data") == 3 and "LAZY /rootfs/data" not in tr, tr
        # ... and userdata still read-write there: the final line goes to the saved report as well
        assert s5.read_text().splitlines()[-1].startswith("system mode: userdata mounts after the unmount: /rootfs/data rw,")
        # userdata not mounted read-write by the system (boot.sh never got that far): no report on /data
        tr, left, s5 = run(base.replace("/dev/mmcblk0p13 /rootfs/data ext4 rw,", "/dev/mmcblk0p13 /rootfs/data ext4 ro,"))
        assert not s5.exists() and any("the report stays in /run" in l for l in tr), tr
        tr, left, s5 = run("/dev/mmcblk0p11 /rootfs ext4 ro 0 0\n")
        assert not s5.exists() and [l for l in tr if l.startswith(("UMOUNT", "LAZY", "REMOUNT"))] == [], tr
    test_rook_return_budget(init)
    print("PASS: init-rook system mode: gated on /board, placement, eMMC limits, window, deepest-first unmount, return budget")


def test_rook_return_budget(init) -> None:
    """The whole system-mode return (cleanup_and_reboot from its first line to the stop of the feeder) on a fake
    clock: every umount, remount and sync hangs until its timeout, a process respawns in every kill pass, and
    the counted seconds of timeouts and sleeps stay under 75 (the return starts 90 s before the hard cap)."""
    assert re.search(r"^SM_RETURN_BUDGET=40$", init, re.M)
    fns = "".join(_shell_fn(init, f) for f in ("cleanup_and_reboot", "system_kill_sweep", "system_save_report",
                                               "system_unmount", "system_retry", "system_data_off", "system_time_left"))
    with tempfile.TemporaryDirectory(prefix="techo5-rookbud-") as td:
        td = Path(td)
        (td / "run").mkdir()
        fproc = td / "proc"
        (fproc / "50").mkdir(parents=True)
        os.symlink("/rootfs", fproc / "50" / "root")
        os.symlink("/", fproc / "50" / "cwd")
        mounts = td / "mounts"
        lines = ["/dev/mmcblk0p11 /store ext4 ro 0 0", "/dev/mmcblk0p11 /rootfs ext4 ro 0 0"]
        for m in ("proc", "sys", "dev", "dev/pts", "dev/shm", "run", "tmp", "store", "var/log", "var/tmp", "sys/kernel/x"):
            lines.append(f"none /rootfs/{m} tmpfs rw 0 0")
        for m in ("data", "var/lib/bluetooth", "data/misc/x"):
            lines.append(f"/dev/mmcblk0p13 /rootfs/{m} ext4 rw,noatime 0 0")
        mounts.write_text("\n".join(lines) + "\n")
        clock, trace = td / "clock", td / "trace"
        clock.write_text("810\n")
        body = fns.replace("/proc/mounts", str(mounts)).replace("/proc/[0-9]*", f"{fproc}/[0-9]*").replace(
            "/run/", f"{td}/run/").replace('"$$"', '"$MYPID"').replace("${p#/proc/}", "${p##*/}")
        stubs = f'''
MYPID=1; WDT_PID=""; TTY_LOOP_PID=""; SYS_PID=7; SYSTEM_MODE=1; DATA_READY=0; ROOTFS_READY=1
DATA_DEV=/dev/mmcblk0p13; S5_LOG={td}/s5.log; SM_RETURN_BUDGET=40
tick() {{ echo $(( $(cat {clock}) + $1 )) > {clock}; }}
now_s() {{ cat {clock}; }}
log() {{ echo "LOG $*" >> {trace}; }}
beat() {{ echo BEAT >> {trace}; }}
write_trial_report() {{ timeout 5 chroot /rootfs wpa_cli; echo "VERDICT" > {td}/run/report.tmp; }}
timeout() {{ echo "TIMEOUT $* @$(cat {clock})" >> {trace}; tick "$1"; return 124; }}
sleep() {{ tick "$1"; echo "SLEEP $1" >> {trace}; }}
killall() {{ :; }}
kill() {{ n=$(( ${{2:-0}} + 1 )); [ -d {fproc}/$2 ] && {{ rm -rf {fproc}/$2; mkdir -p {fproc}/$n; ln -s /rootfs {fproc}/$n/root; ln -s / {fproc}/$n/cwd; }}; return 0; }}
wait() {{ :; }}
umount() {{ [ "$1" = -l ] && echo "LAZY $2" >> {trace}; return 0; }}
mount() {{ echo "MOUNT?? $*" >> {trace}; return 1; }}
mountpoint() {{ return 0; }}
stage() {{ [ "$1" = reset ] && {{ echo "END $(cat {clock})"; exit 0; }}; }}
'''
        script = td / "return.sh"
        script.write_text(body + stubs + 'cleanup_and_reboot "RETURN: test"\n')
        r = subprocess.run(["sh", str(script)], capture_output=True, text=True)
        assert r.returncode == 0 and r.stdout.startswith("END "), (r.returncode, r.stdout, r.stderr, trace.read_text()[-1500:])
        spent = int(r.stdout.split()[1]) - 810
        tr = trace.read_text().splitlines()
        assert spent < 75, (spent, tr)
        # userdata is never detached lazily, and other mounts are once the budget is gone
        assert not [l for l in tr if l.startswith("LAZY /rootfs/data") or l.startswith("LAZY /rootfs/var/lib/bluetooth")], tr
        # nor through /rootfs as a whole while a userdata mount is still under it
        assert "LAZY /rootfs" not in tr, tr
        # every userdata step ran under a timeout (the shared tail's remount of /store alone does not)
        assert [l for l in tr if l.startswith("MOUNT??")] == ["MOUNT?? -o remount,ro /store"], tr
        # the tries went deepest first, and the elapsed time is logged
        tried = [l.split()[3] for l in tr if l.startswith("TIMEOUT 3 umount")]
        assert tried == sorted(tried, key=len, reverse=True), tried
        assert any(l.startswith("LOG system mode: the return took ") for l in tr), tr
        # the heartbeat is kept between steps (the stall guard allows 60 s): at most the shared tail's 20 s without one
        gap = 0
        for l in tr:
            if l == "BEAT":
                gap = 0
            elif l.startswith("TIMEOUT "):
                gap += int(l.split()[1])
            elif l.startswith("SLEEP "):
                gap += int(l.split()[1])
            assert gap <= 25, (gap, tr)
        print(f"PASS: init-rook system-mode return, worst case on a fake clock: {spent} s of timeouts and sleeps (limit 75)")


def check_boot_system(chk_boot, pack, build_cpio_gz, show_dtb, quiet_gz, cronos_base, trial_cmdline) -> None:
    """The --system rules of check-boot.py (fixtures from test_recipe's cronos section)."""
    init = (HERE / "sysinit" / "init").read_bytes()
    lib = (HERE / "sysinit" / "sysinit-lib.sh").read_bytes()
    elf = b"\x7fELF" + b"\0" * 60
    d = stat.S_IFDIR | 0o755

    def rd(init_=init, lib_=lib, board=b"cronos\n", extra=(), drop=()):
        ents = [(".", d, b"")] + [("./" + n, d, b"") for n in ("bin", "lib", "dev", "proc", "sys", "run", "tmp", "store", "data", "newroot")]
        ents += [("./init", stat.S_IFREG | 0o755, init_), ("./bin/busybox", stat.S_IFREG | 0o755, elf),
                 ("./lib/sysinit-lib.sh", stat.S_IFREG | 0o644, lib_), ("./board", stat.S_IFREG | 0o644, board),
                 ("./SOURCES", stat.S_IFREG | 0o644, b"GPL\n")]
        ents = [e for e in ents if e[0][2:] not in drop] + list(extra)
        return build_cpio_gz(ents)

    def errs(ramdisk, system=True, bench=False, cmdline=None):
        kw = {"cmdline": cmdline} if cmdline else {}
        img = pack.pack(quiet_gz, show_dtb, ramdisk, **kw)
        e = chk_boot.check(img, bench=bench, baseline=cronos_base, board="cronos", system=system)
        return [x for x in e if "CONFIG_" not in x or "sound" in x]

    assert errs(rd()) == [], errs(rd())
    # a real release ramdisk without --system is still refused (empty ramdisk rule), as before
    assert any("must be empty" in e for e in errs(rd(), system=False))
    assert any("unexpected entries" in e for e in errs(rd(extra=[("./etc/passwd", stat.S_IFREG | 0o644, b"root::0:0")])))
    assert any("missing /lib/sysinit-lib.sh" in e for e in errs(rd(drop=("lib/sysinit-lib.sh",))))
    assert any("not cronos" in e for e in errs(rd(board=b"crown\n")))
    for bad in (b"setsid sh -c 'exec sh -i </dev/ttyGS0 >/dev/ttyGS0'\n", b"dropbear -s\n", b"/bin/getty 115200 ttyS0\n"):
        assert any("release init may not contain" in e for e in errs(rd(init_=init + bad))), bad
        assert any("release init may not contain" in e for e in errs(rd(lib_=lib + bad))), bad
    assert any("firmware" in e for e in errs(rd(extra=[("./lib/firmware/x", stat.S_IFREG | 0o644, b"x")])))
    # checkers and crown take --system too (these DTBs are cronos', so other errors stay); /board must say so
    def chk_errs(board, name="checkers", bench=False):
        return chk_boot.check(pack.pack(quiet_gz, show_dtb, rd(board=board)), bench=bench, baseline=cronos_base,
                              board=name, system=True)

    for name in ("checkers", "crown"):
        assert not [e for e in chk_errs(name.encode() + b"\n", name)
                    if "--system is for" in e or "/board" in e or "ramdisk" in e], name
        assert any("/board is not " + name in e for e in chk_errs(b"cronos\n", name)), name
    # crown has a system-mode trial as checkers has
    assert not any("--system is for" in e for e in chk_errs(b"crown\n", "crown", bench=True))
    # release cmdline rules still hold for a system image
    assert any("rdinit" in e or "release cmdline" in e for e in errs(rd(), cmdline=pack.CMDLINE + " rdinit=/init"))
    # system-mode trial: the marker and the library are required, every trial rule stays
    base = [(".", d, b""), ("./init", stat.S_IFREG | 0o755, b"#!/bin/busybox sh\n"), ("./bin/busybox", stat.S_IFREG | 0o755, elf),
            ("./SOURCES", stat.S_IFREG | 0o644, b"GPL\n"), ("./board", stat.S_IFREG | 0o644, b"cronos\n")]
    full = base + [("./system-mode", stat.S_IFREG | 0o644, b"x\n"), ("./lib/sysinit-lib.sh", stat.S_IFREG | 0o644, lib)]

    def terrs(entries, system=True):
        img = pack.pack(quiet_gz, show_dtb, build_cpio_gz(entries), cmdline=trial_cmdline, trial_dt=True, board="cronos")
        e = chk_boot.check(img, bench=True, baseline=cronos_base, board="cronos", system=system)
        return [x for x in e if "CONFIG_" not in x or "sound" in x]

    assert terrs(full) == [], terrs(full)
    assert any("missing /system-mode" in e for e in terrs([x for x in full if x[0] != "./system-mode"]))
    assert any("missing /lib/sysinit-lib.sh" in e for e in terrs([x for x in full if "sysinit" not in x[0]]))
    assert terrs(base, system=False) == [], "the plain trial must not need system mode"
    print("PASS: check-boot.py --system (release init ramdisk whitelist, no debug shell, trial system mode)")


def test_rook_pin_report() -> None:
    """bench/init-rook copies the diagnostic kernel's pin report lines into the trial log and the report."""
    init = (HERE / "bench" / "init-rook").read_text()
    m = re.search(r"\npin_report\(\) \{.*?\n\}\n", init, re.S)
    assert m, "bench/init-rook has no pin_report"
    fake = ('dmesg() { echo "[    0.10] techo5-pins: early gpio34 mode=1"; echo "[   20.00] techo5-pins: late sym827 vsel0=0x2c";\n'
            'echo "[   21.00] mt8163-a1-trial: techo5-pins: early copied before"; echo "[1.0] other"; }\n')
    for when, want in (("early", "techo5-pins: early gpio34 mode=1\n"), ("late", "techo5-pins: late sym827 vsel0=0x2c\n")):
        r = subprocess.run(["sh", "-c", 'log() { echo "$*"; }\n%s%spin_report %s\n' % (fake, m.group(0), when)],
                           capture_output=True, text=True)
        assert r.returncode == 0 and r.stdout == want, (when, r.stdout, r.stderr)
    assert init.index("\npin_report early\n") > init.index("\nstage init\n")
    # the late lines come 20 s after the kernel's start: the bench loop's first hook after that
    loop = init.split("\nelapsed=0\n", 1)[1]
    assert '[ "$elapsed" = 30 ] && pin_report late\n' in loop
    report = init.split("\nwrite_trial_report() {\n", 1)[1].split("\n}\n", 1)[0]
    assert "grep -a 'techo5-pins: '" in report and report.index("techo5-pins") < report.index("--- meminfo ---")
    print("PASS: bench/init-rook copies the pin report into the trial log and report")


if __name__ == "__main__":
    test_extract_and_install()
    test_init_static_and_lib()
    test_rook_fpga()
    test_two_programs_in_one_kernel()
    test_checkers_fpga()
    test_bench_fpga()
    test_bench_pin_report()
    test_missing_sourced_file()
    test_rook_lib()
    test_rook_system_mode()
    test_rook_pin_report()
    print("PASS: test_sysinit (the check-boot --system part runs from test_recipe.py)")
