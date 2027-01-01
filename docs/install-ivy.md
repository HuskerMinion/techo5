# Putting TECHO5 on a Lenovo Smart Display 7

> **This installer has not been tried on a display with Lenovo's retail firmware yet**, and that is what a
> display from a shop has. It has installed TECHO5 and brought Lenovo's system back on one real display, which
> has the factory firmware. With the retail firmware that has only run on a computer, on a simulated display. If
> yours has it, you would be the first: keep the backup the installer makes, and please say how it went in
> [#1241](https://github.com/HuskerMinion/techo5/issues/1241).

> **Lenovo's old kernel, 4.4.95, stays on the display, and it lacks security fixes.** TECHO5's updates don't
> replace it. The retail firmware's kernel lacks at least one fix that the factory one has (CVE-2018-17182), and
> probably a second (CVE-2018-13405). As far as we know, both need code already running on the display. The two
> kernels were only compared with each other, so more may be missing from both.

This page is for the Lenovo Smart Display 7, model **CD-17302F**, also called `ivy`. TECHO5 replaces its
Android Things system with TECHO5's own Linux, which talks to Home Assistant.

What is known about the retail firmware, and what isn't:

- TECHO5 itself has run with that firmware's kernel, drivers and sound tables, put by hand on the tested display
  for a short test. The screen, microphones, speaker, Bluetooth and camera all worked.
- A display with the retail firmware can run from slot b, which nobody has tried. If it doesn't start slot a after
  the install, [one more command](#if-it-stops-in-fastboot) does it.
- Your display could have a touch screen of another make.

So use a display you can afford to lose, and don't unplug anything while it writes. It erases Android's system
and your data. The installer makes a backup first, and stops if anything isn't as it expects.

## What you'll need

- The display and its power adapter.
- A USB cable from the display's USB port to the computer.
- A Windows, Linux or Mac computer with Python 3 and git, and 5 GB free for the backup.
- Linux or WSL (x86_64) to build TECHO5 for the display. With v1.6.90 or older you need Go too.
- `fastboot`, only to look at the unlock or for a display that doesn't start. It's in Google's [SDK Platform
  Tools](https://developer.android.com/tools/releases/platform-tools): unzip them into the `techo5` folder.
- Home Assistant with the ESPHome integration. It's built in.

## Before you start

TECHO5 needs two things unlocked: the display's boot loader (`seccfg`) and its verified boot (AVB). The
unlocks aren't part of TECHO5. Follow parts 1 and 2 of the XDA thread,
[Lenovo Smart Display 7 (Ivy) AVB / bootloader unlock](https://xdaforums.com/t/cd-17302f-lenovo-smart-display-7-ivy-avb-bootloader-unlock-firmware.4472041/).

- Back up the display first, [by hand](#installing-again), and give the installer that folder with `--backup`.
  The unlock erases the display's settings, and Google's software doesn't start fully on an unlocked display.
- Do only the two unlocks. Don't flash the thread's firmware: its combined package also writes the preloader,
  the partition table and the boot loader, and locks AVB again.

To check both, in fastboot:

| Command | Unlocked |
|---|---|
| `fastboot getvar unlocked` | `unlocked: yes` |
| `fastboot getvar at-vboot-state` | `avb-locked: 0`. It can also say `bootloader-locked: 1`: go by the first command for that. |

The installer reads the boot loader's lock and stops if it's locked. It can't read AVB, so it asks you to type
`UNLOCKED`.

If the display doesn't start at all, find out why first. The installer refuses a display that carries the
Smart Clock's partition table, which happens when somebody puts the clock's firmware on it.

## Step 1: Get the tools

```
git clone https://github.com/HuskerMinion/techo5
cd techo5
python3 -m venv ~/mtk-venv
. ~/mtk-venv/bin/activate
pip install git+https://github.com/bkerler/mtkclient@f591dcffa90684ea6e6973c373dd06a8a0a5c640
```

On Debian or Ubuntu, run `sudo apt install python3-venv` first. On Windows, use `python -m venv mtk-venv`, then
`mtk-venv\Scripts\activate`, and type `python` wherever this page says `python3`. mtkclient also needs its
UsbDk driver on Windows. Its README says how.

## Step 2: Build TECHO5

On Linux or in WSL. On Windows, clone the repository inside WSL too, and run this there.

```
sudo apt install git qemu-user-static binfmt-support uidmap e2fsprogs
python3 tools/install-ivy.py --build-only
```

If it says the release doesn't have all the Smart Display 7 needs (v1.6.90 and older don't), build the program from this
tree with Go and name it in `ECHOD`. Give it the release's version and the date, so Home Assistant shows what runs:

```
v=github.com/HuskerMinion/techo5/echod/internal/layout.Version=v1.6.91_$(date +%Y%m%d)
(cd echod && GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X $v" -o ../build/echod-ivy ./cmd/echod)
ECHOD=build/echod-ivy python3 tools/install-ivy.py --build-only
```

It prints where the image is, a file called `techo5-system-ivy-<version>.img`. It holds nothing of Lenovo's.
On Windows, copy it into your Windows `techo5` folder.

Newer Ubuntu versions block the build with an AppArmor rule. The installer says so, and how to lift it.

Bluetooth is optional and takes more work: see [Bluetooth](#bluetooth) before you build.

## Step 3: Learn to catch the display

The installer talks to the display in its boot ROM mode, and you have to catch it there, once for each run.
When the installer shows an **ACTION NEEDED** box:

1. Unplug the power adapter and the USB cable, press Enter, and wait for the 15 seconds to count down.
2. Hold **Vol+** and keep holding.
3. Plug the USB cable in, then the power adapter. Hold Vol+ for about 10 more seconds.
4. Let go when it says `found the display`.

If nothing is found within 20 seconds, you missed it. Nothing was written. Unplug both and do steps 1 to 4 again;
the installer keeps waiting. After that leave both cables in until it is done. The screen stays dark.

The installer keeps that one connection open, also while it waits for your answer. If the connection is lost
before anything was written, it asks you to catch the display again and goes on from there.

## Step 4: Run the installer

Try a dry run first. It writes nothing:

```
python3 tools/install-ivy.py --system <the image> --dry-run
```

A dry run can't look at slot a, because that takes the backup. The real run makes the backup, checks slot a,
and only then asks before it writes. Then:

```
python3 tools/install-ivy.py --system <the image>
```

1. It asks whether AVB is unlocked, for the name, and for the Wi-Fi network and its password. If your computer is
   on Wi-Fi, it suggests that network. Type `skip` to choose one on the display later. Then you catch the
   display, and it checks that the partition table is the display's, every partition at Lenovo's place and size,
   and that the boot loader is unlocked.
2. It backs up every partition but `userdata`, with checksums. That is 4 GB and can take two hours.
   `--small-backup` reads only what the install needs, about half of that.
3. It checks slot a (below) and takes the Wi-Fi driver and the sound tables out of the backup. They go onto
   this display only.
4. It tells you what will be erased and asks you to type `ERASE`.
5. It writes TECHO5 and reads it all back. Allow about 20 minutes. **Don't unplug anything.**

### What it writes

| Where | What |
| --- | --- |
| `system_a` | TECHO5 |
| `vbmeta_a` | the same, with a plain table in place of the verity one |
| the first 4 MiB of `userdata` | your settings and this display's own files; the first start formats `userdata` |
| `misc` | the record of which slot starts, last, once the rest has read back as written |

It never writes the preloader, the partition table, the boot loader (`lk`), TrustZone (`tee`), a kernel, or
anything in slot b.

### Slot a

The display has two copies of its system, slots a and b. TECHO5 goes into slot a and uses the kernel there.
The retail firmware can run from slot b, and slot a may then hold an old or half-written update. So the
installer checks slot a from the backup: its kernel, system, vendor and OEM partitions against the checksums
Lenovo put in `vbmeta_a`, and its drivers against its kernel. If anything differs it says what, and writes
nothing.

## Step 5: Start the display

1. Unplug the USB cable.
2. Unplug the power adapter, then plug it back in without Vol+.

An "Orange State" notice comes first. That's normal on an unlocked display. The first start takes a minute or
two. **Don't unplug it until TECHO5 shows.** A power cut in that time means
running the installer again.

Hang on to the `backups/ivy-<id>/` folder. It's the way back to Android, and the Home Assistant key is in
there too. Keep it private: it holds the display's own numbers and Lenovo's files.

## Step 6: Add it to Home Assistant

Go to Settings, Devices & services. The display shows up under Discovered. Add it and paste the key from
`backups/ivy-<id>/home-assistant.key`.

## If you're the first with the retail firmware

Please say how these went, in the port's issue. Leave out serial numbers, addresses and network names.

- The line the installer prints that starts with `Lenovo's retail firmware`.
- Does it start by itself, or did you need `--start`?
- Does the screen follow your finger?
- Does it answer the wake word from across the room? From both sides?
- Do the volume keys, the microphone switch, the camera and its shutter work?
- Did `--restore` bring Android back?

## Updates

Releases don't carry a Smart Display 7 image yet, so the display won't find updates by itself: Home Assistant says
it is up to date, also when a newer TECHO5 is out. You put a new release on by hand, and your settings stay.
SSH has to be on: use `--ssh-key` when you install, or send a key from Home Assistant with `ssh_keys` and turn the
SSH switch on.

If you use Bluetooth, build [its modules](#bluetooth) first. They are part of what you send, and without them the
display runs without Bluetooth. Then build TECHO5 as in [step 2](#step-2-build-techo5), and send the root
filesystem, not the store image:

```
git pull
python3 tools/install-ivy.py --build-only
scp -O build/ivy-rootfs-<version>.tar.gz root@<display>:/data/techo5-linux/
ssh root@<display> 'PATH=/usr/local/sbin:$PATH; slotctl install /data/techo5-linux/ivy-rootfs-<version>.tar.gz && reboot'
```

The new version is on trial until it has run for five minutes. If it doesn't get there in three starts, the
display goes back to the old one. That covers a version that doesn't start, not one without sound or Bluetooth: to
go back from that, run `slotctl rollback && reboot` the same way. Delete the file from the display afterwards.

## Bluetooth

Lenovo's kernel has no Bluetooth, so you build it for the kernel in your display's own `boot_a`,
from the backup. The factory and the retail kernel need different modules. [The hardware
notes](../tools/linux/ivy/README.md#bluetooth) say how. The script puts them in
`build/ivy-bt-modules`, in a folder for each kernel, and an image can hold both. Build the image
again and install again. The installer picks the modules that fit the display, and says so. If none
do, it installs all the same, and the display runs without Bluetooth.

## Other ways to install

| Option | What it does |
| --- | --- |
| `--name Kitchen --wifi MyNetwork` | Gives the name and the network, so it only asks for the password. |
| `--start` | Starts a display that [stopped in fastboot](#if-it-stops-in-fastboot). |
| `--ssh-key ~/.ssh/id_ed25519.pub` | Turns SSH on with your public key. |
| `--for-someone-else` | No name, Wi-Fi or key. The display starts its own setup, for the new owner. |
| `--let-home-assistant-add` | No Home Assistant key. Home Assistant can add the display for 30 minutes after its first start on the network, and sets the key. |
| `--small-backup` | Backs up only the partitions the install reads or writes. |
| `--mtk path/to/mtk.py` | Uses a checkout of mtkclient at the same commit. |
| `--avb-unlocked` | Answers the AVB question. `--force`, for scripts, needs it too. |
| `--verbose` | Shows mtkclient's own output. It always goes to `mtkclient.log` in the `build` folder. |

## Installing again

A display that already has TECHO5 no longer has the stock system the installer needs. It takes it from the
first install's backup in `backups/`, after checking that the kernel on the display is still the one in there.
If that folder is somewhere else, or you made the backup by hand with mtkclient's `rl`, point at it with
`--backup <folder>`.

To make one by hand, run mtkclient inside a new, empty folder: `python3 path/to/mtk.py rl . --skip userdata`.
It then leaves its `gpt.bin` and `hwparam.json` in there too. The installer needs the first. From the second it
sees that the backup is from this display. Without it, the installer asks you. A backup from another display is
refused. `hwparam.json` holds your display's own numbers, so don't post it.

Alarms, screens and added wake words don't survive.

## If something goes wrong

Nothing the installer writes touches the preloader, the boot loader or a kernel, so you can catch the display
again.

| What happened | What to do |
| --- | --- |
| It shows "Orange State" | Normal on an unlocked display. After `--restore` it can come back several times, with restarts, over a few minutes. |
| It still hasn't started after 5 minutes | See [If it stops in fastboot](#if-it-stops-in-fastboot). |
| It goes to fastboot while you try to catch it | You missed it. Unplug both cables, wait 15 seconds and try again. |
| `slot a is not a whole Lenovo system` | Nothing was written. TECHO5 can't go on this display as it is. |
| Power or USB lost before the writing | Nothing was written. The installer asks you to catch the display again. |
| `The writing did not finish` | Unplug both cables and run the same command again. It uses the backup it already made and writes everything again. Or go back to Android. |

### If it stops in fastboot

Fastboot is the boot loader waiting for a computer instead of starting the system. Leave the display on, connect
the USB cable and run:

```
python3 tools/install-ivy.py --start
```

It looks for the display in fastboot, makes sure it is this display, and starts it from slot a. If `fastboot` isn't
on your computer, it says where to get it and where to unzip it. If it finds no display, unplug the USB cable and
turn the power off and on once. On Windows, a display that shows in Device Manager with a warning sign has no
driver: Windows Update, under optional updates, can have one.

By hand, the same is:

```
fastboot set_active a
fastboot reboot-bootloader
fastboot reboot
```

## The way back

```
python3 tools/install-ivy.py --restore
```

Catch the display as in step 3. It checks the backup, asks you to type `RESTORE`, writes `system_a`,
`vbmeta_a` and `misc` back, reads them back and blanks the start of `userdata`. Allow about 40 minutes. The slot
that was active before the install is the active one again.

Then unplug the USB cable, then the power, and plug the power back in. Android sets up its storage first: for a
few minutes the display can show "Orange State" and restart several times. Leave it plugged in. It then starts
as a new display, or, with the factory firmware, in Lenovo's test menu. On an unlocked display Google's app may
not start.

If it stops in fastboot, run the `--start` command the installer shows at the end. It is `--start b` for a display
that ran from slot b before.
