#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Check an athena kernel source tarball made by build.sh against the boot image it was built with.

    check-source.py [--config kernel.config] source.tar.xz boot.img

Delegates common tarball and embedded-IKCONFIG checks to tools/linux/mainline/check_source.py with
athena's patch markers and added files. Prints "kver <version>" last, for release.ps1.
"""
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.normpath(os.path.join(HERE, "..", "..", "mainline")))
import check_source  # noqa: E402

BOARD_TAG = "athena"

# What the patches leave in the tree: a marker each, in the file it patches (patches/*.py).
MARKERS = {
    "drivers/devfreq/mtk-cci-devfreq.c": b"athena: sram limits",
    "drivers/thermal/mediatek/auxadc_thermal.c": b"athena: devinfo calibration",
    "sound/soc/mediatek/mt8183/mt8183-afe-pcm.c": b"leave cache-only mode before the clocks are enabled",
    "drivers/phy/mediatek/phy-mtk-mipi-csi-0-5.c": b"athena: camera",
    "drivers/media/platform/mediatek/isp/mtk_camsv_hw.c": b"athena: no error interrupts",
    "drivers/gpu/drm/panel/Makefile": b"athena: panel select",
    "drivers/gpu/drm/panel/panel-jadard-jd9365da-h3.c": (b"athena: reset deasserted at probe", b"athena: boe-new link"),
}

# Files TECHO5 adds to the tree.
OURS = [
    "arch/arm64/boot/dts/mediatek/mt8183-amazon-athena.dts",
    "arch/arm64/boot/dts/mediatek/mt8183-amazon-athena-dsp-slot.bin",
    "sound/soc/mediatek/mt8183/mt8183-athena.c",
    "drivers/gpu/drm/panel/panel-athena-select.c",
    "drivers/media/i2c/ov13855.c",
    "drivers/media/i2c/ov13855-tables.inc",
    "drivers/media/platform/mediatek/isp/mtk_seninf.c",
    "drivers/media/platform/mediatek/isp/mtk_camsv_video.c",
]
CONFIG = "techo5-athena.config"

embedded_config = check_source.embedded_config


def check(source, img, config=None):
    return check_source.check_source_tarball(
        source, img, board_tag=BOARD_TAG, markers=MARKERS, ours=OURS, config=config)


def main(argv):
    return check_source.run_cli(argv, board_tag=BOARD_TAG, markers=MARKERS, ours=OURS)


if __name__ == "__main__":
    sys.exit(main(sys.argv))
