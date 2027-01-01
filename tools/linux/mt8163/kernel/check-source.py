#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Check an MT8163 GPL source tarball made by build.sh against the boot image it built.

    check-source.py [--trial] [--config kernel.config] [--baseline hardening-baseline-rook.json]
                    source.tar.xz boot.img

Checks:
- Single top-level directory linux-<version>-techo5-mt8163 matching Makefile's version.
- No absolute paths, no "..", no "/home/" paths, no escaping symlinks, no .git metadata,
  and no build artifacts left behind.
- Reproducible archive metadata: single fixed mtime and 0:0 ownership on every entry.
- kernel/configs/hardening.config, all Stage A1 patch markers, and all added files present.
- techo5-mt8163.config matches complete CONFIG_IKCONFIG inside boot.img (required) and --config.
- techo5-kernel-build (1 when it is not there) is the build id in the boot image's kernel.
- techo5-mt8163.config passes check-hardening.py against hardening-baseline-rook.json
  with zero regressions.
- No trial code: a tree with the pin report (patch 0120, in every diagnostic and screen trial build) is refused
  unless --trial says that nothing of it will be released.
- Spot (rook baseline): mt8163-amazon-rook.dtsi puts GPIO34, the CPU supply's VSEL line, in GPIO mode. The kernel
  configuration does not tell an older tree without it apart; check-boot.py asks the same of the boot image.

