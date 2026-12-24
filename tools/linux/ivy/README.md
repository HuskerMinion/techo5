# TECHO5 on the Lenovo Smart Display 7 (ivy)

The Lenovo Smart Display 7 (CD-17302F) is a 7 inch smart display built like the Smart Clock
(`../sparrow`): a MediaTek MT8167, a 600x1024 portrait panel in a landscape case, a FocalTech touch
controller, two microphones behind a TLV320 converter, a speaker behind a TAS5805M amplifier, volume
keys, a microphone switch and a camera. TECHO5 runs on it with the Show build (`layout.Ivy`) on Lenovo's
own stock 4.4.95 kernel, which stays in `boot_a`.

Status: brought up on one unit, by hand. There is no installer, and no release carries an image or a
root filesystem for it, so it is not updated by itself.

| Works | Does not |
| --- | --- |
| screen, touch, Wi-Fi, speaker, both microphones and wake words, volume keys, microphone switch, Home Assistant | camera (refused by name), Bluetooth |

## How it boots

As the Smart Clock does: [its README](../sparrow/README.md) has the store, the slots, the bootloader's
A/B record and rescue, and all of that holds here with `board=ivy`. What differs:

- **Which board it is.** Both name only the SoC in their device tree. `vbmeta-linear.py` therefore adds
  `techo5.board=ivy` to the kernel command line, beside the linear table, and `layout/ivy.go` reads it.
- **Sound.** `init` only sets the mixer's route. TECHO5 sets up the other two chips itself at every
  start: the microphones' converter before it opens the capture (`mic/ivy_adc.go`), and the amplifier
  once the stream runs, since it needs the clock (`speaker/ivy_amp.go`). The amplifier forgets its
  setup when the power goes, and is silent without it.
- **The pins.** The microphone switch is read from the pin table (`layout.IvyMicPin`) and never driven.

## The unit's own files

`unit-files.sh <stock system_a> <outdir>` takes them from the unit's own partition as read before
anything is written. They are Lenovo's: never in this repository, and never in a release.

| File | From |
| --- | --- |
| `modules/wlan_drv_gen4_mt7668.ko` | the Wi-Fi driver, in stock `system_a` |
| `modules/btmtksdio.ko` | its Bluetooth half, optional; not tried on this display |
| `mic_init.bin` | the factory test app in the same `system_a`, through `factory-tables.py` (43 register writes) |
| `amp_hiz.bin`, `amp_init.bin` | the same app and script (28 and 1667 register writes) |

The Smart Clock's amplifier is wired differently, so its tables must not be used here.

The Wi-Fi firmware and `mixer_paths_0.xml` stay on `vendor_a`, mounted read-only as they are.

## Building

On Linux or in WSL, with the Smart Clock's inputs (`tools/fetch-inputs.py --device show` and
`../sparrow/build-inputs.sh`):

```
ECHOD=<echod built for arm> rootfs-from-release.sh <release rootfs.tar.gz> ivy-rootfs.tar.gz
unit-files.sh <stock system_a> unit
vbmeta-linear.py <stock vbmeta_a> vbmeta_a.linear.bin
mkstore.sh -r ivy-rootfs.tar.gz -u unit -k none -V vbmeta_a.linear.bin -o system_a.img
```

An image made with unit files is that unit's alone and is never published. `-u none` makes one without
them, and `/init` then takes them from an archive at the start of userdata, as on the clock.
