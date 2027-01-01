#!/usr/bin/env python3
"""Offline unit tests for Stage M0 shared mainline Linux 6.18 LTS helpers, hardening/eMMC
enforcement (Rules 11 and 12), tarball-only rebuild verification, and MT7668 Wi-Fi build/security.

Every security and eMMC-protection claim in NOTES-M0.md maps to a named test in this suite:
  - ShellSyntaxTests.test_shell_scripts_parse_cleanly
  - BootImgAndCheckSourceTests.*
  - HardeningAndEmmcBaselineTests.test_common_baseline_passes_and_emits_report
  - HardeningAndEmmcBaselineTests.test_regression_detection_for_security_and_emmc_options
  - HardeningAndEmmcBaselineTests.test_world_writable_node_scanner
  - VerifySourceRebuildTests.test_tarball_only_rebuild_script_pass_and_mismatch_detection
  - Mt7663SharedPatchTests.test_all_four_mt7663_patches_are_idempotent
  - Mt7668SecurityPatchProofTests.test_patch_0004_enforces_cap_net_admin_bounds_ubsan_and_no_vfs_writes
  - Mt7668BuildScriptTests.*

Run:
    python3 -B tools/test_mainline_m0.py -v
"""
import gzip
import io
import os
import shutil
import stat
import struct
import subprocess
import sys
import tarfile
import tempfile
import time
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(HERE)
MAINLINE = os.path.join(HERE, "linux", "mainline")
ATHENA_K = os.path.join(HERE, "linux", "athena", "kernel")
MT7668_DIR = os.path.join(MAINLINE, "mt7668")
MT7668_BUILD = os.path.join(MT7668_DIR, "build-modules.sh")
VERIFY_REBUILD = os.path.join(MAINLINE, "verify_source_rebuild.sh")

sys.path.insert(0, MAINLINE)
import bootimg  # noqa: E402
import check_hardening  # noqa: E402
import check_source  # noqa: E402

sys.path.insert(0, os.path.join(MAINLINE, "patches", "mt7663"))
import patch_mt7663  # noqa: E402


def make_fake_fdt(compat_list):
    """Build a minimal valid Flattened Device Tree (FDT v17) with root 'compatible' strings."""
    strings = b"compatible\0"
    val = b"\0".join(s.encode("ascii") for s in compat_list) + b"\0"
    val_padded = val + b"\0" * (-len(val) % 4)
    dt_struct = (
        struct.pack(">I", 1) + b"\0\0\0\0"
        + struct.pack(">III", 3, len(val), 0) + val_padded
        + struct.pack(">I", 2)
        + struct.pack(">I", 9)
    )
    mem_rsv = struct.pack(">QQ", 0, 0)
    off_mem_rsv = 40
    off_struct = off_mem_rsv + len(mem_rsv)
    off_strings = off_struct + len(dt_struct)
    totalsize = off_strings + len(strings)
    hdr = struct.pack(
        ">10I",
        bootimg.FDT_MAGIC,
        totalsize,
        off_struct,
        off_strings,
        off_mem_rsv,
        17,
        16,
        0,
        len(strings),
        len(dt_struct),
    )
    return hdr + mem_rsv + dt_struct + strings


def make_fake_arm64_image(image_size=0x01200000, ikconfig_bytes=None):
    """Construct a minimal arm64 Image header (ARM\\x64 magic at offset 56) + optional IKCONFIG."""
    hdr = bytearray(64)
    struct.pack_into("<Q", hdr, 16, image_size)
    hdr[56:60] = bootimg.ARM64_IMAGE_MAGIC
    payload = bytes(hdr) + b"\x00" * 128
    if ikconfig_bytes is not None:
        payload += b"IKCFG_ST" + gzip.compress(ikconfig_bytes, mtime=0) + b"IKCFG_ED"
    return payload


def make_fake_arm32_zimage(ikconfig_bytes=None):
    """Construct a minimal ARM32 zImage (0x016f2818 at 0x24, start=0, end=len) + optional piggy."""
    piggy = b"arm32-vmlinux-body"
    if ikconfig_bytes is not None:
        inner = b"head" + b"IKCFG_ST" + gzip.compress(ikconfig_bytes, mtime=0) + b"IKCFG_ED"
        piggy += gzip.compress(inner, mtime=0)
    total = 0x40 + len(piggy)
    hdr = bytearray(0x40)
    struct.pack_into("<III", hdr, 0x24, bootimg.ARM32_ZIMAGE_MAGIC, 0, total)
    return bytes(hdr) + piggy


def build_compliant_config_text(baseline):
    """Synthesize a .config satisfying every required_enabled/values/disabled/exceptions entry."""
    lines = []
    for sym, val in sorted(baseline.get("required_enabled", {}).items()):
        v = val[0] if isinstance(val, (list, tuple)) else val
        lines.append("%s=%s" % (sym, v))
    for sym, val in sorted(baseline.get("required_values", {}).items()):
        lines.append("%s=%s" % (sym, val))
    for sym in sorted(baseline.get("required_disabled", [])):
        lines.append("# %s is not set" % sym)
    for sym, exc in sorted(baseline.get("documented_exceptions", {}).items()):
        actual = exc.get("actual", "n")
        if actual == "n":
            lines.append("# %s is not set" % sym)
        else:
            lines.append("%s=%s" % (sym, actual))
    return "\n".join(lines) + "\n"


class ShellSyntaxTests(unittest.TestCase):
    def test_shell_scripts_parse_cleanly(self):
        scripts = [
            os.path.join(MAINLINE, "base.sh"),
            VERIFY_REBUILD,
            MT7668_BUILD,
            os.path.join(ATHENA_K, "build.sh"),
        ]
        for path in scripts:
            with self.subTest(script=os.path.relpath(path, REPO)):
                res = subprocess.run(["bash", "-n", path], capture_output=True, text=True)
                self.assertEqual(res.returncode, 0, res.stderr)


class BootImgAndCheckSourceTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="t5-m0-boot-")
        self.addCleanup(shutil.rmtree, self.tmp)

    def _write_fw(self):
        fwdir = os.path.join(self.tmp, "fw")
        files = ["mediatek/mt7663pr2h.bin", "mediatek/WIFI_RAM_CODE_MT7663.bin"]
        for rel in files:
            full = os.path.join(fwdir, rel)
            os.makedirs(os.path.dirname(full), exist_ok=True)
            with open(full, "wb") as f:
                f.write(("payload:" + rel).encode("ascii"))
        return fwdir, files

    def test_fw_cpio_is_deterministic(self):
        fwdir, files = self._write_fw()
        gz1, len1 = bootimg.make_fw_cpio_gz(fwdir, files)
        time.sleep(0.05)
        gz2, len2 = bootimg.make_fw_cpio_gz(fwdir, list(reversed(files)))
        self.assertEqual(len1, len2)
        self.assertEqual(gz1, gz2)
        self.assertEqual(gz1[4:8], b"\x00\x00\x00\x00")

    def test_v1_arm64_plain_boot_image_and_atf_guard(self):
        fwdir, files = self._write_fw()
        ramdisk, _ = bootimg.make_fw_cpio_gz(fwdir, files)
        cfg = b"CONFIG_ARM64=y\nCONFIG_MODULES=y\n"
        k_gz = gzip.compress(make_fake_arm64_image(0x01000000, cfg), compresslevel=9, mtime=0)
        dtb = make_fake_fdt(["amazon,athena", "mediatek,mt8183"])

        addrs = dict(
            kernel_addr=0x40080000,
            ramdisk_addr=0x44000000,
            second_addr=0x40F00000,
            tags_addr=0x43F80000,
        )
        img = bootimg.pack_boot_image(
            k_gz,
            [dtb],
            ramdisk,
            header_version=1,
            cmdline="console=ttyS0,921600n8",
            atf_base=0x43000000,
            **addrs,
        )
        errs, info = bootimg.check_boot_image(
            img,
            header_version=1,
            cmdline="console=ttyS0,921600n8",
            arch="arm64",
            ramdisk_files=files,
            atf_base=0x43000000,
            compat_prefix="amazon,athena",
            **addrs,
        )
        self.assertEqual(errs, [], errs)
        self.assertEqual(len(info["dtbs"]), 1)
        self.assertEqual(check_source.embedded_config(img), cfg)

        huge_gz = gzip.compress(make_fake_arm64_image(0x03500000), compresslevel=9, mtime=0)
        with self.assertRaises(SystemExit):
            bootimg.pack_boot_image(huge_gz, [dtb], ramdisk, header_version=1, atf_base=0x43000000, **addrs)

    def test_v0_mtk_header_multi_dtb_arm64_and_arm32_zimage(self):
        ramdisk = bootimg.empty_cpio_gz()
        dtb1 = make_fake_fdt(["amzn,donut-pvt", "mediatek,mt8516"])
        dtb2 = make_fake_fdt(["amzn,donut-dvt", "mediatek,mt8516"])
        addrs = dict(
            kernel_addr=0x40080000,
            ramdisk_addr=0x44000000,
            second_addr=0x40F00000,
            tags_addr=0x4E000000,
        )

        cfg64 = b"CONFIG_ARM64=y\nCONFIG_ARCH_MEDIATEK=y\n"
        k64_gz = gzip.compress(make_fake_arm64_image(0x01200000, cfg64), compresslevel=9, mtime=0)
        img64 = bootimg.pack_boot_image(
            k64_gz,
            [dtb1, dtb2],
            ramdisk,
            header_version=0,
            cmdline="bootopt=64S3,32N2,64N2",
            mtk_kernel_hdr=True,
            atf_base=0x43000000,
            **addrs,
        )
        errs64, info64 = bootimg.check_boot_image(
            img64,
            header_version=0,
            cmdline="bootopt=64S3,32N2,64N2",
            arch="arm64",
            mtk_kernel_hdr=True,
            allow_empty_ramdisk=True,
            atf_base=0x43000000,
            compat_prefix="amzn,donut-",
            **addrs,
        )
        self.assertEqual(errs64, [], errs64)
        self.assertEqual(len(info64["dtbs"]), 2)
        self.assertEqual(check_source.embedded_config(img64), cfg64)

        cfg32 = b"CONFIG_ARM=y\nCONFIG_ARCH_MEDIATEK=y\n"
        zimg = make_fake_arm32_zimage(cfg32)
        dtb_rook = make_fake_fdt(["amzn,rook-pvt", "mediatek,mt8163"])
        img32 = bootimg.pack_boot_image(
            zimg,
            [dtb_rook],
            ramdisk,
            header_version=0,
            cmdline="console=ttyMT0,921600n1",
            mtk_kernel_hdr=True,
            **addrs,
        )
        errs32, info32 = bootimg.check_boot_image(
            img32,
            header_version=0,
            cmdline="console=ttyMT0,921600n1",
            arch="arm",
            mtk_kernel_hdr=True,
            allow_empty_ramdisk=True,
            compat_prefix="amzn,rook-",
            **addrs,
        )
        self.assertEqual(errs32, [], errs32)
        self.assertEqual(len(info32["dtbs"]), 1)
        self.assertEqual(check_source.embedded_config(img32), cfg32)

    def test_check_source_tarball_valid_and_invalid(self):
        bl = check_hardening.load_baseline()
        cfg = build_compliant_config_text(bl).encode("utf-8")
        ramdisk = bootimg.empty_cpio_gz()
        dtb = make_fake_fdt(["amzn,donut-pvt"])
        img = bootimg.pack_boot_image(
            gzip.compress(make_fake_arm64_image(0x01000000, cfg), mtime=0),
            [dtb],
            ramdisk,
            header_version=0,
            mtk_kernel_hdr=True,
            kernel_addr=0x40080000,
            ramdisk_addr=0x44000000,
            second_addr=0x40F00000,
            tags_addr=0x4E000000,
        )

        tar_ok = os.path.join(self.tmp, "linux-6.18.56-techo5-donut-source.tar.xz")
        top = "linux-6.18.56-techo5-donut"
        files = {
            f"{top}/Makefile": b"VERSION = 6\nPATCHLEVEL = 18\nSUBLEVEL = 56\nEXTRAVERSION =\n",
            f"{top}/techo5-donut.config": cfg,
            f"{top}/drivers/bluetooth/btmtksdio.c": b"/* marker: bdaddr */\n",
            f"{top}/arch/arm64/boot/dts/mediatek/mt8516-donut.dts": b"/dts-v1/;\n",
        }
        with tarfile.open(tar_ok, "w:xz") as tf:
            for name, body in sorted(files.items()):
                ti = tarfile.TarInfo(name)
                ti.size = len(body)
                ti.mode = 0o644
                ti.uid = ti.gid = 0
                ti.mtime = 1767225600
                tf.addfile(ti, io.BytesIO(body))

        report_out = os.path.join(self.tmp, "hardening-report-donut.txt")
        errs, kver = check_source.check_source_tarball(
            tar_ok,
            img,
            board_tag="donut",
            markers={"drivers/bluetooth/btmtksdio.c": [b"marker: bdaddr"]},
            ours=["arch/arm64/boot/dts/mediatek/mt8516-donut.dts"],
            config=cfg,
            require_ikconfig=True,
            baseline=bl,
            report_path=report_out,
        )
        self.assertEqual(errs, [], errs)
        self.assertEqual(kver, "6.18.56")
        self.assertTrue(os.path.isfile(report_out))
        with open(report_out, encoding="utf-8") as rf:
            self.assertIn("status: PASS", rf.read())

        # Dirty tarball with a leftover .o file, world-writable proc node, and regressed hardening must fail.
        tar_bad = os.path.join(self.tmp, "bad-source.tar.xz")
        bad_cfg = cfg.replace(b"CONFIG_STACKPROTECTOR_STRONG=y", b"# CONFIG_STACKPROTECTOR_STRONG is not set")
        bad_files = dict(files)
        bad_files[f"{top}/init/main.o"] = b"ELF"
        bad_files[f"{top}/techo5-donut.config"] = bad_cfg
        bad_files[f"{top}/drivers/bluetooth/btmtksdio.c"] = (
            b"/* marker: bdaddr */\nproc_create(\"leak\", 0666, NULL, &ops);\n"
        )
        with tarfile.open(tar_bad, "w:xz") as tf:
            for name, body in sorted(bad_files.items()):
                ti = tarfile.TarInfo(name)
                ti.size = len(body)
                ti.mode = 0o644
                ti.uid = ti.gid = 0
                ti.mtime = 1767225600
                tf.addfile(ti, io.BytesIO(body))

        errs_bad, _ = check_source.check_source_tarball(
            tar_bad,
            img,
            board_tag="donut",
            markers={"drivers/bluetooth/btmtksdio.c": [b"marker: bdaddr"]},
            ours=["arch/arm64/boot/dts/mediatek/mt8516-donut.dts"],
            require_ikconfig=True,
            baseline=bl,
        )
        self.assertTrue(any("build output:" in e for e in errs_bad), errs_bad)
        self.assertTrue(any("not the configuration the boot image's kernel was built with" in e for e in errs_bad), errs_bad)
        self.assertTrue(any("hardening regression: CONFIG_STACKPROTECTOR_STRONG" in e for e in errs_bad), errs_bad)
        self.assertTrue(any("world-writable node:" in e for e in errs_bad), errs_bad)


