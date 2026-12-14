# Plan: a mainline kernel on every Echo TECHO5 runs on

Status: approved 2026-12-10 (owner decisions below). Branch `plan-mainline`, not pushed. Research done 2026-12-10
(sources and dates below). The work is meant to be handed to a worker one stage at a time, each stage
checked by us (build, review, device test) before the next starts, in parallel with the no-LineageOS
work (`docs/no-lineage-plan.md`), which stays the path that ships first.

## Why

The MT8163 Shows and the Spot run LineageOS's 4.9.337 kernel, the last 4.9 release, out of support
since January 2023. The no-LineageOS plan swaps in Amazon's own driver source but leaves the kernel on
4.9. The Dots run Amazon's own kernels (3.18, 4.4, 4.9, 5.4), all out of support. Three boards already
run a kernel TECHO5 builds from kernel.org (Show 8 2nd gen `athena` and Skylight on 6.18.56, ThinkSmart
on msm8953-mainline 7.1.3), and those recipes are the pattern for the rest. The owner's direction
(2026-12-09): every device runs a kernel TECHO5 builds itself from kernel.org plus vendor sources.

## Where each device stands

| Device | SoC | Today | Mainline SoC support (2026-12-10) | Wi-Fi/BT on mainline | Size |
|---|---|---|---|---|---|
| Show 8 2nd gen `athena` | MT8183 | 6.18.56 (ours) | done | `mt7663s`, `btmtksdio` | done |
| Skylight | RK3566 | 6.18.56 (ours) | done | `brcmfmac`, `hci_uart` | done |
| ThinkSmart View | APQ8053 | 7.1.3 (ours) | done | `ath10k`, `hci_uart` | done |
| Echo Spot `rook` | MT8163 | LineageOS 4.9 | out of tree (bengris32 `mt8163/7.0`: display, touch, USB already on rook) | BCM43569 USB: `brcmfmac` merged; UART BT likely `hci_bcm` | medium |
| Show 5 1st gen `checkers` | MT8163 | LineageOS 4.9 | out of tree; DTS boots eMMC/USB/keys, no display yet | MT7668: no mainline Wi-Fi; `btmtksdio` merged | large |
| Show 5 2nd gen `cronos` | MT8163 | LineageOS 4.9 | as checkers (`mt8163-amazon-cronos.dts` exists, skeleton) | as checkers | large |
| Show 8 1st gen `crown` | MT8163 | LineageOS 4.9 | as checkers | as checkers | large |
| Echo 2nd gen `radar` | MT8163 | Amazon 3.18, or LibreEcho 6.1 (opt-in) | LibreEcho 6.1 stable (own clk/pinctrl/audio, ARM32) | CONSYS_8163 + MT6625L: out of tree only (LibreEcho, ~213k lines) | large |
| Echo Dot 2nd gen `biscuit` | MT8163 | Amazon 3.18 | upstream reference board (UART shell, v2 series) | as radar | large |
| Echo Dot 3rd gen `donut` | MT8516 | Amazon 4.4 | mostly merged (Pumpkin dtsi, clk, pinctrl, mmc, usb, i2c, spi, wdt); audio AFE out of tree | MT7668: vendor driver out of tree (lidar, Pinna prove it); `btmtksdio` merged with two fixes | medium |
| Echo Input `cupcake` | MT8516 | Amazon 4.4 | as donut | as donut | small after donut |
| Echo Dot 5th gen `cannoli` | MT8519 | Amazon 5.4 | none; BSP ports only (Pinna 6.12, echo64 6.12) | `mt7663s` + efuse 0x7653 quirk | own plan |
| Echo Dot 4th gen `brownie` | MT8512 | Amazon 4.9 | none in Linux (U-Boot only): we build it | `mt7663s` | very large |

The Dot 5 keeps its own approved plan (techo5-dot `docs/dot5-own-kernel-plan.md`), moved to 6.18 LTS
(owner 2026-12-10). The Dot 4 gets its SoC support written by us (track C): no Linux support for the
MT8512 exists anywhere, and its microphones sit behind a HiFi DSP.

## References (owner OK, with credit)

