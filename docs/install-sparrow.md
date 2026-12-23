# Installing TECHO5 on a Lenovo Smart Clock (1st gen, CD-24501F)

The Lenovo Smart Clock is a 4 inch Google Assistant bedside clock on Android Things. It is not an
Amazon device. Inside is a MediaTek MT8167 with a 480x800 touch screen (used landscape), two
microphones, a TAS5805M amplifier and speaker, a light sensor, Wi-Fi and one USB-A port. TECHO5
replaces its Android system with TECHO5's own Linux, which talks to Home Assistant. Lenovo's own
kernel (`boot_a`) stays.

The installer is one Python script. It works over the SoC's boot ROM (BROM) with bkerler's mtkclient,
and only on the partition table it knows.

> **Read this first.** The installer has been run on two clocks: one that had run hand-built images
> before (2026-12-17) and one that still had Lenovo's Android (2026-12-21). It erases Android's
> system and user data. It takes a backup first and stops if anything is not as it expects, but a
> clock can still end up not starting. Do it on a clock you can afford to lose. This is a hobby
> project, not a product.

Releases carry no Smart Clock image yet: the installer builds it on your computer from the release's
Show root filesystem (checked against the release's signed manifest), with the clock's few additions.
The move to 5 GHz Wi-Fi came with v1.6.87: an image built from an older release stays on 2.4 GHz.

## What works

- the screen and touch;
- the speaker and both microphones, the wake word, the microphone switch;
- the light sensor, for the screen's brightness and in Home Assistant;
- the volume buttons;
- Wi-Fi, 2.4 and 5 GHz: it joins on 2.4 GHz and moves to a strong 5 GHz radio within a few minutes;
- Bluetooth: a phone playing to the clock (see [Bluetooth](#bluetooth) below);
- updates into the spare of two slots in `system_a` (`slotctl`), with a rescue system.

It has no camera. The hardware notes and how the clock
boots are in [tools/linux/sparrow/README.md](../tools/linux/sparrow/README.md).

## Before you start: unlock the clock

TECHO5 needs the clock's bootloader unlocked (`seccfg`) and its verified boot (AVB) unlocked. Neither
is part of TECHO5: follow the XDA thread
[Lenovo Smart Clock bootloader / AVB unlock](https://xdaforums.com/t/lenovo-smart-clock-bootloader-avb-unlock-firmware-region-changer-kernel-source.4130295/).
The installer reads `seccfg` and stops if it says locked. It cannot read the AVB state, so it asks
(type `UNLOCKED`, or pass `--avb-unlocked`).

## What you need

- The clock and its power adapter.
- A **USB-A to USB-A** cable: the clock's only port is USB-A.
- This repository: `git clone https://github.com/HuskerMinion/techo5`, then `cd techo5`.
- Python 3 and [bkerler/mtkclient](https://github.com/bkerler/mtkclient) (GPL-3.0) at the commit this
  was done with, in a venv:
  `pip install git+https://github.com/bkerler/mtkclient@f591dcffa90684ea6e6973c373dd06a8a0a5c640`
  (or a checkout of that commit, given with `--mtk path/to/mtk.py`). On Windows, mtkclient needs its
  UsbDk driver, as its README says.
- To build the image: Linux or WSL (x86_64) with `qemu-user-static` (binfmt for arm), `uidmap`,
  `e2fsprogs` and `git`. On Windows, build in WSL with `--build-only`, then install from Windows
  with `--system`. Newer Ubuntu versions block the build with an AppArmor rule. The installer says so
  before it starts. Build on another computer with `--build-only`, or lift the rule until the next
  restart: `sudo sysctl kernel.apparmor_restrict_unprivileged_userns=0`.

## Catching the clock in BROM

Every connection to the clock starts the same way. The USB cable alone does not start the clock, and
nothing shows on the computer with only the cable in.

1. Unplug the clock's power adapter. Plug the USB cable from the computer into the clock.
2. Start the installer (it waits for the clock).
3. Hold **Vol+** and plug the power adapter in. Keep holding a few seconds.

The clock shows on the computer as a MediaTek port (MT65xx, or UsbDk on Windows) for a few seconds,
and mtkclient catches it there. Missed, it goes on to fastboot ("Android Bootloader Interface" in
Device Manager): unplug the power adapter, wait ten seconds, and do step 3 again. A miss writes
nothing.

You catch the clock once. After each connection it stays on USB in download mode, and the
installer's next connection takes it up there, so leave both cables in. If the clock does not answer
within 45 seconds, nothing has been sent: the installer stops looking, shows an ACTION NEEDED box
(unplug the power adapter, then catch it again), and only starts looking again once you have
unplugged it.

If you stopped an earlier run and the next one can't read the clock's eMMC ID, unplug the power
adapter for ten seconds and catch the clock again.

Each step you have to do is in an ACTION NEEDED box. While it writes, the installer says DO NOT
UNPLUG ANYTHING and shows one progress line; mtkclient's own output (including its hint for phones,
which does not fit the clock) goes to `mtkclient.log` in the work folder, or to the screen too with
`--verbose`.

## Install

```
python3 tools/install-sparrow.py --dry-run
python3 tools/install-sparrow.py --name Bedroom
```

The dry run makes every check and writes nothing. The install then:

1. reads the partition table and `seccfg` (the clock must be unlocked);
2. builds the store image (or takes yours with `--system`);
3. backs up `system_a`, `vbmeta_a`, `oem_a`, `misc`, `seccfg`, `boot_a` and the partition table into
   `backups/sparrow-<id>/`, each checked by size and SHA-256 (`--full-backup` reads every partition
   but userdata);
4. takes the clock's own files out of the backup: its Wi-Fi driver from stock `system_a`, and the
   amplifier and microphone tables from Lenovo's OEM app. They go onto this clock only, never into an
   image;
5. says what it erases and asks once (type `ERASE`; `--force` for a script, which needs
   `--avb-unlocked` too);
6. checks the backup against its SHA256SUMS again, then writes the store into `system_a`,
   `vbmeta_a` (a linear table in place of verity) and a small archive with your settings at the
   start of userdata, and reads each back whole. Only once all three read back as written does it make slot a
   the active one in `misc`. A write that fails stops the run there.

Every connection checks that it reached the same clock as the first (by the eMMC's CID) before it
runs anything. The installer also checks that mtkclient is at the pinned commit (a checkout's git
HEAD, or the commit pip recorded); if nothing records it, it says so and goes on. Reading back the
store takes as long as writing it: allow about 20 minutes for the write step.

Then unplug the USB cable first, then the power adapter, and plug the power adapter back in without
Vol+. The first start formats userdata and takes a minute or two; the clock shows its name and
"Tap anywhere to begin".

Options as on the other boards: `--wifi MyNetwork` (the passphrase is asked for),
`--ssh-key ~/.ssh/id_ed25519.pub`, `--for-someone-else`, `--let-home-assistant-add`.

A clock that ran TECHO5 or a hand-built image before has no stock `system_a` left to take the Wi-Fi
driver from: pass `--backup` with the folder of a backup made before that. A backup made by hand
with mtkclient (`rl`) needs its `gpt.bin`: the installer takes it only if its disk GUID is this
clock's. Its TECHO5 settings
(alarms, screens, wake words you added) are not kept, since the first start formats userdata: save
wake words of your own first and add them again on the setup page after. The name and the Home
Assistant key are kept.

### Add it to Home Assistant

ESPHome finds it. The key is in `backups/sparrow-<id>/home-assistant.key`.

### Bluetooth

Lenovo's kernel has no Bluetooth stack, so the image needs one built for it. Before the install, run
`tools/linux/sparrow/build-bt-modules.sh` where the image is built (it compiles that kernel's source
and wants `gcc-9-aarch64-linux-gnu`): the installer's build then takes the modules it leaves in
`build/sparrow-bt-modules`. An image built without them runs without Bluetooth.

If a phone pairs and drops after a second, turn off **Bluetooth Secure Connections**, forget the clock on
the phone and pair again ([setup.md](setup.md)). A Galaxy Z Flip7 did that once here and stayed with it off.

## Updates

Releases carry no Smart Clock image yet, so the device's own updates find nothing for it. A newer
release goes in by hand, into the spare slot in `system_a`, with your settings kept. Build it where you
built the image (Linux or WSL), then send the root filesystem the build leaves in `build/`, not the
store image:

```
python3 tools/install-sparrow.py --build-only
scp -O build/sparrow-rootfs-<version>.tar.gz root@<clock>:/data/techo5-linux/
ssh root@<clock> 'PATH=/usr/local/sbin:$PATH; slotctl install /data/techo5-linux/sparrow-rootfs-<version>.tar.gz && reboot'
```

(SSH needs `--ssh-key` at install time, or a key sent from Home Assistant with `ssh_keys` and the SSH
switch on.) The new slot is on trial until the daemon has run for five minutes; if it doesn't get there
in three starts, the clock goes back to the old one. Delete the file from the clock afterwards.

## If the power or USB is lost during the install

Nothing the installer writes touches the clock's preloader, its bootloader or `boot_a`, so the clock
can always be caught in BROM again, whatever state it was left in:

- Lost before the write step: nothing was written. Run the installer again.
- Lost during the write step: `misc` is written last and only after the rest has read back, so the
  clock was not yet pointed at TECHO5. It may not start Android either (its `system_a` may be half
  written). Catch it again and run the installer again: it takes the backup it already made, and
  writes everything from the start. Or go back to Android as below.
- Lost after "the A/B record in misc: written and read back": the install is done.

## The way back

```
python3 tools/install-sparrow.py --restore
```

catches the clock as above, checks the backup against its SHA256SUMS, and writes `system_a`,
`vbmeta_a` and `misc` back, then blanks the start of userdata, as the AVB unlock leaves it, so Android
formats it. Only slot a is written back, so `misc` is written with slot a the active one, whichever
slot the backup had active (on a clock that has been modded before, it may have been b). Each part
is read back whole, and `misc` is written only once `system_a` and `vbmeta_a` have read back as
written. Allow about 40 minutes (the whole of `system_a` both ways). Android then starts as a new
clock. On an unlocked clock it may stay on Google's coloured dots: Android has started (its slot is
marked successful), but the Cast app that draws the setup screen stops on an unlocked bootloader. `--backup <folder>` takes a backup made
elsewhere; `--dry-run` shows what it would write. `RESTORE.txt` in the backup folder has the same
steps by hand with mtkclient (`--noreconnect`).
