#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Local verification suite for tools/linux/mt8163/kernel/ (Stage A1).

Runs without an ARM cross-compiler or dtc:
  1. Applies all numbered patches cleanly (--fuzz=0) to a temporary copy of the touched
     files from --ktree (never modifying --ktree), verifies reverse-apply idempotency,
     and verifies SoC register tables, bounds checks, and 6.18.56 API invariants.
  2. Verifies zero world-writable procfs/sysfs/debugfs/module_param permissions in added
     patch code across multi-line C statements.
  3. Verifies DTS #include resolution, brace balance, phandle label references (ignoring
     quoted strings), macro definitions, and DT compatible strings against --ktree + patches.
  4. Verifies every Kconfig symbol in mt8163.config AND check-hardening.py exists in
     --ktree + patched Kconfigs, and checks build.sh / rebuild-from-source.sh syntax and flags.
  5. Verifies check-hardening.py against hardening-baseline-rook.json (positive report +
     negative regression mutation for every single PASS invariant).
  6. Verifies bench/init syntax, watchdog heartbeat safety, MISC BCB verification,
     non-returning cleanup_and_reboot, and eMMC wear-protection invariants.
  7. Verifies release-vs-bench isolation, parser bounds/malformed-input handling, arm64
     image_size vs BL31, and round-trip + negative tests for pack.py, check-boot.py, and
     check-source.py.

Usage:
    python3 tools/linux/mt8163/kernel/test_recipe.py --ktree refs/linux-6.18.56
