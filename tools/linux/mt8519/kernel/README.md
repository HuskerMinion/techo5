# Echo Pop 1st gen (churro, MT8519) mainline kernel, stage 1: RAM-boot only

Linux 6.18.56 for the Amazon Echo Pop (board `churro`, MediaTek MT8519, arm64, SPI-NAND + UBI,
MT7663 SDIO Wi-Fi/Bluetooth, TAS5805M amplifier, ES7243L/TLV320ADC5120 microphone ADCs, AW21018 LEDs,
CPLD buttons). This stage builds a kernel, device tree, bench initramfs and a U-Boot boot FIT that
can be RAM-booted over USB. It writes nothing: **nothing in this recipe touches a device or flash.**

```
python3 tools/linux/mt8519/kernel/test_recipe.py # the patches, checked without a build
tools/linux/mt8519/kernel/build.sh              # Image, DTB, initramfs, boot-churro.fit, source tarball
UBI_RW=1 tools/linux/mt8519/kernel/build.sh     # also the -rw device tree and boot-churro-rw.fit
```

Outputs (in `$OUT`, default `~/techo5-mt8519-kbuild/out`): `Image`, `mt8519-amazon-churro.dtb`,
`initramfs.cpio.xz`, `boot-churro.fit`, `kernel.config`, `hardening-report-churro.txt`,
`linux-6.18.56-techo5-mt8519-source.tar.xz`, `SHA256SUMS`.

## What is in it

