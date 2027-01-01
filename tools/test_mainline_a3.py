#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Offline unit and recipe verification suite for Stage A3 (Echo Show 5 2nd gen "cronos"
on mainline Linux 6.18.56, multi-glass ST7701 + #494 hooks, amazon-gating / gpio-privacy,
btmtksdio MT7668 prep, multi-DTB boot image packing, and per-board hardening baseline).

Run:
    python3 -B tools/test_mainline_a3.py -v
"""
from __future__ import annotations

import gzip
import importlib.util
import os
import re
import shutil
import stat
import struct
import subprocess
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path

sys.dont_write_bytecode = True

TOOLS_DIR = Path(__file__).resolve().parent
REPO_ROOT = TOOLS_DIR.parent
KERNEL_DIR = TOOLS_DIR / "linux" / "mt8163" / "kernel"
MAINLINE_DIR = TOOLS_DIR / "linux" / "mainline"

# Expected 11 stock LK board revisions on cronos (from downstream cronos_defconfig
# CONFIG_BUILD_ARM_APPENDED_DTB_IMAGE_NAMES).
CRONOS_REVISIONS = {
    "mt8163-amazon-cronos.dts": "pvt",
    "mt8163-amazon-cronos-v4.1.dts": "pvt_4_1",
    "mt8163-amazon-cronos-v4.2.dts": "pvt_4_2",
    "mt8163-amazon-cronos-v4.3.dts": "pvt_4_3",
    "mt8163-amazon-cronos-dvt.dts": "dvt",
    "mt8163-amazon-cronos-v3.1.dts": "dvt_3_1",
    "mt8163-amazon-cronos-v3.2.dts": "dvt_3_2",
    "mt8163-amazon-cronos-v3.3.dts": "dvt_3_3",
    "mt8163-amazon-cronos-evt.dts": "evt",
    "mt8163-amazon-cronos-hvt.dts": "hvt",
    "mt8163-amazon-cronos-proto.dts": "proto",
}

# Exact ST7701S glass variants and active step counts (excluding REGFLAG_END_OF_TABLE)
# from Amazon's show5g2 (cronos) and show5 (checkers) GPL LCM drivers.
EXPECTED_ST7701_VARIANTS = {
    # cronos (4 ST7701S glass variants)
    "st7701s_wsvga_dsi_vdo_cronos_st_truly": 40,
    "st7701s_wsvga_dsi_vdo_cronos_st_kd_inx": 38,
    "st7701s_wsvga_dsi_vdo_cronos_st_kd_hsd": 42,
    "st7701s_wsvga_dsi_vdo_cronos_st_kd_boe": 45,
    # checkers (all 6 ST7701S glass variants, each with its own true length)
    "st7701s_wsvga_dsi_vdo_checkers_st_truly": 37,
    "st7701s_wsvga_dsi_vdo_checkers_st_kd_ctp": 40,
    "st7701s_wsvga_dsi_vdo_checkers_st_kd_inx": 38,
    "st7701s_wsvga_dsi_vdo_checkers_st_kd_hsd": 42,
    "st7701s_wsvga_dsi_vdo_checkers_st_protokd": 40,
    "st7701s_wsvga_dsi_vdo_checkers_st_inx": 38,
}


def load_mod(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, str(path))
    assert spec and spec.loader, f"Cannot load {path}"
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def find_ktree() -> Path | None:
    """Locate an unpacked linux-6.18.56 reference tree or tarball if available locally."""
    for cand in (
        REPO_ROOT / "build" / "linux-6.18.56-ref",
        REPO_ROOT / "refs" / "linux-6.18.56",
        REPO_ROOT.parent / "techo5" / "refs" / "linux-6.18.56",
    ):
        if (cand / "Makefile").is_file():
            return cand
    return None


def find_ktar() -> Path | None:
    for cand in (
        REPO_ROOT / "linux-6.18.56.tar.xz",
        REPO_ROOT.parent / "techo5" / "linux-6.18.56.tar.xz",
    ):
        if cand.is_file():
            return cand
    return None


def stage_patched_subset() -> Path:
    """Apply all patches in tools/linux/mt8163/kernel/patches/ onto a clean temp subset."""
    patches = sorted((KERNEL_DIR / "patches").glob("*.patch"))
    if not patches:
        raise AssertionError(f"No patches in {KERNEL_DIR / 'patches'}")

    modified: set[str] = set()
    created: set[str] = set()
    for p in patches:
        lines = p.read_text(encoding="utf-8").splitlines()
        for i, line in enumerate(lines):
            if line == "--- /dev/null" and i + 1 < len(lines) and lines[i + 1].startswith("+++ b/"):
                created.add(lines[i + 1][6:].strip())
            elif line.startswith("--- a/"):
                rel = line[6:].strip()
                if rel not in created:
                    modified.add(rel)

    tmp = Path(tempfile.mkdtemp(prefix="techo5-a3-test-"))
    ktree = find_ktree()
    ktar = find_ktar()
    try:
        if ktree is not None:
            for rel in sorted(modified):
                src = ktree / rel
                if not src.is_file():
                    raise AssertionError(f"Missing target in 6.18.56 ktree: {rel}")
                dst = tmp / rel
                dst.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(src, dst)
        elif ktar is not None:
            wanted = {f"linux-6.18.56/{r}": r for r in modified}
            with tarfile.open(ktar, "r:xz") as tf:
                for m in tf:
                    rel = wanted.get(m.name)
                    if rel:
                        dst = tmp / rel
                        dst.parent.mkdir(parents=True, exist_ok=True)
                        fobj = tf.extractfile(m)
                        assert fobj is not None
                        dst.write_bytes(fobj.read())
        else:
            shutil.rmtree(tmp, ignore_errors=True)
            raise unittest.SkipTest("Neither linux-6.18.56 tree nor tarball present locally")

        for p in patches:
            res = subprocess.run(
                ["patch", "-d", str(tmp), "-p1", "--fuzz=0", "--no-backup-if-mismatch", "-s"],
                input=p.read_bytes(),
                capture_output=True,
            )
            if res.returncode != 0:
                raise AssertionError(
                    f"Patch {p.name} failed:\n{res.stdout.decode()}\n{res.stderr.decode()}"
                )
        return tmp
    except Exception:
        shutil.rmtree(tmp, ignore_errors=True)
        raise


def supply_nodes() -> list:
    """The CPU supply every MT8163 tree must carry, with its pin controller: the recipe test's own nodes."""
    return load_mod("a3_test_recipe", KERNEL_DIR / "test_recipe.py").VPROC_NODES


