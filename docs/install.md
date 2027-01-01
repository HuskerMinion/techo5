# Echo Show 5 and Show 8: the details

This page goes with [Putting TECHO5 on an Echo Show](show-quick-start.md). Start there. You don't need this page
for a normal install. It has the other ways to install, every step by hand, and how to get out of trouble.

It covers the Echo Show 5 2nd gen (`cronos`), the Echo Show 5 1st gen (`checkers`) and the Echo Show 8 1st gen
(`crown`). The Show 8 2nd gen has [its own guide](install-athena.md).

`<serial>` is the Show's serial from `adb devices`, and `<address>` is its IP address. `<version>` is a release,
such as `v1.6.87`.

- [Unlock the bootloader first](#unlock-the-bootloader-first)
- [Straight from TWRP, without starting LineageOS](#straight-from-twrp-without-starting-lineageos)
- [Installing from a running LineageOS](#installing-from-a-running-lineageos)
- [Changing the Wi-Fi over USB](#changing-the-wi-fi-over-usb)
- [By hand](#by-hand)
- [The microphone mute](#the-microphone-mute)
- [Updating the boot image](#updating-the-boot-image)
- [Radio](#radio)
- [If the install stops at the slot store](#if-the-install-stops-at-the-slot-store)
- [The 2nd gen Show 5 on Linux 6.18](#the-2nd-gen-show-5-on-linux-618)
- [The 1st gen Show 5 on Linux 6.18](#the-1st-gen-show-5-on-linux-618)
- [Troubleshooting](#troubleshooting)
- [Going back to LineageOS](#going-back-to-lineageos)

## Unlock the bootloader first

A Show that runs LineageOS isn't always unlocked. The unlock is a separate exploit, not
`fastboot flashing unlock`. [Step 1 of the guide](show-quick-start.md#step-1-unlock-it) has the link for each
Show. If the bootloader is still locked, the installer stops at the first write:

```
FAILED (remote: 'the command you input is restricted on locked hw')
```

### Unlocked before v2.0.0?

This is only for the Show 5 2nd gen. If you unlocked it with an older amonet-cronos, flash
`amonet-cronos-v2.0.1.zip` in TWRP and run the installer again.

If the Show already runs TECHO5, don't run `install-show.py` again. Flash `amonet-cronos-v2.0.1.zip` in TWRP, then put
the Show in fastboot and write TECHO5's boot image back, from the release the Show runs:

```
fastboot flash boot techo5-boot-<version>.img
fastboot continue
```

The Linux 6.18 installer needs this when it says the boot partition starts with a microloader. Nobody has told us yet
that they tried it.

You have the old unlock if TWRP is version 3.2.3, if `fastboot getvar product` says `CHECKERS`, or if
`adb reboot recovery` from TWRP starts Android. After the update, TWRP is 3.7.0, and fastboot says
`product: CRONOS` and `unlock_status: true`.

The installer checks for this on a Show 5 2nd gen, and stops if it finds another version. `--any-unlock` skips
the check. Nobody has tested that. A wrong version fails with `image is not a boot image`. Nothing is written
then, and `fastboot continue` starts the Show again.

## Straight from TWRP, without starting LineageOS

This is what [the guide](show-quick-start.md) does. Here's what happens, in order:

1. It checks that the zip is for your Show, and that it's the **2026-09-04** build.
2. It saves the Show's small partitions to `backups/<serial>/partitions/`: the bootloader, the logo and the rest.
3. It downloads the release and checks the signature. Then it asks you once.
4. It formats userdata, which erases what Fire OS kept there. It installs the LineageOS zip for its drivers, and
   checks that the Wi-Fi driver fits TECHO5's kernel.
5. It replaces Amazon's boot logo with TECHO5's. If that doesn't read back right, it puts the saved one back.
   `--amazon-logo` keeps Amazon's.
6. It flashes the boot image, erases the system partition, installs TECHO5 there and waits for the first boot.

`--wifi` asks for the password and sends the Show only a key made from it. Leave `--wifi` out, and the Show opens
its own Wi-Fi page a little after it starts.

## Installing from a running LineageOS

This works too, if your Show already runs LineageOS 18.1. It has to be the **2026-09-04** build: `cronos` v0.4,
`checkers` v0.7 or `crown` v0.5. Check with this, which should say `4.9.337-g8d928c5176cc`:

```
adb shell uname -r
```

1. Join your Wi-Fi in LineageOS. TECHO5 uses the network it saved.
2. Go to Settings → About and tap Build number seven times. Then turn on **USB debugging** in Developer options.
   Turn on **Rooted debugging** too, so the installer can back up LineageOS's boot image.
3. Run the installer. The first command only checks and downloads:

```
python3 tools/install-show.py --dry-run
python3 tools/install-show.py
```

It asks what to call the Show, shows a summary, and asks once before it erases LineageOS.

### Other options

| Option | What it does |
| --- | --- |
| `--serial <serial> --name "Kitchen" --force` | Asks nothing, for scripts |
| `--ssh-key ~/.ssh/id_ed25519.pub` | Turns on SSH with your key |
| `--release v1.6.87` | Installs that release instead of the newest |
| `--boot`, `--rootfs` | Uses files you [built yourself](building.md) |
| `--for-someone-else`, `--let-home-assistant-add` | See [Getting started](getting-started.md#giving-a-device-to-someone-else) |

On Windows, use Command Prompt or PowerShell. In Git Bash, put `winpty` in front of the command, or it can't ask
for your Wi-Fi password.

## Changing the Wi-Fi over USB

Is the Show running TECHO5, but on the wrong Wi-Fi? Connect it by USB and run:

```
python3 tools/show-wifi.py "<wifi-name>"
```

It asks for the password, replaces the saved networks, restarts the Show and tells you whether it joined.

## By hand

These are the installer's steps, typed. Your Show has to run the LineageOS build above. **Step 4 erases it.**
Keep it on mains power the whole time.

On Windows, use Git Bash and run `export MSYS_NO_PATHCONV=1` first. If more than one device is plugged in, check
`adb devices -l` so you're sure which one you mean.

### 1. Download the files

From the [release](https://github.com/HuskerMinion/techo5/releases), download
`techo5-rootfs-<version>.tar.gz` and the boot image for your Show:

| Show | Boot image |
| --- | --- |
| Show 5 2nd gen | `techo5-boot-<version>.img` |
| Show 5 1st gen | `techo5-boot-checkers-<version>.img` |
| Show 8 1st gen | `techo5-boot-crown-<version>.img` |

The boot image rarely changes. If the newest release doesn't have one for your Show, take it from the newest
earlier release that does.

### 2. Copy the root filesystem over

```
adb -s <serial> push techo5-rootfs-<version>.tar.gz /sdcard/Download/
adb -s <serial> shell md5sum /sdcard/Download/techo5-rootfs-<version>.tar.gz   # compare with your copy
```

### 3. Flash the boot image

```
adb -s <serial> reboot bootloader
fastboot devices                                  # exactly the Show you mean
fastboot -s <serial> flash boot <your boot image>
fastboot -s <serial> continue
```

The Show starts TECHO5's rescue system. The screen says **RESCUE**, or shows color bars on an older boot image.
That's where you want it.

Open its USB console at 115200 baud, and press Enter to get a `#`:

| Your computer | How to open it |
| --- | --- |
| Windows | Find "USB Serial Device (COMn)" in Device Manager, and open that port in PuTTY as Serial |
| Linux | `screen /dev/ttyACM0 115200` |
| Mac | `screen /dev/cu.usbmodem* 115200` |

There's no SSH here on a first install. The released boot image doesn't have a key in it, on purpose: everybody
would have the same one. If you'd rather use SSH, [build a boot image](building.md) with your own key.

### 4. Make the store and install

Type this in the rescue system:

```
touch /tmp/stay                                   # keep the rescue system up
cat /proc/idme/serial                             # the Show you mean
mkdir -p /data/techo5-linux
tar -cf /data/techo5-linux/vendor.tar -C /android/system vendor   # this Show's drivers
tar -tf /data/techo5-linux/vendor.tar | grep mt76x8_wlan.ko       # must list the Wi-Fi driver
```

**Only go on if the last line listed the Wi-Fi driver.** The next part erases the only other copy. If it listed
nothing, stop and open an issue.

```
umount /android
PATH=/usr/local/sbin:$PATH
slotctl mkstore /dev/mmcblk0p12 --i-know-this-erases-it
tar -xf /data/techo5-linux/vendor.tar -C /store
STORE=/store slotctl install /data/media/0/Download/techo5-rootfs-<version>.tar.gz
[ -e /store/slots/a/vendor/lib/modules/mt76x8_wlan.ko ] || { mkdir -p /store/slots/a/vendor && cp -a /store/vendor/. /store/slots/a/vendor/; }
rm /data/techo5-linux/vendor.tar
STORE=/store slotctl status                       # slot a: trial 3
```

### 5. Set its name and key

```
mkdir -p /data/misc/techo5
printf 'Kitchen\n' > /data/misc/techo5/name
umask 077; head -c 32 /dev/urandom | base64 > /data/misc/techo5/psk; cat /data/misc/techo5/psk
sync
```

The last value it prints is the key for Home Assistant. Keep it.

Did you build the boot image with your own key? Run these too, or SSH stops when TECHO5 starts. Skip the
`printf` line if the Show already has a `state.json`:

```
mkdir -p -m 700 /data/misc/techo5/ssh
cp /root/.ssh/authorized_keys /data/misc/techo5/ssh/authorized_keys
chmod 600 /data/misc/techo5/ssh/authorized_keys
printf '{"security":{"ssh":true}}\n' > /data/misc/techo5/state.json
sync
```

### 6. Start TECHO5

A plain `reboot` does nothing here. Use this:

```
/bin/busybox.static reboot -f
```

If the screen stops at "hacked fastboot", run `fastboot -s <serial> continue` on your computer. After five minutes
of running well, the slot is kept. Then [add it to Home Assistant](getting-started.md#after-installing-every-device).

## The microphone mute

**Show 5 2nd gen:** there are two mutes, and it works the same as on the
[Show 8 2nd gen](athena-details.md#the-microphone-mute).

- The button is a hardware mute, with the red light. Only the button turns it off again. Home Assistant and the
  screen can't.
- The switch in Home Assistant or on the screen is a software mute. The red light stays off, and the screen says
  **MICROPHONE OFF**. It's kept over a restart.
- If both are on, pressing the button to unmute turns off both.

For a mute that nothing on the device can undo, use the button. The camera goes off with either one.

**Echo 4th gen, Echo Dot 3rd to 5th gen, Echo Pop and Echo Input:** the same two mutes. The ring (the Echo Input's
one light) shows either one.

**Show 5 1st gen and Show 8 1st gen:** the same two mutes. If only the software mute is on, a tap of the button
turns it off, and the next tap is a hardware mute. Holding the button for half a second or more is a hardware mute
right away.

## Updating the boot image

Updates from Home Assistant don't change the boot image, which holds the kernel. You rarely need a new one. The
release notes say when there is one, and what it fixes.

| You have | You need a newer boot image if |
| --- | --- |
| Any of these Shows, installed with v1.6.65 or older | It restarts by itself, or the microphones stop working ([#917](https://github.com/HuskerMinion/techo5/issues/917)) |
| Show 5 1st gen or Show 8, from before v1.2.10 | It stops at the logo when headphones are plugged in |
| Show 5 1st gen or Show 8, from before v1.0.1 | The camera stays off after a quick tap to unmute |

Turn on **SSH** in Home Assistant. Then, from the folder with the image:

```
scp -O <the boot image> root@<address>:/tmp/boot.img
ssh root@<address>
```

On the Show, check that the image is for this board and that the checksum matches the release's `SHA256SUMS`:

```
grep -o 'androidboot.product=[a-z]*' /proc/cmdline
sha256sum /tmp/boot.img
```

If both are right, write it and restart. Don't pull the power while it writes:

```
p=$(grep -l '^PARTNAME=boot$' /sys/class/block/mmcblk0p*/uevent); p=/dev/$(basename $(dirname $p))
[ -b "$p" ] && dd if=/tmp/boot.img of=$p bs=1M conv=fsync && sync && reboot
```

Your settings stay. To go back, do the same with the older image. If the Show doesn't start, flash the older one
with fastboot, as in [step 3](#3-flash-the-boot-image).

This is for a Show on the 4.9 kernel. On Linux 6.18, the kernel comes with the updates.

## Radio

Radio has its own page now: [Radio](radio.md).

## If the install stops at the slot store

The Show isn't lost. It's in TECHO5's rescue system, and the screen says **RESCUE** or shows color bars. The
installer's message says whether anything was erased.

**Nothing was erased yet?** The easy way is to put LineageOS back and start over:

```
fastboot flash boot backups/<serial>/boot-lineage.img
```

If it stopped because it couldn't open the console, fix that first. On Linux it's the `dialout` group or
ModemManager ([Set up your computer](getting-started.md#set-up-your-computer-once)).

**The system partition was erased, or might be?** Finish by hand. Open the Show's USB console, as in
[step 3](#3-flash-the-boot-image). The port can have another name after a restart.

If the Show restarted by itself, run these first and put what they print in an issue. The installer may have saved
the same thing in `backups/<serial>/slot-store-restart.txt`.

```
mount -t pstore pstore /sys/fs/pstore 2>/dev/null
cat /sys/fs/pstore/console-ramoops* /proc/last_kmsg 2>/dev/null | tail -200
tail -100 /data/techo5-linux/rescue.log
```

1. Keep the rescue environment up, and see how far it got:
   ```
   touch /tmp/stay
   PATH=/usr/local/sbin:$PATH
   STORE=/store slotctl status; ls /store; ls -la /data/techo5-linux /data/media/0/Download
   ```
2. If `slotctl status` says there is no store (no `/store/.techo5-store`), the store was not made yet,
   and the system partition is not erased. See whether the vendor tree was saved, and whether
   LineageOS's copy is still there to save it from:
   ```
   ls -l /data/techo5-linux/vendor.tar
   ls /android/system/vendor/lib/modules/mt76x8_wlan.ko
   ```
   If there is no `vendor.tar` but the driver is listed under `/android`, the install stopped before
   saving it (for example, it timed out waiting for the console). Save it now:
   ```
   mkdir -p /data/techo5-linux
   tar -cf /data/techo5-linux/vendor.tar -C /android/system vendor
   ```
   Run that `tar -cf` line only when there is no `vendor.tar`: over one that is there, it would
   overwrite the saved copy, which may be the only one left. If neither is there, stop here and open
   an issue with what step 1 printed.

   Then check that the saved vendor tree is this unit's and whole: the serial is the unit you mean,
   and the list shows the Wi-Fi driver.
   ```
   cat /proc/idme/serial
   tar -tf /data/techo5-linux/vendor.tar | grep mt76x8_wlan.ko
   ```
   If it does, make the store (this erases the system partition), then go on with step 3:
   ```
   umount /android 2>/dev/null
   slotctl mkstore /dev/mmcblk0p12 --i-know-this-erases-it
   ```
   If `vendor.tar` doesn't list the driver, don't make the store: stop here and open an issue with
   what step 1 printed.
3. If `/store` has no `vendor` folder, put this unit's vendor tree there from the copy the installer
   kept:
   ```
   tar -xf /data/techo5-linux/vendor.tar -C /store
   ls /store/vendor/lib/modules/mt76x8_wlan.ko
   ```
4. Install the release into slot a (it takes a few minutes; use the file name `ls` showed), and give slot
   a the vendor tree. If `slotctl status` in step 1 already showed slot a with a state (`slot a: trial 3`, not
   `none`), skip the `slotctl install` line; `slot a: none` is an install that was cut off, so run it.
   ```
   STORE=/store slotctl install /data/media/0/Download/techo5-rootfs-<version>.tar.gz
   [ -e /store/slots/a/vendor/lib/modules/mt76x8_wlan.ko ] || { mkdir -p /store/slots/a/vendor && cp -a /store/vendor/. /store/slots/a/vendor/; }
   rm -f /data/techo5-linux/vendor.tar
   STORE=/store slotctl status
   ```
5. Write the unit's name and Home Assistant key as [step 5](#5-set-its-name-and-key) does.
   The installer keeps the key in `backups/<serial>/home-assistant.key`; use that one, so Home Assistant
   keeps the device:
   ```
   mkdir -p /data/misc/techo5
   printf 'Kitchen\n' > /data/misc/techo5/name
   (umask 077; printf '%s\n' '<the key from home-assistant.key>' > /data/misc/techo5/psk)
   sync
   ```
6. Restart, and add it to Home Assistant as after any install:
   ```
   /bin/busybox.static reboot -f
   ```
   If the screen then stops at "hacked fastboot", run `fastboot -s <serial> continue` on the computer.
   After five healthy minutes the slot keeps itself (`slotctl status` shows `good`).

## The 2nd gen Show 5 on Linux 6.18

A 2nd gen Show 5 (`cronos`) running TECHO5 on 4.9 can move to TECHO5's own Linux 6.18 kernel with
`tools/install-cronos618.py` (hardware video and the GPU, the same TECHO5 otherwise). The 4.9 system
stays on the unit beside it, and the installer keeps the unit's 4.9 boot image in its backup folder
(`backups/<serial>/way-back-4.9.img`) and on the unit, so there are always ways back.

SSH has to be on first, with your key. Install with `--ssh-key`, or send your key from Home Assistant with
`ssh_keys` and turn on the SSH switch. This installer's own `--ssh-key` takes the private key.

The ways back:

- **From 6.18, any time:** `techo5 tools kernel restore --to-4.9`. The unit restarts into its 4.9
  system and remembers that you chose 4.9: no update moves it to 6.18 by itself.
- **Back to 6.18 later:** on 4.9, `techo5 tools kernel restore --to-6.18`. It puts back the 6.18 kernel
  from the 6.18 system still on the unit, on trial, and restarts: if 6.18 does not settle within three
  starts, the unit goes back to 4.9 by itself. The 4.9 system is the release the unit had when it moved
  to 6.18; if it is older than v1.6.85, it has no `--to-6.18` yet, so run the 6.18 system's own copy:
  ```
  S=$(cat /store/active618 2>/dev/null || echo 618); /store/slots/$S/usr/local/bin/techo5 tools kernel restore --to-6.18
  ```
  If no 6.18 system is left on the unit, run the installer
  again: on a unit where you chose 4.9 it asks you to type `CHOOSE-6.18` first (`--choose-618` in a
  script), and clears that choice once 6.18 answers. If 6.18 did not answer before the installer ended, it
  prints a `--finish-choice` command: run it once the unit is on 6.18, and it clears the choice after
  checking that it is the same unit.
- **During the install, before the switch or while 4.9 still answers:**
  `python3 tools/install-cronos618.py --host <address> --ssh-key ~/.ssh/<your key> --abort`.

On 6.18, "restart into recovery" or "into the bootloader" is a plain restart.

An Echo Spot has its own guide: [Moving an Echo Spot to Linux 6.18](spot-618.md).

### If your hardware isn't supported yet

Show 5s don't all have the same parts. The installer reads yours before it writes anything: the screen, board
revision, CPU supply, speaker amp, microphones, light sensor, camera and touch chip.

| Result | What it means | What you can do |
| --- | --- | --- |
| Tested | It runs on a real Show 5. | Install. |
| Built, not tested | 6.18 has what the part needs, but nobody has run it. | Install as a tester, if you want to. |
| Not supported | 6.18 can't use it, or it isn't safe to try. | Stay on 4.9 and open an issue. |

The CPU supply is never tried: a wrong guess there can damage the unit. The Show only says which one it has
for a while after it starts. If the installer can't find it, restart the Show and run the installer again within
a few minutes.

To see your results without writing anything:

```
python3 tools/install-cronos618.py --host <address> --ssh-key ~/.ssh/<your key> --dry-run
```

To test a part that is built but not tested, run it without `--dry-run`. It tells you what could go wrong and
asks you to type `UNTESTED`. In a script, pass `--untested-parts` instead.

Nothing is erased. Your 4.9 system stays on the unit. To go back, run this on the Show:

```
techo5 tools kernel restore --to-4.9
```

If 6.18 never answers, use `--abort`, or the [rescue](#cronos-618-rescue) if the screen stays dark.

Please tell us how it went, worked or not. Check that it starts, the screen and touch work, it plays sound and
hears you, stays on Wi-Fi, takes an update from Home Assistant and comes back after a restart.

[Open an issue](https://github.com/HuskerMinion/techo5/issues/new) and paste the text of `parts-report.txt`
into it. It is in your `backups` folder, in the folder for your Show. Don't paste what the terminal printed:
it can show your serial number. The installer also prints a link with the form filled in. A dry run saves no
file, so paste only the report it prints.

<a id="cronos-618-rescue"></a>
### If 6.18 does not start (rescue)

A 6.18 trial counts a try only once the system has started, and a system that starts but never settles
goes back to 4.9 by itself after three tries. A screen that stays dark, or a unit that keeps restarting
before the system starts, does not fix itself. Then:

1. Connect the Show's micro-USB port to your computer with a data cable.
2. Unplug the Show's power. Hold **Volume Down** alone, and plug the power back in while you hold it,
   until the screen shows `=> FASTBOOT mode`. `fastboot getvar product` should answer `CRONOS`.
3. Write the 4.9 boot image back and start it:
   ```
   fastboot flash boot backups/<serial>/way-back-4.9.img
   fastboot continue
   ```
   Use `fastboot continue`, not `fastboot reboot`: on this bootloader a reboot lands in fastboot again.
   If that image is missing, `backups/<serial>/boot-p9-full.img` (the whole 16 MiB partition, kept by the
   installer) works the same way.
4. Once 4.9 answers on the network: `python3 tools/install-cronos618.py --host <address> --ssh-key ~/.ssh/<your key> --abort`, so
   the unit's records say it is on 4.9 again.

If fastboot does not come up at all, the unlock's own recovery (see
[Unlock the bootloader first](#unlock-the-bootloader-first)) is the last way back.

## The 1st gen Show 5 on Linux 6.18

A 1st gen Show 5 (`checkers`) running TECHO5 on 4.9 can move to TECHO5's own Linux 6.18 kernel with
`tools/install-checkers618.py`. It's optional, and it comes with v1.6.88 or later. The 4.9 system stays on the
Show beside 6.18, so you can go back.

Turn on SSH first, with your key. Send your key from Home Assistant with the
[ssh_keys action](actions.md#set-the-ssh-authorized-keys) and turn on the SSH switch. The installer's own
`--ssh-key` takes the private key.

Do a dry run first. It checks the Show and writes nothing:

```
python3 tools/install-checkers618.py --host <address> --ssh-key ~/.ssh/<your key> --dry-run
```

Then run it without `--dry-run`. It keeps the Show's own 4.9 boot image on your computer, in
`backups/<serial>/`, and on the Show. Keep that folder.

6.18 has run on one 1st gen Show 5. These Shows don't all have the same screen glass and board revision, so the
dry run may say **Built, not tested** for yours. That means 6.18 has what the part needs, but nobody has run it.
To go on, type `UNTESTED` when the installer asks, or pass `--untested-parts` in a script.
[If your hardware isn't supported yet](#if-your-hardware-isnt-supported-yet) explains the results. If you try
one, please tell us how it went.

| To go | Do this |
| --- | --- |
| Back to 4.9, from 6.18 | On the Show: `techo5 tools kernel restore --to-4.9` |
| To 6.18 again | Run the installer again. `restore --to-6.18` is for the 2nd gen only. The installer asks you to type `CHOOSE-6.18`, or takes `--choose-618` in a script. If it prints a `--finish-choice` command, run that once the Show is on 6.18. |
| Back during the install, while 4.9 still answers | `python3 tools/install-checkers618.py --host <address> --ssh-key ~/.ssh/<your key> --abort` |

<a id="checkers-618-rescue"></a>
### If 6.18 does not start on a 1st gen Show 5 (rescue)

A system that starts but never settles goes back to 4.9 by itself after three tries. A screen that stays
dark, or a unit that keeps restarting before the system starts, does not fix itself. Then:

1. Connect the Show's micro-USB port to your computer with a data cable.
2. Unplug the Show's power. Hold **Volume Down** alone, and plug the power back in while you hold it. Keep
   holding until `fastboot devices` lists the Show. `fastboot getvar product` should answer `checkers`, in
   capitals or not.
3. Write the 4.9 boot partition back. This is the whole 16 MiB, kept by the installer:
   ```
   fastboot flash boot backups/<serial>/boot-p9-full.img
   ```
4. Unplug the power, wait 10 seconds, and plug it in with no button held. Don't use `fastboot reboot` or
   `fastboot continue`: neither was tried on this model.
5. Once 4.9 answers on the network:
   `python3 tools/install-checkers618.py --host <address> --ssh-key ~/.ssh/<your key> --abort`, so the unit's
   records say it is on 4.9 again.

If fastboot does not come up, use the unlock's own recovery (TWRP). Unplug the power, hold **Volume Up** alone,
and plug the power back in. Keep holding until `adb devices` lists the Show as `recovery`. Then:

```
adb push backups/<serial>/boot-p9-full.img /tmp/boot.img
adb shell "dd if=/tmp/boot.img of=/dev/block/mmcblk0p9 bs=65536 conv=fsync"
adb shell "sync; echo 3 > /proc/sys/vm/drop_caches; sha256sum /tmp/boot.img /dev/block/mmcblk0p9"
```

The two sums must be the same. If they are not, don't restart: run the last two commands again. Then go on
with step 4 above.

## The 1st gen Show 8 on Linux 6.18

A 1st gen Show 8 (`crown`) running TECHO5 on 4.9 can move to TECHO5's own Linux 6.18 kernel with
`tools/install-crown618.py`. It's optional, and it comes with v1.6.90 or later. The 4.9 system stays on the
Show beside 6.18, so you can go back.

Turn on SSH first, with your key. Send your key from Home Assistant with the
[ssh_keys action](actions.md#set-the-ssh-authorized-keys) and turn on the SSH switch. The installer's own
`--ssh-key` takes the private key.

Do a dry run first. It checks the Show and writes nothing:

```
python3 tools/install-crown618.py --host <address> --ssh-key ~/.ssh/<your key> --dry-run
```

Then run it without `--dry-run`. It keeps the Show's own 4.9 boot image on your computer, in
`backups/<serial>/`, and on the Show. Keep that folder.

6.18 has run on several 1st gen Show 8s, with three different screens. These Shows don't all have the same screen glass and board revision, so the
dry run may say **Built, not tested** for yours. That means 6.18 has what the part needs, but nobody has run it.
To go on, type `UNTESTED` when the installer asks, or pass `--untested-parts` in a script.
[If your hardware isn't supported yet](#if-your-hardware-isnt-supported-yet) explains the results. If you try
one, please tell us how it went.

| To go | Do this |
| --- | --- |
| Back to 4.9, from 6.18 | On the Show: `techo5 tools kernel restore --to-4.9` |
| To 6.18 again | Run the installer again. `restore --to-6.18` is for the 2nd gen Show 5 only. The installer asks you to type `CHOOSE-6.18`, or takes `--choose-618` in a script. If it prints a `--finish-choice` command, run that once the Show is on 6.18. |
| Back during the install, while 4.9 still answers | `python3 tools/install-crown618.py --host <address> --ssh-key ~/.ssh/<your key> --abort` |

<a id="crown-618-rescue"></a>
### If 6.18 does not start on a 1st gen Show 8 (rescue)

A system that starts but never settles goes back to 4.9 by itself after three tries. A screen that stays
dark, or a unit that keeps restarting before the system starts, does not fix itself. Then:

1. Connect the Show's micro-USB port to your computer with a data cable.
2. Unplug the Show's power. Hold **Volume Down** alone, and plug the power back in while you hold it. Keep
   holding until `fastboot devices` lists the Show. `fastboot getvar product` should answer `crown`, in
   capitals or not.
3. Write the 4.9 boot partition back. This is the whole 16 MiB, kept by the installer:
   ```
   fastboot flash boot backups/<serial>/boot-p9-full.img
   ```
4. Unplug the power, wait 10 seconds, and plug it in with no button held. Don't use `fastboot reboot` or
   `fastboot continue` here.
5. Once 4.9 answers on the network:
   `python3 tools/install-crown618.py --host <address> --ssh-key ~/.ssh/<your key> --abort`, so the unit's
   records say it is on 4.9 again.

If fastboot does not come up, use the unlock's own recovery (TWRP). Unplug the power, hold **Volume Up** alone,
and plug the power back in. Keep holding until `adb devices` lists the Show as `recovery`. Then:

```
adb push backups/<serial>/boot-p9-full.img /tmp/boot.img
adb shell "dd if=/tmp/boot.img of=/dev/block/mmcblk0p9 bs=65536 conv=fsync"
adb shell "sync; echo 3 > /proc/sys/vm/drop_caches; sha256sum /tmp/boot.img /dev/block/mmcblk0p9"
```

The two sums must be the same. If they are not, don't restart: run the last two commands again. Then go on
with step 4 above.

## Troubleshooting

| What you see | What to do |
| --- | --- |
| "hacked fastboot" on the screen | Run `fastboot -s <serial> continue`. |
| **RESCUE** on the screen | TECHO5 has no version it can start. The last line says why, and `slotctl status` on the console says more. |
| An update is slow, or stops with `nothing arrived` or `gave up after 2h0m0s` | Press Install again. It carries on from where it stopped. If it's still slow, restart the Show first. |
| No SSH | It's off until you turn it on. Turn on the SSH switch in Home Assistant and send your key with the [ssh_keys action](actions.md#set-the-ssh-authorized-keys). |
| A phone pairs over Bluetooth, then drops right away | Turn off **Bluetooth Secure Connections**, forget the device on the phone, and pair again ([#183](https://github.com/HuskerMinion/techo5/issues/183)). [Music](setup.md#5-music) says what that costs. |
| Full volume when a computer plays to it over Bluetooth | Turn off **Bluetooth sets the volume** ([#245](https://github.com/HuskerMinion/techo5/issues/245)). |
| The radio says it's playing, but there's no sound | See [Radio](radio.md#if-something-goes-wrong). |

## Going back to LineageOS

TWRP stays on the Show. To start it, run this over SSH or on the USB console:

```
/usr/local/bin/rebootto recovery
```

Then flash the LineageOS zip and LineageOS's boot image. If you're on Linux 6.18, go back to 4.9 first. On 6.18
that command is only a plain restart.