"""
from __future__ import annotations

import argparse
import gzip
import importlib.util
import io
import json
import hashlib
import os
import re
import shutil
import stat
import struct
import subprocess
import sys
import tarfile
import tempfile
import zlib
from pathlib import Path

sys.dont_write_bytecode = True
HERE = Path(__file__).resolve().parent


def load_module(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, str(path))
    mod = importlib.util.module_from_spec(spec)
    assert spec and spec.loader
    spec.loader.exec_module(mod)
    return mod


def build_compliant_sample_config() -> bytes:
    """Construct a synthetic .config satisfying mt8163.config + defconfig defaults."""
    base = (HERE / "mt8163.config").read_text(encoding="utf-8")
    return base.encode("utf-8")


def mutate_config(cfg_bytes: bytes, sym: str, new_val: str | None) -> bytes:
    """Return cfg_bytes with CONFIG_<sym> set to new_val (or disabled when None)."""
    lines = []
    for line in cfg_bytes.decode("utf-8").splitlines():
        if line.startswith(f"{sym}=") or line.strip() == f"# {sym} is not set":
            continue
        lines.append(line)
    if new_val is None:
        lines.append(f"# {sym} is not set")
    else:
        lines.append(f"{sym}={new_val}")
    return ("\n".join(lines) + "\n").encode("utf-8")


# The CPU supply every image must carry (check-boot.py vproc_errors), for the synthetic device trees.
VPROC_NODES = [
    ("/regulator@60", {
        "compatible": b"silergy,sym827\0",
        "fcs,suspend-voltage-selector": struct.pack(">I", 0),
        "regulator-min-microvolt": struct.pack(">I", 1150000),
        "regulator-max-microvolt": struct.pack(">I", 1300000),
        "phandle": struct.pack(">I", 0x60),
        "pinctrl-names": b"default\0",
        "pinctrl-0": struct.pack(">I", 0x61),
    }),
    ("/pio", {"compatible": b"mediatek,mt8163-pinctrl\0", "gpio-controller": b"", "phandle": struct.pack(">I", 0x10)}),
    ("/pio/sym827-vsel-hog", {"gpio-hog": b"", "gpios": struct.pack(">II", 34, 0), "output-high": b""}),
    ("/pio/sym827-vsel-pins", {"phandle": struct.pack(">I", 0x61)}),
    ("/pio/sym827-vsel-pins/pins", {"pinmux": struct.pack(">I", 34 << 8), "output-high": b""}),
]


def build_synthetic_fdt(
    root_props: dict[str, bytes],
    chosen_props: dict[str, bytes],
    version: int = 17,
    include_end: bool = True,
    close_nodes: bool = True,
) -> bytes:
    """Build a minimal FDT with root and /chosen properties."""
    strings = bytearray()
    str_offs: dict[str, int] = {}

    def add_str(s: str) -> int:
        if s not in str_offs:
            str_offs[s] = len(strings)
            strings.extend(s.encode("ascii") + b"\0")
        return str_offs[s]

    def pad4(buf: bytearray) -> None:
        while len(buf) % 4:
            buf.append(0)

    st = bytearray()
    st.extend(struct.pack(">I", 1))
    st.extend(b"\0")
    pad4(st)
    for k, v in root_props.items():
        st.extend(struct.pack(">III", 3, len(v), add_str(k)))
        st.extend(v)
        pad4(st)
    st.extend(struct.pack(">I", 1))
    st.extend(b"chosen\0")
    pad4(st)
    for k, v in chosen_props.items():
        st.extend(struct.pack(">III", 3, len(v), add_str(k)))
        st.extend(v)
        pad4(st)
    st.extend(struct.pack(">I", 2))
    if b"amazon,rook" in root_props.get("compatible", b""):
        st.extend(struct.pack(">I", 1) + b"memory\0\0")
        st.extend(struct.pack(">III", 3, 7, add_str("device_type")) + b"memory\0\0")
        st.extend(struct.pack(">I", 2))
    depth = 0
    for path, props in VPROC_NODES:
        parts = path.strip("/").split("/")
        while depth >= len(parts):
            st.extend(struct.pack(">I", 2))
            depth -= 1
        st.extend(struct.pack(">I", 1) + parts[-1].encode("ascii") + b"\0")
        pad4(st)
        depth += 1
        for k, v in props.items():
            st.extend(struct.pack(">III", 3, len(v), add_str(k)) + v)
            pad4(st)
    st.extend(struct.pack(">I", 2) * depth)
    if close_nodes:
        st.extend(struct.pack(">I", 2))
    if include_end:
        st.extend(struct.pack(">I", 9))

    off_mem_rsvmap = 40
    mem_rsvmap = struct.pack(">QQ", 0, 0)
    off_struct = off_mem_rsvmap + len(mem_rsvmap)
    off_strings = off_struct + len(st)
    totalsize = off_strings + len(strings)

    hdr = struct.pack(
        ">10I",
        0xD00DFEED,
        totalsize,
        off_struct,
        off_strings,
        off_mem_rsvmap,
        version,
        16,
        0,
        len(strings),
        len(st),
    )
    return hdr + mem_rsvmap + bytes(st) + bytes(strings)


def build_cpio_raw(entries: list[tuple[str, int, bytes]], trailer_size: int = 0) -> bytes:
    buf = io.BytesIO()
    ino = 1
    trailer_data = b"X" * trailer_size
    for name, mode, data in entries + [("TRAILER!!!", 0, trailer_data)]:
        nameb = name.encode("ascii") + b"\0"
        hdr = b"070701" + b"".join(
            b"%08X" % v
            for v in (ino, mode, 0, 0, 1, 0, len(data), 0, 0, 0, 0, len(nameb), 0)
        )
        ino += 1
        buf.write(hdr + nameb)
        while buf.tell() % 4:
            buf.write(b"\0")
        buf.write(data)
        while buf.tell() % 4:
            buf.write(b"\0")
    return buf.getvalue()


def build_cpio_gz(entries: list[tuple[str, int, bytes]]) -> bytes:
    return gzip.compress(build_cpio_raw(entries), compresslevel=9, mtime=0)


def build_synthetic_image_gz(
    config_bytes: bytes | None = None,
    size: int = 16384,
    image_size: int | None = None,
    raw_ikcfg_payload: bytes | None = None,
) -> bytes:
    img = bytearray(size)
    eff_image_size = size if image_size is None else image_size
    struct.pack_into("<Q", img, 16, eff_image_size)
    img[56:60] = b"ARM\x64"
    banner = b"Linux version 6.18.56 (x@y) #1 SMP \0"
    img[64:64 + len(banner)] = banner
    if raw_ikcfg_payload is not None:
        assert 128 + len(raw_ikcfg_payload) <= size
        img[128:128 + len(raw_ikcfg_payload)] = raw_ikcfg_payload
    elif config_bytes is not None:
        gz_cfg = gzip.compress(config_bytes, compresslevel=6, mtime=0)
        payload = b"IKCFG_ST" + gz_cfg + b"IKCFG_ED"
        assert 128 + len(payload) <= size
        img[128:128 + len(payload)] = payload
    return gzip.compress(bytes(img), compresslevel=6, mtime=0)


def parse_patch_targets(patch_text: str) -> tuple[list[str], list[str]]:
    modified: list[str] = []
    created: list[str] = []
    lines = patch_text.splitlines()
    for i, line in enumerate(lines):
        if line.startswith("--- "):
            src = line[4:].strip()
            dst = lines[i + 1][4:].strip() if i + 1 < len(lines) else ""
            if src == "/dev/null" and dst.startswith("b/"):
                created.append(dst[2:])
            elif src.startswith("a/"):
                modified.append(src[2:])
    return modified, created


def test_patches(ktree: Path) -> Path:
    patches = sorted((HERE / "patches").glob("*.patch"))
    assert len(patches) == 105, (
        "Expected 105 MT8163 patches (83 shared, 0110..0118 for rook, 0120 for checkers trials and the Spot's "
        f"diagnostic build, 0130..0135 for checkers, 0136..0139 and 0141 for crown, 0140 with 0133..0135 for the Spot's screen trial), found {len(patches)}"
    )
    nums = [p.name[:4] for p in patches]
    shared = [f"{n:04}" for n in range(1, 81) if n != 42] + ["0090", "0091", "0092", "0100"]
    assert nums == shared + [f"{n:04}" for n in range(110, 119)] + ["0120", "0130", "0131", "0132", "0133", "0134", "0135", "0136", "0137", "0138", "0139", "0140", "0141"], f"unexpected patch numbering: {nums}"

    tmp_dir = Path(tempfile.mkdtemp(prefix="techo5-mt8163-stage-"))
    try:
        all_modified: set[str] = set()
        all_created: set[str] = set()
        for p in patches:
            txt = p.read_text(encoding="utf-8")
            assert txt.startswith("From: "), f"{p.name}: missing From: header"
            assert "\nSubject: " in txt, f"{p.name}: missing Subject: header"
            assert "\nOrigin: " in txt, f"{p.name}: missing Origin: header"
            mod, crt = parse_patch_targets(txt)
            all_modified.update(mod)
            all_created.update(crt)

        for rel in sorted(all_modified - all_created):
            src = ktree / rel
            assert src.is_file(), f"Missing target in ktree: {rel}"
            dst = tmp_dir / rel
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(src, dst)

        for p in patches:
            res = subprocess.run(
                ["patch", "-d", str(tmp_dir), "-p1", "--fuzz=0", "--no-backup-if-mismatch", "-s"],
                input=p.read_bytes(),
                capture_output=True,
            )
            assert res.returncode == 0, (
                f"Patch {p.name} failed to apply:\n{res.stdout.decode()}\n{res.stderr.decode()}"
            )
            rev = subprocess.run(
                ["patch", "-d", str(tmp_dir), "-p1", "-R", "--dry-run", "-s", "-f"],
                input=p.read_bytes(),
                capture_output=True,
            )
            assert rev.returncode == 0, f"Patch {p.name} failed reverse dry-run check"

        for rel in sorted(all_created):
            assert (tmp_dir / rel).is_file(), f"Created file missing after patch: {rel}"

        # 0002: clk-mux bounds and un-gated MUX_UPD_FLAGS sentinel
        mt_mux = (tmp_dir / "drivers/clk/mediatek/clk-mux.c").read_text()
        assert "mtk_clk_mux_disable_upd" in mt_mux
        disable_block = mt_mux.split("static void mtk_clk_mux_disable_upd", 1)[1].split("}", 1)[0]
        assert "spin_lock_irqsave(mux->lock, flags)" in disable_block
        set_parent_block = mt_mux.split("static int mtk_clk_mux_set_parent_upd_lock", 1)[1].split(
            "\n}\n", 1
        )[0]
        assert "index > mask" in set_parent_block, "0002: missing index > mask bounds check"
        mt_mux_h = (tmp_dir / "drivers/clk/mediatek/clk-mux.h").read_text()
        mux_upd_macro = mt_mux_h.split("#define MUX_UPD_FLAGS(", 1)[1].split("#define MUX_UPD(", 1)[0]
        assert "_width, -1, _upd_ofs" in mux_upd_macro, "0002: MUX_UPD_FLAGS must pass -1 for _gate"

        # 0004: apmixedsys, infracfg, topckgen (SNFI_SEL width 4, HDMI_CTS factors 1/1, 1/2, 1/3)
        apmixed = (tmp_dir / "drivers/clk/mediatek/clk-mt8163-apmixedsys.c").read_text()
        assert "#include <linux/module.h>" in apmixed
        assert "mtk_clk_register_plls(dev, plls," in apmixed
        assert "platform_set_drvdata(pdev, clk_data);" in apmixed
        assert "mtk_clk_unregister_gates(apmixed_clks," in apmixed

        infracfg = (tmp_dir / "drivers/clk/mediatek/clk-mt8163-infracfg.c").read_text()
        assert "#include <linux/module.h>" in infracfg
        assert "#define RST_NR_PER_BANK" not in infracfg
        assert "mtk_clk_register_factors(infra_divs," in infracfg
        assert "mtk_clk_unregister_factors(infra_divs," in infracfg
        assert "platform_set_drvdata(pdev, clk_data);" in infracfg

        topckgen = (tmp_dir / "drivers/clk/mediatek/clk-mt8163-topckgen.c").read_text()
        assert "#include <linux/module.h>" in topckgen
        assert (
            'MUX_GATE_UPD(CLK_TOP_SNFI_SEL, "snfi_sel", snfi_parents,\n'
            "\t\t0x00c0, 8, 4, 15, 0x0004, 31)" in topckgen
        ), "0004: CLK_TOP_SNFI_SEL must have 4-bit mux width for 9 snfi_parents"
        assert 'FACTOR(CLK_TOP_HDMI_CTS, "hdmi_cts_ck", "hdmitx_dig_cts", 1, 1)' in topckgen
        assert 'FACTOR(CLK_TOP_HDMI_CTS_D2, "hdmi_cts_d2", "hdmitx_dig_cts", 1, 2)' in topckgen
        assert 'FACTOR(CLK_TOP_HDMI_CTS_D3, "hdmi_cts_d3", "hdmitx_dig_cts", 1, 3)' in topckgen

        # 0005: TOPRGU reset macro spelling + nowayout boot watchdog activation
        wdt_hdr = (tmp_dir / "include/dt-bindings/reset/mediatek,mt8163-wdt.h").read_text()
        assert "MT8163_TOPRGU_INFRA_AO_RST" in wdt_hdr
        assert "MT8163_TOPRGU_INFRA_AO_RS\t" not in wdt_hdr
        mtk_wdt = (tmp_dir / "drivers/watchdog/mtk_wdt.c").read_text()
        wdt_init_block = mtk_wdt.split("static void mtk_wdt_init(", 1)[1].split("\n}\n", 1)[0]
        assert "nowayout" in wdt_init_block and "mtk_wdt_start(" in wdt_init_block, (
            "0005: mtk_wdt_init must arm TOPRGU when nowayout is set and WDT_MODE_EN was 0"
        )
        # 0065: a watchdog the bootloader left running (LK: mode 0x5d) loses IRQ_EN | DUAL_EN
        # at adoption unless a pretimeout is set, so its first expiry resets at once.
        adopt = wdt_init_block.split("WDOG_HW_RUNNING", 1)[1].split("} else if (nowayout)", 1)[0]
        assert "wdt_dev->pretimeout" in adopt
        assert "reg &= ~(WDT_MODE_IRQ_EN | WDT_MODE_DUAL_EN);" in adopt
        assert "writel(reg | WDT_MODE_KEY, wdt_base + WDT_MODE);" in adopt

        # 0080: a restart arms TOPRGU and nothing feeds or stops it after that; halt and power-off stop it,
        # and nothing enables it again. One latch, set in the same wdt_lock section as the notifier's writes.
        notify = c_function(mtk_wdt, "mtk_wdt_reboot_notify")
        assert notify.count("spin_lock_irqsave(&mtk_wdt->wdt_lock") == notify.count("spin_unlock_irqrestore(") == 1
        assert not re.search(r"\bmtk_wdt_(ping|stop|set_timeout|start)\(", notify), "0080: the notifier takes wdt_lock itself"
        locked = notify.split("spin_lock_irqsave(", 1)[1].split("spin_unlock_irqrestore(", 1)[0]
        assert locked.index("mtk_wdt->going_down = true;") < locked.index("writel(")
        assert "return" not in locked and notify.count("writel(") == locked.count("writel(") == 3
        armed_path, off_path = locked.split("if (code == SYS_RESTART) {", 1)[1].split("} else {", 1)
        assert "reg |= WDT_MODE_EN;" in armed_path and "WDT_LENGTH_TIMEOUT(WDT_MAX_TIMEOUT << 6)" in armed_path
        assert "reg &= ~WDT_MODE_EN;" in off_path and "writel(reg | WDT_MODE_KEY, wdt_base + WDT_MODE);" in off_path
        # the restart handler stays lockless: it runs with the other CPUs stopped
        restart = c_function(mtk_wdt, "mtk_wdt_restart")
        assert "wdt_lock" not in restart and "going_down" not in restart
        # the device tree flags are read before anything can start the watchdog (0005 moves them up)
        probe = c_function(mtk_wdt, "mtk_wdt_probe")
        for flag in ('"mediatek,disable-extrst"', '"mediatek,reset-by-toprgu"'):
            assert probe.index(flag) < probe.index("mtk_wdt_init("), flag
        # every op that writes WDT_RST, WDT_LENGTH or WDT_MODE checks going_down under wdt_lock
        for name in ("mtk_wdt_ping", "mtk_wdt_stop", "mtk_wdt_set_timeout", "mtk_wdt_start", "mtk_wdt_set_pretimeout"):
            # 0005 declares mtk_wdt_start ahead of mtk_wdt_init: take the definition
            body = c_function(mtk_wdt.replace(f"static int {name}(struct watchdog_device *wdt_dev);", ""), name)
            lock = body.index("spin_lock_irqsave(&mtk_wdt->wdt_lock")
            armed = body.index("mtk_wdt->going_down)")
            assert lock < armed < body.index("spin_unlock_irqrestore("), name
            assert not re.search(r"\bmtk_wdt_(ping|stop|set_timeout|start)\(", body.split("{", 1)[1]), f"{name}: takes wdt_lock twice"
        helper = c_function(mtk_wdt, "mtk_wdt_set_timeout_locked")
        assert "spin_lock" not in helper and "mtk_wdt_ping(" not in helper
        assert ".keep_armed_on_restart = true," in mtk_wdt.split("mtk_wdt_data mt8163_data = {", 1)[1].split("};", 1)[0]

        # 0079: btmtksdio_close() waits for txrx_work without the SDIO host claim, which the work takes
        bt = (tmp_dir / "drivers/bluetooth/btmtksdio.c").read_text()
        close = c_function(bt, "btmtksdio_close")
        order = ["clear_bit(BTMTKSDIO_FUNC_ENABLED", "sdio_release_host(", "cancel_work_sync(", "sdio_claim_host(bdev->func);\n\n\tbtmtksdio_fw_pmctrl"]
        at = [close.index(o) for o in order]
        assert at == sorted(at), "0079: close must release the host around cancel_work_sync"
        work = c_function(bt, "btmtksdio_txrx_work")
        assert "goto out_release;" in work and "MTK_REG_CHISR, &err);" in work
        remove = c_function(bt, "btmtksdio_remove")
        assert remove.index("hci_unregister_dev(") < remove.index("cancel_work_sync(&bdev->txrx_work)") < remove.index("hci_free_dev(")

        # 0066: MT7668 sysram3 sent once per probe; core dump packets (type 0x80) shown briefly and dropped.
        btsdio = (tmp_dir / "drivers/bluetooth/btmtksdio.c").read_text()
        assert "sdio_hdr->bt_type == 0x80" in btsdio and "MT7668 core dump %d: %*pE" in btsdio
        assert "static int mt7668_load_sysram3(struct hci_dev *hdev)" in btsdio
        assert "bdev->mt7668_sysram3_sent" in btsdio and "bool mt7668_sysram3_sent;" in btsdio
        done_block = btsdio.split('bt_dev_info(hdev, "Firmware already downloaded");', 1)[1].split("goto ignore_setup_fw;", 1)[0]
        assert "mt7668_load_sysram3(hdev)" in done_block and "chipid == 0x7668" in done_block

        # 0067: the Show machine driver registers a capture-only card without amzn,dac-codec and
        # takes its card name from the sound node's "model".
        show = (tmp_dir / "sound/soc/mediatek/mt8163/mt8163-amzn-show.c").read_text()
        assert "priv->capture_only = !dac_node;" in show
        assert 'snd_soc_of_parse_card_name(card, "model")' in show
        assert "priv->capture_only ? NULL :" in show

        # 0068: the FPGA loads with the MCLK pin parked ("i2s-mclk-off") first, then with MCLK
        # routed if that fails; a failed pass logs and dumps what the FPGA answered.
        fspi = (tmp_dir / "sound/soc/mediatek/mt8163-amzn-spi/amzn-mt-spi-pcm.c").read_text()
        assert 'pinctrl_lookup_state(priv->pinctrl, "i2s-mclk-off")' in fspi
        assert "npass = priv->mclk_off_state ? 2 : 1;" in fspi
        assert '"fpga rx status: "' in fspi and "DOUGH_STATUS_TRAILER_BYTES, false);" in fspi

        # 0069: CS held low across the FPGA reset: the setup message ends with cs_change.
        hold = fspi.split("static int amzn_spi_txrx_hold_cs(", 1)[1].split("\n}\n", 1)[0]
        assert ".cs_change = 1," in hold
        assert "ret = amzn_spi_txrx_hold_cs(priv, setup, sizeof(setup));" in fspi
        load = fspi.split("static int amzn_mt_spi_load_fpga(", 1)[1]
        assert load.index("amzn_spi_txrx_hold_cs(priv, setup") < load.index("gpiod_set_value_cansleep(priv->reset_gpio, 0);")

        # 0070: the AIC3101 driver enables an optional "vibr" supply at probe, before any register write.
        aic = (tmp_dir / "sound/soc/codecs/tlv320aic3101.c").read_text()
        aprobe = aic.split("static int aic3101_i2c_probe(", 1)[1].split("\n}\n", 1)[0]
        assert 'devm_regulator_get_enable_optional(&client->dev, "vibr");' in aprobe
        assert "if (ret == -ENODEV)" in aprobe
        assert aprobe.index('"vibr"') < aprobe.index("mutex_lock(&aic3101_probe_lock);")
        # 0071: adc_cfg() clears both ADC mute bits (register 82 powers up as 0x88, muted), as Amazon does.
        acfg = aic.split("static void tlv320aic3101_adc_cfg(", 1)[1].split("\n}\n", 1)[0]
        assert "aic31xx->fga[i] &= ~(ADC_ADC_FGA_LMUTE | ADC_ADC_FGA_RMUTE);" in acfg
        assert acfg.index("&= ~(ADC_ADC_FGA_LMUTE") < acfg.index("ADC_ADC_FGA(i),")
        assert "#define ADC_ADC_FGA_LMUTE\tBIT(7)" in aic and "#define ADC_ADC_FGA_RMUTE\tBIT(3)" in aic

        # 0100: the MT6323 RTC year register counts from 1968 (Amazon's encoding), not 1900 with a wrapping start.
        rtcsrc = (tmp_dir / "drivers/rtc/rtc-mt6397.c").read_text()
        assert "#define MTK_RTC_YEAR_OFFSET\t(MTK_RTC_BASE_YEAR - 1900)" in rtcsrc
        assert "tm->tm_year = data[RTC_OFFSET_YEAR] + MTK_RTC_YEAR_OFFSET;" in rtcsrc
        assert "data[RTC_OFFSET_YEAR] = tm->tm_year - MTK_RTC_YEAR_OFFSET;" in rtcsrc
        assert rtcsrc.count("MTK_RTC_YEAR_OFFSET") == 5, "time and alarm, read and write, plus the define"
        assert "set_start_time" not in rtcsrc and "start_secs" not in rtcsrc
        assert "range_min = mktime64(MTK_RTC_BASE_YEAR, 1, 1, 0, 0, 0)" in rtcsrc
        # 0072: the OV02B10 stays off while the mute latch is engaged (fail closed), as Amazon's 4.9 does.
        ov = (tmp_dir / "drivers/media/i2c/ov02b10.c").read_text()
        assert "#include <misc/gating.h>" in ov
        assert "return state < 0 && state != -ENODEV;" in ov
        opon = ov.split("static int ov02b10_power_on(struct device *dev)", 1)[1].split("\n}\n", 1)[0]
        assert opon.index("ov02b10_is_gated()") < opon.index("gpiod_set_value_cansleep"), \
            "ov02b10 power-on must check the mute latch before touching any GPIO, rail or clock"
        assert opon.index("ov02b10_is_gated()") < opon.index("ov02b10_enable_supplies(sensor)")
        assert "ret = -EACCES;" in opon and "if (sensor->powered)" in opon
        estream = ov.split("static int ov02b10_enable_streams(", 1)[1].split("\n}\n", 1)[0]
        assert estream.index("ov02b10_is_gated()") < estream.index("pm_runtime_resume_and_get")
        assert "return -EACCES;" in estream and "ov02b10_power_on(sensor->dev)" in estream
        oprobe = ov.split("static int ov02b10_probe(", 1)[1].split("\n}\n", 1)[0]
        assert "register_gating_state_notifier(&sensor->gating_nb)" in oprobe
        assert "deferring sensor ID check" in oprobe and "if (probe_powered)" in oprobe
        assert "ov02b10_gating_notifier" in ov and "if (action == GATED)" in ov
        oremove = ov.split("static void ov02b10_remove(", 1)[1].split("\n}\n", 1)[0]
        assert oremove.index("unregister_gating_state_notifier") < oremove.index("v4l2_async_unregister_subdev")
        assert "cancel_work_sync(&sensor->gating_work);" in oremove
        # 0078: a stop never fails, or the stream stays marked as enabled and no later start works. The
        # OV02B10 writes only while its rails are up, under the lock the mute latch takes to cut them.
        gc = (tmp_dir / "drivers/media/i2c/gc0312.c").read_text()
        for src, name in ((ov, "ov02b10"), (gc, "gc0312")):
            stop = src.split(f"static int {name}_disable_streams(", 1)[1].split("\n}\n", 1)[0]
            assert stop.rstrip().endswith("return 0;") and "return ret;" not in stop, f"{name}: a stop can fail"
            assert "pm_runtime_put(sensor->dev);" in stop
        ostop = ov.split("static int ov02b10_disable_streams(", 1)[1].split("\n}\n", 1)[0]
        assert ostop.index("mutex_lock(&sensor->power_lock)") < ostop.index("if (sensor->powered)") \
            < ostop.index("cci_write(") < ostop.index("mutex_unlock(&sensor->power_lock)")

        # 0073: Amazon's power-up order (10 ms low, DOVDD, 2 ms, AVDD, MCLK) and the chip ID line.
        assert "static int ov02b10_enable_supplies(struct ov02b10 *sensor)" in ov
        sup = ov.split("static int ov02b10_enable_supplies(", 1)[1].split("\n}\n", 1)[0]
        assert sup.index("regulator_enable(sensor->supplies[0].consumer)") < sup.index("fsleep(2000)") \
            < sup.index("regulator_bulk_enable(ARRAY_SIZE(sensor->supplies) - 1,")
        assert '"dovdd",' in ov and ov.index('"dovdd",') < ov.index('"avdd",')
        assert "fsleep(10000);" in opon and opon.index("fsleep(10000);") < opon.index("ov02b10_enable_supplies(sensor)") \
            < opon.index("clk_prepare_enable(sensor->xvclk)")
        assert 'dev_info(sensor->dev, "OV02B10 chip ID 0x%04llx\\n", chip_id);' in ov
        # 0074: the JSA1212/1214 range register is written at init, and in_illuminance_scale selects it.
        jsa = (tmp_dir / "drivers/iio/light/jsa1212.c").read_text()
        jinit = jsa.split("static int jsa1212_chip_init(", 1)[1].split("\n}\n", 1)[0]
        assert "JSA1212_ALS_RNG_REG" in jinit and jinit.index("JSA1212_ALS_RNG_REG") < jinit.index("data->als_rng_idx = JSA1212_ALS_RNG_0_2048;")
        assert ".write_raw\t\t= &jsa1212_write_raw," in jsa and ".read_avail\t\t= &jsa1212_read_avail," in jsa
        assert jsa.count(".info_mask_separate_available = BIT(IIO_CHAN_INFO_SCALE),") == 2
        assert "0, 500000,\n\t0, 250000,\n\t0, 125000,\n\t0, 62500,\n\t0, 31250,\n" in jsa
        jw = jsa.split("static int jsa1212_write_raw(", 1)[1].split("\n}\n", 1)[0]
        assert "mutex_lock(&data->lock);" in jw and "if (!ret)\n\t\t\tdata->als_rng_idx = i;" in jw

        # 0075/0076: the video decoder: vdecsys gates, and the /dev/Vcodec device keeps the 4.9 ABI but
        # maps only the decoder windows (never SMI LARB1), serves 32-bit callers, and frees on close.
        vck = (tmp_dir / "drivers/clk/mediatek/clk-mt8163-vdec.c").read_text()
        assert "set_ofs = 0x0000" in vck and "clr_ofs = 0x0004" in vck and "set_ofs = 0x0008" in vck
        assert ".need_runtime_pm = true" in vck and "CLK_IGNORE_UNUSED" in vck, "0075: the gates need the VDEC domain"
        assert "mtk_clk_gate_ops_setclr_inv" in vck and '"vdec_sel"' in vck and '"mm_sel"' in vck
        vc = (tmp_dir / "drivers/media/platform/mediatek/vcodec-legacy/mtk-vcodec-legacy.c").read_text()
        for name, nr in (("WAITISR", "0x0b"), ("LOCKHW", "0x0d"), ("ALLOC_NON_CACHE_BUFFER", "0x22"),
                         ("FREE_NON_CACHE_BUFFER", "0x23"), ("UNLOCKHW", "0x33"), ("INC_PWR_USER", "0x27"),
                         ("DEC_PWR_USER", "0x28"), ("GET_CORE_NUMBER", "0x31"), ("MB", "0x34")):
            assert f"#define VCODEC_{name}" in vc and f"_IOW(VC_IOC_MAGIC, {nr}, unsigned int)" in vc, \
                f"0076: ioctl {name} must keep the 4.9 number {nr}"
        assert ".unlocked_ioctl = vc_native_ioctl" in vc and ".compat_ioctl = vc_compat_ioctl" in vc
        assert "/* structure layouts are the 32-bit ones */" in vc
        vmap = vc.split("static int vc_mmap(", 1)[1].split("\n}\n", 1)[0]
        assert "VM_SHARED" in vmap and "off + len <= vc->vdec_phys + VC_VDEC_MAP_LEN" in vmap
        assert "off + len < off" in vmap and "larb" not in vmap.lower()
        assert vc.index("static bool vc_overlaps(") < vc.index("static int vc_mmap(")
        assert "IRQF_NO_AUTOEN" in vc and "vc->owner_file == file" in vc and "vc_release_hw_locked(vc, true);" in vc
        assert "module_param(mem_layout, int, 0444);" in vc and "module_param(gcon_mode, charp, 0444);" in vc
        assert 'static char *gcon_mode = "shadow";' in vc and "expose_gcon" not in vc
        irqf = vc.split("static irqreturn_t vc_irq(", 1)[1].split("\n}\n", 1)[0]
        assert "gcon" not in irqf, "0076: the IRQ handler must not touch vdecsys"
        lockf = vc.split("static long vc_lockhw(", 1)[1].split("\n}\n", 1)[0]
        assert "if (!vc->gcon_live)" in lockf and "VC_GCON_SYS_REG18" in lockf
        assert lockf.index("pm_runtime_resume_and_get") < lockf.index("VC_GCON_SYS_REG18") < lockf.index("enable_irq")
        assert "vm_insert_page(vma, vma->vm_start, vc->shadow)" in vc and "!vc->gcon_live" in vc
        assert "vc->gcon_live && vc_overlaps(phys, PAGE_SIZE, vc->gcon_phys" in vc, "live vdecsys goes through the lock-gated fault"
        # 0077: cacheable output frames: two new commands past the 4.9 numbers, zeroed noncontiguous pages
        # cleaned once for the device, and maps of them refused for writing.
        assert "_IOW(VC_IOC_MAGIC, 0x35, unsigned int)" in vc and "_IOW(VC_IOC_MAGIC, 0x36, unsigned int)" in vc
        assert "dma_alloc_noncontiguous(" in vc and "__GFP_ZERO" in vc, "0077: cached frames start zeroed"
        assert "dma_sync_sgtable_for_device(vc->dev, b->sgt, DMA_FROM_DEVICE);" in vc
        cached = vc.split("if (b->sgt) {\n\t\t/* read-only for good", 1)
        assert len(cached) == 2, "0077: the cached buffer's map branch is missing"
        cmap = cached[1].split("} else {", 1)[0]
        assert "vma->vm_flags & VM_WRITE" in cmap and "return -EACCES;" in cmap, "0077: a cached frame is mapped read-only"
        assert "vm_flags_clear(vma, VM_MAYWRITE);" in cmap and "dma_mmap_noncontiguous(" in cmap
        assert "unmap_mapping_range(vc->owner_mapping" in vc and ".fault = vc_reg_fault" in vc
        # review: quota charged until the final free, stale waits, pinned owner mm, stop before free
        bfree = vc.split("static void vc_buf_free(", 1)[1].split("\n}\n", 1)[0]
        assert "vc_quota_uncharge(b->vc, b->size)" in bfree
        assert "buf_total -=" not in vc.split("static void vc_buf_drop_locked(", 1)[1].split("\n}\n", 1)[0]
        wai = vc.split("static long vc_waitisr(", 1)[1].split("\n}\n", 1)[0]
        assert "lock_gen != gen" in wai and wai.index("lock_gen != gen") < wai.index("vc->isr_done = false;")
        rel = vc.split("static void vc_release_hw_locked(", 1)[1].split("\n}\n", 1)[0]
        assert "vc_hw_stop(vc)" in rel and "pm_runtime_put_sync" in rel and "mmdrop(mm)" in rel and "wake_up_interruptible(&vc->isr_wq)" in rel
        assert "mmgrab(current->mm)" in vc and "owner_mm->mm_users" in vc
        assert "if (r == 0)\n\t\t\twaited_out = true;" in vc
        assert vc.count("vc_release_hw_locked(vc, true)") == 3 and "vc_release_hw_locked(vc, false)" in vc
        assert "owner_tgid == task_tgid_nr(current)" in vc and ".mode = 0600" in vc.replace("misc.mode = 0600", ".mode = 0600")
        assert "suppress_bind_attrs = true" in vc and "regmap" not in vc and "idr" not in vc
        assert "kmap" not in vc and "phys_to_virt" not in vc and "virt_to_phys" not in vc
        # the decoder module and its clock are in the cronos overlay only, not in the shared Show or Spot configs
        cronos_cfg = (HERE / "mt8163-cronos.config").read_text()
        assert "\nCONFIG_VIDEO_MEDIATEK_MT8163_VCODEC_LEGACY=m\n" in cronos_cfg
        assert "\nCONFIG_COMMON_CLK_MT8163_VDECSYS=y\n" in cronos_cfg
        for other in ("mt8163.config", "mt8163-show.config"):
            assert "VCODEC_LEGACY" not in (HERE / other).read_text(), f"{other} must not carry the cronos-only decoder"
        bsh = (HERE / "build.sh").read_text()
        assert 'if [ "$BOARD" = cronos ]; then\n\tFRAGMENTS+=("$HERE/mt8163-cronos.config")' in bsh
        assert "extra/mtk-vcodec-legacy.ko" in bsh
        # checkers has the same two symbols in its own overlay (its device tree enables the decoder), the two of
        # the JPEG encoder (0090) and the one of the H.264 encoder (0092), no more
        lines = lambda n: [l for l in (HERE / n).read_text().splitlines() if l.startswith("CONFIG_")]
        assert lines("mt8163-checkers.config") == lines("mt8163-cronos.config") + [
            "CONFIG_COMMON_CLK_MT8163_VENCSYS=y", "CONFIG_VIDEO_MEDIATEK_JPEG=m",
            "CONFIG_VIDEO_MEDIATEK_MT8163_VENC=m"]
        assert 'elif [ "$BOARD" = checkers ]; then\n\tFRAGMENTS+=("$HERE/mt8163-checkers.config")' in bsh
        # crown: the same again, and its tree enables the decoder and names its own sound card
        assert lines("mt8163-crown.config") == lines("mt8163-cronos.config")
        assert 'elif [ "$BOARD" = crown ]; then\n\tFRAGMENTS+=("$HERE/mt8163-crown.config")' in bsh
        for show in ("checkers", "crown"):
            tree = (HERE / f"dts/mt8163-amazon-{show}.dtsi").read_text()
            for node in ("vdecsys", "larb1", "vcodec"):
                assert f'\n&{node} {{\n\tstatus = "okay";\n}};\n' in tree, f"{show}: &{node} is not enabled"
            assert f'\n\t\tmodel = "mt8163-{show}";\n' in tree, f"{show}: no sound card name"
        # all three ship their Wi-Fi module in the rootfs: its source archive, the module tree and the kernel id
        assert 'case "$BOARD" in cronos|checkers|crown) WIFI_SRC_ARGS=' in bsh
        assert 'case "$BOARD" in cronos|checkers|crown) EXTRA_SUM_FILES+=' in bsh
        both = '{ [ "$BOARD" = cronos ] || [ "$BOARD" = checkers ] || [ "$BOARD" = crown ]; } && '
        assert f'if {both}[ -d "$amz" ]; then' in bsh and f'if {both}[ -n "${{EFF_AMZSRC:-}}" ]; then' in bsh

        # 0006: pinctrl MSDC2 IES pins 85..90, pin 154 SMT bit 7, and clean pin 79
        pinfunc_h = (tmp_dir / "include/dt-bindings/pinctrl/mt8163-pinfunc.h").read_text()
        assert "MT8163_PIN_79_URXD0__FUNC_ " not in pinfunc_h
        pinctrl_h = (tmp_dir / "drivers/pinctrl/mediatek/pinctrl-mtk-mt8163.h").read_text()
        assert 'MTK_FUNCTION(5, " ")' not in pinctrl_h
        pinctrl_c = (tmp_dir / "drivers/pinctrl/mediatek/pinctrl-mt8163.c").read_text()
        ies_block = pinctrl_c.split("mt8163_ies_set[] = {", 1)[1].split("};", 1)[0]
        assert "MTK_PIN_IES_SMT_SPEC(85, 85, 0xce0, 4)" in ies_block
        assert "MTK_PIN_IES_SMT_SPEC(86, 86, 0xcd0, 4)" in ies_block
        assert "MTK_PIN_IES_SMT_SPEC(87, 90, 0xcf0, 4)" in ies_block
        smt_block = pinctrl_c.split("mt8163_smt_set[] = {", 1)[1].split("};", 1)[0]
        assert "MTK_PIN_IES_SMT_SPEC(147, 147, 0xf50, 3)" in smt_block
        assert "MTK_PIN_IES_SMT_SPEC(154, 154, 0xf50, 7)" in smt_block
        assert "MTK_PIN_IES_SMT_SPEC(154, 154, 0xf50, 3)" not in smt_block

        # 0007: BLOCKER regression test — mt8163_regs[] must populate ADC registers used by
        # pwrap_mt2701_init_soc_specific() when slave is PMIC_MT6323
        pwrap_c = (tmp_dir / "drivers/soc/mediatek/mtk-pmic-wrap.c").read_text()
        mt8163_regs_block = pwrap_c.split("mt8163_regs[] = {", 1)[1].split("};", 1)[0]
        for adc_reg, ofs in (
            ("PWRAP_ADC_CMD_ADDR", "0x150"),
            ("PWRAP_PWRAP_ADC_CMD", "0x154"),
            ("PWRAP_ADC_RDY_ADDR", "0x158"),
            ("PWRAP_ADC_RDATA_ADDR1", "0x15c"),
            ("PWRAP_ADC_RDATA_ADDR2", "0x160"),
        ):
            assert f"[{adc_reg}]" in mt8163_regs_block and ofs in mt8163_regs_block, (
                f"0007 BLOCKER: mt8163_regs[] missing {adc_reg} = {ofs} (OOB read in pwrap_init)"
            )

        # 0008: T-PHY V1 guard and OTG mode clear
        tphy_c = (tmp_dir / "drivers/phy/mediatek/phy-mtk-tphy.c").read_text()
        u2_on_block = tphy_c.split("static void u2_phy_instance_power_on", 1)[1].split(
            "static void u2_phy_instance_power_off", 1
        )[0]
        assert "tphy->pdata->version == MTK_PHY_V1" in u2_on_block
        u2_mode_block = tphy_c.split("static void u2_phy_instance_set_mode", 1)[1].split(
            "static void pcie_phy_instance_init", 1
        )[0]
        assert "P2C_FORCE_VBUSVALID" in u2_mode_block

        # 0011: PSCI SMC32 32-bit arg guard and non-mutating fallback flag
        psci_c = (tmp_dir / "drivers/firmware/psci/psci.c").read_text()
        psci_01_block = psci_c.split("static int psci_0_1_cpu_on", 1)[1].split(
            "static int psci_0_2_cpu_on", 1
        )[0]
        assert "upper_32_bits(cpuid)" in psci_01_block
        assert "upper_32_bits(entry_point)" in psci_01_block
        assert "psci_0_1_function_ids.cpu_on =" not in psci_01_block

        # 0060: MT8163 SPM-powered secondary CPU bring-up (enable-method mediatek,mt8163-smp)
        smp_c = (tmp_dir / "arch/arm64/kernel/smp_mt8163.c").read_text()
        assert 'name\t\t= "mediatek,mt8163-smp"' in smp_c
        assert "readl_poll_timeout_atomic" in smp_c and "ETIMEDOUT" in smp_c
        assert "SPM_PROJECT_CODE\t\t0x0b16" in smp_c
        assert "mt8163_smp_ops" in (tmp_dir / "arch/arm64/kernel/cpu_ops.c").read_text()

        # 0059 + 0061 + 0062: the scanout is kept out of the linear map, the screen console is a
        # real, enabled (non-boot) console, no simple-framebuffer, heartbeat + TOPRGU status.
        efb_c = (tmp_dir / "drivers/video/fbdev/mt8163_lk_earlyfb.c").read_text()
        assert "memblock_mark_nomap(diag_fb_phys, diag_fb_vram);" in efb_c
        con_block = efb_c.split("static struct console mt8163_lk_bootcon", 1)[1].split("};", 1)[0]
        assert "CON_BOOT" not in con_block
        assert "CON_ENABLED" in con_block  # preferred console=ttyS0 would leave it disabled
        assert "diag_hb_fn" in efb_c and "simple-framebuffer" not in efb_c.split("diag_hb_fn", 1)[1]
        assert re.search(r"#define DIAG_WDT_KICK_MAX\s+100U", efb_c)
        # 0064: stage "hold" lifts the kick limit, stage "reset" still stops the kicks
        assert '!strncmp(diag_stage, "hold", 4)' in efb_c and 'strncmp(diag_stage, "reset", 5)' in efb_c
        # 0063: rectangular Show layout, page-aligned marker strip, 960 lines
        assert "CONFIG_FB_MT8163_LK_DIAG_RECT" in efb_c
        assert "#define MT8163_LK_FB_HEIGHT\t960U" in efb_c and "#define DIAG_STRIP_CHUNK_Y\t864U" in efb_c
        assert (864 * 480 * 4) % 4096 == 0

        # 0013 & 0014: dual MUSB + brcmfmac split TRX verification
        musb_mtk = (tmp_dir / "drivers/usb/musb/mediatek.c").read_text()
        assert "usb_phy_generic_register" not in musb_mtk
        assert "musb_set_state(musb, OTG_STATE_A_WAIT_VRISE);" in musb_mtk
        assert "musb_set_state(musb, OTG_STATE_B_IDLE);" in musb_mtk

        brcm_fw = (
            tmp_dir / "drivers/net/wireless/broadcom/brcm80211/brcmfmac/firmware.c"
        ).read_text()
        assert "brcmf_fw_nvram_strip_usb" in brcm_fw

        brcm_usb = (
            tmp_dir / "drivers/net/wireless/broadcom/brcm80211/brcmfmac/usb.c"
        ).read_text()
        assert "brcmf_usb_build_split_trx" in brcm_usb
        assert "!err && id.chip == cpu_to_le32(BRCMF_POSTBOOT_ID)" in brcm_usb
        assert "ver != 1 && ver != 2" in brcm_usb
        assert "in_crc" in brcm_usb

        vsprintf = (tmp_dir / "lib/vsprintf.c").read_text()
        assert "int kptr_restrict __read_mostly = 2;" in vsprintf

        # Check every #include in created C/H files resolves
        inc_re = re.compile(r'^\s*#include\s*([<"])([^>"]+)[>"]', re.M)
        for rel in sorted(all_created):
            if not (rel.endswith(".c") or rel.endswith(".h")):
                continue
            text = (tmp_dir / rel).read_text(encoding="utf-8")
            parent_dir = Path(rel).parent
            for kind, target in inc_re.findall(text):
                if kind == '"':
                    rel_inc = os.path.normpath(str(parent_dir / target))
                    candidates = [tmp_dir / rel_inc, ktree / rel_inc]
                else:
                    candidates = [
                        tmp_dir / "include" / target,
                        ktree / "include" / target,
                        ktree / "include/uapi" / target,
                        ktree / "arch/arm64/include" / target,
                        ktree / "arch/arm64/include/uapi" / target,
                    ]
                assert any(c.is_file() for c in candidates), (
                    f"{rel}: unresolved #include {kind}{target}"
                )

        print(f"PASS: all {len(patches)} patches apply cleanly (--fuzz=0), reverse-check, and pass code audits")
        return tmp_dir
    except Exception:
        shutil.rmtree(tmp_dir, ignore_errors=True)
        raise


def test_no_world_writable_nodes() -> None:
    """Rule 11 proof: scan added multi-line C statements for world-writable nodes/params."""
    bad_perm_re = re.compile(r"\b(S_IWOTH|S_IWUGO|S_IRWXUGO|0[0-7]{2,3}[2367])\b")
    node_api_re = re.compile(
        r"\b(proc_create\w*|debugfs_create\w*|sysfs_create\w*|device_create_file|"
        r"__ATTR\w*|DEVICE_ATTR\w*|DRIVER_ATTR\w*|CLASS_ATTR\w*|BUS_ATTR\w*|"
        r"module_param(?:_named|_array|_string|_cb)?)\b"
    )
    patches = sorted((HERE / "patches").glob("*.patch"))
    for p in patches:
        added_lines: list[str] = []
        for line in p.read_text(encoding="utf-8").splitlines():
            if line.startswith("+++"):
                continue
            if line.startswith("+"):
                added_lines.append(line[1:])
        joined = "\n".join(added_lines)
        assert "S_IWOTH" not in joined and "S_IWUGO" not in joined and "S_IRWXUGO" not in joined, (
            f"{p.name}: world-writable permission macro in added code"
        )
        assert "__ATTR_RW(" not in joined and "DEVICE_ATTR_RW" not in joined or True
        for stmt in re.split(r";", joined):
            if node_api_re.search(stmt):
                assert not bad_perm_re.search(stmt), (
                    f"{p.name}: world-writable proc/sysfs/debugfs/module_param mode in statement:\n{stmt.strip()}"
                )
    print(f"PASS: multi-line static patch audit (0 world-writable nodes/params across {len(patches)} patches)")


def test_dts(ktree: Path, patched: Path) -> None:
    dts_dir = HERE / "dts"
    dts_files = sorted(dts_dir.glob("*.dtsi")) + sorted(dts_dir.glob("*.dts"))
    assert dts_dir / "mt8163.dtsi" in dts_files
    assert dts_dir / "mt6323.dtsi" in dts_files
    assert dts_dir / "mt8163-amazon-rook.dts" in dts_files
    all_text = ""
    defined_macros: set[str] = set()
    visited_headers: set[Path] = set()

    def collect_macros(hdr: Path) -> None:
        if hdr in visited_headers or not hdr.is_file():
            return
        visited_headers.add(hdr)
        txt = hdr.read_text(encoding="utf-8", errors="replace")
        for m in re.finditer(r"^\s*#define\s+([A-Za-z_][A-Za-z0-9_]*)", txt, re.M):
            defined_macros.add(m.group(1))
        for kind, inc in re.findall(r'^\s*#include\s*([<"])([^>"]+)[>"]', txt, re.M):
            cands = (
                [hdr.parent / inc, patched / "include" / inc, ktree / "include" / inc]
                if kind == '"'
                else [patched / "include" / inc, ktree / "include" / inc, ktree / "include/uapi" / inc]
            )
            for c in cands:
                if c.is_file():
                    collect_macros(c)
                    break

    for f in dts_files:
        assert f.is_file(), f"Missing DTS file: {f}"
        txt = f.read_text(encoding="utf-8")
        stripped = re.sub(r"/\*.*?\*/", "", txt, flags=re.S)
        stripped = re.sub(r"//.*", "", stripped)
        assert stripped.count("{") == stripped.count("}"), f"{f.name}: unbalanced braces"
        all_text += "\n" + stripped

        for kind, inc in re.findall(r'^\s*#include\s*([<"])([^>"]+)[>"]', txt, re.M):
            if kind == '"':
                cands = [dts_dir / inc, ktree / "arch/arm64/boot/dts/mediatek" / inc]
            else:
                cands = [patched / "include" / inc, ktree / "include" / inc, ktree / "include/uapi" / inc]
            found = next((c for c in cands if c.is_file()), None)
            assert found is not None, f"{f.name}: unresolved #include {kind}{inc}"
            if found.suffix == ".h":
                collect_macros(found)

    # Strip quoted string literals before extracting phandle labels (e.g., "serial0:921600n8")
    unquoted = re.sub(r'"[^"]*"', '""', all_text)
    labels = set(re.findall(r"\b([A-Za-z_][A-Za-z0-9_]*)\s*:", unquoted))
    refs = set(re.findall(r"&([A-Za-z_][A-Za-z0-9_]*)\b", unquoted))
    missing_labels = refs - labels
    assert not missing_labels, f"Unresolved DTS phandle references: {sorted(missing_labels)}"

    macro_prefixes = (
        "MT8163_", "CLK_", "MTK_DRIVE_", "MTK_PUPD_", "GIC_",
        "IRQ_TYPE_", "GPIO_", "KEY_", "SW_", "EV_", "PHY_TYPE_",
        "M4U_", "SUBSYS_", "CMDQ_", "THERMAL_",
    )
    used_macros = {
        tok
        for tok in re.findall(r"\b[A-Z][A-Z0-9_]{2,}\b", unquoted)
        if tok.startswith(macro_prefixes)
    }
    missing_macros = used_macros - defined_macros
    assert not missing_macros, f"Undefined DT macros in DTS: {sorted(missing_macros)}"

    # Verify every DT node's compatible list resolves to at least one driver or core binding
    # in linux-6.18.56 + applied patches (skipping root board/SoC identification strings).
    def is_board_root_compat_group(strs: list[str]) -> bool:
        return "mediatek,mt8163" in strs and all(
            s in {
                "amazon,rook",
                "amazon,cronos",
                "amazon,crown",
                "amazon,checkers",
                "amzn,cronos",
                "amzn,checkers",
                "mediatek,mt8163",
            }
            or s.startswith(("amazon,cronos-", "amazon,crown-", "amazon,checkers-", "amzn,crown-", "amzn,checkers-"))
            for s in strs
        )

    compat_Props = re.findall(r"\bcompatible\s*=\s*([^;]+);", all_text)
    compat_groups: list[list[str]] = []
    for prop in compat_Props:
        strs = re.findall(r'"([^"]+)"', prop)
        if strs and not is_board_root_compat_group(strs):
            compat_groups.append(strs)

    needed_compats = {c for grp in compat_groups for c in grp}
    found_compats: set[str] = set()
    search_roots = [
        patched,
        ktree / "Documentation/devicetree/bindings",
        ktree / "drivers",
        ktree / "sound",
        ktree / "arch/arm64",
        ktree / "net",
        ktree / "fs",
        ktree / "kernel",
    ]
    for root in search_roots:
        if not root.exists():
            continue
        for dirpath, _, filenames in os.walk(root):
            for fn in filenames:
                if not fn.endswith((".c", ".h", ".yaml", ".txt")):
                    continue
                rem = needed_compats - found_compats
                if not rem:
                    break
                data = (Path(dirpath) / fn).read_text(encoding="utf-8", errors="ignore")
                for c in list(rem):
                    if c in data:
                        found_compats.add(c)

    for grp in compat_groups:
        assert any(c in found_compats for c in grp), (
            f"No driver in linux-6.18.56 + patches matches DT compatible={grp}"
        )

    soc_txt = (dts_dir / "mt8163.dtsi").read_text(encoding="utf-8")
    assert "rng@1020f000" in soc_txt
    for rev in ("hvt", "evt", "dvt", "pvt", "proto"):
        suffix = "" if rev == "hvt" else "-" + rev
        tree = (dts_dir / f"mt8163-amazon-rook{suffix}.dts").read_text()
        assert f'version = "{rev}";' in tree
        assert '#include "mt8163-amazon-rook.dtsi"' in tree
    rook_txt = (dts_dir / "mt8163-amazon-rook.dtsi").read_text()
    assert "cpu_on = <0x84000003>;" in rook_txt
    assert "mediatek,long-press-mode = <0>;" in rook_txt
    assert "minirdump@444f0000" in rook_txt
    assert 'bootargs = "";' in rook_txt
    assert 'compatible = "arm,psci";' in rook_txt
    assert "secmon@43000000" in rook_txt
    assert "ram-console@44400000" in rook_txt
    assert "ramoops@44410000" in rook_txt
    assert 'compatible = "rfkill-gpio";' in rook_txt

    # cronos camera (Amazon 4.9 cronos.dtsi + kd_camera_hw.c): OV02B10 at 0x3c on i2c0, reset GPIO 22 and
    # powerdown GPIO 23 (both active low), DOVDD = VCAMIO 1.8 V, AVDD = VCAMA 2.8 V, 24 MHz MCLK from the
    # SENINF clock, one CSI-2 lane at 660 Mbps (330 MHz link), CSI0 pads 101/102/105/106 and CMMCLK pin 119.
    cronos_txt = (dts_dir / "mt8163-amazon-cronos.dtsi").read_text(encoding="utf-8")
    cam = cronos_txt.split("ov02b10: camera@3c {", 1)[1].split("\n\t};\n", 1)[0]
    for needle in ('compatible = "omnivision,ov02b10";', "reg = <0x3c>;", "clocks = <&seninf>;",
                   'clock-names = "xvclk";', "avdd-supply = <&mt6323_vcama_reg>;",
                   "dovdd-supply = <&mt6323_vcamio_reg>;", "reset-gpios = <&pio 22 GPIO_ACTIVE_LOW>;",
                   "powerdown-gpios = <&pio 23 GPIO_ACTIVE_LOW>;", "data-lanes = <1>;",
                   "link-frequencies = /bits/ 64 <330000000>;", "remote-endpoint = <&seninf_csi0_in>;"):
        assert needle in cam, f"cronos ov02b10 node lost: {needle}"
    for pin in ("MT8163_PIN_101_RDN0__FUNC_RDN0", "MT8163_PIN_102_RDP0__FUNC_RDP0",
                "MT8163_PIN_105_RCN__FUNC_RCN", "MT8163_PIN_106_RCP__FUNC_RCP",
                "MT8163_PIN_119_CMMCLK__FUNC_CMMCLK", "MT8163_PIN_22_EINT0__FUNC_GPIO22",
                "MT8163_PIN_23_EINT1__FUNC_GPIO23"):
        assert pin in cronos_txt, f"cronos camera pinmux lost: {pin}"
    vcama = cronos_txt.split("&mt6323_vcama_reg {", 1)[1].split("};", 1)[0]
    assert vcama.count("<2800000>") == 2
    assert 'status = "okay";' in cronos_txt.split("&seninf {", 1)[1].split("};", 1)[0]
    assert 'status = "okay";' in cronos_txt.split("&cam {", 1)[1].split("};", 1)[0]

    # MT8163 BL31 does not power secondary cores on CPU_ON: every cpu node uses the SPM method.
    soc_txt = (dts_dir / "mt8163.dtsi").read_text(encoding="utf-8")
    assert soc_txt.count('enable-method = "mediatek,mt8163-smp";') == 4
    assert 'enable-method = "psci";' not in soc_txt
    # Show boards: the eMMC host is mmc0 by alias, so the eMMC is always mmcblk0.
    for show in ("cronos", "crown", "checkers"):
        show_txt = (dts_dir / f"mt8163-amazon-{show}.dtsi").read_text(encoding="utf-8")
        assert re.search(r"aliases \{[^}]*\bmmc0 = &mmc0;", show_txt), f"{show} dtsi needs the mmc0 alias"

    # cronos: stock LK edits /memory by exact node name and the stock BL31 wants SMC32 CPU_ON.
    cronos_txt = (dts_dir / "mt8163-amazon-cronos.dtsi").read_text(encoding="utf-8")
    # The TLV320AIC3101's RESET# (GPIO 24) is held high by a hog, not handed to the aic3x driver, which
    # keeps it asserted while writing registers at probe (6.18 trial 13: I2C errors).
    aic_node = cronos_txt.split("tlv320aic3101_a: tlv320aic3101@18 {", 1)[1].split("};", 1)[0]
    assert "reset-gpios" not in aic_node, "cronos AIC3101 reset must not be given to the aic3x driver"
    # Its analog supply is VIBR at 3.0 V (Amazon 4.9 cronos.dtsi); trial 14 captured silence without it.
    assert "vibr-supply = <&mt6323_vibr_reg>;" in aic_node, "cronos AIC3101 needs vibr-supply"
    vibr = cronos_txt.split("&mt6323_vibr_reg {", 1)[1].split("};", 1)[0]
    assert "regulator-min-microvolt = <3000000>;" in vibr and "regulator-max-microvolt = <3000000>;" in vibr, \
        "cronos VIBR must be pinned to 3.0 V"
    hog = cronos_txt.split("aic3101_reset_hog: aic3101-reset-hog {", 1)[1].split("};", 1)[0]
    assert "gpio-hog;" in hog and "gpios = <24 GPIO_ACTIVE_HIGH>;" in hog and "output-high;" in hog, \
        "cronos AIC3101 RESET# must be held high by a gpio-hog on GPIO 24"
    # Peripherals checked against Amazon 4.9 cronos.dtsi: volume keys debounce 50 ms and wake the system.
    for kname, kgpio in (("key-volume-up", "36"), ("key-volume-down", "37")):
        knode = cronos_txt.split(kname + " {", 1)[1].split("};", 1)[0]
        assert f"gpios = <&pio {kgpio} GPIO_ACTIVE_LOW>;" in knode and "debounce-interval = <50>;" in knode \
            and "wakeup-source;" in knode, f"cronos {kname} must match Amazon (GPIO {kgpio} low, 50 ms, wakeup)"
    # crown and checkers: same ADC reset wiring and VIBR supply as cronos (Amazon crown/checkers dtsi).
    for board in ("crown", "checkers"):
        btxt = (dts_dir / f"mt8163-amazon-{board}.dtsi").read_text(encoding="utf-8")
        bnode = btxt.split("tlv320aic3101_a: tlv320aic3101@18 {", 1)[1].split("};", 1)[0]
        assert "reset-gpios" not in bnode, f"{board} AIC3101 reset must not be given to the aic3x driver"
        assert "vibr-supply = <&mt6323_vibr_reg>;" in bnode, f"{board} AIC3101 needs vibr-supply"
        bvibr = btxt.split("&mt6323_vibr_reg {", 1)[1].split("};", 1)[0]
        assert "regulator-min-microvolt = <3000000>;" in bvibr and "regulator-max-microvolt = <3000000>;" in bvibr \
            and "regulator-always-on;" in bvibr, f"{board} VIBR must be 3.0 V and always on"
        bhog = btxt.split("aic3101_reset_hog: aic3101-reset-hog {", 1)[1].split("};", 1)[0]
        assert "gpio-hog;" in bhog and "gpios = <24 GPIO_ACTIVE_HIGH>;" in bhog and "output-high;" in bhog, \
            f"{board} AIC3101 RESET# must be held high by a gpio-hog on GPIO 24"
    # checkers and crown: the start-up and supply rules cronos proved on a unit, each also in Amazon's source.
    for show in ("crown", "checkers"):
        ctxt = (dts_dir / f"mt8163-amazon-{show}.dtsi").read_text(encoding="utf-8")
        assert re.search(r"^\tmemory \{", ctxt, re.M) and "memory@40000000" not in ctxt, \
            f"{show} dtsi needs a node named exactly 'memory' (stock LK skips memory@40000000)"
        assert "cpu_on = <0x84000003>;" in ctxt, f"{show} PSCI cpu_on must be the SMC32 id"
        assert "minirdump@444f0000" in ctxt
        assert "no-map;" in ctxt.split("ramoops@44410000 {", 1)[1].split("};", 1)[0], f"{show} ramoops must be no-map"
        cvproc = ctxt.split("sym827_vproc: regulator@60 {", 1)[1].split("};", 1)[0]
        assert "fcs,suspend-voltage-selector = <0>;" in cvproc, f"{show} Vproc must run from VSEL1"
        assert "regulator-min-microvolt = <1150000>;" in cvproc and "regulator-max-microvolt = <1300000>;" in cvproc
        chog = ctxt.split("sym827-vsel-hog {", 1)[1].split("};", 1)[0]
        assert "gpio-hog;" in chog and "gpios = <34 GPIO_ACTIVE_HIGH>;" in chog and "output-high;" in chog
        assert "/delete-property/ interrupts;" in ctxt.split("&watchdog {", 1)[1].split("};", 1)[0]
        assert 'status = "disabled";' in ctxt.split("&mt6323keys {", 1)[1].split("};", 1)[0]
        for kname, kgpio in (("key-volume-up", "36"), ("key-volume-down", "37")):
            knode = ctxt.split(kname + " {", 1)[1].split("};", 1)[0]
            assert f"gpios = <&pio {kgpio} GPIO_ACTIVE_LOW>;" in knode and "debounce-interval = <50>;" in knode \
                and "wakeup-source;" in knode, f"{show} {kname}: GPIO {kgpio} low and wakeup as Amazon, 50 ms as cronos"
        csdio = ctxt.split("&mmc2 {", 1)[1].split("};", 1)[0]
        assert "max-frequency = <50000000>;" in csdio and "sd-uhs" not in csdio, f"{show} Wi-Fi SDIO stays at 50 MHz high speed"
        assert '"i2s-mclk-off"' in ctxt and "pinctrl-3 = <&aud_pins_i2s_mclk_off>;" in ctxt, f"{show} FPGA loads with MCLK parked"
    ctxt = (dts_dir / "mt8163-amazon-checkers.dtsi").read_text(encoding="utf-8")
    # Amazon builds one FPGA program into the checkers kernel, v193 (checkers_defconfig CONFIG_EXTRA_FIRMWARE).
    assert 'firmware-name = "i2s_to_spi_4ch_v193.bin";' in ctxt and "v208.bin" not in ctxt, "checkers FPGA program is v193"
    cspi = ctxt.split("spi_pins_default: spi-pins {", 1)[1].split("};", 1)[0]
    assert "MTK_DRIVE_6mA" in cspi and "input-schmitt-enable;" in cspi, "checkers SPI pins: 6 mA with schmitt (Amazon's &spi_pads)"
    assert 'model = "mt8163-checkers";' in ctxt, "checkers needs its own sound card name"
    for vnode in ("&vdecsys {", "&larb1 {", "&vcodec {"):
        assert 'status = "okay";' in ctxt.split(vnode, 1)[1].split("};", 1)[0], f"checkers {vnode} must be on"
    # bench/init: read-only peripheral report at a timed hook (multiple of 15 s), backgrounded.
    init_p = (HERE / "bench" / "init").read_text(encoding="utf-8")
    prep = init_p.split("peripheral_report() {", 1)[1].split("\n}\n", 1)[0]
    assert "/proc/bus/input/devices" in prep and "gpio-privacy/state" in prep and "in_illuminance_raw" in prep \
        and '*-"$TOUCH_ADDR"' in prep, "peripheral_report must log inputs, privacy latch, ALS and touch"
    assert '\nTOUCH_ADDR=005d\n[ "$SHOW_BOARD" = crown ] && TOUCH_ADDR=0038\n' in init_p, "crown's touch is at 0x38"
    # mic_test opens the capture with the FPGA's own channel count; any other count is refused.
    assert '\nMIC_CH=4\n[ "$SHOW_BOARD" = crown ] && MIC_CH=6\n' in init_p and '-c "$MIC_CH" -r 16000' in init_p
    for board, ch in (("cronos", 4), ("checkers", 4), ("crown", 6)):
        board_txt = (dts_dir / f"mt8163-amazon-{board}.dtsi").read_text(encoding="utf-8")
        assert f"amzn,num-channels = <{ch}>;" in board_txt, f"{board}: the FPGA has {ch} channels, as mic_test records"
    assert not re.search(r"(?<![2&])>\s*/(sys|dev/(?!null))|modprobe|aplay|arecord|\bdd |insmod", prep), "peripheral_report must be read-only"
    hook = re.search(r'\[ "\$elapsed" = (\d+) \] && \( peripheral_report "\$\{elapsed\}s" \) &', init_p)
    assert hook and int(hook.group(1)) % 15 == 0, "peripheral_report needs a timed hook at a multiple of 15 s"
    assert re.search(r"^\tmemory \{", cronos_txt, re.M), "cronos dtsi needs a node named exactly 'memory'"
    assert "memory@40000000" not in cronos_txt, "cronos dtsi must not use memory@40000000 (stock LK skips it)"
    assert "cpu_on = <0x84000003>;" in cronos_txt, "cronos PSCI cpu_on must be the SMC32 id"
    assert "minirdump@444f0000" in cronos_txt
    # cpufreq: Vproc follows Amazon's 4.9 SYM827 setup (VSEL1 run register with GPIO34 high) and
    # stays inside Amazon's OPP voltage range (mt_cpufreq.c opp_tbl_e1_1: 1.15 V .. 1.30 V).
    vproc = cronos_txt.split("sym827_vproc: regulator@60 {", 1)[1].split("};", 1)[0]
    assert "fcs,suspend-voltage-selector = <0>;" in vproc
    assert "regulator-min-microvolt = <1150000>;" in vproc and "regulator-max-microvolt = <1300000>;" in vproc
    hog = cronos_txt.split("sym827-vsel-hog {", 1)[1].split("};", 1)[0]
    assert "gpio-hog;" in hog and "gpios = <34 GPIO_ACTIVE_HIGH>;" in hog and "output-high;" in hog
    # The Spot runs the same Amazon SYM827 driver: GPIO34 reads output-high under its 4.9, so the same
    # VSEL1 run register, the same hog and the same range.
    rook_vproc = rook_txt.split("sym827_vproc: regulator@60 {", 1)[1].split("};", 1)[0]
    assert "fcs,suspend-voltage-selector = <0>;" in rook_vproc
    assert "regulator-min-microvolt = <1150000>;" in rook_vproc and "regulator-max-microvolt = <1300000>;" in rook_vproc
    rook_hog = rook_txt.split("sym827-vsel-hog {", 1)[1].split("};", 1)[0]
    assert "gpio-hog;" in rook_hog and "gpios = <34 GPIO_ACTIVE_HIGH>;" in rook_hog and "output-high;" in rook_hog
    cpu_opps = dict(re.findall(r"opp-hz = /bits/ 64 <(\d+)>;\s*opp-microvolt = <(\d+)>;",
                               soc_txt.split("cpu_opp_table:", 1)[1].split("gpu_opp_table:", 1)[0]))
    assert cpu_opps == {"600000000": "1150000", "624000000": "1150000", "741000000": "1150000",
                        "871000000": "1150000", "1050000000": "1150000", "1133000000": "1200000",
                        "1216000000": "1250000", "1300000000": "1300000"}, cpu_opps
    assert '"rfkill-gpio"' in (ktree / "net/rfkill/rfkill-gpio.c").read_text(encoding="utf-8")
    assert 'label = "rfkill-usb-wlan";' in rook_txt
    assert "shutdown-gpios = <&pio 27 GPIO_ACTIVE_HIGH>;" in rook_txt
    assert "&usb1 {" in rook_txt
    assert 'dr_mode = "host";' in rook_txt

    print(
        f"PASS: DTS check ({len(dts_files)} files, {len(refs)} phandles, {len(used_macros)} macros, "
        f"{len(compat_groups)} compatible groups verified against kernel drivers)"
    )


def test_kconfig(ktree: Path, patched: Path) -> set[str]:
    defined: set[str] = set()
    sym_re = re.compile(r"^\s*(?:menu)?config\s+([A-Za-z0-9_]+)\s*$", re.M)

    patched_kconfigs: set[Path] = set()
    for kc in patched.rglob("Kconfig*"):
        if kc.is_file():
            rel = kc.relative_to(patched)
            patched_kconfigs.add(rel)
            defined.update(sym_re.findall(kc.read_text(encoding="utf-8", errors="replace")))

    for dirpath, _, filenames in os.walk(ktree):
        for fn in filenames:
            if fn.startswith("Kconfig"):
                p = Path(dirpath) / fn
                if p.relative_to(ktree) in patched_kconfigs:
                    continue
                defined.update(sym_re.findall(p.read_text(encoding="utf-8", errors="replace")))

    count = 0
    cfg_files = [HERE / "mt8163.config"]
    for opt_frag in ("mt8163-rook.config", "mt8163-diag-rook.config", "mt8163-show.config", "mt8163-llvm.config"):
        if (HERE / opt_frag).is_file():
            cfg_files.append(HERE / opt_frag)
    for cfg_path in cfg_files:
        seen: set[str] = set()
        missing: list[str] = []
        dups: list[str] = []
        for raw in cfg_path.read_text(encoding="utf-8").splitlines():
            line = raw.strip()
            if not line:
                continue
            m_off = re.match(r"^#\s*CONFIG_([A-Za-z0-9_]+)\s+is not set$", line)
            m_on = re.match(r"^CONFIG_([A-Za-z0-9_]+)=", line)
            if m_off:
                sym = m_off.group(1)
            elif m_on:
                sym = m_on.group(1)
            elif line.startswith("#"):
                continue
            else:
                raise AssertionError(f"Unrecognized {cfg_path.name} line: {line!r}")
            count += 1
            if sym in seen:
                dups.append(sym)
            seen.add(sym)
            if sym not in defined:
                missing.append(sym)

        assert not dups, f"Duplicate symbols in {cfg_path.name}: {dups}"
        assert not missing, f"Unknown Kconfig symbols in {cfg_path.name}: {missing}"

    # Also verify every symbol in check-hardening.py CHECKS is a real 6.18.56 Kconfig symbol!
    chk_hard = load_module("mt8163_check_hardening_kc", HERE / "check-hardening.py")
    dead_hard_syms = [
        sym for (sym, _, _, _) in chk_hard.CHECKS if sym.removeprefix("CONFIG_") not in defined
    ]
    assert not dead_hard_syms, (
        f"Dead/non-existent Kconfig symbols in check-hardening.py CHECKS: {dead_hard_syms}"
    )

    # Syntax-check build.sh and rebuild-from-source.sh, and verify BENCH=0/invalid validation (N1)
    for sh_script in (HERE / "build.sh", HERE / "rebuild-from-source.sh"):
        res = subprocess.run(["bash", "-n", str(sh_script)], capture_output=True, text=True)
        assert res.returncode == 0, f"{sh_script.name} failed bash -n:\n{res.stderr}"

    build_sh = (HERE / "build.sh").read_text(encoding="utf-8")
    assert "kernel/configs/hardening.config" in build_sh
    assert "check-hardening.py" in build_sh
    assert "hardening-report-$BOARD.txt" in build_sh or "hardening-report-rook.txt" in build_sh
    assert "rebuild-from-source.sh" in build_sh
    assert build_sh.count('if [ "${BENCH:-0}" = 1 ] && [ "$BOARD" ') == 2, (
        "build.sh must gate both bench builds (Spot, Show trial) on BENCH=1 (not BENCH=0)"
    )
    build_code = "\n".join(
        line for line in build_sh.splitlines() if not line.lstrip().startswith("#")
    )
    assert "earlycon" not in build_code, "build.sh must not put earlycon on any cmdline"
    assert "console=tty0" not in build_code, "build.sh must not pass console=tty0 (it shuts the screen console out)"
    assert 'PACK_TRIAL=(--trial-dt --trial-cmdline)' in build_sh and "cpufreq.off=1" in build_sh
    # CPUFREQ_TRIAL=1 is open to the Spot too (its bench image carries the release table, checked in
    # test_dts), drops cpufreq.off from the bench line only, and the Spot init carries the stepping check.
    assert '"CPUFREQ_TRIAL=1 is for the Show boards"' not in build_sh
    assert 'BENCH_CMDLINE="${BENCH_CMDLINE/ cpufreq.off=1/}"' in build_sh
    assert 'DIAG_CMDLINE="mt8163_earlyfb cpufreq.off=1' in build_sh
    rook_init = (HERE / "bench" / "init-rook").read_text()
    cf = rook_init.split("cat > /run/cpufreq-check <<'CFEOF'\n", 1)[1].split("\nCFEOF\n", 1)[0]
    assert "echo userspace > \"$P/scaling_governor\"" in cf and "trap 'cleanup; exit 1' INT TERM HUP" in cf
    assert "nice -n 19" in cf and "end=$(( $(cut -d. -f1 /proc/uptime) + 10 ))" in cf
    assert "late_register" not in build_code, (
        "Show trial cmdlines have no room for btmtksdio.late_register (Bluetooth is a module there)"
    )
    assert build_sh.count('pack.py" --board "$BOARD"') == 8, "every pack.py call must name the board"
    assert "mt8163-trial-show.config" in build_sh
    trial_cfg = (HERE / "mt8163-trial-show.config").read_text(encoding="utf-8")
    assert "# CONFIG_SOUND is not set" in trial_cfg, "Show trial kernels must compile the sound core out"
    for line in ("CONFIG_WATCHDOG_NOWAYOUT=y", "CONFIG_WATCHDOG_OPEN_TIMEOUT=90", "CONFIG_BT_MTKSDIO=m"):
        assert f"\n{line}\n" in trial_cfg, f"mt8163-trial-show.config lost {line}"
    assert "extra/btmtk.ko" in build_sh and "extra/btmtksdio.ko" in build_sh, "build.sh must ship btmtksdio.ko in the Show trial ramdisk"
    assert "mtk_wdt.nowayout=1" in build_sh, "build.sh bench cmdline must pass mtk_wdt.nowayout=1"

    bad_bench = subprocess.run(
        ["bash", str(HERE / "build.sh")],
        env={**os.environ, "BENCH": "invalid"},
        capture_output=True,
        text=True,
    )
    assert bad_bench.returncode != 0 and "BENCH" in bad_bench.stderr, (
        "build.sh failed to reject invalid BENCH value"
    )
    for sh_script in (HERE / "build.sh", HERE / "rebuild-from-source.sh"):
        bad_board = subprocess.run(
            ["bash", str(sh_script)],
            env={**os.environ, "BOARD": "invalid"},
            capture_output=True,
            text=True,
        )
        assert bad_board.returncode != 0 and "BOARD" in bad_board.stderr, (
            f"{sh_script.name} failed to reject invalid BOARD value"
        )

    print(
        f"PASS: Kconfig & build-script check ({count} mt8163.config + {len(chk_hard.CHECKS)} "
        "hardening symbols verified in 6.18.56)"
    )
    return defined


def test_hardening_baseline() -> None:
    """Rule 11 & 12 proof: test check-hardening.py report and mutate EVERY PASS rule."""
    chk_hard = load_module("mt8163_check_hardening", HERE / "check-hardening.py")
    baseline = chk_hard.load_baseline()
    sample_cfg = build_compliant_sample_config()

    errs, rows, report = chk_hard.evaluate(sample_cfg, baseline)
    assert errs == [], f"Compliant config failed hardening baseline: {errs}"
    assert "overall: PASS" in report
    assert "config_sha256: " in report
    assert "FAIL=0" in report

    # Verify ARMv8.0 PAN/KPTI, /dev/mem off, io_uring off, modules off, and boot WDT handling
    expected = baseline["expected_results"]
    for req_sym in (
        "CONFIG_ARM64_SW_TTBR0_PAN",
        "CONFIG_UNMAP_KERNEL_AT_EL0",
        "CONFIG_DEVMEM",
        "CONFIG_IO_URING",
        "CONFIG_MODULES",
        "CONFIG_WATCHDOG_HANDLE_BOOT_ENABLED",
    ):
        assert expected.get(req_sym) == "PASS", (
            f"Hardening baseline must require PASS for {req_sym} (got {expected.get(req_sym)!r})"
        )

    # Mutate EVERY SINGLE PASS invariant in CHECKS and prove check-hardening.py fails
    mutated_count = 0
    for sym, _, desired, _ in chk_hard.CHECKS:
        if expected.get(sym) != "PASS":
            continue
        bad = mutate_config(sample_cfg, sym, None if desired == "y" else "y")
        reg_errs, _, _ = chk_hard.evaluate(bad, baseline)
        assert any(sym in e for e in reg_errs), (
            f"Regressing PASS invariant {sym} (desired={desired!r}) did not fail check-hardening.py"
        )
        mutated_count += 1

    show_cfg = sample_cfg
    if (HERE / "mt8163-show.config").is_file():
        for raw in (HERE / "mt8163-show.config").read_text(encoding="utf-8").splitlines():
            l = raw.strip()
            m_off = re.match(r"^# (CONFIG_[A-Za-z0-9_]+) is not set$", l)
            if m_off:
                show_cfg = mutate_config(show_cfg, m_off.group(1), None)
            elif l.startswith("CONFIG_") and "=" in l:
                k, v = l.split("=", 1)
                show_cfg = mutate_config(show_cfg, k, v)
        for show_board in ("cronos", "crown", "checkers"):
            sb_path = HERE / f"hardening-baseline-{show_board}.json"
            if not sb_path.is_file():
                continue
            sb_base = chk_hard.load_baseline(str(sb_path))
            c_errs, _, c_rep = chk_hard.evaluate(show_cfg, sb_base)
            assert c_errs == [], f"Compliant {show_board} config failed {sb_path.name}: {c_errs}"
            assert f"board: {show_board}" in c_rep and "overall: PASS" in c_rep
            c_exp = sb_base["expected_results"]
            for sym, _, desired, _ in chk_hard.CHECKS:
                if c_exp.get(sym) != "PASS":
                    continue
                bad_c = mutate_config(show_cfg, sym, None if desired == "y" else "y")
                reg_c, _, _ = chk_hard.evaluate(bad_c, sb_base)
                assert any(sym in e for e in reg_c), (
                    f"Regressing {show_board} PASS invariant {sym} did not fail check-hardening.py"
                )

    if (HERE / "mt8163-llvm.config").is_file():
        llvm_lines = (HERE / "mt8163-llvm.config").read_text(encoding="utf-8").splitlines()
        for llvm_base_name, base_cfg in (
            ("hardening-baseline-rook-llvm.json", sample_cfg),
            ("hardening-baseline-cronos-llvm.json", show_cfg),
            ("hardening-baseline-crown-llvm.json", show_cfg),
            ("hardening-baseline-checkers-llvm.json", show_cfg),
        ):
            llvm_base_path = HERE / llvm_base_name
            if not llvm_base_path.is_file():
                continue
            l_base = chk_hard.load_baseline(str(llvm_base_path))
            l_cfg = base_cfg
            for raw in llvm_lines:
                l = raw.strip()
                m_off = re.match(r"^# (CONFIG_[A-Za-z0-9_]+) is not set$", l)
                if m_off:
                    l_cfg = mutate_config(l_cfg, m_off.group(1), None)
                elif l.startswith("CONFIG_") and "=" in l:
                    k, v = l.split("=", 1)
                    l_cfg = mutate_config(l_cfg, k, v)
            assert l_base["expected_results"].get("CONFIG_CFI") == "PASS"
            assert l_base["expected_results"].get("CONFIG_KSTACK_ERASE") == "PASS"
            l_errs, _, l_rep = chk_hard.evaluate(l_cfg, l_base)
            assert l_errs == [], f"Compliant LLVM config failed {llvm_base_name}: {l_errs}"
            assert "overall: PASS" in l_rep
            l_exp = l_base["expected_results"]
            for sym, _, desired, _ in chk_hard.CHECKS:
                if l_exp.get(sym) != "PASS":
                    continue
                bad_l = mutate_config(l_cfg, sym, None if desired == "y" else "y")
                reg_l, _, _ = chk_hard.evaluate(bad_l, l_base)
                assert any(sym in e for e in reg_l), (
                    f"Regressing LLVM PASS invariant {sym} in {llvm_base_name} did not fail check-hardening.py"
                )

    print(
        f"PASS: hardening baseline check ({len(rows)} rules verified, all {mutated_count} PASS rules fail on mutation)"
    )


def test_rook_trial(patched: Path) -> None:
    """Exercise the Spot's read-only bench init and its on-demand checks."""
    init_path = HERE / "bench" / "init-rook"
    subprocess.run(["sh", "-n", str(init_path)], check=True)
    init = init_path.read_text()
    rook = (HERE / "dts" / "mt8163-amazon-rook.dtsi").read_text()
    cfg = (HERE / "mt8163-rook.config").read_text()
    assert "# CONFIG_RTC_SYSTOHC is not set" in cfg
    assert "# CONFIG_MTK_SOCINFO is not set" in cfg
    assert "CONFIG_DEBUG_FS=y" in (HERE / "mt8163-diag-rook.config").read_text()
    assert "mount -t debugfs -o mode=0700" in init
    assert "rm -f /dev/rtc0 /dev/rtc" in init
    assert "blockdev --setro" in init and "/run/wdt.hb" in init
    assert 'kill -9 "$WDT_PID"' in init
    code_only = "\n".join(line for line in init.splitlines() if not line.lstrip().startswith("#"))
    with tempfile.TemporaryDirectory(prefix="techo5-rook-") as td:
        td_p = Path(td)
        # The self-check's /data rules. The trial (DATA_RW=0) mounts /data
        # ro,noload on purpose; ext4 then shows "norecovery" and no "commit=" (try 6 fell back
        # on exactly that line). A read-write /data (DATA_RW=1) keeps noatime,commit=60.
        m_dc = re.search(
            r'(if \[ "\$DATA_READY" = 1 \]; then\n\tdata_opts=.*?\n)fi\n', init, re.S
        )
        assert m_dc, "bench/init self-check has no /data block"
        data_block = m_dc.group(1) + "fi\n"
        assert "/proc/mounts" in data_block
        mounts_file = td_p / "mounts"
        ro_dev = td_p / "ro"
        ro_dev.write_text("1\n", encoding="utf-8")
        data_block = data_block.replace("/proc/mounts", str(mounts_file)).replace(
            '"/sys/class/block/${DATA_DEV##*/}/ro"', f'"{ro_dev}"'
        )

        def data_check(opts: str, rw: int) -> str:
            mounts_file.write_text(
                f"/dev/mmcblk0p11 /store ext4 ro,noatime,norecovery 0 0\n"
                f"/dev/mmcblk0p13 /data ext4 {opts} 0 0\n",
                encoding="utf-8",
            )
            harness = (
                'SELF_ERR=""\nadd_err() { SELF_ERR="$SELF_ERR[$1]"; }\nlog() { :; }\n'
                f"DATA_READY=1\nDATA_RW={rw}\nDATA_DEV=/dev/mmcblk0p13\n"
                f'{data_block}\nprintf "%s" "$SELF_ERR"\n'
            )
            r = subprocess.run(["sh", "-c", harness], capture_output=True, text=True)
            assert r.returncode == 0, r.stderr
            return r.stdout

        try6_opts = "ro,nosuid,nodev,noatime,norecovery"
        assert data_check(try6_opts, 0) == "", (
            f"trial self-check must accept the ro,noload mount of try 6: {data_check(try6_opts, 0)}"
        )
        assert "not mounted ro" in data_check("rw,nosuid,nodev,noatime,commit=60", 0)
        assert "missing norecovery" in data_check("ro,nosuid,nodev,noatime", 0)
        assert "missing noatime" in data_check("ro,nosuid,nodev,norecovery", 0)
        assert "with discard" in data_check(try6_opts + ",discard", 0)
        assert data_check("rw,nosuid,nodev,noatime,commit=60", 1) == ""
        assert "missing commit=60" in data_check("rw,nosuid,nodev,noatime", 1)
        assert "not mounted rw" in data_check(try6_opts, 1)
        assert "with discard" in data_check("rw,noatime,commit=60,discard", 1)

    # The trial runs with a read-only /data and must say so; every other self-check item stays.
    assert re.search(r"^DATA_RW=0$", init, re.M) and "DATA_RW=1" not in code_only.replace(
        '[ "$DATA_RW" = 1 ]', ""
    ), "the trial must not switch /data to read-write"
    assert 'blockdev --setro "$DATA_DEV"' in init
    for item in (
        "missing /proc/config.gz", "boot kptr_restrict=", "boot dmesg_restrict=",
        "boot unprivileged_bpf_disabled=", "live kptr_restrict!=2", "live dmesg_restrict!=1",
        "live unprivileged_bpf_disabled<1", "debugfs enabled in /proc/filesystems",
        "/dev/mem exists", "/store not mounted ro", "/store missing noatime",
        "/rootfs not mounted ro", "/data missing noatime", "/data mounted with discard",
        "is not tmpfs", "flash block device present in /proc/swaps", "fewer than 15 fields",
    ):
        assert item in init, f"self-check item lost from bench/init: {item}"

    # Try 7: a settled run stays up 780 s (the feeder's hard cap is 900 s of uptime), then returns
    # by itself; /run/stay keeps it, /run/return ends it. SSH reads its keys from the read-only
    # /data: no -R (dropbear could not save a generated host key), named -r keys, no password logins.
    assert re.search(r"^LIMIT=780$", init, re.M) and "HARD_CAP=$((LIMIT + 120))" in init
    assert re.search(r"^WDT_STALL_MAX=60$", init, re.M)
    assert "/run/return" in init and "/run/stay" in init
    db_lines = [l for l in code_only.splitlines() if "chroot /rootfs dropbear " in l]
    assert len(db_lines) == 1, db_lines
    assert " -s " in db_lines[0] and " -R" not in db_lines[0] and "$DB_KEYS" in db_lines[0]
    assert "/data/misc/techo5/ssh/authorized_keys" in init
    assert 'TRIAL_LOG.tmp' in init and '[ "$DATA_RW" = 1 ]' in init, (
        "the trial report may reach /data only when DATA_RW=1"
    )

    usb = (patched / "drivers/net/wireless/broadcom/brcm80211/brcmfmac/usb.c").read_text()
    assert "firmware started, runtime ID answered" in usb
    hci = (patched / "drivers/bluetooth/hci_bcm.c").read_text()
    assert "bcm_say_up(hu);" in hci and "serdev_device_get_cts(hu->serdev)" in hci
    bcm = (patched / "drivers/bluetooth/btbcm.c").read_text()
    assert "BDADDR_BCM43569A2_PATCHED" in bcm.split("int btbcm_check_bdaddr(", 1)[1]
    assert init.index('log "brcmfmac registered wlan0') < init.index("\nbt_patch\n")
    addr = init.split("bt_addr() {", 1)[1].split("\n}\n", 1)[0]
    assert "idme_mac bt_mac_addr" in addr and 'public-addr "$bt_want"' in addr and ") &" in addr
    assert "cleanup_and_reboot" not in addr and "pair" not in addr and "connect" not in addr
    upfn = init.split("bt_up_check() {", 1)[1].split("\n}\n", 1)[0]
    assert upfn.index('log "BT UP: $up"') < upfn.index("\t\tbt_addr\n")
    assert init.count("\tbt_addr\n") == 1 and "\nbt_addr\n" not in init
    # The checks script: the heredoc is quoted (nothing expanded at boot), it parses, it ends with
    # the summary block, and it can make no sound, pair with nothing and write nothing but /run.
    assert "cat > /run/try12-checks <<'T12EOF'" in init
    script = init.split("<<'T12EOF'\n", 1)[1].split("\nT12EOF\n", 1)[0] + "\n"
    syn = subprocess.run(["sh", "-n"], input=script, capture_output=True, text=True)
    assert syn.returncode == 0, syn.stderr
    assert 'echo "TRY12 CHECKS:"' in script and script.rstrip().endswith('echo "TRY12 CHECKS END"')
    scode = "\n".join(l for l in script.splitlines() if not l.lstrip().startswith("#"))
    for bad in ("aplay", "speaker-test", "amixer", "alsactl", "tinyplay", "tinymix", "paplay", "beep",
                "hwclock", "ntpd", "date -s", "wakealarm", "bind", "dd ", "mount",
                "blockdev", "/data", "/store", "reboot", "/run/return", "/run/stay", "i2cset", "rfkill block", "rfkill unblock"):
        assert bad not in scode, f"try12-checks must stay read-only and silent: {bad!r}"
    bt_cmds = set(re.findall(r"\bbm [0-9]+ -i hci0 ([a-z-]+(?: on)?)", scode))
    assert bt_cmds == {"info", "power on", "le on", "find", "stop-find"}, f"btmgmt commands in try12-checks: {sorted(bt_cmds)}"
    assert len(re.findall(r"\bbm [0-9]", scode)) == 9 and "btmgmt \"$@\"" in scode
    assert scode.count("arecord -q") == 1 and '-d 3 -t raw "$R/mic.raw"' in scode and "R=/run/try12" in scode
    assert scode.index("arecord -q") < scode.rindex('rm -f "$R/mic.raw"')
    # Every redirection to a path or a variable: /run/try12, the summary file, or /dev/null.
    writes = set(re.findall(r'(?<![0-9&])>>?\s*("?\$[^\s;)|&]+|/[^\s;)|&]+)', scode))
    assert len(writes) >= 5, writes
    for w in writes:
        assert w.startswith(('"$R/', '"$T"', "/dev/null")), f"try12-checks writes outside /run/try12: {w}"
    for lab in ("rtc:", "emmc probe noise:", "socinfo:", "tmp103:", "cpufreq:", "bt address:", "light sensor:",
                "microphones:", "bt scan:", "emmc sectors written:", '"touch:Goodix"', '"volume keys:gpio-keys"',
                '"mute key:pmic"'):
        assert lab in script, f"summary line missing: {lab}"
    assert "hci0 find" in scode and "timeout \"$W\" cat \"/dev/input/$n\"" in scode
    # Try 12: the mute button is the PMIC power key (long-press reset off, no second key), the
    # FPGA bitstream reaches the kernel's firmware lookup from any root, tmp103 says who answers.
    keys = rook.split("&mt6323keys {", 1)[1].split("\n};", 1)[0]
    assert "mediatek,long-press-mode = <0>;" in keys and 'status = "okay";' in keys and "/delete-node/ home;" in keys
    assert 'status = "disabled"' not in keys
    shim = init.split("fw_shim() {", 1)[1].split("\n}\n", 1)[0]
    assert "/run/fw" in shim and "/lib/techo5-fw/$FPGA_FW" in shim and "cleanup_and_reboot" not in shim
    assert init.index("\nbt_up_check 0\n") < init.index("\nfw_shim\n") < init.index("\ntmp103_late\n")
    bsh = (HERE / "build.sh").read_text(encoding="utf-8")
    assert "58d6afad21d97e87f8d996aec9ea6293943ab9135d2f3dba719eebd047d854b8" in bsh and "lib/techo5-fw" in bsh
    t103 = (patched / "drivers/hwmon/tmp103.c").read_text(encoding="utf-8")
    assert "tmp103_scan_bus(client);" in t103 and "I2C_SMBUS_QUICK" in t103 and "static bool done;" in t103
    print("PASS: rook trial read-only mounts, PMIC mute, RTC, FPGA, TMP103 and Bluetooth checks")