class HardeningAndEmmcBaselineTests(unittest.TestCase):
    def setUp(self):
        self.baseline = check_hardening.load_baseline()
        with open(os.path.join(MAINLINE, "README.md"), encoding="utf-8") as f:
            self.readme = f.read()

    def test_common_baseline_passes_and_emits_report(self):
        cfg_txt = build_compliant_config_text(self.baseline)
        # Build a synthetic upstream hardening.config matching baseline + documented_exceptions
        up_lines = [
            "CONFIG_BUG=y",
            "CONFIG_STRICT_KERNEL_RWX=y",
            "CONFIG_STRICT_MODULE_RWX=y",
            "CONFIG_STACKPROTECTOR_STRONG=y",
            "CONFIG_FORTIFY_SOURCE=y",
            "CONFIG_HARDENED_USERCOPY=y",
            "CONFIG_CFI=y",
            "CONFIG_KSTACK_ERASE=y",
            "CONFIG_RESET_ATTACK_MITIGATION=y",
            "CONFIG_EFI_DISABLE_PCI_DMA=y",
            "CONFIG_RANDOMIZE_MEMORY=y",
            "# CONFIG_PROC_KCORE is not set",
        ]
        errs, report = check_hardening.check_config(
            cfg_txt,
            self.baseline,
            upstream_hardening_text="\n".join(up_lines) + "\n",
            readme_text=self.readme,
        )
        self.assertEqual(errs, [], errs)
        self.assertIn("status: PASS", report)
        self.assertIn("PASS      CONFIG_IKCONFIG_PROC", report)
        self.assertIn("PASS      CONFIG_ZRAM_WRITEBACK", report)
        self.assertIn("PASS      CONFIG_PSTORE_BLK", report)
        self.assertIn("EXCEPTION CONFIG_CFI", report)

    def test_regression_detection_for_security_and_emmc_options(self):
        base_cfg = build_compliant_config_text(self.baseline)

        must_be_on = [
            "CONFIG_IKCONFIG_PROC",
            "CONFIG_STACKPROTECTOR_STRONG",
            "CONFIG_FORTIFY_SOURCE",
            "CONFIG_HARDENED_USERCOPY",
            "CONFIG_STRICT_KERNEL_RWX",
            "CONFIG_STRICT_MODULE_RWX",
            "CONFIG_INIT_ON_ALLOC_DEFAULT_ON",
            "CONFIG_SLAB_FREELIST_RANDOM",
            "CONFIG_SLAB_FREELIST_HARDENED",
            "CONFIG_RANDOMIZE_BASE",
            "CONFIG_STRICT_DEVMEM",
            "CONFIG_SECURITY_DMESG_RESTRICT",
            "CONFIG_BPF_UNPRIV_DEFAULT_OFF",
            "CONFIG_EXT4_FS",
            "CONFIG_TMPFS",
            "CONFIG_ZRAM",
            "CONFIG_MMC_BLOCK",
        ]
        for sym in must_be_on:
            with self.subTest(regressed_off=sym):
                mutated = base_cfg.replace(f"{sym}=y", f"# {sym} is not set")
                errs, rep = check_hardening.check_config(mutated, self.baseline)
                self.assertTrue(any(sym in e for e in errs), (sym, errs))
                self.assertIn("status: FAIL", rep)

        must_be_off = [
            "CONFIG_DEBUG_FS",
            "CONFIG_USERFAULTFD",
            "CONFIG_LEGACY_TIOCSTI",
            "CONFIG_KGDB",
            "CONFIG_KEXEC",
            "CONFIG_PROC_KCORE",
            "CONFIG_DEVKMEM",
            "CONFIG_ZRAM_WRITEBACK",
            "CONFIG_PSTORE_BLK",
        ]
        for sym in must_be_off:
            with self.subTest(regressed_on=sym):
                mutated = base_cfg.replace(f"# {sym} is not set", f"{sym}=y")
                errs, rep = check_hardening.check_config(mutated, self.baseline)
                self.assertTrue(any(sym in e for e in errs), (sym, errs))
                self.assertIn("status: FAIL", rep)

        # Undocumented upstream hardening.config option turned off must fail.
        errs_up, _ = check_hardening.check_config(
            base_cfg,
            self.baseline,
            upstream_hardening_text="CONFIG_BRAND_NEW_HARDENING=y\n",
        )
        self.assertTrue(any("CONFIG_BRAND_NEW_HARDENING" in e for e in errs_up), errs_up)

        # Documented exception missing from README must fail.
        errs_rm, _ = check_hardening.check_config(
            base_cfg,
            self.baseline,
            readme_text="README missing exception names\n",
        )
        self.assertTrue(any("not documented in README" in e for e in errs_rm), errs_rm)

    def test_world_writable_node_scanner(self):
        bad_samples = [
            ('proc_create("dbg", 0666, dir, &fops);', "0666"),
            ('debugfs_create_file("x", 0777, d, NULL, &fops);', "0777"),
            ("static DEVICE_ATTR(foo, S_IRUGO | S_IWOTH, show, store);", "S_IWOTH"),
            ("module_param_named(bar, g_bar, int, 0662);", "0662"),
        ]
        for code, needle in bad_samples:
            with self.subTest(bad=needle):
                errs = check_hardening.scan_world_writable_text("sample.c", code)
                self.assertTrue(any(needle in e for e in errs), (code, errs))

        good_samples = [
            'proc_create("cfg", 0600, dir, &fops);',
            "static DEVICE_ATTR(temp, 0444, show, NULL);",
            "module_param_named(sta, gprifnamesta, charp, 0);",
            '/* proc_create("commented_out", 0666, dir, &fops); */',
        ]
        for code in good_samples:
            with self.subTest(good=code):
                self.assertEqual(check_hardening.scan_world_writable_text("good.c", code), [])

        # Scan real Stage M0 patch directories in the repository.
        repo_errs = check_hardening.scan_world_writable_dir(os.path.join(MT7668_DIR, "patches"))
        repo_errs += check_hardening.scan_world_writable_dir(os.path.join(MAINLINE, "patches"))
        self.assertEqual(repo_errs, [], repo_errs)


