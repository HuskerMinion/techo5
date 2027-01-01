#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Unit tests for TECHO5 mainline provable-security & eMMC verification tooling (docs/security.md)."""
import gzip
import hashlib
import json
import os
import pathlib
import re
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(HERE)
MAINLINE = os.path.join(HERE, "linux", "mainline")
if MAINLINE not in sys.path:
    sys.path.insert(0, MAINLINE)

import bootimg  # noqa: E402
import check_hardening  # noqa: E402
import compare_emmc_writes  # noqa: E402
import hardening_report  # noqa: E402


def build_hardened_arm64_config(overrides=None):
    """Build a complete arm64 Linux 6.18 .config satisfying upstream hardening.config,
    hardening-baseline-common.json, and KSPP reference checks."""
    up_text = pathlib.Path(MAINLINE, "upstream-hardening-6.18.config").read_text(encoding="utf-8")
    up_cfg = check_hardening.parse_config(up_text)
    baseline = check_hardening.load_baseline()

    cfg = dict(up_cfg)
    cfg.update({
        "CONFIG_ARM64": "y",
        "CONFIG_LOCALVERSION": '"-techo5-donut"',
        "CONFIG_LOCALVERSION_AUTO": "n",
        "CONFIG_UNMAP_KERNEL_AT_EL0": "y",
        "CONFIG_ARM64_SW_TTBR0_PAN": "y",
        "CONFIG_ARM64_PTR_AUTH": "y",
        "CONFIG_ARM64_PTR_AUTH_KERNEL": "y",
        "CONFIG_ARM64_BTI": "y",
        "CONFIG_ARM64_E0PD": "y",
        "CONFIG_MITIGATE_SPECTRE_BRANCH_HISTORY": "y",
        "CONFIG_CRYPTO_CCM": "y",
        "CONFIG_CRYPTO_GCM": "y",
        "CONFIG_CRYPTO_CMAC": "y",
        "CONFIG_CRYPTO_SHA256": "y",
        "CONFIG_CRYPTO_ECDH": "y",
        "CONFIG_NETFILTER": "y",
        "CONFIG_IP_NF_IPTABLES": "y",
        "CONFIG_IP6_NF_IPTABLES": "y",
    })
    for sym, want in baseline["required_enabled"].items():
        cfg[sym] = want[0] if isinstance(want, list) else want
    for sym, want in baseline["required_values"].items():
        cfg[sym] = want
    for sym in baseline["required_disabled"]:
        cfg[sym] = "n"
    for sym, exc in baseline["documented_exceptions"].items():
        cfg[sym] = exc["actual"]
    if overrides:
        cfg.update(overrides)

    lines = ["# Automatically generated file; DO NOT EDIT."]
    for sym in sorted(cfg):
        val = cfg[sym]
        if val == "n":
            lines.append("# %s is not set" % sym)
        else:
            lines.append("%s=%s" % (sym, val))
    return ("\n".join(lines) + "\n").encode("utf-8")


def make_ikconfig_boot_image(cfg_bytes, mtk_hdr=False):
    """Pack a synthetic arm64 boot image carrying embedded CONFIG_IKCONFIG bytes."""
    ikcfg_gz = gzip.compress(cfg_bytes, mtime=0)
    arm64_hdr = bytearray(64)
    arm64_hdr[0x10:0x18] = (0x200000).to_bytes(8, "little")
    arm64_hdr[0x38:0x3C] = b"ARM\x64"
    image = bytes(arm64_hdr) + b"\x00" * 128 + b"IKCFG_ST" + ikcfg_gz + b"IKCFG_ED"
    image_gz = gzip.compress(image, mtime=0)

    compat = b"amzn,donut\x00mediatek,mt8516\x00"
    pad_compat = compat + b"\x00" * ((4 - len(compat) % 4) % 4)
    dt_strings = b"compatible\x00"
    dt_struct = (
        (1).to_bytes(4, "big") + b"\x00\x00\x00\x00"
        + (3).to_bytes(4, "big")
        + len(compat).to_bytes(4, "big")
        + (0).to_bytes(4, "big")
        + pad_compat
        + (2).to_bytes(4, "big")
        + (9).to_bytes(4, "big")
    )
    off_mem = 40
    mem_rsv = b"\x00" * 16
    off_struct = off_mem + len(mem_rsv)
    off_strings = off_struct + len(dt_struct)
    totalsize = off_strings + len(dt_strings)
    fdt_hdr = (
        (0xD00DFEED).to_bytes(4, "big")
        + totalsize.to_bytes(4, "big")
        + off_struct.to_bytes(4, "big")
        + off_strings.to_bytes(4, "big")
        + off_mem.to_bytes(4, "big")
        + (17).to_bytes(4, "big")
        + (16).to_bytes(4, "big")
        + (0).to_bytes(4, "big")
        + len(dt_strings).to_bytes(4, "big")
        + len(dt_struct).to_bytes(4, "big")
    )
    dtb = fdt_hdr + mem_rsv + dt_struct + dt_strings
    ramdisk = bootimg.empty_cpio_gz()

    return bootimg.pack_boot_image(
        image_gz,
        [dtb],
        ramdisk,
        kernel_addr=0x40080000,
        ramdisk_addr=0x44000000,
        second_addr=0x40F00000,
        tags_addr=0x43F00000,
        cmdline="console=ttyS0,921600n1",
        page_size=2048,
        header_version=0 if mtk_hdr else 1,
        mtk_kernel_hdr=mtk_hdr,
    )