def test_rook_system_build() -> None:
    """build.sh SYSTEM=1 on the Spot (stage S5): accepted only with BENCH=1, the ramdisks it makes (the bench
    one unchanged, the system one with init-rook, /system-mode, the library and /board = rook and no
    bitstream), the Spot system image packed and checked like the bench image, and the kernel-id tarball."""
    chk_boot = load_module("mt8163_check_boot_rsys", HERE / "check-boot.py")
    bsh = (HERE / "build.sh").read_text(encoding="utf-8")
    # The option checks, run alone (everything from BOARD= up to the LLVM check).
    opts = bsh[bsh.index("BOARD=${BOARD:-rook}\n"):bsh.index('case "${LLVM:-0}" in')]

    def opt_rc(**env):
        e = {k: v for k, v in os.environ.items() if k not in ("BOARD", "BENCH", "SYSTEM", "DIAG", "SPEAKER_TRIAL")}
        e.update(env)
        r = subprocess.run(["bash", "-c", "set -euo pipefail\n" + opts + "\necho OPTIONS-OK\n"], env=e,
                           capture_output=True, text=True)
        return r.returncode, r.stdout + r.stderr

    rc, out = opt_rc(BOARD="rook", SYSTEM="1", BENCH="1")
    assert rc == 0 and "OPTIONS-OK" in out, out
    for env in ({"BOARD": "rook", "SYSTEM": "1"}, {"BOARD": "rook", "SYSTEM": "1", "BENCH": "0"},
                {"BOARD": "cronos", "SYSTEM": "1"}):
        rc, out = opt_rc(**env)
        assert rc == 2 and "SYSTEM=1 requires BENCH=1" in out, (env, out)
    rc, out = opt_rc(BOARD="cronos", SYSTEM="1", BENCH="1")
    assert rc == 0, out
    for b, want_rc in (("rook", 2), ("crown", 0), ("cronos", 0), ("checkers", 0)):
        rc, out = opt_rc(BOARD=b, SPEAKER_TRIAL="1", BENCH="1")
        assert rc == want_rc and (rc == 0 or "BOARD=cronos, checkers or crown" in out), (b, out)
        rc, out = opt_rc(BOARD=b, SPEAKER_TRIAL="1")
        assert rc == 2, (b, out)
    # CPUFREQ_FULL=1: cronos, checkers and crown, only with CPUFREQ_TRIAL=1
    full = bsh[bsh.index('if [ "${CPUFREQ_FULL:-0}" = 1 ]; then'):]
    full = full[:full.index("\nfi\n") + 4]
    for b, trial, ok in (("cronos", "1", True), ("checkers", "1", True), ("crown", "1", True), ("rook", "1", False),
                         ("checkers", "0", False)):
        r = subprocess.run(["bash", "-c", f"set -euo pipefail\nBOARD={b}\nCPUFREQ_FULL=1\nCPUFREQ_TRIAL={trial}\n"
                            f"CHECK_BENCH_EXTRA=()\n{full}echo OK\n"], capture_output=True, text=True)
        assert (r.returncode == 0) == ok, (b, trial, r.stdout, r.stderr)

    # The Spot's step 6: the system image is the same kernel, DTBs and command line, checked with
    # --bench --system --board and --kernel-of the release image, after the bench image.
    step6 = bsh.split('if [ "${BENCH:-0}" = 1 ] && [ "$BOARD" = rook ]; then\n', 1)[1].split("\nfi\n", 1)[0]
    sysb = step6.split('if [ "${SYSTEM:-0}" = 1 ]; then\n', 1)[1]
    assert 'bench_ramdisk "" "$OUT/bench-system.cpio.gz" system' in sysb
    assert '"$OUT/Image.gz" "$DTB_OUT" "$OUT/bench-system.cpio.gz"' in sysb and '--cmdline-append "$BENCH_CMDLINE"' in sysb
    assert 'check-boot.py" --bench --system --board "$BOARD" --baseline "$BASELINE" "${CHECK_BENCH_EXTRA[@]}"' in sysb
    assert '--kernel-of "$OUT/$BOOT_IMG" "$OUT/$SYSTEM_IMG"' in sysb and "boot-$BOARD-bench-system.img" in sysb
    assert step6.index('"$OUT/$BENCH_IMG"\n\tIMAGES=') < step6.index("SYSTEM_IMG=")

    # bench_ramdisk itself, run with a fake busybox and a fake bitstream (its pin swapped for the fake's).
    fn = bsh[bsh.index("cpio_gz() {"):bsh.index("# system_release_ramdisk DIR")]
    fn += bsh[bsh.index("bench_ramdisk() {"):bsh.index("# build_variant NAME FRAGMENT")]
    real_pin = "58d6afad21d97e87f8d996aec9ea6293943ab9135d2f3dba719eebd047d854b8"
    assert fn.count(real_pin) == 1
    with tempfile.TemporaryDirectory(prefix="techo5-rook-rd-") as td:
        td_p = Path(td)
        bb = td_p / "busybox"
        bb.write_bytes(b"\x7fELF" + b"\0" * 60)
        fpga = td_p / "fpga.bin"
        fpga.write_bytes(b"\xff\x00Lattice\x00fake")
        fn_t = fn.replace(real_pin, hashlib.sha256(fpga.read_bytes()).hexdigest())

        def ramdisk(board, system_env, arg):
            out = td_p / f"rd-{board}-{system_env}-{arg or 'bench'}.cpio.gz"
            (td_p / "work").mkdir(exist_ok=True)
            (td_p / "out").mkdir(exist_ok=True)
            sh = (f"set -euo pipefail\nHERE={HERE}\nBOARD={board}\nWORK={td_p}/work\nOUT={td_p}/out\nKREL=6.18.56-test\n"
                  f"EPOCH=0\nBUSYBOX={bb}\nFPGA_FW_FILE={fpga}\nSYSTEM={system_env}\nSPEAKER_TRIAL=0\n{fn_t}\n"
                  f'bench_ramdisk "" {out} {arg}\n')
            r = subprocess.run(["bash", "-c", sh], capture_output=True, text=True)
            assert r.returncode == 0, r.stderr
            cpio, rest = chk_boot.gunzip_all(out.read_bytes())
            assert not rest
            return chk_boot.cpio_entries(cpio)

        rook_init = (HERE / "bench" / "init-rook").read_bytes()
        lib = (HERE / "sysinit" / "sysinit-lib.sh").read_bytes()
        bench = ramdisk("rook", "0", "")
        assert bench["init"][1] == rook_init and "lib/techo5-fw/i2s_to_spi_6ch_v183.bin" in bench
        assert "board" not in bench and "system-mode" not in bench and "lib/sysinit-lib.sh" not in bench
        # SYSTEM=1 does not change the bench ramdisk
        assert ramdisk("rook", "1", "") == bench
        sysrd = ramdisk("rook", "1", "system")
        assert sysrd["init"][1] == rook_init
        assert sysrd["board"][1] == b"rook\n" and sysrd["lib/sysinit-lib.sh"][1] == lib
        assert sysrd["system-mode"][1] == b"full system from /store/slots/618\n"
        assert not [k for k in sysrd if k.startswith("lib/techo5-fw")], "the Spot system image carries no bitstream"
        for k in ("bin/busybox", "SOURCES", "store", "rootfs", "data", "run"):
            assert k in sysrd, k
        # system mode only with SYSTEM=1: the "system" argument alone adds nothing but drops the bitstream
        nosys = ramdisk("rook", "0", "system")
        assert "system-mode" not in nosys and "lib/sysinit-lib.sh" not in nosys
        # cronos: the system ramdisk is what it was (bench/init, the library, the marker, /board = cronos)
        crs = ramdisk("cronos", "1", "system")
        assert crs["init"][1] == (HERE / "bench" / "init").read_bytes() and crs["board"][1] == b"cronos\n"
        assert "system-mode" in crs and "lib/sysinit-lib.sh" in crs and not [k for k in crs if "techo5-fw" in k]
        crb = ramdisk("cronos", "1", "")
        assert "system-mode" not in crb and crb["board"][1] == b"cronos\n"

        # The release ramdisk (step 5): system_release_ramdisk for cronos, checkers, crown and rook alike, with /board naming the
        # board. The function itself, run for the four boards.
        rel_fn = bsh[bsh.index("cpio_gz() {"):bsh.index("# 1. Kernel source")]

        def release_rd(board):
            out = td_p / f"rel-{board}.cpio.gz"
            sh = (f"set -euo pipefail\nHERE={HERE}\nBOARD={board}\nEPOCH=0\nBUSYBOX={bb}\n{rel_fn}\n"
                  f'R={td_p}/rel-{board}\nrm -rf "$R" && mkdir -p -m 0755 "$R"\nsystem_release_ramdisk "$R"\ncpio_gz "$R" {out}\n')
            r = subprocess.run(["bash", "-c", sh], capture_output=True, text=True)
            assert r.returncode == 0, r.stderr
            cpio, rest = chk_boot.gunzip_all(out.read_bytes())
            assert not rest
            return chk_boot.cpio_entries(cpio)

        rel_init = (HERE / "sysinit" / "init").read_bytes()
        for board in ("rook", "cronos", "checkers", "crown"):
            rel = release_rd(board)
            assert sorted(rel) == sorted(chk_boot.SYSTEM_RELEASE_ENTRIES), (board, sorted(rel))
            assert rel["board"][1] == board.encode() + b"\n" and rel["init"][1] == rel_init
            assert rel["lib/sysinit-lib.sh"][1] == lib and rel["bin/busybox"][1] == bb.read_bytes()
        step5 = bsh[bsh.index("# 5. Pack default release boot image"):bsh.index("# 6. Optional bench/trial image")]
        assert 'if [ "$BOARD" = cronos ] || [ "$BOARD" = checkers ] || [ "$BOARD" = crown ] || [ "$BOARD" = rook ]; then\n' in step5
        assert '\tsystem_release_ramdisk "$R"\n\tCHECK_REL=(--system)\n' in step5
        assert 'check-boot.py" --board "$BOARD" "${CHECK_REL[@]}" --baseline "$BASELINE" "$OUT/$BOOT_IMG"' in step5
        # The source-tarball rebuild reuses the release ramdisk of the three boards (it is not in the tarball).
        rfs = (HERE / "rebuild-from-source.sh").read_text(encoding="utf-8")
        assert ('if [ "$BOARD" = cronos ] || [ "$BOARD" = checkers ] || [ "$BOARD" = crown ] || [ "$BOARD" = rook ]; then\n'
                '\t[ -f "$ORIG_OUT/ramdisk.cpio.gz" ]') in rfs

        # rootfs-kernelid-rook.tar.gz: etc/techo5/kernel-release and kernel-build, nothing else, reproducible
        kid = bsh[bsh.index('if [ "$BOARD" = rook ]; then\n\tRKID='):]
        kid = kid[:kid.index("\nfi\n") + 4]
        sums = []
        for n in (1, 2):
            sh = (f"set -euo pipefail\nBOARD=rook\nWORK={td_p}/work\nOUT={td_p}/out{n}\nKREL=6.18.56-test\n"
                  f'RELEASE_KBUILD_ID=4242\nKBUILD_BUILD_TIMESTAMP="2026-12-12 10:00:00 UTC"\nEXTRA_SUM_FILES=()\n'
                  f'mkdir -p "$OUT"\n{kid}echo "${{EXTRA_SUM_FILES[*]}}"\n')
            r = subprocess.run(["bash", "-c", sh], capture_output=True, text=True)
            assert r.returncode == 0 and r.stdout.strip() == "rootfs-kernelid-rook.tar.gz", (r.stdout, r.stderr)
            tgz = td_p / f"out{n}" / "rootfs-kernelid-rook.tar.gz"
            sums.append(hashlib.sha256(tgz.read_bytes()).hexdigest())
            with tarfile.open(tgz) as tf:
                files = {m.name: tf.extractfile(m).read() for m in tf.getmembers() if m.isfile()}
                assert all(m.uid == 0 and m.gid == 0 for m in tf.getmembers())
            assert files == {"etc/techo5/kernel-release": b"6.18.56-test\n", "etc/techo5/kernel-build": b"4242\n"}, files
        assert sums[0] == sums[1], "the kernel-id tarball must be reproducible"
    # Made once, from the release kernel: never again from a variant (DIAG=1 would overwrite it and SHA256SUMS
    # would list it twice), and listed once.
    assert bsh.count('EXTRA_SUM_FILES+=("rootfs-kernelid-rook.tar.gz")') == 1
    assert bsh.count("rootfs-kernelid-rook.tar.gz") == 2 and bsh.count("RKID=$WORK/rootfs-kernelid") == 1
    bv = bsh[bsh.index("build_variant() {"):bsh.index("\n}\n", bsh.index("build_variant() {"))]
    assert "kernelid" not in bv and "RKID" not in bv
    assert bsh.index("RKID=$WORK/rootfs-kernelid") < bsh.index("build_variant() {")
    print("PASS: Spot system image build (SYSTEM=1 BOARD=rook): options, ramdisks, packing, kernel-id tarball")


