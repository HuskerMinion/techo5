# Putting TECHO5 on a Lenovo ThinkSmart View

This page is for the Lenovo ThinkSmart View, model **CD-18781Y**, also called `thinksmart`. It's the 8 inch
desk display Lenovo sold for Teams and Zoom, not an Echo. TECHO5 replaces its Android with TECHO5's own
Linux, which talks to Home Assistant.

There's no unlock. The installer works over the chip's emergency download mode (EDL), starting from the
unit's stock Android, and you mostly watch.

One warning first. It erases Android and everything on the unit, and it rewrites the partition table. The
installer takes a full backup first and stops if anything isn't as it expects, but a unit can still end up
not starting. It's been run from stock on two units, one with each kind of screen panel. So use one you can
afford to lose, keep it on its power adapter, and never unplug it while the install runs.

The screen and touch work, and so do the speaker, both microphones, the wake word, the microphone switch,
the camera and its cover, the volume buttons, the light sensor, Wi-Fi, Bluetooth and updates. The screen has
no portrait layout.

## What you'll need

- The ThinkSmart View and its power adapter.
- A **USB-A to USB-C** cable. A plain C-to-C cable is often not seen.
- A computer running Linux, with its own USB port for the unit. macOS works for the install too, and one
  person has done it from [Windows 11](#from-windows-11). **Don't use WSL with usbipd.** It can read the unit
  but every write fails.
- Python 3, git, and about 10 GB free.
- Home Assistant with the ESPHome integration. It's built in.

## Step 1: Get the tools

Get the repository. Run every command on this page from inside it.

```
git clone https://github.com/HuskerMinion/techo5
cd techo5
```

The installer talks to the unit with [edl](https://github.com/bkerler/edl) by bkerler. Put the version I used
in its own Python environment:

On Debian or Ubuntu, run `sudo apt install python3-venv` first.

```
python3 -m venv ~/edl-venv
. ~/edl-venv/bin/activate
pip install git+https://github.com/bkerler/edl@1cda1a616748d608667b2d13b73a28d3197ceb45
```

On Linux, stop ModemManager while you use it, or it grabs the unit:

```
sudo systemctl stop ModemManager
```

edl also needs raw USB access. Set up its udev rules, or run the installer with `sudo` and add
`--edl ~/edl-venv/bin/edl`.

## Step 2: Put it in EDL

1. Plug the USB cable into the computer and the unit.
2. Unplug the unit's power.
3. Hold **Vol+** and **Vol-** together and plug the power back in.
4. Let go after 5 to 10 seconds.

The screen stays black, and the computer sees USB device `05c6:9008`. The unit leaves EDL by itself after a
few idle minutes. If `05c6:9008` is gone, do this again.

## Step 3: Run the installer

Try a dry run first. It checks everything and writes nothing:

```
python3 tools/install-thinksmart.py --dry-run
```

Then install. `--name` is what Home Assistant calls it:

```
python3 tools/install-thinksmart.py --name Office --wifi MyNetwork
```

It asks for your Wi-Fi password. Leave `--wifi` off and you can pick a network on the unit's screen later.

Then it goes like this:

1. It checks the unit, its partition table and its serial number.
2. It downloads the latest release's images and checks them against the signed manifest.
3. It backs up the whole eMMC and checks the copy. This takes several minutes, and edl shows no progress.
4. It takes the speaker's tuning out of that backup.
5. It tells you what will be erased and asks you to type `ERASE`.
6. It writes TECHO5 and your settings, and reads them back.
7. It restarts the unit. The first start takes about 35 seconds to the clock.

Hang on to the `backups/thinksmart-<serial>/` folder. It's the way back to Android, and the Home Assistant
key is in there too. Keep it private.

## Step 4: Add it to Home Assistant

Go to Settings, Devices & services. The unit shows up under Discovered with the name you gave it. Add it and
paste the key the installer printed. It's also in `backups/thinksmart-<serial>/home-assistant.key`.

If you installed without Wi-Fi, pick your network on the unit's screen first.

## Updates

Updates come from Home Assistant, the same as on the Echos. Each release goes into TECHO5's other slot on
trial, and the unit goes back to the old one if the new one doesn't come up. More in
[how updates work](thinksmart-details.md#how-updates-work).

## Other ways to install

| Option | What it does |
| --- | --- |
| `--ssh-key ~/.ssh/id_ed25519.pub` | Turns SSH on with your public key. |
| `--for-someone-else` | No name, Wi-Fi or key. The unit starts its own setup, for the new owner. Can't be used with `--name`, `--wifi`, `--key-file` or `--ssh-key`. |
| `--let-home-assistant-add` | Name, Wi-Fi and SSH key as usual, but no Home Assistant key. For 30 minutes after its first start on the network, Home Assistant can add it and sets the key. SSH starts once it's added. Can't be used with `--key-file` or `--for-someone-else`. |
| `--release <tag>` | Installs another release. Releases since v1.6.72 have this board's images. |
| `--system`, `--lk2nd` | [Images you built](thinksmart-details.md#building-your-own-image). |

Run it again on a unit it installed before and it installs again. TECHO5's data is erased, the partition
table stays, and it needs the backup from the first time. If that folder has moved, point at it with
`--backup <folder>`.

If you set your unit up by hand, the installer won't touch its partition table. See
[a unit set up by hand](thinksmart-details.md#a-unit-set-up-by-hand).

## From Windows 11

I haven't run this myself. It's from [jtech007's report](https://github.com/HuskerMinion/techo5/issues/1231):
one unit, one Windows 11 PC, TECHO5 v1.6.87. Going back to Android from Windows hasn't been tried. If you have
a Linux computer, use that.

You need [Python 3](https://www.python.org/downloads/windows/),
[Git for Windows](https://git-scm.com/download/win) and [Zadig](https://zadig.akeo.ie/). Run everything in
PowerShell, not in WSL.

Get TECHO5 and edl. edl's own `edl.exe` doesn't start on Windows, so this runs `edl.py` from its source. The
long line leaves out `pylzma`, which needs a C++ compiler. pip complains that it's missing, and that's fine.

```powershell
mkdir $HOME\techo5-work
cd $HOME\techo5-work
git clone https://github.com/HuskerMinion/techo5
python -m venv edl-venv
.\edl-venv\Scripts\python.exe -m pip install --no-deps git+https://github.com/bkerler/edl@1cda1a616748d608667b2d13b73a28d3197ceb45
.\edl-venv\Scripts\python.exe -m pip install "colorama>=0.4.6" docopt "pyusb>=1.3.1" "pyserial>=3.5" "lxml>=6.0.2" "pycryptodome>=3.23.0" "Exscript>=2.6.32" "paramiko>=4.0.0,<5" "requests>=2.34.2" passlib
git clone https://github.com/bkerler/edl edl-src
git -C edl-src -c core.symlinks=false checkout 1cda1a616748d608667b2d13b73a28d3197ceb45
git -C edl-src submodule update --init --recursive
```

Give the unit a driver. You do this once:

1. Put the unit in EDL, as in [step 2](#step-2-put-it-in-edl).
2. Open Zadig and pick **Options > List All Devices**.
3. Pick **QUSB__BULK**. **Check that the USB ID is `05C6 9008`.** The wrong one can knock out your keyboard or
   mouse.
4. Pick **WinUSB** and click **Install Driver** or **Replace Driver**.

Then do the dry run, and the install after it. If the unit has left EDL, do step 2 again first.

```powershell
cd $HOME\techo5-work\techo5
..\edl-venv\Scripts\python.exe tools\install-thinksmart.py --dry-run --name Office --edl ..\edl-src\edl.py
..\edl-venv\Scripts\python.exe tools\install-thinksmart.py --name Office --edl ..\edl-src\edl.py
```

Without `--wifi`, you pick your network on the unit's screen. Don't let the PC go to sleep while it runs.

On Linux and macOS the installer makes the backup folder private. On Windows it doesn't, so these commands
keep everything in your user folder. jtech007 used `C:\techo5-work`, which other accounts on the PC can
usually read. The backup and the Home Assistant key are in there.

## If it does not start

| What you see | What to do |
| --- | --- |
| The installer stops partway | Leave the unit on its power. Get back into EDL if it dropped out, and run the installer again. It keeps the backup. |
| Black screen, or the logo and then black, and the computer sees `05c6:900e` | The stock boot loader crashed on an lk2nd it doesn't accept. Unplug the USB cable and the power, enter EDL, and install again with the release's lk2nd or one from `lk2nd/build.sh`. lk2nd's own release images don't start on this unit. |
| The logo and nothing more, and no USB device | lk2nd hangs. One built with a Linux GCC (`arm-linux-gnueabihf-`) does this. Build it with `arm-none-eabi-`. |
| It restarts over and over right after an update settled | Start the kernel from before: see below. |
| Text on the screen that stops | The last lines say where. `device-mapper` or `VFS: Unable to mount root` means the kernel didn't find TECHO5 in the `system` partition. |
| The screen says RESCUE | No slot could start. On an image you built with SSH keys, `cat /data/techo5-linux/init.log` over SSH says what happened. |
| The speaker sounds flat and quiet | The installer didn't recognize the tuning in the stock kernel, and said so. It plays without it. |
| Nothing at all | Enter EDL and run the installer again, or go back to Android. |

The USB cable from the computer powers the unit by itself. To really restart a stuck unit, unplug the cable
as well as the power.

**The kernel from before.** Power on with nothing held. Once the logo shows, hold Volume Down. In lk2nd's
menu, Volume Down moves and Volume Up picks. Pick Recovery. The unit starts the slot it had before, marks
the new one bad and puts its kernel back.

**EDL once TECHO5 is on it.** lk2nd's menu, reached the same way, has an EDL entry. From a running unit,
`rebootto bootloader` opens the menu too, and `fastboot oem reboot-edl` from the computer goes on to EDL.
Don't hold Volume Down from power-on. That's Lenovo's own locked fastboot, with no way to EDL.

## The way back

`restore/RESTORE.txt` in the backup folder has these steps with your unit's numbers. Put the unit in EDL and
run them from the backup folder, with `edl` from step 1.

| To get | What to run |
| --- | --- |
| Lenovo's Android as it came | `edl wf emmc.img`, then `edl reset`. This writes the whole eMMC. |
| Lenovo's Android as a new unit | Only what the install changed: both partition table copies, `boot`, `recovery` and the start of `userdata`. The commands are in `RESTORE.txt`. |
| Another image of TECHO5 | Run the installer again with the new image. |

If `boot` already held lk2nd when the backup was made, both ways to Android put lk2nd back, and
`RESTORE.txt` says so at the top.

How the unit is laid out, updates, building and hand setups are in
[ThinkSmart View details](thinksmart-details.md). The hardware notes are in
[tools/linux/thinksmart/README.md](../tools/linux/thinksmart/README.md).