Kernel code is GPL on both sides, so patches from these may go into our kernel tree with credit in the
patch header and the README of the recipe. None of their userspace goes into TECHO5 (MIT). Reference
only: we never depend on their builds or release assets.

- bengris32 `linux-mtk` (github): branch `mt8163/7.0` (2026-03-30: clocks, MMC, USB, display, audio,
  Mali node, cpufreq, thermal, rook HX8379C panel, GT5688 touch) and the upstream series
  `b4/arm64-initial-support-for-mediatek-mt8163-soc` (v2 2026-11-05). MT8163 `mtk_wdt` is applied and
  pinctrl is in linux-next (2026-12).
- LibreEcho (aslater3): `LibreEcho-Linux-6.1` (MT8163 ARM32, clk/pinctrl/ASoC, the Amazon SPI FPGA mic
  driver `mt8163-amzn-spi`, IS31FL3236 fix) and `LibreEcho-mt8163-connectivity` (CONSYS stack). We
  already ship its 6.1 kernel as an opt-in for radar.
- lidar-mainline (LeagueRaINi): Echo Plus 2nd gen, MT8516 + MT7668 on Linux 7.3 with U-Boot after
  Amazon LK + kaeru; `docs/hardware.md` (MSDC2 clock/reset fixes, cpuidle workaround, RT5738 Vproc) and
  `docs/uboot.md` (LK header, DTB match, `bootopt=`, BL31 placement); `lidar-wifi/` MT7668 vendor driver.
- Pinna (elsbrock): Debian 6.12 patch stacks, 0101–0112 for donut (MSDC2, RT5738, TDM for
  TLV320ADC3101, AFE, MT7668 vendor driver), 0201–0229 for cannoli.
- echo64 (b0bs0n): Dot 5 and Echo Pop on 6.12 (already the reference in the Dot 5 plan).
- iara-linux: TF-A/U-Boot/OP-TEE ports for MT8163/MT8516 (read only: see the boot rule below).

## Rules for every stage

1. **Boot chain stays Amazon's.** Never write `lk`, `preloader`, `tee`, or any bootloader partition
   (writing `lk` relocks the unit). No custom TF-A or OP-TEE. The kernel boots the way today's does: from
   the unit's `boot`/`recovery` image through kaeru/LK. That rules out the upstream MT8163 series'
   PSCI-based arm64 bring-up as is; secondary CPUs come up through the stock firmware the way LibreEcho's
   ARM32 kernel and echo64's small SIP call do (stage M1 decides which).
2. **Kernel base:** kernel.org 6.18 LTS, the version athena and Skylight run, unless a stage proves a
   newer one is needed. One base for all boards keeps backports single.
3. **32-bit daemon** (`GOARCH=arm GOARM=7`) on every board, whatever the kernel's bitness.
4. **Wi-Fi first-class:** until mt76 supports MT7668, carry MediaTek's vendor driver from Amazon's GPL
   source as an out-of-tree module (our `build-mt76x8-modules.sh` work from the no-LineageOS plan, ported
   to the 6.18 API; lidar and Pinna show the gen4 driver runs on mainline). A board without working
   Wi-Fi on mainline does not ship mainline.
5. **No live driver swaps** on a running unit (Bluetooth swaps cut Wi-Fi until a power cycle). Driver
   tests happen at boot.
6. **Mainline is opt-in per board until it matches the current kernel** feature for feature (the
   capability rows in `docs/devices.md`), then the default, with the old kernel kept one release as the
   way back, like radar's `--linux-318` / `--linux-61`.
7. **Every board gets the recipe athena has:** `tools/linux/<soc>/kernel/` with `build.sh`, defconfig,
   `dts/`, `patches/` (each with origin and credit), `check-source.py`, `check-boot.py`, a README with the
   upstream tarball and sha256, reproducible output, and a source archive for the GPL offer.
8. **eMMC:** state the expected daily writes of anything new that writes (logs, firmware caches) against
   the 35 MB/day baseline.
9. **docs/devices.md** is updated in the same commit as any hardware finding.
10. Public repo: no host names, user names, personal paths, serials or MAC addresses in code, docs or
    commit messages; plain US English; comments say why.

