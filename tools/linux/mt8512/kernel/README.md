# Mainline Linux 6.18 for the Echo Dot 4th Gen (`brownie`, MediaTek MT8512)

Self-contained kernel build recipe for **Linux 6.18.56** on the **Amazon Echo Dot 4th Gen** (`brownie`, MediaTek MT8512, 2x Cortex-A53 @ 2.0 GHz, 512 MiB DRAM, 512 MiB SPI-NAND, MT6395 PMIC, MT7663S SDIO Wi-Fi/Bluetooth).

`build.sh` is **off-device only**: it builds `Image`, `mt8512-amazon-brownie.dtb` (plus `mt8512-amazon-brownie-rw.dtb` and `mt8512-amazon-brownie-ram-rw.dtb` when `UBI_RW=1` / `UBI_PROD=1`), `initramfs.cpio.xz`, `boot-brownie.fit`, `kernel.config`, `hardening-report-brownie.txt`, a clean GPL source tarball (`linux-6.18.56-techo5-mt8512-source.tar.xz`), and `SHA256SUMS`. Nothing in this directory flashes or touches a device.

## Provenance

- Upstream kernel: `linux-6.18.56.tar.xz` from `cdn.kernel.org` (`sha256` pinned in `tools/linux/mainline/base.sh`).
- MT8512 SoC clocks, reset controller, SCPSYS power domains, pinctrl/EINT, MT6395 PMIC regulator, MT8512 AFE PCM + `brownie` machine driver (`sound/soc/mediatek/mt8512/`), and device trees: ported to Linux 6.18 from Amazon's GPL 4.9 release for Echo Dot 4th Gen (`src/kernel/mediatek/4.9`, GPL-2.0).
- MT7663S SDIO Wi-Fi/Bluetooth, BL31 AArch64 SMP notification (`0xc2000200` here; the MT8519 uses `0x82000115`), MTU3 `mediatek,force-vbus`, `tlv320adcx140` / `tas5805m` codec updates, and TECHO5 UBI volume-table lock: shared with `tools/linux/mt8519/kernel/patches/` (`echo64` / `b0bs0n`, GPL-2.0, ported to Linux 6.18).
- MT7663 firmware in the bench initramfs (`mediatek/mt7663_n9_v3.bin`, `mediatek/mt7663pr2h.bin`, `LICENCE.mediatek`): `linux-firmware-20260916`.

## Hardware & Architecture Notes (`brownie`, MT8512)

1. **AArch64 boot & FIT memory map**:
   - Stock `uboot_a` runs in AArch64 EL2 (backed by 64-bit BL31 at `0x43000000` and OP-TEE at `0x43030000`), even though stock Fire OS ran an AArch32 4.9 `zImage`.
   - U-Boot stages the FIT at `0x41000000` (`FIT_STAGE`); `mkfit.py` packs a gzipped `arch="arm64"` `Image` with `load = 0x40200000`, `entry = 0x40200000`, FDT at `0x46000000`, and `xz` initramfs at `0x52000000`, checking the arm64 `Image` header effective `image_size` (offset 16, including `.bss`) against `0x41000000` (`0x40200000 + image_size <= 0x41000000`, 14 MiB ceiling) and `len(FIT) <= 0xC1C000` (`boot_a`/`boot_b` UBI volume size: 50 LEBs of `0x3E000` = 12,697,600 bytes).
   - Patch `0006` invokes `MTK_SIP_KERNEL_BOOT_AARCH64` (`0xc2000200`, `x4 = 1`) in `primary_entry` using scratch slots `0x444f0020..0x444f002f` inside `minirdump@444f0000` (`no-map`) so BL31 boots CPU1 in AArch64 via PSCI.