class VerifySourceRebuildTests(unittest.TestCase):
    def test_tarball_only_rebuild_script_pass_and_mismatch_detection(self):
        with tempfile.TemporaryDirectory(prefix="t5-rebuild-") as tmp:
            fakebin = os.path.join(tmp, "fakebin")
            os.makedirs(fakebin)
            fake_make = os.path.join(fakebin, "make")
            with open(fake_make, "w", encoding="utf-8") as f:
                f.write(
                    "#!/bin/bash\n"
                    "set -e\n"
                    "for arg in \"$@\"; do\n"
                    "  case \"$arg\" in\n"
                    "    olddefconfig) ;;\n"
                    "    Image.gz)\n"
                    "      mkdir -p arch/arm64/boot\n"
                    "      printf 'KERNEL:%s\\n' \"${FAKE_SALT:-clean}\" > arch/arm64/boot/Image.gz\n"
                    "      ;;\n"
                    "    mediatek/test.dtb)\n"
                    "      mkdir -p arch/arm64/boot/dts/mediatek\n"
                    "      printf 'DTB:clean\\n' > arch/arm64/boot/dts/mediatek/test.dtb\n"
                    "      ;;\n"
                    "  esac\n"
                    "done\n"
                )
            os.chmod(fake_make, 0o755)
            for tool in ("aarch64-linux-gnu-gcc", "arm-linux-gnueabihf-gcc"):
                p = os.path.join(fakebin, tool)
                with open(p, "w", encoding="utf-8") as f:
                    f.write("#!/bin/sh\nexit 0\n")
                os.chmod(p, 0o755)

            top = "linux-6.18.56-techo5-test"
            srctar = os.path.join(tmp, top + "-source.tar.xz")
            cfg_bytes = b"CONFIG_ARM64=y\nCONFIG_IKCONFIG=y\n"
            with tarfile.open(srctar, "w:xz") as tf:
                for rel, body in (
                    ("Makefile", b"VERSION = 6\nPATCHLEVEL = 18\nSUBLEVEL = 56\n"),
                    ("techo5-test.config", cfg_bytes),
                ):
                    ti = tarfile.TarInfo(f"{top}/{rel}")
                    ti.size = len(body)
                    ti.mode = 0o644
                    ti.uid = ti.gid = 0
                    ti.mtime = 1767225600
                    tf.addfile(ti, io.BytesIO(body))

            outdir = os.path.join(tmp, "out")
            os.makedirs(outdir)
            with open(os.path.join(outdir, "kernel.config"), "wb") as f:
                f.write(cfg_bytes)
            with open(os.path.join(outdir, "Image.gz"), "wb") as f:
                f.write(b"KERNEL:clean\n")
            with open(os.path.join(outdir, "test.dtb"), "wb") as f:
                f.write(b"DTB:clean\n")

            env = dict(os.environ, PATH=fakebin + os.pathsep + os.environ["PATH"], TMPDIR=tmp)
            cmd = [
                "bash",
                VERIFY_REBUILD,
                "--source", srctar,
                "--out-dir", outdir,
                "--board-tag", "test",
                "--arch", "arm64",
                "--kimage", "arch/arm64/boot/Image.gz:Image.gz",
                "--dtb", "arch/arm64/boot/dts/mediatek/test.dtb:test.dtb",
            ]
            res_ok = subprocess.run(cmd, env=env, capture_output=True, text=True)
            self.assertEqual(res_ok.returncode, 0, res_ok.stdout + res_ok.stderr)
            self.assertIn("matched SHA-256 byte-for-byte", res_ok.stdout)

            # A 1-byte difference in the rebuilt kernel image must fail immediately.
            env_bad = dict(env, FAKE_SALT="tampered")
            res_bad = subprocess.run(cmd, env=env_bad, capture_output=True, text=True)
            self.assertNotEqual(res_bad.returncode, 0)
            self.assertIn("SHA-256 mismatch on tarball-only rebuild for Image.gz", res_bad.stderr)


class Mt7663SharedPatchTests(unittest.TestCase):
    def test_all_four_mt7663_patches_are_idempotent(self):
        with tempfile.TemporaryDirectory(prefix="t5-mt7663-") as tmp:
            bt_dir = os.path.join(tmp, "drivers", "bluetooth")
            wf_dir = os.path.join(tmp, "drivers", "net", "wireless", "mediatek", "mt76", "mt7615")
            os.makedirs(bt_dir)
            os.makedirs(wf_dir)

            bt_path = os.path.join(bt_dir, "btmtksdio.c")
            with open(bt_path, "w", encoding="utf-8") as f:
                f.write(
                    "\t/* When someone waits for the WMT event, the skb is being cloned\n"
                    "\t * and being processed the events from there then.\n"
                    "\t */\n"
                    "\tif (test_bit(BTMTKSDIO_TX_WAIT_VND_EVT, &bdev->tx_state)) {\n"
                    "\t}\n"
                    "\tdefault:\n"
                    "\t\treturn -ENODEV;\n"
                    "\t}\n\n"
                    "\trettime = ktime_get();\n"
                    "module_sdio_driver(btmtksdio_driver);\n"
                )

            sdio_path = os.path.join(wf_dir, "sdio.c")
            with open(sdio_path, "w", encoding="utf-8") as f:
                f.write(
                    "#include <linux/kernel.h>\n"
                    "#include <linux/iopoll.h>\n"
                    "#include <linux/module.h>\n\n"
                    "module_sdio_driver(mt7663s_driver);\n"
                )

            patch_mt7663.apply_all(tmp)
            with open(bt_path, encoding="utf-8") as f:
                bt_after_1 = f.read()
            with open(sdio_path, encoding="utf-8") as f:
                sdio_after_1 = f.read()

            self.assertIn("athena: keep public address", bt_after_1)
            self.assertIn("athena: P-192 link keys", bt_after_1)
            self.assertIn("athena: register late", bt_after_1)
            self.assertIn("athena: hold firmware", sdio_after_1)

            for wrapper in (
                "patch-btmtksdio-bdaddr.py",
                "patch-btmtksdio-p192.py",
                "patch-btmtksdio-late-register.py",
                "patch-mt7663s-firmware-hold.py",
            ):
                res = subprocess.run(
                    [sys.executable, "-B", os.path.join(ATHENA_K, "patches", wrapper), tmp],
                    capture_output=True,
                    text=True,
                )
                self.assertEqual(res.returncode, 0, res.stderr)

            with open(bt_path, encoding="utf-8") as f:
                self.assertEqual(f.read(), bt_after_1)
            with open(sdio_path, encoding="utf-8") as f:
                self.assertEqual(f.read(), sdio_after_1)


