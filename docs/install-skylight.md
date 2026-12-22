# Putting TECHO5 on a Skylight Calendar 15

The Skylight Calendar 15 is a wall calendar with a 15" touchscreen, not an Amazon device. Inside is a
Rockchip RK3566 board (Skyworth D156). TECHO5 replaces its Android with TECHO5's own Linux, which talks
to Home Assistant.

This one is easier than an Echo. There's no unlock. The installer works over adb from the Skylight's
own Android, and you mostly watch.

One warning first. It erases the Skylight app and rewrites the partition table. The installer backs up
the whole unit first and stops if anything looks wrong, but a unit can still end up not starting. It's
been tried on one unit. So use one you can live without, keep it on its power adapter, and don't unplug
it while the install runs. This is a hobby project, not a product. :-)

## What it does, and what it can't

TECHO5 runs the screen and touch, the speaker, Wi-Fi and Bluetooth, the light sensor for brightness,
and the clock, which keeps time without power.

The Skylight has **no microphone**. So there's no wake word, no voice assistant, no calls and no
intercom. It's a screen, a speaker and Bluetooth.

## What you'll need

- A Skylight Calendar 15, model `150-CAL` (FCC ID 2AABK-150 on the label), on its stock firmware
  **D156.V1.3**. The installer stops on any other firmware.