class HardeningReportGeneratorTests(unittest.TestCase):
    def test_deterministic_report_from_config_gz_and_boot_image_and_sha256sums(self):
        cfg_bytes = build_hardened_arm64_config()
        cfg_sha = hashlib.sha256(cfg_bytes).hexdigest()

        with tempfile.TemporaryDirectory() as td:
            td_p = pathlib.Path(td)
            cfg_path = td_p / "kernel.config"
            gz_path = td_p / "config.gz"
            boot_path = td_p / "boot-donut.img"
            rep1 = td_p / "techo5-hardening-donut-v1.6.73.txt"
            rep2 = td_p / "rep-gz.txt"
            rep3 = td_p / "rep-boot.txt"
            json_out = td_p / "techo5-hardening-donut-v1.6.73.json"
            sums_path = td_p / "SHA256SUMS"

            cfg_path.write_bytes(cfg_bytes)
            gz_path.write_bytes(gzip.compress(cfg_bytes, mtime=123456))
            boot_path.write_bytes(make_ikconfig_boot_image(cfg_bytes, mtk_hdr=True))
            sums_path.write_text("deadbeef  boot-donut.img\n", encoding="utf-8")

            rc1 = hardening_report.main([
                "--release-version", "v1.6.73",
                "--strict-reference",
                "--output", str(rep1),
                "--json", str(json_out),
                "--sha256sums", str(sums_path),
                str(cfg_path),
            ])
            self.assertEqual(rc1, 0)

            rep1_first = rep1.read_bytes()
            rc1_again = hardening_report.main([
                "--release-version", "v1.6.73",
                "--strict-reference",
                "--output", str(rep1),
                "--sha256sums", str(sums_path),
                str(cfg_path),
            ])
            self.assertEqual(rc1_again, 0)
            self.assertEqual(rep1.read_bytes(), rep1_first)

            sums_lines = sums_path.read_text(encoding="utf-8").strip().splitlines()
            self.assertEqual(len(sums_lines), 2)
            self.assertEqual(sums_lines[0], "deadbeef  boot-donut.img")
            self.assertEqual(
                sums_lines[1],
                "%s  techo5-hardening-donut-v1.6.73.txt" % hashlib.sha256(rep1_first).hexdigest(),
            )

            data = json.loads(json_out.read_text(encoding="utf-8"))
            self.assertEqual(data["status"], "PASS")
            self.assertEqual(data["config_sha256"], cfg_sha)
            self.assertEqual(data["baseline_diff"]["regressions"], [])

            self.assertEqual(hardening_report.main(["--output", str(rep2), str(gz_path)]), 0)
            self.assertIn("config_sha256: " + cfg_sha, rep2.read_text(encoding="utf-8"))

            self.assertEqual(hardening_report.main(["--output", str(rep3), str(boot_path)]), 0)
            boot_rep = rep3.read_text(encoding="utf-8")
            self.assertIn("config_source: boot_image_ikconfig", boot_rep)
            self.assertIn("config_sha256: " + cfg_sha, boot_rep)

    def test_detects_regressions_undocumented_upstream_diffs_improvements_and_arm32(self):
        bad_up = build_hardened_arm64_config({"CONFIG_KFENCE": "n"})
        errs, txt, _ = hardening_report.generate_report(
            bad_up, check_hardening.load_baseline()
        )
        self.assertTrue(any("CONFIG_KFENCE" in e for e in errs), errs)
        self.assertIn("status: FAIL", txt)

        bad_emmc = build_hardened_arm64_config({"CONFIG_ZRAM_WRITEBACK": "y", "CONFIG_DEBUG_FS": "y"})
        errs2, _, data2 = hardening_report.generate_report(
            bad_emmc, check_hardening.load_baseline()
        )
        self.assertGreaterEqual(len(data2["baseline_diff"]["regressions"]), 2)
        self.assertTrue(any("CONFIG_ZRAM_WRITEBACK" in e for e in errs2))
        self.assertTrue(any("CONFIG_DEBUG_FS" in e for e in errs2))

        improved = build_hardened_arm64_config({"CONFIG_CFI": "y"})
        errs3, txt3, data3 = hardening_report.generate_report(
            improved, check_hardening.load_baseline()
        )
        self.assertEqual(errs3, [])
        self.assertEqual(len(data3["baseline_diff"]["improvements"]), 1)
        self.assertIn("IMPROVED: CONFIG_CFI", txt3)

        arm32_cfg = build_hardened_arm64_config({
            "CONFIG_ARM64": "n",
            "CONFIG_ARM": "y",
            "CONFIG_CPU_SW_DOMAIN_PAN": "y",
            "CONFIG_HARDEN_BRANCH_PREDICTOR": "y",
        })
        alt_baseline = {
            "board": "checkers-arm32",
            "soc": "mt8163",
            "arch": "arm",
            "kernel_series": "6.18",
            "expected_results": {
                "CONFIG_IKCONFIG": "PASS",
                "CONFIG_IKCONFIG_PROC": "PASS",
                "CONFIG_STACKPROTECTOR_STRONG": "PASS",
                "CONFIG_DEBUG_FS": "PASS",
                "CONFIG_ZRAM": "PASS",
                "CONFIG_PSTORE_BLK": "PASS",
                "CONFIG_CFI": "WAIVED",
                "CONFIG_KSTACK_ERASE": "WAIVED",
            },
            "waivers": {
                "CONFIG_CFI": "GCC armv7 build without Clang kCFI.",
                "CONFIG_KSTACK_ERASE": "GCC cross toolchain without gcc-plugin-dev.",
            },
            "arch_not_applicable": {
                "CONFIG_RANDOMIZE_MEMORY": "x86-only option.",
                "CONFIG_RESET_ATTACK_MITIGATION": "No UEFI on Echo.",
                "CONFIG_EFI_DISABLE_PCI_DMA": "No UEFI or PCI on MT8163.",
            },
        }
        errs4, _txt4, data4 = hardening_report.generate_report(arm32_cfg, alt_baseline)
        self.assertEqual(errs4, [])
        self.assertEqual(data4["arch"], "arm")
        arm64_rows = [r for r in data4["reference"] if r["symbol"] == "CONFIG_ARM64_BTI"]
        self.assertEqual(arm64_rows[0]["status"], "N/A")

    def test_missing_readme_fails_unless_no_readme_check_and_balanced_perm_scanner(self):
        cfg_bytes = build_hardened_arm64_config()
        with tempfile.TemporaryDirectory() as td:
            cfg_path = os.path.join(td, "kernel.config")
            missing_readme = os.path.join(td, "NO_SUCH_README.md")
            pathlib.Path(cfg_path).write_bytes(cfg_bytes)

            self.assertEqual(
                check_hardening.main(["--readme", missing_readme, cfg_path]),
                1,
            )
            self.assertEqual(
                hardening_report.main(["--readme", missing_readme, cfg_path]),
                1,
            )
            self.assertEqual(
                check_hardening.main(["--readme", missing_readme, "--no-readme-check", cfg_path]),
                0,
            )

        tricky_c = """
        /* proc_create("commented", 0666, NULL, &fops); */
        // debugfs_create_file("line_comment", 0777, dir, NULL, &fops);
        const char *msg = "mode 0666 inside string literal is not a node";
        proc_create("safe", (umode_t)0600, NULL, &fops);
        proc_create("cast_bad", (umode_t)0666U, NULL, &fops);
        debugfs_create_file(dev_name(dev), 0646, dir, NULL, &fops);
        proc_mkdir_mode("dir_bad", 02, parent);
        BIN_ATTR(blob, 0666, show_fn, store_fn, 0);
        static struct attribute my_attr = { .name = "x", .mode = 0666 };
        """
        errs = check_hardening.scan_world_writable_text("driver.c", tricky_c)
        self.assertEqual(len(errs), 5, errs)

        # Patch hunk where proc_create sits on a context line and 0666 sits on an added '+' line,
        # plus missing --scan-dir failure and single-file --scan-dir support.
        split_patch = (
            "@@ -10,3 +10,3 @@\n"
            " \tproc_create(\"split\",\n"
            "-\t\t0600,\n"
            "+\t\t0666,\n"
            " \t\tparent, &fops);\n"
        )
        p_errs = check_hardening.scan_world_writable_text("0001-bad.patch", split_patch)
        self.assertEqual(len(p_errs), 1, p_errs)

        with tempfile.TemporaryDirectory() as td:
            bad_file = os.path.join(td, "bad.c")
            pathlib.Path(bad_file).write_text("proc_create(\"f\", 0666, NULL, &fops);\n", encoding="utf-8")
            self.assertEqual(
                check_hardening.main(["--scan-only", "--scan-dir", os.path.join(td, "nonexistent")]),
                1,
            )
            self.assertEqual(
                check_hardening.main(["--scan-only", "--scan-dir", bad_file]),
                1,
            )

        # Truncated boot image (< 40 bytes) and out-of-bounds FDT offsets raise ValueError cleanly.
        import check_source
        with self.assertRaises(ValueError):
            check_source.embedded_config(b"ANDROID!short")
        bad_fdt = (
            (0xD00DFEED).to_bytes(4, "big")
            + (40).to_bytes(4, "big")
            + (9999).to_bytes(4, "big")
            + (40).to_bytes(4, "big")
            + b"\x00" * 24
        )
        with self.assertRaises(ValueError):
            bootimg.dtb_compatibles(bad_fdt)

        # cpio_entries preserves leading dots on dotfiles ('./.ssh' -> '.ssh'), normalizes './init'
        # -> 'init', ignores '.', and rejects duplicate entries and truncated headers.
        cpio_blob = (
            bootimg.newc_entry(1, ".", 0o040755, nlink=2)
            + bootimg.newc_entry(2, "./.ssh", 0o100600, b"k")
            + bootimg.newc_entry(3, "./init", 0o100755, b"x")
            + bootimg.newc_entry(0, "TRAILER!!!", 0, nlink=1)
        )
        parsed_cpio = bootimg.cpio_entries(cpio_blob)
        self.assertEqual(sorted(parsed_cpio.keys()), [".ssh", "init"])
        dup_cpio = (
            bootimg.newc_entry(1, "a", 0o100644, b"1")
            + bootimg.newc_entry(2, "./a", 0o100644, b"2")
            + bootimg.newc_entry(0, "TRAILER!!!", 0, nlink=1)
        )
        with self.assertRaises(ValueError):
            bootimg.cpio_entries(dup_cpio)
        with self.assertRaises(ValueError):
            bootimg.cpio_entries(b"070701short")

        # arm64 BL31 overlap check uses max(header image_size, len(raw)) so an undersized header
        # field cannot hide a kernel binary overlapping ATF.
        small_hdr_arm64 = (
            b"\x00" * 16
            + (16).to_bytes(8, "little")
            + b"\x00" * 32
            + bootimg.ARM64_IMAGE_MAGIC
            + b"\x00" * 4096
        )
        with self.assertRaises(SystemExit):
            bootimg.pack_boot_image(
                small_hdr_arm64,
                b"",
                bootimg.empty_cpio_gz(),
                kernel_addr=0x40080000,
                ramdisk_addr=0x44000000,
                second_addr=0x40F00000,
                tags_addr=0x43F00000,
                atf_base=0x40080100,
            )

    def test_f11_f16_hardening_report_waived_tautology_upstream_override_caps_and_counts(self):
        cfg_text = build_hardened_arm64_config().decode("utf-8")
        with tempfile.TemporaryDirectory() as td:
            td_p = pathlib.Path(td)
            # Custom --upstream-hardening setting CONFIG_BPF_UNPRIV_DEFAULT_OFF=y and CONFIG_CFI=y
            custom_up = td_p / "custom-upstream.config"
            custom_up.write_text("CONFIG_BPF_UNPRIV_DEFAULT_OFF=y\nCONFIG_CFI=y\n", encoding="utf-8")

            # 1. expected_results WAIVED must NOT copy actual from candidate cfg: when candidate cfg
            # improves CONFIG_CFI to y, it must be detected as IMPROVED rather than tautologically WAIVED;
            # and when candidate cfg sets CONFIG_CFI="weird", it must FAIL.
            exp_bl = {
                "board": "rook",
                "soc": "mt8163",
                "kernel_series": "6.18",
                "expected_results": {
                    "CONFIG_BPF_UNPRIV_DEFAULT_OFF": "PASS",
                    "CONFIG_CFI": "WAIVED",
                },
                "waivers": {
                    "CONFIG_CFI": "GCC build lacks Clang kCFI.",
                },
            }
            improved_cfg = cfg_text.replace("# CONFIG_CFI is not set", "CONFIG_CFI=y")
            errs_imp, rep_imp, struct_imp = hardening_report.generate_report(
                improved_cfg.encode("utf-8"),
                exp_bl,
                upstream_bytes=custom_up.read_bytes(),
                readme_text="CONFIG_CFI",
            )
            self.assertEqual(errs_imp, [], errs_imp)
            self.assertTrue(
                any("CONFIG_CFI" in imp for imp in struct_imp["baseline_diff"]["improvements"]),
                struct_imp["baseline_diff"],
            )
            # reference_summary counts must include NOTE and NA so categories sum to TOTAL.
            m_sum = re.search(
                r"reference_summary: OK=(\d+) WAIVED=(\d+) FAIL=(\d+) NOTE=(\d+) NA=(\d+) TOTAL=(\d+)",
                rep_imp,
            )
            self.assertIsNotNone(m_sum, rep_imp)
            nums = [int(m_sum.group(i)) for i in range(1, 7)]
            self.assertEqual(sum(nums[:5]), nums[5], rep_imp)

            weird_cfg = cfg_text.replace("# CONFIG_CFI is not set", "CONFIG_CFI=m")
            errs_weird, _, _ = hardening_report.generate_report(
                weird_cfg.encode("utf-8"),
                exp_bl,
                upstream_bytes=custom_up.read_bytes(),
                readme_text="CONFIG_CFI",
            )
            self.assertTrue(any("CONFIG_CFI" in e for e in errs_weird), errs_weird)

            # 2. Unknown expected_results verdict and empty {} baseline raise ValueError.
            with self.assertRaises(ValueError):
                hardening_report.normalize_baseline({"expected_results": {"CONFIG_BUG": "PAS"}})
            with self.assertRaises(ValueError):
                hardening_report.normalize_baseline({})

            # 3. Stale upstream_hardening field in documented_exceptions fails evaluate_config.
            stale_bl = json.loads(pathlib.Path(MAINLINE, "hardening-baseline-common.json").read_text("utf-8"))
            stale_bl["documented_exceptions"]["CONFIG_CFI"]["upstream_hardening"] = "m"
            errs_stale, _, _ = hardening_report.generate_report(
                cfg_text.encode("utf-8"),
                stale_bl,
                upstream_bytes=pathlib.Path(MAINLINE, "upstream-hardening-6.18.config").read_bytes(),
                readme_text=pathlib.Path(MAINLINE, "README.md").read_text("utf-8"),
            )
            self.assertTrue(any("CONFIG_CFI" in e and "upstream" in e for e in errs_stale), errs_stale)

            # 4. Corrupt JSON baseline and oversized (> 8 MiB) config.gz return 1 cleanly in main().
            bad_json = td_p / "bad.json"
            bad_json.write_text("{not-json", encoding="utf-8")
            cfg_file = td_p / "k.config"
            cfg_file.write_text(cfg_text, encoding="utf-8")
            self.assertEqual(
                hardening_report.main(["--baseline", str(bad_json), "--no-readme-check", str(cfg_file)]),
                1,
            )
            huge_gz = td_p / "huge-config.gz"
            huge_gz.write_bytes(gzip.compress(b"A" * (9 * 1024 * 1024), compresslevel=1))
            self.assertEqual(
                hardening_report.main(["--no-readme-check", str(huge_gz)]),
                1,
            )

    def test_f12_f16_f17_check_hardening_patch_context_scan_only_and_parser_edges(self):
        import check_source

        # Untouched ' ' context line in a patch hunk must NOT trigger world-writable failure.
        context_only_patch = (
            "diff --git a/drivers/foo.c b/drivers/foo.c\n"
            "--- a/drivers/foo.c\n"
            "+++ b/drivers/foo.c\n"
            "@@ -10,4 +10,5 @@\n"
            " \tproc_create(\"upstream_existing\", 0666, parent, &fops);\n"
            " \tint x = 0;\n"
            "+\tx = 1;\n"
            " \treturn x;\n"
        )
        self.assertEqual(check_hardening.scan_world_writable_text("0001-ctx.patch", context_only_patch), [])

        # --scan-only without --scan-dir must fail (SystemExit(2) from argparse.error).
        with self.assertRaises(SystemExit) as cm:
            check_hardening.main(["--scan-only"])
        self.assertNotEqual(cm.exception.code, 0)

        # dtb_compatibles rejects size_struct == 0 (< 4) even when off_struct + 4 <= len(dtb).
        zero_struct_fdt = (
            (0xD00DFEED).to_bytes(4, "big")
            + (48).to_bytes(4, "big")
            + (40).to_bytes(4, "big")  # off_struct = 40
            + (44).to_bytes(4, "big")  # off_strings = 44
            + b"\x00" * 16
            + (4).to_bytes(4, "big")   # size_strings = 4
            + (0).to_bytes(4, "big")   # size_struct = 0 (< 4!)
            + (1).to_bytes(4, "big")
            + b"\x00" * 4
        )
        with self.assertRaises(ValueError):
            bootimg.dtb_compatibles(zero_struct_fdt)

        # cpio_entries normalizes repeated '././' prefixes so '././init' collides with 'init'.
        dup_dot_cpio = (
            bootimg.newc_entry(1, "init", 0o100755, b"1")
            + bootimg.newc_entry(2, "././init", 0o100755, b"2")
            + bootimg.newc_entry(0, "TRAILER!!!", 0, nlink=1)
        )
        with self.assertRaises(ValueError):
            bootimg.cpio_entries(dup_dot_cpio)

        # check_source.run_cli rejects unknown --typo flags with exit code 2.
        rc = check_source.run_cli(
            ["check-source.py", "--unknown-flag", "a.tar.xz"],
            board_tag="donut",
            markers=[],
            ours=[],
        )
        self.assertEqual(rc, 2)