def amp_nodes() -> list:
    """supply_nodes() and, on checkers and crown, the speaker amplifier held off until the sound driver has it."""
    pin = struct.pack(">I", 35 << 8)  # GPIO 35 in GPIO mode
    return supply_nodes() + [
        ("/pio/extamp-off-pins", {"phandle": struct.pack(">I", 0x62)}),
        ("/pio/extamp-off-pins/pins", {"pinmux": pin, "output-high": b""}),
        ("/regulator-extamp-off", {"compatible": b"regulator-fixed\0", "pinctrl-names": b"default\0",
                                   "pinctrl-0": struct.pack(">I", 0x62)}),
        ("/sound", {"amzn,active-low-extamp-switch": b"", "extamp-gpios": struct.pack(">III", 0x10, 35, 0)}),
    ]


# The codec node of the RT5616 Shows, with what check-boot asks of each: checkers' line-out is differential,
# crown's has the codec's GPIO1 high while it plays.
CODEC_NODES = {
    "checkers": ("/codec@1b", {"compatible": b"realtek,rt5616\0", "amzn,differential-lineout": b""}),
    "crown": ("/codec@1b", {"compatible": b"realtek,rt5616\0", "amzn,lineout-amp-gpio1": b""}),
}


def build_fdt(root_props: dict[str, bytes], chosen_props: dict[str, bytes], nodes: list = ()) -> bytes:
    """A synthetic tree: root, /chosen, the few nodes every check reads, and nodes (path, props), parents first."""
    strings = bytearray()
    offs: dict[str, int] = {}

    def s_off(k: str) -> int:
        if k not in offs:
            offs[k] = len(strings)
            strings.extend(k.encode("ascii") + b"\0")
        return offs[k]

    def pad4(b: bytearray) -> None:
        while len(b) % 4:
            b.append(0)

    st = bytearray()
    st.extend(struct.pack(">I", 1) + b"\0\0\0\0")
    for k, v in root_props.items():
        st.extend(struct.pack(">III", 3, len(v), s_off(k)) + v)
        pad4(st)
    st.extend(struct.pack(">I", 1) + b"chosen\0\0")
    for k, v in chosen_props.items():
        st.extend(struct.pack(">III", 3, len(v), s_off(k)) + v)
        pad4(st)
    st.extend(struct.pack(">I", 2))
    # Stock LK edits /memory by name; the stock BL31 wants the SMC32 PSCI CPU_ON id.
    for node, props in (
        (b"memory\0\0", {"device_type": b"memory\0"}),
        (b"psci\0\0\0\0", {"cpu_on": struct.pack(">I", 0x84000003)}),
        # The eMMC host is mmc0 by alias (the eMMC is always mmcblk0).
        (b"aliases\0", {"mmc0": b"/mmc@11230000\0"}),
        (b"mmc@11230000\0\0\0\0", {"max-frequency": struct.pack(">I", 200000000)}),
    ):
        st.extend(struct.pack(">I", 1) + node)
        for k, v in props.items():
            st.extend(struct.pack(">III", 3, len(v), s_off(k)) + v)
            pad4(st)
        st.extend(struct.pack(">I", 2))
    depth = 0
    for path, props in nodes:
        parts = path.strip("/").split("/")
        while depth >= len(parts):
            st.extend(struct.pack(">I", 2))
            depth -= 1
        st.extend(struct.pack(">I", 1) + parts[-1].encode("ascii") + b"\0")
        pad4(st)
        depth += 1
        for k, v in props.items():
            st.extend(struct.pack(">III", 3, len(v), s_off(k)) + v)
            pad4(st)
    st.extend(struct.pack(">I", 2) * depth)
    st.extend(struct.pack(">II", 2, 9))
    rsv = struct.pack(">QQ", 0, 0)
    off_rsv = 40
    off_st = off_rsv + len(rsv)
    off_str = off_st + len(st)
    total = off_str + len(strings)
    hdr = struct.pack(">10I", 0xD00DFEED, total, off_st, off_str, off_rsv, 17, 16, 0, len(strings), len(st))
    return hdr + rsv + bytes(st) + bytes(strings)


class StageA3PatchCache:
    staged: Path | None = None

    @classmethod
    def get(cls) -> Path:
        if cls.staged is None:
            cls.staged = stage_patched_subset()
        return cls.staged

    @classmethod
    def cleanup(cls) -> None:
        if cls.staged is not None:
            shutil.rmtree(cls.staged, ignore_errors=True)
            cls.staged = None


def tearDownModule() -> None:
    StageA3PatchCache.cleanup()


