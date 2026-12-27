# Lenovo Smart Display 8 (SD-8501F, "amber")

TECHO5 on the Lenovo Smart Display 8 with the Show build, on the mainline kernel (`kernel/`) that lk2nd
(`lk2nd/`) starts from the store. echod reads the board from the device tree (`layout.Amber`) and drives
it with the ThinkSmart View's hooks where the hardware is the same.

Status: one unit, used daily. There is no installer yet; the steps below build and flash an image by
hand.

## How it boots

```
aboot (stock, A/B) -> boot_a: lk2nd (first 512 KiB) -> /extlinux on system_a: mainline 7.1.3 -> /init
```

- aboot accepts `boot_a` only if its header declares exactly the size `vbmeta_a` records for `boot`;
  `lk2nd/pack.py` pads lk2nd to it and puts the unit's stock boot image behind (`lk2nd/README.md`).
- `system_a` holds the slot store (ext4 without 64bit, which lk2nd's reader refuses), with `/init` and `/extlinux` at its root. The A/B flags are GPT attributes aboot keeps;
  flashing `boot_a` clears slot a's "successful", which `abmark` sets again from `/init` (in the
  primary GPT and the copy at the end of the disk, as aboot does; never the stale copy the primary
  header points to).
- Nothing but `system_a` is written in normal use; `boot_a` once, for lk2nd.

`/init` mounts devtmpfs, paints the logo (`fblogo`) at about 1.3 s, makes the firmware as on the
ThinkSmart (`../thinksmart/thinksmart-firmware` from `modem_a`, Bluetooth's from `bluetooth_a`), copies
the GPU's firmware and the amplifier's table from `/lenovo` into `/run/firmware`, runs the ThinkSmart's
driver helpers and binds Bluetooth's UART again, sets the slot successful (`abmark`), then picks a slot
with `slotctl` and pivots into it, or stays up as the rescue environment (Wi-Fi + SSH with the bench
key).

## Hardware, as the daemon uses it

| | |
|---|---|
| Screen | msm DRM fbdev, two pages (`drm_fbdev_overalloc=200`), turned a quarter and over by echod (speaker grille on the left); drawn on the cores |
| Touch | Himax `hx83100a`, turned the same way |
| Buttons | `gpio-keys` (vol+, microphone switch, camera slider), vol− on the PMIC's resin |
| Speaker | `tas5805m` (`ti,tas5825m`, kernel patch 0001) on QUAT_MI2S_RX, Lenovo's table from the unit |
| Microphones | MultiMedia2 ← TERT_MI2S_TX, DMIC1/2, +24 dB; GPIO 117 high picks the side pair, as Lenovo's Android does |
| Sensors | VCNL4200 (IIO `vcnl4000`, kernel patch 0002): light, and proximity for presence; BMA253 |
| Camera | OV5693 through CAMSS, 1296×972 |
| Bluetooth | `hci_uart` QCA, firmware from `bluetooth_a` |
| Watchdog | `qcom_wdt`, fed by echod |

## Building

```
tools/linux/amber/build-tools.sh                    # fblogo, abmark -> inputs/amber/
tools/linux/amber/kernel/build.sh                   # vmlinuz, apq8053-lenovo-sd-8501f.dtb
tools/linux/amber/lk2nd/build.sh                    # lk2nd-amber.img
tools/linux/amber/unit-files.sh <stock system image> <amp registers.bin> <unit dir>
DEVICE_OVERLAY=tools/linux/amber/overlay EXTRA_PACKAGES=busybox-extras \
	tools/linux/deploy-rootfs.sh --out rootfs-amber.tar.gz
MAINLINE_KERNEL=<out>/vmlinuz MAINLINE_DTB=<out>/apq8053-lenovo-sd-8501f.dtb \
	tools/linux/amber/mkstore.sh -r rootfs-amber.tar.gz -u <unit dir> -k <authorized_keys>|none -o system_a.img -w <work dir>
```

`mkstore.sh`'s work directory must not be on tmpfs.

The store image carries the unit's Lenovo files (and a bench key with `-k`): it is that unit's alone
and never published. It must stay within `system_a`'s 512 MiB; the first boot grows it to fill it.

## Flashing

The unit's verified boot must be unlocked (`fastboot getvar avb-locked` says 0), as
[lenovo-display-ha-kiosk](https://github.com/TRusselo/lenovo-display-ha-kiosk) leaves it; aboot then
boots `boot_a` and the store whatever their hashes. From the stock fastboot (power off, hold volume
down, plug in; or `rebootto bootloader` from TECHO5):

```
python3 tools/linux/amber/lk2nd/pack.py lk2nd-amber.img <the unit's boot_a> <the unit's vbmeta_a> boot_a-lk2nd.img
fastboot flash boot_a boot_a-lk2nd.img
fastboot flash system_a system_a.img
fastboot reboot
```

Keep copies of the stock `boot_a` and `system_a` first. Never `fastboot set_active`, `flashing lock`
or `oem at-lock-vboot`, and never "repair" the GPT: its primary header points to a backup in the
middle of the disk, which aboot lives with. Later updates go over the network
(`deploy-rootfs.sh --install`), into the store's other slot, on trial.