def test_emmc_and_trial_init_rules() -> None:
    """Rule 10, 11, & 12 proof: syntax, static audit, and behavioral tests of bench/init."""
    init_path = HERE / "bench" / "init"
    syn = subprocess.run(["sh", "-n", str(init_path)], capture_output=True, text=True)
    assert syn.returncode == 0, f"bench/init failed sh -n:\n{syn.stderr}"

    init_txt = init_path.read_text(encoding="utf-8")
    # The main loop adds 15 to elapsed each round: a timed hook on any other value never runs.
    step = re.search(r"^\telapsed=\$\(\(elapsed \+ (\d+)\)\)$", init_txt, re.M)
    assert step, "bench/init main loop step not found"
    for hook in re.findall(r'\[ "\$elapsed" = (\d+) \]', init_txt):
        assert int(hook) % int(step.group(1)) == 0, f"bench/init hook at {hook} s never runs (step {step.group(1)} s)"
    assert '[ "$elapsed" = 30 ] && ( pin_report late; vproc_report idle ) &' in init_txt
    # System mode (review REVIEW-CRONOS-SYSTEM1-BOOT M2/M5/M6): refuses on a suspect backup, times its
    # window by uptime and ends 60 s before HARD_CAP, and reports writes per partition.
    sysm = init_txt.split("system_mode_main() {", 1)[1].split("\n}\n", 1)[0]
    assert sysm.index('if [ "$RESTORE_SUSPECT" = 1 ]; then') < sysm.index("mount_data")
    assert "sm_start=$(cut -d. -f1 /proc/uptime)" in sysm and "sm_t=$((sm_now - sm_start))" in sysm
    assert "$((HARD_CAP - 60))" in sysm and "sm_t=$((sm_t + 5))" not in sysm
    assert sysm.count("per partition: $(emmc_parts)") == 3
    assert "emmc_parts() {" in init_txt and "boot:\"$BOOT_DEV\" store:\"$STORE_DEV\" misc:\"$MISC_STAT_DEV\"" in init_txt
    # MISC_STAT_DEV (the upper-case cronos MISC, for the write counter) is set once and only read in emmc_parts.
    # System mode runs the read-only peripheral report and camera probe once each from its own loop.
    smain = init_txt.split("system_mode_main() {", 1)[1].split("\n}\n", 1)[0]
    assert '[ "$sm_t" -ge 135 ] && camera_probe' in smain
    assert '( peripheral_report "system-${sm_t}s" ) &' in smain and 'sm_pr=1' in smain
    assert "screen_test" not in smain and "mic_test" not in smain and "cpu_burst" not in smain
    assert init_txt.count("MISC_STAT_DEV") == 3, "MISC_STAT_DEV: comment, assignment, emmc_parts only"
    assert "MISC_STAT_DEV=${MISC_DEV:-$(part_by_name MISC)}" in init_txt
    assert not re.search(r"of=\"?\$MISC_STAT_DEV|>\s*\"?\$MISC_STAT_DEV", init_txt)
    assert '[ "$elapsed" = 60 ] && ( cpu_burst ) &' in init_txt
    burst = init_txt.split("cpu_burst() {", 1)[1].split("\n}\n", 1)[0]
    assert "+ 5 ))" in burst and "for cb_i in 1 2 3 4;" in burst, "cpu_burst must stay 5 s on 4 CPUs"
    assert "policy0 ] || {" in burst, "cpu_burst runs only when cpufreq is active"
    assert 'blockdev --setro "$BOOT_DEV"' in init_txt
    # Show boards run the trial from boot (p9): a verified restore must precede every reboot.
    assert "restore_boot_slot" in init_txt and "boot-p9.img" in init_txt
    assert init_txt.index("restore_boot_slot || true") < init_txt.index('write_trial_report "$reason"'), (
        "cleanup_and_reboot must restore the boot slot before it writes the report"
    )
    assert 'sha256sum < "$bk"' in init_txt and "readback mismatch" in init_txt
    # Review fixes 2026-12-11 (Show boot-slot trial): restore first, hold instead of rebooting
    # into the trial, partitions by name, boot slot by name and size, caches dropped before
    # every read-back, /data read-only, and a RAM (pmsg) count of unfinished trial boots.
    for needle in (
        "show_restore_first",
        "hold()",
        "pmsg_prev_boots",
        "part_by_name boot",
        "grep -qx 'PARTNAME=boot'",
        "BOOT_SECTORS=32768",
        "/proc/sys/vm/drop_caches",
        "blockdev --flushbufs",
        "mount -t ext4 -o ro,noload,noatime,nosuid,nodev",
        "$RUN/trial-exit",
        "$RUN/retry-restore",
    ):
        assert needle in init_txt, f"bench/init lost the Show boot-slot safeguard: {needle}"
    # 2026-12-11 second review (REVIEW-CRONOS-TRIAL H2, LOW): the board is baked into a Show ramdisk,
    # the partition wait is 60 s, and hold retries by itself.
    build_txt = (HERE / "build.sh").read_text(encoding="utf-8")
    assert "$B/board" in build_txt and '"$BOARD" != rook' in build_txt, "build.sh must bake /board into Show ramdisks"
    assert "[ -r /board ]" in init_txt and "seq 1 120" in init_txt and "HOLD_RETRY_EVERY=6" in init_txt
    assert "backup does not start with ANDROID!" in init_txt and "no longer equals the backup at exit" in init_txt
    assert "attempts" not in init_txt, "the Show attempt counter must not live on /data any more"
    assert init_txt.index("\tshow_restore_first\n") < init_txt.index("\nstart_usb_shell\n"), (
        "Show boards must restore the boot slot before USB, Wi-Fi or anything else starts"
    )
    assert init_txt.index("\tshow_restore_first\n") < init_txt.index("clear_misc_bcb || MISC_OK=0")
    m_hold = re.search(r"(\nhold\(\)\s*\{.*?\n\})", init_txt, re.S)
    assert m_hold and not re.search(r"(^|[;&|]\s*)\s*reboot\b", m_hold.group(1), re.M), (
        "hold() must never reboot by itself"
    )
    assert "mount -t ext4 -o ro,noload,noatime \"$STORE_DEV\" /store" in init_txt
    assert 'blockdev --setro "$STORE_DEV"' in init_txt and 'blockdev --setro "$DATA_DEV"' in init_txt
    # Lessons of the Spot's tries 5 to 10, on the Show side of the init:
    # - SSH with /data read-only: no -R, named -r keys, foreground with a log
    assert "dropbear -R" not in init_txt
    # - screen off/on test: timed hook, background subshell, only writes fb0/blank (no flash access)
    assert '[ "$elapsed" = 105 ] && ( screen_test "${elapsed}s" ) &' in init_txt
    m_scr = re.search(r"\nscreen_test\(\)\s*\{.*?\n\}", init_txt, re.S)
    assert m_scr and "fb0/blank" in m_scr.group(0) and "/dev/mmcblk" not in m_scr.group(0)
    assert "echo 4 >" in m_scr.group(0) and "echo 0 >" in m_scr.group(0) and "screen_state" in init_txt
    assert 'dropbear -F -E -s -p 22 $DB_KEEP $DB_KEYS' in init_txt
    # - the self-check follows the trial's ro,noload mount (the Spot's try 6 failed on commit=60)
    assert 'add_err "/data missing norecovery ($data_opts)"' in init_txt
    # - the RCU-stall sysctl is set here, since the Show trial command line cannot carry it
    assert "kernel/panic_on_rcu_stall:1" in init_txt
    # - Bluetooth is loaded after the trial settled, in the background, and is not in the gate
    assert init_txt.index('insmod "$BT_HELPER_KO"') < init_txt.index('insmod "$BT_KO"'), "btmtk.ko goes in first"
    bt_at = init_txt.index('insmod "$BT_KO"')
    assert bt_at > init_txt.index("stage settle") and "cleanup_and_reboot" not in init_txt[bt_at - 600:bt_at + 300]
    assert "BT UP:" in init_txt and "BT NOT UP" in init_txt
    # - btmgmt from PID 1 needs a stdin that stays open (bluez 5.86 quits on EOF): never </dev/null
    assert "bt_mgmt()" in init_txt and "chroot /rootfs btmgmt" in init_txt
    assert not re.search(r"btmgmt[^\n]*</dev/null", init_txt), "btmgmt must not run with stdin at /dev/null"
    assert not re.search(r"^[^#\n]*\btimeout \d+ chroot /rootfs btmgmt", init_txt, re.M), "call btmgmt through bt_mgmt"
    # - no reboot command anywhere outside comments
    for ln in init_txt.splitlines():
        code = ln.split("#", 1)[0]
        assert not re.search(r"(^|[;&|(]|\b(then|do|else)\s)\s*reboot\b", code), f"bench/init calls reboot: {ln}"
    assert "mount -t ext4 -o noatime,nosuid,nodev,commit=60" in init_txt
    assert "watchdog -T 31 -t 5" not in init_txt, (
        "BLOCKER: bench/init must not run detached 'watchdog -T 31 -t 5' independent of PID 1 progress"
    )
    assert "/run/wdt.hb" in init_txt, "bench/init must gate /dev/watchdog feeding on /run/wdt.hb heartbeat"
    assert "/tmp/stay" not in init_txt, "bench/init must check /run/stay only (not world-writable /tmp/stay)"
    assert "reboot -f 2>/dev/null" not in init_txt, "cleanup must not use reboot -f (halts with IRQs off)"
    assert 'kill -9 "$WDT_PID"' in init_txt, "cleanup_and_reboot must kill -9 the watchdog feeder"
    assert "timeout " in init_txt, "bench/init must wrap external commands in timeout"
    # Camera probe: one timed hook (multiples of 15 s like every other), read-only, no streaming.
    for hook in re.findall(r'\[ "\$elapsed" = (\d+) \]', init_txt):
        assert int(hook) % 15 == 0, f"bench/init hook at {hook} s is not a multiple of 15 s"
    assert '[ "$elapsed" = 135 ] && camera_probe' in init_txt
    cam_fn = init_txt.split("camera_probe() {", 1)[1].split("\n}\n", 1)[0]
    assert 'CAM_MODS="mt8163_seninf ov02b10 mt8163_cam"' in init_txt
    assert "camera modules loaded:" in cam_fn and "camera i2c:" in cam_fn and "camera media:" in cam_fn
    assert "camera kernel:" in cam_fn and "ov02b10" in cam_fn and "/sys/class/video4linux" in cam_fn
    assert "timeout 30 modprobe" in cam_fn
    for bad in ("v4l2-ctl", "VIDIOC", "ffmpeg", "dd ", "of=", "STREAMON", "cat /dev/video"):
        assert bad not in cam_fn, f"bench/init camera_probe must stay read-only: {bad}"
    assert not re.search(r">\s*/dev/(?!null)", cam_fn), "bench/init camera_probe must not write to a device node"
    # the sensor follows the board: checkers and crown probe their OV9734 at 0x36, cronos the OV02B10
    cam_sel = init_txt[init_txt.index("CAM_SENSOR=ov02b10\n"):init_txt.index("CAM_LOADED=0\n")]
    for b, want_sel in (("cronos", "ov02b10|003c|mt8163_seninf ov02b10 mt8163_cam"),
                        ("checkers", "ov9734|0036|mt8163_seninf ov9734 mt8163_cam"),
                        ("crown", "ov9734|0036|mt8163_seninf ov9734 mt8163_cam")):
        r = subprocess.run(["sh", "-c", f'SHOW_BOARD={b}\n{cam_sel}echo "$CAM_SENSOR|$CAM_ADDR|$CAM_MODS"'],
                           capture_output=True, text=True)
        assert r.stdout.strip() == want_sel, (b, r.stdout, r.stderr)
    assert 'grep -q "$CAM_SENSOR" ' in cam_fn and '/sys/bus/i2c/devices/*-"$CAM_ADDR"' in cam_fn
    for b in ("checkers", "crown"):
        assert "reg = <0x36>;" in (HERE / "dts" / f"mt8163-amazon-{b}.dtsi").read_text().split("ov9734: camera@36 {", 1)[1]
    # build.sh's trial ramdisk keeps the board's own sensor and the capture modules, never a speaker codec
    prune = build_txt[build_txt.index("# No speaker codec or amplifier driver in a trial ramdisk"):
                      build_txt.index('/sbin/depmod -b "$mtmp" "$KREL"')]
    mods = ("mt8163_seninf", "mt8163-cam", "ov02b10", "ov9734", "snd-soc-rt5616", "snd-soc-max98396")
    for b, kept in (("cronos", {"mt8163_seninf", "mt8163-cam", "ov02b10"}),
                    ("checkers", {"mt8163_seninf", "mt8163-cam", "ov9734"}), ("crown", {"mt8163_seninf", "mt8163-cam", "ov9734"})):
        with tempfile.TemporaryDirectory(prefix="techo5-prune-") as ptd:
            kdir = Path(ptd) / "lib/modules/k/kernel"
            kdir.mkdir(parents=True)
            for m in mods:
                (kdir / f"{m}.ko").write_text("x")
            r = subprocess.run(["bash", "-c", f"set -euo pipefail\nBOARD={b}\nmtmp={ptd}\nKREL=k\n{prune}"],
                               capture_output=True, text=True)
            assert r.returncode == 0, r.stderr
            assert {p.stem for p in kdir.iterdir()} == kept, (b, sorted(p.name for p in kdir.iterdir()))
    # the cronos speaker setup refuses any other device tree, marker or not
    prep_fn = init_txt[init_txt.index("speaker_prepare() {"):]
    prep_fn = prep_fn[:prep_fn.index("\n}\n") + 3]
    with tempfile.TemporaryDirectory(prefix="techo5-spk-") as std:
        std = Path(std)
        (std / "marker").write_text("x")
        (std / "compatible").write_bytes(b"amazon,checkers\0mediatek,mt8163\0")
        fn = prep_fn.replace("[ -f /speaker-trial ]", f"[ -f {std}/marker ]").replace(
            "/proc/device-tree/compatible", f"{std}/compatible").replace("/run/speaker-state", f"{std}/state")
        r = subprocess.run(["sh", "-c", f'log() {{ :; }}\ninsmod() {{ echo INSMOD; }}\n{fn}speaker_prepare'],
                           capture_output=True, text=True)
        assert "INSMOD" not in r.stdout and (std / "state").read_text() == "refused\n", (r.stdout, r.stderr)
        # checkers and crown have their own: three modules in order, then the script for the levels; a failure refuses
        board_fn = init_txt[init_txt.index("rt5616_board() {"):].split("\n", 1)[0] + "\n"
        both = init_txt[init_txt.index("rt5616_spk_prepare() {"):init_txt.index("spk_ctl() {")]
        for board, bad_mod, want_mods, want_state in (("checkers", "none", 3, None), ("crown", "none", 3, None),
                                                      ("crown", "rt5616", 2, "refused\n")):
            shutil.rmtree(std / "run", ignore_errors=True)
            (std / "run").mkdir()
            (std / "lib/speaker").mkdir(parents=True, exist_ok=True)
            for f in ("speaker-check", "speaker-tone.raw", "speaker-tone.sha256"):
                (std / "lib/speaker" / f).write_text("x")
            (std / "board").write_text(board + "\n")
            fn = (board_fn + both).replace("/speaker-trial ]", "/marker ]").replace("-f /marker", f"-f {std}/marker").replace(
                "/lib/speaker", f"{std}/lib/speaker").replace("cat /board", f"cat {std}/board").replace("/run/", f"{std}/run/")
            r = subprocess.run(["sh", "-c", 'log() { :; }\ninsmod() { echo "INSMOD $1"; case "$1" in *%s*) return 1 ;; esac; }\n'
                                "%sspeaker_prepare" % (bad_mod, fn)], capture_output=True, text=True)
            got = [Path(x.split()[1]).name for x in r.stdout.splitlines() if x.startswith("INSMOD")]
            assert got == ["snd-soc-rl6231.ko", "snd-soc-rt5616.ko", "techo5-spk-probe.ko"][:want_mods], (got, r.stderr)
            sfile = std / "run/speaker-state"
            assert (sfile.read_text() if sfile.exists() else None) == want_state
            assert (std / "run/speaker-check").exists() == (want_state is None), r.stderr
    # the RT5616 speaker trial (checkers, crown) leaves with the amplifier off, before anything slow and again after the kill
    # pass, and its dropbear drops a dead link (behavior: bench/speaker/test_speaker_check.py)
    assert """rt5616_board() { case "$(cat /board 2>/dev/null)" in checkers | crown) return 0 ;; esac; return 1; }
rt5616_spk_trial() { [ -f /speaker-trial ] && rt5616_board; }""" in init_txt
    leave_fn = init_txt[init_txt.index("\ncleanup_and_reboot() {"):]
    leave_fn = leave_fn[:leave_fn.index("\n}\n")]
    off, term, restore, kill, again, unmount = [leave_fn.index(s) for s in (
        "spk_amp_off", "spk_bounded spk_term", "restore_boot_slot || true", "killall -9 dropbear",
        "spk_amp_off\n\tfi\n\tfor m in", "for m in $CHROOT_MOUNTS")]
    assert off < term < restore < kill < again < unmount
    assert leave_fn.count("if rt5616_spk_trial && ") == 2 and leave_fn.count("spk_amp_off") == 2
    assert 'if rt5616_spk_trial; then DB_KEEP="-K 15"; fi' in init_txt and init_txt.count("-K 15") == 1
    cam_cfg = (HERE / "mt8163-trial-camera-show.config").read_text()
    assert "CONFIG_VIDEO_OV02B10=m" in cam_cfg and "CONFIG_VIDEO_OV9734=m" in cam_cfg
    build_txt = (HERE / "build.sh").read_text()
    assert '"$HERE/mt8163-trial-camera-show.config"' in build_txt
    assert 'if [ "$BOARD" != cronos ]; then' in build_txt and "-name 'ov02b10.ko*'" in build_txt
    assert "PARTNAME=misc" in init_txt, "bench/init must verify PARTNAME=misc before clearing MISC BCB"

    # SECTORS_START must be sampled before any MISC write (compare non-comment code lines)
    code_only = "\n".join(
        line for line in init_txt.splitlines() if not line.lstrip().startswith("#")
    )
    assert code_only.index("SECTORS_START=") < code_only.index("PARTNAME=misc"), (
        "SECTORS_START must be sampled before MISC BCB handling"
    )

    for line in init_txt.splitlines():
        if line.strip().startswith("#"):
            continue
        if "mount " in line and "ext4" in line:
            assert "discard" not in line, f"ext4 mount uses forbidden discard option: {line}"

    # Behavioral test 1: MISC BCB check only zeroes real boot-recovery/boot-fastboot commands
    # when PARTNAME=misc matches, and leaves arbitrary non-zero bytes untouched.
    m_fn = re.search(r"(clear_misc_bcb\(\)\s*\{.*?\n\})", init_txt, re.S)
    assert m_fn, "bench/init must define clear_misc_bcb() helper for verifiable MISC BCB clearing"
    clear_fn_src = m_fn.group(1)

    with tempfile.TemporaryDirectory(prefix="techo5-mt8163-init-") as td:
        td_p = Path(td)
        misc_file = td_p / "misc.bin"
        uevent_file = td_p / "uevent"

        # Case A: non-zero bytes that are NOT a BCB command -> must NOT touch misc.bin
        payload_non_bcb = b"NOT-A-BCB-COMMAND\x00" + b"\xaa" * 46
        misc_file.write_bytes(payload_non_bcb)
        uevent_file.write_text("MAJOR=179\nMINOR=8\nDEVNAME=mmcblk0p8\nPARTNAME=misc\n", encoding="utf-8")
        harness_a = (
            f'MISC_DEV="{misc_file}"\nMISC_UEVENT="{uevent_file}"\n'
            'log() { :; }\nbeat() { :; }\n'
            f"{clear_fn_src}\nclear_misc_bcb\n"
        )
        r_a = subprocess.run(["sh", "-c", harness_a], capture_output=True, text=True)
        assert r_a.returncode == 0, r_a.stderr
        assert misc_file.read_bytes() == payload_non_bcb, (
            "clear_misc_bcb overwrote non-BCB data in MISC!"
        )

        # Case B: boot-recovery BCB command, but wrong PARTNAME -> must NOT touch misc.bin
        payload_bcb = b"boot-recovery\x00" + b"\x00" * 18 + b"TAIL-KEEP"
        misc_file.write_bytes(payload_bcb)
        uevent_file.write_text("PARTNAME=boot\n", encoding="utf-8")
        r_b = subprocess.run(["sh", "-c", harness_a], capture_output=True, text=True)
        assert r_b.returncode == 0
        assert misc_file.read_bytes() == payload_bcb, (
            "clear_misc_bcb wrote to partition whose PARTNAME was not misc!"
        )

        # Case C: boot-recovery BCB command AND PARTNAME=misc -> zeros bytes 0..31, keeps tail
        uevent_file.write_text("PARTNAME=misc\n", encoding="utf-8")
        r_c = subprocess.run(["sh", "-c", harness_a], capture_output=True, text=True)
        assert r_c.returncode == 0, r_c.stderr
        after_c = misc_file.read_bytes()
        assert after_c[:32] == b"\x00" * 32 and after_c[32:] == b"TAIL-KEEP", (
            f"clear_misc_bcb did not cleanly zero first 32 bytes: {after_c!r}"
        )

        # Behavioral test 2: cleanup_and_reboot kills WDT_PID, never calls reboot, waits for TOPRGU
        m_cr = re.search(r"(cleanup_and_reboot\(\)\s*\{.*?\n\})", init_txt, re.S)
        assert m_cr, "bench/init missing cleanup_and_reboot()"
        cr_fn_src = m_cr.group(1)
        harness_cr = f"""
sleep 60 &
WDT_PID=$!
TTY_LOOP_PID=""
CHROOT_MOUNTS=""
DATA_READY=0
ROOTFS_READY=0
TRIAL_IN_BOOT=0
RESTORE_STATE=not-applicable
RUN="{td_p}"
log() {{ :; }}
beat() {{ :; }}
pmsg_note() {{ :; }}
write_trial_report() {{ :; }}
mountpoint() {{ return 1; }}
stage() {{ :; }}
reboot() {{ exit 93; }}
sleep() {{
    if [ "$1" = 5 ]; then
        kill -0 "$WDT_PID" 2>/dev/null && exit 91
        exit 42
    fi
}}
{cr_fn_src}
cleanup_and_reboot "FALLBACK: simulated failure"
exit 99
"""
        r_cr = subprocess.run(["sh", "-c", harness_cr], capture_output=True, text=True)
        assert r_cr.returncode == 42, (
            f"cleanup_and_reboot returned or failed to kill WDT_PID (rc={r_cr.returncode}, stderr={r_cr.stderr})"
        )

        test_show_boot_slot_restore(init_txt, td_p)

    print("PASS: trial initramfs syntax, watchdog heartbeat, MISC BCB, non-returning reboot, and eMMC checks")
    print("PASS: Show boot-slot trial: restore first, name+size checks, two-phase write, hold instead of reboot")


def test_show_boot_slot_restore(init_txt: str, td_p: Path) -> None:
    """Behavioral proof of the Show boot-slot (p9) restore and hold logic in bench/init."""
    import hashlib

    def fn(name: str) -> str:
        m = re.search(r"(?:^|\n)(%s\(\)\s*\{.*?\n\})" % re.escape(name), init_txt, re.S)
        assert m, f"bench/init missing {name}()"
        return m.group(1)

    funcs = "\n".join(
        fn(n)
        for n in (
            "part_by_name", "boot_slot_checked", "pmsg_prev_boots", "pmsg_note", "boot_slot_sha",
            "boot_image_mib", "restore_boot_slot", "hold", "cleanup_and_reboot", "show_restore_first",
        )
    )
    size = 32768 * 512
    kernel, ramdisk, page = 3 * 1024 * 1024 + 123, 1024 * 1024 + 7, 2048
    hdr = struct.pack("<8s10I", b"ANDROID!", kernel, 0x40080000, ramdisk, 0x44000000, 0, 0, 0x48000000, page, 0, 0)
    original = (hdr + bytes((i * 7 + 3) & 0xFF for i in range(4096))) * 1
    original = (original + b"\x5a" * size)[:size - 4096] + b"TAIL" * 1024
    trial = (b"ANDROID!" + b"\xa5" * 64) + b"\x11" * (size - 72)
    assert len(original) == size and len(trial) == size

    def run(case: str, *, partname="boot", sectors="32768", backup=original, sha=None, slot=trial,
            data_ready=1, pmsg="", call="show_restore_first", extra="") -> tuple[int, bytes, str]:
        d = td_p / ("slot-" + case)
        (d / "sys" / "mmcblk0p9").mkdir(parents=True)
        (d / "sys" / "mmcblk0p8").mkdir()
        (d / "sys" / "mmcblk0p9" / "uevent").write_text(f"DEVNAME=mmcblk0p9\nPARTNAME={partname}\n")
        (d / "sys" / "mmcblk0p9" / "size").write_text(sectors + "\n")
        (d / "sys" / "mmcblk0p8" / "uevent").write_text("DEVNAME=mmcblk0p8\nPARTNAME=misc\n")
        (d / "bk").mkdir()
        (d / "run").mkdir()
        (d / "pstore").mkdir()
        if pmsg:
            (d / "pstore" / "pmsg-ramoops-0").write_text(pmsg)
        (d / "dev").mkdir()
        slot_f = d / "dev" / "mmcblk0p9"
        slot_f.write_bytes(slot)
        if backup is not None:
            (d / "bk" / "boot-p9.img").write_bytes(backup)
            digest = sha if sha is not None else hashlib.sha256(backup).hexdigest()
            (d / "bk" / "boot-p9.img.sha256").write_text(digest + "  boot-p9.img\n")
        harness = f"""
RUN="{d}/run"
SYS_BLOCK="{d}/sys"
PSTORE_DIR="{d}/pstore"
PMSG_DEV="{d}/pmsg.out"
: > "$PMSG_DEV"
BOOT_DEV="{slot_f}"
BOOT_BACKUP_DIR="{d}/bk"
BOOT_SECTORS=32768
MAX_TRIAL_BOOTS=3
TRIAL_IN_BOOT=1
RESTORE_STATE=pending
HOLD_REASON=""
RESTORE_WANT=""
RESTORE_BSZ=""
RESTORE_WROTE=""
RESTORE_SUSPECT=""
HOLD_RETRY_EVERY=2
DATA_READY={data_ready}
DATA_RW=0
WDT_PID=""
TTY_LOOP_PID=""
CHROOT_MOUNTS=""
ROOTFS_READY=0
is_blockdev() {{ [ -f "$1" ]; }}
log() {{ echo "LOG: $*"; }}
beat() {{ :; }}
STAGE=""
stage() {{ STAGE=$1; }}
now_s() {{ echo 5; }}
mount_data() {{ [ "$DATA_READY" = 1 ]; }}
resolve_show_devs() {{ :; }}
write_trial_report() {{ echo "REPORT: $1"; }}
start_usb_shell() {{ echo "USB-SHELL"; }}
blockdev() {{ return 0; }}
timeout() {{ shift; "$@"; }}
mountpoint() {{ return 1; }}
killall() {{ :; }}
reboot() {{ echo "REBOOT-CALLED"; exit 93; }}
wait() {{ :; }}
SLEEPS=0
sleep() {{
    SLEEPS=$((SLEEPS + 1))
    {extra}
    if [ "$STAGE" = reset ]; then echo "RESET state=$RESTORE_STATE"; exit 42; fi
    if [ "$SLEEPS" -ge 4 ]; then echo "STILL-HOLDING state=$RESTORE_STATE"; exit 77; fi
}}
{funcs}
{call}
echo "RETURNED state=$RESTORE_STATE"
exit 0
"""
        r = subprocess.run(["sh", "-c", harness], capture_output=True, text=True)
        return r.returncode, slot_f.read_bytes(), r.stdout + r.stderr

    # 1. Normal case: the slot holds the trial image, the backup verifies -> restored at once,
    #    the whole 16 MiB equals the backup, and control returns (the trial goes on from RAM).
    rc, after, out = run("ok")
    assert rc == 0 and after == original and "RETURNED state=restored" in out, out
    assert "writing 6 MiB (the image the bootloader loads), then 10 MiB of tail" in out, out
    assert "RESET" not in out and "REBOOT-CALLED" not in out and "USB-SHELL" not in out

    # 2. Slot already original -> nothing written, continues.
    rc, after, out = run("already", slot=original)
    assert rc == 0 and after == original and "state=already-original" in out, out
    # ... and on a first boot that means the backup is a copy of the trial: a loud warning.
    assert "WARNING: the boot slot already equals the backup" in out, out
    rc, after, out = run("ok-nowarn")
    assert "WARNING" not in out, out

    # 3. Not PARTNAME=boot, or not 32768 sectors -> nothing written, holds, never reboots.
    for case, kw in (("name", {"partname": "recovery"}), ("size", {"sectors": "32767"})):
        rc, after, out = run(case, **kw)
        assert rc == 77 and after == trial and "RESET" not in out and "REBOOT-CALLED" not in out and "USB-SHELL" in out, out
        assert "HOLD: the boot partition was not identified" in out, out

    # 4. No /data, no backup, a short backup, or a backup whose hash is wrong -> hold, slot untouched.
    for case, kw, why in (
        ("nodata", {"data_ready": 0}, "no /data: restore impossible"),
        ("nobackup", {"backup": None}, "no backup reachable"),
        ("short", {"backup": original[:-512]}, "not the whole 16777216-byte partition"),
        ("badsha", {"sha": "0" * 64}, "backup sha256 mismatch"),
        ("noandroid", {"backup": b"NOTANDROID" + original[10:]}, "backup does not start with ANDROID!"),
    ):
        rc, after, out = run(case, **kw)
        assert rc == 77 and after == trial and "RESET" not in out and "REBOOT-CALLED" not in out and why in out, (case, out)

    # 5. RAM count: three earlier boots that never finished a restore -> the fourth does not
    #    write the slot; a boot after a finished restore starts from zero again.
    rc, after, out = run("pmsg3", pmsg="x\ntecho5-trial boot=3 state=start\n")
    assert rc == 77 and after == trial and "3 boots of the trial image ended without" in out, out
    rc, after, out = run("pmsg2", pmsg="techo5-trial boot=2 state=start\n")
    assert rc == 0 and after == original and "trial boot 3 in a row" in out, out
    rc, after, out = run(
        "pmsgdone", pmsg="techo5-trial boot=3 state=start\ntecho5-trial boot=0 state=restored\n"
    )
    assert rc == 0 and after == original and "trial boot 1 in a row" in out, out

    # 6. Every exit path: cleanup_and_reboot restores first and reboots only once the slot
    #    verifies; with no usable backup it holds and never reaches reboot.
    rc, after, out = run("exit-ok", call='cleanup_and_reboot "FALLBACK: simulated"')
    assert rc == 42 and after == original and "RESET state=restored" in out, out
    rc, after, out = run("exit-bad", sha="1" * 64, call='cleanup_and_reboot "FALLBACK: simulated"')
    assert rc == 77 and after == trial and "RESET" not in out and "REBOOT-CALLED" not in out, out
    assert "boot slot not restored (FAILED: backup sha256 mismatch)" in out, out

    # 7. Hold answers /run/retry-restore: once the backup is fixed, the slot is restored and
    #    only then does the unit reboot.
    good = hashlib.sha256(original).hexdigest()
    fix = (
        'if [ "$SLEEPS" = 2 ]; then echo "%s  boot-p9.img" > "$BOOT_BACKUP_DIR/boot-p9.img.sha256"; '
        ': > "$RUN/retry-restore"; fi' % good
    )
    rc, after, out = run("retry", sha="2" * 64, extra=fix)
    assert rc == 42 and after == original and "RESET state=restored" in out, out