class EmmcWritesComparisonTests(unittest.TestCase):
    def _legacy_stat_line(self, sectors_written):
        # 11-field pre-4.18 /sys/block/mmcblk0/stat (merges discards into field 7)
        return "100 0 800 10 50 5 %d 20 0 15 30" % sectors_written

    def _mainline_stat_line(self, sectors_written, sectors_discarded=0):
        # 17-field Linux 6.18 /sys/block/mmcblk0/stat (field 7 writes, field 14 discards)
        return "100 0 800 10 50 5 %d 20 0 15 30 1 0 %d 5 2 1" % (
            sectors_written,
            sectors_discarded,
        )

    def test_legacy_trim_offset_and_ten_percent_threshold_pass_and_fail(self):
        # Baseline 4.9 soak over 24 h: 35.0 MiB real writes (71,680 sectors) PLUS a 1 GiB
        # scheduled fstrim (2,097,152 sectors = 1,073,741,824 bytes) recorded in flash_trimmed.
        trim_bytes = 1024 * 1024 * 1024
        trim_sectors = trim_bytes // 512
        base_text = "\n".join([
            "=== techo5-emmc-snapshot ===",
            "unit=show5-desk",
            "kernel=4.9.337-techo5",
            "boot_id=11111111-2222-3333-4444-555555555555",
            "uptime_s=600.0",
            "mmc_dev=mmcblk0",
            "mmc_stat=" + self._legacy_stat_line(10000),
            "flash_trimmed=",
            "=== techo5-emmc-snapshot ===",
            "unit=show5-desk",
            "kernel=4.9.337-techo5",
            "boot_id=11111111-2222-3333-4444-555555555555",
            "uptime_s=87000.0",
            "mmc_dev=mmcblk0",
            "mmc_stat=" + self._legacy_stat_line(10000 + 71680 + trim_sectors),
            "flash_trimmed=11111111-2222-3333-4444-555555555555 %d" % trim_bytes,
        ]) + "\n"

        # Candidate 6.18 soak over 24 h: 38.0 MiB writes (+8.57% <= +10.0%) + scheduled 1 GiB trim
        # in field 14 matching flash_trimmed -> PASS!
        cand_ok_text = "\n".join([
            "=== techo5-emmc-snapshot ===",
            "unit=show5-desk",
            "kernel=6.18.56-techo5-mt8163",
            "boot_id=aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
            "uptime_s=600.0",
            "mmc_dev=mmcblk0",
            "mmc_stat=" + self._mainline_stat_line(5000, 0),
            "flash_trimmed=",
            "=== techo5-emmc-snapshot ===",
            "unit=show5-desk",
            "kernel=6.18.56-techo5-mt8163",
            "boot_id=aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
            "uptime_s=87000.0",
            "mmc_dev=mmcblk0",
            "mmc_stat=" + self._mainline_stat_line(5000 + 77824, trim_sectors),
            "flash_trimmed=aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee %d" % trim_bytes,
        ]) + "\n"

        # Candidate 6.18 soak writing 39.0 MiB/day (+11.43% > +10.0%) -> FAIL!
        cand_over_text = cand_ok_text.replace(
            self._mainline_stat_line(5000 + 77824, trim_sectors),
            self._mainline_stat_line(5000 + 79872, trim_sectors),
        )

        with tempfile.TemporaryDirectory() as td:
            td_p = pathlib.Path(td)
            b_file = td_p / "base.txt"
            c_ok_file = td_p / "cand-ok.txt"
            c_over_file = td_p / "cand-over.txt"
            out_md = td_p / "report.md"
            out_json = td_p / "report.json"

            b_file.write_text(base_text, encoding="utf-8")
            c_ok_file.write_text(cand_ok_text, encoding="utf-8")
            c_over_file.write_text(cand_over_text, encoding="utf-8")

            rc_ok = compare_emmc_writes.main([
                "--baseline", str(b_file),
                "--candidate", str(c_ok_file),
                "--output", str(out_md),
                "--json", str(out_json),
            ])
            self.assertEqual(rc_ok, 0)
            res_ok = json.loads(out_json.read_text(encoding="utf-8"))
            self.assertAlmostEqual(res_ok["baseline"]["mib_per_day"], 35.0, places=2)
            self.assertAlmostEqual(res_ok["candidate"]["mib_per_day"], 38.0, places=2)
            self.assertEqual(res_ok["status"], "PASS")

            rc_over = compare_emmc_writes.main([
                "--baseline", str(b_file),
                "--candidate", str(c_over_file),
                "--json", str(out_json),
            ])
            self.assertEqual(rc_over, 1)
            res_over = json.loads(out_json.read_text(encoding="utf-8"))
            self.assertEqual(res_over["status"], "FAIL")
            self.assertTrue(any("exceeds baseline" in e for e in res_over["errors"]))

    def test_rejects_spontaneous_discard_different_unit_mid_soak_reboot_and_short_soak(self):
        base = compare_emmc_writes.compute_soak_from_snapshots(
            {"unit": "donut-1", "kernel": "4.4.22", "boot_id": "b1", "uptime_s": 100, "sectors_written": 1000},
            {"unit": "donut-1", "kernel": "4.4.22", "boot_id": "b1", "uptime_s": 86500, "sectors_written": 72680},
            "baseline",
        )

        # 1. Spontaneous unrecorded discard sectors on 6.18 (continuous `discard` mount bug) -> FAIL
        cand_discard = compare_emmc_writes.compute_soak_from_snapshots(
            {"unit": "donut-1", "kernel": "6.18.56", "boot_id": "b2", "uptime_s": 100,
             "sectors_written": 1000, "sectors_discarded": 0},
            {"unit": "donut-1", "kernel": "6.18.56", "boot_id": "b2", "uptime_s": 86500,
             "sectors_written": 70000, "sectors_discarded": 4096},
            "candidate",
        )
        errs, _, _ = compare_emmc_writes.compare_soaks(base, cand_discard)
        self.assertTrue(any("spontaneous discard" in e for e in errs), errs)

        # 2. Different unit -> FAIL
        cand_other_unit = compare_emmc_writes.compute_soak_from_snapshots(
            {"unit": "donut-2", "kernel": "6.18.56", "boot_id": "b2", "uptime_s": 100,
             "sectors_written": 1000, "sectors_discarded": 0},
            {"unit": "donut-2", "kernel": "6.18.56", "boot_id": "b2", "uptime_s": 86500,
             "sectors_written": 70000, "sectors_discarded": 0},
            "candidate",
        )
        errs2, _, _ = compare_emmc_writes.compare_soaks(base, cand_other_unit)
        self.assertTrue(any("unit mismatch" in e for e in errs2), errs2)

        # 3. Mid-soak reboot (boot_id changed) + short soak (< 24 h) -> FAIL
        cand_reboot_short = compare_emmc_writes.compute_soak_from_snapshots(
            {"unit": "donut-1", "kernel": "6.18.56", "boot_id": "b2", "uptime_s": 100,
             "sectors_written": 1000, "sectors_discarded": 0},
            {"unit": "donut-1", "kernel": "6.18.56", "boot_id": "b3", "uptime_s": 3700,
             "sectors_written": 4000, "sectors_discarded": 0},
            "candidate",
        )
        errs3, _, _ = compare_emmc_writes.compare_soaks(base, cand_reboot_short)
        self.assertTrue(any("rebooted mid-soak" in e for e in errs3), errs3)
        self.assertTrue(any("shorter than required minimum" in e for e in errs3), errs3)

        # 4. --print-capture-cmd outputs valid POSIX shell syntax.
        r = subprocess.run(["sh", "-n", "-c", compare_emmc_writes.CAPTURE_CMD], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)

    def test_f9_f10_emmc_capture_unit_boot_id_nan_and_mixed_fields(self):
        # CAPTURE_CMD must emit a non-sensitive hashed unit= line.
        self.assertIn("unit=", compare_emmc_writes.CAPTURE_CMD)

        # Missing unit on either run fails compare_soaks unless allow_different_unit=True.
        no_unit_a = compare_emmc_writes.compute_soak_from_snapshots(
            {"unit": "", "kernel": "4.9.337", "boot_id": "b1", "uptime_s": 10, "sectors_written": 100},
            {"unit": "", "kernel": "4.9.337", "boot_id": "b1", "uptime_s": 86410, "sectors_written": 60000},
            "baseline",
        )
        no_unit_b = compare_emmc_writes.compute_soak_from_snapshots(
            {"unit": "", "kernel": "6.18.56", "boot_id": "b2", "uptime_s": 10, "sectors_written": 100, "sectors_discarded": 0},
            {"unit": "", "kernel": "6.18.56", "boot_id": "b2", "uptime_s": 86410, "sectors_written": 60000, "sectors_discarded": 0},
            "candidate",
        )
        errs_unit, _, _ = compare_emmc_writes.compare_soaks(no_unit_a, no_unit_b)
        self.assertTrue(any("unit" in e for e in errs_unit), errs_unit)

        # Missing boot_id fails snapshot soak check.
        no_boot = compare_emmc_writes.compute_soak_from_snapshots(
            {"unit": "u1", "kernel": "6.18.56", "boot_id": "", "uptime_s": 10, "sectors_written": 100, "sectors_discarded": 0},
            {"unit": "u1", "kernel": "6.18.56", "boot_id": "", "uptime_s": 86410, "sectors_written": 60000, "sectors_discarded": 0},
            "candidate",
        )
        self.assertTrue(any("boot_id" in e for e in no_boot["errors"]), no_boot["errors"])

        # Mismatched stat field count (11 fields -> 17 fields) must not raise IndexError, and
        # backwards trimmed_bytes must record an error instead of silently clamping to 0.
        mixed = compare_emmc_writes.compute_soak_from_snapshots(
            {"unit": "u1", "kernel": "6.18.56", "boot_id": "b1", "uptime_s": 10,
             "mmc_stat": self._legacy_stat_line(100), "trimmed_bytes": 4096},
            {"unit": "u1", "kernel": "6.18.56", "boot_id": "b1", "uptime_s": 86410,
             "mmc_stat": self._mainline_stat_line(60000, 0), "trimmed_bytes": 1024},
            "candidate",
        )
        self.assertTrue(any("field count" in e for e in mixed["errors"]), mixed["errors"])
        self.assertTrue(any("trimmed_bytes" in e for e in mixed["errors"]), mixed["errors"])

        # NaN values and empty snapshot files must fail cleanly without IndexError or vacuous PASS.
        with self.assertRaises(ValueError):
            compare_emmc_writes.compute_soak_from_snapshots(
                {"unit": "u1", "kernel": "6.18.56", "boot_id": "b1", "uptime_s": "nan", "sectors_written": 100},
                {"unit": "u1", "kernel": "6.18.56", "boot_id": "b1", "uptime_s": 86410, "sectors_written": 200},
                "candidate",
            )
        with tempfile.TemporaryDirectory() as td:
            empty_p = os.path.join(td, "empty.txt")
            pathlib.Path(empty_p).write_text("# comment only\n", encoding="utf-8")
            self.assertEqual(
                compare_emmc_writes.main(["--baseline-start", empty_p, "--baseline-end", empty_p,
                                          "--candidate-start", empty_p, "--candidate-end", empty_p]),
                1,
            )