Prints "kver <version>" last.
"""
import argparse
import importlib.util
import os
import posixpath
import re
import struct
import sys
import tarfile
import zlib

sys.dont_write_bytecode = True
HERE = os.path.dirname(os.path.abspath(__file__))


def _load_check_hardening():
    spec = importlib.util.spec_from_file_location(
        "check_hardening", os.path.join(HERE, "check-hardening.py")
    )
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


check_hardening = _load_check_hardening()


def _load_build_id():
    spec = importlib.util.spec_from_file_location("kernel_build_id", os.path.join(HERE, "kernel-build-id.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


kernel_build_id = _load_build_id()
# build.sh writes the kernel's build id into its source: a number made from every patch and the configuration.
# A source without the file is from before the ids, whose kernels all say 1.
BUILD_ID = "techo5-kernel-build"

# Markers verifying every Stage A1 + Stage A3 patch is present in the source tarball.
MARKERS = {
    "drivers/clk/mediatek/clk-mux.c": b"mtk_mux_gate_upd_ops",
    "drivers/clk/mediatek/clk-mtk.h": b"MUX_DIV_GATE_FLAGS",
    "drivers/clk/mediatek/Kconfig": b"COMMON_CLK_MT8163",
    "drivers/clk/mediatek/Makefile": b"clk-mt8163-apmixedsys.o",
    "drivers/watchdog/mtk_wdt.c": b"mediatek,mt8163-wdt",
    "drivers/pinctrl/mediatek/Kconfig": b"PINCTRL_MT8163",
    "drivers/pinctrl/mediatek/Makefile": b"pinctrl-mt8163.o",
    "drivers/soc/mediatek/mtk-pmic-wrap.c": b"mediatek,mt8163-pwrap",
    "drivers/phy/mediatek/phy-mtk-tphy.c": b"P2C_FORCE_VBUSVALID",
    "drivers/pmdomain/mediatek/mtk-pm-domains.c": b"mediatek,mt8163-power-controller",
    "include/linux/soc/mediatek/infracfg.h": b"MT8163_TOP_AXI_PROT_EN_MM_M0",
    "drivers/regulator/fan53555.c": b"silergy,sym827",
    "drivers/firmware/psci/psci.c": b"PSCI v0.1 SMC64 CPU_ON unsupported",
    "arch/arm64/boot/dts/mediatek/Makefile": (
        b"mt8163-amazon-rook.dtb",
        b"mt8163-amazon-cronos.dtb",
        b"mt8163-amazon-crown.dtb",
        b"mt8163-amazon-checkers.dtb",
    ),
    "drivers/usb/musb/mediatek.c": b"musb_set_state(musb, OTG_STATE_A_WAIT_VRISE)",
    "drivers/net/wireless/broadcom/brcm80211/brcmfmac/firmware.h": b"brcmf_fw_nvram_strip_usb",
    "drivers/net/wireless/broadcom/brcm80211/brcmfmac/firmware.c": b"brcmf_fw_nvram_strip_common",
    "drivers/net/wireless/broadcom/brcm80211/brcmfmac/usb.c": b"brcmf_usb_build_split_trx",
    "lib/vsprintf.c": b"int kptr_restrict __read_mostly = 2;",
    "drivers/iommu/mtk_iommu.c": b"mediatek,mt8163-m4u",
    "drivers/memory/mtk-smi.c": b"mediatek,mt8163-smi-common",
    "drivers/cpufreq/mediatek-cpufreq.c": b"mediatek,mt8163",
    "drivers/thermal/mediatek/auxadc_thermal.c": b"mediatek,mt8163-thermal",
    "drivers/soc/mediatek/mtk-mmsys.c": b"mediatek,mt8163-mmsys",
    "drivers/soc/mediatek/mtk-mutex.c": b"mediatek,mt8163-disp-mutex",
    "drivers/phy/mediatek/phy-mtk-mipi-dsi.c": b"mediatek,mt8163-mipi-tx",
    "drivers/gpu/drm/mediatek/mtk_dsi.c": b"mediatek,mt8163-dsi",
    "drivers/iio/light/jsa1212.c": b"solteam,jsa1214",
    "drivers/gpu/drm/panel/panel-sitronix-st7701.c": (
        b"amazon,cronos-st7701",
        b"amazon,checkers-st7701",
    ),
    "drivers/gpu/drm/panel/panel-jadard-jd9365da-h3.c": b"amazon,crown-jd936x",
    "drivers/media/i2c/ov9734.c": (
        b"omnivision,ov9734",
        b"gating_hw_state",
    ),
    "sound/soc/codecs/max98396.c": b"Speaker Safe Mode A",
    "sound/soc/codecs/tas5805m.c": b"Master TAS5805m Playback Volume A",
    "drivers/bluetooth/btmtksdio.c": b"configured_bdaddr",
}

# Files required in the source tarball (added by Stage A1 + A2 + A3 + A5 patches/DTS + upstream hardening.config).
ROOK_REVISIONS = [
    "arch/arm64/boot/dts/mediatek/mt8163-amazon-rook.dtsi",
    "arch/arm64/boot/dts/mediatek/mt8163-amazon-rook-evt.dts",
    "arch/arm64/boot/dts/mediatek/mt8163-amazon-rook-dvt.dts",
    "arch/arm64/boot/dts/mediatek/mt8163-amazon-rook-pvt.dts",
    "arch/arm64/boot/dts/mediatek/mt8163-amazon-rook-proto.dts",
]

OURS = [
    "kernel/configs/hardening.config",
    "include/dt-bindings/clock/mediatek,mt8163-apmixedsys.h",
    "include/dt-bindings/clock/mediatek,mt8163-infracfg.h",
    "include/dt-bindings/clock/mediatek,mt8163-topckgen.h",
    "include/dt-bindings/clock/mediatek,mt8163-mmsys.h",
    "include/dt-bindings/memory/mt8163-larb-port.h",
    "include/dt-bindings/reset/mediatek,mt8163-infracfg.h",
    "include/dt-bindings/reset/mediatek,mt8163-wdt.h",
    "include/dt-bindings/pinctrl/mt8163-pinfunc.h",
    "include/dt-bindings/power/mediatek,mt8163-power-controller.h",
    "include/misc/gating.h",
    "drivers/clk/mediatek/clk-mt8163-apmixedsys.c",
    "drivers/clk/mediatek/clk-mt8163-infracfg.c",
    "drivers/clk/mediatek/clk-mt8163-topckgen.c",
    "drivers/clk/mediatek/clk-mt8163-mmsys.c",
    "drivers/pinctrl/mediatek/pinctrl-mt8163.c",
    "drivers/pinctrl/mediatek/pinctrl-mtk-mt8163.h",
    "drivers/pmdomain/mediatek/mt8163-pm-domains.h",
    "drivers/misc/amazon_gating.c",
    "drivers/media/i2c/gc0312.c",
    "drivers/media/i2c/ov02b10.c",
    "sound/soc/codecs/tlv320aic3101.c",
    "sound/soc/mediatek/mt8163-amzn-spi/amzn-mt-spi-pcm.c",
    "sound/soc/mediatek/mt8163/mt8163-rook.c",
    "sound/soc/mediatek/mt8163/mt8163-amzn-show.c",
    "arch/arm64/boot/dts/mediatek/mt8163.dtsi",
    "arch/arm64/boot/dts/mediatek/mt6323.dtsi",
    "arch/arm64/boot/dts/mediatek/mt8163-amazon-rook.dts",
    "arch/arm64/boot/dts/mediatek/mt8163-amazon-cronos.dtsi",
    "arch/arm64/boot/dts/mediatek/mt8163-amazon-cronos.dts",
    "arch/arm64/boot/dts/mediatek/mt8163-amazon-crown.dtsi",
    "arch/arm64/boot/dts/mediatek/mt8163-amazon-crown.dts",
    "arch/arm64/boot/dts/mediatek/mt8163-amazon-checkers.dtsi",
    "arch/arm64/boot/dts/mediatek/mt8163-amazon-checkers.dts",
]

# Asked of checkers only: the sources of kernels already released for the other boards don't have them.
CHECKERS_REVISIONS = ["arch/arm64/boot/dts/mediatek/mt8163-amazon-checkers-%s.dts" % r
                      for r in ("proto", "hvt", "evt", "dvt")]

# Asked of crown only, for the same reason.
CROWN_REVISIONS = ["arch/arm64/boot/dts/mediatek/mt8163-amazon-crown-%s.dts" % r
                   for r in ("proto", "evt", "evt-1.1", "dvt")]

# Every trial build patches this file in; a release tree never has it.
TRIAL_FILE = "drivers/soc/mediatek/techo5-pin-report.c"

CONFIG = "techo5-mt8163.config"
BUILT = re.compile(
    r"(^|/)(\.config(\.old)?|vmlinux(\.o)?|Image(\.gz)?|System\.map|Module\.symvers|"
    r"[^/]*\.(o|ko|a|dtb|dtbo|cmd|d|s|i|mod|mod\.c))$"
)
TOP = re.compile(r"^linux-(\d+\.\d+\.\d+)-techo5-mt8163$")


def rook_vsel_errors(dtsi):
    """The SYM827 node uses a pin state that makes pin 34 a GPIO, output high."""
    text = re.sub(rb"/\*.*?\*/|//[^\n]*", b"", dtsi, flags=re.S)
    node = re.search(rb"\bregulator@60\s*\{([^{}]*)", text)
    ref = node and re.search(rb"\bpinctrl-0\s*=\s*<&(\w+)>\s*;", node.group(1))
    named = node and re.search(rb'\bpinctrl-names\s*=\s*"default"\s*;', node.group(1))
    state = ref and re.search(rb"\b" + ref.group(1) + rb"\s*:\s*[\w-]+\s*\{\s*[\w-]+\s*\{([^{}]*)\}", text)
    if (named and state and re.search(rb"\bpinmux\s*=\s*<MT8163_PIN_34_\w+__FUNC_GPIO34>\s*;", state.group(1))
            and re.search(rb"(^|;)\s*output-high\s*;", state.group(1))):
        return []
    return ["mt8163-amazon-rook.dtsi does not put GPIO34 (SYM827 VSEL) in GPIO mode, output high: an older tree"]


def embedded_config(img):
    """Extract complete IKCONFIG from the boot image's compressed kernel, or return None."""
    if len(img) < 40 or img[:8] != b"ANDROID!":
        raise ValueError("boot image missing ANDROID! magic or shorter than header")
    ksize, = struct.unpack_from("<I", img, 8)
    page, = struct.unpack_from("<I", img, 36)
    if page not in (2048, 4096) or ksize == 0 or page + ksize > len(img):
        raise ValueError("boot image has invalid page/kernel bounds")
    d = zlib.decompressobj(16 + zlib.MAX_WBITS)
    vmlinux = d.decompress(img[page:page + ksize])
    if not d.eof:
        raise ValueError("boot image kernel gzip stream is truncated")
    at = vmlinux.find(b"IKCFG_ST\x1f\x8b\x08")
    if at < 0:
        return None
    d2 = zlib.decompressobj(16 + zlib.MAX_WBITS)
    cfg = d2.decompress(vmlinux[at + 8:])
    if not d2.eof or not d2.unused_data.startswith(b"IKCFG_ED"):
        raise ValueError("boot image IKCONFIG stream is truncated or missing IKCFG_ED")
    return cfg