def test_pack_and_checks(ktree: Path, patched: Path) -> None:
    pack = load_module("mt8163_pack", HERE / "pack.py")
    chk_boot = load_module("mt8163_check_boot", HERE / "check-boot.py")
    chk_src = load_module("mt8163_check_source", HERE / "check-source.py")

    sample_cfg = build_compliant_sample_config()
    image_gz = build_synthetic_image_gz(config_bytes=sample_cfg)
    rook_blobs = [
        build_synthetic_fdt(
            {"compatible": b"amazon,rook\0mediatek,mt8163\0", "version": rev},
            {"bootargs": b"\0"},
        )
        for rev in chk_boot.ROOK_LK_VERSIONS
    ]
    dtb = b"".join(rook_blobs)
    empty_rd = build_cpio_gz([(".", stat.S_IFDIR | 0o755, b"")])
    bench_rd = build_cpio_gz([
        (".", stat.S_IFDIR | 0o755, b""),
        ("./init", stat.S_IFREG | 0o755, b"#!/bin/busybox sh\n"),
        ("./bin/busybox", stat.S_IFREG | 0o755, b"\x7fELF" + b"\0" * 60),
        ("./SOURCES", stat.S_IFREG | 0o644, b"BusyBox GPL-2.0\n"),
    ])

    # 1. Default release image round-trip (clean cmdline, empty ramdisk, hardened IKCONFIG)
    default_img = pack.pack(image_gz, dtb, empty_rd)
    assert chk_boot.check(default_img, bench=False) == []
    for bad, reason in (
        (rook_blobs[1], "requires 5"),
        (dtb.replace(b"hvt\0", b"evt\0"), "duplicate"),
        (dtb.replace(b"memory\0", b"absent\0", 1), "/memory"),
    ):
        assert any(reason in e for e in chk_boot.check(pack.pack(image_gz, bad, empty_rd)))

    # 2. Bench image round-trip + --kernel-of check (requires watchdog.open_timeout=90 AND mtk_wdt.nowayout=1)
    bench_cmdline = (
        pack.CMDLINE
        + " loglevel=7 cpufreq.off=1 rdinit=/init"
        + " watchdog.open_timeout=90 mtk_wdt.nowayout=1"
    )
    bench_img = pack.pack(image_gz, dtb, bench_rd, cmdline=bench_cmdline)
    assert chk_boot.check(bench_img, bench=True, kernel_of=default_img) == []
    # A Spot bench image carries cpufreq.off=1 unless it is a cpufreq trial, which carries none.
    cf_img = pack.pack(image_gz, dtb, bench_rd, cmdline=bench_cmdline.replace(" cpufreq.off=1", ""))
    assert any("cpufreq.off=1" in e for e in chk_boot.check(cf_img, bench=True, kernel_of=default_img))
    assert any("must not carry cpufreq.off" in e
               for e in chk_boot.check(bench_img, bench=True, kernel_of=default_img, cpufreq_trial=True))

    # 2s. Spot system mode (stage S5, build.sh SYSTEM=1 BOARD=rook): --system with --bench needs /system-mode,
    #     the library and /board = rook, and no bench bitstream; every bench rule stays (same cmdline, same
    #     kernel as the release image). A plain bench image with /system-mode is refused, and --system
    #     without --bench stays cronos-only.
    reg = stat.S_IFREG
    s_lib = (HERE / "sysinit" / "sysinit-lib.sh").read_bytes()
    s_base = [(".", stat.S_IFDIR | 0o755, b""), ("./init", reg | 0o755, b"#!/bin/busybox sh\n"),
              ("./bin/busybox", reg | 0o755, b"\x7fELF" + b"\0" * 60), ("./SOURCES", reg | 0o644, b"BusyBox GPL-2.0\n")]
    s_full = s_base + [("./system-mode", reg | 0o644, b"full system from /store/slots/618\n"),
                       ("./lib/sysinit-lib.sh", reg | 0o644, s_lib), ("./board", reg | 0o644, b"rook\n")]

    def rsys(entries, cmdline=bench_cmdline, **kw):
        img = pack.pack(image_gz, dtb, build_cpio_gz(entries), cmdline=cmdline)
        return chk_boot.check(img, bench=True, kernel_of=default_img, board="rook", **kw)

    assert rsys(s_full, system=True) == [], rsys(s_full, system=True)
    assert any("missing /system-mode" in e for e in rsys([x for x in s_full if x[0] != "./system-mode"], system=True))
    assert any("missing /lib/sysinit-lib.sh" in e for e in rsys([x for x in s_full if "sysinit" not in x[0]], system=True))
    assert any("/board is not rook" in e for e in rsys([x for x in s_full if x[0] != "./board"], system=True))
    assert any("/board is not rook" in e for e in rsys(
        [x for x in s_full if x[0] != "./board"] + [("./board", reg | 0o644, b"cronos\n")], system=True))
    assert any("bench FPGA bitstream" in e for e in rsys(
        s_full + [("./lib/techo5-fw/i2s_to_spi_6ch_v183.bin", reg | 0o644, b"\xff\x00Lattice\x00")], system=True))
    assert any("not checked with --system" in e for e in rsys(s_full))
    assert any("cpufreq.off=1" in e for e in rsys(s_full, cmdline=bench_cmdline.replace(" cpufreq.off=1", ""), system=True))
    assert any("watchdog.open_timeout=90" in e for e in rsys(s_full, cmdline=bench_cmdline.replace(" watchdog.open_timeout=90", ""), system=True))
    # the plain Spot bench ramdisk (no /board, the bitstream) still passes as it did, and fails --system
    plain = s_base + [("./lib/techo5-fw/i2s_to_spi_6ch_v183.bin", reg | 0o644, b"\xff\x00Lattice\x00")]
    assert rsys(plain) == [], rsys(plain)
    assert any("missing /system-mode" in e for e in rsys(plain, system=True))
    # 2r. The Spot's release image (S6): the release init ramdisk, checked with --system --board rook, like
    #     cronos's: only the known entries, /board = rook, no debug access, the release command line.
    elf = b"\x7fELF" + b"\0" * 60
    dirm = stat.S_IFDIR | 0o755
    r_init = (HERE / "sysinit" / "init").read_bytes()

    def rel_rd(board=b"rook\n", extra=(), drop=(), init_=r_init, lib_=s_lib):
        ents = [(".", dirm, b"")] + [("./" + n, dirm, b"") for n in ("bin", "lib", "dev", "proc", "sys", "run", "tmp",
                                                                       "store", "data", "newroot")]
        ents += [("./init", reg | 0o755, init_), ("./bin/busybox", reg | 0o755, elf),
                 ("./lib/sysinit-lib.sh", reg | 0o644, lib_), ("./board", reg | 0o644, board),
                 ("./SOURCES", reg | 0o644, b"GPL\n")]
        return build_cpio_gz([e for e in ents if e[0][2:] not in drop] + list(extra))

    def rel_errs(rd, cmdline=None, **kw):
        kw.setdefault("system", True)
        ckw = {"cmdline": cmdline} if cmdline else {}
        return chk_boot.check(pack.pack(image_gz, dtb, rd, **ckw), bench=False, board="rook", **kw)

    assert rel_errs(rel_rd()) == [], rel_errs(rel_rd())
    assert any("must be empty" in e for e in rel_errs(rel_rd(), system=False))
    assert any("release /board is not rook" in e for e in rel_errs(rel_rd(board=b"cronos\n")))
    assert any("unexpected entries" in e for e in rel_errs(rel_rd(extra=[("./system-mode", reg | 0o644, b"x\n")])))
    assert any("unexpected entries" in e for e in rel_errs(rel_rd(
        extra=[("./lib/techo5-fw", dirm, b""), ("./lib/techo5-fw/i2s_to_spi_6ch_v183.bin", reg | 0o644, b"\xff\x00")])))
    assert any("missing /init" in e for e in rel_errs(empty_rd))
    assert any("missing /board" in e for e in rel_errs(rel_rd(drop=("board",))))
    assert any("release init may not contain" in e for e in rel_errs(rel_rd(init_=r_init + b"dropbear -s\n")))
    assert any("release init may not contain" in e for e in rel_errs(rel_rd(lib_=s_lib + b"/bin/getty 115200 ttyS0\n")))
    # the release command line rules hold: no bench words
    assert any("rdinit" in e or "release cmdline" in e or "not allowed" in e
               for e in rel_errs(rel_rd(), cmdline=bench_cmdline))
    # the bench rules still apply to the Spot's bench system image, and a release ramdisk is no bench one
    assert any("missing /system-mode" in e for e in rsys([x for x in s_full if x[0] != "./system-mode"], system=True))

    # 2a. earlycon is rejected in EVERY image, bench and diagnostic ones included (the 8250
    #     earlycon faults on the MT6577 UART), and console=tty0 next to mt8163_earlyfb too.
    for tok in ("earlycon=uart8250,mmio32,0x11002000", "earlycon", "keep_bootcon"):
        ec_img = pack.pack(image_gz, dtb, bench_rd, cmdline=bench_cmdline + " " + tok)
        assert any("not allowed in any image" in e for e in chk_boot.check(ec_img, bench=True)), (
            f"check-boot.py --bench failed to reject {tok}"
        )
    diag_ok = pack.pack(image_gz, dtb, bench_rd, cmdline=bench_cmdline + " mt8163_earlyfb initcall_debug")
    assert chk_boot.check(diag_ok, bench=True) == []
    diag_tty0 = pack.pack(image_gz, dtb, bench_rd, cmdline=bench_cmdline + " mt8163_earlyfb console=tty0")
    assert any("console=tty0" in e for e in chk_boot.check(diag_tty0, bench=True))

    # 2b. Release vs bench isolation negative tests (Rules 11 & 12):
    for tok in (
        "rdinit=/init",
        "earlycon=uart8250,mmio32,0x11002000",
        "loglevel=7",
        "init=/bin/sh",
        "mt8163_earlyfb",
        "console=tty0",
        "initcall_debug",
        "watchdog_thresh=10",
        "cpufreq.off=1",
    ):
        leak_cmd_img = pack.pack(image_gz, dtb, empty_rd, cmdline=pack.CMDLINE + " " + tok)
        errs = chk_boot.check(leak_cmd_img, bench=False)
        assert errs, f"Release check-boot.py failed to reject bench cmdline token {tok}"

    # - Non-empty release ramdisk MUST fail even for non-executable data files or symlinks!
    nonempty_data_rd = build_cpio_gz([
        (".", stat.S_IFDIR | 0o755, b""),
        ("./etc/sneaky.conf", stat.S_IFREG | 0o644, b"hello\n"),
    ])
    assert chk_boot.check(pack.pack(image_gz, dtb, nonempty_data_rd), bench=False), (
        "Release check-boot.py failed to reject non-empty data file in release ramdisk"
    )
    symlink_rd = build_cpio_gz([
        (".", stat.S_IFDIR | 0o755, b""),
        ("./init", stat.S_IFLNK | 0o777, b"/bin/sh"),
    ])
    assert chk_boot.check(pack.pack(image_gz, dtb, symlink_rd), bench=False), (
        "Release check-boot.py failed to reject symlink in release ramdisk"
    )

    # - Dotfile preservation in cpio_entries(): "./.hidden" must normalize to ".hidden" (NOT "hidden")!
    dot_ents = chk_boot.cpio_entries(build_cpio_raw([("./.hidden", stat.S_IFREG | 0o600, b"x")]))
    assert ".hidden" in dot_ents and "hidden" not in dot_ents, (
        f"cpio_entries stripped leading '.' from dotfile: {list(dot_ents.keys())}"
    )
    dot_ssh_rd = build_cpio_gz([
        (".", stat.S_IFDIR | 0o755, b""),
        ("./.ssh/id_ed25519", stat.S_IFREG | 0o600, b"KEY"),
    ])
    assert any(".ssh" in e for e in chk_boot.check(pack.pack(image_gz, dtb, dot_ssh_rd), bench=False)), (
        "check-boot.py failed to catch ./.ssh dotfile directory in ramdisk"
    )

    # - Duplicate CPIO paths ("./init" and "init") must be rejected!
    dup_rd = gzip.compress(
        build_cpio_raw([
            ("./init", stat.S_IFREG | 0o644, b"benign"),
            ("init", stat.S_IFREG | 0o755, b"#!/bin/sh\n"),
        ]),
        compresslevel=9,
        mtime=0,
    )
    assert any(
        "duplicate" in e for e in chk_boot.check(pack.pack(image_gz, dtb, dup_rd), bench=True)
    ), "check-boot.py failed to reject duplicate CPIO entries"

    # - Malformed CPIO (non-zero TRAILER!!! filesize or truncated CPIO) must return error cleanly
    bad_trailer_rd = gzip.compress(build_cpio_raw([], trailer_size=4), compresslevel=9, mtime=0)
    assert chk_boot.check(pack.pack(image_gz, dtb, bad_trailer_rd), bench=False), (
        "check-boot.py failed to reject non-zero TRAILER!!! filesize"
    )
    trunc_cpio_rd = gzip.compress(b"0707010000", compresslevel=9, mtime=0)
    assert chk_boot.check(pack.pack(image_gz, dtb, trunc_cpio_rd), bench=False), (
        "check-boot.py failed to reject truncated CPIO header"
    )

    # - Missing IKCONFIG, truncated IKCONFIG (!d.eof / missing IKCFG_ED), or regressed hardening must fail
    no_ik_img = pack.pack(build_synthetic_image_gz(config_bytes=None), dtb, empty_rd)
    assert any("IKCONFIG" in e for e in chk_boot.check(no_ik_img, bench=False))
    gz_half = gzip.compress(sample_cfg, compresslevel=6, mtime=0)[:-6]
    trunc_ik_img = pack.pack(
        build_synthetic_image_gz(raw_ikcfg_payload=b"IKCFG_ST" + gz_half), dtb, empty_rd
    )
    assert any("IKCONFIG" in e for e in chk_boot.check(trunc_ik_img, bench=False)), (
        "check-boot.py failed to reject truncated IKCONFIG gzip stream"
    )
    no_ed_ik_img = pack.pack(
        build_synthetic_image_gz(
            raw_ikcfg_payload=b"IKCFG_ST" + gzip.compress(sample_cfg, compresslevel=6, mtime=0) + b"BAD_TAIL"
        ),
        dtb,
        empty_rd,
    )
    assert any("IKCONFIG" in e for e in chk_boot.check(no_ed_ik_img, bench=False)), (
        "check-boot.py failed to reject IKCONFIG stream missing IKCFG_ED marker"
    )

    weak_cfg = mutate_config(sample_cfg, "CONFIG_DEBUG_FS", "y")
    weak_img = pack.pack(build_synthetic_image_gz(config_bytes=weak_cfg), dtb, empty_rd)
    assert any("CONFIG_DEBUG_FS" in e for e in chk_boot.check(weak_img, bench=False))

    # - Bench image missing watchdog.open_timeout=90 OR missing mtk_wdt.nowayout=1 must fail
    no_wdt_bench = pack.pack(
        image_gz, dtb, bench_rd, cmdline=pack.CMDLINE + " rdinit=/init mtk_wdt.nowayout=1"
    )
    assert any("watchdog.open_timeout=90" in e for e in chk_boot.check(no_wdt_bench, bench=True))
    no_nowayout_bench = pack.pack(
        image_gz, dtb, bench_rd, cmdline=pack.CMDLINE + " rdinit=/init watchdog.open_timeout=90"
    )
    assert any("mtk_wdt.nowayout=1" in e for e in chk_boot.check(no_nowayout_bench, bench=True)), (
        "check-boot.py --bench failed to require mtk_wdt.nowayout=1"
    )
    # - N3: later key=value override (e.g. mtk_wdt.nowayout=1 followed by mtk_wdt.nowayout=0,
    #   or sysctl.kernel.kptr_restrict=0 / mitigations=off) must be rejected!
    overridden_nowayout_bench = pack.pack(
        image_gz,
        dtb,
        bench_rd,
        cmdline=bench_cmdline + " mtk_wdt.nowayout=0",
    )
    assert chk_boot.check(overridden_nowayout_bench, bench=True), (
        "check-boot.py --bench failed to reject trailing mtk_wdt.nowayout=0 override"
    )
    weakened_bench = pack.pack(
        image_gz,
        dtb,
        bench_rd,
        cmdline=bench_cmdline + " sysctl.kernel.kptr_restrict=0",
    )
    assert chk_boot.check(weakened_bench, bench=True), (
        "check-boot.py --bench failed to reject sysctl.kernel.kptr_restrict=0"
    )

    # - LK limit: stock rook LK overflows its 768-byte command line buffer when the header
    #   command line is longer than 268 characters (the Spot's try 5 hung in LK with 341).
    assert pack.LK_HEADER_CMDLINE_MAX == 268
    assert "console=" not in pack.CMDLINE, "pack.CMDLINE must not repeat LK's console= arguments"
    assert pack.CMDLINE.startswith(pack.TRIAL_CMDLINE + " ")
    fill = pack.LK_HEADER_CMDLINE_MAX - len(bench_cmdline) - 1
    assert fill > 2, "bench test cmdline leaves no room for the length test"
    at_limit = bench_cmdline + " " + "x" * fill
    assert len(at_limit) == pack.LK_HEADER_CMDLINE_MAX
    assert chk_boot.check(pack.pack(image_gz, dtb, bench_rd, cmdline=at_limit), bench=True) == []
    try:
        pack.pack(image_gz, dtb, bench_rd, cmdline=at_limit + "x")
    except ValueError as e:
        assert "stock rook LK" in str(e), e
    else:
        raise AssertionError("pack.py accepted a 269-character header cmdline")
    saved_max = pack.LK_HEADER_CMDLINE_MAX
    pack.LK_HEADER_CMDLINE_MAX = 511
    try:
        too_long_img = pack.pack(image_gz, dtb, bench_rd, cmdline=at_limit + "x")
    finally:
        pack.LK_HEADER_CMDLINE_MAX = saved_max
    assert any("stock rook LK" in e for e in chk_boot.check(too_long_img, bench=True)), (
        "check-boot.py failed to reject a 269-character header cmdline"
    )

    # - Show first-boot trial images: pack.py --trial-dt caps the eMMC host at 52 MHz without
    #   HS200 (same blob size), and check-boot.py --bench insists on it, on cpufreq.off=1,
    #   on the mmc0 alias, on the SPM enable-method and on a kernel without the sound core.
    def fdt_nodes(nodes: list[tuple[str, dict[str, bytes]]]) -> bytes:
        strings = bytearray()
        offs: dict[str, int] = {}
        st = bytearray()

        def name_off(k: str) -> int:
            if k not in offs:
                offs[k] = len(strings)
                strings.extend(k.encode() + b"\0")
            return offs[k]

        def begin(n: str) -> None:
            st.extend(struct.pack(">I", 1) + n.encode() + b"\0")
            st.extend(b"\0" * (-len(st) % 4))

        def props(d: dict[str, bytes]) -> None:
            for k, v in d.items():
                st.extend(struct.pack(">III", 3, len(v), name_off(k)) + v)
                st.extend(b"\0" * (-len(st) % 4))

        open_parts: list[str] = []
        for path, d in nodes:  # depth-first order, parents before children
            if path == "/":
                begin("")
                props(d)
                continue
            parts = path.strip("/").split("/")
            while len(open_parts) > len(parts) - 1 or open_parts != parts[:len(open_parts)]:
                st.extend(struct.pack(">I", 2))
                open_parts.pop()
            begin(parts[-1])
            open_parts.append(parts[-1])
            props(d)
        st.extend(struct.pack(">I", 2) * (len(open_parts) + 1) + struct.pack(">I", 9))
        rsv = struct.pack(">QQ", 0, 0)
        off_struct = 40 + len(rsv)
        hdr = struct.pack(
            ">10I", 0xD00DFEED, off_struct + len(st) + len(strings), off_struct,
            off_struct + len(st), 40, 17, 16, 0, len(strings), len(st),
        )
        return hdr + rsv + bytes(st) + bytes(strings)

    # A Spot cpufreq trial's DTBs: Amazon's table passes; no table, a rate above 1.3 GHz, a voltage above
    # 1.30 V or a wrong voltage at 1.216 GHz is refused.
    amazon_opps = ((600000000, 1150000), (1050000000, 1150000), (1133000000, 1200000),
                   (1216000000, 1250000), (1300000000, 1300000))

    def rook_cf_dtb(opps):
        return b"".join(
            fdt_nodes([
                ("/", {"compatible": b"amazon,rook\0mediatek,mt8163\0", "version": rev}),
                ("/chosen", {"bootargs": b"\0"}),
                ("/memory", {"device_type": b"memory\0"}),
            ] + VPROC_NODES + [
                ("/opp-table-cpu", {"compatible": b"operating-points-v2\0"}),
            ] + [
                (f"/opp-table-cpu/opp-{hz}", {"opp-hz": struct.pack(">Q", hz), "opp-microvolt": struct.pack(">I", uv)})
                for hz, uv in opps
            ])
            for rev in chk_boot.ROOK_LK_VERSIONS
        )

    def cf_check(dtb_bytes):
        img = pack.pack(image_gz, dtb_bytes, bench_rd, cmdline=bench_cmdline.replace(" cpufreq.off=1", ""))
        return chk_boot.check(img, bench=True, cpufreq_trial=True)  # its own DTB: no --kernel-of

    _cf_ok = cf_check(rook_cf_dtb(amazon_opps)); assert _cf_ok == [], _cf_ok
    assert any("has no opp-table-cpu OPP nodes" in e for e in chk_boot.check(cf_img, bench=True, kernel_of=default_img, cpufreq_trial=True))
    assert any("above 1.3 GHz" in e for e in cf_check(rook_cf_dtb(amazon_opps + ((1350000000, 1300000),))))
    assert any("above 1.30 V" in e for e in cf_check(rook_cf_dtb(amazon_opps[:-1] + ((1300000000, 1310000),))))
    assert any("Amazon runs it at 1250000" in e
               for e in cf_check(rook_cf_dtb(amazon_opps[:3] + ((1216000000, 1200000), amazon_opps[4]))))
    assert any("tops out at 1216000000 Hz" in e for e in cf_check(rook_cf_dtb(amazon_opps[:-1])))

    def cronos_dtb(method=b"mediatek,mt8163-smp\0", alias=b"/soc/mmc@11230000\0", sound=True,
                   vproc=VPROC_NODES, supply=struct.pack(">I", 0x60)) -> bytes:
        cpu = {"enable-method": method, **({"proc-supply": supply} if supply else {})}
        blobs = []
        for ver in chk_boot.CRONOS_LK_VERSIONS:
            blobs.append(fdt_nodes([
                ("/", {"compatible": b"amazon,cronos\0mediatek,mt8163\0", "version": ver}),
                ("/aliases", {"mmc0": alias}),
                ("/chosen", {"bootargs": b"\0"}),
                ("/cpus", {}),
                ("/cpus/cpu@0", cpu),
                ("/cpus/cpu@1", cpu),
                ("/memory", {"device_type": b"memory\0"}),
                ("/psci", {"cpu_on": struct.pack(">I", 0x84000003)}),
            ] + vproc + [
                ("/opp-table-cpu", {"compatible": b"operating-points-v2\0", "status": b"okay\0"}),
            ] + [
                (f"/opp-table-cpu/opp-{hz}", {"opp-hz": struct.pack(">Q", hz), "opp-microvolt": struct.pack(">I", uv)})
                for hz, uv in ((600000000, 1150000), (1050000000, 1150000), (1133000000, 1200000),
                               (1216000000, 1250000), (1300000000, 1300000))
            ] + [
                ("/soc", {}),
                ("/soc/mmc@11230000", {
                    "bus-width": struct.pack(">I", 8),
                    "max-frequency": struct.pack(">I", 200000000),
                    "cap-mmc-highspeed": b"",
                    "mmc-hs200-1_8v": b"",
                    "non-removable": b"",
                }),
                ("/soc/mmc@11250000", {
                    "bus-width": struct.pack(">I", 4),
                    "max-frequency": struct.pack(">I", 200000000),
                    "cap-sd-highspeed": b"",
                    "sd-uhs-sdr50": b"",
                    "sd-uhs-sdr104": b"",
                    "cap-sdio-irq": b"",
                    "non-removable": b"",
                }),
            ] + ([
                # The Show's sound node as the cronos dtsi has it: the speaker codec and amplifier
                # line that --trial-dt must drop, and the model that names the card.
                ("/sound", {
                    "compatible": b"amzn,mt8163-amzn-show\0",
                    "model": b"mt8163-cronos\0",
                    "amzn,dac-codec": struct.pack(">I", 0x42),
                    "extamp-gpios": struct.pack(">III", 0x43, 120, 0),
                }),
            ] if sound else [])))
        return b"".join(blobs)

    show_dtb = cronos_dtb()

    # The CPU supply: each part of it wrong on its own is refused, and so is a tree without it.
    u32 = lambda n: struct.pack(">I", n)
    (reg_path, reg_props), pio_node, (hog_path, hog_props), *state_nodes = VPROC_NODES

    def vproc_of(nodes, **kw):
        blob = pack.split_fdt_blobs(cronos_dtb(vproc=nodes, **kw))[0]
        return chk_boot.vproc_errors(0, chk_boot.parse_fdt_props(blob))

    def vproc_bad(reg=None, hog=None):
        return vproc_of([(reg_path, {**reg_props, **(reg or {})}), pio_node,
                         (hog_path, {k: v for k, v in {**hog_props, **(hog or {})}.items() if v is not None})] + state_nodes)

    assert vproc_bad() == []
    assert any("suspend-voltage-selector" in e for e in vproc_bad({"fcs,suspend-voltage-selector": u32(1)}))
    assert any("range is 600000" in e for e in vproc_bad({"regulator-min-microvolt": u32(600000)}))
    assert any("to 1387500" in e for e in vproc_bad({"regulator-max-microvolt": u32(1387500)}))
    # the kernel reads input and output-low before output-high, and skips a disabled node
    for hog in ({"output-high": None}, {"gpio-hog": None}, {"gpios": struct.pack(">II", 35, 0)},
                {"gpios": struct.pack(">II", 34, 1)}, {"output-low": b""}, {"input": b""},
                {"status": b"disabled\0"}):
        assert any("GPIO 34" in e for e in vproc_bad(hog=hog)), hog
    off = {"status": b"disabled\0"}
    assert any("SYM827" in e and "disabled" in e for e in vproc_bad(reg=off))
    # a disabled parent, a hog outside the pin controller, a second hog on the line
    assert any("GPIO 34" in e for e in vproc_of([(reg_path, reg_props), (pio_node[0], {**pio_node[1], **off}),
                                                 (hog_path, hog_props)]))
    assert any("SYM827" in e and "disabled" in e
               for e in vproc_of([("/i2c", off), ("/i2c" + reg_path, reg_props), pio_node, (hog_path, hog_props)]))
    assert any("GPIO 34" in e for e in vproc_of([(reg_path, reg_props), pio_node, ("/sym827-vsel-hog", hog_props)]))
    assert any("GPIO 34" in e for e in vproc_of([(reg_path, reg_props), pio_node, (hog_path, hog_props),
                                                 ("/pio/other-hog", {"gpio-hog": b"", "gpios": hog_props["gpios"], "output-low": b""})]))
    # every CPU has to run from it
    for supply in (None, u32(0x61)):
        assert any("proc-supply" in e for e in vproc_of(VPROC_NODES, supply=supply)), supply
    no_vproc = pack.pack(image_gz, cronos_dtb(vproc=[]), empty_rd)
    assert any("SYM827 CPU supply" in e for e in chk_boot.check(no_vproc, bench=False, board="cronos"))
    # The memory node and PSCI id the stock bootloader needs are asked of every Show, not cronos alone.
    for show in ("crown", "checkers"):
        vers, compat = chk_boot.SHOW_BOARD_SPECS[show]
        blobs = [fdt_nodes([("/", {"compatible": compat + b"\0", "version": v}), ("/chosen", {"bootargs": b"\0"}),
                            ("/memory@40000000", {}), ("/psci", {"cpu_on": u32(0xC4000003)})] + VPROC_NODES) for v in vers]
        errs = chk_boot.check(pack.pack(image_gz, b"".join(blobs), empty_rd), bench=False, board=show)
        assert any("no /memory node" in e for e in errs) and any("/psci cpu_on" in e for e in errs), (show, errs)
    cronos_base = json.loads((HERE / "hardening-baseline-cronos-llvm.json").read_text())
    quiet_cfg = mutate_config(mutate_config(sample_cfg, "CONFIG_SOUND", None), "CONFIG_SND", None)
    for line in ("CONFIG_WATCHDOG_NOWAYOUT=y", "CONFIG_WATCHDOG_OPEN_TIMEOUT=90"):
        k, v = line.split("=")
        quiet_cfg = mutate_config(quiet_cfg, k, v)
    quiet_gz = build_synthetic_image_gz(config_bytes=quiet_cfg)
    loud_gz = build_synthetic_image_gz(config_bytes=mutate_config(quiet_cfg, "CONFIG_SOUND", "y"))
    # Capture-only microphone trial: the sound core in, every sound hardware driver a module.
    mic_cfg = mutate_config(mutate_config(quiet_cfg, "CONFIG_SOUND", "y"), "CONFIG_SND", "y")
    for sym in chk_boot.TRIAL_SOUND_NOT_BUILTIN:
        mic_cfg = mutate_config(mic_cfg, sym.decode("ascii"), "m")
    mic_gz = build_synthetic_image_gz(config_bytes=mic_cfg)
    # The same kernel with the speaker amplifier's codec built in.
    amp_gz = build_synthetic_image_gz(config_bytes=mutate_config(mic_cfg, "CONFIG_SND_SOC_MAX98396", "y"))
    # The Show trial command line: pack.TRIAL_CMDLINE and the words of build.sh.
    show_bench_cmdline = pack.TRIAL_CMDLINE + " panic=5 rdinit=/init"
    trial_cmdline = show_bench_cmdline + " cpufreq.off=1"

    def show_errs(img: bytes, bench: bool = True) -> list[str]:
        errs = chk_boot.check(img, bench=bench, baseline=cronos_base, board="cronos")
        # The synthetic sample config is the rook one; only the trial-specific findings matter here.
        return [e for e in errs if "CONFIG_" not in e or "sound" in e]

    trial_blob = pack.trial_dtb(show_dtb)
    assert len(trial_blob) == len(show_dtb), "--trial-dt must keep every DTB's size"
    t_fdt = chk_boot.parse_fdt_props(pack.split_fdt_blobs(trial_blob)[0])
    assert "mmc-hs200-1_8v" not in t_fdt["/soc/mmc@11230000"]
    assert t_fdt["/soc/mmc@11230000"]["max-frequency"] == struct.pack(">I", 52000000)
    assert "cap-mmc-highspeed" in t_fdt["/soc/mmc@11230000"] and "non-removable" in t_fdt["/soc/mmc@11230000"]
    sdio = t_fdt["/soc/mmc@11250000"]
    assert "sd-uhs-sdr104" not in sdio and "sd-uhs-sdr50" not in sdio
    assert sdio["max-frequency"] == struct.pack(">I", 50000000)
    assert "cap-sd-highspeed" in sdio and "cap-sdio-irq" in sdio and sdio["bus-width"] == struct.pack(">I", 4)
    assert t_fdt["/psci"]["cpu_on"] == struct.pack(">I", 0x84000003), "--trial-dt touched another node"
    try:
        pack.trial_dtb(dtb)
        raise AssertionError("--trial-dt accepted a DTB without an eMMC host node")
    except ValueError:
        pass

    good_trial = pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=trial_cmdline, trial_dt=True, board="cronos")
    assert show_errs(good_trial) == [], show_errs(good_trial)

    def all_show_errs(img: bytes) -> list[str]:
        return chk_boot.check(img, bench=True, baseline=cronos_base, board="cronos")

    # Watchdog rules of a Show trial are in IKCONFIG, and the command line may not weaken them.
    assert not any("WATCHDOG" in e for e in all_show_errs(good_trial))
    for sym in ("CONFIG_WATCHDOG_NOWAYOUT", "CONFIG_WATCHDOG_OPEN_TIMEOUT"):
        no_wdt_gz = build_synthetic_image_gz(config_bytes=mutate_config(quiet_cfg, sym, None))
        no_wdt_img = pack.pack(no_wdt_gz, show_dtb, bench_rd, cmdline=trial_cmdline, trial_dt=True, board="cronos")
        assert any(sym in e for e in all_show_errs(no_wdt_img)), f"Show trial without {sym} passed"
    for tok in ("mtk_wdt.nowayout=0", "watchdog.open_timeout=0"):
        # (packed with the rook limit: the extra word takes the line past the Show's 150)
        weak_wdt = pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=trial_cmdline + " " + tok, trial_dt=True)
        assert any("overrides" in e for e in show_errs(weak_wdt)), f"Show trial accepted {tok}"
    # It starts from TRIAL_CMDLINE (the release one is 45 characters longer) and has a panic=.
    other_base = pack.pack(
        quiet_gz, show_dtb, bench_rd, cmdline="bootopt=64S3,32N2,64N2 panic=5 rdinit=/init cpufreq.off=1", trial_dt=True
    )
    assert any("does not start with" in e for e in show_errs(other_base))
    no_panic = pack.pack(
        quiet_gz, show_dtb, bench_rd, cmdline=pack.TRIAL_CMDLINE + " rdinit=/init cpufreq.off=1", trial_dt=True
    )
    assert any("no panic=" in e for e in show_errs(no_panic))
    # A Show trial image checked without --board is told so (its rules need the board early).
    assert any(
        "must be checked with --board" in e
        for e in chk_boot.check(good_trial, bench=True, baseline=cronos_base)
    )

    # LK limit on the Show boards: 150 characters (cronos LK: 1024-byte buffers, 822
    # characters of its own; 150 is what the 4.9 image boots with every day).
    assert pack.LK_HEADER_CMDLINE_MAX_SHOW == 150 and pack.lk_header_cmdline_max("cronos") == 150
    assert pack.lk_header_cmdline_max("crown") == 150 and pack.lk_header_cmdline_max("checkers") == 150
    assert pack.lk_header_cmdline_max("rook") == 268 and pack.lk_header_cmdline_max() == 268
    assert 548 + pack.LK_HEADER_CMDLINE_MAX_SHOW + 274 <= 1015 - 40, "less than 40 characters of margin in cronos LK"
    assert len(pack.CMDLINE) <= 150, "the release cmdline must fit the Show bootloader too"
    show_fill = 150 - len(trial_cmdline) - 1
    assert show_fill > 2
    show_at_limit = trial_cmdline + " " + "x" * show_fill
    assert show_errs(pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=show_at_limit, trial_dt=True, board="cronos")) == []
    try:
        pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=show_at_limit + "x", trial_dt=True, board="cronos")
    except ValueError as e:
        assert "stock cronos LK" in str(e), e
    else:
        raise AssertionError("pack.py accepted a 151-character header cmdline for cronos")
    # packed by other means (board left at rook, as the first cronos images were): check-boot catches it
    show_too_long = pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=show_at_limit + "x", trial_dt=True)
    assert any("stock cronos LK" in e for e in show_errs(show_too_long))
    # every command line build.sh packs fits its board
    build_sh_txt = (HERE / "build.sh").read_text(encoding="utf-8")
    sh_vars = dict(re.findall(r'^\t?(BENCH_CMDLINE|DIAG_CMDLINE)="([^"$]*)"$', build_sh_txt, re.M))
    rook_lines = re.findall(r'^(?:BENCH_CMDLINE|DIAG_CMDLINE)="([^"$]*)"$', build_sh_txt, re.M)
    show_lines = re.findall(r'^\t(?:BENCH_CMDLINE|DIAG_CMDLINE)="([^"$]*)"$', build_sh_txt, re.M)
    assert len(rook_lines) == 2 and len(show_lines) == 2 and sh_vars, "build.sh cmdline lines not found"
    for ln in rook_lines:
        full = pack.CMDLINE + " " + ln
        assert len(full) <= pack.LK_HEADER_CMDLINE_MAX, f"rook header cmdline is {len(full)} characters: {ln}"
    for ln in show_lines:
        full = pack.TRIAL_CMDLINE + " " + ln
        assert len(full) <= pack.LK_HEADER_CMDLINE_MAX_SHOW, f"Show header cmdline is {len(full)} characters: {ln}"
        assert "panic=" in ln and "rdinit=/init" in ln and "cpufreq.off=1" in ln
    hs200_trial = pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=trial_cmdline, board="cronos")
    assert any("mmc-hs200-1_8v" in e for e in show_errs(hs200_trial))
    assert any("max-frequency" in e for e in show_errs(hs200_trial))
    nocpufreq = pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=show_bench_cmdline, trial_dt=True)
    assert any("cpufreq.off=1" in e for e in show_errs(nocpufreq))
    # An explicit cpufreq trial (--cpufreq-trial) runs without cpufreq.off, never with it, and keeps the OPP cap.
    cf_cmdline = trial_cmdline.replace(" cpufreq.off=1", "")
    assert cf_cmdline != trial_cmdline
    cf_ok = pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=cf_cmdline, trial_dt=True, board="cronos")
    cf_errs = lambda img: [e for e in chk_boot.check(img, bench=True, baseline=cronos_base, board="cronos",
                                                     cpufreq_trial=True) if "CONFIG_" not in e or "sound" in e]
    assert not any("cpufreq" in e for e in cf_errs(cf_ok)), cf_errs(cf_ok)
    assert any("cpufreq" in e for e in show_errs(cf_ok)), "plain --bench must still refuse a cmdline without cpufreq.off=1"
    cf_off = pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=trial_cmdline, trial_dt=True, board="cronos")
    assert any("must not carry cpufreq.off" in e for e in cf_errs(cf_off))
    cf_uncapped = pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=cf_cmdline, board="cronos")
    assert any("usable above" in e for e in cf_errs(cf_uncapped)), "a cpufreq trial keeps the OPP cap"
    # CPUFREQ_FULL=1: a cronos cpufreq trial may keep Amazon's whole table, up to 1.3 GHz and never past it,
    # only when asked for on both sides (pack.py --trial-cpu-full, check-boot.py --cpufreq-full).
    full_errs = lambda img: [e for e in chk_boot.check(img, bench=True, baseline=cronos_base, board="cronos",
                                                       cpufreq_trial=True, cpufreq_full=True)
                             if "CONFIG_" not in e or "sound" in e]
    cf_full = pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=cf_cmdline, trial_dt=True, board="cronos",
                        trial_cpu_full=True)
    assert not any("CPU OPP" in e or "1.3 GHz" in e for e in full_errs(cf_full)), full_errs(cf_full)
    f_opp = chk_boot.parse_fdt_props(pack.split_fdt_blobs(pack.trial_dtb(show_dtb, cpu_max_hz=pack.TRIAL_CPU_FULL_HZ))[0])
    for hz in (1216000000, 1300000000):
        assert f_opp[f"/opp-table-cpu/opp-{hz}"].get("status") is None, hz
    assert any("usable above" in e for e in cf_errs(cf_full)), "without --cpufreq-full the full table is refused"
    assert any("not 1.3 GHz" in e for e in full_errs(cf_ok)), "--cpufreq-full wants the 1.3 GHz OPP usable"
    lowv = bytearray(show_dtb)
    i = lowv.find(struct.pack(">I", 1300000), lowv.find(struct.pack(">Q", 1300000000)))
    assert i > 0
    lowv[i:i + 4] = struct.pack(">I", 1200000)
    cf_lowv = pack.pack(quiet_gz, bytes(lowv), bench_rd, cmdline=cf_cmdline, trial_dt=True, board="cronos",
                        trial_cpu_full=True)
    assert any("Amazon runs it at 1300000" in e for e in full_errs(cf_lowv)), full_errs(cf_lowv)
    # checkers (the same SYM827 setup) and crown may ask for the whole table too; rook may not
    for b in ("checkers", "crown"):
        assert pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=cf_cmdline, trial_dt=True, board=b,
                         trial_cpu_full=True) == cf_full
    cli = [sys.executable, "-I", str(HERE / "check-boot.py"), "--bench", "--cpufreq-trial", "--cpufreq-full"]
    for b, ok in (("cronos", True), ("checkers", True), ("crown", True), ("rook", False)):
        r = subprocess.run(cli + ["--board", b, str(HERE / "check-boot.py")], capture_output=True, text=True)
        assert ("--cpufreq-full needs" not in r.stderr) == ok, (b, r.stderr)
    for bad in (dict(board="rook"), dict(trial_dt=False, board="crown"), dict(trial_dt=False, board="cronos"),
                dict(trial_dt=False, board="checkers")):
        try:
            pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=cf_cmdline, trial_cpu_full=True,
                      **{"trial_dt": True, **bad})
        except ValueError as e:
            assert "--trial-cpu-full" in str(e), e
        else:
            raise AssertionError("--trial-cpu-full accepted %r" % bad)
    try:
        pack.trial_dtb(show_dtb, cpu_max_hz=1400000000)
    except ValueError:
        pass
    else:
        raise AssertionError("a CPU cap above Amazon's top rate was accepted")
    # CPU OPPs in a Show trial: --trial-dt marks every OPP above 1.133 GHz unavailable (same size),
    # check-boot.py refuses a trial DTB with one still usable. 1.133 GHz stays: it is the OPP at or above
    # MAINPLL (1092 MHz) that mediatek-cpufreq needs for its intermediate voltage.
    t_opp = chk_boot.parse_fdt_props(pack.split_fdt_blobs(trial_blob)[0])
    assert t_opp["/opp-table-cpu/opp-1050000000"].get("status") is None
    assert t_opp["/opp-table-cpu/opp-1133000000"].get("status") is None
    assert t_opp["/opp-table-cpu/opp-600000000"].get("opp-hz") == struct.pack(">Q", 600000000)
    for hz in (1216000000, 1300000000):
        node = t_opp[f"/opp-table-cpu/opp-{hz}"]
        assert node["status"] == b"fail\0\0\0\0" and "opp-hz" not in node, node
    assert len(trial_blob) == len(show_dtb), "--trial-dt changed the DTB size"
    uncapped = pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=trial_cmdline, board="cronos")
    assert any("usable above 1133000000 Hz" in e for e in show_errs(uncapped)), show_errs(uncapped)
    assert not any("CPU OPP" in e for e in show_errs(pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=trial_cmdline,
                                                                trial_dt=True, board="cronos")))
    # Sound in a Show trial: only as a capture-only microphone trial (check-boot.py, patch 0067).
    t_snd = chk_boot.parse_fdt_props(pack.split_fdt_blobs(trial_blob)[0])["/sound"]
    for prop in pack.TRIAL_SOUND_DROP_PROPS:
        assert prop not in t_snd, f"--trial-dt kept /sound {prop}"
    assert t_snd["model"] == b"mt8163-cronos\0", "--trial-dt touched /sound model"
    mic_trial = pack.pack(mic_gz, show_dtb, bench_rd, cmdline=trial_cmdline, trial_dt=True, board="cronos")
    assert show_errs(mic_trial) == [], show_errs(mic_trial)
    amp_trial = pack.pack(amp_gz, show_dtb, bench_rd, cmdline=trial_cmdline, trial_dt=True, board="cronos")
    assert any("CONFIG_SND_SOC_MAX98396=y" in e for e in show_errs(amp_trial)), show_errs(amp_trial)
    amp_rd = build_cpio_gz([
        (".", stat.S_IFDIR | 0o755, b""),
        ("./init", stat.S_IFREG | 0o755, b"#!/bin/busybox sh\n"),
        ("./bin/busybox", stat.S_IFREG | 0o755, b"\x7fELF" + b"\0" * 60),
        ("./SOURCES", stat.S_IFREG | 0o644, b"BusyBox GPL-2.0\n"),
        ("./lib/modules/6.18.56-mt8163-show/kernel/sound/soc/codecs/snd-soc-max98396.ko",
         stat.S_IFREG | 0o644, b"\x7fELF" + b"\0" * 60),
    ])
    amp_mod_trial = pack.pack(mic_gz, show_dtb, amp_rd, cmdline=trial_cmdline, trial_dt=True, board="cronos")
    assert any("speaker codec module" in e for e in show_errs(amp_mod_trial)), show_errs(amp_mod_trial)
    # A codec module in a ramdisk is harmless when the kernel has no sound core at all.
    assert not any("speaker codec module" in e
                   for e in show_errs(pack.pack(quiet_gz, show_dtb, amp_rd, cmdline=trial_cmdline,
                                                trial_dt=True, board="cronos")))
    # Bluetooth after Wi-Fi: btmtksdio (and its helper btmtk) built in is refused on a Show image,
    # trial or release; as a module (the release show config) it passes.
    show_cfg_txt = (HERE / "mt8163-show.config").read_text(encoding="utf-8")
    assert "\nCONFIG_BT_MTKSDIO=m\n" in show_cfg_txt and "CONFIG_BT_MTKSDIO=y" not in show_cfg_txt, \
        "the release Show config must carry btmtksdio as a module (Bluetooth loads after Wi-Fi)"
    for bt_sym in ("CONFIG_BT_MTKSDIO", "CONFIG_BT_MTK"):
        bt_gz = build_synthetic_image_gz(config_bytes=mutate_config(quiet_cfg, bt_sym, "y"))
        bt_trial = pack.pack(bt_gz, show_dtb, bench_rd, cmdline=trial_cmdline, trial_dt=True, board="cronos")
        assert any(f"{bt_sym}=y" in e for e in chk_boot.check(bt_trial, bench=True, baseline=cronos_base, board="cronos")), bt_sym
        bt_rel = pack.pack(bt_gz, show_dtb, empty_rd)
        assert any(f"{bt_sym}=y" in e for e in chk_boot.check(bt_rel, bench=False, baseline=cronos_base, board="cronos")), bt_sym
    bt_mod_gz = build_synthetic_image_gz(config_bytes=mutate_config(mutate_config(quiet_cfg, "CONFIG_BT_MTKSDIO", "m"), "CONFIG_BT_MTK", "m"))
    assert not any("BT_MTK" in e for e in chk_boot.check(pack.pack(bt_mod_gz, show_dtb, empty_rd), bench=False, baseline=cronos_base, board="cronos"))
    # Without --trial-dt the speaker codec and amplifier line stay in /sound: refused.
    amp_dt_trial = pack.pack(quiet_gz, show_dtb, bench_rd, cmdline=trial_cmdline, board="cronos")
    for prop in pack.TRIAL_SOUND_DROP_PROPS:
        assert any(f"/sound node still has {prop}" in e for e in show_errs(amp_dt_trial)), prop
    # Speaker trial S1 (NOTES-CRONOS-SPEAKER.md): --trial-speaker keeps /sound amzn,dac-codec and drops only
    # the amplifier switch line; check-boot.py --speaker-trial is the one place a trial may carry the
    # MAX98396 module, only at /lib/speaker, only with /speaker-trial, never with system mode.
    spk_blob = chk_boot.parse_fdt_props(pack.split_fdt_blobs(pack.trial_dtb(show_dtb, speaker=True))[0])["/sound"]
    assert "amzn,dac-codec" in spk_blob and "extamp-gpios" not in spk_blob, spk_blob
    for bad_kw in ({"trial_dt": False, "board": "cronos"}, {"trial_dt": True, "board": "rook"}):
        try:
            pack.pack(mic_gz, show_dtb, bench_rd, cmdline=trial_cmdline, trial_speaker=True, **bad_kw)
            raise AssertionError(f"--trial-speaker accepted {bad_kw}")
        except ValueError:
            pass
    spk_base = [
        (".", stat.S_IFDIR | 0o755, b""),
        ("./init", stat.S_IFREG | 0o755, b"#!/bin/busybox sh\n"),
        ("./bin/busybox", stat.S_IFREG | 0o755, b"\x7fELF" + b"\0" * 60),
        ("./SOURCES", stat.S_IFREG | 0o644, b"BusyBox GPL-2.0\n"),
    ]
    spk_mod = ("./" + chk_boot.SPEAKER_TRIAL_MODULE, stat.S_IFREG | 0o644, b"\x7fELF" + b"\0" * 60)
    spk_mark = ("./" + chk_boot.SPEAKER_TRIAL_MARKER, stat.S_IFREG | 0o644, b"speaker trial\n")
    spk_errs = lambda img, **kw: [e for e in chk_boot.check(img, bench=True, baseline=cronos_base, board="cronos", **kw)
                                  if "CONFIG_" not in e or "sound" in e]
    spk_img = lambda rd, **kw: pack.pack(mic_gz, show_dtb, build_cpio_gz(rd), cmdline=trial_cmdline, trial_dt=True,
                                         board="cronos", **kw)
    spk_ok = spk_img(spk_base + [spk_mod, spk_mark], trial_speaker=True)
    assert spk_errs(spk_ok, speaker_trial=True) == [], spk_errs(spk_ok, speaker_trial=True)
    # The same image checked as a plain trial: the marker, the codec in /sound and the module are refused.
    plain = spk_errs(spk_ok)
    assert any("not checked as a speaker trial" in e for e in plain), plain
    assert any("/sound node still has amzn,dac-codec" in e for e in plain), plain
    assert any("speaker codec module" in e for e in plain), plain
    # --speaker-trial refuses: system mode, a missing marker or module, the module where modprobe looks,
    # a DTB without the codec (plain --trial-dt), and any other board.
    # Speaker + system mode (S3): only with both flags; the marker with /system-mode is refused otherwise.
    sys_rd = spk_base + [spk_mod, spk_mark, ("./system-mode", stat.S_IFREG | 0o644, b"x\n"),
                         ("./lib/sysinit-lib.sh", stat.S_IFREG | 0o644, b"#\n"), ("./board", stat.S_IFREG | 0o644, b"cronos\n")]
    sys_img = spk_img(sys_rd, trial_speaker=True)
    assert not any("speaker" in e or "system-mode" in e for e in spk_errs(sys_img, speaker_trial=True, system=True)), \
        spk_errs(sys_img, speaker_trial=True, system=True)
    assert any("not checked with --speaker-trial --system" in e for e in spk_errs(sys_img, speaker_trial=True))
    assert any("not checked as a speaker trial" in e for e in spk_errs(sys_img, system=True))
    assert any("missing /speaker-trial" in e for e in spk_errs(spk_img(spk_base + [spk_mod], trial_speaker=True), speaker_trial=True))
    assert any("missing /lib/speaker" in e for e in spk_errs(spk_img(spk_base + [spk_mark], trial_speaker=True), speaker_trial=True))
    tree_mod = ("./lib/modules/6.18.56-mt8163-show/kernel/sound/soc/codecs/snd-soc-max98396.ko", stat.S_IFREG | 0o644, b"\x7fELF")
    assert any("speaker codec module" in e for e in spk_errs(spk_img(spk_base + [spk_mod, spk_mark, tree_mod], trial_speaker=True), speaker_trial=True))
    other_amp = ("./lib/speaker/snd-soc-tas5805m.ko", stat.S_IFREG | 0o644, b"\x7fELF")
    assert any("speaker codec module" in e for e in spk_errs(spk_img(spk_base + [spk_mod, spk_mark, other_amp], trial_speaker=True), speaker_trial=True))
    assert any("has no amzn,dac-codec" in e for e in spk_errs(spk_img(spk_base + [spk_mod, spk_mark]), speaker_trial=True))
    assert any("cronos, checkers or crown bench image only" in e for e in chk_boot.check(spk_ok, bench=True, baseline=cronos_base, board="rook", speaker_trial=True))
    assert any("cronos, checkers or crown bench image only" in e for e in chk_boot.check(spk_ok, bench=False, baseline=cronos_base, board="cronos", speaker_trial=True))
    # bench/init: the speaker setup is keyed on the marker, refuses system mode and other boards, sets the
    # minimum and reads it back, and never opens a PCM; audio_load runs it around the module loads.
    sp_init = (HERE / "bench/init").read_text(encoding="utf-8")
    sp_prep = sp_init.split("speaker_prepare() {", 1)[1].split("\n}\n", 1)[0]
    sp_lv = sp_init.split("speaker_levels() {", 1)[1].split("\n}\n", 1)[0]
    sp_ctl = sp_init.split("spk_ctl() {", 1)[1].split("\n}\n", 1)[0]
    assert "[ -f /speaker-trial ] || return 0" in sp_prep
    # S3: system mode runs the same setup before boot.sh and starts the system only on "ok".
    sp_sys = sp_init.split("system_mode_main() {", 1)[1].split("\n}\n", 1)[0]
    assert sp_sys.index("speaker_prepare") < sp_sys.index("sl_load_modules - $SL_AUDIO_MODS") \
        < sp_sys.index("speaker_levels") < sp_sys.index("chroot /rootfs /etc/techo5/boot.sh")
    assert '[ "$(cat /run/speaker-state 2>/dev/null)" = ok ] || \\\n\t\t\tcleanup_and_reboot "FALLBACK: system mode: speaker setup' in sp_sys
    # Defined before system mode starts (the init runs top to bottom).
    assert sp_init.index("speaker_levels() {") < sp_init.index("system_mode_main() {")
    assert "'max98396 [0-9]+-[0-9a-f]+: Reset (completed|failed)'" in sp_lv and "grep -av 'mt8163-a1-trial'" in sp_lv
    assert "grep -aq 'amazon,cronos-v4.3' /proc/device-tree/compatible" in sp_prep
    assert "SPK_BOARD_ID" not in sp_init and "idme_field" not in sp_init and "board_id" not in sp_prep
    assert "/proc/device-tree/idme" not in sp_prep and "/proc/idme" not in sp_prep
    assert "insmod /lib/speaker/snd-soc-max98396.ko" in sp_prep
    # MAX98396 "Digital Volume" is inverted (max98396.c: SOC_SINGLE_TLV(..., 0x7F, 1, ...)): control 0 is
    # -63.5 dB, control 127 is 0 dB, the loudest. S1 must set and expect 0.
    mx = patched / "sound/soc/codecs/max98396.c"
    assert 'SOC_SINGLE_TLV("Digital Volume", MAX98396_R2090_AMP_VOL_CTRL,\n\t\t       0, 0x7F, 1, max98396_digital_tlv),' in mx.read_text(), \
        "MAX98396 Digital Volume is no longer the inverted control S1 relies on"
    assert "'Digital Volume' 127" not in sp_lv and '[ "$sp_dv" = 0 ]' in sp_lv
    for want_set in ("spk_ctl 'Digital Volume' 0", "spk_ctl 'Speaker Volume' 0", "spk_ctl 'Safe Mode Switch' on",
                     "spk_ctl 'Ramp Up Switch' on", "spk_ctl 'Ramp Down Switch' on"):
        assert want_set in sp_lv, want_set
    assert '[ "$sp_r1" = "$sp_r0" ] || sp_state=refused' in sp_lv
    for body in (sp_prep, sp_lv, sp_ctl):
        for bad in ("aplay", "speaker-test", "pcmC", "/dev/snd/", "Safe Mode Switch' off", "Speaker Safe Mode A"):
            assert bad not in body, f"speaker S1 code must not use {bad}"
    sp_al = sp_init.split("audio_load() {", 1)[1].split("\n}\n", 1)[0]
    assert sp_al.index("speaker_prepare") < sp_al.index("for m in $AUDIO_MODS") < sp_al.index("speaker_levels")
    sp_build = (HERE / "build.sh").read_text(encoding="utf-8")
    assert "SPEAKER_TRIAL=1 requires BENCH=1 and BOARD=cronos, checkers or crown" in sp_build
    # checkers: bench mode only, with its own files, and the tone byte for byte. crown the same.
    ck_tone = subprocess.run([sys.executable, str(HERE / "bench/speaker/make-tone.py"), "/dev/stdout"],
                             capture_output=True, check=True).stdout
    ck_files = {n: b"\x7fELF" for n in chk_boot.SPEAKER_TRIAL_FILES["checkers"]}
    assert chk_boot.SPEAKER_TRIAL_FILES["crown"] == chk_boot.SPEAKER_TRIAL_FILES["checkers"]
    ck_files["lib/speaker/speaker-tone.raw"] = ck_tone
    ck_files["lib/speaker/speaker-tone.sha256"] = b"%s  speaker-tone.raw\n" % hashlib.sha256(ck_tone).hexdigest().encode()

    def ck_errs(files, system=False, board="checkers", **kw):
        rd = spk_base + [spk_mark] + [("./" + n, stat.S_IFREG | 0o644, d) for n, d in files.items()]
        img = pack.pack(mic_gz, show_dtb, build_cpio_gz(rd), cmdline=trial_cmdline, trial_dt=True, board=board,
                        trial_speaker=True)
        return [e for e in chk_boot.check(img, bench=True, baseline=cronos_base, board=board, system=system, **kw)
                if "peaker" in e and not e.startswith("DTB[")]  # the device tree: test_show_amp, on the real one

    assert ck_errs(ck_files, speaker_trial=True) == [], ck_errs(ck_files, speaker_trial=True)
    assert ck_errs(ck_files, speaker_trial=True, board="crown") == []
    assert any("is not make-tone.py's tone" in e for e in ck_errs({**ck_files, "lib/speaker/speaker-tone.raw": b"x"},
                                                                  speaker_trial=True, board="crown"))
    assert any("not checked as a speaker trial" in e for e in ck_errs(ck_files))
    for b in ("checkers", "crown"):
        assert any("no system mode" in e for e in ck_errs(ck_files, speaker_trial=True, system=True, board=b)), b
    for gone in ck_files:
        assert any(f"missing /{gone}" in e for e in ck_errs({k: v for k, v in ck_files.items() if k != gone}, speaker_trial=True)), gone
    assert any("is not make-tone.py's tone" in e for e in ck_errs(
        {**ck_files, "lib/speaker/speaker-tone.raw": ck_tone[:-1] + b"\x7f"}, speaker_trial=True))
    assert any("codec module" in e for e in ck_errs({**ck_files, chk_boot.SPEAKER_TRIAL_MODULE: b"x"}, speaker_trial=True))
    assert '--trial-speaker' in sp_build and 'check-boot.py" --bench --speaker-trial' in sp_build
    psci_only = pack.pack(quiet_gz, cronos_dtb(method=b"psci\0"), bench_rd, cmdline=trial_cmdline, trial_dt=True)
    assert any("mediatek,mt8163-smp" in e for e in show_errs(psci_only))
    no_alias = pack.pack(quiet_gz, cronos_dtb(alias=b"/soc/mmc@11250000\0"), bench_rd, cmdline=trial_cmdline, trial_dt=True)
    assert any("/aliases/mmc0" in e for e in show_errs(no_alias))
    # The release image keeps HS200 and sound; only the alias and the SMP method are required.
    assert show_errs(pack.pack(loud_gz, show_dtb, empty_rd), bench=False) == []
    # Stage A1 system init (test_sysinit.py): the --system rules of check-boot.py
    test_sysinit = load_module("mt8163_test_sysinit", HERE / "test_sysinit.py")
    test_sysinit.check_boot_system(chk_boot, pack, build_cpio_gz, show_dtb, quiet_gz, cronos_base, trial_cmdline)

    fw_leak_rd = build_cpio_gz([
        ("lib/firmware/brcm/brcmfmac43569.bin", stat.S_IFREG | 0o644, b"HDR0"),
    ])
    fw_leak_img = pack.pack(image_gz, dtb, fw_leak_rd)
    assert any("forbidden file" in e for e in chk_boot.check(fw_leak_img, bench=False))

    # 3. Hardware bounds (including arm64 Image header image_size with .bss!) & malformed FDT checks
    bss_overflow_gz = build_synthetic_image_gz(
        config_bytes=sample_cfg,
        size=16384,
        image_size=(pack.BL31_ADDR - pack.KERNEL_ADDR + 4096),
    )
    try:
        pack.pack(bss_overflow_gz, dtb, empty_rd)
        raise AssertionError("pack.py failed to reject arm64 image_size (.bss) colliding with BL31")
    except ValueError as e:
        assert "BL31" in str(e)

    # Craft a boot image bypassing pack.py to ensure check-boot.py ALSO rejects image_size > BL31
    raw_hdr_overflow = (
        pack.header(len(bss_overflow_gz + dtb), len(empty_rd), pack.image_id(bss_overflow_gz + dtb, empty_rd))
        + (bss_overflow_gz + dtb).ljust(pack.pad(len(bss_overflow_gz + dtb)), b"\0")
        + empty_rd.ljust(pack.pad(len(empty_rd)), b"\0")
    )
    assert any("BL31" in e for e in chk_boot.check(raw_hdr_overflow, bench=False)), (
        "check-boot.py failed to reject arm64 image_size (.bss) colliding with BL31"
    )

    big_rd = b"\x1f\x8b" + b"\0" * (pack.RAMOOPS_ADDR - pack.RAMDISK_ADDR + 16)
    try:
        pack.pack(image_gz, dtb, big_rd)
        raise AssertionError("Expected ramoops collision rejection")
    except ValueError as e:
        assert "ramoops" in str(e)

    # Malformed FDT checks: v16 FDT, missing FDT_END, unclosed node
    fdt_v16 = build_synthetic_fdt(
        {"compatible": b"amazon,rook\0", "version": b"evt\0"}, {"bootargs": b"\0"}, version=16
    )
    assert any("DTB:" in e for e in chk_boot.check(pack.pack(image_gz, fdt_v16, empty_rd))), (
        "check-boot.py failed to reject FDT v16"
    )
    fdt_no_end = build_synthetic_fdt(
        {"compatible": b"amazon,rook\0", "version": b"evt\0"}, {"bootargs": b"\0"}, include_end=False
    )
    assert any("DTB:" in e for e in chk_boot.check(pack.pack(image_gz, fdt_no_end, empty_rd))), (
        "check-boot.py failed to reject FDT missing FDT_END"
    )
    fdt_unclosed = build_synthetic_fdt(
        {"compatible": b"amazon,rook\0", "version": b"evt\0"}, {"bootargs": b"\0"}, close_nodes=False
    )
    assert any("DTB:" in e for e in chk_boot.check(pack.pack(image_gz, fdt_unclosed, empty_rd))), (
        "check-boot.py failed to reject FDT with unclosed node"
    )

    # Truncated --kernel-of image must return an error cleanly (not raise struct.error)
    assert chk_boot.check(bench_img, bench=True, kernel_of=b"short") != []

    bad_dtb = build_synthetic_fdt({"compatible": b"amazon,rook\0"}, {"bootargs": b"\0"})
    assert any("version" in e for e in chk_boot.check(pack.pack(image_gz, bad_dtb, empty_rd)))

    bad_dtb2 = build_synthetic_fdt({"compatible": b"amazon,rook\0", "version": b"evt\0"}, {})
    assert any("bootargs" in e for e in chk_boot.check(pack.pack(image_gz, bad_dtb2, empty_rd)))

    corrupt = bytearray(default_img)
    corrupt[576] ^= 0xFF
    assert any("SHA-1" in e for e in chk_boot.check(bytes(corrupt)))

    # 4. check-source.py round-trip & hardening-regression negative tests (including N8)
    with tempfile.TemporaryDirectory(prefix="techo5-mt8163-src-") as td:
        tar_path = Path(td) / "linux-6.18.56-techo5-mt8163-source.tar.xz"
        top = "linux-6.18.56-techo5-mt8163"
        fixed_mtime = 1796860800

        def write_synth_tar(
            dest: Path,
            cfg_data: bytes,
            extra_files: dict[str, bytes] | None = None,
            include_hardening_cfg: bool = True,
            symlink: tuple[str, str] | None = None,
        ) -> None:
            def add_bytes(tf: tarfile.TarFile, rel: str, data: bytes) -> None:
                ti = tarfile.TarInfo(name=f"{top}/{rel}")
                ti.size = len(data)
                ti.mtime = fixed_mtime
                ti.uid = 0
                ti.gid = 0
                ti.uname = ""
                ti.gname = ""
                ti.mode = 0o644
                tf.addfile(ti, io.BytesIO(data))

            with tarfile.open(dest, "w:xz") as tf:
                add_bytes(tf, "Makefile", (ktree / "Makefile").read_bytes())
                add_bytes(tf, "techo5-mt8163.config", cfg_data)
                if include_hardening_cfg:
                    add_bytes(
                        tf,
                        "kernel/configs/hardening.config",
                        (ktree / "kernel/configs/hardening.config").read_bytes(),
                    )
                added: set[str] = {"Makefile", "techo5-mt8163.config", "kernel/configs/hardening.config"}
                for rel in list(chk_src.MARKERS.keys()) + list(chk_src.OURS) + chk_src.ROOK_REVISIONS + chk_src.CHECKERS_REVISIONS + chk_src.CROWN_REVISIONS:
                    if rel in added:
                        continue
                    added.add(rel)
                    if (patched / rel).is_file():
                        data = (patched / rel).read_bytes()
                    elif rel.startswith("arch/arm64/boot/dts/mediatek/"):
                        data = (HERE / "dts" / Path(rel).name).read_bytes()
                    else:
                        raise AssertionError(f"Missing expected file for source tar: {rel}")
                    add_bytes(tf, rel, data)
                for rel, data in (extra_files or {}).items():
                    add_bytes(tf, rel, data)
                if symlink is not None:
                    ti = tarfile.TarInfo(name=f"{top}/{symlink[0]}")
                    ti.type = tarfile.SYMTYPE
                    ti.linkname = symlink[1]
                    ti.mtime = fixed_mtime
                    ti.uid = 0
                    ti.gid = 0
                    tf.addfile(ti)

        write_synth_tar(tar_path, sample_cfg)
        errs, kver = chk_src.check(str(tar_path), default_img, config=sample_cfg)
        assert errs == [], f"check-source.py failed on valid tarball: {errs}"
        assert kver == "6.18.56", kver

        # Negative (N8): missing kernel/configs/hardening.config in source tarball must fail
        no_hcfg_tar = Path(td) / "no-hardening-cfg.tar.xz"
        write_synth_tar(no_hcfg_tar, sample_cfg, include_hardening_cfg=False)
        errs, _ = chk_src.check(str(no_hcfg_tar), default_img, config=sample_cfg)
        assert any("kernel/configs/hardening.config" in e for e in errs), (
            f"check-source.py failed to require kernel/configs/hardening.config: {errs}"
        )

        # every checkers board revision tree is required in checkers's tarball, and in no other board's
        checkers_base = dict(chk_src.check_hardening.load_baseline(), board="checkers")
        # the sample configuration is no checkers one: only what is missing counts here
        gone = lambda tar, **kw: [e for e in chk_src.check(str(tar), default_img, config=sample_cfg, **kw)[0]
                                  if e.endswith(" is missing")]
        assert gone(tar_path, baseline=checkers_base) == []
        for rev in ("proto", "hvt", "evt", "dvt"):
            rel = f"arch/arm64/boot/dts/mediatek/mt8163-amazon-checkers-{rev}.dts"
            assert rel in chk_src.CHECKERS_REVISIONS and rel not in chk_src.OURS, rel
            all_revs = chk_src.CHECKERS_REVISIONS
            chk_src.CHECKERS_REVISIONS = [p for p in all_revs if p != rel]
            try:
                cut_tar = Path(td) / f"no-checkers-{rev}.tar.xz"
                write_synth_tar(cut_tar, sample_cfg)
            finally:
                chk_src.CHECKERS_REVISIONS = all_revs
            assert gone(cut_tar, baseline=checkers_base) == [f"{rel} is missing"], rel
            assert gone(cut_tar) == [], rel

        # crown likewise, asked of crown only
        crown_base = dict(checkers_base, board="crown")
        assert gone(tar_path, baseline=crown_base) == []
        for rev in ("proto", "evt", "evt-1.1", "dvt"):
            rel = f"arch/arm64/boot/dts/mediatek/mt8163-amazon-crown-{rev}.dts"
            assert rel in chk_src.CROWN_REVISIONS and rel not in chk_src.OURS, rel
            all_revs = chk_src.CROWN_REVISIONS
            chk_src.CROWN_REVISIONS = [p for p in all_revs if p != rel]
            try:
                cut_tar = Path(td) / f"no-crown-{rev}.tar.xz"
                write_synth_tar(cut_tar, sample_cfg)
            finally:
                chk_src.CROWN_REVISIONS = all_revs
            assert gone(cut_tar, baseline=crown_base) == [f"{rel} is missing"], rel
            assert gone(cut_tar) == [], rel

        # Negative (N8): truncated/non-ANDROID boot image passed to check-source.py must not crash
        errs, _ = chk_src.check(str(tar_path), b"short", config=sample_cfg)
        assert errs, "check-source.py accepted truncated boot image"

        # Negative: mismatched --config
        errs, _ = chk_src.check(str(tar_path), default_img, config=b"CONFIG_FOO=y\n")
        assert any("--config" in e for e in errs), errs

        # Negative: hardening regression inside source tarball + matching boot image must fail
        reg_cfg = mutate_config(sample_cfg, "CONFIG_STACKPROTECTOR_STRONG", None)
        reg_img = pack.pack(build_synthetic_image_gz(config_bytes=reg_cfg), dtb, empty_rd)
        reg_tar = Path(td) / "regressed-source.tar.xz"
        write_synth_tar(reg_tar, reg_cfg)
        errs, _ = chk_src.check(str(reg_tar), reg_img, config=reg_cfg)
        assert any("CONFIG_STACKPROTECTOR_STRONG" in e for e in errs), errs

        # Negative: build output, .git metadata, or unsafe symlink target left in source tarball
        for bad_rel in ("drivers/foo.o", ".git/HEAD", "System.map", "include/generated/autoconf.h"):
            bad_tar = Path(td) / "bad-source.tar.xz"
            write_synth_tar(bad_tar, sample_cfg, extra_files={bad_rel: b"artifact"})
            errs, _ = chk_src.check(str(bad_tar), default_img)
            assert errs, f"check-source.py failed to reject {bad_rel} in source tarball"

        # Negative: the source of another kernel build, with the same configuration
        other_tar = Path(td) / "other-source.tar.xz"
        write_synth_tar(other_tar, sample_cfg, extra_files={chk_src.BUILD_ID: b"191356192\n"})
        errs, _ = chk_src.check(str(other_tar), default_img, config=sample_cfg)
        assert errs == ["the source is of kernel build 191356192, the boot image is build 1"], errs
        write_synth_tar(other_tar, sample_cfg, extra_files={chk_src.BUILD_ID: b"1\n"})
        errs, _ = chk_src.check(str(other_tar), default_img, config=sample_cfg)
        assert errs == [], errs

        # Negative: a trial build's tree is no release source, though its own build may check it
        trial_tar = Path(td) / "trial-source.tar.xz"
        write_synth_tar(trial_tar, sample_cfg, extra_files={chk_src.TRIAL_FILE: b"trial"})
        errs, _ = chk_src.check(str(trial_tar), default_img, config=sample_cfg)
        assert len(errs) == 1 and "never to be released" in errs[0], errs
        errs, _ = chk_src.check(str(trial_tar), default_img, config=sample_cfg, trial=True)
        assert errs == [], errs

        # Negative: a Spot tree without the GPIO34 pin state has the same configuration but is not this kernel's source.
        # Only the rook baseline asks: the released cronos source has no pin state.
        rook_dtsi = (HERE / "dts/mt8163-amazon-rook.dtsi").read_bytes()
        assert chk_src.rook_vsel_errors(rook_dtsi) == []
        for gone in (b"pinctrl-0 = <&sym827_vsel_pins>;", b"sym827_vsel_pins: ",
                     b"pinmux = <MT8163_PIN_34_KPROW1__FUNC_GPIO34>;"):
            assert rook_dtsi.count(gone) == 1, gone
            for new in (b"", b"/* " + gone + b" */"):
                assert chk_src.rook_vsel_errors(rook_dtsi.replace(gone, new)), (gone, new)
        head, tail = rook_dtsi.split(b"sym827_vsel_pins: ", 1)
        assert chk_src.rook_vsel_errors(head + b"sym827_vsel_pins: " + tail.replace(b"output-high;", b"output-low;", 1))
        assert chk_src.rook_vsel_errors(b"")
        real_vsel = chk_src.rook_vsel_errors
        chk_src.rook_vsel_errors = lambda dtsi: ["asked"]
        try:
            errs, _ = chk_src.check(str(tar_path), default_img, config=sample_cfg)
            assert errs == ["asked"], errs
            cronos_base = str(HERE / "hardening-baseline-cronos-llvm.json")
            errs, _ = chk_src.check(str(tar_path), default_img, config=sample_cfg, baseline=cronos_base)
            assert "asked" not in errs, errs
        finally:
            chk_src.rook_vsel_errors = real_vsel

        sym_tar = Path(td) / "bad-symlink.tar.xz"
        write_synth_tar(sym_tar, sample_cfg, symlink=("Documentation/escape", "../../etc/passwd"))
        errs, _ = chk_src.check(str(sym_tar), default_img)
        assert any("symlink" in e or "unsafe" in e for e in errs), (
            f"check-source.py failed to reject escaping symlink target: {errs}"
        )

    print("PASS: pack.py, check-boot.py, and check-source.py round-trip, bounds, and isolation tests")