2. **SPI-NAND (512-byte ECC sectors), UBI (`vid_hdr_offset = 4096`), & RW DTB split**:
   - Unlike MT7986 (1024-byte sectors) and MT8519 (1024-byte sectors with 2048-byte sub-page writes), MT8512's v2 SNFI/NFI controller (`spi@11018000` + `ecc@11019000`) formats 4096+256 SPI-NAND pages as **8 sectors of 512 bytes** with `spare_size = 32` (`spare_idx = 4` at `NFI_SPARE_SIZE_LS_S` bit 16 -> `NFI_PAGEFMT = 0x00041806`), `fdm_size = 8`, `fdm_ecc_size = 1`, `bbm_swap = true`, and **12-bit BCH ECC per 512-byte sector** (patch `0009`), paired with the `ecc-mtk` `__ioread32_copy(..., DIV_ROUND_UP(len, 4))` heap-overflow fix (patch `0008`).
   - Stock `uboot_a` attaches `ubi0` with `ubi.mtd=ubi0,4096,20,0` (`vid_hdr_offset = 4096`, `max_beb_per1024 = 20`, no sub-page writes; LEB size = `262144 - 2*4096 = 253,952 = 0x3E000` bytes). `initramfs/t5-ubiattach.c` uses `vid_hdr_offset = 4096`, and `initramfs/t5-flash` bounds the config blob to one 253,952-byte LEB (`MAXLEN=253824`).
   - All 8 SPI-NAND partitions (`brhgptlk_0..3`, `reserve_0..2`, `ubi0`) are `read-only` in `mt8512-amazon-brownie.dtb` (`boot-brownie.fit`, `boot-brownie-flash.fit`) and end at `0x1fe00000` before the 2 MiB factory BBT tail (`0x1fe00000..0x20000000`), enforced by `check-dts.py`.
   - Because `CONFIG_CMDLINE_FORCE=y` ignores `/chosen/bootargs` and U-Boot RAM boots run with BL31/PSCI active (where `status = "disabled"` on a `cpu` node does not exclude it from arm64 `of_get_next_cpu_node()`), `boot-brownie-rw-RAM-ONLY.fit` and `boot-brownie-flash-rw-RAM-ONLY.fit` pack `mt8512-amazon-brownie-ram-rw.dtb` (`mt8512-amazon-brownie-rw.dts` + `/delete-node/ &cpu1` and `/delete-node/` on `cpu-map/cluster0/core1`) so `/sys/devices/system/cpu/online == "0"` satisfies `t5-ubiattach -DT5_UBI_RW`'s single-CPU RAM-boot guard. `boot-brownie-flash-prod.fit` (`-DT5_UBI_PROD`, live TECHO5 UBI lock self-tests) and `boot-brownie-techo5.fit` (`TECHO5=1`) pack the 2-CPU `mt8512-amazon-brownie-rw.dtb` so both CPUs `0-1` run in production.
3. **Clocks, SCPSYS power domains, I2C, pinctrl, and audio staging**:
   - `clk-mt8512` registers `apmixedsys` (`0x1000c000`), `topckgen` (`0x10000000`), `infrasys`/`infracfg` (`0x10001000`, including the 4-bank set/clear reset controller at `0x120..0x154`), and `mcucfg` (`0x10200000`) from root oscillators `"clk26m"` and `"clk32k"`.
   - `mtk-pm-domains` (`CONFIG_MTK_SCPSYS_PM_DOMAINS=y`, selecting `CONFIG_PM_GENERIC_DOMAINS=y`) drives `scpsys@10006000/power-controller` (`mt8512-pm-domains.h`); in `mt8512.dtsi`, non-hyphenated basic `clock-names` precede hyphenated subsystem `clock-names` (`"audafe-0"`, `"dsp-0"`, `"dsp-1"`).
   - I2C0 (`0x11007000`: TAS5805M `0x2c`, LP5036 `0x31`), I2C1 (`0x10019000`: MT6395 PMIC `0x62` with `GPIO_ACTIVE_HIGH` EINT on GPIO 62), and physical I2C2 (`0x1001e000`, pins 68/69 claimed directly by AP with HiFi4 DSP unstarted: TSL2572 `0x39`, TLV320ADC5140 `0x4c`) use `mediatek,mt8168-i2c` (v1 register map + `dma_sync = 1`, `CLK_INFRA_I2C{0,1,2}_AXI` `"main"` + `CLK_INFRA_AP_DMA` `"dma"`, no `imp_iic_wrap`).
   - `pio@1000b000` carries no hog `pinctrl-0`; `led_power` (GPIO 34) and `reset_adc` (GPIO 17) are `regulator-fixed` nodes with `regulator-boot-on` and `regulator-always-on`, and `tlv320adc5140@4c` omits `areg-supply` and sets `ti,gpio-config = <10 2>` (GPIO1 as 24.576 MHz MCLK input, matching stock `GPIO_CFG0 = 0xa2`).
   - `audio-controller@160000` (`afe`, plain 33-bit CPU physical DRAM DMA, 25 clocks including `syspll1_d4`, `audio_cg`, and `aud_26m_cg`) and `sound` (`mediatek,mt8512-brownie`, card `"mt-snd-card"`) expose stable ALSA PCM devices `DL2` on `hw:0,1` (`ETDM2_OUT` -> `TAS5805M`, 2ch 96 kHz 32-bit I2S) and `UL9` on `hw:0,9` (`ETDM1_IN` <- `TLV320ADC5140` 4ch 96 kHz 32-bit `dsp_b` `bck-inverse` + 2ch `VIRTUAL_DL_SRC` `O30`/`O31` <- `I40`/`I41` echo reference).

## The model with clock

One boot FIT carries both models. Each U-Boot asks for a configuration with its own board name: `brownie-mt8512-nand*` leads to `fdt-1`, `ganache-mt8512-nand*` to `fdt-2`. The kernel and the initramfs are the same. Patch 0033 adds the readout's driver with the stock kernel's sysfs names and format (`frame`, `brightness`), so `echod` finds it as it does on 4.9. It runs on one unit since 2026-12-24, from flash.

## Build

```sh
# Default read-only bench FIT (boot-brownie.fit):
tools/linux/mt8512/kernel/build.sh

# Full offline build including flash-mode, RAM-only RW, and UBI-locked prod FITs:
FLASH=1 UBI_RW=1 UBI_PROD=1 tools/linux/mt8512/kernel/build.sh
```