class TestStageA3CronosDts(unittest.TestCase):
    """Verify cronos device trees, 11 stock LK revisions, and critical hardware pin/rail contracts."""

    def test_all_11_cronos_revision_dts_exist_with_exact_lk_versions(self) -> None:
        dts_dir = KERNEL_DIR / "dts"
        common = dts_dir / "mt8163-amazon-cronos.dtsi"
        self.assertTrue(common.is_file(), f"Missing shared cronos dtsi: {common}")
        for fn, want_ver in CRONOS_REVISIONS.items():
            p = dts_dir / fn
            self.assertTrue(p.is_file(), f"Missing cronos revision DTS: {fn}")
            txt = p.read_text(encoding="utf-8")
            self.assertIn('#include "mt8163-amazon-cronos.dtsi"', txt, fn)
            self.assertIn(f'version = "{want_ver}";', txt, f"{fn} missing version = {want_ver!r}")
            self.assertIn('"amazon,cronos"', txt, f"{fn} missing amazon,cronos compatible")
            self.assertIn('"mediatek,mt8163"', txt, f"{fn} missing mediatek,mt8163 compatible")

    def test_cronos_dtsi_contracts_for_echod_sdio_display_touch_privacy(self) -> None:
        common = KERNEL_DIR / "dts" / "mt8163-amazon-cronos.dtsi"
        self.assertTrue(common.is_file(), f"Missing {common}")
        txt = common.read_text(encoding="utf-8")

        # Bootloader & crash persistence contracts
        self.assertIn('bootargs = "";', txt)
        self.assertIn("secmon@43000000", txt)
        self.assertIn("ram-console@44400000", txt)
        self.assertIn("ramoops@44410000", txt)
        self.assertIn("cpu_on = <0x84000003>;", txt)

        # Privacy mute contract: echod/internal/layout/device_cronos.go checks absence of
        # /sys/devices/platform/amazon-gating to distinguish cronos from checkers!
        self.assertIn("gpio-privacy {", txt)
        self.assertNotIn("amazon-gating {", txt)
        self.assertIn('"gpio-privacy"', txt)
        self.assertIn("enable-gpio-toggle-duration = <1000>;", txt)
        self.assertIn("auto-toggle-enable-gpio-time = <50>;", txt)
        self.assertIn("privacy-event-max-press-duration = <3000>;", txt)
        self.assertIn("<&pio 27 GPIO_ACTIVE_HIGH>", txt)
        self.assertIn("<&pio 48 GPIO_ACTIVE_LOW>", txt)
        self.assertIn("<&pio 47 GPIO_ACTIVE_LOW>", txt)

        # Display & backlight contract (echod looks for /sys/class/backlight/display-backlight)
        self.assertIn("display-backlight {", txt)
        self.assertIn('compatible = "pwm-backlight";', txt)
        self.assertIn("MT8163_PIN_59_DISP_PWM__FUNC_DISP_PWM", txt)
        self.assertIn('"amazon,cronos-st7701"', txt)
        self.assertIn("reset-gpios = <&pio 83 GPIO_ACTIVE_LOW>;", txt)
        self.assertIn("VCC-supply = <&mt6323_vio28_reg>;", txt)
        self.assertIn("IOVCC-supply = <&mt6323_vgp3_reg>;", txt)

        # Touch (Goodix on i2c2 @ 0x5d, IRQ 122, RST 123, vgp1 3.3V on EVT/DVT/PVT) & ALS (JSA1214)
        self.assertIn('"goodix,gt911"', txt)
        self.assertIn("reg = <0x5d>;", txt)
        self.assertIn("VDDIO-supply = <&mt6323_vgp1_reg>;", txt)
        self.assertIn('"solteam,jsa1214"', txt)
        self.assertIn("reg = <0x44>;", txt)

        # Buttons & camera shutter switch (Vol+ 36, Vol- 37, Lens cover 142 SW_CAMERA_LENS_COVER)
        self.assertIn("<&pio 36 GPIO_ACTIVE_LOW>", txt)
        self.assertIn("<&pio 37 GPIO_ACTIVE_LOW>", txt)
        self.assertIn("<&pio 142 GPIO_ACTIVE_LOW>", txt)
        self.assertIn("SW_CAMERA_LENS_COVER", txt)

        # MSDC2 MT7668 SDIO contract: GPIO 32 vmmc 500 ms startup / 5 ms off-on, and BOTH
        # mmc2_pins_default and mmc2_pins_uhs must keep GPIO 28 output-high and input-enable on CMD/DAT!
        self.assertIn("startup-delay-us = <500000>;", txt)
        self.assertIn("off-on-delay-us = <5000>;", txt)
        self.assertIn("<&pio 32 GPIO_ACTIVE_HIGH>", txt)
        self.assertIn("cap-sdio-irq;", txt)
        self.assertIn("CLK_TOP_MSDCPLL_D2", txt)
        for pin_grp in ("mmc2_pins_default:", "mmc2_pins_uhs:"):
            self.assertIn(pin_grp, txt)
            block = txt.split(pin_grp, 1)[1].split("\n\t};", 1)[0]
            self.assertIn("input-enable;", block, f"{pin_grp} missing input-enable on CMD/DAT")
            self.assertIn("MT8163_PIN_28_EINT6__FUNC_GPIO28", block, f"{pin_grp} missing GPIO 28")
            self.assertIn("output-high;", block, f"{pin_grp} must drive GPIO 28 output-high")
            self.assertNotIn("output-low;", block, f"{pin_grp} must not drop GPIO 28 low during 400 kHz init")


class TestStageA3St7701MultiGlassAnd494(unittest.TestCase):
    """Verify all 10 Amazon ST7701S glass init tables, exact per-table lengths, and #494 hooks."""

    def test_st7701_carries_all_10_glass_tables_with_true_lengths_and_494_hooks(self) -> None:
        staged = StageA3PatchCache.get()
        panel_c = staged / "drivers/gpu/drm/panel/panel-sitronix-st7701.c"
        self.assertTrue(panel_c.is_file())
        txt = panel_c.read_text(encoding="utf-8")

        self.assertIn('"amazon,cronos-st7701"', txt)
        self.assertIn('"amazon,checkers-st7701"', txt)
        self.assertIn("gc9503np", txt, "Driver should warn clearly if a GC9503NP cmdline is encountered")
        self.assertIn("nt35521_id=", txt, "Driver should support nt35521_id= fallback from stock LK")

        # Verify every variant name and its own ARRAY_SIZE (fixing Amazon's sizeof(kd_ctp) bug!)
        for lcm_name, want_steps in EXPECTED_ST7701_VARIANTS.items():
            self.assertIn(f'"{lcm_name}"', txt, f"Missing glass variant {lcm_name}")

        # Verify each table is referenced via ARRAY_SIZE(same_table_symbol)
        table_refs = re.findall(
            r"\.init_seq\s*=\s*(\w+)\s*,\s*\.init_len\s*=\s*ARRAY_SIZE\((\w+)\)",
            txt,
        )
        self.assertGreaterEqual(
            len(table_refs),
            10,
            f"Expected >= 10 .init_seq/.init_len ARRAY_SIZE pairs, found {len(table_refs)}",
        )
        for seq_sym, len_sym in table_refs:
            self.assertEqual(
                seq_sym,
                len_sym,
                f"Table length mismatch bug: {seq_sym} paired with ARRAY_SIZE({len_sym})",
            )
            # Count entries inside `seq_sym[] = { ... };`
            m_tbl = re.search(
                rf"static\s+const\s+struct\s+\w+\s+{re.escape(seq_sym)}\[\]\s*=\s*\{{(.*?)\n\}};",
                txt,
                re.S,
            )
            self.assertIsNotNone(m_tbl, f"Could not find definition of {seq_sym}[]")
            assert m_tbl is not None
            body_nc = re.sub(r"/\*.*?\*/", "", m_tbl.group(1), flags=re.S)
            body_nc = re.sub(r"//.*", "", body_nc)
            rows = re.findall(r"ST7701_AMZ_(?:CMD|DELAY)\s*\(", body_nc)
            # Match against the variant(s) using seq_sym
            m_var = re.search(
                rf'"(st7701s_wsvga_dsi_vdo_(?:cronos|checkers)_[a-z0-9_]+)"[^}}]*?\.init_seq\s*=\s*{re.escape(seq_sym)}\b',
                txt,
                re.S,
            )
            self.assertIsNotNone(m_var, f"No variant entry points to {seq_sym}")
            assert m_var is not None
            vname = m_var.group(1)
            self.assertEqual(
                len(rows),
                EXPECTED_ST7701_VARIANTS[vname],
                f"{vname} ({seq_sym}) has {len(rows)} steps, expected {EXPECTED_ST7701_VARIANTS[vname]}",
            )

        # #494 INX diagnostic hooks: continuous/per-line-LP clock override & HSD-only registers
        # (0xC6=0x21 in BK0, 0xBB=0x00 and 0xC0=0x09 in BK1), both perm 0 (cmdline-only, no sysfs!).
        self.assertIn("inx_clk_mode", txt)
        self.assertIn("inx_hsd_regs", txt)
        self.assertRegex(txt, r"module_param\(inx_clk_mode,\s*\w+,\s*0\)")
        self.assertRegex(txt, r"module_param\(inx_hsd_regs,\s*\w+,\s*0\)")
        self.assertIn("0x21", txt)
        self.assertIn("0xbb", txt.lower())