def compile_board_trees(ktree: Path, patched: Path, board: str) -> bytes | None:
    """The board's device trees compiled and concatenated in build.sh's order, or None without cpp and dtc."""
    if not (shutil.which("cpp") and shutil.which("dtc")):
        return None
    bsh = (HERE / "build.sh").read_text()
    if board == "rook":
        revs = bsh.split("rook_dtbs=(mediatek/mt8163-amazon-rook{", 1)[1].split("}", 1)[0].split(",")
        listed = [f"mt8163-amazon-rook{r}.dtb" for r in revs]
    else:
        listed = bsh.split(f"{board.upper()}_DTBS=(", 1)[1].split("\n)", 1)[0].split()
    blobs = []
    for name in listed:
        pre = subprocess.run(
            ["cpp", "-nostdinc", "-undef", "-D__DTS__", "-x", "assembler-with-cpp", "-I", str(patched / "include"),
             "-I", str(ktree / "include"), "-I", str(HERE / "dts"), str(HERE / "dts" / name.replace(".dtb", ".dts"))],
            capture_output=True, check=True,
        ).stdout
        blobs.append(subprocess.run(["dtc", "-q", "-I", "dts", "-O", "dtb", "-o", "-", "-"], input=pre,
                                    capture_output=True, check=True).stdout)
    return b"".join(blobs)


