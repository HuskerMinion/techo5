# Echo Show 8 2nd gen details

The rest of what's worth knowing. Start with the [install guide](install-athena.md).

- [What works](#what-works)
- [What the installer does](#what-the-installer-does)
- [Giving it to someone else](#giving-it-to-someone-else)
- [Letting Home Assistant add it](#letting-home-assistant-add-it)
- [Amazon's wake word engine](#amazons-wake-word-engine)
- [Screens](#screens)
- [The speaker tuning](#the-speaker-tuning)
- [Adding a speaker tuning](#adding-a-speaker-tuning)
- [The microphone mute](#the-microphone-mute)
- [Stereo speakers](#stereo-speakers)
- [Updates](#updates)
- [The boot layer](#the-boot-layer)
- [The store](#the-store)
- [Amazon's kernel instead](#amazons-kernel-instead)

## What works

On TECHO5's kernel:

- the screen, drawn on the GPU, and touch;
- the front camera, as a Home Assistant camera and on the screen;
- the four microphones and the speaker, with Amazon's own tuning for the amp;
- Bluetooth audio with phones;
- Wi-Fi, the light sensor and both kinds of [mute](#the-microphone-mute).

The light sensor's lux values aren't calibrated yet. The microphone beamformer is off; the microphones
are used without it.

## What the installer does

TECHO5 writes two partitions. `boot` gets the kernel, with your unit's speaker tuning filled in. `system`
gets the slot store: the boot and rescue environment, and two root filesystem slots, `a` and `b`. TECHO5
keeps its settings in one folder on `userdata` (`userdata/techo5`, which is `/data` on the unit) and
touches nothing else there. `vendor`, `recovery` and the unlock's partitions are never written, apart from
the boot logo's slot in `lk`.

Each step is checked before the next.

1. **Checks.** The unit is in TWRP as root, says it is an athena, and has the partition table the installer
   knows. The screen is one TECHO5 drives. Anything else stops it before a write.
2. **Backup.** Every partition except `cache` and `userdata` goes to `backups/<serial>/partitions/`, checked
   by sha256. The preloader's areas can't be read from TWRP and are not in it. A backup that already holds
   `p20-boot.img` and `p21-system.img` is kept, so your first one stays.
3. **Images.** `techo5-system-athena-<version>.img.gz` and `techo5-boot-athena-<version>.img` from the
   release. A download that fails its checksum is tried once more. If it fails again, compare the size it
   reports with the release page: fewer bytes is a dropped connection, the same size means something like
   antivirus or a proxy changed the file.
4. **[Speaker tuning](#the-speaker-tuning).**
5. **Write.** After you type `ERASE`: `system`, then `boot`, each read back from the flash. The store is
   then grown to fill its partition.
6. **Settings.** Name, Home Assistant key, SSH key and Wi-Fi. A unit that has a key keeps it, so Home
   Assistant keeps the device. Only the WPA key reaches the unit, never the passphrase. A `--wifi` network
   is added to the ones TECHO5 has saved. On a first install, Fire OS's saved networks are not taken then.
7. **Boot logo.** TECHO5's replaces Amazon's, only when `lk` is byte for byte the one it was made for. A
   bad read back puts your saved `lk` back. See [hardware.md](hardware.md).
8. **First boot.** The installer watches the USB serial console for up to five minutes.
9. **[Wake word engine](#amazons-wake-word-engine).**

Useful options:

| Option | What it does |
| --- | --- |
| `--release <tag>` | A release other than the latest. |
| `--image system.img --boot boot.img` | Images you built. Give both. |
| `--kernel amazon` | [Keep Amazon's kernel](#amazons-kernel-instead). |
| `--serial <serial>` | Which unit, when several are connected. |
| `--no-watch` | Restart the unit and stop. |
| `--no-vendor-wake` | Skip the wake word engine. |
| `--amazon-logo` | Keep Amazon's boot logo. |

`--help` lists the rest.

## Giving it to someone else

```
python3 tools/install-athena.py --for-someone-else
```

It asks for no Wi-Fi, name or key, and clears any that an earlier install left. The Show then shows its own
setup, so you can unplug it and give it away, and the new owner's Home Assistant can add it with nothing
typed. It can't be combined with `--name`, the `--wifi` options, `--key-file`, any `--ssh-` option, the
boot layer options or `--let-home-assistant-add`.

## Letting Home Assistant add it

```
python3 tools/install-athena.py --name "Kitchen" --let-home-assistant-add
```

For a Show you keep. Name, Wi-Fi and SSH key are written, but no Home Assistant key, and an earlier one is
removed. It needs release v1.6.44 or newer and can't be combined with `--key-file` or
`--for-someone-else`. What happens next is in
[Getting started](getting-started.md#letting-home-assistant-add-it-with-nothing-typed).

## Amazon's wake word engine

[Alexa (Amazon's engine)](setup.md#alexa-with-amazons-own-engine) can be copied from your own backup
(`p21-system.img`) right after the first boot, into `/data/misc/techo5/vendor-wake`. It needs:

- an image from v1.6.80 or newer;
- SSH to the unit (`--ssh-key`) and `ssh` on your computer.

The file is served only on your computer (127.0.0.1), at a one-time address, through the SSH connection.
The unit keeps only the engine. If the step is skipped, the install is still finished, and you can add the
engine later on the setup page with the same `p21-system.img`.

## Screens

The boot loader tells the kernel which screen the unit has, by name and with `jd936x_id=` on the command
line, whose low digit is the screen. One kernel covers every unit.

| `jd936x_id` low digit | Boot loader's name | Screen | Tested |
| --- | --- | --- | --- |
| 1 | `jd936x_wxga_dsi_vdo_athena_st_kd_hsd` | JD9365, KD/HSD glass | yes ([#187](https://github.com/HuskerMinion/techo5/issues/187)) |
| 2 | `jd936x_wxga_dsi_vdo_athena_st_kd_hsd_new` | JD9365, KD/HSD glass (new) | |
| 3 | `jd936x_wxga_dsi_vdo_athena_st_kd_hsd_proto` or `ili9881c_wxga_dsi_vdo_st_kd_hsd` | JD9365 or ILI9881C, KD/HSD glass | |
| 4 | `jd936x_wxga_dsi_vdo_athena_st_boe` | JD9365, BOE glass | |
| 5 | `jd936x_wxga_dsi_vdo_athena_st_boe_new` | JD9365, BOE glass (new) | yes ([#361](https://github.com/HuskerMinion/techo5/issues/361)) |
| 6 | `ili9881c_wxga_dsi_vdo_st_boe` | ILI9881C, BOE glass | yes |
| 7 | `jd936x_wxga_dsi_vdo_athena_st_inx` | JD9365, INX glass | |
| 8 | `ili9881c_wxga_dsi_vdo_st_inx` | ILI9881C, INX glass | |
| 9 | `ili9881c_wxga_dsi_vdo_st_kd_hsd_onyx` | ILI9881C, KD/HSD glass (onyx) | |
| a | `ili9881c_wxga_dsi_vdo_st_kd_inx_o` | ILI9881C, KD/INX glass | |

To check by hand in TWRP, run `adb shell cat /proc/cmdline` and look for `jd936x_id=`. On TECHO5,
`dmesg | grep "athena panel"` shows what the kernel picked. `--force-panel` also gets past a screen the
installer doesn't know or can't identify.

## The speaker tuning

The speaker amp (TI TAS5805M) needs Amazon's EQ and speaker protection settings. They are built into Fire
OS's kernel, and TECHO5 doesn't share them. The installer reads them from your own unit's `boot` backup,
checks them against the tunings it knows, and puts them into TECHO5's boot image. They stay on your computer
and the unit.

If `boot` already holds TECHO5's kernel and your backup's `p20-boot.img` is TECHO5's too, it stops. Pass
Fire OS's boot with `--stock-boot <file>`.

## Adding a speaker tuning

`--show-amp-tables` prints each device tree's `speaker-config`, each table it finds and its sha256. To add
them, put the hashes in `KNOWN_AMP_TABLES` in `tools/install-athena.py`, with the table letter.

**Check the tables first.** The `speaker-config` 0 table must be the one Amazon's driver uses for 0 (table
A), and the other is for 1.

Some Fire OS kernels have a few extra entries after the last table
([#535](https://github.com/HuskerMinion/techo5/issues/535)). The installer tries up to 8 of them left off,
takes only a known tuning, and says how many it dropped.

## The microphone mute

On TECHO5's kernel there are two mutes, as on a Home Assistant Voice PE.

- **The mute button** sets the hardware latch and the red light comes on. Only the button lets it go.
  Home Assistant and the screen can't unmute it, and say so.
- **Home Assistant** (the **Microphone mute** switch) and **the screen** (the microphone switch in the
  settings sheet) switch the microphone chip's channels off. The red light stays off. The screen shows
  **MICROPHONE OFF** at the top, and it is kept over a restart.

> [!IMPORTANT]
> **The button always wins.** Press it while Home Assistant or the screen has muted the microphones and
> the latch goes on too. Press it again and **both mutes come off**: the microphones are live, the Home
> Assistant switch goes off, and a short card says so. So a mute set from afar never holds against someone
> at the device.

| What you do | Microphones | Red light | Home Assistant switch |
|---|---|---|---|
| Mute in Home Assistant or on the screen | off | off | on |
| Unmute in Home Assistant or on the screen | live | off | off |
| Press the button (nothing muted) | off | on | on |
| Press the button again | live | off | off |
| Mute in Home Assistant, then press the button | off | on | on |
| ... and press the button again | **live** (both mutes lifted, card on the screen) | off | off |
| Unmute in Home Assistant while the button holds the latch | stays off (only the button) | on | on |

The **Show Microphone off** switch in Home Assistant only affects the pill for the button's mute:

| Muted by | Red light | Pill with the switch on (default) | Pill with the switch off |
|---|---|---|---|
| nothing | off | none | none |
| the button only | on | shown | none, the red light says it |
| Home Assistant or the screen only | off | shown | shown |
| both | on | shown | shown |

| | |
|---|---|
| ![Muted from Home Assistant: "Microphone off" at the top, the red light off](screenshots/show8/mute-software.png) | ![The card after the button lifted a mute from Home Assistant](screenshots/show8/mute-lifted.png) |
| **Muted from Home Assistant** | **The button lifted it**: the card shows for 3 seconds |
| ![Muted with the button, Show Microphone off on: the pill at the top](screenshots/show8/mute-button-pill.png) | ![Muted with the button, Show Microphone off off: no pill, the red light says it](screenshots/show8/mute-button-no-pill.png) |
| **Muted with the button**, switch on | **Muted with the button**, switch off |

The latch takes about a second to go on, and comes off at once. A second press while it is still going on
is lost, so wait for the red light.

The software mute is only as strong as the device's software. For a mute nothing on the device can undo, use
the button. The camera goes off with either mute.

The 2nd gen Show 5 [works the same way](install.md#the-microphone-mute). On Amazon's kernel the 2nd gen Show
8 has the latch alone: muting from Home Assistant or the screen sets it, and only the button lets it go.

## Stereo speakers

TECHO5 mixes left and right and plays the mix on both speakers. **Stereo speakers** is in the
**Configuration** card of the device's page in Home Assistant, or on the setup page under **Speaker and
voice**. It changes at once.

In stereo each speaker gets its own EQ and limiter, and the speaker EQ, bass and treble apply to both.
Amazon wired the speakers in the reverse of the usual order, so TECHO5 swaps them back. A Bluetooth speaker
always gets stereo.

The echo canceller works from one reference, the mix of both speakers. A sound panned hard to one side is
canceled less well. If the wake word gets missed over music, turn stereo off.

## Updates

A release offers an athena only its own root filesystem, and `slotctl` refuses any other board's. A new one
is on trial for three boots and commits once the daemon has run for five minutes. With no good slot the unit
stays in the rescue environment: a root shell on USB serial, and USB networking at 172.16.42.1.

By hand over SSH:

```
scp -O techo5-rootfs-athena-<version>.tar.gz root@<address>:/data/techo5-linux/
ssh root@<address> /usr/local/sbin/slotctl install /data/techo5-linux/techo5-rootfs-athena-<version>.tar.gz
ssh root@<address> reboot
```

`slotctl status`, `slotctl rollback` (mark this slot bad, boot the other) and `slotctl switch a|b` work too.
Without SSH, **Roll back** in the device's diagnostic entities in Home Assistant does the same as
`slotctl rollback`. **Other slot** beside it shows the release you'd go back to.

### Kernel updates

This is for units without the boot layer. Once a new slot has committed, it checks the kernel in `boot`. If
it differs, it writes the new one with your unit's speaker tuning, and restarts about five minutes after the
first restart.

That restart waits while an alarm or timer rings, during a voice request, call, sound or music, while the
wake light is on, or with an alarm due within 30 minutes. After two hours it only waits for a ring, or an
alarm or timer due within a minute.

A new kernel is on trial too. It has three boots to bring up the daemon for five minutes, a network with a
default route, the sound card and the backlight. A boot that doesn't within 15 minutes restarts to try
again. If it never does, the unit writes the previous kernel back and never tries the new one again. A system
update waits while a kernel is on trial.

If the only thing missing was the network, say the router was down, the previous kernel still goes back. The
new one is tried again a day later.

- `/usr/local/bin/techo5 tools kernel status` shows where it is.
- `/usr/local/bin/techo5 tools kernel restore` puts the previous kernel back and restarts, for a kernel that
  settled but doesn't work right. Run it from the USB shell.

**This can't catch a kernel that hangs or panics before TECHO5's boot script, or can't find the eMMC.** A
power cut while the kernel is written is the same. The way back from those is mtkclient, the way the unit was
unlocked. The [boot layer](#the-boot-layer) is there for this.

Running the installer again from TWRP also works. It keeps the name, the key and the first backup.

## The boot layer

[The guide](install-athena.md#the-boot-layer-opt-in) has the commands. The boot layer is U-Boot with the A/B
layer from [u-boot-amazon-echo](https://github.com/nuno407/u-boot-amazon-echo), built from source by
TECHO5's release workflow. It takes the kernel's place in `boot`, each slot brings its own kernel, and it
counts each slot's tries.

`--boot-layer` needs a release that knows the boot layer in the running slot. After you confirm, it:

1. saves `boot` and `misc` into `backups/<serial>/boot-layer/`;
2. writes a 32-byte A/B record into `misc`, with the running slot marked good;
3. puts each slot's kernel at `slots/<x>/boot/boot.img`, from that slot or else the kernel in `boot` today;
4. writes U-Boot to `boot`, with your speaker tuning.

Your slots, settings, `recovery` and the unlock are not touched otherwise. A slot with an older release that
doesn't know the boot layer is marked bad until an update replaces it.

At power-on a menu shows both slots for 5 seconds. Volume Up or Down moves the bar, both together start that
slot. Volume Up held at power-on still starts TWRP, and Volume Down starts fastboot. If neither slot can
start, U-Boot says so and waits. TWRP is the way back.

A normal install stops on a unit with the boot layer. `--replace-uboot` installs afresh, with the kernel over
U-Boot, and clears the record.

## The store

The store image is about 200 MB, and the `system` partition is 3 GB. The installer grows the store to fill
it (since v1.2.24). `/init` also runs `slotctl grow` at every boot, which does nothing once it is full. It
refuses a filesystem it can't grow safely, and the result is in `/data/techo5-linux/grow.log`. By hand, from
the rescue shell: `STORE=/ slotctl grow /dev/mmcblk0p21` (`mmcblk1p21` on Amazon's kernel).

The eMMC is `mmcblk0` under TECHO5's kernel and `mmcblk1` under Amazon's and TWRP's. Partition numbers are
the same.

A power cut during the second or two of a grow can damage the store. Run `e2fsck -fy /dev/block/mmcblk1p21`
from TWRP, or reinstall.

Amazon's kernel marks the store as having errors each time it mounts it, so units installed before v1.2.24
on `--kernel amazon` may never have grown ([#192](https://github.com/HuskerMinion/techo5/issues/192)). They
stay at about 200 MB, and `df -h /store` shows it. The fix is
[The store did not grow](install-athena.md#the-store-did-not-grow).

## Amazon's kernel instead

`--kernel amazon` keeps Amazon's 32-bit kernel on `boot` and writes only `system`. It drives every screen,
using Amazon's drivers from the `vendor` partition. The same store image works under both kernels.

```
python3 tools/install-athena.py --kernel amazon --name Kitchen
```

If `boot` holds TECHO5's kernel, it stops. [Write your backup's `boot` back](install-athena.md#which-screen)
first.