class TestStageA3AmazonGatingAndBtmtksdio(unittest.TestCase):
    """Verify hardened amazon_gating.c (gpio-privacy + checkers-0001..0003) and btmtksdio MT7668 fixes."""

    def test_amazon_gating_driver_supports_both_shows_and_is_hardened(self) -> None:
        staged = StageA3PatchCache.get()
        drv_c = staged / "drivers/misc/amazon_gating.c"
        hdr_h = staged / "include/misc/gating.h"
        self.assertTrue(drv_c.is_file(), "Missing drivers/misc/amazon_gating.c")
        self.assertTrue(hdr_h.is_file(), "Missing include/misc/gating.h")

        txt = drv_c.read_text(encoding="utf-8")
        htxt = hdr_h.read_text(encoding="utf-8")

        # Both platform compatibles supported
        self.assertIn('"gpio-privacy"', txt)
        self.assertIn('"amazon-gating"', txt)
        self.assertIn('"gpio-privacy-button"', txt)
        self.assertIn('"gpio-privacy-state"', txt)
        self.assertIn('"gating"', txt)

        # Modern gpiod consumer API only (legacy of_get_gpio / devm_gpio_request_one removed in 6.18)
        self.assertNotIn("of_get_gpio", txt)
        self.assertNotIn("devm_gpio_request_one", txt)
        self.assertIn("gpiod_get_value_cansleep", txt)
        self.assertIn("gpiod_set_value_cansleep", txt)

        # checkers-0001..0003 invariants preserved
        self.assertIn("int gating_hw_state(void)", htxt)
        self.assertIn("register_gating_state_notifier", htxt)
        self.assertIn("smp_load_acquire", txt)
        self.assertIn("smp_store_release", txt)
        self.assertIn(".suppress_bind_attrs = true", txt)
        self.assertIn("cancel_delayed_work_sync", txt)
        self.assertIn("cancel_work_sync", txt)

        # Rule 11: state is 0444 (RO), enable is 0200 (WO), zero world-writable sysfs attributes
        self.assertIn("DEVICE_ATTR_RO(state)", txt)
        self.assertIn("DEVICE_ATTR_WO(enable)", txt)
        self.assertNotIn("S_IWOTH", txt)
        self.assertNotIn("0666", txt)

        chk_m0 = load_mod("m0_check_hardening", MAINLINE_DIR / "check_hardening.py")
        findings = chk_m0.scan_world_writable_dir(str(drv_c.parent))
        self.assertEqual(findings, [], f"World-writable findings in drivers/misc: {findings}")

    def test_btmtksdio_mt7668_bounds_semaphore_le_octets_and_bdaddr(self) -> None:
        staged = StageA3PatchCache.get()
        bt_c = staged / "drivers/bluetooth/btmtksdio.c"
        self.assertTrue(bt_c.is_file())
        txt = bt_c.read_text(encoding="utf-8")

        # 1. WMT event bounds check + header-only FUNC_CTRL ack
        self.assertIn("skb_pull_data(bdev->evt_skb, sizeof(*wmt_evt))", txt)
        self.assertIn("BTMTK_WMT_FUNC_CTRL", txt)
        # 2. WMT semaphore retry / Wi-Fi-before-BT late_register option
        self.assertIn("BTMTK_WMT_SEMAPHORE", txt)
        self.assertIn("late_register", txt)
        # 3. MT7668 (0x7668) LE local commands octets 25..28 fixup
        self.assertIn("0x7668", txt)
        self.assertIn("HCI_OP_READ_LOCAL_COMMANDS", txt)
        self.assertIn("0xf7", txt.lower())
        # 4. Public BDADDR (0xfc1a) persistence across controller power cycles
        self.assertIn("configured_bdaddr", txt)
        self.assertIn("0xfc1a", txt.lower())