def check(source, img, config=None, baseline=None, trial=False):
    errors = []
    found = {}
    top = kver = None
    times, owners = set(), set()
    with tarfile.open(source, "r|xz") as t:
        for m in t:
            name = m.name
            if name.startswith("/") or ".." in name.split("/"):
                errors.append("unsafe path: %s" % name)
                continue
            first, _, rest = name.partition("/")
            if top is None:
                top = first
                mt = TOP.match(top)
                if not mt:
                    errors.append("top directory %s is not linux-<version>-techo5-mt8163" % top)
                else:
                    kver = mt.group(1)
            elif first != top:
                errors.append("a second top directory: %s" % first)
                continue
            times.add(m.mtime)
            owners.add((m.uid, m.gid))
            if "/home/" in "/" + name:
                errors.append("a home directory in a path: %s" % name)
            if rest == ".git" or rest.startswith(".git/") or "/.git/" in rest:
                errors.append("git metadata left in source archive: %s" % name)
            if rest.startswith("include/generated/"):
                errors.append("generated header left in source archive: %s" % name)
            if m.issym() or m.islnk():
                ln = m.linkname
                if ln.startswith("/") or "/home/" in "/" + ln:
                    errors.append("unsafe symlink target on %s: %s" % (name, ln))
                else:
                    base_dir = posixpath.dirname(name) if m.issym() else ""
                    target = posixpath.normpath(posixpath.join(base_dir, ln))
                    if target != top and not target.startswith(top + "/"):
                        errors.append("escaping symlink target on %s: %s" % (name, ln))
            if rest == TRIAL_FILE and not trial:
                errors.append("%s: the source of a trial build, never to be released" % name)
            if m.isfile() and BUILT.search(rest):
                errors.append("build output: %s" % name)
            if m.isfile() and (rest in MARKERS or rest in OURS or rest in ROOK_REVISIONS or rest in CHECKERS_REVISIONS or rest in CROWN_REVISIONS or rest in (CONFIG, BUILD_ID, "Makefile")):
                found[rest] = t.extractfile(m).read()

    if top is None:
        return ["empty archive"], None
    if len(times) != 1:
        errors.append("entries carry %d different times, not one fixed time" % len(times))
    if owners != {(0, 0)}:
        errors.append("entries are owned by %s, not 0:0" % sorted(owners))

    mk = found.get("Makefile", b"")
    v = [re.search(rb"^%s = (\d+)$" % k, mk, re.M) for k in (b"VERSION", b"PATCHLEVEL", b"SUBLEVEL")]
    if kver and (not all(v) or ".".join(x.group(1).decode() for x in v) != kver):
        errors.append("the Makefile is not linux-%s" % kver)

    for f, marks in MARKERS.items():
        for mark in marks if isinstance(marks, tuple) else (marks,):
            if mark not in found.get(f, b""):
                errors.append("%s has no %r: not the patched tree" % (f, mark.decode()))
    for f in OURS:
        if f not in found:
            errors.append("%s is missing" % f)

    said = found.get(BUILD_ID, b"1").decode("ascii", "replace").strip()
    try:
        built = kernel_build_id.build_id(img)
    except (ValueError, struct.error, zlib.error) as e:
        errors.append("boot image build id: %s" % e)
    else:
        if said != built:
            errors.append("the source is of kernel build %s, the boot image is build %s" % (said, built))

    cfg = found.get(CONFIG)
    if cfg is None:
        errors.append("%s is missing" % CONFIG)
    else:
        try:
            want = embedded_config(img)
        except (ValueError, struct.error, zlib.error) as e:
            want = None
            errors.append("boot image IKCONFIG: %s" % e)
        else:
            if want is None:
                errors.append("boot image kernel has no embedded IKCONFIG (CONFIG_IKCONFIG=y required)")
            elif cfg != want:
                errors.append("%s does not match IKCONFIG in boot image" % CONFIG)
        if config is not None and cfg != config:
            errors.append("%s does not match --config" % CONFIG)

        if baseline is None:
            bdata = check_hardening.load_baseline()
        elif isinstance(baseline, str):
            bdata = check_hardening.load_baseline(baseline)
        else:
            bdata = baseline
        if bdata.get("board") == "checkers":
            errors.extend("%s is missing" % path for path in CHECKERS_REVISIONS if path not in found)
        if bdata.get("board") == "crown":
            errors.extend("%s is missing" % path for path in CROWN_REVISIONS if path not in found)
        if bdata.get("board") == "rook":
            for path in ROOK_REVISIONS:
                if path not in found:
                    errors.append("%s is missing" % path)
            errors.extend(rook_vsel_errors(found.get("arch/arm64/boot/dts/mediatek/mt8163-amazon-rook.dtsi", b"")))
            makefile = found.get("arch/arm64/boot/dts/mediatek/Makefile", b"")
            for path in ROOK_REVISIONS:
                if path.endswith(".dts"):
                    target = path.rsplit("/", 1)[1][:-4] + ".dtb"
                    if target.encode() not in makefile:
                        errors.append("missing rook DTB target %s" % target)
        herrs, _, _ = check_hardening.evaluate(cfg, bdata)
        errors.extend(herrs)

    return errors, kver


def main(argv):
    ap = argparse.ArgumentParser(description="Validate an MT8163 GPL source tarball.")
    ap.add_argument("--trial", action="store_true", help="a trial build's own check: its tree carries trial code")
    ap.add_argument("--config", default=None, help="built kernel.config to match")
    ap.add_argument("--baseline", default=None, help="hardening baseline JSON path")
    ap.add_argument("source", help="linux-<ver>-techo5-mt8163-source.tar.xz")
    ap.add_argument("boot_img", help="boot image built from this source")
    args = ap.parse_args(argv[1:])

    config = None
    if args.config:
        with open(args.config, "rb") as f:
            config = f.read()
    with open(args.boot_img, "rb") as f:
        img = f.read()
    try:
        errors, kver = check(args.source, img, config=config, baseline=args.baseline, trial=args.trial)
    except (tarfile.TarError, zlib.error, struct.error, ValueError, EOFError, OSError) as e:
        errors, kver = ["%s: %s" % (args.source, e)], None
    for e in errors:
        print("FAIL:", e)
    if errors:
        return 1
    print(
        "OK: %s is the patched linux-%s tree, matching boot image IKCONFIG and hardening baseline"
        % (args.source, kver)
    )
    print("kver", kver)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
