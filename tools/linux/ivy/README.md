# TECHO5 on the Lenovo Smart Display 7 (ivy)

The Lenovo Smart Display 7 (CD-17302F) is a 7 inch smart display built like the Smart Clock
(`../sparrow`): a MediaTek MT8167, a 600x1024 portrait panel in a landscape case, a FocalTech touch
controller, two microphones behind a TLV320 converter, a speaker behind a TAS5805M amplifier, volume
keys, a microphone switch and a camera. TECHO5 runs on it with the Show build (`layout.Ivy`) on Lenovo's
own stock 4.4.95 kernel, which stays in `boot_a`.

Status: brought up on one unit, by hand. There is no installer, and no release carries an image or a
root filesystem for it, so it is not updated by itself.

Works: screen, touch, Wi-Fi, speaker, both microphones, wake words and echo cancellation, volume keys,
microphone switch, camera with its shutter (Home Assistant's picture and the network stream), Bluetooth with a
phone playing to it, Home Assistant.

## How it boots

As the Smart Clock does: [its README](../sparrow/README.md) has the store, the slots, the bootloader's
A/B record and rescue, and all of that holds here with `board=ivy`. What differs:

- **Which board it is.** Both name only the SoC in their device tree. `vbmeta-linear.py` therefore adds
  `techo5.board=ivy` to the kernel command line, beside the linear table, and `layout/ivy.go` reads it.
- **Sound.** `init` only sets the mixer's route. TECHO5 sets up the other two chips itself at every
  start: the microphones' converter before it opens the capture (`mic/ivy_adc.go`), and the amplifier
  once the stream runs, since it needs the clock (`speaker/ivy_amp.go`). The amplifier forgets its
  setup when the power goes, and is silent without it.
- **The pins.** The microphone switch and the camera's shutter are read from the pin table
  (`layout.IvyMicPin`, `layout.IvyShutterPin`) and never driven.

## The unit's own files

`unit-files.sh <stock system_a> <outdir>` takes them from the unit's own partition as read before
anything is written. They are Lenovo's: never in this repository, and never in a release.

| File | From |
| --- | --- |
| `modules/wlan_drv_gen4_mt7668.ko` | the Wi-Fi driver, in stock `system_a` |
| `modules/btmtksdio.ko` | its Bluetooth half, optional: without it there is no Bluetooth |
| `mic_init.bin` | the factory test app in the same `system_a`, through `factory-tables.py` (43 register writes) |
| `amp_hiz.bin`, `amp_init.bin` | the same app and script (28 and 1667 register writes) |

The Smart Clock's amplifier is wired differently, so its tables must not be used here.

This is for a display with Lenovo's factory firmware, as the one it was brought up on has. The retail firmware
has no factory test app: `unit-files.sh` stops and says so. Its tables are in another app, on `oem_a`, and set
the microphones' converter to 32-bit samples, where TECHO5 so far opens the capture with 16
(`mic/ivy.go`). Until both are handled, a retail display cannot be set up with these tools.

The Wi-Fi firmware and `mixer_paths_0.xml` stay on `vendor_a`, mounted read-only as they are.

## Bluetooth

Lenovo's kernel has no Bluetooth stack, so it comes as modules, as on the Smart Clock, but built for this
kernel: the clock's do not fit. `build-bt-modules.sh` builds `bluetooth.ko`, `hci_vhci.ko` and `rfcomm.ko` from
CIP's 4.4 Bluetooth code, and fails unless every symbol has the version the unit's own kernel has.
The retail firmware's kernel lacks a fix that the factory one has (CVE-2018-17182), which changed two structures
and with them most symbols' versions, so each needs modules of its own and refuses the other's. This builds the
factory one's, and fails for the other.

```
build-bt-modules.sh <Kernel_image.tar.gz> <stock boot_a> unit
```

It is not all in this repository. What it needs besides:

| What | Where from |
| --- | --- |
| kernel source | `Kernel_image.tar.gz` in Lenovo's open source bundle for the CD-17302F (`CD-17302F_opensource_15.42.1`) |
| kernel configuration and symbol versions | read from the unit's own `boot_a` by `kernel-info.py`; not kept here |
| `btmtksdio.ko` and the Wi-Fi driver | the unit's own, from `unit-files.sh`; Lenovo's builds, not rebuilt |
| Bluetooth code | CIP `v4.4.302-cip116` from kernel.org, by commit |
| compiler | Ubuntu's `gcc-aarch64-linux-gnu` 15.2.0-16ubuntu1; another gives other bytes, and was not tried |

The modules load behind a marker (`t5_bt_guard` in `../techo5-lib.sh`): `/data/techo5-linux/bluetooth-loading`
is written right before the first one and removed once the daemon has run five minutes, or by a restart on
purpose. A start that finds an earlier start's marker, after a crash or a power cut in those minutes, goes
without Bluetooth, and the start after it tries again.

## Building

On Linux or in WSL, with the Smart Clock's inputs (`tools/fetch-inputs.py --device show` and
`../sparrow/build-inputs.sh`):

```
unit-files.sh <stock system_a> unit
build-bt-modules.sh <Kernel_image.tar.gz> <stock boot_a> unit    # optional: Bluetooth
ECHOD=<echod built for arm> rootfs-from-release.sh <release rootfs.tar.gz> ivy-rootfs.tar.gz
vbmeta-linear.py <stock vbmeta_a> vbmeta_a.linear.bin
mkstore.sh -r ivy-rootfs.tar.gz -u unit -k none -V vbmeta_a.linear.bin -o system_a.img
```

An image made with unit files is that unit's alone and is never published. `-u none` makes one without
them, and `/init` then takes them from an archive at the start of userdata, as on the clock.
