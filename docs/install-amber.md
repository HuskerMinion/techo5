# Putting TECHO5 on a Lenovo Smart Display 8

This page is for the Lenovo Smart Display 8, model **SD-8501F**, also called `amber`. It's the 8 inch
Google Assistant display Lenovo sold in 2018, not an Echo. TECHO5 replaces its Android Things with TECHO5's
own Linux, which talks to Home Assistant, on TECHO5's mainline Linux 7.1 kernel (the ThinkSmart View's, with
this board's device tree). Lenovo's own boot loader stays, with lk2nd after it.

The installer starts from Lenovo's software as the unit came. It backs the unit up over the chip's
emergency download mode (EDL), unlocks its verified boot with Lenovo's own tool, and writes TECHO5. You put
the unit into the two modes it asks for, and otherwise watch. Releases don't carry a Smart Display 8 image
yet, so you build the image first.

One warning first. It erases Android's data on the unit and replaces the Android on slot A. The installer
takes a full backup first and stops if anything isn't as it expects, but a unit can still end up not
starting. So use one you can afford to lose, keep it on its power adapter, and never unplug it while the
install writes.

The screen and touch work, and so do the speaker, the microphones, the wake word, the microphone switch,
the camera and its cover, the volume buttons, the light and proximity sensor, Wi-Fi, Bluetooth (a phone
playing to it, and it playing to headphones), video and updates. The screen has
no portrait layout: TECHO5 draws it landscape, with the speaker on the left.

## What you'll need

- The Smart Display 8 and its power adapter.
- A USB **data** cable for its USB-C port, under the rubber cover at the bottom right. The plug points
  straight down, so let that end hang over a table edge.
- A Linux computer (x86_64) with Docker, `qemu-user-static` with binfmt for arm, `e2fsprogs`, Python 3,
  git and `fastboot`, and about 20 GB free.
- Home Assistant with the ESPHome integration. It's built in.

## Step 1: Get the tools

Get the repository. Run every command on this page from inside it.

```
git clone https://github.com/HuskerMinion/techo5
cd techo5
```