class TestStageA3MultiDtbAndCronosHardening(unittest.TestCase):
    """Verify multi-DTB pack/check-boot support for cronos and hardening-baseline-cronos.json."""

    def test_pack_and_check_boot_validate_all_11_concatenated_cronos_dtbs(self) -> None:
        pack = load_mod("a3_pack", KERNEL_DIR / "pack.py")
        chk_boot = load_mod("a3_check_boot", KERNEL_DIR / "check-boot.py")
        chk_hard = load_mod("a3_check_hard", KERNEL_DIR / "check-hardening.py")

        cronos_base_path = KERNEL_DIR / "hardening-baseline-cronos.json"
        show_cfg_path = KERNEL_DIR / "mt8163-show.config"
        self.assertTrue(cronos_base_path.is_file(), "Missing hardening-baseline-cronos.json")
        self.assertTrue(show_cfg_path.is_file(), "Missing mt8163-show.config")

        # Merge mt8163.config + mt8163-show.config for synthetic IKCONFIG test
        base_lines = (KERNEL_DIR / "mt8163.config").read_text(encoding="utf-8")
        show_lines = show_cfg_path.read_text(encoding="utf-8")
        merged_cfg = (base_lines + "\n" + show_lines + "\n").encode("utf-8")

        cronos_base = chk_hard.load_baseline(str(cronos_base_path))
        errs, rows, report = chk_hard.evaluate(merged_cfg, cronos_base)
        self.assertEqual(errs, [], f"cronos config failed hardening-baseline-cronos.json: {errs}")
        self.assertIn("board: cronos", report)
        self.assertIn("overall: PASS", report)

        # Build synthetic arm64 Image.gz + 11 concatenated cronos FDTs
        raw_img = bytearray(16384)
        struct.pack_into("<Q", raw_img, 16, 16384)
        raw_img[56:60] = b"ARM\x64"
        ik = b"IKCFG_ST" + gzip.compress(merged_cfg, mtime=0) + b"IKCFG_ED"
        raw_img[128:128 + len(ik)] = ik
        image_gz = gzip.compress(bytes(raw_img), mtime=0)

        dtbs_11 = b"".join(
            build_fdt(
                {"compatible": b"amazon,cronos\0mediatek,mt8163\0", "version": ver.encode("ascii") + b"\0"},
                {"bootargs": b"\0"},
                supply_nodes(),
            )
            for ver in CRONOS_REVISIONS.values()
        )
        # Build minimal empty newc cpio.gz
        nameb = b".\0"
        hdr_dot = b"070701" + b"".join(
            b"%08X" % v for v in (1, stat.S_IFDIR | 0o755, 0, 0, 1, 0, 0, 0, 0, 0, 0, len(nameb), 0)
        )
        tname = b"TRAILER!!!\0"
        hdr_tr = b"070701" + b"".join(
            b"%08X" % v for v in (2, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, len(tname), 0)
        )

        def pad4b(b: bytes) -> bytes:
            return b + b"\0" * (-len(b) % 4)

        empty_rd = gzip.compress(pad4b(hdr_dot + nameb) + pad4b(hdr_tr + tname), mtime=0)

        boot_img = pack.pack(image_gz, dtbs_11, empty_rd)
        boot_errs = chk_boot.check(
            boot_img,
            bench=False,
            baseline=str(cronos_base_path),
            board="cronos",
        )
        self.assertEqual(boot_errs, [], f"Valid 11-DTB cronos boot.img failed check-boot.py: {boot_errs}")

        # Negative: dropping one of the 11 LK versions (e.g. pvt_4_3) MUST fail check-boot.py!
        dtbs_10 = b"".join(
            build_fdt(
                {"compatible": b"amazon,cronos\0mediatek,mt8163\0", "version": ver.encode("ascii") + b"\0"},
                {"bootargs": b"\0"},
                supply_nodes(),
            )
            for ver in list(CRONOS_REVISIONS.values())[:-1]
        )
        bad_boot = pack.pack(image_gz, dtbs_10, empty_rd)
        bad_errs = chk_boot.check(
            bad_boot,
            bench=False,
            baseline=str(cronos_base_path),
            board="cronos",
        )
        self.assertTrue(
            any("pvt_4_3" in e or "version" in e for e in bad_errs),
            f"check-boot.py failed to catch missing pvt_4_3 DTB: {bad_errs}",
        )

        # Negative: trees without the CPU supply MUST fail
        bare = b"".join(
            build_fdt(
                {"compatible": b"amazon,cronos\0mediatek,mt8163\0", "version": ver.encode("ascii") + b"\0"},
                {"bootargs": b"\0"},
            )
            for ver in CRONOS_REVISIONS.values()
        )
        bare_errs = chk_boot.check(pack.pack(image_gz, bare, empty_rd), bench=False,
                                   baseline=str(cronos_base_path), board="cronos")
        self.assertTrue(any("SYM827" in e for e in bare_errs), bare_errs)

        # Negative: trailing non-FDT garbage appended after valid FDTs MUST fail pack.py!
        with self.assertRaises(ValueError):
            pack.pack(image_gz, dtbs_11 + b"GARBAGE", empty_rd)


class TestStageA3LlvmKcfiAndKstackErase(unittest.TestCase):
    """Verify LLVM=1 (Clang + LLD 21.1.8) support promoting CONFIG_CFI and CONFIG_KSTACK_ERASE to PASS."""

    def test_llvm_config_baselines_and_scripts_promote_cfi_and_kstack_erase_to_pass(self) -> None:
        import json

        chk_hard = load_mod("a3_llvm_check_hard", KERNEL_DIR / "check-hardening.py")
        llvm_frag = KERNEL_DIR / "mt8163-llvm.config"
        rook_llvm = KERNEL_DIR / "hardening-baseline-rook-llvm.json"
        cronos_llvm = KERNEL_DIR / "hardening-baseline-cronos-llvm.json"
        common_llvm = MAINLINE_DIR / "hardening-baseline-common-llvm.json"

        self.assertTrue(llvm_frag.is_file(), "Missing mt8163-llvm.config")
        self.assertTrue(rook_llvm.is_file(), "Missing hardening-baseline-rook-llvm.json")
        self.assertTrue(cronos_llvm.is_file(), "Missing hardening-baseline-cronos-llvm.json")
        self.assertTrue(common_llvm.is_file(), "Missing hardening-baseline-common-llvm.json")

        frag_txt = llvm_frag.read_text(encoding="utf-8")
        self.assertIn("CONFIG_CFI=y", frag_txt)
        self.assertIn("# CONFIG_CFI_PERMISSIVE is not set", frag_txt)
        self.assertIn("CONFIG_KSTACK_ERASE=y", frag_txt)
        self.assertIn("# CONFIG_KSTACK_ERASE_METRICS is not set", frag_txt)
        self.assertIn("# CONFIG_KSTACK_ERASE_RUNTIME_DISABLE is not set", frag_txt)

        common_obj = json.loads(common_llvm.read_text(encoding="utf-8"))
        self.assertEqual(common_obj["required_enabled"].get("CONFIG_CFI"), "y")
        self.assertEqual(common_obj["required_enabled"].get("CONFIG_KSTACK_ERASE"), "y")
        self.assertIn("CONFIG_CFI_PERMISSIVE", common_obj["required_disabled"])
        self.assertNotIn("CONFIG_CFI", common_obj["documented_exceptions"])
        self.assertNotIn("CONFIG_KSTACK_ERASE", common_obj["documented_exceptions"])

        base_txt = (KERNEL_DIR / "mt8163.config").read_text(encoding="utf-8")
        show_txt = (KERNEL_DIR / "mt8163-show.config").read_text(encoding="utf-8")

        for board, bpath, cfg_txt, want_waivers in (
            ("rook", rook_llvm, base_txt + "\n" + frag_txt + "\n", {"CONFIG_COMPAT"}),
            (
                "cronos",
                cronos_llvm,
                base_txt + "\n" + show_txt + "\n" + frag_txt + "\n",
                {"CONFIG_COMPAT", "CONFIG_MODULES"},
            ),
        ):
            base = chk_hard.load_baseline(str(bpath))
            self.assertEqual(base["expected_results"].get("CONFIG_CFI"), "PASS")
            self.assertEqual(base["expected_results"].get("CONFIG_KSTACK_ERASE"), "PASS")
            self.assertEqual(set(base.get("waivers", {}).keys()), want_waivers)

            errs, _, rep = chk_hard.evaluate(cfg_txt.encode("utf-8"), base)
            self.assertEqual(errs, [], f"{board} LLVM config failed {bpath.name}: {errs}")
            self.assertIn("overall: PASS", rep)

            for must_sym in ("CONFIG_CFI", "CONFIG_KSTACK_ERASE"):
                reg_txt = cfg_txt + f"\n# {must_sym} is not set\n"
                # Remove prior =y lines so last setting disables it
                reg_lines = [
                    ln for ln in reg_txt.splitlines() if ln.strip() != f"{must_sym}=y"
                ]
                reg_errs, _, _ = chk_hard.evaluate(("\n".join(reg_lines) + "\n").encode("utf-8"), base)
                self.assertTrue(
                    any(must_sym in e for e in reg_errs),
                    f"{bpath.name} failed to catch disabled {must_sym}",
                )

        # build.sh and rebuild-from-source.sh must validate LLVM= and support LLVM=1
        for sh_name in ("build.sh", "rebuild-from-source.sh"):
            sh_path = KERNEL_DIR / sh_name
            bad_llvm = subprocess.run(
                ["bash", str(sh_path)],
                env={**os.environ, "LLVM": "invalid"},
                capture_output=True,
                text=True,
            )
            self.assertNotEqual(bad_llvm.returncode, 0, f"{sh_name} accepted invalid LLVM")
            self.assertIn("LLVM", bad_llvm.stderr)

        mod_sh = (MAINLINE_DIR / "mt7668" / "build-modules.sh").read_text(encoding="utf-8")
        self.assertIn("CONFIG_CC_IS_CLANG=y", mod_sh)
        self.assertIn("llvm-strip", mod_sh)