## Stages

Each stage ends with something we can build and check without a device, then a device test the owner
runs or OKs. Stage numbers are per track; tracks A and B can run in parallel.

### M0. Common base (no device)

- Pick and pin the base (6.18.y LTS, same tarball checks as athena). Factor athena's `build.sh`,
  `check-source.py` and packing into shared helpers where that is simple; do not change athena's output
  (its image must stay byte-identical, proven by a build before and after).
- Port the MT7668 vendor Wi-Fi driver (Amazon 6.5.7.1 source, our stage 1 fixes) to build as an
  out-of-tree module against 6.18 for arm and arm64, using lidar's and Pinna's ports as references.
  Done when it builds warning-free with `-Werror` for both and `modinfo` shows the right vermagic.
- Dot 5: its plan's base is 6.18 (owner 2026-12-10); M0's shared pieces (MT7663 fixes, packing) serve it too.

### Track A: MT8163 (Spot first, then the Shows, then the Dots)

**A1. Boot to a shell on the Spot (`rook`).** Rebase bengris32 `mt8163/7.0` onto the base. Decide ARM32
vs arm64 under rule 1: if arm64 secondary CPUs cannot start without PSCI, use ARM32 (`mt8163_arm32`
config, as LibreEcho) or a single CPU until a SIP-call bring-up is proven. Our `rook` device tree from
the vendor tree's facts (`docs/devices.md`, techo5-spot hardware docs). Packed the way the current rook
kernel is (same boot header path through kaeru). Done when: builds, `check-boot.py` passes, and on the
owner's Spot a boot from the `recovery` slot reaches a shell on USB serial with all four CPUs, eMMC and
the TECHO5 root filesystem, and a reboot returns to today's kernel.