class Mt7668SecurityPatchProofTests(unittest.TestCase):
    def test_patch_0004_enforces_cap_net_admin_bounds_ubsan_and_no_vfs_writes(self):
        p4 = os.path.join(
            MT7668_DIR,
            "patches",
            "0004-wifi-mt7668-harden-ioctl-ie-bounds-and-disable-vfs-writes.patch",
        )
        self.assertTrue(os.path.isfile(p4), p4)
        with open(p4, encoding="utf-8") as f:
            diff = f.read()

        # 1. CAP_NET_ADMIN guards on wlanDoIOCTL, p2pDoIOCTL, priv_support_driver_cmd, android_private_support_driver_cmd
        self.assertGreaterEqual(diff.count("+	if (!capable(CAP_NET_ADMIN))"), 4)
        # 2. User buffer clamping and non-truncating NUL termination in priv_support_driver_cmd
        self.assertIn("+	char buf[PRIV_CMD_SIZE + 1];", diff)
        self.assertIn("+	if (i4TotalLen > PRIV_CMD_SIZE)", diff)
        self.assertIn("+	if (copy_from_user(priv_cmd->buf, prReq->ifr_data, i4TotalLen))", diff)
        self.assertIn("+	priv_cmd->buf[i4TotalLen] = '\\0';", diff)
        self.assertNotIn("+	priv_cmd->buf[i4TotalLen - 1] = '\\0';", diff)
        self.assertIn("+	command = kzalloc(priv_cmd.total_len + 1, GFP_KERNEL);", diff)
        self.assertIn("+		if (copy_to_user(prReq->ifr_data, priv_cmd->buf, i4BytesWritten))", diff)
        # 3. Over-the-air SSID length clamping & RCU bounds check with function-scope stack buffer
        self.assertIn(
            "+		ucDestSsidLen = ((ucSrcSsidLen > ELEM_MAX_LEN_SSID) ? ELEM_MAX_LEN_SSID : ucSrcSsidLen);",
            diff,
        )
        self.assertIn("+	UINT_8 aucAuthSsid[ELEM_MAX_LEN_SSID];", diff)
        self.assertNotIn("static UINT_8 aucAuthSsid", diff)
        self.assertIn("+			if ((size_t)(2 + ucSsidLen) <= ies->len && ucSsidLen <= ELEM_MAX_LEN_SSID)", diff)
        # 4. WPA3-SAE 16-bit auth_data length
        self.assertIn("+\tUINT_16 ucAuthDataLen;", diff)
        # 5. Legacy [0]/[1] trailing array compatibility with CONFIG_UBSAN_BOUNDS / CONFIG_FORTIFY_SOURCE
        self.assertIn("+ccflags-y += $(call cc-option,-fstrict-flex-arrays=1)", diff)
        self.assertGreaterEqual(diff.count("+	DECLARE_FLEX_ARRAY(UINT_8, aucBuffer);"), 2)
        self.assertIn("+static inline VOID rlmDomainCopyCmdPwrLimits(", diff)
        # 6. Removal of kernel_write() from gl_kal.c and platform.c, and (UINT_32)-1 from kalCheckPath/kalTrunkPath
        self.assertGreaterEqual(diff.count("-\treturn kernel_write(") + diff.count("-\tretLen = kernel_write("), 2)
        self.assertGreaterEqual(diff.count("+\treturn (UINT_32)-1;"), 2)

    def test_patch_0005_fixes_wiphy_work_sdio_reset_bss_ref_and_vfs_read(self):
        p5 = os.path.join(
            MT7668_DIR,
            "patches",
            "0005-wifi-mt7668-fix-6.18-wiphy-lock-sdio-reset-and-refcount-races.patch",
        )
        self.assertTrue(os.path.isfile(p5), p5)
        with open(p5, encoding="utf-8") as f:
            diff = f.read()

        # Item (1) & Round-2 Item (2): cfg80211_ch_switch_notify deferred via wiphy_work_queue in both
        # gl_kal.c and p2p_func.c, guarding !wdev->connected and NULL links[0].client.current_bss under wiphy_lock
        self.assertIn("+	wiphy_work_init(&item->work, kalChSwitchWorkFn);", diff)
        self.assertIn("+	wiphy_work_queue(wiphy, &item->work);", diff)
        self.assertIn("+	kalDeferChannelSwitchNotify(prGlueInfo->prDevHandler, &chandef);", diff)
        self.assertIn("+		kalDeferChannelSwitchNotify(", diff)
        self.assertIn("+	kalFlushChannelSwitchWork(prGlueInfo);", diff)
        self.assertIn("+		return wdev->connected &&", diff)
        self.assertIn("+		       wdev->links[0].client.current_bss != NULL;", diff)

        # Items (2)-(6), (13), Round-2 Items (1), (3) & Round-5 Items (1)-(3): SDIO whole-chip reset locking,
        # device_for_each_child sibling walk, device_lock across mmc_hw_reset, schedule_work under rst_mutex +
        # post-unregister glResetUninit backstop, cold-boot RST_PROBE_FAIL retry preservation, conditional glResetDone
        self.assertIn("+		if (attach_ret <= 0) {", diff)
        self.assertIn("+	get_device(&func->dev);", diff)
        self.assertIn("+	if (device_for_each_child(&card->dev, &sib_ctx, glResetCollectSibling) != 0)", diff)
        self.assertNotIn("+		struct sdio_func *other = card->sdio_func[i];", diff)
        self.assertIn("+		mutex_lock_nested(&sib_ctx.devs[i]->mutex, i + 1);", diff)
        self.assertIn("+	device_lock(&func->dev);", diff)
        self.assertIn("+		rst_data.prSelfUnbindTask = current;", diff)
        self.assertIn("+	BOOLEAN fgWasResetting = checkResetState();", diff)
        self.assertIn("+#if !MTK_WCN_HIF_SDIO && CFG_CHIP_RESET_SUPPORT\n+\tglResetUninit();\n+#endif\n \tpfRemove();", diff)
        self.assertIn(
            " \tsdio_unregister_driver(&mtk_sdio_driver);\n"
            " #if CFG_CHIP_RESET_SUPPORT\n"
            "+\t/* Backstop: ensure no rst_work remains pending after driver unbind. */\n"
            " \tglResetUninit();\n"
            " #endif",
            diff,
        )
        self.assertIn("+	glResetSetFunc(prGlueInfo->rHifInfo.func);", diff)
        self.assertIn("+	glResetOnRemove(func);", diff)
        self.assertIn("+		glResetOnProbeFail(func, fgWasResetting);", diff)
        self.assertNotIn("+\t\tpfWlanRemove();\n+#if CFG_CHIP_RESET_SUPPORT\n+\t\tglResetOnRemove(func);", diff)
        self.assertIn("READ_ONCE(g_eLastTriggerReason) == RST_PROBE_FAIL", diff)
        self.assertIn("+#if CFG_CHIP_RESET_SUPPORT\n+\tif (fgWasResetting)\n+\t\tglResetDone();\n+#endif\n+\treturn 0;", diff)
        rst_diff_start = diff.index("--- a/os/linux/gl_rst.c\n+++ b/os/linux/gl_rst.c\n")
        rst_diff_end = diff.index("--- a/os/linux/hif/sdio/sdio.c\n", rst_diff_start)
        rst_post = "\n".join(
            ln[1:]
            for ln in diff[rst_diff_start:rst_diff_end].splitlines()
            if ln.startswith(("+", " ")) and not ln.startswith("+++ ")
        )
        # Round-5 Item (2) ordering proof in glResetWork: device_release_driver -> re-take device_lock(&func->dev) ->
        # re-check valid/unbound/shared -> mmc_hw_reset under device_lock -> device_unlock(&func->dev) -> device_attach
        rst_anchor = rst_post.index("static void glResetWork(struct work_struct *work)\n{")
        rst_body = rst_post[rst_anchor : rst_post.index("BOOLEAN checkResetState(void)", rst_anchor)]
        r_rel = rst_body.index("device_release_driver(&func->dev);")
        r_relock = rst_body.index("device_lock(&func->dev);", r_rel)
        r_recheck = rst_body.index("if (!valid || func->dev.driver != NULL || shared) {", r_relock)
        r_hw = rst_body.index("ret = mmc_hw_reset(card);", r_recheck)
        r_unlock = rst_body.index("device_unlock(&func->dev);", r_hw)
        r_attach = rst_body.index("attach_ret = device_attach(&func->dev);", r_unlock)
        self.assertLess(r_rel, r_relock)
        self.assertLess(r_relock, r_recheck)
        self.assertLess(r_recheck, r_hw)
        self.assertLess(r_hw, r_unlock)
        self.assertLess(r_unlock, r_attach)
        # Round-5 Item (3): all 3 schedule_work(&rst_work) calls in gl_rst.c occur while holding rst_data.rst_mutex
        sched_positions = []
        pos = 0
        while True:
            idx = rst_post.find("schedule_work(&rst_work);", pos)
            if idx < 0:
                break
            sched_positions.append(idx)
            pos = idx + 1
        self.assertEqual(len(sched_positions), 3, sched_positions)
        for idx in sched_positions:
            next_unlock = rst_post.find("mutex_unlock(&rst_data.rst_mutex);", idx)
            next_lock = rst_post.find("mutex_lock(&rst_data.rst_mutex);", idx)
            self.assertNotEqual(next_unlock, -1)
            self.assertTrue(next_lock == -1 or next_unlock < next_lock, rst_post[idx : idx + 200])
        # Round-5 Item (4): comment in kalIndicateStatusAndComplete explaining why bss clear needs no wiphy_lock
        self.assertIn("+					 * Clearing prConnSettings->bss here needs no wiphy_lock:", diff)
        # Round-6 Items (1)-(2): generation counter u4RstGen checked under device_lock before device_release_driver,
        # before mmc_hw_reset, and before out_clear touches g_fgIsResetting / fgRetryProbe.
        self.assertIn("+\tUINT_32 u4RstGen;", diff)
        self.assertGreaterEqual(rst_body.count("rst_data.u4RstGen == my_gen"), 4)

        # Item (12): mtk_cfg80211_assoc puts & clears prConnSettings->bss on all early error exits
        self.assertIn("+mtk_cfg80211_assoc_put_bss(", diff)
        self.assertGreaterEqual(diff.count("mtk_cfg80211_assoc_put_bss(wiphy, prConnSettings, req->bss);"), 7)

        # Older items & Round-2 Item (4): negative ssize_t handling in kalFileRead/kalReadToFile,
        # dev_hold/dev_put on wdev_lock_workq, no g_u4HaltFlag pFrameBuf leak in kalWDevLockThread,
        # and teardown cfg80211_assoc_failure unholding core's bss ref+hold.
        self.assertIn("+	return (n < 0) ? 0 : (UINT_32)n;", diff)
        self.assertIn("+\tdev_hold(pDev);\n \tpParamWDevLock->pDev = pDev;", diff)
        self.assertIn("+				dev_put(prParamWDevLock->pDev);", diff)
        self.assertNotIn("+	if (!prGlueInfo || !pDev || g_u4HaltFlag)", diff)
        self.assertIn("+		if (pFrameBuf)", diff)
        self.assertIn("+						cfg80211_assoc_failure(prParamWDevLock->pDev, &rFailData);", diff)

        # Round-3 ordering proof in wlanRemove (gl_init.c): wiphy_lock MUST precede reading/clearing
        # rConnSettings.bss, reg_state check, cfg80211_assoc_failure, and cfg80211_put_bss, all before
        # wiphy_unlock; and mtk_cfg80211_assoc must reject post-halt assocs before cfg80211_ref_bss.
        self.assertIn("+	if (!prGlueInfo || !prGlueInfo->prAdapter || g_u4HaltFlag ||", diff)
        self.assertIn("+	    !test_bit(GLUE_FLAG_ADAPT_RDY_BIT, &prGlueInfo->ulFlag))", diff)
        remove_anchor = diff.index("+\tkalFlushChannelSwitchWork(prGlueInfo);")
        remove_hunk = diff[remove_anchor : remove_anchor + 1400]
        i_lock = remove_hunk.index("wiphy_lock(prWiphy);")
        i_read = remove_hunk.index("prPendingBss = prAdapter->rWifiVar.rConnSettings.bss;")
        i_clear = remove_hunk.index("prAdapter->rWifiVar.rConnSettings.bss = NULL;")
        i_reg = remove_hunk.index("prDev->reg_state == NETREG_REGISTERED")
        i_fail = remove_hunk.index("cfg80211_assoc_failure(prDev, &rFailData);")
        i_put = remove_hunk.index("cfg80211_put_bss(prWiphy, prPendingBss);")
        i_unlock = remove_hunk.index("wiphy_unlock(prWiphy);")
        self.assertLess(i_lock, i_read)
        self.assertLess(i_read, i_clear)
        self.assertLess(i_clear, i_reg)
        self.assertLess(i_reg, i_fail)
        self.assertLess(i_fail, i_put)
        self.assertLess(i_put, i_unlock)

    def _extract_file_patch(self, patch_text, rel_path):
        marker = f"--- a/{rel_path}\n+++ b/{rel_path}\n"
        start = patch_text.index(marker)
        next_file = patch_text.find("\n--- ", start + len(marker))
        if next_file < 0:
            return patch_text[start:]
        return patch_text[start : next_file + 1]

    def test_gl_rst_generation_stale_work_and_window_probe_fail(self):
        """Compile post-0005 gl_rst.c against minimal kernel stubs and verify:
        1. A stale glResetWork running after sysfs unbind+rebind does nothing.
        2. A second RST_PROBE_FAIL in the unlock window keeps g_fgIsResetting
           (stale out_clear does not clear it) and executes on the new work.
        """
        cc = shutil.which("cc") or shutil.which("gcc")
        if not cc:
            self.skipTest("no host C compiler available")

        p2_path = os.path.join(
            MT7668_DIR,
            "patches",
            "0002-wifi-mt7668-port-sdio-driver-to-mainline-linux-6.18.patch",
        )
        p5_path = os.path.join(
            MT7668_DIR,
            "patches",
            "0005-wifi-mt7668-fix-6.18-wiphy-lock-sdio-reset-and-refcount-races.patch",
        )
        with open(p2_path, encoding="utf-8") as f:
            p2_txt = f.read()
        with open(p5_path, encoding="utf-8") as f:
            p5_txt = f.read()

        # Reconstruct post-0002 os/linux/gl_rst.c from 0002's two hunks + 6 unchanged enum lines.
        p2_rst = self._extract_file_patch(p2_txt, "os/linux/gl_rst.c")
        hunks = p2_rst.split("\n@@ ")[1:]
        self.assertEqual(len(hunks), 2)
        h1_lines = [
            ln[1:]
            for ln in hunks[0].splitlines()[1:]
            if ln.startswith(("+", " "))
        ]
        h2_lines = [
            ln[1:]
            for ln in hunks[1].splitlines()[1:]
            if ln.startswith(("+", " "))
        ]
        mid_enum = [
            '\t"RST_FW_ASSERT",',
            '\t"RST_BT_TRIGGER",',
            '\t"RST_OID_TIMEOUT",',
            '\t"RST_CMD_TRIGGER",',
            '\t"RST_CR_ACCESS_FAIL",',
            '\t"RST_HIF_FAIL",',
        ]
        post_0002_rst_c = "\n".join(h1_lines + mid_enum + h2_lines) + "\n"

        # Construct post-0002 os/linux/include/gl_rst.h at matching line numbers so 0005 applies with --fuzz=0.
        hdr_lines = ["/* stub header padding */"] * 72 + [
            '#ifndef _GL_RST_H',
            '#define _GL_RST_H',
            '#include "gl_typedef.h"',
            '#include <linux/mutex.h>',
            '',
            'struct sdio_func;',
        ]
        hdr_lines += ["/* pad */"] * (86 - len(hdr_lines))
        hdr_lines += [
            'struct rst_struct {',
            '\tstruct sdio_func *func;',
            '\tstruct mutex rst_mutex;',
            '\tint entry_conut;',
            '};',
            '',
            '/*******************************************************************************',
            ' * PUBLIC DATA',
            ' ******************************************************************************/',
            'extern struct rst_struct rst_data;',
            'enum _ENUM_CHIP_RESET_REASON_TYPE_T {',
            '\tRST_PROCESS_ABNORMAL_INT = 1,',
            '\tRST_DRV_OWN_FAIL,',
            '\tRST_FW_ASSERT,',
            '\tRST_BT_TRIGGER,',
            '\tRST_OID_TIMEOUT,',
            '\tRST_CMD_TRIGGER,',
            '\tRST_CR_ACCESS_FAIL,',
            '\tRST_HIF_FAIL,',
            '\tRST_PROBE_FAIL,',
            '\tRST_REASON_MAX',
            '};',
        ]
        hdr_lines += ["/* pad */"] * (135 - len(hdr_lines))
        hdr_lines += [
            '#if CFG_CHIP_RESET_SUPPORT',
            'BOOLEAN checkResetState(void);',
            'VOID glResetTrigger(P_ADAPTER_T prAdapter, const UINT_8 *pucFile, UINT_32 u4Line);',
            'VOID glGetRstReason(enum _ENUM_CHIP_RESET_REASON_TYPE_T eReason);',
            'VOID glResetDone(void);',
            'VOID glResetUninit(void);',
            '',
            'extern enum _ENUM_CHIP_RESET_REASON_TYPE_T eResetReason;',
            'extern uint64_t u8ResetTime;',
            '#endif',
            'BOOLEAN kalIsResetting(VOID);',
            '#endif',
        ]
        post_0002_rst_h = "\n".join(hdr_lines) + "\n"

        tmp = tempfile.mkdtemp(prefix="t5-gl-rst-sim-")
        self.addCleanup(shutil.rmtree, tmp)
        os.makedirs(os.path.join(tmp, "os", "linux", "include"), exist_ok=True)
        for sub in ("linux/mmc", "linux/sched"):
            os.makedirs(os.path.join(tmp, "stubs", sub), exist_ok=True)

        with open(os.path.join(tmp, "os", "linux", "gl_rst.c"), "w", encoding="utf-8") as f:
            f.write(post_0002_rst_c)
        with open(os.path.join(tmp, "os", "linux", "include", "gl_rst.h"), "w", encoding="utf-8") as f:
            f.write(post_0002_rst_h)

        sub_patch = (
            self._extract_file_patch(p5_txt, "os/linux/gl_rst.c")
            + self._extract_file_patch(p5_txt, "os/linux/include/gl_rst.h")
        )
        sub_patch_path = os.path.join(tmp, "rst_0005.patch")
        with open(sub_patch_path, "w", encoding="utf-8") as f:
            f.write(sub_patch)
        res = subprocess.run(
            ["patch", "-d", tmp, "-p1", "--forward", "--batch", "--fuzz=0", "-i", sub_patch_path],
            capture_output=True,
            text=True,
        )
        self.assertEqual(res.returncode, 0, res.stdout + res.stderr)

        stubs = {
            "os/linux/include/gl_typedef.h": """#ifndef _GL_TYPEDEF_H
#define _GL_TYPEDEF_H
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
typedef void VOID;
typedef unsigned char BOOLEAN;
typedef uint8_t UINT_8;
typedef uint32_t UINT_32;
typedef void *P_ADAPTER_T;
#define TRUE 1
#define FALSE 0
#endif
""",
            "os/linux/include/precomp.h": '#ifndef _PRECOMP_H\n#define _PRECOMP_H\n#include "gl_os.h"\n#include "gl_rst.h"\n#endif\n',
            "os/linux/include/gl_os.h": """#ifndef _GL_OS_H
#define _GL_OS_H
#include "gl_typedef.h"
#include <stdio.h>
#include <linux/mutex.h>
#include <linux/device.h>
#define DBGLOG(_mod, _lvl, _fmt, ...) do { if (0) printf(_fmt, ##__VA_ARGS__); } while (0)
#define READ_ONCE(x) (*(const volatile __typeof__(x) *)&(x))
#define WRITE_ONCE(x, val) do { *(volatile __typeof__(x) *)&(x) = (val); } while (0)
#define ARRAY_SIZE(a) (sizeof(a) / sizeof((a)[0]))
#define SDIO_MAX_FUNCS 7
#define ENOSPC 28
struct work_struct {
    void (*fn)(struct work_struct *work);
    int pending;
};
#define DECLARE_WORK(n, f) struct work_struct n = { .fn = (f), .pending = 0 }
bool schedule_work(struct work_struct *work);
bool cancel_work(struct work_struct *work);
bool cancel_work_sync(struct work_struct *work);
void kalMsleep(unsigned int ms);
#endif
""",
            "stubs/linux/mutex.h": """#ifndef _STUB_MUTEX_H
#define _STUB_MUTEX_H
struct mutex { int locked; };
#define __MUTEX_INITIALIZER(name) { 0 }
static inline void mutex_lock(struct mutex *m) { m->locked++; }
static inline void mutex_lock_nested(struct mutex *m, unsigned int sub) { (void)sub; m->locked++; }
static inline void mutex_unlock(struct mutex *m) { m->locked--; }
#endif
""",
            "stubs/linux/device.h": """#ifndef _STUB_DEVICE_H
#define _STUB_DEVICE_H
#include <stdbool.h>
#include <linux/mutex.h>
struct bus_type { int dummy; };
struct device_driver { const char *name; };
struct device {
    struct mutex mutex;
    struct bus_type *bus;
    struct device_driver *driver;
    int refcnt;
    bool registered;
};
static inline struct device *get_device(struct device *d) { if (d) d->refcnt++; return d; }
static inline void put_device(struct device *d) { if (d) d->refcnt--; }
static inline void device_lock(struct device *d) { mutex_lock(&d->mutex); }
static inline void device_unlock(struct device *d) { mutex_unlock(&d->mutex); }
static inline bool device_is_registered(struct device *d) { return d && d->registered; }
int device_for_each_child(struct device *parent, void *data, int (*fn)(struct device *, void *));
void device_release_driver(struct device *d);
int device_attach(struct device *d);
#endif
""",
            "stubs/linux/mmc/card.h": """#ifndef _STUB_MMC_CARD_H
#define _STUB_MMC_CARD_H
#include <linux/device.h>
typedef struct { int v; } atomic_t;
static inline int atomic_read(const atomic_t *a) { return a->v; }
struct mmc_card {
    struct device dev;
    atomic_t sdio_funcs_probed;
};
#endif
""",
            "stubs/linux/mmc/core.h": """#ifndef _STUB_MMC_CORE_H
#define _STUB_MMC_CORE_H
struct mmc_card;
int mmc_hw_reset(struct mmc_card *card);
#endif
""",
            "stubs/linux/mmc/sdio_func.h": """#ifndef _STUB_SDIO_FUNC_H
#define _STUB_SDIO_FUNC_H
#include <linux/device.h>
#include <linux/mmc/card.h>
struct sdio_func {
    struct device dev;
    struct mmc_card *card;
};
static inline void sdio_claim_host(struct sdio_func *f) { (void)f; }
static inline void sdio_release_host(struct sdio_func *f) { (void)f; }
#endif
""",
            "stubs/linux/sched.h": """#ifndef _STUB_SCHED_H
#define _STUB_SCHED_H
struct task_struct { int id; };
extern struct task_struct *current;
#endif
""",
            "stubs/linux/sched/clock.h": """#ifndef _STUB_SCHED_CLOCK_H
#define _STUB_SCHED_CLOCK_H
#include <stdint.h>
static inline uint64_t sched_clock(void) { return 12345ULL; }
#endif
""",
            "harness.c": """#include <stdio.h>
#include <string.h>
#include "precomp.h"
#include <linux/mmc/card.h>
#include <linux/mmc/core.h>
#include <linux/mmc/sdio_func.h>
#include <linux/sched.h>

static struct task_struct worker_task = { .id = 1 };
static struct task_struct admin_task = { .id = 2 };
struct task_struct *current = &worker_task;

static struct bus_type sdio_bus = { .dummy = 1 };
static struct device_driver wlan_drv = { .name = "mtk_sdio" };
static struct mmc_card g_card;
static struct sdio_func g_func;

static struct work_struct *g_last_work;
static int g_schedule_calls;
static int g_hw_reset_calls;
static int g_release_calls;
static int g_attach_calls;
static void (*g_on_msleep)(void);
static void (*g_on_release_window)(void);
static int (*g_on_attach)(struct device *d);

bool schedule_work(struct work_struct *work)
{
    g_last_work = work;
    g_schedule_calls++;
    if (work->pending)
        return false;
    work->pending = 1;
    return true;
}

bool cancel_work(struct work_struct *work)
{
    if (work && work->pending) {
        work->pending = 0;
        return true;
    }
    return false;
}

bool cancel_work_sync(struct work_struct *work)
{
    return cancel_work(work);
}

void kalMsleep(unsigned int ms)
{
    (void)ms;
    if (g_on_msleep)
        g_on_msleep();
}

int device_for_each_child(struct device *parent, void *data,
                          int (*fn)(struct device *, void *))
{
    (void)parent;
    return fn(&g_func.dev, data);
}

void device_release_driver(struct device *d)
{
    g_release_calls++;
    if (d->driver) {
        glResetOnRemove(&g_func);
        d->driver = NULL;
        g_card.sdio_funcs_probed.v = 0;
    }
    if (g_on_release_window)
        g_on_release_window();
}

int mmc_hw_reset(struct mmc_card *card)
{
    (void)card;
    g_hw_reset_calls++;
    return 0;
}

int device_attach(struct device *d)
{
    g_attach_calls++;
    if (g_on_attach)
        return g_on_attach(d);
    d->driver = &wlan_drv;
    g_card.sdio_funcs_probed.v = 1;
    if (checkResetState())
        glResetDone();
    return 1;
}

static void run_work_once(void)
{
    struct work_struct *w = g_last_work;
    current = &worker_task;
    w->pending = 0;
    w->fn(w);
}

static void setup_bound_card(void)
{
    if (g_last_work)
        g_last_work->pending = 0;
    glResetUninit();
    memset(&g_card, 0, sizeof(g_card));
    memset(&g_func, 0, sizeof(g_func));
    g_card.dev.registered = true;
    g_card.dev.refcnt = 1;
    g_card.sdio_funcs_probed.v = 1;
    g_func.dev.bus = &sdio_bus;
    g_func.dev.driver = &wlan_drv;
    g_func.dev.registered = true;
    g_func.dev.refcnt = 1;
    g_func.card = &g_card;

    g_schedule_calls = 0;
    g_hw_reset_calls = 0;
    g_release_calls = 0;
    g_attach_calls = 0;
    g_on_msleep = NULL;
    g_on_release_window = NULL;
    g_on_attach = NULL;
    current = &admin_task;

    glResetInit();
    glResetSetFunc(&g_func);
}

static void hook_sysfs_unbind_rebind_in_msleep(void)
{
    struct task_struct *saved = current;
    BOOLEAN fgWas;

    g_on_msleep = NULL;
    rst_data.entry_conut = 0;
    current = &admin_task;

    /* sysfs unbind */
    glResetOnRemove(&g_func);
    g_func.dev.driver = NULL;
    g_card.sdio_funcs_probed.v = 0;

    /* sysfs rebind (healthy probe) */
    fgWas = checkResetState();
    glResetSetFunc(&g_func);
    g_func.dev.driver = &wlan_drv;
    g_card.sdio_funcs_probed.v = 1;
    if (fgWas)
        glResetDone();

    current = saved;
}

static void hook_sysfs_unbind_rebind_new_reset(void)
{
    hook_sysfs_unbind_rebind_in_msleep();
    /* Healthy rebound driver triggers its own reset before stale work runs */
    glGetRstReason(RST_FW_ASSERT);
    glResetTrigger(NULL, (const UINT_8 *)"fw.c", 150);
}

static void hook_second_probe_fail_in_window(void)
{
    struct task_struct *saved = current;
    BOOLEAN fgWas;

    g_on_release_window = NULL;
    current = &admin_task;

    /* Probe runs in unlock window and fails with RST_PROBE_FAIL */
    fgWas = checkResetState();
    glResetSetFunc(&g_func);
    glGetRstReason(RST_PROBE_FAIL);
    glResetTrigger(NULL, (const UINT_8 *)"gl_init.c", 2942);
    glResetOnProbeFail(&g_func, fgWas);
    g_func.dev.driver = NULL;
    g_card.sdio_funcs_probed.v = 0;

    current = saved;
}

int main(void)
{
    /* Test 1: stale glResetWork after sysfs unbind+rebind does nothing. */
    setup_bound_card();
    rst_data.entry_conut = 1;
    g_on_msleep = hook_sysfs_unbind_rebind_in_msleep;
    glGetRstReason(RST_OID_TIMEOUT);
    glResetTrigger(NULL, (const UINT_8 *)"oid.c", 100);
    if (g_schedule_calls != 1 || !checkResetState()) {
        fprintf(stderr, "T1 trigger failed\\n");
        return 10;
    }
    run_work_once();
    if (g_hw_reset_calls != 0 || g_release_calls != 0) {
        fprintf(stderr, "T1 stale work reset healthy rebound driver: hw=%d rel=%d\\n",
                g_hw_reset_calls, g_release_calls);
        return 11;
    }
    if (g_func.dev.driver != &wlan_drv || rst_data.func != &g_func || checkResetState()) {
        fprintf(stderr, "T1 post-state corrupted: drv=%p func=%p rst=%d\\n",
                (void *)g_func.dev.driver, (void *)rst_data.func, checkResetState());
        return 12;
    }

    /* Test 1b: unbind+rebind+new reset before work #1 takes device_lock: kalMsleep clears entry_conut
     * so work #1 reaches the first device_lock(&func->dev) check, bails on u4RstGen != my_gen without
     * clearing the new reset's flag in out_clear, and work #2 runs the new reset.
     */
    setup_bound_card();
    rst_data.entry_conut = 1;
    g_on_msleep = hook_sysfs_unbind_rebind_new_reset;
    glGetRstReason(RST_OID_TIMEOUT);
    glResetTrigger(NULL, (const UINT_8 *)"oid.c", 120);
    run_work_once();
    if (g_hw_reset_calls != 0 || g_release_calls != 0 || !checkResetState() ||
        rst_data.func != &g_func || !g_last_work->pending) {
        fprintf(stderr, "T1b stale out_clear clobbered new generation: hw=%d rel=%d rst=%d func=%p pend=%d\\n",
                g_hw_reset_calls, g_release_calls, checkResetState(),
                (void *)rst_data.func, g_last_work->pending);
        return 13;
    }
    run_work_once();
    if (g_hw_reset_calls != 1 || g_release_calls != 1 || g_attach_calls != 1 ||
        g_func.dev.driver != &wlan_drv || checkResetState()) {
        fprintf(stderr, "T1b work #2 did not complete new reset: hw=%d rel=%d att=%d rst=%d\\n",
                g_hw_reset_calls, g_release_calls, g_attach_calls, checkResetState());
        return 14;
    }

    /* Test 2: second RST_PROBE_FAIL in unlock window keeps its own flag & runs on work #2 (initial RST_OID_TIMEOUT). */
    setup_bound_card();
    g_on_release_window = hook_second_probe_fail_in_window;
    glGetRstReason(RST_OID_TIMEOUT);
    glResetTrigger(NULL, (const UINT_8 *)"oid.c", 200);
    run_work_once();
    if (g_hw_reset_calls != 0) {
        fprintf(stderr, "T2a stale work ran mmc_hw_reset: hw=%d\\n", g_hw_reset_calls);
        return 20;
    }
    if (!checkResetState() || rst_data.func != &g_func || g_schedule_calls != 2 || !g_last_work->pending) {
        fprintf(stderr, "T2a second probe-fail lost flag/work: rst=%d func=%p sched=%d pend=%d\\n",
                checkResetState(), (void *)rst_data.func, g_schedule_calls, g_last_work->pending);
        return 21;
    }
    run_work_once();
    if (g_hw_reset_calls != 1 || g_attach_calls != 1 || g_func.dev.driver != &wlan_drv || checkResetState()) {
        fprintf(stderr, "T2a second work did not recover cleanly: hw=%d att=%d drv=%p rst=%d\\n",
                g_hw_reset_calls, g_attach_calls, (void *)g_func.dev.driver, checkResetState());
        return 22;
    }

    /* Test 3: second RST_PROBE_FAIL in unlock window when initial reset was also RST_PROBE_FAIL. */
    setup_bound_card();
    g_on_release_window = hook_second_probe_fail_in_window;
    glGetRstReason(RST_PROBE_FAIL);
    glResetTrigger(NULL, (const UINT_8 *)"gl_init.c", 2942);
    run_work_once();
    if (g_hw_reset_calls != 0 || !checkResetState() || rst_data.func != &g_func ||
        g_schedule_calls != 2 || !g_last_work->pending) {
        fprintf(stderr, "T2b failed: hw=%d rst=%d func=%p sched=%d pend=%d\\n",
                g_hw_reset_calls, checkResetState(), (void *)rst_data.func,
                g_schedule_calls, g_last_work->pending);
        return 30;
    }
    run_work_once();
    if (g_hw_reset_calls != 1 || g_attach_calls != 1 || g_func.dev.driver != &wlan_drv || checkResetState()) {
        fprintf(stderr, "T2b second work failed: hw=%d att=%d rst=%d\\n",
                g_hw_reset_calls, g_attach_calls, checkResetState());
        return 31;
    }

    return 0;
}
""",
        }
        for rel, content in stubs.items():
            full = os.path.join(tmp, rel)
            os.makedirs(os.path.dirname(full), exist_ok=True)
            with open(full, "w", encoding="utf-8") as f:
                f.write(content)

        bin_path = os.path.join(tmp, "rst_harness")
        comp = subprocess.run(
            [
                cc,
                "-O2",
                "-Wall",
                "-Werror",
                "-DCFG_CHIP_RESET_SUPPORT=1",
                f"-I{os.path.join(tmp, 'os', 'linux', 'include')}",
                f"-I{os.path.join(tmp, 'stubs')}",
                os.path.join(tmp, "os", "linux", "gl_rst.c"),
                os.path.join(tmp, "harness.c"),
                "-o",
                bin_path,
            ],
            capture_output=True,
            text=True,
        )
        self.assertEqual(comp.returncode, 0, comp.stdout + comp.stderr)
        run = subprocess.run([bin_path], capture_output=True, text=True)
        self.assertEqual(run.returncode, 0, f"rc={run.returncode}: {run.stdout}{run.stderr}")


