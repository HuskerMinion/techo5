# Putting TECHO5 on a Lenovo Smart Clock

This page is for the Lenovo Smart Clock, 1st gen, model **CD-24501F**, also called `sparrow`. It's a 4 inch
Google Assistant bedside clock, not an Echo. TECHO5 replaces its Android Things system with TECHO5's own
Linux, which talks to Home Assistant. Lenovo's own kernel stays.

You unlock the clock first. Then one script builds TECHO5 on your computer, backs up the clock and installs.

One warning first. It erases Android's system and your data on the clock. The installer takes a backup first
and stops if anything isn't as it expects, but a clock can still end up not starting. It's been run on two
clocks, one that still had Lenovo's Android and one that had run hand-built images. So use one you can afford
to lose, and don't unplug anything while it writes.

**Never leave the USB cable in while the clock runs.** The clock's port powers the cable too.

The screen and touch work, and so do the speaker, both microphones, the wake word, the microphone switch, the
light sensor, the volume buttons and Wi-Fi. It joins Wi-Fi on 2.4 GHz and moves to a strong 5 GHz signal
within a few minutes. There's no camera. [Bluetooth](#bluetooth) needs a module you build yourself.

## What you'll need

- The clock and its power adapter.
- A **USB-A to USB-A** cable. The clock's only port is USB-A.
- A Windows, Linux or Mac computer with Python 3 and git for the install.
- Linux or WSL (x86_64) to build TECHO5 for the clock. Releases don't carry a Smart Clock image yet.
- Home Assistant with the ESPHome integration. It's built in.

## Before you start