- `patches/`: the 6.18 series. Patches `0001`..`0024` come from echo64 (b0bs0n,
  https://github.com/b0bs0n/echo64, GPL-2.0, Linux 6.12.120 reference port), forward-ported to 6.18
  (each notes its origin in its commit message); `0025`..`0028` are TECHO5 additions (UBI volume-table
  lock, btmtksdio public address retention, ecc-mtk `__ioread32_copy` word-count fix, and the
  plane bit sent once on Macronix two-plane flash; the last has not run on a unit with such a chip). `0001` adds the drop-in drivers (clock, pinctrl, power-domain
  table, CPLD GPIO, LEDs, PMIC regulator, MT8519 audio, codecs). The rest are small changes to
  mtu3, infracfg, pmdomain, i2c, mmc, snfi (+ sub-page writes), ecc-mtk, thermal, pwm, mt76 (MT7663),
  btmtksdio, pwrseq, tlv320adcx140, tas5805m, ubi, the Macronix flash table and the arm64 BL31 SIP call.
- `dts/`: the churro device tree (echo64's, changed: no earlycon, `ubi0` read-only).
- `mt8519.config`: arm64 `allnoconfig` + upstream `hardening.config` + the shared TECHO5
  `tools/linux/mainline/hardening.config` + this fragment. `allnoconfig` (not `defconfig`) keeps the
  uncompressed Image under the 14 MiB window below. No modules are built.
- `initramfs/init`: bench init: prints `uname -a`, `/proc/mtd` with flags, UBI state, network and
  Bluetooth interfaces, Wi-Fi driver messages and thermal zones, serves a shell on the UART console
  and on the USB gadget serial port (`ttyGS0`). It never attaches UBI. No Wi-Fi credentials, keys,
  MACs or serials are in the image; the MT7663 firmware (linux-firmware, MediaTek license) is
  separate files in `/lib/firmware/mediatek`.
- `mkfit.py`: our own FIT packer (FIT source with SHA-256 hashes, compiled with `dtc`; no `mkimage`).
- `check-dts.py`: the safety checks below.

## Boot FIT facts (from the reference flasher and the stock U-Boot)

- boot_a slot limit 0xD0B000 bytes; `mkfit.py` and `check-dts.py --fit` enforce it.
- Load addresses: kernel 0x40200000, device tree 0x46000000, ramdisk 0x52000000. U-Boot stages
  the FIT itself at 0x41000000, so the kernel's uncompressed size (incl. BSS) must end below it:
  `mkfit.py` refuses an Image whose header says otherwise (window 0xE00000, about 14 MiB). Read the
  Image header's `image_size` for the current span (build log prints it).
- Configuration names: `conf-1` and `churro-<hwrev>[-recovery]` for proto, hvt, hvt-doe1, hvt-doe2,
  evt, evt-1.1, dvt, dvt-doe, pvt, pvt-doe; default `churro-pvt`.
- The echo64 flasher accepts the FIT only if the device tree's root `compatible` contains
  `amazon,churro`, `/chosen/echo64,install-mode` is `<0>`, `/images/fdt-1/hash-1` (sha256) matches,
  and the FIT is within the slot. All are checked here.

## Device tree safety checks (`check-dts.py`, run by build.sh; a failure stops the build)

The tree is read node by node with `fdtget`, not by matching text.

1. Root compatible contains `amazon,churro`.
2. Exactly one `spi-nand` node; its only child is `partitions`, with compatible exactly
   `fixed-partitions` and `#address-cells` = `#size-cells` = 1. Anything else makes Linux's ofpart
   parser decline, and the whole chip then shows up as one writable mtd0.
3. No partition child has a `compatible` property (`linux,ubi` would make the kernel attach UBI by itself), and
   `#address-cells`, `#size-cells` and every `reg` are whole 32-bit cells (raw length a multiple of 4).
   Every child of `partitions` counts, whatever its node name, and the list equals the stock layout
   exactly (label, offset and size): `brhgptlk_0`
   0x0/0x40000, `reserve_0` 0x40000/0xC0000, `brhgptlk_1` 0x100000/0x40000, `reserve_1`
   0x140000/0xC0000, `brhgptlk_2` 0x200000/0x40000, `reserve_2` 0x240000/0xC0000, `brhgptlk_3`
   0x300000/0x40000 (mtd0..mtd6), `ubi0` 0x340000/0x1FAC0000 (mtd7).
4. No overlap, and no partition ends past 0x1FE00000, the start of the 2 MiB factory bad-block
   table tail (the chip is 0x20000000 bytes).
5. mtd0..mtd6 carry `read-only`, in every device tree.
6. `ubi0` carries `read-only` in `mt8519-amazon-churro.dtb` (the default). Only the explicit
   `mt8519-amazon-churro-rw.dtb` (build with `UBI_RW=1`, checked with `--rw`) drops it.
7. `/chosen` has exactly `stdout-path`, `bootargs` and `echo64,install-mode`; `bootargs` has no
   `earlycon` (the UART earlycon is not confirmed safe on this SoC); `echo64,install-mode` is a 32-bit 0.
8. `/reserved-memory` has an empty `ranges`, `#address-cells`/`#size-cells` equal to the root's (2/2) and
   no status other than `okay`; one of its children (also not disabled) has `no-map` and covers
   0x444f0020..0x444f002f, the scratch slots patch 0007 uses.
9. For a FIT: it is in the slot limit; `/images` holds exactly `kernel-1`, `fdt-1` and `ramdisk-1`;
   every configuration uses those three; `fdt-1`'s hash-1 is sha256 and matches; the embedded device
   tree passes 1 to 8.

The kernel side matters as much: `CONFIG_MTD_OF_PARTS=y` (mt8519.config; build.sh checks every line
of the fragment stuck). Without it the partitions above are ignored. The bench init prints
`MTD CHECK: PASS` only when the running kernel shows exactly 8 partitions, every flags read succeeded and none is writeable.

## RAM boot (bench)

Boot the FIT with the echo64 flasher's `ramboot` command (`echo64 ramboot --board churro
boot-churro.fit`), which sends the FIT unchanged. `ramboot` skips echo64's own FIT validator (`e64_validate_boot_fit`), so `check-dts.py --fit` (run by build.sh) is what covers it. Do not use `rescue <fit>`: it rewrites the FIT for
install mode and then types echo64's own agent script into our shell. Send `boot-churro.fit`, never the
`-rw` one, and look for `MTD CHECK: PASS` before anything else.

A later stage turns writes on by using `boot-churro-rw.fit` (the `-rw` device tree): it removes
only `ubi0`'s `read-only`. The kernel also needs UBI attached (`ubi.mtd=ubi0`, or a userspace with
`ubiattach`; the bench busybox has none), which this stage never does.

## SSH over Wi-Fi (bench-net), alongside the USB serial shell

The initramfs also holds static aarch64 `dropbear`, `dropbearkey` and `wpa_supplicant`
(`bench-net/build-bench-net.sh`, run by build.sh in an arm64 Alpine container; sources and licenses in
`initramfs/SOURCES`) and the script `/bin/bench-net`. Nothing starts by itself; the USB shell stays
the primary path. There is no key, host key, Wi-Fi name or password in the image. From the USB shell:

```
umask 077
mkdir -p /run/bench
cat > /run/bench/wpa.conf          # network={ ssid="..." psk="..." }  (WPA2-PSK; no WPA3-SAE in this build); Ctrl-D ends (quoted passphrases work)
cat > /run/bench/authorized_keys   # the public key line; end with Ctrl-D
bench-net                          # prints the new host key fingerprint, then "SSH ready: ssh root@<ip>"
bench-net stop                     # stops the daemons and any SSH sessions, removes the keys, link down;
                                   # prints "stop incomplete" and exits nonzero if any step failed
```

`/run/bench/wpa.log` can contain the Wi-Fi passphrase (wpa_supplicant puts a wrongly sized one into its
error text), so `bench-net` never prints it: on a Wi-Fi failure it only says so. The log can look empty
while wpa_supplicant runs (its stdout is fully buffered; it flushes on exit). `bench-net stop` and every
failure path remove `/root/.ssh/authorized_keys` and the host key, so access ends when it is not running.

`bench-net` refuses to start unless both files exist and `authorized_keys` is not empty. The host key
is generated fresh in RAM at every start. Login is by public key only (password login is compiled out of dropbear).

`bench-net` also refuses to start if `sleep 1` does not advance `/proc/uptime` by 0.9 seconds, and the
bench init prints `TIME CHECK: PASS` or `FAIL` for the same test. The kernel needs `CONFIG_POSIX_TIMERS`
and `CONFIG_COMPAT_32BIT_TIME`: without them the 32-bit busybox `sleep` returns at once (ENOSYS from the
time32 calls), and every wait loop is a no-op. build.sh asserts both. A Ctrl-C during startup runs the
same cleanup as `stop`. Test overrides (`BENCH_DIR` and others) work only with `BENCH_TEST=1`.

## Flash mode (FLASH=1): the FIT for boot_b

`FLASH=1 tools/linux/mt8519/kernel/build.sh` also writes `initramfs-flash.cpio.xz` and
`boot-churro-flash.fit`. Same `Image` and the same read-only device tree as `boot-churro.fit`; only the
ramdisk differs: `/init` is `initramfs/init-flash`, which starts `/bin/t5-flash` in the background and
then runs the unchanged bench init (`/init.bench`), so the checks and the USB/UART shells stay.

`t5-flash` never writes NAND. `t5-ubiattach` (built here with the kernel's nolibc, a few KB) attaches
`ubi0` only if all 8 MTD partitions are read-only and checks `ro_mode` = 1 afterward. `t5-flash` then reads
a config blob from the UBI volume named in `/etc/t5-flash` (`T5CONF_VOL`, default `tee2`; `system_b`
possible), checks magic, length, sha256 and the member list (every `tar -tf` line must be exactly one of
`wpa.conf`, `authorized_keys`, `dropbear_ed25519_host_key`, `hostname`, at most once, with a matching
`tar -tvf` listing of plain files only: no links, directories, paths or rewritten names), unpacks it to
`/run/t5conf` (0700) and starts `bench-net`, restarting it when a daemon dies. `t5-flash` holds the hardware
watchdog (`mtk-wdt`, 31 seconds) open and feeds it itself (no watchdog daemon), also while `bench-net`
runs: if `t5-flash` dies or hangs, the unit resets. It never gives up: after about 30 minutes without
network it resets with `reboot -f` (PSCI; a plain `reboot` is ignored by the shell PID 1); if that returns,
it closes the watchdog without the magic close and keeps retrying. Without a usable config it stays up with
the USB/UART shells only and keeps feeding the watchdog. `bench-net` uses the persistent host key from
`/run/t5conf` when there is one and sends the hostname as DHCP option 12. The image holds no credentials:
the blob is built off-device and written to the unit separately.

The boot_b volume is 0xD0B000 bytes; `mkfit.py` refuses a bigger FIT and build.sh prints the margin
(warning under 4 KiB).

## Hardening

`check_hardening.py` (shared) checks the final config against `hardening-baseline-churro.json`
(a copy of the common baseline). Documented exceptions, all the same as the other GCC arm64
builds: CONFIG_CFI and CONFIG_KSTACK_ERASE (need Clang; this stage builds with GCC; an `LLVM=1`
variant is not done yet), CONFIG_RESET_ATTACK_MITIGATION and CONFIG_EFI_DISABLE_PCI_DMA (no EFI, no
PCI), CONFIG_RANDOMIZE_MEMORY (not on arm64). CONFIG_MODULES stays on only to satisfy
CONFIG_STRICT_MODULE_RWX; no module is built. The churro baseline differs from the common one: it drops the
required CONFIG_EXT4_FS and CONFIG_MMC_BLOCK (the Pop has no eMMC and boots from an initramfs; they cost
0.5 MB of the boot slot) and the BPF options, and requires CONFIG_BPF_SYSCALL off (no eBPF at all).

## Guesses and open points

- The bench busybox is the armv7 static build; it needs `CONFIG_COMPAT=y` and AArch32 at EL0 on the
  Cortex-A55 cores. Unverified on the unit (guess).
- `CONFIG_CMDLINE` is forced because the bootloader rewrites `/chosen/bootargs` (as in the reference
  port); `clk_ignore_unused` stays until the clock tree is fully described.
- The NAND layout comes from the reference port and the live unit's `/proc/mtd`; Amazon's GPL source
  has no partition table (it is read from flash by the bootloader), so it could not be checked there.
- No rebuild-from-source reproducibility proof yet (the mt8163 recipe has one).