CROWN_REVISIONS = {
    "mt8163-amazon-crown.dts": "pvt",
    "mt8163-amazon-crown-dvt.dts": "dvt",
    "mt8163-amazon-crown-evt-1.1.dts": "evt_1_1",
    "mt8163-amazon-crown-evt.dts": "evt",
    "mt8163-amazon-crown-proto.dts": "proto",
}

CHECKERS_REVISIONS = {
    "mt8163-amazon-checkers.dts": "pvt",
    "mt8163-amazon-checkers-dvt.dts": "dvt",
    "mt8163-amazon-checkers-evt.dts": "evt",
    "mt8163-amazon-checkers-hvt.dts": "hvt",
    "mt8163-amazon-checkers-proto.dts": "proto",
}

EXPECTED_CROWN_GLASS_VARIANTS = (
    "jd936x_wxga_dsi_vdo_crown_st_inx",
    "jd936x_wxga_dsi_vdo_crown_st_kd_inx",
    "jd936x_wxga_dsi_vdo_crown_st_kd_hsd",
    "jd936x_wxga_dsi_vdo_crown_st_boe",
    "jd936x_wxga_dsi_vdo_crown_st_proto_inx",
    "jd936x_wxga_dsi_vdo_crown_st_proto_kd_inx",
    "jd936x_wxga_dsi_vdo_crown_st_proto_kd_hsd",
    "ili9881c_wxga_dsi_vdo_crown_hsd",
    "ili9881c_wxga_dsi_vdo_crown_boe",
)


class TestStageA3M2CrownPanelAndCamera(unittest.TestCase):
    """Verify Stage A3 M2 crown 9-variant JD936x/ILI9881C panel and OV02B10/OV9734 camera + checkers-0002."""

    def test_crown_jd936x_panel_carries_all_9_glass_variants_with_true_array_size(self) -> None:
        staged = StageA3PatchCache.get()
        panel_c = staged / "drivers/gpu/drm/panel/panel-jadard-jd9365da-h3.c"
        self.assertTrue(panel_c.is_file(), "Missing patched panel-jadard-jd9365da-h3.c")
        txt = panel_c.read_text(encoding="utf-8")

        self.assertIn('"amazon,crown-jd936x"', txt)
        self.assertIn("nt35521_id=", txt)
        for vname in EXPECTED_CROWN_GLASS_VARIANTS:
            self.assertIn(f'"{vname}"', txt, f"Missing crown glass variant {vname}")

        table_refs = re.findall(
            r"\.init_seq\s*=\s*(\w+)\s*,\s*\.init_len\s*=\s*ARRAY_SIZE\((\w+)\)",
            txt,
        )
        self.assertGreaterEqual(len(table_refs), 9, f"Expected >= 9 crown ARRAY_SIZE tables, got {len(table_refs)}")
        for seq_sym, len_sym in table_refs:
            self.assertEqual(seq_sym, len_sym, f"Mismatched ARRAY_SIZE on {seq_sym} vs {len_sym}")

    def test_ov02b10_and_ov9734_checkers_0002_privacy_gate(self) -> None:
        staged = StageA3PatchCache.get()
        ov02b_c = staged / "drivers/media/i2c/ov02b10.c"
        ov9734_c = staged / "drivers/media/i2c/ov9734.c"
        self.assertTrue(ov02b_c.is_file(), "Missing drivers/media/i2c/ov02b10.c")
        self.assertTrue(ov9734_c.is_file(), "Missing drivers/media/i2c/ov9734.c")

        ov02_txt = ov02b_c.read_text(encoding="utf-8")
        self.assertIn('"omnivision,ov02b10"', ov02_txt)
        self.assertIn("MEDIA_BUS_FMT_SRGGB10_1X10", ov02_txt)
        self.assertIn("1600", ov02_txt)
        self.assertIn("1200", ov02_txt)

        ov97_txt = ov9734_c.read_text(encoding="utf-8")
        self.assertIn('"omnivision,ov9734"', ov97_txt)
        self.assertIn("gating_hw_state", ov97_txt, "ov9734 missing checkers-0002 gating_hw_state check")
        self.assertIn("register_gating_state_notifier", ov97_txt, "ov9734 missing privacy notifier")
        self.assertIn('"cam-pwr-en"', ov97_txt, "ov9734 missing optional cam-pwr-en-gpios handling")


