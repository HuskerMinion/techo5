# Installing TECHO5 on a Lenovo Smart Clock (1st gen, CD-24501F)

The Lenovo Smart Clock is a 4 inch Google Assistant bedside clock on Android Things. It is not an
Amazon device. Inside is a MediaTek MT8167 with a 480x800 touch screen (used landscape), two
microphones, a TAS5805M amplifier and speaker, a light sensor, Wi-Fi and one USB-A port. TECHO5
replaces its Android system with TECHO5's own Linux, which talks to Home Assistant. Lenovo's own
kernel (`boot_a`) stays.

The installer is one Python script. It works over the SoC's boot ROM (BROM) with bkerler's mtkclient,
and only on the partition table it knows.

> **Read this first.** The installer has been run on one clock (2026-12-17), from a clock that had
> run hand-built images before. It erases Android's system and user data. It takes a backup first and
> stops if anything is not as it expects, but a clock can still end up not starting. Do it on a clock
> you can afford to lose. This is a hobby project, not a product.

Releases carry no Smart Clock image yet: the installer builds it on your computer from the release's
Show root filesystem (checked against the release's signed manifest), with the clock's few additions.

## What works

- the screen and touch;
- the speaker and both microphones, the wake word, the microphone switch;
- the volume buttons;
- Wi-Fi (2.4 GHz);
- updates into the spare of two slots in `system_a` (`slotctl`), with a rescue system.

What doesn't yet: Bluetooth and 5 GHz Wi-Fi. It has no camera. The hardware notes and how the clock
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
  with `--system`.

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

Once a connection is done the clock has to be caught again the same way; the installer says when.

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
5. says what it erases and asks once (type `ERASE`; `--force` for a script);
6. writes `vbmeta_a` (a linear table in place of verity), the store into `system_a`, a small archive
   with your settings at the start of userdata, and makes slot a the active one in `misc`; each is
   read back.

Then unplug the USB cable first, then the power adapter, and plug the power adapter back in without
Vol+. The first start formats userdata and takes a minute or two; the clock shows its name and
"Tap anywhere to begin".

Options as on the other boards: `--wifi MyNetwork` (the passphrase is asked for),
`--ssh-key ~/.ssh/id_ed25519.pub`, `--for-someone-else`, `--let-home-assistant-add`.

A clock that ran TECHO5 or a hand-built image before has no stock `system_a` left to take the Wi-Fi
driver from: pass `--backup` with the folder of a backup made before that. Its TECHO5 settings
(alarms, screens, wake words you added) are not kept, since the first start formats userdata: save
wake words of your own first and add them again on the setup page after. The name and the Home
Assistant key are kept.

### Add it to Home Assistant

ESPHome finds it. The key is in `backups/sparrow-<id>/home-assistant.key`.

## Updates

Releases carry no Smart Clock image yet, so the device's own updates find nothing for it. A newer
image built as above goes into the spare slot in `system_a` with `slotctl`
([tools/linux/sparrow/README.md](../tools/linux/sparrow/README.md)), and the clock switches to it
once it has started.

## The way back

The backup folder holds `RESTORE.txt`: write `system_a`, `vbmeta_a` and `misc` back with mtkclient,
catching the clock as above. Android then starts as a new clock (its userdata was formatted).