FAKE_MAKE = r'''#!/bin/bash
set -e
echo "ENV_CFLAGS_MODULE=${CFLAGS_MODULE-<UNSET>} ENV_KCFLAGS=${KCFLAGS-<UNSET>} $*" >> "$FAKE_LOG"
kout= m= name= arch=
while [ $# -gt 0 ]; do
	case "$1" in
	-C) kout=$2; shift 2; continue ;;
	ARCH=*) arch=${1#ARCH=} ;;
	M=*) m=${1#M=} ;;
	MODULE_NAME=*) name=${1#MODULE_NAME=} ;;
	esac
	shift
done
[ -n "${FAKE_MAKE_OUTPUT:-}" ] && echo "$FAKE_MAKE_OUTPUT"
[ -z "${FAKE_MAKE_FAIL:-}" ] || { echo "error: forced failure"; exit 2; }
rm -rf "$FAKE_CAPTURE/$(basename "$m")"
mkdir -p "$FAKE_CAPTURE"
cp -a "$m" "$FAKE_CAPTURE/$(basename "$m")"
rel=$(cat "$kout/include/config/kernel.release")
if [ "$arch" = "arm" ]; then
	default_vm="$rel SMP preempt mod_unload ARMv7 p2v8 "
else
	default_vm="$rel SMP preempt mod_unload aarch64"
fi
embed=
[ -n "${FAKE_EMBED_WORK:-}" ] && embed=$m/common/wlan_lib.c
[ -n "${FAKE_EMBED_KSRC:-}" ] && embed=$(realpath "$kout/source" 2>/dev/null || echo "$kout")/include/net/cfg80211.h
[ -n "${FAKE_EMBED_KWRITE:-}" ] && embed="UND kernel_write"
printf 'ELF %s %s\0vermagic=%s\0' "$name" "$embed" "${FAKE_VERMAGIC:-$default_vm}" > "$m/$name.ko"
'''

