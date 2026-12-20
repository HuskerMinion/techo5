# Installing TECHO5 on an Echo Show 8 2nd gen (athena)

The 2nd gen Echo Show 8 (`athena`, 2021, MT8183) installs differently from the other Shows. There is
no LineageOS for it. TECHO5 brings its own 64-bit mainline Linux kernel and writes two partitions:

- `boot`: TECHO5's kernel and device tree, with the unit's own speaker tuning filled in (see below);
- `system`: the slot store. At its root, the boot and rescue environment (`tools/linux/athena/init`);
  beside it, root filesystem slots `a` and `b`, as on the other Shows (`slotctl`).

The kernel mounts `system` read-only as `/` and runs `/init` there. TECHO5 keeps its state in one
folder on `userdata` (`userdata/techo5`, which is `/data` on the unit) and touches nothing else there.
`vendor`, `recovery` (TWRP) and the unlock's own partitions are never written, but for the boot
logo's slot in `lk` (step 7 below; `--amazon-logo` skips it). The
[boot layer](#the-boot-layer-opt-in), opt-in, puts a boot menu in `boot` instead of the kernel.

There is also an older way that keeps Amazon's 32-bit kernel: see
[Amazon's kernel instead](#amazons-kernel-instead) at the end.

Placeholders: `<serial>` is the unit's adb serial, `<version>` a release version.

## What works

On TECHO5's kernel:

- the screen (a real display driver, not the boot loader's framebuffer), drawn on the GPU, and touch;
- the front camera, as a Home Assistant camera and on the screen;
- the four microphones and the speaker, with Amazon's own tuning for the amp;
- Bluetooth audio with phones;
- the light sensor;
- Wi-Fi;
- the mute button, and a microphone mute from Home Assistant or the screen that can be lifted again
  (see [The microphone mute](#the-microphone-mute)).

Known limits:

- **Three screens are tested: the ILI9881C panel with BOE glass, the JD9365 with KD/HSD glass and the
  JD9365 with BOE glass (new).**
  Amazon built this model with several panels. TECHO5's kernel has the others' settings too, but they
  haven't been tried on a unit yet. The installer checks which one your unit has (see [Which screen](#which-screen)).
- The light sensor works but its lux values aren't calibrated yet.
- The microphone beamformer is off; the microphones are used without it.

## Before you start

- **Unlock the unit with saiyaku-athena** (by R0rt1z2 with bengris32 and FieryFlames; see
  [Credits](#credits)), from the XDA thread [[UNLOCK][ROOT][TWRP][UNBRICK] Amazon Echo Show 8 2nd Gen - 2021 (athena)](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-8-2nd-gen-2021-athena.4804958/). It was tested on Fire OS 7080 (PS7574.1.7080N). The unlock also works on 7082, whose speaker tunings are the same as 7080's ([#263](https://github.com/HuskerMinion/techo5/issues/263)), so the installer takes it too; a full install on 7082 hasn't been reported yet. A working install has also been reported on PS7571/5131 ([techo5-athena#11](https://github.com/HuskerMinion/techo5-athena/issues/11)). Users have also reported the unlock working on PS75751/7809, with a full TECHO5 install after it, and on 7860 ([techo5-athena#6](https://github.com/HuskerMinion/techo5-athena/issues/6)). If your unit is on a version the installer doesn't know, see [A Fire OS version the installer doesn't know](#a-fire-os-version-the-installer-doesnt-know). The
  unlock can take several tries; that's normal. When it's done, the unit has TWRP in `recovery`.
- **Never write `tee1`, `lk` or the preloader.** That is where the unlock lives, and writing any of
  them bricks the unit. The installer writes `system` and `boot`, checking each by name right
  before it writes, and one thing more: the TECHO5 boot logo into `lk`'s 6 KB logo slot (step 7
  below), only over the exact `lk` it was made for. Don't write `lk` yourself.
- The unit is in TWRP (hold Volume Up while it powers on) and `adb devices` lists it as `recovery`.
- Python 3 and adb on the computer, and this repository: `git clone https://github.com/HuskerMinion/techo5`, then `cd techo5`; the commands below run from there.
- About 4 GB free for the backup: the installer saves every partition except `cache` and `userdata`
  (the `system` partition alone is 3 GB) before it writes anything. **Keep that backup.** It is your
  way back to Fire OS, and the speaker tuning comes from it.

## Install

```
python3 tools/install-athena.py --name Kitchen
python3 tools/install-athena.py --name Kitchen --wifi MyNetwork --ssh-key ~/.ssh/id_ed25519.pub
python3 tools/install-athena.py --dry-run
```

It takes the images from the latest release (`--release <tag>` for another one), checked against the
release's signed manifest: `techo5-system-athena-<version>.img.gz` for `system` and
`techo5-boot-athena-<version>.img` for `boot`. To install images you built, pass both:
`--image system.img --boot boot.img`. A download that fails its checksum is tried once more; if it fails again, the error says how many bytes arrived, to compare with the size on the release page (fewer means the connection dropped; the same number means antivirus or a proxy changed the file).

What it does, each step checked before the next:

1. **Checks.** adb sees the unit in TWRP as root; the unit says it is an athena; its partition table
   is the one the installer knows (`boot` p20, `system` p21, `userdata` p23, the unlock's `tee1_real`
   p3 and `lk_real` p18, and the rest). The screen is the one TECHO5's kernel drives. Anything else
   stops it before a single write. `userdata` can be mounted (read-only, when TWRP hasn't mounted it
   already). Nothing is unmounted yet.
2. **Backup.** Every partition except `cache` and `userdata` into `backups/<serial>/partitions/`, each
   compared with the sha256 the unit computes of its own copy. The `boot0` and `boot1` areas (the
   preloader's) are not in it: TWRP links them to `/dev/null`, so they can't be read from TWRP. The
   installer never writes them either. Skipped when a backup with `p20-boot.img` and `p21-system.img`
   is already there, so the first backup (Fire OS's) is the one that stays.
3. **Images.** The store image must be ext4 labeled `techo5-store` and fit `system`. The boot image
   must be TECHO5's, as released: its header checks out and its tuning slot is empty.
4. **Speaker tuning.** See [The speaker tuning](#the-speaker-tuning). Stops if the tuning isn't one it
   knows.
5. **Write.** Asked once (type `ERASE`). Up to here nothing on the unit has been written. Then
   `system` and `boot` are unmounted if TWRP had them mounted, and written: first `system`, then
   `boot`. Each image goes to TWRP's RAM disk, is checked by sha256, written (the node is checked to
   be the partition with the right name right before every write) and read back from the flash. A
   read back that doesn't match is written again once; a second mismatch stops with the unit still
   in TWRP. `system` goes first because TECHO5's store also starts under Amazon's kernel, so a unit
   stopped between the two still runs.
6. **Settings** in `userdata/techo5`: the name (`--name`; without it, a unit that has one keeps it), the Home Assistant key
   (a unit that has one keeps it, so Home Assistant keeps the device; a copy goes to
   `backups/<serial>/home-assistant.key`), an SSH key (`--ssh-key`, which also turns SSH on) and a
   Wi-Fi network (`--wifi`; only the WPA key reaches the unit, never the passphrase). The network is
   added to the ones the unit has saved; a saved one with the same name is replaced.
7. **Boot logo.** The logo the bootloader shows at power-on becomes TECHO5's in place of Amazon's
   (see [hardware.md](hardware.md), "The TECHO5 boot logo on each model"). Only the logo's 6105-byte
   slot in `lk` is written, and only when `lk` is, byte for byte, the one the logo was made for and
   matches the backup; it is then read back from the flash whole, and a wrong read back puts the
   saved `lk` back at once, before anything restarts the unit. Any other `lk` keeps Amazon's logo.
   `--amazon-logo` keeps it too.
8. **First boot.** TWRP restarts the unit, and slot `a` starts. The store already fills the partition: the installer
   grew it right after writing `system`, and the first boot does it only if that didn't work (see
   below). The installer watches the USB serial console for the daemon (up to
   five minutes; `--no-watch` skips this).
9. **Wake engine.** On an Echo Show 8 2nd gen image that includes the wake engine helpers (from this
   release), once the unit is up it copies Amazon's wake word engine for
   [Alexa (Amazon's engine)](setup.md#alexa-with-amazons-own-engine) from its own Fire OS backup
   (`p21-system.img` in the backup folder) into `/data/misc/techo5/vendor-wake`. The image is served on
   the computer's 127.0.0.1 only, at a one-time address, and reaches the unit through the installer's
   SSH connection; the unit reads only the parts it needs and keeps only the engine. On an older image
   without the wake engine helpers, this step skips cleanly. It needs SSH to the unit (`--ssh-key`);
   without it, or with a missing backup or engine, the install is still finished and on an image with
   the helpers you can use the setup page later with that same `p21-system.img` (the other Shows, the
   Spot and the Dots are listed in [setup.md](setup.md#alexa-with-amazons-own-engine)).
   `--no-vendor-wake` skips this step.

`--dry-run` does all the checks, reads the speaker tuning and fills the boot image on the computer,
and writes nothing to the unit.

### Giving it to someone else

Add `--for-someone-else` to install a Show that is going to another person:

```
python3 tools/install-athena.py --for-someone-else
```

It asks for no Wi-Fi network, name or key, and writes none. It also clears any name, key and saved network an earlier install left, so the new owner starts fresh. The Show's screen then shows its own setup, so it can be unplugged and given away as it is, and the new owner's Home Assistant can add it with nothing typed. Everything else (backups, image, first boot) is the same. It cannot be used with `--name`, `--wifi`, `--wifi-passphrase-file`, `--key-file` or `--ssh-key`.

### Letting Home Assistant add it

Add `--let-home-assistant-add` to install a Show for yourself that Home Assistant adds with nothing typed:

```
python3 tools/install-athena.py --name "Kitchen" --let-home-assistant-add
```

Name, Wi-Fi and SSH key are written as usual, but no Home Assistant key: none is printed or kept in `backups/<serial>/`, and a key an earlier install left on the unit is removed. On its first start with a network the Show lets a Home Assistant add it for 30 minutes; choose Add under Discovered and Home Assistant sets the key. If nobody does in time, the setup page (Network, Let a Home Assistant add this device) opens another window. SSH, with `--ssh-key`, starts once Home Assistant has added the device: the device keeps SSH off while it has no key. Home Assistant sends the key it sets over your network unencrypted, as it does for ESPHome devices, so use it on a network you trust. Adding a device with nothing typed needs a recent Home Assistant (tested with 2026.9). It cannot be used with `--key-file` or `--for-someone-else`.

### Wi-Fi

Without `--wifi`, the unit takes the network Fire OS saved. If there is none, pick one on the Show's
own screen.

With `--wifi`, the network is added to any the unit already has from an earlier install; the others
stay. On a first install that also means Fire OS's saved networks aren't taken: the unit uses the
one you gave.

### Add it to Home Assistant

Settings → Devices & services: the unit appears under Discovered as an ESPHome device with the name
you gave it. Add it and paste the key the installer printed (it's also in
`backups/<serial>/home-assistant.key`). If it doesn't appear, add the ESPHome integration by hand
with the unit's address and port 6053. The rest of the setup is as on the other Shows
([install.md](install.md), "Add it to Home Assistant").

## The microphone mute

On TECHO5's kernel the microphones can be muted two ways, as on a Home Assistant Voice PE:

- **The mute button** sets the hardware latch and the red light comes on. Only the button lets it go
  again: Home Assistant and the screen can't unmute it, and say so.
- **Home Assistant** (the **Microphone mute** switch) and **the screen** (the microphone switch in
  the settings sheet) switch the microphone chip's channels off, so the microphones hand on nothing
  at all. They can switch them back on. The red light stays off for this mute, since it belongs to the
  button's latch; the screen shows **MICROPHONE OFF** at the top instead, even with **Show Microphone
  off** turned off (that switch only leaves the button's mute to the red light). It is kept over a
  restart.

> [!IMPORTANT]
> **The button always wins.** If you press the mute button while Home Assistant or the screen has
> muted the microphones, the latch goes on as well (red light). Press it again to let the latch go and
> **both mutes come off**: the microphones are live again, and Home Assistant's switch goes off. The
> screen shows a short card that the button also lifted the mute from Home Assistant or the screen.
> So someone at the device can always get the microphones back with the button, and a mute set from
> afar never holds against it.

| What you do | Microphones | Red light | Home Assistant switch |
|---|---|---|---|
| Mute in Home Assistant or on the screen | off | off | on |
| Unmute in Home Assistant or on the screen | live | off | off |
| Press the button (nothing muted) | off | on | on |
| Press the button again | live | off | off |
| Mute in Home Assistant, then press the button | off | on | on |
| ... and press the button again | **live** (both mutes lifted, card on the screen) | off | off |
| Unmute in Home Assistant while the button holds the latch | stays off (only the button) | on | on |

The **MICROPHONE OFF** pill at the top of the screen, with the **Show Microphone off** switch in
Home Assistant:

| Muted by | Red light | Show Microphone off **on** (the default) | Show Microphone off **off** |
|---|---|---|---|
| nothing | off | no pill | no pill |
| the button only (the latch) | on | pill | no pill, the red light says it |
| Home Assistant or the screen only | off | pill | pill (nothing else says it) |
| the button and Home Assistant or the screen | on | pill | pill |

| | |
|---|---|
| ![Muted from Home Assistant: "Microphone off" at the top, the red light off](screenshots/show8/mute-software.png) | ![The card after the button lifted a mute from Home Assistant](screenshots/show8/mute-lifted.png) |
| **Muted from Home Assistant**: the pill says it, even with Show Microphone off turned off | **The button lifted it**: the card for 3 seconds, the microphones live |
| ![Muted with the button, Show Microphone off on: the pill at the top](screenshots/show8/mute-button-pill.png) | ![Muted with the button, Show Microphone off off: no pill, the red light says it](screenshots/show8/mute-button-no-pill.png) |
| **Muted with the button**, Show Microphone off on (the default) | **Muted with the button**, Show Microphone off off: the red light alone |

The button's latch takes about a second to go on (the red light comes on then) but comes off at
once. A second press while it is still going on is lost, so wait for the red light before pressing
again.

The software mute is as strong as the device's own software: it isn't a hardware interlock like the
button's latch. For a mute nothing on the device can undo, use the button. The camera goes off with
either mute: the button's latch cuts it in hardware, and with the software mute on the camera can't
be started and a running camera view stops within a moment.

The 2nd gen Show 5 has the same two mutes and works the same way
([install.md](install.md#the-microphone-mute)). On Amazon's own kernel the 2nd gen Show 8 has the
latch alone: muting from Home Assistant or the screen sets it, and only the button lets it go.

## Which screen

Amazon built this model with several panels, on two controllers (ILI9881C and JD9365). The boot
loader tells the kernel which one the unit has: by name in its framebuffer entry in the device tree,
and with `jd936x_id=` on the command line, whose low digit is the panel. TECHO5's kernel picks the
panel's settings from that at boot, so one kernel covers every unit.

Three have been tested on units: the **ILI9881C with BOE glass** (`jd936x_id=0x36`, the boot
loader's name `ili9881c_wxga_dsi_vdo_st_boe`), the **JD9365 with KD/HSD glass** (`jd936x_id=0x31`,
`jd936x_wxga_dsi_vdo_athena_st_kd_hsd`, reported in #187) and the **JD9365 with BOE glass (new)**
(`jd936x_id=0x35`, `jd936x_wxga_dsi_vdo_athena_st_boe_new`, reported in #361). All of them:

| `jd936x_id` low digit | Boot loader's name | Panel |
|---|---|---|
| 1 | `jd936x_wxga_dsi_vdo_athena_st_kd_hsd` | JD9365, KD/HSD glass (tested) |
| 2 | `jd936x_wxga_dsi_vdo_athena_st_kd_hsd_new` | JD9365, KD/HSD glass (new) |
| 3 | `jd936x_wxga_dsi_vdo_athena_st_kd_hsd_proto` or `ili9881c_wxga_dsi_vdo_st_kd_hsd` | JD9365 or ILI9881C, KD/HSD glass |
| 4 | `jd936x_wxga_dsi_vdo_athena_st_boe` | JD9365, BOE glass |
| 5 | `jd936x_wxga_dsi_vdo_athena_st_boe_new` | JD9365, BOE glass (new) (tested) |
| 6 | `ili9881c_wxga_dsi_vdo_st_boe` | ILI9881C, BOE glass (tested) |
| 7 | `jd936x_wxga_dsi_vdo_athena_st_inx` | JD9365, INX glass |
| 8 | `ili9881c_wxga_dsi_vdo_st_inx` | ILI9881C, INX glass |
| 9 | `ili9881c_wxga_dsi_vdo_st_kd_hsd_onyx` | ILI9881C, KD/HSD glass (onyx) |
| a | `ili9881c_wxga_dsi_vdo_st_kd_inx_o` | ILI9881C, KD/INX glass |

The installer reads both in TWRP (`/proc/cmdline` and the device tree) and goes on by itself only on
a tested panel. On one of the others it stops and says which panel it found: add `--force-panel`
to try it, with `--wifi` and `--ssh-key` too, so you can still reach the unit if its screen stays
dark (without a screen there's no other way to set up Wi-Fi). On a panel it doesn't know, or when it can't tell, it stops too. To check by hand:

```
adb shell cat /proc/cmdline
```

Look for `jd936x_id=`. Running TECHO5's kernel, `dmesg | grep "athena panel"` shows which panel it
picked.

If you try a panel that isn't tested and the screen stays dark, TECHO5 should still start: Home Assistant
should find it as before. Please tell us on GitHub which panel it was. To go back to Amazon's kernel,
which drives every screen: hold Volume Up while the unit powers on to start TWRP (TWRP shows on the
screen with its own kernel), write `p20-boot.img` back from your backup (see
[The way back to Fire OS](#the-way-back-to-fire-os), the `p20` line only), then install with
`--kernel amazon`.

## The speaker tuning

The speaker amp (a TI TAS5805M) needs a tuning: a register sequence with Amazon's EQ and speaker
protection. Amazon doesn't ship it as a file; it's compiled into the Fire OS kernel, which carries
two (table A and table B) and picks one per unit with `speaker-config` in its device tree. TECHO5
doesn't redistribute it. The installer gets it from your unit instead:

1. It takes Fire OS's `boot` from the backup (`p20-boot.img`), or from `--stock-boot <file>`.
2. It unpacks Amazon's kernel and reads `speaker-config` from the device tree that matches the unit.
3. It finds both tables in the kernel by their structure, converts the one the unit uses to the
   format the mainline driver loads (register/value byte pairs, the delays left out), and checks its
   sha256 against the tunings it knows. An unknown tuning stops the install.
4. It writes the tuning, its length and its sha256 into the slot TECHO5's boot image reserves for
   it, and recomputes the boot image's header id.

The tuning stays on your computer (in the backup) and on the unit.

If `boot` already holds TECHO5's kernel and the backup's `p20-boot.img` is TECHO5's too (for
example, a backup made after an earlier install), the installer stops: pass Fire OS's boot with
`--stock-boot <file>`.

### A Fire OS version the installer doesn't know

The known tunings are those of Fire OS 7080, the version tested; 7082's are the same. If the installer says
the tuning isn't known:

```
python3 tools/install-athena.py --show-amp-tables backups/<serial>/partitions/p20-boot.img
```

prints every device tree's `speaker-config`, each table it finds and the sha256 of each converted
table. To add them, put the hashes in `KNOWN_AMP_TABLES` in `tools/install-athena.py`, with the table
letter. Only do that after checking the tables: the speaker-config 0 table must be the one Amazon's
driver uses for 0 (table A), the other for 1. Please open an issue with the Fire OS version and the
hashes so the next release knows them.

A table that comes last in the kernel ends only where the entries stop looking like entries, and some
kernels (one that a unit ran with LineageOS before TECHO5, [#535](https://github.com/HuskerMinion/techo5/issues/535))
have a few entry-like words after it. The installer also tries each table with up to 8 trailing entries
left off, and takes one only when the shortened table is a known tuning. It says how many it left off,
and `--show-amp-tables` lists them.

## Stereo speakers

The Show 8 2nd gen has two speakers. TECHO5 plays them in mono by default: left and right are mixed
and both speakers play the mix. To hear left and right on their own speakers, turn on **Stereo
speakers** in the **Configuration** card of the device's page in Home Assistant, or on the setup
page under **Speaker and voice**. It changes at once, no restart.

In stereo each speaker gets its own EQ and limiter, and the speaker EQ, bass and treble apply to
both. Amazon wired the speakers the other way round from the usual left/right order, so TECHO5
swaps them back. A Bluetooth speaker always gets stereo, with or without this switch.

**Stereo can make the wake word harder to catch while music plays.** The echo canceller works from
one reference, the mix of the two speakers, so a sound panned hard to one side is canceled less
well than in mono. If the wake word gets missed over music, turn stereo back off.

## The store fills the partition

The image is only as big as its contents (about 200 MB), so it writes in seconds. The `system`
partition is 3 GB, and a second slot needs that room. Since v1.2.24 the installer grows the store to
fill it right after writing it, from TWRP, with nothing mounted. As a second chance, at every boot,
before anything else writes to the store, `/init` runs `slotctl grow` on the `system` partition:

- It does nothing once the store fills the partition, so in practice it runs once.
- It grows the filesystem online with `resize2fs`, with the root remounted read-write for the moment
  it takes, then read-only again.
- It refuses a filesystem that was not left clean, one with no room reserved for growing
  (`resize_inode`), and a partition that would need more group descriptor blocks than were reserved,
  so the layout never changes. No feature is added; the features are compared before and after.
- A failure leaves the store as it was, and the boot goes on.
- The result is in `/data/techo5-linux/grow.log`. By hand, from the rescue shell:
  `STORE=/ slotctl grow /dev/mmcblk0p21` (`mmcblk1p21` under Amazon's kernel).

What it can't protect against: a power cut during the second or two the grow takes, on a filesystem
without a journal. If that ever happens, run `e2fsck -fy /dev/block/mmcblk1p21` from TWRP, or
reinstall.

The eMMC is `mmcblk0` under TECHO5's kernel and `mmcblk1` under Amazon's and TWRP's. The partition
numbers are the same.

### The store did not grow

A unit installed before v1.2.24 on **Amazon's kernel** (`--kernel amazon`) may never have grown: that
kernel marks the store as having errors each time it mounts it, so the online grow is refused at every
boot, and `e2fsck` from TWRP doesn't help for long ([#192](https://github.com/HuskerMinion/techo5/issues/192)).
The store stays at about 200 MB, and an update fails with "the store has no room for the new slot"
(`tar: write error: No space left on device` in the log). `df -h /store` shows the size,
and `/data/techo5-linux/grow.log` says why it wasn't grown.

Grow it once from TWRP, with nothing mounted (thanks to the reporter of #192 for working this out):

```
adb shell e2fsck -fy /dev/block/mmcblk1p21
adb shell resize2fs /dev/block/mmcblk1p21
adb shell e2fsck -fn /dev/block/mmcblk1p21
adb reboot
```

The last `e2fsck` should report the filesystem clean. Afterwards the store is about 3 GB and updates
install again. Units installed with v1.2.24's installer or later are grown this way by the installer,
and the store image it writes no longer gives Amazon's kernel the reason to flag it.

### Userdata is full

TECHO5's `/data` is a folder on Fire OS's userdata partition, and an update downloads its root
filesystem (about 85 MB) there first. A unit whose userdata Fire OS left nearly full installs fine,
then fails every update with "bytes free on /data/techo5-linux". The usual cause is an update Fire
OS downloaded and never installed, in `/store/userdata/ota_package`, often over 1 GB: the update
card's message names it and its size when it is there, and the installer warns when userdata has
under 300 MB free. Deleting it is safe (Fire OS downloads it again if it's ever needed):
`rm -rf /store/userdata/ota_package/*` over SSH, then `sync`, then Install again.

## Updates

Updates work as on the other Shows: a new root filesystem goes into the slot that isn't running, on
trial for three boots, and commits itself once the daemon has run for five minutes. A slot that never
gets there is marked bad and the unit goes back to the other one; with no good slot it stays up in
the rescue environment (USB serial and RNDIS at 172.16.42.1).

- **From Home Assistant**: the daemon's update card. A release offers an athena only the rootfs keyed
  `arm-athena` in its signed manifest (published as `techo5-rootfs-athena-<version>.tar.gz`), never
  the other Shows' `arm` one, and the other Shows never take athena's.
- **By hand over SSH**: copy a rootfs to the unit and install it into the other slot:

  ```
  scp -O techo5-rootfs-athena-<version>.tar.gz root@<address>:/data/techo5-linux/
  ssh root@<address> /usr/local/sbin/slotctl install /data/techo5-linux/techo5-rootfs-athena-<version>.tar.gz
  ssh root@<address> reboot
  ```

  The athena store accepts only a rootfs made for athena (its `device.conf` says `T5_BOARD=athena`);
  anything else is refused before the other slot is emptied.
- `slotctl status`, `slotctl rollback` (mark the running slot bad, boot the other next) and
  `slotctl switch a|b` work as on the other Shows.
- Without SSH, **Roll back** in Home Assistant (the device's diagnostic entities) does what
  `slotctl rollback` does, and **Other slot** beside it shows the release it goes back to. It refuses
  unless that slot is `good`.

### Kernel updates

The athena rootfs carries the kernel it was tested with. Once a new slot has committed, it checks
the kernel on `boot`. If that's a different one, it writes the new kernel the way the installer
does, with the unit's own speaker tuning taken from `boot`, and reboots into it. So an update can
take two reboots. The second one comes about five minutes after the first, once the unit isn't
busy: it waits while an alarm or timer is ringing, while it's hearing or answering a voice request,
during a call, while music or an announcement is playing, while the wake light is on, and when an
alarm is due within 30 minutes. After two hours of waiting it only waits for a ring to stop, or for
an alarm or timer due within the minute, so a unit that is never idle still gets its kernel.

A new kernel is on trial too. It has three boots to settle: the daemon up for five minutes, with a
network address and a default route, and the sound card and backlight there. A boot that doesn't
settle within 15 minutes reboots to try again, with the same wait for the unit not to be busy. If
it never settles, the unit writes the previous kernel back (it keeps a copy in
`/data/techo5-linux/kernel`) and never tries that kernel again. A system update waits while a
kernel is on trial.

One case is treated differently: every try had everything but a network (no default route), say
because the router was down. The previous kernel still goes back, since a kernel that broke Wi-Fi
would otherwise leave the unit unreachable. But the new kernel isn't marked bad, and the unit tries
it again a day later.

- `/usr/local/bin/techo5 tools kernel status` shows where it is.
- `/usr/local/bin/techo5 tools kernel restore` puts the previous kernel back by hand and reboots,
  for a kernel that settled but doesn't work right. Run it from the USB shell.

What this can't catch: anything that stops the unit before TECHO5's boot script runs. That's a
kernel that hangs or panics early, or one that can't find the eMMC. A power cut during the second
the kernel is being written is the same. The way back from those is the way the unit was unlocked
(mtkclient). Kernels are tested on units before they are released for this reason.

Running the installer again from TWRP still works too. It keeps the name, the Home Assistant key
and the first backup.

## The boot layer (opt-in)

The boot layer is a small boot menu that runs before TECHO5: U-Boot with
[u-boot-amazon-echo](https://github.com/nuno407/u-boot-amazon-echo)'s A/B layer, built by TECHO5's
release workflow from source. It takes the kernel's place in `boot`, and each slot then brings its
own kernel (`slots/<x>/boot/boot.img` on the store). It counts each new slot's tries itself: a
release whose kernel doesn't boot, panics or hangs gets three tries, then the unit starts the other
slot again. Without it, a kernel that doesn't boot needs mtkclient to fix.

It is new, and off unless you ask for it. Try it on a unit you can open up or reflash.

**Opting in.** The unit must already run TECHO5's mainline kernel, from a release that knows the boot
layer, with the slot it runs committed (five healthy minutes after an update). Start TWRP (hold
Volume Up while it powers on), then:

```
python3 tools/install-athena.py --boot-layer
```

It changes nothing until you confirm, and then does four things, in this order:

1. saves `boot` and `misc` as they are into `backups/<serial>/boot-layer/`;
2. writes the A/B record into `misc` (32 bytes at byte 2048), with the slot running now marked good;
3. puts each slot's kernel at `slots/<x>/boot/boot.img`: the release's own kernel where the slot's
   root filesystem carries one, otherwise the kernel in `boot` the unit runs today;
4. writes U-Boot to `boot`, with the unit's speaker tuning filled in as for the kernel.

The store, the slots' files, your settings, `recovery` (TWRP) and the unlock are not touched. A slot
holding an older release that doesn't know the boot layer is marked bad in the record, so U-Boot
never starts it; the next update replaces it.

**What you see.** At power-on a menu shows both slots for 5 seconds: Volume Up or Down moves the bar,
both together start the selected slot. Without a key press the chosen slot starts. Volume Up held at
power-on still starts TWRP, and Volume Down still starts fastboot: those belong to the bootloader
before U-Boot.

**Going back.** From TWRP:

```
python3 tools/install-athena.py --boot-layer-off
```

It writes the saved `p20-boot.img` back to `boot` and clears the record. The slots keep their files;
the kernel in `boot` starts the active slot as before. By hand, from TWRP:

```
adb exec-in "dd of=/dev/block/mmcblk1p20 bs=1048576" < backups/<serial>/boot-layer/p20-boot.img
adb shell "dd if=/dev/zero of=/dev/block/mmcblk1p6 bs=32 seek=64 count=1; sync"
```

or, if TWRP doesn't start, from fastboot (hold Volume Down while it powers on):
`fastboot flash boot backups/<serial>/boot-layer/p20-boot.img`. A unit put back that way still has
the record, which does no harm; clear it from TWRP later. A normal install (`install-athena.py`
without `--boot-layer`) stops on a unit with the boot layer; with `--replace-uboot` it installs
afresh, the kernel over U-Boot, and clears the record.

`recovery` keeps TWRP, so there is no rescue kernel there: when neither slot can start, U-Boot says
so on the screen and waits, and TWRP (Volume Up at power-on) is the way back.

## The USB cable is a root shell

As on the other Shows, the USB cable gives a root shell: the USB serial console has no password,
in normal running and in rescue. Anyone who can plug into the unit can get root on it.

## The way back to Fire OS

`vendor` and `recovery` are as they were, and so is the unlock but for the boot logo in `lk` (see
below). Besides that, only `boot` and `system` changed, and their backups are `backups/<serial>/partitions/p20-boot.img` and `p21-system.img`.

From TWRP, stream each backup straight to its partition from a Git Bash, Linux or macOS shell
(PowerShell has no `<`; run each line through `cmd /c "..."`):

```
adb exec-in "dd of=/dev/block/mmcblk1p20 bs=1048576" < backups/<serial>/partitions/p20-boot.img
adb exec-in "dd of=/dev/block/mmcblk1p21 bs=1048576" < backups/<serial>/partitions/p21-system.img
```

Restore both. Fire OS's `system` doesn't start on TECHO5's kernel. **Never write `tee1`, `lk` or
the preloader**, even from a full backup. The TECHO5 boot logo can stay: only its picture in `lk` differs,
the rest of LK is unchanged.

Fire OS replaces TWRP with Amazon's recovery the first time it starts. If you want TWRP back
afterward, write `p7-recovery.img` from the same backup to `recovery` with mtkclient
(`mtk w recovery p7-recovery.img`, the unit in its download mode).

Back on Fire OS, keep the unit away from Fire OS updates if you want to come back to TECHO5 later
(for example, don't set it up on Wi-Fi, or keep it off the network). An update might remove the
unlock or TWRP. That's a guess, not something tested, but there's no reason to find out.

If the installer says the backup is not a Fire OS backup, it was made with TECHO5 already on the
unit. Its `p20-boot.img` and `p21-system.img` are TECHO5's: use the backup made before the first
install instead.

## Amazon's kernel instead

`--kernel amazon` keeps Amazon's 32-bit kernel on `boot` and writes only `system`. Use it on a unit
whose screen TECHO5's kernel doesn't drive yet, or to compare. Amazon's kernel drives every screen. TECHO5 then
uses Amazon's drivers from the `vendor` partition (mounted read-only).

```
python3 tools/install-athena.py --kernel amazon --name Kitchen
```

The same store image works under both kernels. If `boot` holds TECHO5's kernel, the installer stops:
write `p20-boot.img` back first (see the way back above). To go back to Fire OS from this path,
restore `p21-system.img` only.

## Credits

The unlock, saiyaku-athena and kaeru, is by R0rt1z2 with bengris32 and FieryFlames (jackmthws),
with thanks to nuno407 for the META mode idea:
[XDA thread](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-8-2nd-gen-2021-athena.4804958/).
The Linux port is by HuskerMinion.