class TestStageA3M2ShowAudioAndCodecs(unittest.TestCase):
    """Verify Stage A3 M2 Show codecs (tlv320aic3101 1-ADC, max98396, tas5805m) and mt8163-amzn-show.c."""

    def test_show_codecs_and_machine_driver_contracts(self) -> None:
        staged = StageA3PatchCache.get()
        aic_c = staged / "sound/soc/codecs/tlv320aic3101.c"
        max_c = staged / "sound/soc/codecs/max98396.c"
        tas_c = staged / "sound/soc/codecs/tas5805m.c"
        show_c = staged / "sound/soc/mediatek/mt8163/mt8163-amzn-show.c"

        self.assertTrue(aic_c.is_file(), "Missing sound/soc/codecs/tlv320aic3101.c")
        self.assertTrue(max_c.is_file(), "Missing patched sound/soc/codecs/max98396.c")
        self.assertTrue(tas_c.is_file(), "Missing patched sound/soc/codecs/tas5805m.c")
        self.assertTrue(show_c.is_file(), "Missing sound/soc/mediatek/mt8163/mt8163-amzn-show.c")

        # 1. tlv320aic3101 must support 1-ADC boards (cronos/checkers) as well as 2-ADC (rook/crown)
        aic_txt = aic_c.read_text(encoding="utf-8")
        self.assertIn("num_adcs", aic_txt, "tlv320aic3101 must dynamically count enabled DT ADC nodes")

        # 2. max98396 must expose "Speaker Safe Mode A" for echod on cronos v4.3
        max_txt = max_c.read_text(encoding="utf-8")
        self.assertIn('"Speaker Safe Mode A"', max_txt)

        # 3. tas5805m must embed GPL cronos-mono init table & expose "Master TAS5805m Playback Volume A"
        tas_txt = tas_c.read_text(encoding="utf-8")
        self.assertIn('"cronos-mono"', tas_txt)
        self.assertIn('"Master TAS5805m Playback Volume A"', tas_txt)
        self.assertIn("SNDRV_PCM_FMTBIT_S16_LE", tas_txt)

        # 4. mt8163-amzn-show.c machine driver contracts (checkers-0001, checkers-0004, Ext_Speaker_Amp_Switch, h2w)
        show_txt = show_c.read_text(encoding="utf-8")
        self.assertIn('"amzn,mt8163-show-sound"', show_txt)
        self.assertIn('"Ext_Speaker_Amp_Switch"', show_txt)
        self.assertIn("gating_hw_state", show_txt)
        self.assertIn("register_gating_state_notifier", show_txt)
        self.assertIn('"mic-enable"', show_txt)
        self.assertIn("DEVICE_ATTR_RO(state)", show_txt)
        self.assertIn('"h2w"', show_txt)
        self.assertNotIn("S_IWOTH", show_txt)