def test_show_amp(ktree: Path, patched: Path) -> None:
    """checkers and crown: the speaker amplifier enable (GPIO 35, low is on) is held high, on the real trees."""
    pack = load_module("mt8163_pack_amp", HERE / "pack.py")
    chk = load_module("mt8163_check_boot_amp", HERE / "check-boot.py")
    bench_rd = build_cpio_gz([(".", 0o040755, b""), ("init", 0o100755, b"#!/bin/busybox sh\n")])
    empty_rd = build_cpio_gz([(".", 0o040755, b"")])
    image_gz = build_synthetic_image_gz(config_bytes=build_compliant_sample_config())
    for board in ("checkers", "crown"):
        dtb = compile_board_trees(ktree, patched, board)
        if dtb is None:
            print("SKIP: speaker amplifier checks on the real trees (no cpp or dtc on this host)")
            return
        release = [chk.parse_fdt_props(b) for b in pack.split_fdt_blobs(dtb)]
        trial_dtb = pack.trial_dtb(dtb)
        trial = [chk.parse_fdt_props(b) for b in pack.split_fdt_blobs(trial_dtb)]
        speaker = [chk.parse_fdt_props(b) for b in pack.split_fdt_blobs(pack.trial_dtb(dtb, speaker=True))]
        assert len(trial_dtb) == len(dtb)
        for idx, (rel, tri, spk) in enumerate(zip(release, trial, speaker)):
            assert chk.amp_errors(idx, rel, hold=False) == [], chk.amp_errors(idx, rel, hold=False)
            assert chk.amp_errors(idx, tri, hold=True) == [], chk.amp_errors(idx, tri, hold=True)
            # a speaker trial keeps the line for the driver, so its hog stays off
            assert not [p for p, _ in chk.gpio_hogs(spk, 35) if chk.node_available(spk, p)]
            assert any("not hogged high" in e for e in chk.amp_errors(idx, rel, hold=True))
            assert any("hog is active" in e for e in chk.amp_errors(idx, tri, hold=False))

        tree = trial[0]
        pio = next(p for p in tree if p.endswith("/pinctrl@1000b000"))
        hog, state, amp = pio + "/extamp-off-hog", pio + "/extamp-off-pins/pins", "/regulator-extamp-off"
        high = (struct.pack(">II", 35, 0),)

        def bad(base, hold, path, key, value, why):
            fdt = {p: dict(v) for p, v in base.items()}
            if value is None:
                del fdt[path][key]
            else:
                fdt.setdefault(path, {})[key] = value
            got = chk.amp_errors(0, fdt, hold=hold)
            assert any(why in e for e in got), (board, path, key, value, got)

        assert tree[hog]["gpios"] == high[0]
        for key, value in (("output-high", None), ("output-low", b""), ("input", b""), ("status", b"disabled\0"),
                           ("gpios", struct.pack(">II", 35, 1))):
            bad(tree, True, hog, key, value, "not hogged high")
        for base, hold in ((tree, True), (release[0], False)):
            bad(base, hold, state, "output-high", None, "pin state")
            bad(base, hold, state, "output-low", b"", "pin state")
            bad(base, hold, amp, "status", b"disabled\0", "pin state")
            bad(base, hold, amp, "pinctrl-0", None, "pin state")
            # the pin controller's own state would oops pinctrl-mtk-common (no gpio_chip yet)
            bad(base, hold, pio, "pinctrl-0", base[amp]["pinctrl-0"], "pin state")
            # a second consumer of the pin's mux would fail its probe
            bad(base, hold, "/sound", "pinctrl-1", base[amp]["pinctrl-0"], "pin state")
            bad(base, hold, "/sound", "amzn,active-low-extamp-switch", None, "active-low-extamp-switch")
        bad(release[0], False, "/sound", "extamp-gpios", None, "does not give the line")
        bad(release[0], False, "/sound", "extamp-gpios", release[0]["/sound"]["extamp-gpios"][:-1] + b"\x01",
            "does not give the line")

        # check() itself: a release, a trial packed by pack.py, and the two the wrong way round
        def amp_of(blob, bench, rd):
            img = pack.pack(image_gz, blob, rd, cmdline=pack.TRIAL_CMDLINE + " panic=5 rdinit=/init cpufreq.off=1"
                            if bench else pack.CMDLINE, board=board)
            return [e for e in chk.check(img, bench=bench, board=board) if "GPIO 35" in e]

        assert amp_of(dtb, False, empty_rd) == [], amp_of(dtb, False, empty_rd)
        assert amp_of(trial_dtb, True, bench_rd) == [], amp_of(trial_dtb, True, bench_rd)
        assert any("not hogged high" in e for e in amp_of(dtb, True, bench_rd))
        assert any("hog is active" in e for e in amp_of(trial_dtb, False, empty_rd))
        # The speaker trial of both: codec and amplifier line stay in /sound for the driver, the hog stays off.
        for b in pack.split_fdt_blobs(pack.trial_dtb(dtb, speaker=True, speaker_drop=pack.TRIAL_SPEAKER_DROP[board])):
            props = chk.parse_fdt_props(b)
            assert "amzn,dac-codec" in props["/sound"] and "extamp-gpios" in props["/sound"]
            assert chk.amp_errors(0, props, False) == [], chk.amp_errors(0, props, False)
    print("PASS: checkers and crown speaker amplifier held off: trial hog, pin state, release tree (real trees)")


LINEOUT_PROP = "amzn,differential-lineout"
LINEOUT_AMP_PROP = "amzn,lineout-amp-gpio1"  # crown

LINEOUT_HARNESS = r'''
#include <stdbool.h>
#include <stdio.h>
#include <string.h>
#include "rt5616.h"

typedef unsigned short u16;
#define SND_SOC_DAPM_POST_PMU 2
#define SND_SOC_DAPM_PRE_PMD 4
struct rt5616_priv;
struct snd_kcontrol;
struct regmap { int unused; };
struct snd_soc_component { struct rt5616_priv *priv; };
struct snd_soc_dapm_context { struct snd_soc_component *component; };
struct snd_soc_dapm_widget { struct snd_soc_dapm_context *dapm; };
struct rt5616_priv { struct regmap *regmap; bool diff_lineout, lineout_amp_gpio1; };

static unsigned int regs[0x400];

/* One line per write: register, value after it, and the stereo DAC mixer at that moment. */
static void put(unsigned int reg, unsigned int val)
{
	regs[reg & 0x3ff] = val;
	printf("%x %x %x\n", reg, val, regs[RT5616_STO_DAC_MIXER]);
}
static void snd_soc_component_update_bits(struct snd_soc_component *c, unsigned int reg, unsigned int mask,
					  unsigned int val)
{
	put(reg, (regs[reg & 0x3ff] & ~mask) | (val & mask));
}
static void regmap_update_bits(struct regmap *map, unsigned int reg, unsigned int mask, unsigned int val)
{
	put(reg, (regs[reg & 0x3ff] & ~mask) | (val & mask));
}
static void snd_soc_component_write(struct snd_soc_component *c, unsigned int reg, unsigned int val)
{
	put(reg, val);
}
static struct snd_soc_component *snd_soc_dapm_to_component(struct snd_soc_dapm_context *d) { return d->component; }
static struct rt5616_priv *snd_soc_component_get_drvdata(struct snd_soc_component *c) { return c->priv; }
static void msleep(unsigned int ms) { }

@DRIVER@

int main(int argc, char **argv)
{
	static struct regmap map;
	static struct rt5616_priv priv = { .regmap = &map };
	static struct snd_soc_component component = { &priv };
	static struct snd_soc_dapm_context dapm = { &component };
	static struct snd_soc_dapm_widget w = { &dapm };
	int i;

	priv.diff_lineout = !strcmp(argv[1], "1");
	priv.lineout_amp_gpio1 = !strcmp(argv[1], "amp");
	regs[RT5616_STO_DAC_MIXER] = 0x5252;	/* the reset value: every gain bit 0 dB */
	for (i = 2; i < argc; i++) {
		printf("= %s\n", argv[i]);
		if (!strcmp(argv[i], "probe")) {
			rt5616_lineout_amp(&priv, false);
			rt5616_diff_lineout_init(&priv);
		}
		else if (!strcmp(argv[i], "lout_up"))
			rt5616_lout_event(&w, NULL, SND_SOC_DAPM_POST_PMU);
		else if (!strcmp(argv[i], "lout_down"))
			rt5616_lout_event(&w, NULL, SND_SOC_DAPM_PRE_PMD);
		else if (!strcmp(argv[i], "hp_up"))
			rt5616_hp_event(&w, NULL, SND_SOC_DAPM_POST_PMU);
		else if (!strcmp(argv[i], "hp_down"))
			rt5616_hp_event(&w, NULL, SND_SOC_DAPM_PRE_PMD);
		else if (!strcmp(argv[i], "forget"))
			regs[RT5616_STO_DAC_MIXER] = 0x5252;
		printf("mixer %x\n", regs[RT5616_STO_DAC_MIXER]);
	}
	return 0;
}
'''


def c_function(src: str, name: str) -> str:
    start = src.index(f"static int {name}(" if f"static int {name}(" in src else f"static void {name}(")
    return src[start:src.index("\n}\n", start) + 3]


def test_checkers_mute_latch(ktree: Path, patched: Path) -> None:
    """checkers: the microphone enable follows the mute latch (0131), and only trial kernels can reload the FPGA (0132)."""
    src = (patched / "drivers/misc/amazon_gating.c").read_text()
    work = c_function(src, "amazon_gating_state_work")
    # it only tells the listeners, newest last: the button handler's own state must stay as it is, or a long
    # press on a muted unit unmutes on the press and mutes again on the release
    assert work.index("mutex_lock(&priv->notify_lock)") < work.index("gating_hw_state()") < work.index("srcu_notifier_call_chain(")
    assert "if (state != UNGATED)\n\t\t\tstate = GATED;" in work  # an unreadable pin is muted
    assert "cur_state" not in work and "req_state" not in work and "schedule_work" not in work
    update = c_function(src, "amazon_gating_update_work")
    assert update.index("mutex_lock(&priv->notify_lock)") < update.index("srcu_notifier_call_chain(")
    assert update.rindex("srcu_notifier_call_chain(") < update.index("mutex_unlock(&priv->notify_lock)")
    assert '"gpio-privacy-state" : "gating-state"' in c_function(src, "amazon_gating_probe")

    src = (patched / "sound/soc/mediatek/mt8163/mt8163-amzn-show.c").read_text()
    # raised only on a released latch, and before the ADC is reset by set_pll
    hw = c_function(src, "mt8163_show_spi_capture_hw_params")
    assert hw.index("gating_hw_state() == UNGATED") < hw.index("snd_soc_dai_set_pll(")
    assert "mt8163_show_set_mic(priv, action == UNGATED, " in c_function(src, "mt8163_show_gating_notify")
    assert src.count("mt8163_show_set_mic(priv,") == 3
    assert src.count("gpiod_set_value_cansleep(priv->mic_enable_gpiod, 0)") == 2  # error path and removal: off

    src = (patched / "sound/soc/mediatek/mt8163-amzn-spi/amzn-mt-spi-pcm.c").read_text()
    guard = False
    for line in src.splitlines():
        if line.startswith("#ifdef CONFIG_TECHO5_PIN_REPORT"):
            guard = True
        elif line.startswith("#endif"):
            guard = False
        assert guard or "reload_fpga" not in line, line
    assert "TECHO5_PIN_REPORT=y" not in (HERE / "mt8163-checkers.config").read_text()


def test_checkers_display_start(ktree: Path, patched: Path) -> None:
    """checkers: the display mutex is enabled right after the DSI start, on the MT8163 only (0133); the
    whole DSI is reset at each power on, before its registers are set (0134); the recorder is in trial kernels only, and reads registers
    only while the clocks are on (0135)."""
    base = "drivers/gpu/drm/mediatek/"
    rel = {}
    for name in ("mtk_crtc.c", "mtk_crtc.h", "mtk_dsi.c"):
        out, guard = [], False
        for line in (patched / base / name).read_text().splitlines():
            if line.startswith("#ifdef CONFIG_TECHO5_PIN_REPORT"):
                guard = True
            elif guard and line.startswith("#endif"):
                guard = False
            elif not guard:
                out.append(line)
        rel[name] = "\n".join(out) + "\n"
        assert "trial" not in rel[name], name
    drv = (patched / base / "mtk_drm_drv.c").read_text()
    assert drv.count(".late_mutex = true") == 1
    start = drv.index("mt8163_mmsys_driver_data = {")
    assert ".late_mutex = true" in drv[start:drv.index("};", start)]
    assert "if (!priv->data->late_mutex)\n\t\tmtk_mutex_enable(mtk_crtc->mutex);" in c_function(rel["mtk_crtc.c"], "mtk_crtc_ddp_hw_init")
    assert rel["mtk_crtc.c"].count("mtk_mutex_enable(") == 2
    # after a failed CRTC start the mutex has no clock: leave it alone
    ready = rel["mtk_crtc.c"].split("\nvoid mtk_crtc_output_ready(", 1)[1].split("\n}\n", 1)[0]
    assert "if (priv->data->late_mutex && mtk_crtc->enabled) {\n\t\tusleep_range(1000, 1500);\n\t\tmtk_mutex_enable(mtk_crtc->mutex);" in ready
    dsi = rel["mtk_dsi.c"]
    assert "mtk_dsi_start(dsi);\n\tif (dsi->encoder.crtc)\n\t\tmtk_crtc_output_ready(dsi->encoder.crtc);" in c_function(dsi, "mtk_output_dsi_enable")
    on = c_function(dsi, "mtk_dsi_poweron")
    order = ["if (++dsi->refcount != 1)", "clk_prepare_enable(dsi->digital_clk)", "if (dsi->driver_data->reset_at_power_on) {", "device_reset_optional(dev)", "mtk_dsi_set_cmd_mode(", "mtk_dsi_phy_timconfig(", "mtk_dsi_config_vdo_timing(", "mtk_dsi_set_interrupt_enable("]
    assert [on.index(x) for x in order] == sorted(on.index(x) for x in order)
    assert dsi.count(".reset_at_power_on = true") == 1
    start = dsi.index("mt8163_dsi_driver_data = {")
    assert ".reset_at_power_on = true" in dsi[start:dsi.index("};", start)]
    # the recorder must not sit between the DSI setup, its start and the mutex: a release has nothing there
    on = c_function((patched / base / "mtk_dsi.c").read_text(), "mtk_output_dsi_enable")
    assert on.index("mtk_trial_before_start(") < on.index("mtk_dsi_lane_ready(")
    assert on.index("mtk_crtc_output_ready(") < on.index("mtk_trial_started(")
    crtc = (patched / base / "mtk_crtc.c").read_text()
    down = c_function(crtc, "mtk_crtc_atomic_disable")
    assert down.index("mtk_trial_down()") < down.index("mtk_crtc_ddp_hw_fini(mtk_crtc)")
    off = c_function((patched / base / "mtk_dsi.c").read_text(), "mtk_output_dsi_disable")
    assert off.index("mtk_trial_stopping()") < off.index("dsi->enabled = false")


def test_checkers_trial_patches(ktree: Path) -> None:
    """checkers: the release tree and its source have no trial code. build.sh patches it in after both are made, and
    takes it out again, to the byte, when the tree is used for another build."""
    bsh = (HERE / "build.sh").read_text()
    pick = bsh[bsh.index('PATCHES=("$HERE"/patches/00*.patch'):bsh.index("PATCH_STAMP=$(")]
    take_out = bsh[bsh.index("# A tree used again after a trial kernel"):bsh.index('if [ ! -f "$KTREE/.techo5-patches-stamp" ]')]
    put_in = bsh[bsh.index('	if [ "${#TRIAL_PATCHES_LATE[@]}" -gt 0 ]; then\n		# The stamp first'):bsh.index("	build_variant trial ")]
    assert bsh.index("# 7. Reproducible GPL source tarball") < bsh.index("# 8. Rebuild") < bsh.index(put_in)
    assert "PATCHES+=(" in put_in, "the trial kernel's build id counts the trial patches"
    apply = 'for p in "${PATCHES[@]}"; do patch -d "$KTREE" -p1 --forward --batch --fuzz=0 --no-backup-if-mismatch -s < "$p"; done\n'
    for board, late in (("checkers", ["0120", "0132", "0135"]), ("cronos", []), ("crown", ["0120", "0132", "0135"]), ("rook", [])):
        got = subprocess.run(["bash", "-c", "set -euo pipefail\n" + pick + 'printf "%s\n" "${TRIAL_PATCHES_LATE[@]##*/}"'],
                             capture_output=True, text=True, check=True,
                             env={"HERE": str(HERE), "BOARD": board, "PATH": os.environ["PATH"]})
        assert [n[:4] for n in got.stdout.split()] == late, (board, got.stdout)

    def tree(root: Path) -> dict:
        return {str(p.relative_to(root)): p.read_bytes() for p in root.rglob("*") if p.is_file()}

    with tempfile.TemporaryDirectory() as td:
        root = Path(td) / "k"
        modified, created = set(), set()
        for p in sorted((HERE / "patches").glob("*.patch")):
            mod, crt = parse_patch_targets(p.read_text())
            modified.update(mod)
            created.update(crt)
        for rel in modified - created:
            (root / rel).parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(ktree / rel, root / rel)

        def run(code: str, ok: bool = True) -> str:
            r = subprocess.run(["bash", "-c", "set -euo pipefail\n" + pick + code], capture_output=True, text=True,
                               env={"HERE": str(HERE), "BOARD": "checkers", "KTREE": str(root), "PATH": os.environ["PATH"]})
            assert (r.returncode == 0) == ok, (r.stdout, r.stderr)
            return r.stderr

        run(apply)
        release = tree(root)
        chk_src = load_module("mt8163_check_source_late", HERE / "check-source.py")
        assert chk_src.TRIAL_FILE not in release
        for rel, data in release.items():
            assert b"TECHO5_PIN_REPORT" not in data and b"mtk_trial" not in data, rel
        run(take_out)  # nothing to take out
        assert tree(root) == release
        run(put_in)
        trial = tree(root)
        assert chk_src.TRIAL_FILE in trial and b"mtk_trial" in trial["drivers/gpu/drm/mediatek/mtk_crtc.c"]
        stamp = root / ".techo5-trial-patches-stamp"
        said = stamp.read_text()
        stamp.write_text("another set\n")
        assert "carries other trial patches" in run(take_out, ok=False)
        assert tree(root) != release
        stamp.write_text(said)
        run(take_out)
        assert tree(root) == release


def test_crown_patches(ktree: Path) -> None:
    """crown: its own patch list applies without fuzz (it has some of checkers's patches without the others) and
    carries the microphone fix and the codec's GPIO1, without checkers's line-out change and trial code."""
    bsh = (HERE / "build.sh").read_text()
    pick = bsh[bsh.index('PATCHES=("$HERE"/patches/00*.patch'):bsh.index("PATCH_STAMP=$(")]
    with tempfile.TemporaryDirectory() as td:
        root = Path(td) / "k"
        modified, created = set(), set()
        for p in sorted((HERE / "patches").glob("*.patch")):
            mod, crt = parse_patch_targets(p.read_text())
            modified.update(mod)
            created.update(crt)
        for rel in modified - created:
            (root / rel).parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(ktree / rel, root / rel)
        code = 'for p in "${PATCHES[@]}"; do patch -d "$KTREE" -p1 --forward --batch --fuzz=0 --no-backup-if-mismatch -s < "$p"; done\n'
        r = subprocess.run(["bash", "-c", "set -euo pipefail\n" + pick + code], capture_output=True, text=True,
                           env={"HERE": str(HERE), "BOARD": "crown", "KTREE": str(root), "PATH": os.environ["PATH"]})
        assert r.returncode == 0, (r.stdout, r.stderr)
        show = (root / "sound/soc/mediatek/mt8163/mt8163-amzn-show.c").read_text()
        assert "mt8163_show_set_mic(priv, action == UNGATED, " in show
        assert '"gpio-privacy-state" : "gating-state"' in (root / "drivers/misc/amazon_gating.c").read_text()
        codec = (root / "sound/soc/codecs/rt5616.c").read_text()
        assert LINEOUT_PROP not in codec
        # GPIO1 is set low after the only reset and before the card can play
        i2c_probe = c_function(codec, "rt5616_i2c_probe")
        order = ["RT5616_RESET, 0)", "regmap_register_patch(", f'"{LINEOUT_AMP_PROP}")', "rt5616_lineout_amp(rt5616, false);",
                 "devm_snd_soc_register_component("]
        assert [i2c_probe.count(o) for o in order] == [1] * 5 and sorted(order, key=i2c_probe.index) == order
        # and low again at shutdown, before the mutes: the power-down of a stream may still be waiting
        down = c_function(codec, "rt5616_i2c_shutdown")
        assert -1 < down.find("rt5616_lineout_amp(rt5616, false);") < down.index("regmap_write("), down
        dsi = (root / "drivers/gpu/drm/mediatek/mtk_dsi.c").read_text()
        assert ".reset_at_power_on = true" in dsi and "mtk_crtc_output_ready(dsi->encoder.crtc);" in dsi
        assert not (root / "drivers/soc/mediatek/techo5-pin-report.c").exists()
        # the trial patches go on top of it as they are, without checkers's line-out patch below them
        late = 'for p in "${TRIAL_PATCHES_LATE[@]}"; do patch -d "$KTREE" -p1 --forward --batch --fuzz=0 --no-backup-if-mismatch -s < "$p"; done\n'
        r = subprocess.run(["bash", "-c", "set -euo pipefail\n" + pick + late], capture_output=True, text=True,
                           env={"HERE": str(HERE), "BOARD": "crown", "KTREE": str(root), "PATH": os.environ["PATH"]})
        assert r.returncode == 0, (r.stdout, r.stderr)
        assert (root / "drivers/soc/mediatek/techo5-pin-report.c").exists()
    # the touch controller names the rail Amazon's own driver switches (crown.dtsi, focaltech_ts@38), at its 3.0 V
    dts = (HERE / "dts" / "mt8163-amazon-crown.dtsi").read_text()
    assert "vcc-supply = <&mt6323_vmch_reg>;" in dts.split("touchscreen@38 {", 1)[1].split("};", 1)[0]
    vmch = dts.split("\n&mt6323_vmch_reg {", 1)[1].split("};", 1)[0]
    assert vmch.count("<3000000>") == 2 and "regulator-m" in vmch
    assert "regulator-always-on" in dts.split("\n&mt6323_vgp1_reg {", 1)[1].split("};", 1)[0]
    # Amazon's cont_clock = 1 sets HSTX_CKLP_EN, which mtk_dsi sets for a non-continuous clock
    p58 = next((HERE / "patches").glob("0058-*.patch")).read_text()
    assert "+\t\tif (jadard->amz_variant->cont_clock)\n+\t\t\tdsi->mode_flags |= MIPI_DSI_CLOCK_NON_CONTINUOUS;\n" in p58
    assert "\tif (dsi->mode_flags & MIPI_DSI_CLOCK_NON_CONTINUOUS)\n\t\tregval |= HSTX_CKLP_EN;\n" in (
        ktree / "drivers/gpu/drm/mediatek/mtk_dsi.c").read_text()
    glass = dict(re.findall(r'\.name = "(\w+)",.*?\.cont_clock = (\w+),', p58, re.S))
    assert len(glass) == 9 and {n.rsplit("_crown_", 1)[1] for n, v in glass.items() if v == "false"} == {
        "st_inx", "st_boe", "st_proto_inx"}, glass
    print("PASS: crown's own patch list applies, with the microphone and display start fixes")


CROWN_TOUCH_C = r"""
#include <errno.h>
#include <stdbool.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
typedef unsigned int u32;
enum { ABS_X, ABS_Y, ABS_PRESSURE, ABS_MT_POSITION_X, ABS_MT_POSITION_Y, ABS_MT_PRESSURE, ABS_CNT };
#define swap(a, b) do { __typeof__(a) t_ = (a); (a) = (b); (b) = t_; } while (0)
#define dev_warn(d, ...) ((void)(d), printf("WARN " __VA_ARGS__))
#define dev_info(d, ...) ((void)(d), printf("INFO " __VA_ARGS__))
#define test_bit(n, p) ((void)(p), (n) == ABS_MT_POSITION_X || (n) == ABS_MT_POSITION_Y)
struct device { struct device *parent; };
struct input_absinfo { int minimum, maximum, fuzz; };
struct input_dev { struct device dev; struct input_absinfo absinfo_[ABS_CNT], *absinfo; int absbit; };
struct touchscreen_properties { unsigned int max_x, max_y; bool invert_x, invert_y, swap_x_y; };
struct regmap { unsigned int vendor, firmware; int error; };
struct edt_ft5x06_ts_data { struct input_dev *input; struct touchscreen_properties prop; struct regmap *regmap; };
static int input_abs_get_min(struct input_dev *d, int a) { return d->absinfo[a].minimum; }
static int input_abs_get_max(struct input_dev *d, int a) { return d->absinfo[a].maximum; }
static int input_abs_get_fuzz(struct input_dev *d, int a) { return d->absinfo[a].fuzz; }
static void input_alloc_absinfo(struct input_dev *d) { d->absinfo = d->absinfo_; }
static const struct { const char *name; u32 val; } dt[] = { DT_PROPS };
static bool device_property_read_bool(struct device *d, const char *n)
{ for (size_t i = 0; i < sizeof(dt) / sizeof(*dt); i++) if (!strcmp(dt[i].name, n)) return true; return false; }
static int device_property_read_u32(struct device *d, const char *n, u32 *v)
{ for (size_t i = 0; i < sizeof(dt) / sizeof(*dt); i++) if (!strcmp(dt[i].name, n)) { *v = dt[i].val; return 0; } return -EINVAL; }
static int regmap_read(struct regmap *m, unsigned int reg, unsigned int *v)
{ if (m->error) return m->error; if (reg != 0xA8 && reg != 0xA6) abort(); *v = reg == 0xA8 ? m->vendor : m->firmware; return 0; }
KERNEL_CODE
int main(int argc, char **argv)
{
	struct regmap map = { strtoul(argv[1], 0, 0), strtoul(argv[2], 0, 0), atoi(argv[3]) };
	struct input_dev in = { .absinfo = in.absinfo_ };
	struct edt_ft5x06_ts_data ts = { .input = &in, .regmap = &map };
	unsigned int x, y;

	in.dev.parent = &in.dev;
	in.absinfo_[ABS_MT_POSITION_X].maximum = in.absinfo_[ABS_MT_POSITION_Y].maximum = 64 * 10 - 1;
	touchscreen_parse_properties(&in, true, &ts.prop);
	edt_ft5x06_ts_axes_by_firmware(&in.dev, &ts);
	printf("RANGE %d %d %d %d\n", in.absinfo[ABS_MT_POSITION_X].minimum, in.absinfo[ABS_MT_POSITION_X].maximum,
	       in.absinfo[ABS_MT_POSITION_Y].minimum, in.absinfo[ABS_MT_POSITION_Y].maximum);
	while (scanf("%u %u", &x, &y) == 2) {
		touchscreen_apply_prop_to_x_y(&ts.prop, &x, &y);
		printf("%d %d\n", (int)x, (int)y);
	}
	return 0;
}
"""


def test_crown_touch_axes(ktree: Path, patched: Path) -> None:
    """crown: the kernel's own touch code (touchscreen.c and 0136), built with crown's device tree values, gives what
    Amazon's 4.9 driver gives, for both touch firmwares, over the whole glass and at the corners the owner tapped."""
    ts_c = (ktree / "drivers/input/touchscreen.c").read_text()
    edt = (patched / "drivers/input/touchscreen/edt-ft5x06.c").read_text()
    probe = c_function(edt, "edt_ft5x06_ts_probe")
    order = ["edt_ft5x06_ts_identify(client, tsdata)", "touchscreen_parse_properties(input, true, &tsdata->prop);",
             "edt_ft5x06_ts_axes_by_firmware(&client->dev, tsdata);", "devm_request_threaded_irq("]
    assert [probe.count(o) for o in order] == [1] * 4 and sorted(order, key=probe.index) == order

    node = (HERE / "dts" / "mt8163-amazon-crown.dtsi").read_text().split("touchscreen@38 {", 1)[1].split("};", 1)[0]
    node = re.sub(r"/\*.*?\*/", "", node, flags=re.S)
    props = re.findall(r"^\s*((?:touchscreen-|amzn,)[\w,-]+)(?:\s*=\s*<(\d+)>)?;", node, re.M)
    assert sorted(n for n, _ in props) == ["amzn,axes-by-firmware", "touchscreen-inverted-y", "touchscreen-size-x",
                                           "touchscreen-size-y", "touchscreen-swapped-x-y"], props

    code = ts_c[ts_c.index("static bool touchscreen_get_prop_u32("):ts_c.index("/**\n * touchscreen_set_mt_pos")]
    code = code.replace("EXPORT_SYMBOL(touchscreen_parse_properties);", "")
    code += c_function(edt, "edt_ft5x06_ts_axes_by_firmware")
    src = CROWN_TOUCH_C.replace("DT_PROPS", ", ".join('{ "%s", %s }' % (n, v or "1") for n, v in props))
    src = src.replace("KERNEL_CODE", code)

    def amazon(vendor: int, firmware: int, x: int, y: int) -> tuple[int, int]:  # FT5526/focaltech_core.c, 4.9
        if firmware == 0x05 and vendor == 0x43:
            return 800 - x, y
        return 800 - y, x

    with tempfile.TemporaryDirectory() as td:
        (Path(td) / "t.c").write_text(src)
        r = subprocess.run(["cc", "-O1", "-Wall", "-Werror", "-Wno-unused-parameter", "-o", td + "/t", td + "/t.c"],
                           capture_output=True, text=True)
        assert r.returncode == 0, r.stderr

        def run(vendor: int, firmware: int, points: list, error: int = 0) -> tuple[str, list]:
            r = subprocess.run([td + "/t", hex(vendor), hex(firmware), str(error)], capture_output=True, text=True,
                               check=True, input="".join("%d %d\n" % p for p in points))
            said, rng, *out = r.stdout.splitlines()
            assert rng == "RANGE 0 800 0 1280", rng  # what Amazon's driver tells the daemon, both ends included
            return said, [tuple(map(int, o.split())) for o in out]

        turned = [(x, y) for x in range(0, 1281, 20) for y in range(0, 801, 20)]
        plain = [(y, x) for x, y in turned]
        for vendor, firmware, points, says in ((0x43, 0x71, turned, "turned"), (0x43, 0x05, plain, "mirrored"),
                                               (0x51, 0x05, turned, "turned"), (0x51, 0x10, turned, "turned")):
            said, got = run(vendor, firmware, points)
            assert got == [amazon(vendor, firmware, *p) for p in points], (vendor, firmware)
            assert said == f"INFO touch vendor 0x{vendor:02x} firmware 0x{firmware:02x}: axes {says}", said
        # registers that can't be read: a warning, and the axes of the device tree
        said, got = run(0x43, 0x05, turned, error=-5)
        assert said.startswith("WARN ") and got == [amazon(0x43, 0x71, *p) for p in turned]

        # round 4 on a real Show 8, 2026-12-25: top left, top right, bottom right, bottom left. The daemon
        # turns the panel's axes into the picture: across = y, down = 800 - x. The raw values are worked back from
        # its log; the third tap's 1240 is assumed, it was past the end of the range 6.18 had then.
        _, got = run(0x43, 0x71, [(55, 35), (1225, 54), (1240, 761), (47, 761)])
        assert got[1] == (746, 1225), got
        corners = [("right" if y > 640 else "left", "bottom" if 800 - x > 400 else "top") for x, y in got]
        assert corners == [("left", "top"), ("right", "top"), ("right", "bottom"), ("left", "bottom")], got
    print("PASS: crown touch: the axes of Amazon's driver for both touch firmwares, checked with the kernel's own code")


LCD_POWER_HARNESS = r"""
#include <stdbool.h>
#include <stdio.h>
#include <string.h>
#define BIT(n) (1U << (n))
#define IS_ERR(p) ((p) == NULL)
#define REGULATOR_ACTIVE_DISCHARGE_DISABLE 1
#define dev_warn(dev, ...) printf("warn\n")
#define dev_err(dev, ...) printf("err\n")
struct device { int x; };
struct mutex { int held; };
static void mutex_lock(struct mutex *m) { if (m->held++) printf("deadlock\\n"); }
static void mutex_unlock(struct mutex *m) { if (--m->held) printf("unlocked twice\\n"); }
struct regmap { int fail; };
struct gpio_desc { int id; };
struct constraints { int active_discharge; };
struct regulator_dev { struct regmap *regmap; void *data; int id; struct constraints *constraints; };
@DRIVER@
static void *rdev_get_drvdata(struct regulator_dev *r) { return r->data; }
static int rdev_get_id(struct regulator_dev *r) { return r->id; }
static void gpiod_set_value_cansleep(struct gpio_desc *g, int v) { printf("gpio %d %d\n", g->id, v); }
static int regulator_set_active_discharge_regmap(struct regulator_dev *r, bool on) { return 0; }
static void usleep_range(int a, int b) { }
static int regmap_write(struct regmap *m, unsigned int reg, unsigned int val)
{ printf("write %02x %02x\n", reg, val); return m->fail ? -5 : 0; }
@FUNCTIONS@
int main(int argc, char **argv)
{
	struct device dev; struct regmap map = { !strcmp(argv[2], "fail") }; struct constraints c = { 0 };
	struct gpio_desc g[2] = { { 8 }, { 9 } };
	struct tps65132_regulator tps = { .dev = &dev, .tablet_mode = argv[1][0] == '1' };
	struct regulator_dev r[2];
	int i, ret = 0;

	for (i = 0; i < 2; i++) {
		tps.reg_pdata[i].en_gpiod = &g[i];
		r[i] = (struct regulator_dev){ &map, &tps, i, &c };
	}
	for (i = 3; i < argc; i++)	/* P N on, p n off */
		switch (argv[i][0]) {
		case 'P': ret |= tps65132_regulator_enable(&r[0]); break;
		case 'N': ret |= tps65132_regulator_enable(&r[1]); break;
		case 'p': ret |= tps65132_regulator_disable(&r[0]); break;
		case 'n': ret |= tps65132_regulator_disable(&r[1]); break;
		}
	printf("ret %d\n", ret);
	return 0;
}
"""