**A2. Spot hardware, one part at a time,** each checked against TECHO5 on today's kernel on the same unit:
display (HX8379C, round 480x480) and backlight; touch (GT5688); Wi-Fi (`brcmfmac` USB BCM43569, firmware
from the unit); Bluetooth (UART, `hci_bcm` or `hci_uart`); audio (MT8163 AFE, TLV320AIC32x4 DAC, the
FPGA mic aggregator: port LibreEcho's `mt8163-amzn-spi`) with the hardware loopback echo reference;
buttons and mute; light sensor (OPT3001, merged); Mali-T720 through Panfrost (our GPU work then uses
Mesa's Panfrost instead of kbase); watchdog (merged); thermal and cpufreq. Camera (GC0312 parallel) is
last, and required (owner 2026-12-10): no MT8163 camera path exists anywhere, so we write one (stage A5).

**A3. Shows: `cronos`, then `crown`, then `checkers`.** Device trees from the downstream ones; panels on
merged drivers (`panel-sitronix-st7701` with Amazon's init sequence for checkers/cronos,
`panel-jadard-jd9365da-h3` for crown: confirm the controller variant from the downstream driver),
Goodix touch, codecs (RT5616 on crown, aic3x for the TLV320AIC3101 mics, the FPGA aggregator from A2),
the mute latch (`amazon-gating`: port as a small driver, keeping checkers-0001..0003's behavior), the
3.5 mm jack boot hang fix (checkers-0004's behavior), MT7668 Wi-Fi from M0 and Bluetooth through
`btmtksdio` (Ryan Brue's 2026-10-26 MT7668 semaphore fixes; LE command octets; Wi-Fi before BT; check
whether Amazon's BT ROM patch or linux-firmware's `mt7668pr2h.bin` is needed). Camera (OV9734 on crown)
through stage A5. Done per board when every `docs/devices.md` capability row matches the 4.9 kernel
on that board and it runs 7 days on the owner's unit without a Wi-Fi drop or a reboot.

**A4. Dots `radar` and `biscuit`.** Move radar's opt-in from LibreEcho 6.1 to our base with its device
tree, and give biscuit its own; CONSYS_8163/MT6625L Wi-Fi/BT from LibreEcho's connectivity port carried
out of tree. Lowest priority in this track: both already have a working kernel.

**A5. MT8163 camera (required).** A V4L2 driver for the MT8163 sensor interface (seninf) and the
capture path, from Amazon's 4.9 source, the way our athena camera work did it on MT8183 (`patch-camera.py`
there): OV9734 over MIPI CSI on crown (sensor driver merged), GC0312 over the parallel bus on rook (sensor
driver to write, close to `gc0308`/`gc0310`). Output in a format our camera feature already reads, the
lens cover switch included. Done when TECHO5's camera feature (snapshots, the stream to Home Assistant,
the call video) works on both boards as on the 4.9 kernel.

### Track B: MT8516 (`donut`, then `cupcake`)

**B1. Boot to a shell on the Dot 3.** Mainline `mt8516.dtsi` + our `donut` DTS; MSDC2 clock/reset fixes
and the cpuidle workaround (lidar, Pinna 0101/0102); Vproc regulator (RT5738 if donut has it: check the
downstream DTS; it may have an MT6392 instead). Boot through Amazon LK + kaeru the way lidar does
(512-byte MediaTek header, first compatible `amzn,donut`-style match, `bootopt=` first on the command
line, kernel ending below BL31), U-Boot only if LK alone cannot boot it, and never written over LK.
Done when it reaches a shell over USB serial on the owner's Dot 3 with eMMC and the root filesystem, and
a reboot returns to today's kernel.

**B2. Dot 3 hardware:** MT7668 Wi-Fi (M0 module) and Bluetooth (`btmtksdio`, as A3); audio AFE/TDM
(port from Pinna 0106/0108 and lidar) with TLV320ADC3101 TDM (`set_tdm_slot` patch), TAS2770 amp with
Amazon's tuning taken from the unit at install (never shipped, like athena's), the `DL1_AWB_Record`
hardware echo reference; LEDs (IS31FL3236, merged + lidar's fix); buttons and the `gpio-privacy` mute;
TSL2572 (merged); thermal (no mt8516 entry upstream: small port); cpufreq. Same done-bar as A3.

**B3. Echo Input:** same kernel, its own DTS (no amp). Small after B2.

### Track C: MT8512 (`brownie`, owner 2026-12-10: we build it)

**C1. Research and boot.** No Linux support exists: write the SoC support from Amazon's 4.9 source for
the unit (clocks, pinctrl, power domains, timer, UART, MMC, watchdog, PMIC), using mainline U-Boot's
MT8512 dtsi and pinctrl as the base for the device tree, and the MT8516/MT8183 drivers as the pattern.
Boot through Amazon LK + kaeru as track B. Done when it reaches a shell on the owner's Dot 4 (USB pads;
tape over TM91, which carries 12 V) with the root filesystem, and a reboot returns to today's kernel.

**C2. Dot 4 hardware:** MT7663 Wi-Fi and Bluetooth (`mt7663s`, `btmtksdio`, athena's fixes), the
microphones (TLV320ADC5140, merged) with a path that does not need the HiFi DSP if the hardware allows,
else the DSP loader ported; TAS5805M amp (merged, tuning from the unit); LP5036 LEDs (merged); buttons
and mute on direct GPIOs; TSL2572; thermal. Same done-bar as A3. Starts after B2.

## How a worker runs a stage

- One stage per run, in its own worktree, from a prompt that names the stage and these rules.
- Workers write code, device trees, patches with headers and docs, and run only the commands we allow
  (build, `dtc`, `checkpatch.pl`, the repo's Python tests). No `git commit`, no network fetches beyond
  the pinned tarballs and the reference repositories above, no devices.
- Each run ends with `NOTES-<stage>.md`: what changed, every patch's origin and credit, what was
  checked, what is unproven, and the exact device-test steps.
- We build on the build host, review (two reviewers, as for any release), then the owner runs or OKs the device
  test. Nothing merges to main before its device test passes.

## Owner decisions (2026-12-10)

1. Base: 6.18 LTS for every board.
2. Order: Spot (track A) and Dot 3 (track B) first, in parallel; the Shows after.
3. Cameras are not optional: where no driver exists, we build it (A5).
4. Dot 5: its plan moves to 6.18.
5. Dot 4: we build its SoC support (track C).