class TestStageA3M2AllShowBoardsDtsPackAndHardening(unittest.TestCase):
    """Verify cronos (audio+camera), crown (5 DTBs), and checkers (5 DTBs), pack/check-boot, and baselines."""

    def test_cronos_crown_checkers_dts_and_per_board_packing_and_baselines(self) -> None:
        dts_dir = KERNEL_DIR / "dts"

        # 1. cronos audio + camera + per-revision speaker codecs
        cronos_common = (dts_dir / "mt8163-amazon-cronos.dtsi").read_text(encoding="utf-8")
        self.assertIn('"amzn,mt8163-show-sound"', cronos_common)
        self.assertIn('"amzn-mtk,spi-audio-pltfm"', cronos_common)
        self.assertIn('"ti,tlv320aic3101"', cronos_common)
        self.assertIn('"omnivision,ov02b10"', cronos_common)
        self.assertIn('"realtek,rt5616"', cronos_common)

        for tas_rev in ("mt8163-amazon-cronos-v3.1.dts", "mt8163-amazon-cronos-v3.3.dts", "mt8163-amazon-cronos-v4.1.dts"):
            t_txt = (dts_dir / tas_rev).read_text(encoding="utf-8")
            self.assertIn('"ti,tas5805m"', t_txt, tas_rev)
            self.assertIn('"cronos-mono"', t_txt, tas_rev)

        v43_txt = (dts_dir / "mt8163-amazon-cronos-v4.3.dts").read_text(encoding="utf-8")
        self.assertIn('"maxim,max98396"', v43_txt)

        proto_txt = (dts_dir / "mt8163-amazon-cronos-proto.dts").read_text(encoding="utf-8")
        self.assertIn('"omnivision,ov9734"', proto_txt)

        # 2. crown 5 revision DTs + common dtsi
        crown_common_path = dts_dir / "mt8163-amazon-crown.dtsi"
        self.assertTrue(crown_common_path.is_file(), "Missing mt8163-amazon-crown.dtsi")
        crown_common = crown_common_path.read_text(encoding="utf-8")
        for needle in (
            '"amazon-gating"',
            '"ti,tps65132"',
            '"amazon,crown-jd936x"',
            '"focaltech,ft5426"',
            '"omnivision,ov9734"',
            '"realtek,rt5616"',
            "i2s_to_spi_6ch_v183.bin",
            "tlv320aic3101@18",
            "tlv320aic3101@19",
            "cam-pwr-en-gpios = <&pio 45 GPIO_ACTIVE_HIGH>;",
            "mic-enable-gpios = <&pio 46 GPIO_ACTIVE_HIGH>;",
            "hp-det-gpios = <&pio 26 GPIO_ACTIVE_LOW>;",
        ):
            self.assertIn(needle, crown_common, f"crown.dtsi missing {needle}")

        for fn, want_ver in CROWN_REVISIONS.items():
            p = dts_dir / fn
            self.assertTrue(p.is_file(), f"Missing crown DTS {fn}")
            txt = p.read_text(encoding="utf-8")
            self.assertIn('#include "mt8163-amazon-crown.dtsi"', txt, fn)
            self.assertIn(f'version = "{want_ver}";', txt, fn)
            self.assertIn('"amazon,crown"', txt, fn)
            self.assertIn(f'"amzn,crown-{want_ver}"', txt, fn)

        # 3. checkers 5 revision DTs + common dtsi
        chk_common_path = dts_dir / "mt8163-amazon-checkers.dtsi"
        self.assertTrue(chk_common_path.is_file(), "Missing mt8163-amazon-checkers.dtsi")
        chk_common = chk_common_path.read_text(encoding="utf-8")
        for needle in (
            '"amazon-gating"',
            '"amazon,checkers-st7701"',
            '"goodix,gt911"',
            '"omnivision,ov9734"',
            '"realtek,rt5616"',
            'firmware-name = "i2s_to_spi_4ch_v193.bin";',  # Amazon's checkers_defconfig; v208 is cronos's
            "tlv320aic3101@18",
            "mic-enable-gpios = <&pio 46 GPIO_ACTIVE_HIGH>;",
            "hp-det-gpios = <&pio 26 GPIO_ACTIVE_LOW>;",
        ):
            self.assertIn(needle, chk_common, f"checkers.dtsi missing {needle}")
        self.assertNotIn("i2s_to_spi_4ch_v208.bin", chk_common)

        for fn, want_ver in CHECKERS_REVISIONS.items():
            p = dts_dir / fn
            self.assertTrue(p.is_file(), f"Missing checkers DTS {fn}")
            txt = p.read_text(encoding="utf-8")
            self.assertIn('#include "mt8163-amazon-checkers.dtsi"', txt, fn)
            self.assertIn(f'version = "{want_ver}";', txt, fn)
            self.assertIn('"amazon,checkers"', txt, fn)
            self.assertIn('"amzn,checkers"', txt, fn)

        # 4. Hardening baselines & check-boot for crown and checkers (GCC + LLVM=1)
        chk_hard = load_mod("a3_m2_check_hard", KERNEL_DIR / "check-hardening.py")
        pack = load_mod("a3_m2_pack", KERNEL_DIR / "pack.py")
        chk_boot = load_mod("a3_m2_check_boot", KERNEL_DIR / "check-boot.py")

        base_txt = (KERNEL_DIR / "mt8163.config").read_text(encoding="utf-8")
        show_txt = (KERNEL_DIR / "mt8163-show.config").read_text(encoding="utf-8")
        llvm_txt = (KERNEL_DIR / "mt8163-llvm.config").read_text(encoding="utf-8")

        for board, rev_map in (("crown", CROWN_REVISIONS), ("checkers", CHECKERS_REVISIONS)):
            gcc_base_path = KERNEL_DIR / f"hardening-baseline-{board}.json"
            llvm_base_path = KERNEL_DIR / f"hardening-baseline-{board}-llvm.json"
            self.assertTrue(gcc_base_path.is_file(), f"Missing {gcc_base_path.name}")
            self.assertTrue(llvm_base_path.is_file(), f"Missing {llvm_base_path.name}")

            gcc_cfg = (base_txt + "\n" + show_txt + "\n").encode("utf-8")
            llvm_cfg = (base_txt + "\n" + show_txt + "\n" + llvm_txt + "\n").encode("utf-8")

            errs_g, _, rep_g = chk_hard.evaluate(gcc_cfg, chk_hard.load_baseline(str(gcc_base_path)))
            self.assertEqual(errs_g, [], f"{board} GCC baseline failed: {errs_g}")
            self.assertIn(f"board: {board}", rep_g)

            errs_l, _, rep_l = chk_hard.evaluate(llvm_cfg, chk_hard.load_baseline(str(llvm_base_path)))
            self.assertEqual(errs_l, [], f"{board} LLVM baseline failed: {errs_l}")
            self.assertIn("overall: PASS", rep_l)

            # Synthetic 5-DTB check-boot test for crown & checkers
            raw_img = bytearray(16384)
            struct.pack_into("<Q", raw_img, 16, 16384)
            raw_img[56:60] = b"ARM\x64"
            ik = b"IKCFG_ST" + gzip.compress(llvm_cfg, mtime=0) + b"IKCFG_ED"
            raw_img[128:128 + len(ik)] = ik
            image_gz = gzip.compress(bytes(raw_img), mtime=0)

            nodes = amp_nodes() + [CODEC_NODES[board]]
            dtbs_5 = b"".join(
                build_fdt(
                    {
                        "compatible": f"amazon,{board}\0amzn,{board}\0mediatek,mt8163\0".encode("ascii"),
                        "version": ver.encode("ascii") + b"\0",
                    },
                    {"bootargs": b"\0"},
                    nodes,
                )
                for ver in rev_map.values()
            )
            nameb = b".\0"
            hdr_dot = b"070701" + b"".join(
                b"%08X" % v for v in (1, stat.S_IFDIR | 0o755, 0, 0, 1, 0, 0, 0, 0, 0, 0, len(nameb), 0)
            )
            tname = b"TRAILER!!!\0"
            hdr_tr = b"070701" + b"".join(
                b"%08X" % v for v in (2, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, len(tname), 0)
            )
            pad4b = lambda b: b + b"\0" * (-len(b) % 4)
            empty_rd = gzip.compress(pad4b(hdr_dot + nameb) + pad4b(hdr_tr + tname), mtime=0)

            boot_img = pack.pack(image_gz, dtbs_5, empty_rd)
            boot_errs = chk_boot.check(
                boot_img,
                bench=False,
                baseline=str(llvm_base_path),
                board=board,
            )
            self.assertEqual(boot_errs, [], f"{board} 5-DTB boot.img failed check-boot.py: {boot_errs}")

            # Negative: the same trees with the supply alone MUST fail for the amplifier and the codec
            bare = b"".join(
                build_fdt(
                    {
                        "compatible": f"amazon,{board}\0amzn,{board}\0mediatek,mt8163\0".encode("ascii"),
                        "version": ver.encode("ascii") + b"\0",
                    },
                    {"bootargs": b"\0"},
                    supply_nodes(),
                )
                for ver in rev_map.values()
            )
            bare_errs = chk_boot.check(pack.pack(image_gz, bare, empty_rd), bench=False,
                                       baseline=str(llvm_base_path), board=board)
            self.assertTrue(any("GPIO 35" in e for e in bare_errs), bare_errs)
            self.assertTrue(any("line-out" in e for e in bare_errs), bare_errs)


if __name__ == "__main__":
    unittest.main()