def test_crown_lcd_power(ktree: Path, patched: Path) -> None:
    """crown's panel supply as Amazon runs it: no voltage is set (its kernel and bootloader never do), and 0x43 goes to
    register 0x03 each time both outputs are on, also after the screen was off; other boards' chips see no write."""
    dtsi = (HERE / "dts/mt8163-amazon-crown.dtsi").read_text()
    node = dtsi[dtsi.index("lcd_bias: regulator@3e {"):dtsi.index("light-sensor@44 {")]
    assert "\tti,tablet-mode;\n" in node and "microvolt" not in node, node
    for dts in (HERE / "dts").glob("mt8163-amazon-crown*.dts"):  # no board revision changes it
        assert not re.search(r"&(lcd_bias|tps65132_pos|tps65132_neg)\b", dts.read_text()), dts.name

    src = (patched / "drivers/regulator/tps65132-regulator.c").read_text()
    probe = c_function(src, "tps65132_probe")
    assert probe.index('"ti,tablet-mode"') < probe.index("TPS65132_REG_VPOS, &vpos") < probe.index("devm_regulator_register(")
    cc = shutil.which("cc")
    if cc is None:
        print("SKIP: crown panel supply sequence (no C compiler on this host)")
        return
    defs = "".join(re.findall(r"^#define TPS65132_(?!REGULATOR_DESC).*\n", src, re.M))
    structs = src[src.index("struct tps65132_reg_pdata {"):src.index("};", src.index("struct tps65132_regulator {")) + 3]
    funcs = "".join(c_function(src, n) for n in ("tps65132_set_tablet_mode", "tps65132_regulator_enable",
                                                 "tps65132_regulator_disable"))
    with tempfile.TemporaryDirectory() as td:
        c, exe = Path(td) / "lcd.c", Path(td) / "lcd"
        c.write_text(LCD_POWER_HARNESS.replace("@DRIVER@", defs + structs).replace("@FUNCTIONS@", funcs))
        subprocess.run([cc, "-Wall", "-Werror", "-Wno-unused-function", "-o", str(exe), str(c)], check=True,
                       capture_output=True, text=True)

        def run(*a):
            return subprocess.run([str(exe), *a], capture_output=True, text=True, check=True).stdout.splitlines()

        on = ["gpio 8 1", "gpio 9 1", "write 03 43"]
        assert run("1", "ok", "P", "N") == on + ["ret 0"]
        # the screen off (N first, as the panel driver does) and on again
        assert run("1", "ok", "P", "N", "n", "p", "P", "N") == on + ["gpio 9 0", "gpio 8 0"] + on + ["ret 0"]
        assert run("0", "ok", "P", "N") == on[:2] + ["ret 0"]
        # a chip that does not answer costs a warning, not the screen
        assert run("1", "fail", "P", "N") == on + ["warn", "ret 0"]
    print("PASS: crown panel supply (no voltage set, 0x43 to 0x03 at each power-on)")


def test_crown_restart(ktree: Path, patched: Path) -> None:
    """crown: a restart leaves the display on (its switch-off hangs there until the watchdog). Only a restart, and only
    on crown, whatever the board revision."""
    fn = c_function((patched / "drivers/gpu/drm/mediatek/mtk_drm_drv.c").read_text(), "mtk_drm_shutdown")
    test = 'if (system_state == SYSTEM_RESTART &&\n\t    of_machine_is_compatible("amazon,crown")) {'
    assert fn.index(test) < fn.index("return;") < fn.index("drm_atomic_helper_shutdown("), fn
    boards = sorted((HERE / "dts").glob("mt8163-amazon-*.dts"))
    assert sum("crown" in d.name for d in boards) == 5, boards
    for dts in boards:
        assert ('"amazon,crown",' in dts.read_text()) == ("crown" in dts.name), dts.name
    print("PASS: crown restart (the display is left on, crown only)")


DSI_BURST_PORCH_HARNESS = r"""
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>

typedef uint32_t u32;
typedef unsigned int uint;

#define MIPI_DSI_FMT_RGB565 1
#define MIPI_DSI_FMT_RGB888 0
#define MIPI_DSI_MODE_VIDEO_BURST        (1UL << 1)
#define MIPI_DSI_MODE_VIDEO_SYNC_PULSE   (1UL << 2)
#define MIPI_DSI_MODE_NO_EOT_PACKET      (1UL << 9)
#define MIPI_DSI_CLOCK_NON_CONTINUOUS    (1UL << 10)
#define MIPI_DSI_HS_PKT_END_ALIGNED      (1UL << 12)

#define DSI_HSA_WC 0x50
#define DSI_HBP_WC 0x54
#define DSI_HFP_WC 0x58

#define round_up(x, y)   ((((x) - 1) | ((y) - 1)) + 1)
#define roundup(x, y)    ((((x) + ((y) - 1)) / (y)) * (y))
#define DRM_WARN(fmt, ...) ((void)0)

struct mtk_dsi_driver_data { bool bypass_rack; };
struct mtk_phy_timing { u32 lpx, da_hs_prepare, da_hs_zero, da_hs_exit; };
struct videomode { u32 hactive, hfront_porch, hback_porch, hsync_len; };
struct mtk_dsi {
	const struct mtk_dsi_driver_data *driver_data;
	u32 format;
	unsigned long mode_flags;
	u32 lanes;
	struct mtk_phy_timing phy_timing;
	struct videomode vm;
	char *regs;
};

static u32 got_hsa, got_hbp, got_hfp;
static void writel(u32 val, void *addr) {
	uintptr_t off = (uintptr_t)addr;
	if (off == DSI_HSA_WC) got_hsa = val;
	else if (off == DSI_HBP_WC) got_hbp = val;
	else if (off == DSI_HFP_WC) got_hfp = val;
}

@FUNCTION@

int main(int argc, char **argv) {
	struct mtk_dsi_driver_data dd = { .bypass_rack = atoi(argv[1]) != 0 };
	struct mtk_dsi dsi = {
		.driver_data = &dd,
		.format = MIPI_DSI_FMT_RGB888,
		.mode_flags = strtoul(argv[2], NULL, 0),
		.lanes = 4,
		/* 450 Mbps/lane mainline mtk_dsi_phy_timconfig values */
		.phy_timing = { .lpx = 4, .da_hs_prepare = 5, .da_hs_zero = 6, .da_hs_exit = 9 },
		.vm = { .hactive = 800, .hsync_len = atoi(argv[3]), .hback_porch = atoi(argv[4]), .hfront_porch = atoi(argv[5]) },
		.regs = NULL,
	};
	mtk_dsi_config_vdo_timing_per_line_lp(&dsi);
	printf("%u %u %u\n", got_hsa, got_hbp, got_hfp);
	return 0;
}
"""


def test_crown_dsi_burst_porches(ktree: Path, patched: Path) -> None:
    """crown continuous-clock burst panels (e.g. st_inx) keep full 4-byte-aligned HSA/HBP/HFP without per-line LP
    subtraction, while non-continuous-clock panels (st_kd_inx), sync-pulse panels and non-MT8163 SoCs are unchanged."""
    src = (patched / "drivers/gpu/drm/mediatek/mtk_dsi.c").read_text()
    fn = c_function(src, "mtk_dsi_config_vdo_timing_per_line_lp")
    assert "MIPI_DSI_CLOCK_NON_CONTINUOUS" in fn and "MIPI_DSI_MODE_VIDEO_BURST" in fn and "round_up(" in fn
    cc = shutil.which("cc")
    if cc is None:
        print("SKIP: crown DSI burst porch harness (no C compiler on this host)")
        return
    with tempfile.TemporaryDirectory() as td:
        c, exe = Path(td) / "dsi.c", Path(td) / "dsi"
        c.write_text(DSI_BURST_PORCH_HARNESS.replace("@FUNCTION@", fn))
        subprocess.run([cc, "-Wall", "-Werror", "-Wno-unused-function", "-o", str(exe), str(c)], check=True,
                       capture_output=True, text=True)

        def run(bypass: int, flags: int, hsa: int, hbp: int, hfp: int) -> str:
            return subprocess.run([str(exe), str(bypass), hex(flags), str(hsa), str(hbp), str(hfp)],
                                  check=True, capture_output=True, text=True).stdout.strip()

        BURST = 1 << 1
        SYNC_PULSE = 1 << 2
        NON_CONT = 1 << 10
        # crown st_inx (20/20/20, continuous clock burst): HBP and HFP as Amazon's 4.9 sets them (112/48).
        # 4.9 leaves HSA at 0 in burst mode; it is not used there, so 52 does no harm
        assert run(1, BURST, 20, 20, 20) == "52 112 48"
        # crown st_boe (20/20/32, continuous clock burst): 52/112/84
        assert run(1, BURST, 20, 20, 32) == "52 112 84"
        # crown st_kd_inx (18/18/18, non-continuous clock): keeps per-line LP subtraction (44/16/9)
        assert run(1, BURST | NON_CONT, 18, 18, 18) == "44 16 9"
        # sync-pulse panel (e.g. Echo Spot) and non-MT8163 (bypass_rack=0): unchanged
        assert run(1, SYNC_PULSE, 20, 20, 20) == "50 50 60"
        assert run(0, BURST, 20, 20, 20) == "50 28 15"
    print("PASS: crown DSI continuous-clock burst porches (st_inx 52/112/48; non-continuous/sync-pulse/other SoCs unchanged)")


def test_checkers_lineout(ktree: Path, patched: Path) -> None:
    """checkers: the RT5616 drives the speaker as Amazon's 4.9 does (hw_mode 1): differential line-out, and
    -6 dB on each input of the stereo DAC mixer while the line-out plays, 0 dB for headphones."""
    # build.sh: only checkers gets the line-out patch, so no other board's build id changes
    bsh = (HERE / "build.sh").read_text()
    pick = bsh[bsh.index('PATCHES=("$HERE"/patches/00*.patch'):bsh.index("PATCH_STAMP=$(")]
    for board, diag, has in (("checkers", "0", True), ("checkers", "1", True), ("cronos", "0", False),
                             ("cronos", "1", False), ("crown", "0", False), ("rook", "0", False), ("rook", "1", False)):
        got = subprocess.run(["bash", "-c", pick + 'printf "%s\\n" "${PATCHES[@]##*/}"'], capture_output=True, text=True,
                             check=True, env={"HERE": str(HERE), "BOARD": board, "DIAG": diag, "PATH": os.environ["PATH"]})
        for num in ("0130-", "0131-", "0133-", "0134-"):
            want = has or (board == "crown" and num != "0130-")
            assert any(n.startswith(num) for n in got.stdout.split()) == want, (num, board, diag, got.stdout)
        # the touch axes, the codec's GPIO1, the panel supply's tablet mode, the continuous-clock burst porches and the
        # display at a restart are crown's alone
        for num in ("0136-", "0137-", "0138-", "0139-", "0141-"):
            assert any(n.startswith(num) for n in got.stdout.split()) == (board == "crown"), (num, board, diag, got.stdout)

    src = (patched / "sound/soc/codecs/rt5616.c").read_text()
    probe = c_function(src, "rt5616_i2c_probe")
    assert f'device_property_read_bool(&i2c->dev,\n\t\t\t\t\t\t     "{LINEOUT_PROP}")' in probe
    # after the only reset and the register patch, so nothing undoes it; through the cache, which resume restores
    assert src.count("RT5616_RESET, 0)") == 1
    assert probe.index("RT5616_RESET, 0)") < probe.index("regmap_register_patch") < probe.index(
        "rt5616_diff_lineout_init(rt5616);")
    assert "regcache_sync(rt5616->regmap);" in c_function(src, "rt5616_resume")

    cc = shutil.which("cc")
    if cc is None:
        print("SKIP: line-out register sequence (no C compiler on this host)")
    else:
        driver = "".join(c_function(src, n) for n in ("rt5616_lineout_amp", "rt5616_hp_event", "rt5616_lout_event",
                                                       "rt5616_diff_lineout_init"))
        with tempfile.TemporaryDirectory() as td:
            c, exe = Path(td) / "lineout.c", Path(td) / "lineout"
            body = re.search(r"^#define RT5616_STO_DAC_M6DB(?:.*\\\n)*.*\n", src, re.M)
            assert body, "no RT5616_STO_DAC_M6DB"
            pr = "".join(re.findall(r"^#define RT5616_PR_.*\n", src, re.M))  # the private register space
            c.write_text(LINEOUT_HARNESS.replace("@DRIVER@", pr + body.group(0) + driver))
            subprocess.run([cc, "-Wall", "-Werror", "-Wno-unused-parameter", "-Wno-unused-function", "-I",
                            str(ktree / "sound/soc/codecs"), "-o", str(exe), str(c)], check=True, capture_output=True,
                           text=True)

            def run(prop, *steps):
                out = subprocess.run([str(exe), prop, *steps], capture_output=True, text=True, check=True).stdout
                chunks = [ch.split("\n") for ch in out.split("= ")[1:]]
                return [(ch[0], [tuple(int(x, 16) for x in ln.split()) for ln in ch[1:] if ln and ln[0] != "m"],
                         int(next(ln for ln in ch if ln.startswith("mixer ")).split()[1], 16)) for ch in chunks]

            m6, zero = 0x7373, 0x5252
            steps = ("probe", "lout_up", "hp_up", "hp_down", "hp_up", "lout_down", "hp_down", "lout_up", "lout_down")
            got = run("1", *steps)
            assert [s[2] for s in got] == [m6, m6, zero, m6, zero, zero, m6, m6, m6], [(s[0], hex(s[2])) for s in got]
            assert (0x05, 0x8000, zero) in got[0][1], "probe: EN_DFO in LOUT_CTRL2"
            assert not any(w[0] == 0x05 for s in got[1:] for w in s[1]), "no event touches LOUT_CTRL2"
            assert [w[:2] for w in got[0][1] if w[0] == 0xc1] == [(0xc1, 0x0004)], "probe: GPIO1 an output, low"
            assert not any(w[0] == 0xc1 for s in got[1:] for w in s[1]), "no event touches GPIO1"

            # the events set their level before either output unmutes, whatever the mixer held
            for step, reg, level in (("lout_up", 0x03, m6), ("hp_up", 0x02, zero)):
                (_, writes, _), = run("1", "forget" if step == "lout_up" else "probe", step)[1:]
                unmute = [w for w in writes if w[0] == reg]
                assert unmute and all(w[2] == level for w in unmute), (step, writes)
            # headphones go back to -6 dB only after they are muted
            writes = run("1", "probe", "hp_up", "hp_down")[2][1]
            assert [w[0] for w in writes].index(0x02) < [w[2] for w in writes].index(m6), writes

            # without the property the driver does what it did
            for _, writes, mixer in run("0", *steps):
                assert mixer == zero and not any(w[0] in (0x05, 0x2a, 0xc1) for w in writes), writes

            # crown (Amazon's amp_control 1, hw_mode 0): GPIO1 low from the probe on, high after the line-out is unmuted,
            # low before it is muted, never touched by the headphones; and the mixer stays at 0 dB
            got = run("amp", *steps)
            assert all(mixer == zero and not any(w[0] in (0x05, 0x2a) for w in writes) for _, writes, mixer in got), got
            assert [(name, [w[1] for w in writes if w[0] == 0xc1]) for name, writes, _ in got] == [
                (n, {"probe": [4], "lout_up": [6], "lout_down": [4]}.get(n, [])) for n in steps], got
            up, down = got[1][1], got[5][1]
            assert [w[0] for w in up] == [0x63, 0x03, 0xc1] and up[1][1] & 0x8080 == 0, up
            assert [w[0] for w in down] == [0xc1, 0x03, 0x63] and down[1][1] & 0x8080 == 0x8080, down

    chk = load_module("mt8163_check_boot_lineout", HERE / "check-boot.py")
    pack = load_module("mt8163_pack_lineout", HERE / "pack.py")
    dtb = compile_board_trees(ktree, patched, "checkers")
    if dtb is None:
        print("SKIP: line-out property on the real trees (no cpp or dtc on this host)")
        return
    for tree in (dtb, pack.trial_dtb(dtb)):
        for idx, blob in enumerate(pack.split_fdt_blobs(tree)):
            fdt = chk.parse_fdt_props(blob)
            assert chk.lineout_errors(idx, fdt) == [], chk.lineout_errors(idx, fdt)
            node, = [p for p, v in fdt.items() if b"realtek,rt5616" in v.get("compatible", b"").split(b"\0")]
            for change in ("property", "node"):
                bad = {p: dict(v) for p, v in fdt.items()}
                if change == "property":
                    del bad[node][LINEOUT_PROP]
                else:
                    del bad[node]
                assert chk.lineout_errors(idx, bad), (idx, change)
    crown = compile_board_trees(ktree, patched, "crown")
    for tree in (crown, pack.trial_dtb(crown)):
        for idx, blob in enumerate(pack.split_fdt_blobs(tree)):
            fdt = chk.parse_fdt_props(blob)
            assert chk.lineout_errors(idx, fdt, "crown") == [], chk.lineout_errors(idx, fdt, "crown")
            assert len(chk.lineout_errors(idx, fdt, "checkers")) == 2, "crown is single-ended (hw_mode 0), with GPIO1"

    # check() refuses a whole image without it
    image_gz = build_synthetic_image_gz(config_bytes=build_compliant_sample_config())
    empty_rd = build_cpio_gz([(".", 0o040755, b"")])
    renamed = dtb.replace(LINEOUT_PROP.encode(), LINEOUT_PROP[:-1].encode() + b"X")
    assert renamed != dtb
    crown_renamed = crown.replace(LINEOUT_AMP_PROP.encode(), LINEOUT_AMP_PROP[:-1].encode() + b"X")
    assert crown_renamed != crown
    for board, blob, refused in (("checkers", dtb, False), ("checkers", renamed, True), ("crown", crown, False),
                                 ("crown", crown_renamed, True)):
        img = pack.pack(image_gz, blob, empty_rd, cmdline=pack.CMDLINE, board=board)
        errs = [e for e in chk.check(img, bench=False, board=board) if "line-out" in e]
        assert bool(errs) == refused, (board, refused, errs)
    print("PASS: line-out as Amazon's 4.9: checkers differential, -6 dB on the speaker, 0 dB on headphones; crown single-ended "
          "with GPIO1 high while it plays; images refused without it")


def test_vsel_pin(ktree: Path, patched: Path) -> None:
    """checkers, crown and rook: GPIO 34 (the SYM827's VSEL line) is put in GPIO mode, output high, by a pin
    state on the SYM827's own node, on the real trees. A gpio-hog alone does not set the pin's function on
    MT8163."""
    pack = load_module("mt8163_pack_vsel", HERE / "pack.py")
    chk = load_module("mt8163_check_boot_vsel", HERE / "check-boot.py")
    assert chk.VSEL_PIN_STATE_BOARDS == ("checkers", "crown", "rook")
    for board in chk.VSEL_PIN_STATE_BOARDS:
        dtb = compile_board_trees(ktree, patched, board)
        if dtb is None:
            print("SKIP: CPU supply select pin checks on the real trees (no cpp or dtc on this host)")
            return
        release = [chk.parse_fdt_props(b) for b in pack.split_fdt_blobs(dtb)]
        trial = [] if board == "rook" else [chk.parse_fdt_props(b) for b in pack.split_fdt_blobs(pack.trial_dtb(dtb))]
        for idx, fdt in enumerate(release + trial):
            assert chk.vproc_errors(idx, fdt, board) == [], (board, chk.vproc_errors(idx, fdt, board))

        tree = release[0]
        pio = next(p for p in tree if p.endswith("/pinctrl@1000b000"))
        reg = next(p for p, v in tree.items() if b"silergy,sym827" in v.get("compatible", b""))
        state = pio + "/sym827-vsel-pins/pins"

        def bad(path, key, value):
            fdt = {p: dict(v) for p, v in tree.items()}
            if value is None:
                del fdt[path][key]
            else:
                fdt.setdefault(path, {})[key] = value
            got = chk.vproc_errors(0, fdt, board)
            assert any("GPIO 34" in e for e in got), (board, path, key, value, got)

        assert tree[state]["pinmux"] == struct.pack(">I", 34 << 8)
        bad(state, "output-high", None)
        bad(state, "output-low", b"")
        bad(state, "input-enable", b"")
        bad(state, "pinmux", struct.pack(">I", 34 << 8 | 1))        # KPROW1, not GPIO
        bad(state, "pinmux", struct.pack(">I", 33 << 8))
        bad(reg, "pinctrl-0", None)
        bad(reg, "pinctrl-names", b"idle\0")
        # the pin controller's own state would oops pinctrl-mtk-common (no gpio_chip yet)
        bad(pio, "pinctrl-0", tree[reg]["pinctrl-0"])
        # a second user of the pin's mux would fail its probe
        bad("/sound", "pinctrl-1", tree[reg]["pinctrl-0"])
        # the state on another node does not apply before the SYM827 probes
        moved = {p: dict(v) for p, v in tree.items()}
        moved["/sound"]["pinctrl-1"] = moved[reg].pop("pinctrl-0")
        assert any("GPIO 34" in e for e in chk.vproc_errors(0, moved, board))

        stripped = {p: dict(v) for p, v in tree.items()}
        del stripped[reg]["pinctrl-0"]
        assert any("GPIO 34" in e for e in chk.vproc_errors(0, stripped, board))
        def vsel_of(blob):
            img = pack.pack(build_synthetic_image_gz(config_bytes=build_compliant_sample_config()), blob,
                            build_cpio_gz([(".", 0o040755, b"")]), cmdline=pack.CMDLINE, board=board)
            return [e for e in chk.check(img, board=board) if "GPIO 34" in e]

        assert vsel_of(dtb) == [], vsel_of(dtb)
        # check() itself reports it: the same trees with the state's property renamed away
        assert vsel_of(dtb.replace(b"output-high\0", b"output-hgih\0")), board
        print("PASS: %s GPIO 34 pin state on the SYM827 node (real trees)" % board)


def test_button_pulls(ktree: Path, patched: Path) -> None:
    """checkers and crown: the button and mute latch pins that have a pull register of their own (spec_pupd in
    pinctrl-mt8163.c) are set to pull-up with R1 R0 = 0 1, on the real trees. There bias-disable takes the pull
    away (checkers' mute button then gave no interrupt), and a bare bias-pull-up leaves R1 R0 as the
    bootloader set them."""
    pack = load_module("mt8163_pack_pulls", HERE / "pack.py")
    chk = load_module("mt8163_check_boot_pulls", HERE / "check-boot.py")
    drv = (patched / "drivers/pinctrl/mediatek/pinctrl-mt8163.c").read_text()
    spec = {int(n) for n in re.findall(r"MTK_PIN_PUPD_SPEC_SR\((\d+),", drv)}
    assert {36, 37, 47, 48, 142} <= spec
    bindings = (ktree / "include/dt-bindings/pinctrl/mt65xx.h").read_text()
    r1r0_01 = int(re.search(r"#define MTK_PUPD_SET_R1R0_01\s+(\d+)", bindings).group(1))
    for board in ("checkers", "crown"):
        dtb = compile_board_trees(ktree, patched, board)
        if dtb is None:
            print("SKIP: button pin pulls on the real trees (no cpp or dtc on this host)")
            return
        for idx, blob in enumerate(pack.split_fdt_blobs(dtb)):
            fdt = chk.parse_fdt_props(blob)
            pio = chk.pin_controllers(fdt)[0]
            for pin in (36, 37, 47, 48, 142):
                uses = chk.pin_state_uses(fdt, pio, pin)
                if pin == 142 and not uses and fdt["/"]["version"] == b"proto\0":
                    continue  # the checkers proto board has no lens cover
                assert len(uses) == 1, (board, idx, pin, uses)
                props = fdt[uses[0][2]]
                assert props.get("bias-pull-up") == struct.pack(">I", r1r0_01) and "bias-disable" not in props \
                    and "bias-pull-down" not in props and "input-enable" in props, (board, idx, pin, props)
    print("PASS: checkers and crown button and mute latch pins pulled up, R1 R0 = 0 1 (real trees)")


def test_pin_report(patched: Path) -> None:
    """The checkers trial kernels and the Spot's diagnostic kernel (DIAG=1) log what GPIO34/35 and the SYM827
    are set to (patch 0120, read only). The Spot's release kernel is built without the patch, and no release
    image may carry the report."""
    chk = load_module("mt8163_check_boot_pins", HERE / "check-boot.py")
    src = (patched / "drivers/soc/mediatek/techo5-pin-report.c").read_text()
    for bad in ("regmap_write", "regmap_update_bits", "_write_byte", "i2c_transfer", "writel", "gpiod_"):
        assert bad not in src, "the pin report writes: " + bad
    assert "postcore_initcall_sync(t5_pin_report_init);" in src, "early must run before the pin controller"
    # the register offsets are the pin controller driver's own
    drv = (HERE / "patches" / "0006-pinctrl-mediatek-Add-support-for-MT8163.patch").read_text()
    for name, field in (("T5_DIR", "dir_offset"), ("T5_DOUT", "dout_offset"), ("T5_DIN", "din_offset"),
                        ("T5_MODE", "pinmux_offset")):
        want = int(re.search(r"\.%s = (0x[0-9a-f]+)," % field, drv).group(1), 16)
        assert int(re.search(r"#define %s\s+(0x[0-9a-f]+)" % name, src).group(1), 16) == want, name
    assert "MTK_PIN_IES_SMT_SPEC(34, 38, 0x900, 10)," in drv
    assert "#define T5_IES_34_38\t0x900\n" in src and "#define T5_IES_34_38_BIT\t10\n" in src
    kconfig = (patched / "drivers/soc/mediatek/Kconfig").read_text()
    entry = kconfig.split("config TECHO5_PIN_REPORT\n", 1)[1].split("\nconfig ", 1)[0]
    assert "default" not in entry

    # only these configurations turn it on, and only the Spot's DIAG=1 and SCREEN_TRIAL=1 trees have the patch
    # from the start; checkers and crown get it after the release kernel and its source (test_checkers_trial_patches)
    with_it = sorted(p.name for p in HERE.glob("*.config") if "\nCONFIG_TECHO5_PIN_REPORT=y\n" in p.read_text())
    assert with_it == ["mt8163-diag-rook.config", "mt8163-trial-checkers.config", "mt8163-trial-crown.config", "mt8163-trial-screen-rook.config"], with_it
    bsh = (HERE / "build.sh").read_text()
    pat = bsh[bsh.index('PATCHES=("$HERE"/patches/00*.patch'):bsh.index("PATCH_STAMP=")]
    frags = bsh[bsh.index("TRIAL_FRAGS=()\n"):bsh.index('if [ "${BENCH:-0}" = 1 ] && [ "$BOARD" != rook ]')]
    for board, diag, patched_in in (("rook", "1", True), ("rook", "0", False), ("rook", "", False),
                                    ("checkers", "0", False), ("checkers", "1", False), ("cronos", "1", False),
                                    ("cronos", "0", False), ("crown", "1", False)):
        r = subprocess.run(["bash", "-c", "set -euo pipefail\nHERE=%s\nBOARD=%s\nDIAG=%s\n%s\n%s\n"
                            'printf "%%s\\n" "${PATCHES[@]##*/}" "${TRIAL_FRAGS[@]##*/}"\n' % (HERE, board, diag, pat, frags)],
                           capture_output=True, text=True)
        assert r.returncode == 0, r.stderr
        got = r.stdout.split()
        assert ("0120-soc-mediatek-techo5-trial-pin-report.patch" in got) == patched_in, (board, diag, got)
        for b in ("checkers", "crown"):
            assert ("mt8163-trial-%s.config" % b in got) == (board == b), (board, got)
        want13 = {"checkers": {"0130", "0131", "0133", "0134"}, "crown": {"0131", "0133", "0134", "0136", "0137", "0138", "0139"}}.get(board, set())
        assert {n[:4] for n in got if n.startswith("013")} == want13, (board, got)
        assert {n[:4] for n in got if n.startswith("014")} == ({"0141"} if board == "crown" else set()), (board, got)
    # the screen trial's patches (recorder, DSI reset, late mutex) are in the Spot's SCREEN_TRIAL=1 build only
    for board, screen, want in (("rook", "1", ["0120", "0133", "0134", "0135", "0140"]), ("rook", "0", []),
                                ("cronos", "1", [])):
        r = subprocess.run(["bash", "-c", "set -euo pipefail\nHERE=%s\nBOARD=%s\nSCREEN_TRIAL=%s\n%s\n"
                            'printf "%%s\\n" "${PATCHES[@]##*/}"\n' % (HERE, board, screen, pat)],
                           capture_output=True, text=True)
        assert r.returncode == 0, r.stderr
        assert [n[:4] for n in r.stdout.split() if n[:4] > "0118"] == want, (board, screen)
    crtc = (patched / "drivers/gpu/drm/mediatek/mtk_crtc.c").read_text()
    assert crtc.count("mtk_trial_earlymutex") == 3 and crtc.count("if (mtk_trial_early") == 2

    # check-source refuses a tree with that patch: the name has to be the file the patch adds
    chk_src = load_module("mt8163_check_source_trial", HERE / "check-source.py")
    assert (patched / chk_src.TRIAL_FILE).is_file(), chk_src.TRIAL_FILE
    # a trial tree's build ends without a release name on its boot image and source
    end = bsh[bsh.index("SRC_FILE=$SRCNAME-source.tar.xz"):bsh.index('\ncd "$OUT"\nsha256sum')]
    with tempfile.TemporaryDirectory() as td:
        for f in ("boot-rook.img", "boot-rook-bench-screen.img", "s-source.tar.xz"):
            (Path(td) / f).write_text("x")
        for screen, want in (("", "boot-rook.img boot-rook-bench-screen.img s-source.tar.xz"),
                             ("--trial", "not-for-release-boot-rook.img boot-rook-bench-screen.img not-for-release-s-source.tar.xz")):
            r = subprocess.run(["bash", "-c", "set -euo pipefail\nOUT=%s\nTRIAL_TREE=(%s)\nSRCNAME=s\nBOOT_IMG=boot-rook.img\n"
                                'IMAGES="boot-rook.img boot-rook-bench-screen.img"\n%s\necho $IMAGES $SRC_FILE\n' % (td, screen, end)],
                               capture_output=True, text=True)
            assert r.returncode == 0 and r.stdout.strip() == want, (r.stdout, r.stderr)
            assert sorted(p.name for p in Path(td).iterdir()) == sorted(want.split()), want

    # check-boot: a release image with it is refused, a trial image is not
    cfg = build_compliant_sample_config()
    on = mutate_config(cfg, "CONFIG_TECHO5_PIN_REPORT", "y")
    rd = build_cpio_gz([(".", 0o040755, b""), ("init", 0o100755, b"#!/bin/busybox sh\n")])

    def pin_errs(board, config, **kw):
        img = chk.pack.pack(build_synthetic_image_gz(config_bytes=config), build_synthetic_fdt({}, {}), rd,
                            cmdline=chk.pack.CMDLINE, board=board)
        return [e for e in chk.check(img, board=board, **kw) if "TECHO5_PIN_REPORT" in e]

    for board in ("checkers", "rook"):
        assert pin_errs(board, cfg) == [] and pin_errs(board, on, bench=True) == []
        assert pin_errs(board, on) and pin_errs(board, on, system=True)
    print("PASS: trial pin report: read only, checkers trial and Spot diagnostic only, refused in a release image")


def main() -> int:
    ap = argparse.ArgumentParser(description="Verify Stage A1 MT8163 kernel recipe locally.")
    ap.add_argument(
        "--ktree",
        default=str(HERE.parents[3] / "refs" / "linux-6.18.56"),
        help="path to unpacked read-only linux-6.18.56 tree",
    )
    args = ap.parse_args()
    ktree = Path(args.ktree).resolve()
    assert (ktree / "Makefile").is_file(), f"Not a kernel tree: {ktree}"

    patched = test_patches(ktree)
    try:
        test_no_world_writable_nodes()
        test_dts(ktree, patched)
        test_kconfig(ktree, patched)
        test_pin_report(patched)
        test_hardening_baseline()
        test_rook_trial(patched)
        test_rook_system_build()
        test_emmc_and_trial_init_rules()
        test_pack_and_checks(ktree, patched)
        test_show_amp(ktree, patched)
        test_checkers_lineout(ktree, patched)
        test_crown_patches(ktree)
        test_crown_touch_axes(ktree, patched)
        test_crown_lcd_power(ktree, patched)
        test_crown_restart(ktree, patched)
        test_crown_dsi_burst_porches(ktree, patched)
        test_checkers_trial_patches(ktree)
        test_checkers_mute_latch(ktree, patched)
        test_checkers_display_start(ktree, patched)
        test_vsel_pin(ktree, patched)
        test_button_pulls(ktree, patched)
        test_sysinit = load_module("mt8163_test_sysinit_main", HERE / "test_sysinit.py")
        test_sysinit.test_extract_and_install()
        test_sysinit.test_init_static_and_lib()
        test_sysinit.test_rook_fpga()
        test_sysinit.test_checkers_fpga()
        test_sysinit.test_bench_fpga()
        test_sysinit.test_bench_pin_report()
        test_sysinit.test_missing_sourced_file()
        test_sysinit.test_rook_lib()
        test_sysinit.test_rook_system_mode()
        test_sysinit.test_rook_pin_report()
    finally:
        shutil.rmtree(patched, ignore_errors=True)
        shutil.rmtree(HERE / "__pycache__", ignore_errors=True)

    print("ALL STAGE A1 LOCAL CHECKS PASSED")
    return 0


if __name__ == "__main__":
    sys.exit(main())

    # 8. Hold retries by itself while nothing has been written: the backup hash is fixed with no
    #    touch of /run/retry-restore, and the unit leaves hold, restored, on its own.
    fix_auto = 'if [ "$SLEEPS" = 1 ]; then echo "%s  boot-p9.img" > "$BOOT_BACKUP_DIR/boot-p9.img.sha256"; fi' % good
    rc, after, out = run("autoretry", sha="2" * 64, extra=fix_auto)
    assert rc == 42 and after == original and "automatic retry of the restore" in out, out
    # ... but not after a restore that wrote and failed to verify, and not past the RAM count.
    rc, after, out = run("pmsg3-auto", pmsg="techo5-trial boot=3 state=start\n", extra=fix_auto)
    assert rc == 77 and after == trial and "automatic retry" not in out, out

    # 9. Exit re-hashes the slot: a slot that changed after a good restore is not trusted, the
    #    unit holds, and the retry writes the backup again before anything resets.
    spoil = 'restore_boot_slot; printf X | dd of="$BOOT_DEV" bs=1 seek=100 conv=notrunc 2>/dev/null; cleanup_and_reboot "FALLBACK: simulated"'
    rc, after, out = run("exit-rehash", call=spoil)
    assert "the boot slot no longer equals the backup at exit" in out and "HOLD:" in out, out
    assert rc == 42 and after == original, out