class BootShSettleGateTests(unittest.TestCase):
    def test_boot_sh_sets_hardening_sysctls_and_gates_trial_settle_on_security_check(self):
        boot_sh_path = pathlib.Path(REPO, "tools", "linux", "rootfs", "etc", "techo5", "boot.sh")
        lib_sh_path = pathlib.Path(REPO, "tools", "linux", "techo5-lib.sh")
        boot_text = boot_sh_path.read_text(encoding="utf-8")

        # Parse check on modified boot.sh
        syntax = subprocess.run(["sh", "-n", str(boot_sh_path)], capture_output=True, text=True)
        self.assertEqual(syntax.returncode, 0, syntax.stderr)

        # Confirm boot.sh sets kptr_restrict, dmesg_restrict, yama/ptrace_scope, sysrq=0, ctrl-alt-del=0
        for needle in (
            "/proc/sys/kernel/dmesg_restrict",
            "/proc/sys/kernel/kptr_restrict",
            "/proc/sys/kernel/yama/ptrace_scope",
            "/proc/sys/kernel/ctrl-alt-del",
            "/proc/sys/kernel/sysrq",
        ):
            self.assertIn(needle, boot_text)

        with tempfile.TemporaryDirectory() as td:
            td_p = pathlib.Path(td)
            pass_daemon = td_p / "techo5-pass"
            fail_daemon = td_p / "techo5-fail"
            boot_log = td_p / "boot.log"
            sec_last = td_p / "security-check.last"
            cmdline = td_p / "cmdline"
            osrel = td_p / "osrelease"
            kstate = td_p / "kernel-state"
            sec_dir = td_p / "security"
            sec_dir.mkdir()
            (sec_dir / "baseline-donut.json").write_text("{}", encoding="utf-8")
            cmdline.write_text("console=ttyS0 ab.slot=b\n", encoding="utf-8")
            osrel.write_text("6.18.56-techo5-donut\n", encoding="utf-8")
            kstate.write_text("trial 2\n", encoding="utf-8")

            pass_daemon.write_text(
                '#!/bin/sh\n[ "$3" = --has-baseline ] && exit 0\n[ "$1" = tools ] && [ "$2" = security-check ] && [ "$3" = --settle-gate ] && [ "$4" = --require-mainline ] && exit 0\nexit 1\n',
                encoding="utf-8",
            )
            fail_daemon.write_text(
                '#!/bin/sh\n[ "$3" = --has-baseline ] && exit 0\necho "FAIL sysctl_kernel" >&2\nexit 1\n',
                encoding="utf-8",
            )
            pass_daemon.chmod(0o755)
            fail_daemon.chmod(0o755)

            harness = """
            set -e
            . "{lib_sh}"
            eval "$(sed -n '/^t5_has_security_gate() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^t5_security_ok() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^trial_security() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^t5_hw_there() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^t5_kernel_works() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^t5_kernel_trial_ok() {{/,/^}}/p' "{boot_sh}")"
            ip() {{ echo "default via 198.51.100.1 dev wlan0"; }}
            HW_WAIT="{cmdline}"
            T5_CMDLINE="{cmdline}"
            T5_OSRELEASE="{osrel}"
            T5_KERNEL_STATE="{kstate}"
            T5_SECURITY_DIR="{sec_dir}"
            T5_BOOT_LOG="{boot_log}"
            T5_SECURITY_LAST="{sec_last}"

            T5_DAEMON="{pass_daemon}"
            t5_kernel_works
            t5_kernel_trial_ok
            trial_security

            T5_DAEMON="{fail_daemon}"
            if t5_kernel_trial_ok; then echo "kernel_trial_ok unexpectedly passed"; exit 1; fi
            if trial_security; then echo "trial_security unexpectedly passed"; exit 1; fi
            """.format(
                lib_sh=lib_sh_path,
                boot_sh=boot_sh_path,
                cmdline=cmdline,
                osrel=osrel,
                kstate=kstate,
                sec_dir=sec_dir,
                boot_log=boot_log,
                sec_last=sec_last,
                pass_daemon=pass_daemon,
                fail_daemon=fail_daemon,
            )
            res = subprocess.run(["sh", "-c", harness], capture_output=True, text=True)
            self.assertEqual(res.returncode, 0, res.stdout + res.stderr)

    def test_b1_b2_b3_boot_sh_bpf_sysctl_non_gating_today_and_bounded_retries(self):
        boot_sh_path = pathlib.Path(REPO, "tools", "linux", "rootfs", "etc", "techo5", "boot.sh")
        lib_sh_path = pathlib.Path(REPO, "tools", "linux", "techo5-lib.sh")
        boot_text = boot_sh_path.read_text(encoding="utf-8")

        # B1: unprivileged_bpf_disabled set (2 with fallback to 1), and /run must NOT set a size=
        # cap (raw mic dumps, wake clips, and add-on runtime state live under /run).
        self.assertIn("/proc/sys/kernel/unprivileged_bpf_disabled", boot_text)
        for ln in boot_text.splitlines():
            s = ln.strip()
            if s.startswith("#") or "mount" not in s:
                continue
            if re.search(r"\s/run(?:\s|$)", s):
                self.assertNotIn("size=", s, "boot.sh must not cap /run tmpfs size: %s" % s)
                self.assertNotIn("remount", s, "boot.sh must not remount /run with a cap: %s" % s)

        with tempfile.TemporaryDirectory() as td:
            td_p = pathlib.Path(td)
            calls_log = td_p / "daemon-calls.log"
            boot_log = td_p / "boot.log"
            sec_last = td_p / "security-check.last"
            osrel = td_p / "osrelease"
            cmdline = td_p / "cmdline"
            kstate = td_p / "kernel-state"
            sec_dir = td_p / "security"
            sec_dir.mkdir()

            # Stub daemon whose security-check ALWAYS fails (and logs every invocation).
            daemon = td_p / "techo5-stub"
            daemon.write_text(
                "#!/bin/sh\n"
                "[ \"$3\" = --has-baseline ] && exit 0\n"
                "echo \"$*\" >> \"" + str(calls_log) + "\"\n"
                "if [ \"$1\" = tools ] && [ \"$2\" = security-check ]; then\n"
                "  echo \"FAIL sysctl_kernel: simulated regression\"\n"
                "  exit 1\n"
                "fi\n"
                "exit 0\n",
                encoding="utf-8",
            )
            daemon.chmod(0o755)

            # 1. Today's 4.9 U-Boot A/B unit (ab.slot=b, osrelease 4.9.337, NO baseline*.json):
            # trial_security MUST return 0 without calling security-check!
            cmdline.write_text("console=ttyS0 ab.slot=b\n", encoding="utf-8")
            osrel.write_text("4.9.337-techo5\n", encoding="utf-8")
            kstate.write_text("good\n", encoding="utf-8")
            boot_log.write_text("", encoding="utf-8")

            # 2. Today's athena/Skylight 6.18.20 WITHOUT baseline*.json (even on kernel trial):
            # trial_security and kernel settle gate MUST NOT run security-check!
            # 3. Mainline 6.18.56 WITH baseline-donut.json on steady-state non-trial ('good') boot:
            # must NOT block kernel apply!
            # 4. Mainline 6.18.56 WITH baseline-donut.json on 'trial 2' boot:
            # MUST run `tools security-check --settle-gate --require-mainline` and append 0 bytes to
            # boot.log across 5 intermediate retries!
            script = """
            set -e
            . "{lib_sh}"
            eval "$(sed -n '/^t5_has_security_gate() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^t5_security_ok() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^trial_security() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^t5_hw_there() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^t5_kernel_works() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^t5_kernel_trial_ok() {{/,/^}}/p' "{boot_sh}")"
            ip() {{ echo "default via 198.51.100.1 dev wlan0"; }}
            HW_WAIT="{cmdline}"
            T5_CMDLINE="{cmdline}"
            T5_OSRELEASE="{osrel}"
            T5_SECURITY_DIR="{sec_dir}"
            T5_KERNEL_STATE="{kstate}"
            T5_BOOT_LOG="{boot_log}"
            T5_SECURITY_LAST="{sec_last}"
            T5_DAEMON="{daemon}"

            # Case 1: 4.9 U-Boot A/B without baseline -> trial_security passes, 0 daemon calls
            trial_security

            # Case 2: 6.18.20 athena/Skylight without baseline (even with kernel state = trial 2) -> passes, 0 calls
            echo "6.18.20-techo5" > "{osrel}"
            echo "trial 2" > "{kstate}"
            trial_security
            t5_kernel_trial_ok

            # Case 3: 6.18.56 WITH baseline-donut.json, but steady-state kernel state = good -> t5_kernel_trial_ok passes!
            echo "6.18.56-techo5-donut" > "{osrel}"
            echo '{{}}' > "{sec_dir}/baseline-donut.json"
            echo "good" > "{kstate}"
            t5_kernel_trial_ok

            # Case 4: 6.18.56 WITH baseline-donut.json AND kernel state = trial 2 -> fails across 5 retries,
            # passes --require-mainline, and appends 0 bytes to boot.log!
            echo "trial 2" > "{kstate}"
            for i in 1 2 3 4 5; do
                if t5_kernel_trial_ok; then echo "expected kernel trial gate failure"; exit 1; fi
                if trial_security; then echo "expected slot trial gate failure"; exit 1; fi
            done
            """.format(
                lib_sh=lib_sh_path,
                boot_sh=boot_sh_path,
                cmdline=cmdline,
                osrel=osrel,
                sec_dir=sec_dir,
                kstate=kstate,
                boot_log=boot_log,
                sec_last=sec_last,
                daemon=daemon,
            )
            res = subprocess.run(["sh", "-c", script], capture_output=True, text=True)
            self.assertEqual(res.returncode, 0, res.stdout + res.stderr)
            self.assertEqual(boot_log.read_text(encoding="utf-8"), "")
            calls = calls_log.read_text(encoding="utf-8").strip().splitlines()
            self.assertEqual(len(calls), 10, calls)
            self.assertTrue(all("--settle-gate" in c and "--require-mainline" in c for c in calls), calls)

    def test_kernel_update_loop_steady_state_apply_and_bounded_trial_timeout(self):
        boot_sh_path = pathlib.Path(REPO, "tools", "linux", "rootfs", "etc", "techo5", "boot.sh")
        boot_text = boot_sh_path.read_text(encoding="utf-8")

        # Extract the real KERNEL_UPDATE block and its helper definitions from boot.sh.
        start_marker = "# t5_has_security_gate:"
        end_marker = "# Anything of the owner's"
        s_idx = boot_text.index(start_marker)
        e_idx = boot_text.index(end_marker)
        section = boot_text[s_idx:e_idx]
        # Strip only the slot-trial background subshell '( s=$(cat /run/techo5/slot ... done ) &' so we
        # run the real KERNEL_UPDATE block synchronously (`wait`) against temporary files.
        slot_sub_start = section.index("\n(\n\ts=$(cat /run/techo5/slot")
        slot_sub_end = section.index("\n) &\n", slot_sub_start) + len("\n) &\n")
        # t5_busy stands before the network keeper, which uses it as well.
        b_idx = boot_text.index("\nBUSY_LIMIT=")
        busy = boot_text[b_idx:boot_text.index("\n}\n", b_idx) + 3]
        k_section = busy + section[:slot_sub_start] + "\n" + section[slot_sub_end:]

        with tempfile.TemporaryDirectory() as td:
            td_p = pathlib.Path(td)
            run_dir = td_p / "run"
            (run_dir / "techo5").mkdir(parents=True)
            (run_dir / "techo5" / "slot").write_text("a\n", encoding="utf-8")
            store_slots = td_p / "store" / "slots"
            store_slots.mkdir(parents=True)
            (store_slots / "a.state").write_text("good\n", encoding="utf-8")
            proc_dir = td_p / "proc"
            (proc_dir / "42").mkdir(parents=True)
            (proc_dir / "42" / "stat").write_text("42 (techo5) S 1 42 42 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 100\n", encoding="utf-8")
            (proc_dir / "42" / "comm").write_text("techo5\n", encoding="utf-8")
            uptime_f = proc_dir / "uptime"
            logdir = td_p / "logdir"
            logdir.mkdir()
            sec_dir = td_p / "security"
            sec_dir.mkdir()
            (sec_dir / "baseline-athena.json").write_text("{}", encoding="utf-8")
            osrel = td_p / "osrelease"
            osrel.write_text("6.18.56-techo5-athena\n", encoding="utf-8")
            kstate = td_p / "kernel-state"
            calls_log = td_p / "calls.log"
            reboots_log = td_p / "reboots.log"

            daemon = td_p / "techo5"
            daemon.write_text(
                "#!/bin/sh\n"
                "[ \"$3\" = --has-baseline ] && exit 0\n"
                "echo \"$*\" >> \"" + str(calls_log) + "\"\n"
                "if [ \"$1\" = tools ] && [ \"$2\" = security-check ]; then\n"
                "  echo \"overall: FAIL (10 passed, 1 skipped, 1 failed)\"\n"
                "  echo \"FAIL sysctl_kernel [security] simulated failure\"\n"
                "  exit 1\n"
                "fi\n"
                "exit 0\n",
                encoding="utf-8",
            )
            daemon.chmod(0o755)

            rewritten = (
                k_section
                .replace("/usr/local/bin/techo5", str(daemon))
                .replace("/run/", str(run_dir) + "/")
                .replace("/store/", str(td_p / "store") + "/")
                .replace("/proc/", str(proc_dir) + "/")
            )

            # 1. Steady-state non-trial boot (kernel/state = good): even with failing security-check,
            # `tools kernel apply` runs and the loop exits cleanly!
            kstate.write_text("good\n", encoding="utf-8")
            uptime_f.write_text("400.0 0.0\n", encoding="utf-8")
            harness_good = (
                "set -e\n"
                "KERNEL_UPDATE=1\n"
                "T5_TEST=1\n"
                "T5_KERNEL_DIR=\"" + str(td_p / "kernel-dir") + "\"\n"
                "TRIAL_SETTLE=300\n"
                "TRIAL_TIMEOUT=900\n"
                "LOGDIR=\"" + str(logdir) + "\"\n"
                "T5_DAEMON=\"" + str(daemon) + "\"\n"
                "T5_OSRELEASE=\"" + str(osrel) + "\"\n"
                "T5_SECURITY_DIR=\"" + str(sec_dir) + "\"\n"
                "T5_KERNEL_STATE=\"" + str(kstate) + "\"\n"
                "T5_BOOT_LOG=\"" + str(run_dir / "boot.log") + "\"\n"
                "T5_SECURITY_LAST=\"" + str(run_dir / "techo5" / "security-check.last") + "\"\n"
                "log() { echo \"$*\" >> \"" + str(run_dir / "boot.log") + "\"; }\n"
                "sleep() { :; }\n"
                "pidof() { echo 42; }\n"
                "ip() { echo 'default via 198.51.100.1 dev wlan0'; }\n"
                "sync() { :; }\n"
                "reboot() { echo rebooted >> \"" + str(reboots_log) + "\"; }\n"
                + rewritten + "\nwait\n"
            )
            res1 = subprocess.run(["sh", "-c", harness_good], capture_output=True, text=True, timeout=5)
            self.assertEqual(res1.returncode, 0, res1.stdout + res1.stderr)
            good_calls = calls_log.read_text(encoding="utf-8").splitlines()
            self.assertIn("tools kernel apply", good_calls)
            self.assertFalse(any("security-check" in c for c in good_calls), good_calls)

            # 2. Baselined mainline trial boot (kernel/state = trial 2) where security-check fails:
            # advances uptime by 200s per sleep until >= TRIAL_TIMEOUT (900s), does NOT settle,
            # logs failure summary once at timeout, calls reboot, and exits!
            calls_log.write_text("", encoding="utf-8")
            (run_dir / "boot.log").write_text("", encoding="utf-8")
            kstate.write_text("trial 2\n", encoding="utf-8")
            uptime_f.write_text("350.0 0.0\n", encoding="utf-8")
            harness_trial = harness_good.replace(
                "sleep() { :; }",
                "sleep() { cur=$(cut -d. -f1 \"" + str(uptime_f) + "\"); echo \"$((cur+200)).0 0.0\" > \"" + str(uptime_f) + "\"; }",
            )
            res2 = subprocess.run(["sh", "-c", harness_trial], capture_output=True, text=True, timeout=5)
            self.assertEqual(res2.returncode, 0, res2.stdout + res2.stderr)
            trial_calls = calls_log.read_text(encoding="utf-8").splitlines()
            self.assertNotIn("tools kernel settled", trial_calls)
            self.assertTrue(any("security-check --settle-gate --require-mainline" in c for c in trial_calls), trial_calls)
            self.assertEqual(reboots_log.read_text(encoding="utf-8").strip(), "rebooted")
            final_log = (run_dir / "boot.log").read_text(encoding="utf-8")
            self.assertEqual(final_log.count("FAIL sysctl_kernel"), 1, final_log)