The installer talks to the unit with [edl](https://github.com/bkerler/edl) by bkerler, and runs Lenovo's
unlock tool, which needs pycryptodome. Put both in their own Python environment:

```
python3 -m venv ~/edl-venv
. ~/edl-venv/bin/activate
pip install git+https://github.com/bkerler/edl@1cda1a616748d608667b2d13b73a28d3197ceb45 pycryptodome
```

On Linux, stop ModemManager while you use it, or it grabs the unit:

```
sudo systemctl stop ModemManager
```

edl also needs raw USB access, and on some distributions the `qcserial` driver claims the unit in EDL
(edl then fails with `Resource busy`). lenovo-display-ha-kiosk's [Linux
notes](https://github.com/TRusselo/lenovo-display-ha-kiosk/blob/main/docs/drivers.md#linux) have a udev rule
for EDL, fastboot and adb and a setting that keeps `qcserial` off. Or run the installer with `sudo`.

## Step 2: Build the image

The root filesystem needs the helpers every image carries, built once: AirPlay 2, the video decoder
and Tailscale. [Building](building.md) says how. Then the board's parts, each
in Docker, and the store image for `system_a`:

```
tools/linux/amber/build-tools.sh       # fblogo, abmark -> inputs/amber/
tools/linux/amber/kernel/build.sh      # the kernel and device tree -> ~/techo5-amber-kbuild/out/
tools/linux/amber/lk2nd/build.sh       # lk2nd -> ~/techo5-amber-lk2nd/out/lk2nd-amber.img
DEVICE_OVERLAY=tools/linux/amber/overlay EXTRA_PACKAGES=busybox-extras \
  bash tools/linux/deploy-rootfs.sh --out build/rootfs-amber.tar.gz
MAINLINE_KERNEL=~/techo5-amber-kbuild/out/vmlinuz \
MAINLINE_DTB=~/techo5-amber-kbuild/out/apq8053-lenovo-sd-8501f.dtb \
  tools/linux/amber/mkstore.sh -r build/rootfs-amber.tar.gz -u none -k none -F \
  -o build/system_a-amber.img -w ~/amber-store
```

`-u none` leaves your unit's Lenovo files out of the image: the installer takes them from the unit's backup
and puts them on the unit itself. `-F` marks the image for a new install. `mkstore.sh`'s work directory
(`-w`) must not be on a tmpfs.

## Step 3: Put it in EDL

1. Plug the USB cable into the computer and the unit.
2. Unplug the unit's power, and leave it unplugged for about 5 seconds. A shorter break doesn't
   switch it off, and it doesn't go into EDL whatever you hold.
3. Hold **Volume Up** and **Volume Down** together and plug the power back in.
4. Let go after 3 to 5 seconds.

The screen stays blank, and the computer sees USB device `05c6:9008`. If you see the Lenovo logo, it's
starting normally: unplug the power and try again.

## Step 4: Run the installer

Try a dry run first. It reads the backup, checks everything and writes nothing:

```
python3 tools/install-amber.py --system build/system_a-amber.img \
  --lk2nd ~/techo5-amber-lk2nd/out/lk2nd-amber.img --dry-run
```

Then install. `--name` is what Home Assistant calls it:

```
python3 tools/install-amber.py --system build/system_a-amber.img \
  --lk2nd ~/techo5-amber-lk2nd/out/lk2nd-amber.img --name Kitchen --wifi MyNetwork
```

It asks for your Wi-Fi password. Leave `--wifi` off and you can pick a network on the unit's screen later.

Then it goes like this:

1. It checks the unit's partition table: a Smart Display 8's, and which slot it starts.
2. It downloads the EDL loader, and later Lenovo's unlock tool, and checks each by its checksum.
3. It backs up every partition but `userdata`, about 2.5 GB, and checks the copy. This takes several
   minutes.
4. It takes your unit's own files out of the backup: the speaker's tuning from Lenovo's app and the GPU's
   firmware.
5. It tells you what will be erased and asks you to type `ERASE`.
6. It asks you to put the unit in fastboot: unplug its power for about 5 seconds, hold **Volume Down**,
   plug the power back in, and let go after 3 to 5 seconds. It unlocks verified boot with Lenovo's tool,
   which erases `userdata`. A unit still on Lenovo's original 2018 boot loader needs Lenovo's legacy
   unlock instead, and the installer asks first.
7. It writes your settings to the start of `userdata`.
8. It writes lk2nd to `boot_a` and TECHO5 to `system_a`. If the unit started slot B, it makes slot A
   active. Then it restarts the unit.

The TECHO5 logo shows within a second, and the clock in about half a minute. The first start formats
`userdata` for TECHO5.

Hang on to the `backups/amber-<disk>/` folder. It's the way back to Lenovo's software, and the Home
Assistant key is in there too. Keep it private.

## Step 5: Add it to Home Assistant

Go to Settings, Devices & services. The unit shows up under Discovered with the name you gave it. Add it and
paste the key the installer printed. It's also in `backups/amber-<disk>/home-assistant.key`.

If you installed without Wi-Fi, pick your network on the unit's screen first.

## Updates

TECHO5's slot store is on `system_a`, with two slots. An update goes into the other slot on trial, and it's
kept once the daemon has run for five minutes with a network; otherwise the unit goes back to the old slot.
Releases don't carry this board yet, so updates are ones you build, sent over SSH. More in
[Smart Display 8 details](amber-details.md#updating-by-hand).

## Other ways to install

| Option | What it does |
| --- | --- |
| `--ssh-key ~/.ssh/id_ed25519.pub` | Turns SSH on with your public key. |
| `--for-someone-else` | No name, Wi-Fi or key. The unit starts its own setup, for the new owner. |
| `--let-home-assistant-add` | Name, Wi-Fi and SSH key as usual, but no Home Assistant key: Home Assistant can add it for 30 minutes after its first start and sets the key. |
| `--backup <folder or zip>` | A backup made before, by this installer or by [lenovo-display-ha-kiosk](https://github.com/TRusselo/lenovo-display-ha-kiosk) (its `display.zip`). The installer checks it's this unit's. |

Run it again on a unit it installed before and it installs again. TECHO5's data is erased. Pass
`--backup` with the first backup, since a backup made now wouldn't be of Lenovo's software.

## If it does not start

| What you see | What to do |
| --- | --- |
| The installer stops partway | Leave the unit on its power and run the installer again with `--backup` and the folder it made. Nothing is written before the confirm, and the backup is kept. |
| It stops waiting for fastboot | The settings are on `userdata` already. Put the unit in fastboot and run it again with `--backup`. |
| Android Things starts | The boot loader turned slot A down and started slot B. Run the installer again: it writes `boot_a` again and makes slot A active. |
| The logo and then black | lk2nd started, the kernel didn't come up. Enter fastboot and run the installer again. |
| The screen says RESCUE | No slot could start. With an SSH key, `cat /data/techo5-linux/init.log` says what happened. |
| Nothing at all | Unplug the power and the USB cable, then try again. If it stays dark, enter EDL and go back with the backup. |

From a running unit, `rebootto bootloader` over SSH opens Lenovo's fastboot.

## The way back

`RESTORE.txt` in the backup folder has the steps. In short: in EDL, write every partition of the backup
back but `userdata`, erase `userdata`, then in fastboot lock verified boot again with
`fastboot oem at-lock-vboot`, which Lenovo's Android Things needs to start. Only lock after writing the
stock backup back, never with TECHO5 on the unit. lenovo-display-ha-kiosk's `lhk restore` does all of it
from the same folder.

The steps up to the unlock follow [lenovo-display-ha-kiosk](https://github.com/TRusselo/lenovo-display-ha-kiosk)
by Tristyn Russelo, whose manual worked them out on these units. How the unit boots, its partitions and its
hardware are in [Smart Display 8 details](amber-details.md) and
[tools/linux/amber/README.md](../tools/linux/amber/README.md).
