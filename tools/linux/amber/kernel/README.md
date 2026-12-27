# Kernel for the Lenovo Smart Display 8 (SD-8501F, amber)

The mainline kernel TECHO5 boots on the Smart Display 8 (Qualcomm APQ8053): the ThinkSmart View's
kernel (`../../thinksmart/kernel`: msm8953-mainline `v7.1.3-r0`, its two drivers, its six patches
and `thinksmart_defconfig`), with this board's two patches, the options in `amber.config` and its
own device tree. `build.sh` builds it. `uname -r` says `7.1.3-techo5-amber`.

The two boards share the SoC, the PMICs and their regulators, the keys and the switches, the light
sensor and accelerometer, Wi-Fi and Bluetooth, and one of the ThinkSmart's two panels. They differ in
the camera, the amplifier and the panel's power, which is what this directory adds.

## Building

On Linux or in WSL, with the same tools as the ThinkSmart's kernel (aarch64 and armhf cross GCCs,
`build-essential bc bison flex libssl-dev libelf-dev python3 git xz-utils`; Ubuntu's GCC 15.2
tested):

    tools/linux/amber/kernel/build.sh

Output in `$WORK/out` (default `~/techo5-amber-kbuild/out`):

| File | |
| --- | --- |
| `vmlinuz` | Image.gz, for the store's `/extlinux` (`../mkstore.sh`, `MAINLINE_KERNEL`) |
| `apq8053-lenovo-sd-8501f.dtb` | the board's device tree (`MAINLINE_DTB`) |
| `kernel.config` | the full configuration used |
| `linux-7.1.3-techo5-amber-source.tar.xz` | the whole prepared source tree, with the configuration in it as `techo5-amber.config`, for the GPL (`SOURCE=0` skips it) |
| `SHA256SUMS` | |

Environment: `WORK`, `OUT`, `JOBS`, `KTREE`, `SOURCE`, `CROSS_COMPILE`, `CROSS_COMPILE_COMPAT`, as in
`build.sh`. Bump `KBUILD_BUILD_TIMESTAMP` in `build.sh` whenever the kernel changes, the ThinkSmart's
part of it included.

## How it boots

lk2nd (`../lk2nd`) in `boot_a` reads `extlinux/extlinux.conf`, the kernel and the device tree from
the store, the ext4 file system on `system_a`, and starts the kernel with that file's command line
(`../mkstore.sh` writes it): `system_a` by its GPT name as `/`, read-only, and the store's `/init`.
There is no initramfs and there are no modules.

The firmware is the unit's own, read at boot by `/init` from the unit's partitions, as on the
ThinkSmart: the audio DSP's, the video decoder's and Wi-Fi's from `modem_a`, Bluetooth's from
`bluetooth_a`, the GPU's from the stock system (`../unit-files.sh`), and the amplifier's register
table from Lenovo's app (`/lenovo/amp-registers.bin`, loaded as `tas5805m_dsp_lenovo_amber.bin`).

## The device tree

`src/apq8053-lenovo-sd-8501f.dts` includes the ThinkSmart's (`apq8053-lenovo-cd-18781y.dts`, with the
front camera of its patch 0005) and changes what Lenovo's own device tree for this board (board-id
`0x1010020`, in the unit's stock kernel) has otherwise:

- Camera: an OmniVision OV5693 at CCI 0x36, 19.2 MHz, where the ThinkSmart has a Samsung S5KC505A
  (the same rails, reset, powerdown and two CSI lanes).
- Amplifier: a TAS5825M at I2C1 0x49, its PDN on GPIO 68 (the ThinkSmart's TAS5782M has its PDN on
  GPIO 44 and GPIO 68 on its supply); the supply is always on.
- Panel: the HX83100A variant (`lenovo,cd-18781y-hx83100a`). Its power needs PM8953 L10 always on
  (a touch-and-display driver: no picture without it), PMI8950 MPP3 as a digital output high from
  VIN1 (no backlight without it), LAB/IBB at 5.5 V and GPIO 100 high, and GPIO 95 left alone: the
  ThinkSmart's backlight enable is the WSA speaker's line here, and high it turns the backlight off.
- Touch: the Himax at I2C3 0x48 on (the ThinkSmart's tree, for two panel variants with two touch
  controllers, leaves both off).
- The VCNL4200 light and proximity sensor on (off on the ThinkSmart: see patch 0002).
- The APSS watchdog (`qcom,kpss-wdt` at 0x0b017000), fed by echod.

## Patches

| Patch | |
| --- | --- |
| `0001-ASoC-tas5805m-TAS5825M-of-the-Lenovo-Smart-Display-8` | `ti,tas5825m` in the TAS5805M driver: the same register table format, but the driver leaves the TAS5825M's DSP volume and its DEVICE_CTRL_2 as Lenovo's table sets them (TECHO5 scales in software), and configures it 200 ms after the stream starts |
| `0002-iio-vcnl4000-VCNL4200-infrared-emitter-only-for-proximity` | the VCNL4200's proximity half, with its infrared emitter, powered only for a proximity reading or while its interrupt is on, not with every light reading. The ThinkSmart's tree leaves the sensor off because the driver keeps the emitter on at high power; with this patch it could be on there too (untested on a ThinkSmart) |

## Configuration

`amber.config`, merged over `thinksmart_defconfig`: the release name, `SND_SOC_TAS5805M`,
`VIDEO_OV5693`, and the watchdog (`QCOM_WDT`, `WATCHDOG_SYSFS`, `WATCHDOG_HANDLE_BOOT_ENABLED`). The
ThinkSmart's own drivers (TAS5782M, S5KC505A) stay built in, unused.