class SecurityDocsProofMapTests(unittest.TestCase):
    def test_security_doc_maps_every_claim_to_existing_repo_files_and_states_scope(self):
        sec_doc = pathlib.Path(REPO, "docs", "security.md")
        self.assertTrue(sec_doc.is_file(), "docs/security.md missing")
        text = sec_doc.read_text(encoding="utf-8")

        self.assertIn("Out of scope (physical access)", text)
        self.assertIn("kaeru", text)
        self.assertIn("security_check", text)

        # Every concrete repo file/dir path (without `<...>` placeholders) cited in docs/security.md must exist.
        refs = set(re.findall(r"`((?:tools|echod|docs)/[^`\s]+)`", text))
        self.assertGreaterEqual(len(refs), 10)
        for rel in sorted(refs):
            if "<" in rel or "*" in rel:
                continue
            target = pathlib.Path(REPO, rel.rstrip("/"))
            self.assertTrue(target.exists(), "docs/security.md references missing path: %s" % rel)

        # Finding 13 & 14: docs/security.md and all security tooling must not cite phantom Rule 11 /
        # Rule 12 not present in docs/mainline-plan.md, and docs/security.md must distinguish planned
        # per-board build/release integration.
        plan_text = pathlib.Path(REPO, "docs", "mainline-plan.md").read_text(encoding="utf-8")
        if "11." not in plan_text:
            for rel_check in (
                "docs/security.md",
                "tools/linux/mainline/hardening_report.py",
                "tools/linux/mainline/check_hardening.py",
                "tools/linux/mainline/compare_emmc_writes.py",
                "tools/linux/mainline/README.md",
                "tools/linux/rootfs/etc/techo5/boot.sh",
                "echod/internal/lib/seccheck/baseline.go",
                "echod/internal/cli/echod/securitycheck.go",
            ):
                body = pathlib.Path(REPO, rel_check).read_text(encoding="utf-8")
                self.assertNotRegex(body, r"Rules?\s+11\b", rel_check)
                self.assertNotRegex(body, r"Rule\s+12\b", rel_check)
        self.assertIn("planned", text.lower())

    def test_go_and_python_expected_results_desired_parity(self):
        # Parse referenceDesired from baseline.go and verify every symbol in upstream-hardening-6.18.config
        # and hardening_report.REFERENCE_CHECKS resolves to the same desired values in Go and Python.
        go_text = pathlib.Path(REPO, "echod", "internal", "lib", "seccheck", "baseline.go").read_text("utf-8")
        go_map = {}
        for m in re.finditer(r'"(CONFIG_[A-Z0-9_]+)"\s*:\s*\{([^}]+)\}', go_text):
            sym = m.group(1)
            # Only capture entries from referenceDesired (before DefaultMainlineBaseline).
            if sym not in go_map:
                vals = re.findall(r'"((?:[^"\\]|\\.)*)"', m.group(2))
                go_map[sym] = [v.replace('\\"', '"') for v in vals]

        up_cfg = check_hardening.parse_config(
            pathlib.Path(MAINLINE, "upstream-hardening-6.18.config").read_bytes()
        )
        all_syms = sorted(set(up_cfg) | {s for s, *_ in hardening_report.REFERENCE_CHECKS})
        norm = hardening_report.normalize_baseline(
            {"expected_results": {s: "PASS" for s in all_syms}},
            up_cfg=up_cfg,
        )
        for sym in all_syms:
            if sym in norm["required_disabled"]:
                py_want = ["n"]
            elif sym in norm["required_values"]:
                py_want = [norm["required_values"][sym]]
            else:
                raw_en = norm["required_enabled"][sym]
                py_want = list(raw_en) if isinstance(raw_en, list) else [raw_en]
            self.assertIn(sym, go_map, "missing %s in baseline.go referenceDesired" % sym)
            self.assertEqual(go_map[sym], py_want, "Go vs Python desired mismatch for %s" % sym)

    def test_gate_off_when_only_another_boards_baseline_ships(self):
        # A rootfs shared by several boards may carry another board's baseline: the gate asks the
        # daemon (--has-baseline) and stays off when it says no, so security-check never runs.
        boot_sh_path = pathlib.Path(REPO, "tools", "linux", "rootfs", "etc", "techo5", "boot.sh")
        lib_sh_path = pathlib.Path(REPO, "tools", "linux", "techo5-lib.sh")
        with tempfile.TemporaryDirectory() as td:
            td_p = pathlib.Path(td)
            sec_dir = td_p / "security"
            sec_dir.mkdir()
            (sec_dir / "baseline-cronos.json").write_text("{}", encoding="utf-8")
            osrel = td_p / "osrelease"
            osrel.write_text("6.18.56-techo5-crown\n", encoding="utf-8")
            calls = td_p / "calls.log"
            daemon = td_p / "techo5"
            daemon.write_text(
                "#!/bin/sh\n"
                "echo \"$*\" >> \"" + str(calls) + "\"\n"
                "[ \"$3\" = --has-baseline ] && exit 3\n"
                "exit 1\n",
                encoding="utf-8",
            )
            daemon.chmod(0o755)
            script = """
            set -e
            . "{lib_sh}"
            eval "$(sed -n '/^t5_has_security_gate() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^t5_security_ok() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^trial_security() {{/,/^}}/p' "{boot_sh}")"
            T5_OSRELEASE="{osrel}"
            T5_SECURITY_DIR="{sec_dir}"
            T5_DAEMON="{daemon}"
            T5_SECURITY_LAST="{td}/last"
            if t5_has_security_gate; then echo "gate on for another board's baseline"; exit 1; fi
            trial_security
            """.format(lib_sh=lib_sh_path, boot_sh=boot_sh_path, osrel=osrel, sec_dir=sec_dir,
                       daemon=daemon, td=td)
            res = subprocess.run(["sh", "-c", script], capture_output=True, text=True)
            self.assertEqual(res.returncode, 0, res.stdout + res.stderr)
            logged = calls.read_text(encoding="utf-8").split("\n")
            self.assertTrue(all("--settle-gate" not in l for l in logged), logged)
            self.assertIn("tools security-check --has-baseline", logged)

    def test_gate_fails_closed_when_the_daemon_cannot_answer(self):
        # A baseline ships and the daemon crashes (or is missing) when asked: the gate holds and the
        # trial is not settled, so the previous kernel or slot comes back.
        boot_sh_path = pathlib.Path(REPO, "tools", "linux", "rootfs", "etc", "techo5", "boot.sh")
        lib_sh_path = pathlib.Path(REPO, "tools", "linux", "techo5-lib.sh")
        for kind in ("crash", "missing"):
            with tempfile.TemporaryDirectory() as td:
                td_p = pathlib.Path(td)
                sec_dir = td_p / "security"
                sec_dir.mkdir()
                (sec_dir / "baseline-cronos.json").write_text("{}", encoding="utf-8")
                osrel = td_p / "osrelease"
                osrel.write_text("6.18.56-techo5-cronos\n", encoding="utf-8")
                daemon = td_p / "techo5"
                if kind == "crash":
                    daemon.write_text("#!/bin/sh\nkill -SEGV $$\n", encoding="utf-8")
                    daemon.chmod(0o755)
                script = """
                . "{lib_sh}"
                eval "$(sed -n '/^t5_has_security_gate() {{/,/^}}/p' "{boot_sh}")"
                eval "$(sed -n '/^t5_security_ok() {{/,/^}}/p' "{boot_sh}")"
                eval "$(sed -n '/^trial_security() {{/,/^}}/p' "{boot_sh}")"
                T5_OSRELEASE="{osrel}"
                T5_SECURITY_DIR="{sec_dir}"
                T5_DAEMON="{daemon}"
                T5_SECURITY_LAST="{td}/last"
                t5_has_security_gate || {{ echo "gate off although the daemon could not answer"; exit 1; }}
                if trial_security; then echo "trial settled unchecked"; exit 1; fi
                exit 0
                """.format(lib_sh=lib_sh_path, boot_sh=boot_sh_path, osrel=osrel, sec_dir=sec_dir,
                           daemon=daemon, td=td)
                res = subprocess.run(["sh", "-c", script], capture_output=True, text=True)
                self.assertEqual(res.returncode, 0, kind + ": " + res.stdout + res.stderr)

    def test_a_hung_daemon_is_bounded_and_holds_the_trial(self):
        # The daemon hangs when asked: both calls end at T5_SECURITY_TIMEOUT, the gate holds and the
        # trial is not settled, within seconds rather than never.
        import time
        boot_sh_path = pathlib.Path(REPO, "tools", "linux", "rootfs", "etc", "techo5", "boot.sh")
        lib_sh_path = pathlib.Path(REPO, "tools", "linux", "techo5-lib.sh")
        with tempfile.TemporaryDirectory() as td:
            td_p = pathlib.Path(td)
            sec_dir = td_p / "security"
            sec_dir.mkdir()
            (sec_dir / "baseline-cronos.json").write_text("{}", encoding="utf-8")
            osrel = td_p / "osrelease"
            osrel.write_text("6.18.56-techo5-cronos\n", encoding="utf-8")
            daemon = td_p / "techo5"
            daemon.write_text("#!/bin/sh\nexec sleep 600\n", encoding="utf-8")
            daemon.chmod(0o755)
            script = """
            . "{lib_sh}"
            eval "$(sed -n '/^t5_has_security_gate() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^t5_security_ok() {{/,/^}}/p' "{boot_sh}")"
            eval "$(sed -n '/^trial_security() {{/,/^}}/p' "{boot_sh}")"
            T5_OSRELEASE="{osrel}"
            T5_SECURITY_DIR="{sec_dir}"
            T5_DAEMON="{daemon}"
            T5_SECURITY_LAST="{td}/last"
            T5_SECURITY_TIMEOUT=1
            t5_has_security_gate || {{ echo "gate off with a hung daemon"; exit 1; }}
            if trial_security; then echo "trial settled with a hung daemon"; exit 1; fi
            exit 0
            """.format(lib_sh=lib_sh_path, boot_sh=boot_sh_path, osrel=osrel, sec_dir=sec_dir,
                       daemon=daemon, td=td)
            t0 = time.monotonic()
            res = subprocess.run(["sh", "-c", script], capture_output=True, text=True, timeout=60)
            self.assertEqual(res.returncode, 0, res.stdout + res.stderr)
            self.assertLess(time.monotonic() - t0, 20, "the hung daemon was not cut off")

    def test_slot_trial_retries_a_failed_reboot(self):
        # main's slot trial goes round again when reboot returns: no exit after it.
        boot = pathlib.Path(REPO, "tools", "linux", "rootfs", "etc", "techo5", "boot.sh").read_text(encoding="utf-8")
        i = boot.index('slot $s: security-check failed within')
        j = boot.index("reboot\n", i)
        self.assertFalse(boot[j:j + 40].split("\n")[1].strip().startswith("exit"), boot[j:j + 60])


if __name__ == "__main__":
    unittest.main()