- Its power adapter. It has no battery.
- A micro-USB cable that carries data. Lots of cables only charge, and those won't work.
- A Windows, Linux or Mac computer with Python 3, git and `adb`, and about 17 GB free for the backup.
  [Getting started](getting-started.md#set-up-your-computer-once) has the one-time setup.
- Home Assistant with the ESPHome integration. It's built in.

**Keep the Skylight off Wi-Fi until the backup is done.** On a network its app can update itself, and
an update can change the firmware. Don't join a network in its setup screens.

## Step 1: Check the firmware

Plug the Skylight into your computer and run:

```
adb devices
adb shell getprop ro.build.fingerprint
```

The fingerprint should start with `rockchip/D156/D156:12/AndroidS/D156.V1.3:userdebug/`. On that
firmware adb is open with no prompt and `adb root` works. If `adb devices` shows nothing, or the
fingerprint is different, see [Firmware the installer doesn't know](#firmware-the-installer-doesnt-know).

## Step 2: Run the installer

Get the repository and try a dry run first. It checks everything and writes nothing:

```
git clone https://github.com/HuskerMinion/techo5
cd techo5
python3 tools/install-skylight.py --dry-run
```

Then install. `--name` is what Home Assistant calls it:

```
python3 tools/install-skylight.py --name Kitchen --wifi "Your Wi-Fi name"
```

On Windows, type `python` instead of `python3`. It asks for your Wi-Fi password. Leave `--wifi` off and
you can pick a network on the Skylight's screen once TECHO5 starts.

Then it goes like this:

1. It checks the firmware, `adb root`, the board, the eMMC and the partition table. Anything wrong
   stops it and says why.
2. It downloads the latest release's images and checks them against the signed manifest.
3. It backs up the whole eMMC, about 15.6 GB, and checks the copy. This takes a while. It tells you how
   far along it is every half minute.
4. It copies the unit's own Wi-Fi and Bluetooth firmware into the backup folder.
5. It tells you what will be erased and asks you to type `ERASE`.
6. It puts the install files on the Skylight and restarts it.
7. The Skylight installs TECHO5 by itself, with the steps on its screen. **Don't unplug it.** Then it
   restarts into TECHO5. The first start takes an extra minute to grow TECHO5's partitions.

Hang on to the `backups/skylight-<serial>/` folder it makes. It's the only way back to the unit as it
came, and the Home Assistant key is in there too.

## Step 3: Add it to Home Assistant

Go to Settings, Devices & services. The Skylight shows up under Discovered with the name you gave it.
Add it and paste the key the installer printed. It's also in
`backups/skylight-<serial>/home-assistant.key`.

If it doesn't show up, add the ESPHome integration by hand with the Skylight's address and port 6053.

## Other ways to install

| Option | What it does |
| --- | --- |
| `--for-someone-else` | No name, Wi-Fi or key. The Skylight starts its own setup, and the new owner's Home Assistant adds it with nothing typed. Can't be used with `--name`, `--wifi` or `--key-file`. |
| `--let-home-assistant-add` | Name and Wi-Fi as usual, but no key. For 30 minutes after its first start, Home Assistant can add it under Discovered and sets the key itself. The setup page (Network, Let a Home Assistant add this device) opens another window. The key crosses your network unencrypted, as with any ESPHome device. Needs a recent Home Assistant (tested with 2026.9). Can't be used with `--key-file` or `--for-someone-else`. |
| `--release <tag>` | Installs another release instead of the latest. |
| `--installer`, `--boot`, `--store` | Your own images, all three together. See [tools/linux/skylight/README.md](../tools/linux/skylight/README.md). |
| `--resume` | Picks up after the install stopped on the unit before writing anything. |

Both `--for-someone-else` and `--let-home-assistant-add` need a release made after those options were
added.

A download that fails its checksum is tried once more. If it fails again, the error says how many bytes
arrived. Fewer than the release page shows means the connection dropped. The same number means
antivirus or a proxy changed the file.

## What the install changes

| Part of the eMMC | What happens |
| --- | --- |
| Partition table | Android's `userdata` becomes `techo5-store` (2 GiB, TECHO5's system) and `techo5-data` (the rest, its settings). |
| `recovery` | Replaced by TECHO5's kernel. |
| `misc`, first 2048 bytes | Set to `boot-recovery`, so the stock boot loader starts TECHO5 every time. |
| `cache` | Gets a `techo5-install` folder with the install files. |

Nothing else is written. The boot loader (`uboot`, `trust`), Android's `boot` and `super` stay as they
are.

The Wi-Fi and Bluetooth firmware is the vendor's, so TECHO5 doesn't ship it. The installer copies it
from your unit and puts it back on that same unit.

## The risks

- It's been tried on one unit. Another one may differ in a way the checks don't catch.
- The one-command install hasn't run end to end yet. The first unit got the same writes from the same
  script, started by hand.
- If the power goes out while the install writes, the unit may not start until you write it back from
  the backup in Loader mode.
- Writing the eMMC back in Loader mode hasn't been tried on this model yet. Reading it works, and other
  projects have written these units the same way.

## About the backup

The installer reads the whole eMMC into `backups/skylight-<serial>/`, hashing it as it arrives. Then
the unit reads each partition again and the hashes have to match. No verified backup, nothing written.

- `userdata`, `cache` and `metadata` are in use while Android runs. They're copied but not compared.
- `restore/RESTORE.txt` in that folder has the way back, with your unit's own numbers.
- The backup records the eMMC chip's ID (its CID) and only works for that chip. A backup from another
  unit, or from an installer older than v1.3.0, is refused and left alone. Move it aside to make a new
  one.

## Updates

Updates come from Home Assistant, the same as on the Echos. The update card installs the next release
into TECHO5's other system slot, and goes back to the old one if the new one doesn't come up.

If something goes wrong after an update has settled, press **Roll back** in Home Assistant (with the
unit's diagnostic entities), or run `slotctl rollback` over SSH. The Skylight restarts into the release
in its other slot, which **Other slot** shows. It only works if that slot had settled (`good`).

A release can bring a new kernel too. After the new system has run a few minutes with Wi-Fi, the screen
and sound working, the kernel goes into `recovery` on trial for three starts. If it never settles, the
old kernel comes back by itself.

Two cases can't be caught that way, because `recovery` is the only place the unit starts TECHO5 from:

- The power goes out during the second or two the kernel is being written. The unit stays dark.
- A kernel panics before TECHO5 starts. The unit restarts over and over.

Either way, write the previous release's boot image into `recovery` from Loader mode (see
[The way back](#the-way-back)):

```
rkdeveloptool wl <recovery> techo5-boot-skylight-<version>.img
rkdeveloptool rd
```

`<recovery>` is in `restore/RESTORE.txt`. The boot image is on that release's page.

## If the install stops

| Where it stopped | What to do |
| --- | --- |
| On the computer, before the install | Nothing was written. Fix what it says and run it again. |
| On the Skylight, before writing | It restarts into Android as it was. Fix what the installer says, then run it again with `--resume`. |
| On the Skylight, after writing began | It stays on the installer screen and doesn't restart. Leave it plugged in. Its micro-USB port is a root shell (USB serial). [Open an issue](https://github.com/HuskerMinion/techo5/issues) with what the screen says. The way back is the backup. |

## Firmware the installer doesn't know

The installer only knows D156.V1.3, a userdebug build where `adb root` works without a prompt. Newer
firmware may change what the install relies on, like adb, `adb root` or the partition table, so it
refuses. Please [open an issue](https://github.com/HuskerMinion/techo5/issues) with the fingerprint
from `adb shell getprop ro.build.fingerprint`. Don't edit the installer's list to get past it.

## The way back

`restore/RESTORE.txt` in the backup folder has these steps with your unit's numbers. You need
`rkdeveloptool` and the Skylight in Loader mode: unplug the power, hold Volume down and plug the power
back in. `rkdeveloptool ld` should list it as Loader. On Windows the Rockusb device needs a WinUSB
driver, for example with Zadig.

Run these from the backup folder.

**The whole unit as it came** (slow):

```
rkdeveloptool wl 0 emmc.img
rkdeveloptool rd
```

**Only what the install changed.** This writes back the partition table, `recovery` and `misc`, and
clears the start of the old `userdata`. Android then starts like a new unit:

```
rkdeveloptool wl 0 restore/lba0-33.bin
rkdeveloptool wl <last 33 sectors> restore/last33.bin
rkdeveloptool wl <recovery> restore/recovery.img
rkdeveloptool wl <misc> restore/misc.img
rkdeveloptool wl <userdata> restore/zero-1MiB.bin
rkdeveloptool rd
```

The numbers in `<...>` are in `RESTORE.txt`. Don't write anything else.

Without Loader mode, there's one untried shortcut. Zeroing the first 2048 bytes of `misc` from TECHO5's
USB serial shell is meant to start stock Android again with a fresh setup:

```
dd if=/dev/zero of=/dev/mmcblk0p4 bs=2048 count=1 conv=notrunc,fsync
```

**This hasn't been tried.** TECHO5's partition table has no `userdata` for Android to find, so Android
may not start and the unit may come back to TECHO5. Rely on the backup.

The hardware notes are in [tools/linux/skylight/README.md](../tools/linux/skylight/README.md) and
[tools/linux/skylight/kernel/README.md](../tools/linux/skylight/kernel/README.md).