Default `WORK` is `~/techo5-mt8512-kbuild` (`OUT=$WORK/out`).

## Layout

- `build.sh` — reproducible offline build, config stickiness & no-module verification, initramfs `sh -n` & BusyBox applet smoke check, `check_hardening.py`, `check-dts.py`, `mkfit.py`, `boot_b` (`0xC1C000`) margin check, GPL source tarball, and `SHA256SUMS`.
- `mt8512.config` — MT8512/brownie built-in kernel fragment (`# CONFIG_MODULES is not set`, zero `=m`, `CONFIG_NETFILTER_XTABLES_COMPAT=y` for 32-bit armv7 `iptables-legacy`), merged over `arm64 allnoconfig` + `kernel/configs/hardening.config` + `tools/linux/mainline/hardening.config`.
- `hardening-baseline-brownie.json` — hardening baseline checked on every build by `tools/linux/mainline/check_hardening.py`.
- `mkfit.py` — FIT packer enforcing `0x40200000 + image_size <= 0x41000000` (`FIT_STAGE`) and `0xC1C000` `boot_b` FIT ceiling.
- `check-dts.py` — DTB/FIT safety gate (no `earlycon`, 8 partitions ending at `0x1fe00000` before the 2 MiB BBT tail, `read-only` on all partitions in default DTB and on all non-`ubi0` partitions in `--rw`).
- `dts/mt8512.dtsi`, `dts/mt8512-amazon-brownie.dts`, `dts/mt8512-amazon-brownie-rw.dts`, `dts/mt8512-amazon-brownie-ram-rw.dts` — MT8512 SoC and Echo Dot 4th Gen device trees (`-rw` keeps 2 CPUs for `UBI_PROD`/`TECHO5`; `-ram-rw` deletes `cpu@1` and `core1` for `*-RAM-ONLY.fit`).
- `dts/mt8512-amazon-ganache.dtsi`, `dts/mt8512-amazon-ganache{,-rw,-ram-rw}.dts` — the Echo Dot 4th Gen with clock (`ganache`): the brownie tree of the same name plus the four digit readout, an LP5036 at I2C0 `0x30` with its enable on GPIO 2 (the light ring is the one at `0x31`).
- `patches/0001-*.patch` .. `0036-*.patch` — numbered Linux 6.18.56 patch series.
- `initramfs/` — bench, flash-mode (`init-flash`, `t5-flash`, `t5-ubiattach.c` with `vid_hdr_offset = 4096`), and TECHO5 (`init-brownie`) initramfs scripts.

## Hardening Exceptions

`build.sh` merges `kernel/configs/hardening.config` and `tools/linux/mainline/hardening.config` over `arm64 allnoconfig`, disables loadable modules (`# CONFIG_MODULES is not set`), and checks the result against `hardening-baseline-brownie.json` and `tools/linux/mainline/upstream-hardening-6.18.config`. The six upstream hardening options that remain `n` on this GCC arm64 no-modules build are:

- `CONFIG_STRICT_MODULE_RWX`: depends on `CONFIG_MODULES`, which is disabled (`# CONFIG_MODULES is not set`) so every driver is compiled in under `CONFIG_STRICT_KERNEL_RWX=y` and no `.ko` can ever be loaded.
- `CONFIG_CFI`: kernel kCFI requires Clang (`CC_IS_CLANG`); this recipe cross-builds with `aarch64-linux-gnu-gcc` and keeps arm64 PAC + BTI (`CONFIG_ARM64_PTR_AUTH_KERNEL=y`, `CONFIG_ARM64_BTI_KERNEL=y`).
- `CONFIG_KSTACK_ERASE`: requires `GCC_PLUGINS` host plugin headers or Clang `sancov` stack-depth instrumentation; stack data lifetime is bounded by `CONFIG_INIT_STACK_ALL_ZERO=y`, `CONFIG_ZERO_CALL_USED_REGS=y`, and `CONFIG_RANDOMIZE_KSTACK_OFFSET_DEFAULT=y`.
- `CONFIG_RESET_ATTACK_MITIGATION`: UEFI MemoryOverwriteRequest mitigation (`depends on EFI`); Echo Dot 4th Gen boots FIT images directly from MediaTek U-Boot without UEFI.
- `CONFIG_EFI_DISABLE_PCI_DMA`: pre-IOMMU PCI DMA disable (`depends on EFI && PCI`); MT8512 has neither UEFI firmware nor a PCIe bus.
- `CONFIG_RANDOMIZE_MEMORY`: x86_64/s390/riscv Kconfig symbol not defined on arm64 (`CONFIG_RANDOMIZE_BASE=y` covers arm64 KASLR and linear-map randomization).

`CONFIG_BPF_SYSCALL` is also disabled (`required_disabled`) to eliminate unprivileged/privileged eBPF attack surface and save ~0.6 MiB in the `0xC1C000` `boot_b` slot.
