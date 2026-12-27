# lk2nd for the Lenovo Smart Display 8 (SD-8501F, amber)

The bootloader TECHO5 puts into the Smart Display 8's `boot_a`: lk2nd 23.1 with the patches here.
It starts the mainline kernel (`../kernel`) from `extlinux/extlinux.conf` on the store. The unit's
stock boot image stays behind it, and lk2nd starts that when the store has no `extlinux.conf`.

## Why it is packed as it is

The stock bootloader is Android Things' A/B aboot (verified boot unlocked, the bootloader itself
locked). `fastboot boot` does nothing on it, so lk2nd has to be flashed. aboot reads `boot_a` by the
sizes in its header and hands that buffer to AVB, which asks for the `image_size` `vbmeta_a` records
for `boot` (it differs between units: 26 400 768 bytes on a stock unit, 26 419 200 after a
userdebug Android, so `pack.py` reads it from the unit's own `vbmeta_a`); a shorter image is a read
error, on which aboot marks slot a unbootable and boots slot b, Android Things. With verified boot unlocked a wrong hash
is let through, a short read is not. So `pack.py` declares exactly that size, through the header's
`second_size`, and puts the unit's own stock boot image after lk2nd's first 512 KiB, where lk2nd
looks for the next image:

    python3 tools/linux/amber/lk2nd/pack.py lk2nd-amber.img stock-boot_a.img vbmeta_a.img boot_a-lk2nd.img
    fastboot flash boot_a boot_a-lk2nd.img      # from the stock fastboot, never from lk2nd's

In lk2nd's own fastboot `boot_a` starts 512 KiB later, so flash it from the stock one (volume down at
power-on, or `rebootto bootloader` from TECHO5). Flashing `boot_a` clears its "successful" flag; the
store's `abmark` sets it again at the next TECHO5 boot.

## Building

    tools/linux/amber/lk2nd/build.sh

On Linux or in WSL, with `gcc-arm-none-eabi libnewlib-arm-none-eabi device-tree-compiler`, git and
python3 with Pillow (Debian trixie's GCC 14.2.1 tested; two builds are byte-identical). Output in
`$WORK/out` (default `~/techo5-amber-lk2nd/out`): `lk2nd-amber.img`, the patched source tree as
`lk2nd-23.1-amber-source.tar.gz`, `SHA256SUMS`. `FORCE_FASTBOOT=1` builds `lk2nd-amber-forcefb.img`,
which stops in lk2nd's menu at every boot (bring-up: `fastboot boot` a kernel from there).

## Patches

| Patch | |
| --- | --- |
| `0001-ext2-read-ext4-extent-trees` | LK's ext2 reader finds files through ext4 extent trees and ignores ro_compat features (it only reads); 64bit is refused. The store is ext4 without 64bit and metadata_csum (`../mkstore.sh`) |
| `0002-msm8953-Lenovo-Smart-Display-8-device-tree` | the board, picked by msm-id and board-id `0x1010020`; Volume Up on TLMM 85, Volume Down on the PMIC's resin |
| `0003-msm8953-amber-panel-and-its-power` | the Boyi HX83100A panel from the stock device tree, and its power: PM8953 L10 (3.3 V) in place of the reference board's L17, PMI8950 MPP3 high (the backlight), the WLED's external PFET, AVDD on GPIO 100, no GPIO 95. msm8953's display target code is changed for this board alone |
| `0004-amber-TECHO5-logo` | TECHO5's logo in place of the menu's text, where `/init` paints it; `build.sh` makes `logo_data.h` from `logo/TECHO5_logo.png` (`../mklogo.py`, `mklogo-lk.py`) |
| `0005-amber-keep-the-panel-on-for-the-kernel` | the panel stays on for the kernel (continuous splash), and a kernel of Lenovo's that reads the panel from the command line is told which one runs, in place of aboot's `mdss_mdp.panel=0`; `NOSPLASH=1` turns it off instead |
| `0006-ramoops-for-every-kernel` | a ramoops area for every kernel it starts, read with `fastboot oem ramoops` |
