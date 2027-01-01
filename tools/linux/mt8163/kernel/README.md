# Mainline Linux kernel for MediaTek MT8163 (`rook` Echo Spot, `cronos` Echo Show 5 2nd gen & `checkers` Echo Show 5 1st gen)

Multi-board bring-up recipe for TECHO5's mainline kernel (`linux-6.18.56` LTS) on MediaTek MT8163 devices:

- **`BOARD=rook` (default, Stage A1 — Amazon Echo Spot 1st gen):** Core MT8163 SoC bring-up (4x Cortex-A53 SMP, clocks, pinctrl/EINT, SCPSYS power domains, TOPRGU watchdog, MTK TRNG, MT6323 PMIC via PWRAP, Silergy SYM827 Vproc buck, eMMC, dual MUSB + T-PHY), Broadcom BCM43569A2 USB1 Wi-Fi (`brcmfmac`, loading firmware and NVRAM from the unit's own vendor store), release-grade kernel hardening (**84 `PASS`, 3 `WAIVED`, 0 `FAIL`**), eMMC wear-protection enforcement, and a self-recovering one-shot `recovery`-slot trial initramfs.
- **`BOARD=cronos` (Stage A3 — Amazon Echo Show 5 2nd gen, first Show target):** Builds on the shared MT8163 SoC base with 11 concatenated board-revision DTBs (`proto`, `hvt`, `evt`, `dvt`, `dvt_3_1..3_3`, `pvt`, `pvt_4_1..4_3`), MT8163 MMSYS/M4U/SMI/GCE/DRM/DSI/MIPI-TX + `pwm-backlight` (`display-backlight`), `panel-sitronix-st7701` carrying all 10 Amazon ST7701S glass initialization tables (`cronos` 4 variants + `checkers` 6 variants, each pushed with its own true `ARRAY_SIZE` plus `#494` command-line diagnostic hooks), Goodix GT911 touch (`0x5d`), Solteam JSA1214 ambient light sensor (`0x44`), Mali-T720 `panfrost`, CPU DVFS + AUXADC thermal, `amazon_gating` (`gpio-privacy` + `amazon-gating` mute latch), Stage M0's hardened out-of-tree MT7668 SDIO Wi-Fi module (`mt76x8_wlan.ko`, `WPA3=1`, `-Werror`), and `btmtksdio` MT7668 Bluetooth fixes (**82 `PASS`, 4 `WAIVED`, 0 `FAIL`**). Audio (`mt8163-afe` + SPI FPGA mic + `max98396`/`tas5805m`) and camera (`ov02b10` via Stage A5 ISP) follow in later Show stages.

> **Trial safety warning (no opening cases, no persistent brick paths):**
> - **`boot` (`/dev/mmcblk0p9`) takes only the release image `boot-rook.img`, `boot-cronos.img` or `boot-checkers.img`, with the release init (`sysinit/init`, checked by `check-boot.py --system`), and only through that board's install tool** (the host-side 6.18 installer: verified 4.9 backup and rescue path first, the slot pair seeded, read back after the write). Never flash an empty-ramdisk release image, and never a trial or bench image (`boot-*-bench*.img`) to `boot` on `rook`; the cronos first-boot trial below is the only exception, and it restores the 4.9 image itself.
> - **Never write `boot-recovery` into `MISC` (`/dev/mmcblk0p8`)** to trigger a trial boot.
> - On **`rook`**, `boot-rook-bench.img` is written only to `recovery` (`/dev/mmcblk0p10`) and booted one-shot via `/usr/local/bin/rebootto recovery` (MT6323 RTC spare flag).
> - On **`cronos`**, stock LK's `recovery` slot only boots 32-bit kernels and amonet's LK has no `fastboot boot`, so a trial image has to be written into `boot` itself. `bench/init` turns that into a one-shot: it puts the verified backup of the original image back a few seconds into the first boot (restore first) and holds, never reboots, if that cannot be done. The whole procedure, its pre-tests and its residual risk are in `NOTES-FIRSTBOOT-CRONOS.md` at the top of this worktree; nothing is written without it.
> - **No image carries `earlycon`** (it faults on the MT6577 UART and stalled the Spot's second try); `check-boot.py` rejects it everywhere.

## Architecture, stock firmware, and radios

Both `rook` and `cronos` boot in **arm64** (`bootopt=64S3,32N2,64N2`) under the stock Amazon bootloader (`lk` + `kaeru`) and stock ARM Trusted Firmware BL31 (`tee1`), which are never modified. Userland (`echod` built with `GOARCH=arm GOARM=7`, Alpine armv7, and the trial initramfs's static busybox) runs under `CONFIG_COMPAT=y`, matching `athena` and `skylight`.

- **Stock BL31 (`tee1`) SMP & reboot compatibility:** Both board DTs override `&psci` to `compatible = "arm,psci"; method = "smc"; cpu_on = <0x84000003>;` and disable PSCI cpuidle (`# CONFIG_ARM_PSCI_CPUIDLE is not set` and `cpuidle.off=1`), keeping `mtk-wdt` as the system reset handler instead of PSCI v0.2's priority-129 reset notifier. For trees requesting SMC64, patch `0011` tries SMC64 `CPU_ON` (`0xc4000003`) first and falls back to SMC32 (`0x84000003`) when firmware returns `PSCI_RET_NOT_SUPPORTED` (`-EOPNOTSUPP`) and `cpuid`/`entry_point` fit in 32-bit registers.
- **`rook` — BCM43569A2 USB1 Wi-Fi (zero proprietary firmware shipped):** Echo Spot wires its Broadcom BCM43569A2 radio to internal host port `usb1` (`usb@11270000`, `dr_mode = "host"`) with GPIO 27 (`WL_REG_ON`) controlled by `rfkill-gpio` (`rfkill-usb-wlan`). Patch `0013` isolates `usb0` (peripheral) and `usb1` (host) OTG state in `drivers/usb/musb/mediatek.c`, and Patch `0014` extends `brcmfmac` USB to validate and assemble the 4 KiB-aligned TRX v1/v2 RDL download image in memory from the unit's split vendor files (`bcm43569a2-firmware.bin` + `bcm43569a2.nvm` on `/store/vendor/firmware`).
- **`cronos` — MT7668S SDIO Wi-Fi (`mt76x8_wlan.ko`) + `btmtksdio` Bluetooth (`mmc2`):**
  - `mt8163-amazon-cronos.dtsi` brings up `&mmc2` (`11250000`) at 200 MHz (`CLK_TOP_MSDCPLL_D2`, `sd-uhs-sdr104`, `cap-sdio-irq`, infracfg `hrst`), powered by GPIO 32 (`sdio_fixed_3v3`, 500 ms startup delay / 5 ms off-on delay), with **both** `mmc2_pins_default` (400 kHz enumeration) and `mmc2_pins_uhs` enabling `input-enable` + pull-ups on CMD/DAT0..3 and driving GPIO 28 (`WIFI_PWR`) `output-high`.
  - When `BOARD=cronos` and Amazon's unpacked GPL MT7668 source tree (`AMZSRC`) is present, `build.sh` automatically invokes Stage M0's `tools/linux/mainline/mt7668/build-modules.sh` (`MT76X8_WPA3=1`, `-Werror`, world-writable scan, symbol/vermagic/path-leak checks), producing `$OUT/modules-cronos.tar.gz` and embedding `mt76x8_wlan.ko` inside `boot-cronos-bench.img`.
  - **MT7668 `btmtksdio` fixes (Patch `0053`) & ROM patch requirement:** Patch `0053` bounds-checks WMT event headers via `skb_pull_data()` (accepting MT7668's 7-byte header-only `BTMTK_WMT_FUNC_CTRL` acks without over-reading `wmt_evt->status`), retries `BTMTK_WMT_SEMAPHORE` (`20 x 100 ms`) when `mt76x8_wlan` holds the chip patch semaphore, adds read-only (`0444`) `btmtksdio.late_register=<sec>` (not used by the first-boot trial images, where `btmtksdio` is a module that `bench/init` loads after Wi-Fi), restores LE `HCI_OP_READ_LOCAL_COMMANDS` bits in octets 25–28 on `0x7668`, and replays `0xfc1a` (`set_bdaddr`) across `btmtksdio_setup()` power cycles so `echod`'s factory BDADDR sticks. Because the 2025 vendor `mt7668_patch_e2_hdr.bin` crashes in firmware on `HCI_LE_Set_Scan_Enable` under `btmtksdio`, units running mainline `btmtksdio` must stage MediaTek's redistributable `mediatek/mt7668pr2h.bin` (`20181115103401a`, `linux-firmware`) in `/store/vendor/firmware/mediatek/` (`bench/init` automatically prefers `mt7668pr2h.bin` in its `/run/fw` overlay while setting `RegP2pIfAtProbe 0` in `/run/fw/wifi.cfg`).

## Bluetooth after Wi-Fi on the Show boards (`cronos`, `crown`, `checkers`)

- **Why:** the MT7668's Bluetooth function shares its SDIO card with Wi-Fi. `btmtksdio` built in registers and runs its setup about a second into the boot, before the out-of-tree `mt76x8_wlan.ko` has its firmware running, and a Bluetooth core up first stalled Wi-Fi TX (cronos trial 6, `Invalid bt type 0x80`). Bluetooth must come up after Wi-Fi.
- **Kernel:** `mt8163-show.config` (release and trial alike) sets `CONFIG_BT_MTKSDIO=m`; its select-only helper `CONFIG_BT_MTK` follows to `=m`. `build.sh` strips and stages `btmtk.ko` and `btmtksdio.ko` next to `mt76x8_wlan.ko` in `modules-<name>/lib/modules/<release>/extra/`. The release boot image ramdisk stays tiny and does not carry them; the TECHO5 rootfs ships them and loads them.
- **Order at runtime:** Wi-Fi up (`wlan0` associated, firmware running), then `insmod btmtk.ko`, then `insmod btmtksdio.ko`, then wait for `hci0`. The Amazon 2025 ROM patch (`mt7668_patch_e2_hdr.bin`) must be in the firmware search path first (`firmware_class.path`); patch `0066` sends its sysram3 part once per probe. Trial images do this in `bench/init` (`bt_load`); the release does it in the rootfs boot script (`t5_bt_up`).
- **Checks:** `check-boot.py` refuses any Show image, release or trial, whose IKCONFIG has `CONFIG_BT_MTKSDIO=y` or `CONFIG_BT_MTK=y`; `test_recipe.py` covers both the refusal and the module case.
- **`btmgmt` from PID 1:** bluez 5.86's `btmgmt` quits when its stdin ends, before the controller answers. PID 1 has no live stdin, so `bench/init` got "no answer" (trials 9 and 10) while SSH sessions worked. `bench/init`'s `bt_mgmt` helper holds a pipe open with `sleep` for the whole timeout, as the rootfs's `t5_btmgmt` does.

## Show 5 ST7701S multi-glass support, `#494` INX hooks, and mute latch (`cronos` & `checkers`)

- **All 10 Amazon ST7701S glass tables with true per-table `ARRAY_SIZE` (Patch `0051`):**
  - Stock LK identifies the installed 480x960 2-lane MIPI DSI panel on `/proc/cmdline` via `lcm=1-<driver_name>` and `nt35521_id=<vendor_id>`.
  - `amazon,cronos-st7701` carries all 4 `show5g2` ST7701S variants: `st_truly` (id `3`, 40 steps, non-continuous clock), `st_kd_inx` (id `4`, 38 steps, continuous clock), `st_kd_hsd` (id `5`, 42 steps, continuous clock), and board default `st_kd_boe` (id `2`, 45 steps, non-continuous clock). If LK reports a `gc9503np` panel (`gc9503np_wsvga_dsi_vdo_cronos_gc_kd_boe`), the driver logs an explicit `dev_warn` before falling back to `st_kd_boe` (separate GC9503NP driver work).
  - `amazon,checkers-st7701` carries all 6 `show5` ST7701S variants: `st_truly` (id `3`, 37 steps, non-continuous clock), board default `st_kd_ctp` (id `1`, 40 steps, continuous clock), `st_kd_inx` (id `4`, 38 steps, continuous clock), `st_kd_hsd` (id `5`, 42 steps, continuous clock), `st_protokd` (id `0`, 40 steps, continuous clock), and `st_inx` (id `2`, 38 steps, non-continuous clock). Every table uses its own `ARRAY_SIZE`, fixing Amazon's `checkers` bug where `protokd`, `kd_inx`, and `kd_hsd` were pushed with `sizeof(lcm_initialization_setting_kd_ctp)` (40 steps — truncating `kd_hsd`'s `0x29` Display On and over-reading `kd_inx` by 2 entries).
  - **`#494` command-line diagnostic hooks (`mode 0`, zero sysfs nodes):**
    - `panel_sitronix_st7701.inx_clk_mode=<0|1|2>` — `0` (default): use variant's vendor clock mode; `1`: force continuous HS DSI clock on INX variants; `2`: force non-continuous per-line LP clock (`MIPI_DSI_CLOCK_NON_CONTINUOUS`) on INX variants.
    - `panel_sitronix_st7701.inx_hsd_regs=<0|1>` — when `1` on an INX variant (`cronos_st_kd_inx`, `checkers_st_kd_inx`, `checkers_st_inx`), injects the HSD-only registers during `st7701_prepare` (`0xC6=0x21` after `0xC2` in Command2 BK0 `0x10`, `0xBB=0x00` after `0xB9` in Command2 BK1 `0x11`, and `0xC0=0x09` in BK1).
- **Hardware mute latch (`drivers/misc/amazon_gating.c`, Patch `0052`):**
  - Supports both `cronos` (`compatible = "amazon,gpio-privacy", "gpio-privacy"`, registering `/sys/devices/platform/gpio-privacy/{state,enable}` + input devices `gpio-privacy-button` `KEY_POWER` and `gpio-privacy-state` `SW_MUTE_DEVICE`) and `checkers`/`crown` (`compatible = "amazon,gating", "amazon-gating"`, registering `gating` `KEY_POWER` + `SW_MUTE_DEVICE` and preserving `checkers-0001..0003` invariants including `gating_hw_state()`, SRCU notifier callbacks, short-press unlatch catch-up when muted, and no kernel auto-latch on `< 500 ms` taps when unmuted so `echod` controls engagement).
  - Uses modern `gpiod` consumer APIs exclusively, `DEVICE_ATTR_RO(state)` (`0444`), and `DEVICE_ATTR_WO(enable)` (`0200`) with zero world-writable sysfs attributes.

## Upstream source

- Kernel tarball: `https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-6.18.56.tar.xz`
- SHA-256: `4633bbda2ab95eaf2a7af4041236451d6759c72e6946265531af4b3aacefbf89`

## Building and verification

Requires `aarch64-linux-gnu-gcc` (or `clang` + `lld` 21.1.8 when `LLVM=1`), standard Linux kernel build tools (`make`, `gcc`, `bison`, `flex`, `bc`, `perl`, `patch`, `xz`, `cpio` 2.13+, `gzip`, `dtc`, `libssl-dev`, `libelf-dev`), and Python 3.

```bash
# Stage A1 Echo Spot (rook): release boot image + hardening report + GPL source tarball + rebuild check
tools/linux/mt8163/kernel/build.sh
LLVM=1 BENCH=1 tools/linux/mt8163/kernel/build.sh

# Stage A3 Echo Show 5 2nd gen (cronos): 11-DTB boot image + bench image + mt76x8_wlan.ko + rebuild check
BOARD=cronos BENCH=1 AMZSRC=/path/to/unpacked/show5g2/p tools/linux/mt8163/kernel/build.sh
BOARD=cronos LLVM=1 BENCH=1 AMZSRC=/path/to/unpacked/show5g2/p tools/linux/mt8163/kernel/build.sh

# Standalone rebuild from the generated GPL source tarball alone (compares SHA-256 hashes)
BOARD=cronos tools/linux/mt8163/kernel/rebuild-from-source.sh \
    ~/techo5-mt8163-cronos-kbuild/out/linux-6.18.56-techo5-mt8163-source.tar.xz \
    ~/techo5-mt8163-cronos-kbuild/out

# Fast offline recipe, patch, DTS, Kconfig, trial-init, and hardening-regression test suites
python3 tools/linux/mt8163/kernel/test_recipe.py --ktree <path-to-linux-6.18.56>
python3 -B tools/test_mainline_a3.py -v
```

Environment variables for `build.sh`:

- `BOARD` — target MT8163 board: `rook` (default) or `cronos`
- `WORK` — build/cache directory (default `~/techo5-mt8163-kbuild` for `rook`, `~/techo5-mt8163-cronos-kbuild` for `cronos`)
- `OUT` — output directory (default `$WORK/out`)
- `KTREE` — reuse an unpacked vanilla `linux-6.18.56` tree in place (patching is idempotent via `.techo5-patches-stamp`)
- `JOBS` — parallel `make` jobs (default `nproc`)
- `BENCH` — `0`/empty (default) or `1` (also pack `boot-$BOARD-bench.img` with `bench/init-rook` on the Spot or `bench/init` on Show boards, `BUSYBOX`, and `mt76x8_wlan.ko` on `cronos`). On Show boards the bench image is a first-boot trial image: its own kernel (`mt8163-trial-show.config`, no sound core), its own `mt76x8_wlan.ko`, `cpufreq.off=1`, and trial DTBs with the eMMC capped at 52 MHz high speed (`pack.py --trial-dt`)
- `BUSYBOX` — static busybox binary for `BENCH=1` (default `inputs/busybox.static`, Alpine armv7)
- `AMZSRC` — optional unpacked Amazon `p/` GPL tree for building `mt76x8_wlan.ko` + `modules-cronos.tar.gz` when `BOARD=cronos`
- `VERIFY_REBUILD` — when `1` (default), automatically runs `rebuild-from-source.sh` to verify that `linux-6.18.56-techo5-mt8163-source.tar.xz` alone rebuilds byte-identically
- `LLVM` — `0`/empty (default GCC build) or `1` (Clang + LLD 21.1.8 build merging `mt8163-llvm.config` and promoting `CONFIG_CFI` kCFI and `CONFIG_KSTACK_ERASE` from `WAIVED` to `PASS`: **86 `PASS`, 1 `WAIVED`** on `rook`; **84 `PASS`, 2 `WAIVED`** on `cronos`)
- `CROSS_COMPILE` — cross toolchain prefix (default `aarch64-linux-gnu-`)

Outputs in `$OUT` (all listed in `SHA256SUMS`):

- `boot-$BOARD.img` — release Android boot image v0 (no bench debug flags; on `rook` and `cronos` the release init ramdisk, validated by `check-boot.py --system`; on the other boards an empty ramdisk), validated by `check-boot.py`
- `boot-$BOARD-bench.img` (with `BENCH=1`) — one-shot trial boot image (`cpufreq.off=1 rdinit=/init watchdog.open_timeout=90 mtk_wdt.nowayout=1` on `rook`; on the Show boards a header command line of at most 150 characters (130 and 146 used), `pack.TRIAL_CMDLINE` + `panic=5 rdinit=/init cpufreq.off=1`, with the watchdog rules in `mt8163-trial-show.config` and embedded `mt76x8_wlan.ko`, `btmtk.ko` and `btmtksdio.ko`), validated by `check-boot.py --bench --board $BOARD` (with `--kernel-of boot-$BOARD.img` on `rook`, where the bench image shares the release kernel)
- `Image`, `Image.gz`, `mt8163-amazon-$BOARD.dtb` (five concatenated revision DTBs on `rook`; 11 concatenated revision DTBs on `cronos`), `Image.gz-dtb`, `kernel.config`
- `modules-cronos.tar.gz` (when `BOARD=cronos` and `AMZSRC` is provided) — deterministic archive containing `/lib/modules/6.18.56-mt8163-cronos/extra/cronos/mt76x8_wlan.ko` and its build manifest
- `hardening-report-$BOARD.txt` — deterministic per-board Kconfig hardening and eMMC protection report produced by `check-hardening.py` against `hardening-baseline-$BOARD.json`
- `linux-6.18.56-techo5-mt8163-source.tar.xz` — reproducible GPL source tarball, validated by `check-source.py` and `rebuild-from-source.sh`
- `SHA256SUMS`

## Boot layout and memory bounds (`rook` & `cronos`)

Android boot image header **version 0** (2048-byte pages, 16 MiB `boot` partition):

| Region | Address | Limit / Verified Footprint (`rook` / `cronos`) |
| --- | --- | --- |
| Kernel (`Image.gz` + appended DTB(s)) | `0x40080000` | Uncompressed `Image` footprint (including `.bss` `image_size` at header offset 16) must end below `0x43000000` (47.50 MiB max). `cronos` GCC: `Image` `25,868,800` B (`image_size` `26,542,080` B, **22.19 MiB headroom**); `cronos` `LLVM=1` (with kCFI + `KSTACK_ERASE`): `Image` `24,912,384` B (`image_size` `25,559,040` B, **23.12 MiB headroom**); `rook` `LLVM=1`: `Image` `18,995,208` B (`image_size` `19,595,264` B, **28.81 MiB headroom**) |
| Stock BL31 (`tee1`) | `0x43000000` | `0x30000` bytes (`no-map` in board DTs) |
| Ramdisk (`initramfs`) | `0x44000000` | Must end below `0x44400000` (4.00 MiB max). Release ramdisks are `77` bytes (empty); `boot-rook-bench.img` ramdisk is `~641 KiB`; `boot-cronos-bench.img` ramdisk (with `busybox` + `mt76x8_wlan.ko`) is `1,316,466` bytes (**2.74 MiB headroom**) |
| LK `ram_console` + `ramoops` | `0x44400000` | `0x10000` `no-map` (`ram_console`) + `0xe0000` `ramoops@44410000` (matches 4.9 `pstore` layout) |
| Tags / DTB | `0x48000000` | Stock LK value |

`pack.py` and `check-boot.py` enforce the arm64 `image_size` vs BL31, `ramoops`, and 16 MiB partition limits (`boot-cronos.img` is `10,633,216` bytes; `boot-cronos-bench.img` is `11,948,032` bytes), split concatenated FDTs via `split_fdt_blobs()`, verify the exact stock LK `/version` set (`hvt`, `evt`, `dvt`, `pvt`, `proto` on `rook`; all 11 strings `proto`, `hvt`, `evt`, `dvt`, `dvt_3_1..3_3`, `pvt`, `pvt_4_1..4_3` without duplicates or trailing bytes on `cronos`), `/compatible`, and `/chosen/bootargs`, and require release ramdisks to be completely empty except the root directory.

## Kernel hardening and documented exceptions

`build.sh` starts from `arm64 defconfig` (clearing unused `=m` modules), merges Linux's `kernel/configs/hardening.config`, and merges `mt8163.config` (plus `mt8163-rook.config` for the Spot or `mt8163-show.config` when `BOARD=cronos`, built with `CONFIG_WERROR=y` and `CONFIG_UBSAN_TRAP=y`). `check-hardening.py`, `check-boot.py` (inspecting embedded `IKCONFIG`), and `check-source.py` (inspecting `techo5-mt8163.config` in the source tarball) fail the build on any regression against `hardening-baseline-rook.json` (**84 `PASS`, 3 `WAIVED`, 0 `FAIL`**) or `hardening-baseline-cronos.json` (**82 `PASS`, 4 `WAIVED`, 0 `FAIL`**).

Options waived or constrained by the toolchain, ABI, out-of-tree MT7668 module requirement, or stock boot chain:

| Option | `rook` (GCC / `LLVM=1`) | `cronos` (GCC / `LLVM=1`) | Reason |
| --- | --- | --- | --- |
| `CONFIG_CFI` | `WAIVED` / **`PASS`** | `WAIVED` / **`PASS`** | Enabled (`CONFIG_CFI=y`, `# CONFIG_CFI_PERMISSIVE is not set`) under `LLVM=1` (Clang + LLD 21.1.8); waived only on GCC builds where `CC_IS_CLANG` is absent. |
| `CONFIG_KSTACK_ERASE` | `WAIVED` / **`PASS`** | `WAIVED` / **`PASS`** | Enabled (`CONFIG_KSTACK_ERASE=y`, `METRICS` and `RUNTIME_DISABLE` off) under `LLVM=1` via Clang stack-depth coverage; waived only on GCC builds without `GCC_PLUGINS`. |
| `CONFIG_COMPAT` | `WAIVED` | `WAIVED` | Required to execute TECHO5's 32-bit armv7 daemon (`GOARCH=arm GOARM=7`) and Alpine userland; `CONFIG_COMPAT_BRK` and `CONFIG_COMPAT_VDSO` remain disabled. |
| `CONFIG_MODULES` | `PASS` (off) | `WAIVED` (`=y`) | MediaTek MT7668 has no in-tree mainline Wi-Fi driver: Echo Shows must load Stage M0's out-of-tree `mt76x8_wlan.ko` after `/store` mounts and unload/reload it (`CONFIG_MODULE_UNLOAD=y`) when toggling `RegP2pIfAtProbe` for the sign-in hotspot; hardened with `CONFIG_STRICT_MODULE_RWX=y`, `CONFIG_RANDOMIZE_MODULE_REGION_FULL=y`, `CONFIG_MODPROBE_PATH=""`, and `MODULE_FORCE_LOAD`/`UNLOAD` disabled. |
| `CONFIG_RANDOMIZE_BASE` | `PASS` (`=y`) | `PASS` (`=y`) | Compiled in, though stock Amazon LK does not populate `/chosen/kaslr-seed` on ARMv8.0 Cortex-A53. |

## Patch stack and credits

Patch numbers are coordinated across all MT8163 mainline lanes so merge trees have zero collisions (`0001..0015` Stage A1 base, `0016..0022` reserved for Stage A5 camera ISP, `0023..0032` shared MT8163 SoC + peripheral drivers, `0033..0049` reserved for Stage A2 `rook`, `0050..0054` Stage A3 Show-specific drivers and `cronos` DTBs):

| Patch | Summary | Author / Credit | Origin |
| --- | --- | --- | --- |
| `0001`..`0010` | MT8163 main clocks/resets, `MUX_UPD`, `MUX_DIV_GATE_FLAGS`, `apmixedsys`/`infracfg`/`topckgen`, TOPRGU `mtk_wdt`, `pinctrl-mt8163`, `mtk-pmic-wrap`, `phy-mtk-tphy` v1 mode fix, SCPSYS power domains, Silergy SYM827 (`fan53555`) | Ben Grisdale, Arseniy Velikanov, James Liao, Hongzhou.Yang, Yingjoe Chen (MediaTek) | `bengris32/linux-mtk` (`mt8163/7.0`) |
| `0011`..`0015` | PSCI v0.1 SMC32 `CPU_ON` fallback, `rook` DTB `Makefile`, dual-MUSB OTG isolation, BCM43569 split TRX/NVRAM `brcmfmac` USB loader, compile-time `kptr_restrict=2` | HuskerMinion | TECHO5 Stage A1 |
| `0023` | MT8163 M4U LARB port, GCE CMDQ, MMSYS reset, and `audsys`/`imgsys`/`mfgcfg`/`mmsys`/`vdecsys`/`vencsys` clock binding headers (`mt8163-larb-port.h` and `mediatek,mt8163-imgsys.h` unified with Stage A5) | Ben Grisdale, MediaTek | `bengris32/linux-mtk` (`9f74e5475f08`, `37bf200f9fb1`, `6743e31bfb85`, `ddca17d8a40d`), MediaTek 3.18 |
| `0024` | `iommu/mtk_iommu`: MT8163 M4U support (`mt8163_data`) | Ben Grisdale | `bengris32/linux-mtk` (`38d97fdc39d4`) |
| `0025` | `memory/mtk-smi`: MT8163 SMI common and LARB0..3 support | Ben Grisdale | `bengris32/linux-mtk` (`11c566ef8c0b`) |
| `0026` | `clk/mediatek`: MT8163 `audsys`, `imgsys`, `mfgcfg`, `mmsys`, `vdecsys`, `vencsys` clock drivers | Ben Grisdale, James Liao (MediaTek) | `bengris32/linux-mtk` (`6c2be933174a`, `93f9d60a2dae`) |
| `0027` | `cpufreq/mediatek`: MT8163 single-rail Vproc DVFS support | Ben Grisdale | `bengris32/linux-mtk` (`e9f16b2c0083`) |
| `0028` | `thermal/mediatek/auxadc_thermal`: MT8163 3-sensor/3-bank AUXADC thermal support | Ben Grisdale | `bengris32/linux-mtk` (`7ab052060230`, `19a5acf4d1ef`) |
| `0029` | `soc/mediatek`: MT8163 MMSYS routing/reset tables (fixing `rst_tb` assignment for `MT8163_MMSYS_RST_DSI` bit 24) and DISP_MUTEX support | Ben Grisdale | `bengris32/linux-mtk` (`93f9d60a2dae`, `c29aeb2a55f1`) |
| `0030` | `phy/mediatek/mipi-dsi`: MT8163 MIPI TX D-PHY PLL prepare and optional reset | Ben Grisdale | `bengris32/linux-mtk` (`4ad4a80ab5f3`, `13890c0f0c3d`) |
| `0031` | `drm/mediatek`: MT8163 primary display pipeline, 9-bit `DISP_GAMMA`, `DISP_MUTEX`, and `mtk_dsi` (`RACK_BYPASS`, `no_vm_done_irq`, command-mode poweron) | Ben Grisdale | `bengris32/linux-mtk` (`93f9d60a2dae`, `4a40f31f0906`, `dd5da01ad40d`, `5285bf92a4bf`, `c29aeb2a55f1`) |
| `0032` | `Input: goodix`: preserve DT `touchscreen-size-x`/`y` when config fallback triggers | Ben Grisdale | `bengris32/linux-mtk` (`e8e8b606d3dd`) |
| `0050` | `iio/light/jsa1212`: Solteam JSA1214 ALS support (chip ID `0x21`, optional `vdd` supply, clean 6.18 PM clientdata) | Jack Matthews | `bengris32/linux-mtk` (`fa9c9092b2b7`, `e61dcfcc14b2`, `d029d25f9492`) |
| `0051` | `drm/panel: sitronix-st7701`: Amazon Echo Show 5 (`cronos` 4 variants + `checkers` 6 variants) multi-glass raw init sequences with true `ARRAY_SIZE` + `#494` `inx_clk_mode`/`inx_hsd_regs` diagnostics | HuskerMinion (init sequences & timings from MediaTek Inc. and Amazon.com, Inc. GPL LCM drivers) | Amazon `show5g2` & `show5` GPL kernel LCM drivers |
| `0052` | `misc: amazon_gating`: hardened Silego hardware mute-latch driver for `gpio-privacy` (`cronos`) and `amazon-gating` (`checkers`/`crown`, `checkers-0001..0003` semantics) | HuskerMinion (derived from Amazon.com, Inc. GPL `gpio_privacy.c` and `gating.c`) | Amazon `show5g2` & `show5` GPL kernel drivers |
| `0053` | `Bluetooth: btmtksdio`: MT7668 (`037a:7668`) WMT event bounds check, header-only `FUNC_CTRL` ack, `WMT_SEMAPHORE` retry, `late_register`, LE octets 25–28 commands, and `0xfc1a` BDADDR persistence | HuskerMinion (credits: Ryan Brue / `lidar-mainline` and Simon Elsbrock / `Pinna` for MT7668 WMT/LE investigation) | TECHO5 Stage A3 + Stage M0 `athena` `btmtksdio` fixes |
| `0054` | `arch/arm64/boot/dts/mediatek/Makefile`: build all 11 `mt8163-amazon-cronos*.dtb` board-revision targets | HuskerMinion | TECHO5 Stage A3 |

### Spot trial 12

Only `BOARD=rook` applies patches `0110` through `0118`. They add the revision targets, BCM43569 USB download checks, Bluetooth startup timing and address handling, UART diagnostics and a one-time TMP103 bus scan on probe failure. Patch `0100` already provides the 1968 RTC year base.

For `BENCH=1`, set `FPGA_FW_FILE` to the local Spot GPL tree's `firmware/i2s_to_spi_6ch_v183.bin`. The build checks its SHA-256 and copies it only into the Spot trial ramdisk. Keep that image local. Wi-Fi and Bluetooth firmware come from the unit's vendor store.

The trial keeps userdata read-only without journal replay, disables CPU frequency scaling and removes the RTC device nodes. Its report stays in RAM. The optional `/run/try12-checks` script checks the PMIC mute button, input devices, microphone levels and Bluetooth discovery. Only `DIAG=1` adds a screen diagnostic image with root-only debugfs and a separate `hardening-baseline-diag.json`. The normal bench image shares the release kernel.

Device trees in `dts/`:

- `dts/mt8163.dtsi` — Shared MT8163 SoC base assembled from `bengris32/linux-mtk` (`mt8163/7.0`), including CPU/GPU OPP tables, AUXADC + `cpu_thermal`, EFUSE, M4U IOMMU, SMI common + LARB0..3, GCE CMDQ, MMSYS + display pipeline + DSI + `mipi_tx0` + `pwm0`, `mfgcfg` + Mali-T720 `gpu@13040000` (disabled by default), `audiosys`, `imgsys`, `vdecsys`, `vencsys`, `spi@1100a000`, `rng@1020f000`, and `mmc2` `hrst`.
- `dts/mt6323.dtsi` — MT6323 PMIC DTSI by John Crispin and Sean Wang (MediaTek), via `bengris32/linux-mtk` (`4dc8df6c39a2`).
- `dts/mt8163-amazon-rook.dtsi` — shared Spot wiring. The unsuffixed DTS is retail HVT. The EVT tree swaps the volume GPIOs. Each revision supplies its own LK version.
- `dts/mt8163-amazon-cronos.dtsi` and `dts/mt8163-amazon-cronos{,-proto,-hvt,-evt,-dvt,-v3.1,-v3.2,-v3.3,-v4.1,-v4.2,-v4.3}.dts` — Echo Show 5 2nd gen (`cronos`) common board DTSI and all 11 LK `/version` revision DTs adapted from `bengris32/linux-mtk` (Ben Grisdale and Jack Matthews) and Amazon's `show5g2` GPL kernel (`proto` overrides `gpio-privacy` `button_event` to `GPIO_ACTIVE_HIGH`; `hvt`/`evt`/`dvt`/`pvt` use `GPIO_ACTIVE_LOW`, matching `cronos_proto.dts` and `cronos_hvt.dts`).

## License

- Kernel patches (`patches/*.patch`): GPL-2.0-only (matching the upstream Linux files they modify; DT binding headers keep their upstream dual SPDX headers).
- Device trees (`dts/*.dts`, `dts/*.dtsi`): `GPL-2.0-only OR MIT` (or `GPL-2.0` for `mt6323.dtsi`).
- Build, packing, hardening-check, source-rebuild, trial-init, and verification scripts (`build.sh`, `rebuild-from-source.sh`, `bench/init`, `pack.py`, `check-hardening.py`, `check-boot.py`, `check-source.py`, `test_recipe.py`): MIT.

## Full system on cronos (Linux 6.18): release init, system trial, FPGA program, rootfs

- **Release init** (`sysinit/init`, with `sysinit/sysinit-lib.sh`): `BOARD=cronos build.sh` packs it as the release ramdisk (busybox, init, the library, `/board`); `check-boot.py --system` checks it (only those entries, release command line, no debug shell, serial login, listener or key in the scripts). It boots `/store/slots/618` after checking the slot against this kernel (`etc/techo5/kernel-release`, `T5_ROOTFS_KEY=arm-cronos618`, the Wi-Fi module and `modules.dep`), with the store and userdata read-only until the mic FPGA program has been verified and copied to `/run/fw` (the `firmware_class` path), then hands the watchdog to busybox and `switch_root`s. Wi-Fi (`mt76x8_wlan.ko`) and Bluetooth (`btmtk.ko`, `btmtksdio.ko`, only after `wlan0`) are loaded by the rootfs's `boot.sh` from the slot's module tree. It writes nothing to the eMMC and does not restore a boot slot: use it only where a 4.9 backup protects the slot: the system trial below, or the persistent install, whose host-side install tool keeps the 4.9 image and writes `boot` (never by hand).
- **System trial** (`BENCH=1 SYSTEM=1 BOARD=cronos build.sh`, `boot-cronos-bench-system.img`): the trial image whose ramdisk also has `/system-mode` and the library. After restore-first (the boot slot is back on 4.9 before anything else) `bench/init` stays PID 1 as the supervisor and runs the full system from the third slot in a chroot: same heartbeat watchdog, 600 second window, `/run/stay`, `/run/trial-exit` and non-returning exit. Userdata is handed to `boot.sh` read-write, so unlike the plain trial this one writes to it.
- **Mic FPGA program** (Amazon's, never shipped): `extract_fpga.py BOOT.img OUT_DIR` cuts it out of the unit's own 4.9 boot image backup against a pinned SHA-256 and length and refuses anything else; `install-fpga-fw.sh FILE` (on the unit, while it still boots 4.9, before any write to the boot slot) verifies it again and stores it in `/data/techo5-linux/fw/`.
- **Rootfs** (`../../cronos618/`): `build-rootfs.sh` with `MODULES_TGZ` = `rootfs-modules-cronos.tar.gz` (written by `build.sh`: the Wi-Fi module and the two Bluetooth modules). Separate update key `arm-cronos618` and board `cronos618`; the 4.9 Shows' build is unchanged.
- Tests: `test_sysinit.py` (also run by `test_recipe.py`), `tools/test_cronos618_rootfs.py`.

## Between 4.9 and 6.18 on the 2nd gen Show 5 (`techo5 tools kernel restore`)

Both ways are one command on the unit (SSH, or the USB shell). Each writes the other kernel into the boot partition, then restarts. Neither touches slots `a`/`b` (4.9) or `618`/`618b` (6.18), so the unit keeps both systems and their settings.

- **Back to 4.9: `techo5 tools kernel restore --to-4.9`** (run on 6.18). It writes the 4.9 boot image kept at the first switch-over (`way-back-4.9.img`) and boots 4.9 on its own slots. It also leaves a mark, `chose-4.9`, in `/data/techo5-linux/kernel/`: while that mark is there, nothing writes a 6.18 kernel again (not an update, not `kernel stage`), and no new 6.18 slot is installed. `techo5 tools kernel status` says "4.9 chosen by the owner". The 6.18 kernel is put on the failed-kernel list only if it was still on trial; one that had settled is not marked bad, since nothing was wrong with it.
- **Forward to 6.18: `techo5 tools kernel restore --to-6.18`** (run on 4.9, from slot `a` or `b`). It refuses, and changes nothing, unless all of this holds: the unit is a Show 5 2nd gen running 4.9 with no slot switch pending; no kernel trial is running or failed; the boot partition holds the known 4.9 image; a 6.18 slot (`618` or `618b`) is on the store whole, marked good by `slotctl` (it committed on 6.18 before), with its `boot-cronos.img` matching its sha256; and the mic FPGA program is stored in `/data/techo5-linux/fw/` (if it is not, run the 6.18 installer, which stores it). Then it keeps the running 4.9 image, makes that slot the 6.18 init's next one (`slotctl use618`, which writes `active618` only), removes `chose-4.9` and that kernel's failed-kernel entry, and writes the 6.18 kernel on trial for 3 boots. If it does not settle, the 4.9 kernel is put back by itself, the 6.18 kernel is marked failed, and 4.9 boots the slot it came from. Power cut at any point: the unit boots 4.9 or the 6.18 kernel on trial, and the command can be run again.
- The two flags exclude each other. On 6.18 the other way back is still the button plus micro-USB rescue, and "reboot to recovery" is a plain reboot there.

## Full system on rook (Linux 6.18): the same release init

- **Release init**: `BOARD=rook build.sh` packs the same `sysinit/init` and `sysinit/sysinit-lib.sh` as the release ramdisk, with `/board` = `rook`; `check-boot.py --system --board rook` checks it with the same rules. The init takes `rook` from `/board` only when the device tree says `amazon,rook`; the library then uses the Spot's FPGA pin (`i2s_to_spi_6ch_v183.bin`), key `arm-rook618`, no module checks (the kernel has none) and the BCM43569A2 firmware view, and the init calls `sl_rook_radios` (sysfs only) after the firmware view so the built-in `brcmfmac` and `hci_bcm` find their files. It still writes nothing to the eMMC.
- **Rootfs** (`../../rook618/`): `build-rootfs.sh` with `KERNEL_ID_TGZ` = `rootfs-kernelid-rook.tar.gz` and `KERNEL_IMAGE` = `boot-rook.img` of the same build (`deploy-rootfs.sh` checks the build ids match and that the image passes `check-boot.py --system --board rook`). `device.conf` sets `KERNEL_SLOT_PAIR=1` and `KERNEL_UPDATE=1` as on `cronos618`.
- **`boot` (p9)**: only this release image, only through the Spot's 6.18 install tool, with TWRP in `recovery` (p10) and the unit's own 4.9 `boot` backup as the way back. A unit that never reaches userspace cannot use `rebootto`: hold Volume Up at power-in for TWRP (or Volume Down alone for fastboot) and write the 4.9 backup to `boot`. Both ways are proven on the unit before its p9 is ever written. Trial and bench images stay in `recovery`.
- **No reboot into recovery from 6.18**: `rebootto recovery` and `rebootto bootloader` do not reach TWRP or fastboot on 6.18. The 6.18 device trees (`rook` and `cronos`) have no reboot-mode node, so the request ends in a plain reboot. The ways back from 6.18 are `techo5 tools kernel restore --to-4.9` on a unit that runs (it puts the unit's own 4.9 `boot` backup back and marks the 6.18 kernel bad), and on a unit that does not start, the button and micro-USB rescue above. Both were tested on a Spot before release.