FAKE_STRIP = r'''#!/bin/bash
set -e
out= in=
while [ $# -gt 0 ]; do
	case "$1" in
	-o) out=$2; shift 2 ;;
	-*) shift ;;
	*) in=$1; shift ;;
	esac
done
cp "$in" "$out"
'''

FAKE_OBJCOPY = r'''#!/bin/bash
set -e
args=()
while [ $# -gt 0 ]; do
	case "$1" in
	-O) shift 2 ;;
	-*) shift ;;
	*) args+=("$1"); shift ;;
	esac
done
cp "${args[0]}" "${args[1]}"
'''

WIFI_SUB = "vendor/amazon/wlan/mediatek/driver/mt76x8"


def read_manifest(path):
    with open(path, encoding="utf-8") as f:
        return dict(line.rstrip("\n").split("=", 1) for line in f if "=" in line)


class Mt7668BuildScriptTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="t5-mt7668-m0-")
        self.addCleanup(shutil.rmtree, self.tmp)
        self.fakebin = os.path.join(self.tmp, "fakebin")
        os.makedirs(self.fakebin)

        self._write(os.path.join(self.fakebin, "make"), FAKE_MAKE, 0o755)
        for prefix in ("aarch64-linux-gnu-", "arm-linux-gnueabihf-"):
            self._write(os.path.join(self.fakebin, prefix + "gcc"), "#!/bin/sh\nexit 0\n", 0o755)
            self._write(os.path.join(self.fakebin, prefix + "strip"), FAKE_STRIP, 0o755)
            self._write(os.path.join(self.fakebin, prefix + "objcopy"), FAKE_OBJCOPY, 0o755)

        self.amz = os.path.join(self.tmp, "amz", "p")
        w = os.path.join(self.amz, WIFI_SUB)
        self._write(os.path.join(w, "Makefile"), "include .config\nccflags-y += -Werror\n")
        self._write(os.path.join(w, "os", "linux", "gl_init.c"), "int init_fn(void) { return 0; }\n")
        self._write(os.path.join(w, "os", "linux", "gl_wext_priv.c"), "int P2P_abd123_INFO;\n")
        self._write(
            os.path.join(w, "os", "linux", "gl_cfg80211.c"),
            "int auth_fn(int sae_data_len, void *sae_data) { return sae_data_len; }\n",
        )
        self._write(os.path.join(w, "common", "wlan_lib.c"), "int wlan_fn(void) { return 0; }\n")

        self.patch_dir = os.path.join(self.tmp, "patches")
        os.makedirs(self.patch_dir)
        self._write(
            os.path.join(self.patch_dir, "0001-synthetic-scrub.patch"),
            "--- a/os/linux/gl_wext_priv.c\n"
            "+++ b/os/linux/gl_wext_priv.c\n"
            "@@ -1 +1 @@\n"
            "-int P2P_abd123_INFO;\n"
            "+int P2P_RADAR_INFO;\n",
        )

        self.ksrc_arm = os.path.join(self.tmp, "ksrc-6.18")
        os.makedirs(self.ksrc_arm)
        self.kout64 = os.path.join(self.tmp, "kout-arm64")
        self._write(os.path.join(self.kout64, "include", "config", "kernel.release"), "6.18.56-techo5-test64\n")
        self._write(os.path.join(self.kout64, "Module.symvers"), "0x12345678\tprintk\tvmlinux\tEXPORT_SYMBOL\n")
        self._write(
            os.path.join(self.kout64, ".config"),
            "CONFIG_ARM64=y\nCONFIG_STACKPROTECTOR_STRONG=y\nCONFIG_FORTIFY_SOURCE=y\nCONFIG_STRICT_MODULE_RWX=y\n",
        )

        self.kout32 = os.path.join(self.tmp, "kout-arm32")
        self._write(os.path.join(self.kout32, "include", "config", "kernel.release"), "6.18.56-techo5-test32\n")
        self._write(os.path.join(self.kout32, "Module.symvers"), "0x12345678\tprintk\tvmlinux\tEXPORT_SYMBOL\n")
        self._write(os.path.join(self.kout32, ".config"), "CONFIG_ARM=y\nCONFIG_STACKPROTECTOR_STRONG=y\n")
        os.symlink(self.ksrc_arm, os.path.join(self.kout32, "source"))

        self.out = os.path.join(self.tmp, "modout")
        self.capture = os.path.join(self.tmp, "capture")
        self.log = os.path.join(self.tmp, "make.log")

    def _write(self, path, text, mode=0o644):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as f:
            f.write(text)
        os.chmod(path, mode)

    def run_build(self, board="cronos", kout=None, args=None, **env):
        e = dict(os.environ)
        for k in (
            "BOARD",
            "ARCH",
            "KOUT",
            "AMZSRC",
            "AMZ_TARBALL",
            "WIFI_CONFIG",
            "MODULE_NAME",
            "MT76X8_WPA3",
            "CROSS_COMPILE",
            "PATCH_DIR",
            "CHECK_HARDENING",
            "WORK",
            "KEEP_WORK",
            "CFLAGS_MODULE",
            "KCFLAGS",
        ):
            e.pop(k, None)
        e.update(
            {
                "PATH": self.fakebin + os.pathsep + e["PATH"],
                "BOARD": board,
                "KOUT": self.kout64 if kout is None else kout,
                "AMZSRC": self.amz,
                "AMZ_TARBALL": "Echo_Show_5_2nd_Gen_src-6.5.7.1-20251112.tar.bz2",
                "PATCH_DIR": self.patch_dir,
                "FAKE_LOG": self.log,
                "FAKE_CAPTURE": self.capture,
                "TMPDIR": self.tmp,
            }
        )
        e.update(env)
        e = {k: v for k, v in e.items() if v is not None}
        cmd = ["bash", MT7668_BUILD] + (["-o", self.out] if args is None else args)
        res = subprocess.run(cmd, env=e, capture_output=True, text=True)
        return res.returncode, res.stdout + res.stderr

    def test_argument_and_env_validation(self):
        cases = [
            ({"args": []}, "usage:"),
            ({"args": ["-z"]}, "unknown argument"),
            ({"BOARD": ""}, "BOARD is not set"),
            ({"BOARD": "athena"}, "BOARD must be checkers, cronos, crown, donut, or cupcake"),
            ({"ARCH": "riscv64"}, "ARCH must be arm or arm64"),
            ({"MT76X8_WPA3": "2"}, "MT76X8_WPA3 must be 0 or 1"),
            ({"MODULE_NAME": "bad/name"}, "MODULE_NAME must be a plain module basename"),
            ({"MODULE_NAME": "mt76x8_wlan.ko"}, "without .ko"),
            ({"KOUT": ""}, "KOUT is not set"),
            ({"KOUT": os.path.join(self.tmp, "missing")}, "no include/config/kernel.release"),
            ({"AMZSRC": ""}, "AMZSRC is not set"),
            ({"AMZSRC": self.tmp}, "has neither"),
            ({"AMZ_TARBALL": ""}, "AMZ_TARBALL is not set"),
            ({"AMZ_TARBALL": "sub/x.tar.bz2"}, "file name alone"),
            ({"WIFI_CONFIG": os.path.join(self.tmp, "nope.cfg")}, "is not a file"),
            ({"CROSS_COMPILE": os.path.join(self.tmp, "no-such-")}, "no compiler"),
        ]
        for kw, expected in cases:
            with self.subTest(kw=kw):
                kw_copy = dict(kw)
                args = kw_copy.pop("args", None)
                rc, out = self.run_build(args=args, **kw_copy)
                self.assertNotEqual(rc, 0, out)
                self.assertIn(expected, out)

    def test_arm64_and_arm32_auto_arch_default_wpa3_and_prefix_maps(self):
        import hashlib

        with open(os.path.join(self.patch_dir, "0001-synthetic-scrub.patch"), "rb") as pf:
            expected_patch_sha = hashlib.sha256(pf.read()).hexdigest()

        # 1. arm64 auto-detected, WPA3=1 by default per Rule 11, hardening + patch sha256 recorded in manifest,
        #    and exported CFLAGS_MODULE / KCFLAGS cannot smuggle -Wno-error into make's environment (Item 11).
        rc64, out64 = self.run_build(
            board="donut",
            kout=self.kout64,
            CFLAGS_MODULE="-Wno-error",
            KCFLAGS="-Wno-error",
        )
        self.assertEqual(rc64, 0, out64)
        ko64 = os.path.join(self.out, "lib", "modules", "6.18.56-techo5-test64", "extra", "donut", "mt76x8_wlan.ko")
        mf64 = read_manifest(ko64.replace(".ko", ".manifest"))
        self.assertTrue(os.path.isfile(ko64))
        self.assertEqual(mf64["arch"], "arm64")
        self.assertEqual(mf64["board"], "donut")
        self.assertEqual(mf64["config"], "mt7668-mainline.config")
        self.assertEqual(mf64["wpa3"], "1")
        self.assertIn("wpa3-sae", mf64["patches"])
        self.assertEqual(mf64["patches_sha256"], f"0001-synthetic-scrub.patch:{expected_patch_sha}")
        self.assertEqual(mf64["kernel_hardening"], "STACKPROTECTOR_STRONG FORTIFY_SOURCE STRICT_MODULE_RWX")

        # 2. arm32 auto-detected, explicit WPA3=0 override, with separate KSRC symlink
        rc32, out32 = self.run_build(board="checkers", kout=self.kout32, MT76X8_WPA3="0")
        self.assertEqual(rc32, 0, out32)
        ko32 = os.path.join(self.out, "lib", "modules", "6.18.56-techo5-test32", "extra", "checkers", "mt76x8_wlan.ko")
        mf32 = read_manifest(ko32.replace(".ko", ".manifest"))
        self.assertTrue(os.path.isfile(ko32))
        self.assertEqual(mf32["arch"], "arm")
        self.assertEqual(mf32["wpa3"], "0")
        self.assertEqual(mf32["patches_sha256"], f"0001-synthetic-scrub.patch:{expected_patch_sha}")

        with open(self.log, encoding="utf-8") as f:
            calls = f.read().splitlines()
        self.assertEqual(len(calls), 2, calls)
        self.assertIn("ENV_CFLAGS_MODULE=<UNSET>", calls[0])
        self.assertIn("ENV_KCFLAGS=<UNSET>", calls[0])
        self.assertIn("ARCH=arm64", calls[0])
        self.assertNotIn("Wno-error", calls[0])
        self.assertIn("ENV_CFLAGS_MODULE=<UNSET>", calls[1])
        self.assertIn("ARCH=arm", calls[1])
        self.assertIn("-ffile-prefix-map=" + os.path.realpath(self.ksrc_arm) + "/=", calls[1])

        cap64 = os.path.join(self.capture, "donut-arm64-wifi")
        with open(os.path.join(cap64, "os", "linux", "gl_cfg80211.c"), encoding="utf-8") as f:
            c_txt = f.read()
        self.assertNotIn("sae_data", c_txt)
        self.assertIn("auth_data_len", c_txt)
        with open(os.path.join(cap64, ".config"), encoding="utf-8") as f:
            self.assertIn("CONFIG_MTK_WPA3_SUPPORT=y", f.read())

    def test_wpa3_zero_overrides_config_wpa3_y_and_shared_work_and_symlink_patches(self):
        # Item (7): MT76X8_WPA3=0 must force CONFIG_MTK_WPA3_SUPPORT=n even when WIFI_CONFIG has =y.
        cfg_wpa3_y = os.path.join(self.tmp, "custom-wpa3-y.config")
        self._write(cfg_wpa3_y, "CONFIG_MTK_WPA3_SUPPORT=y\n")
        shared_work = os.path.join(self.tmp, "shared-work")
        tgz64 = os.path.join(self.tmp, "donut64.tar.gz")
        tgz32 = os.path.join(self.tmp, "checkers32.tar.gz")

        rc0, out0 = self.run_build(
            board="donut",
            kout=self.kout64,
            MT76X8_WPA3="0",
            WIFI_CONFIG=cfg_wpa3_y,
            WORK=shared_work,
            KEEP_WORK="1",
            args=["-o", self.out, "-t", tgz64],
        )
        self.assertEqual(rc0, 0, out0)
        cap0 = os.path.join(self.capture, "donut-arm64-wifi")
        with open(os.path.join(cap0, "os", "linux", "gl_cfg80211.c"), encoding="utf-8") as f:
            self.assertIn("sae_data", f.read())
        with open(os.path.join(cap0, ".config"), encoding="utf-8") as f:
            cfg_lines = [ln.strip() for ln in f if ln.strip().startswith("CONFIG_MTK_WPA3_SUPPORT=")]
        self.assertEqual(cfg_lines[-1], "CONFIG_MTK_WPA3_SUPPORT=n", cfg_lines)

        # Item (8): Shared WORK keeps per-board-arch patch and hardening-scan logs without collision.
        rc1, out1 = self.run_build(
            board="checkers",
            kout=self.kout32,
            MT76X8_WPA3="1",
            WORK=shared_work,
            KEEP_WORK="1",
            args=["-o", self.out, "-t", tgz32],
        )
        self.assertEqual(rc1, 0, out1)
        self.assertTrue(os.path.isfile(os.path.join(shared_work, "donut-arm64-patch-0001-synthetic-scrub.patch.log")))
        self.assertTrue(os.path.isfile(os.path.join(shared_work, "checkers-arm-patch-0001-synthetic-scrub.patch.log")))
        self.assertTrue(os.path.isfile(os.path.join(shared_work, "donut-arm64-hardening-scan.log")))
        self.assertTrue(os.path.isfile(os.path.join(shared_work, "checkers-arm-hardening-scan.log")))
        self.assertFalse(os.path.exists(os.path.join(shared_work, "modules.tar")))
        self.assertFalse(os.path.exists(os.path.join(shared_work, "donut-arm64-modules.tar")))

        # Item (9): Symlinked *.patch in PATCH_DIR must be refused rather than silently skipped.
        sym_patch_dir = os.path.join(self.tmp, "sym-patches")
        os.makedirs(sym_patch_dir)
        shutil.copy2(
            os.path.join(self.patch_dir, "0001-synthetic-scrub.patch"),
            os.path.join(sym_patch_dir, "0001-synthetic-scrub.patch"),
        )
        extra_target = os.path.join(self.tmp, "outside.patch")
        self._write(extra_target, "--- a/common/wlan_lib.c\n+++ b/common/wlan_lib.c\n")
        os.symlink(extra_target, os.path.join(sym_patch_dir, "0002-symlinked.patch"))
        rc_sym, out_sym = self.run_build(PATCH_DIR=sym_patch_dir)
        self.assertNotEqual(rc_sym, 0, out_sym)
        self.assertIn("is a symlink", out_sym)

    def test_readonly_amzsrc_and_reproducible_tarball(self):
        ro = os.path.join(self.tmp, "ro-amz", "p")
        shutil.copytree(self.amz, ro)

        def restore_perms():
            for r, _, files in os.walk(ro):
                os.chmod(r, 0o755)
                for fn in files:
                    os.chmod(os.path.join(r, fn), 0o644)

        self.addCleanup(restore_perms)
        for r, _, files in os.walk(ro, topdown=False):
            for fn in files:
                os.chmod(os.path.join(r, fn), 0o444)
            os.chmod(r, 0o555)

        tgz1 = os.path.join(self.tmp, "m1.tar.gz")
        tgz2 = os.path.join(self.tmp, "m2.tar.gz")
        rc1, out1 = self.run_build(AMZSRC=ro, args=["-o", self.out, "-t", tgz1])
        self.assertEqual(rc1, 0, out1)
        time.sleep(1.05)
        rc2, out2 = self.run_build(AMZSRC=ro, args=["-o", self.out, "-t", tgz2])
        self.assertEqual(rc2, 0, out2)

        with open(tgz1, "rb") as f1, open(tgz2, "rb") as f2:
            b1, b2 = f1.read(), f2.read()
        self.assertEqual(b1, b2)
        self.assertEqual(b1[4:8], b"\x00\x00\x00\x00")
        with tarfile.open(tgz1) as tf:
            for ti in tf.getmembers():
                self.assertEqual((ti.uid, ti.gid, ti.mtime), (0, 0, 0))
                if ti.isdir():
                    self.assertEqual(stat.S_IMODE(ti.mode), 0o755)
                else:
                    self.assertTrue(ti.isreg())
                    self.assertEqual(stat.S_IMODE(ti.mode), 0o644)

    def test_rejects_bad_vermagic_leaked_paths_modpost_kernel_write_and_world_writable_nodes(self):
        rc, out = self.run_build(FAKE_VERMAGIC="6.18.0-other SMP preempt mod_unload aarch64")
        self.assertNotEqual(rc, 0)
        self.assertIn("expected release", out)

        rc, out = self.run_build(FAKE_VERMAGIC="6.18.56-techo5-test64 SMP preempt mod_unload ARMv7 p2v8 ")
        self.assertNotEqual(rc, 0)
        self.assertIn("expected architecture token 'aarch64'", out)

        rc, out = self.run_build(FAKE_EMBED_WORK="1")
        self.assertNotEqual(rc, 0)
        self.assertIn("leaks build machine paths", out)

        rc, out = self.run_build(kout=self.kout32, FAKE_EMBED_KSRC="1")
        self.assertNotEqual(rc, 0)
        self.assertIn("leaks build machine paths", out)

        rc, out = self.run_build(FAKE_MAKE_OUTPUT='WARNING: modpost: "foo" [mt76x8_wlan.ko] undefined!')
        self.assertNotEqual(rc, 0)
        self.assertIn("modpost reported", out)

        # Rule 12: module importing kernel_write must be rejected at build time.
        rc, out = self.run_build(FAKE_EMBED_KWRITE="1")
        self.assertNotEqual(rc, 0)
        self.assertIn("imports kernel_write/vfs_write", out)

        # Rule 11: world-writable proc node in driver source must fail before make runs.
        bad_amz = os.path.join(self.tmp, "bad-amz", "p")
        shutil.copytree(self.amz, bad_amz)
        self._write(
            os.path.join(bad_amz, WIFI_SUB, "os", "linux", "bad_proc.c"),
            'void f(void) { proc_create("debug_knob", 0666, 0, 0); }\n',
        )
        if os.path.exists(self.log):
            os.unlink(self.log)
        rc, out = self.run_build(AMZSRC=bad_amz)
        self.assertNotEqual(rc, 0)
        self.assertIn("world-writable", out)
        self.assertFalse(os.path.exists(self.log), "make ran despite world-writable proc node")

    def test_real_patches_apply_with_zero_fuzz_and_zero_kernel_write_when_refs_present(self):
        real_amz = os.path.join(REPO, "refs", "amazon-mt7668", WIFI_SUB)
        if not os.path.isdir(real_amz):
            self.skipTest("refs/amazon-mt7668 not present in this checkout")
        real_patch_dir = os.path.join(MT7668_DIR, "patches")
        patches = sorted(p for p in os.listdir(real_patch_dir) if p.endswith(".patch"))
        self.assertEqual(len(patches), 5, patches)

        work = os.path.join(self.tmp, "real-patch-check")
        shutil.copytree(real_amz, work)
        for r, _, files in os.walk(work):
            os.chmod(r, 0o755)
            for fn in files:
                os.chmod(os.path.join(r, fn), 0o644)
        for pname in patches:
            p = os.path.join(real_patch_dir, pname)
            res = subprocess.run(
                ["patch", "-d", work, "-p1", "--forward", "--batch", "--fuzz=0", "--no-backup-if-mismatch", "-i", p],
                capture_output=True,
                text=True,
            )
            self.assertEqual(res.returncode, 0, f"{pname}:\n{res.stdout}\n{res.stderr}")
        with open(os.path.join(work, "os", "linux", "gl_wext_priv.c"), encoding="utf-8", errors="surrogateescape") as f:
            self.assertNotIn("abd123", f.read())

        # Patched driver tree must pass world-writable node scan and contain zero kernel_write() calls.
        self.assertEqual(check_hardening.scan_world_writable_dir(work), [])
        for root_dir, _dirs, files in os.walk(work):
            for fn in files:
                if not fn.endswith((".c", ".h")):
                    continue
                rel = os.path.relpath(os.path.join(root_dir, fn), work)
                if rel.startswith(("os/linux/hif/usb/", "os/linux/hif/pcie/", "os/linux/hif/ehpi/")):
                    continue
                with open(os.path.join(root_dir, fn), encoding="utf-8", errors="surrogateescape") as f:
                    txt = f.read()
                    self.assertNotIn("kernel_write(", txt, rel)
        # Patched tree must have zero direct cfg80211_ch_switch_notify calls outside kalChSwitchWorkFn.
        with open(os.path.join(work, "mgmt", "p2p_func.c"), encoding="utf-8", errors="surrogateescape") as f:
            self.assertNotIn("cfg80211_ch_switch_notify(", f.read())
        with open(os.path.join(work, "os", "linux", "gl_kal.c"), encoding="utf-8", errors="surrogateescape") as f:
            self.assertEqual(f.read().count("cfg80211_ch_switch_notify("), 1)


if __name__ == "__main__":
    unittest.main()