TECHO5 needs two things unlocked: the clock's boot loader (`seccfg`) and its verified boot (AVB). The unlocks
aren't part of TECHO5. Follow the XDA thread,
[Lenovo Smart Clock bootloader / AVB unlock](https://xdaforums.com/t/lenovo-smart-clock-bootloader-avb-unlock-firmware-region-changer-kernel-source.4130295/).

The installer can check the boot loader, and stops if it's locked. It can't check AVB, so it asks you to type
`UNLOCKED`.

## Step 1: Get the tools

Get the repository. Run every command on this page from inside it.

```
git clone https://github.com/HuskerMinion/techo5
cd techo5
```

The installer talks to the clock with [mtkclient](https://github.com/bkerler/mtkclient) by bkerler. Put the
version I used in its own Python environment:

On Debian or Ubuntu, run `sudo apt install python3-venv` first.

```
python3 -m venv ~/mtk-venv
. ~/mtk-venv/bin/activate
pip install git+https://github.com/bkerler/mtkclient@f591dcffa90684ea6e6973c373dd06a8a0a5c640
```

On Windows, use `python -m venv mtk-venv`, then `mtk-venv\Scripts\activate`, and type `python` wherever this
page says `python3`. mtkclient also needs its UsbDk driver on Windows. Its README says how.

To build on Debian or Ubuntu, install these:

```
sudo apt install git qemu-user-static binfmt-support uidmap e2fsprogs
```

Newer Ubuntu versions block the build with an AppArmor rule, and the installer says so. You can lift it until
the next restart:

```
sudo sysctl kernel.apparmor_restrict_unprivileged_userns=0
```

**On Windows**, build in WSL first. Clone the repository inside WSL too, and run this there:

```
python3 tools/install-sparrow.py --build-only
```

It prints where the image is, a file called `techo5-system-sparrow-<version>.img`. Copy it
into your Windows `techo5` folder, then add `--system <that file>` to both install commands in step 3. On Linux you skip this, and the installer builds
the image as it goes.

Want to build Bluetooth too? Read [Bluetooth](#bluetooth) before you build.

## Step 2: Learn to catch the clock

The installer talks to the clock in its boot ROM mode, and you have to catch it there. When the installer
shows an **ACTION NEEDED** box:

1. Unplug the clock's power adapter.
2. Plug the USB cable from the computer into the clock. Nothing happens yet, and that's normal.
3. Hold **Vol+** and plug the power adapter back in. Keep holding.
4. Let go when it says `found the clock`.

If nothing is found within 20 seconds, you missed it. Nothing was written. Unplug the power, wait ten seconds
and try step 3 again.

You only do this once per run. Leave both cables in after that.

## Step 3: Run the installer

Try a dry run first. It checks everything and writes nothing:

```
python3 tools/install-sparrow.py --dry-run
```

Unplug the clock's power adapter for ten seconds when it's done. Then install. `--name` is what Home Assistant
calls it:

```
python3 tools/install-sparrow.py --name Bedroom --wifi MyNetwork
```

It asks for your Wi-Fi password.

Then it goes like this:

1. It checks the partition table and the boot loader unlock, and asks about AVB.
2. It builds TECHO5 from the latest release, checked against the signed manifest.
3. It backs up the parts of the clock it needs or changes, and checks each one.
4. It takes the Wi-Fi driver and the sound tables out of that backup. They go onto this clock only.
5. It tells you what will be erased and asks you to type `ERASE`.
6. It writes TECHO5 and reads it all back. Allow about 20 minutes. **Don't unplug anything.**

If the clock doesn't answer between steps, the box tells you to catch it again.

## Step 4: Start the clock

1. Unplug the USB cable from the clock first.
2. Unplug the power adapter, then plug it back in without Vol+.

The first start takes a minute or two. **Don't unplug it until the clock face shows.** A power cut in that
time means running the installer again.

Hang on to the `backups/sparrow-<id>/` folder. It's the way back to Android, and the Home Assistant key is in
there too. Keep it private.

## Step 5: Add it to Home Assistant

Go to Settings, Devices & services. The clock shows up under Discovered. Add it and paste the key from
`backups/sparrow-<id>/home-assistant.key`.

## Updates

Releases don't carry a Smart Clock image yet, so the clock won't find updates by itself. You put a new
release on by hand, and your settings stay. SSH has to be on: use `--ssh-key` when you install, or send a key
from Home Assistant with `ssh_keys` and turn the SSH switch on.

Build on Linux or WSL, then send the root filesystem, not the store image:

```
git pull
python3 tools/install-sparrow.py --build-only
scp -O build/sparrow-rootfs-<version>.tar.gz root@<clock>:/data/techo5-linux/
ssh root@<clock> 'PATH=/usr/local/sbin:$PATH; slotctl install /data/techo5-linux/sparrow-rootfs-<version>.tar.gz && reboot'
```

The new version is on trial until it has run for five minutes. If it doesn't get there in three starts, the
clock goes back to the old one. Delete the file from the clock afterwards.

## Bluetooth

Bluetooth needs v1.6.88 or later. So far only a phone playing to the clock has
been tried.

Lenovo's kernel has no Bluetooth, so you build it yourself, on the computer that builds TECHO5, before you
build:

```
sudo apt install gcc-9-aarch64-linux-gnu bc bison flex python3
tools/linux/sparrow/build-bt-modules.sh
```

It builds one set of modules for each of Lenovo's two known kernels, from Dec 2020 and Oct 2021. The clock picks
its own at every start. The build then picks them up from `build/sparrow-bt-modules`. Without them the clock runs without Bluetooth. A
clock installed by an older copy of the installer lacks a driver too, and needs
[installing again](#installing-again).

Bluetooth Secure Connections is always off on the clock, and there is no switch for it. With it on, a Pixel and
a Galaxy phone both paired and dropped right away. If you paired a phone before this change and it won't stay
connected, forget the clock on the phone and pair again.

## Other ways to install

| Option | What it does |
| --- | --- |
| `--ssh-key ~/.ssh/id_ed25519.pub` | Turns SSH on with your public key. |
| `--for-someone-else` | No name, Wi-Fi or key. The clock starts its own setup, for the new owner. Can't be used with `--name`, `--wifi`, `--key-file` or `--ssh-key`. |
| `--let-home-assistant-add` | No Home Assistant key. Home Assistant can add the clock for 30 minutes after its first start on the network, and sets the key. Can't be used with `--key-file` or `--for-someone-else`. |
| `--full-backup` | Backs up every partition but `userdata`. About an hour. |
| `--mtk path/to/mtk.py` | Uses a checkout of mtkclient at the same commit. |
| `--avb-unlocked` | Answers the AVB question. `--force`, for scripts, needs it too. |
| `--verbose` | Shows mtkclient's own output. It always goes to `mtkclient.log` in the `build` folder. Its hint for phones doesn't fit the clock. |

## Installing again

A clock that already has TECHO5 or a hand-built image no longer has the stock files the installer needs. It
takes them from the first install's backup in `backups/`. If that folder is somewhere else, or you made the
backup by hand with mtkclient's `rl`, point at it with `--backup <folder>`. A hand-made one needs its
`gpt.bin`, so the installer can tell it came from this clock.

The clock's alarms, screens and added wake words don't survive. Save your own wake words first and add them
again on the setup page. The Home Assistant key in the backup folder is used again.

## If something goes wrong

Nothing the installer writes touches the preloader, the boot loader or Lenovo's kernel (`boot_a`), so you can
always catch the clock again.

| What happened | What to do |
| --- | --- |
| It goes to fastboot ("Android Bootloader Interface" in Device Manager) | You missed it. Unplug the power, wait ten seconds, hold Vol+ and plug it in again. |
| It can't read the eMMC ID after a stopped run | Unplug the power for ten seconds and catch it again. |
| Power or USB lost before the writing | Nothing was written. Run the installer again. |
| Power or USB lost during the writing | The clock may not start Android or TECHO5. Run the installer again. It uses the backup it already made. Or go back to Android. |
| Power or USB lost after `the A/B record in misc: written and read back` | The install is done. |

## The way back

```
python3 tools/install-sparrow.py --restore
```

Catch the clock as in step 2. It checks the backup, asks you to type `RESTORE`, writes the changed parts back
and reads them back. Allow about 40 minutes. Then unplug the USB cable, then the power, and plug the power
back in. Android starts as a new clock.

On an unlocked clock it may stay on Google's colored dots. Android has started, but the app that draws the
setup screen stops on an unlocked boot loader.

Use `--backup <folder>` for a backup kept somewhere else, and `--dry-run` to see what it would write.
`RESTORE.txt` in the backup folder has the same steps by hand.

The hardware notes and how the clock starts are in
[tools/linux/sparrow/README.md](../tools/linux/sparrow/README.md).
