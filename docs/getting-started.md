# Getting started

From a stock Amazon Echo to one running TECHO5, step by step, for the devices covered below. The Echo Dot
4th and 5th gen have their guides in the [TECHO5 Dot README](https://github.com/HuskerMinion/techo5-dot), the
Lenovo ThinkSmart View in [install-thinksmart.md](install-thinksmart.md), the 1st gen Lenovo Smart Clock
in [install-sparrow.md](install-sparrow.md) and the Panel app in [panel.md](panel.md). Each
step links to the guide that does it; this page is the order to do them in, and what to check before
moving on.

> **Read this first.** Unlocking an Echo uses bootloader exploits. It can brick the device, it voids
> whatever warranty is left, and it wipes the device's data. Do it on a unit you can afford to lose,
> keep it on mains power the whole time, and never unplug it while anything is being written. These
> are hobby projects, not products.

## Which Echo do you have?

The model number is on the bottom of the device, or in the Alexa app under the device's settings.

| Device | Codename | Model | Supported by | Difficulty today |
|---|---|---|---|---|
| <img src="images/badges/cronos.png" alt="" width="36" align="absmiddle"> **Echo Show 5, 2nd gen** (2021) | `cronos` | C76N8S | [TECHO5](https://github.com/HuskerMinion/techo5) | Moderate: the unlock and LineageOS by hand, then a one-command installer |
| <img src="images/badges/biscuit.png" alt="" width="36" align="absmiddle"> **Echo Dot, 2nd gen** (2016) | `biscuit` | RS03QR | [TECHO5 Dot](https://github.com/HuskerMinion/techo5-dot) | Moderate: the unlock and Fire OS steps by hand, then a one-command installer |
| <img src="images/badges/rook.png" alt="" width="36" align="absmiddle"> **Echo Spot, 1st gen** (2017) | `rook` | VN94DQ | [TECHO5 Spot](https://github.com/HuskerMinion/techo5-spot) | Moderate: the unlock and LineageOS by hand, then a one-command installer |
| <img src="images/badges/checkers.png" alt="" width="36" align="absmiddle"> **Echo Show 5, 1st gen** (2019) | `checkers` | H23K37 | [TECHO5](https://github.com/HuskerMinion/techo5) | Moderate: the unlock and LineageOS by hand, then the same one-command installer |
| <img src="images/badges/crown.png" alt="" width="36" align="absmiddle"> **Echo Show 8, 1st gen** (2019) | `crown` | C7H6N3 | [TECHO5](https://github.com/HuskerMinion/techo5) | Moderate: the unlock and LineageOS by hand, then the same one-command installer |
| <img src="images/badges/athena.png" alt="" width="36" align="absmiddle"> **Echo Show 8, 2nd gen** (2021) | `athena` | A8H3N2 | [TECHO5](https://github.com/HuskerMinion/techo5) | Harder: the saiyaku-athena unlock, then `install-athena.py` from TWRP, see [install-athena.md](install-athena.md) |
| **Skylight Calendar 15** | `skylight` | 150-CAL | [TECHO5](https://github.com/HuskerMinion/techo5) | Different: no unlock, adb is open on its stock firmware; `install-skylight.py`, see [install-skylight.md](install-skylight.md) |

All three LineageOS-based Shows (the Show 5 1st and 2nd gen and the Show 8 1st gen) install with the same command and run the same build, which tells them apart when it
starts; the installer picks each one's boot image out of the release. The Show 5 1st gen has been
tested end to end, though on one unit so far. The Show 8 1st gen has the screen, microphones, wake word, speaker,
camera, lens cover and mute latch all working, and two of them are in daily use. Two things a
Show 8 owner should know before starting. The 1st gen's label says C7H6N3; the 2nd gen (2021) looks
almost the same, says A8H3N2, and has its own install: it can be unlocked (thanks to R0rt1z2 on
XDA) and runs TECHO5 on its own kernel, see [install-athena.md](install-athena.md). When buying second-hand go by that label, not the
serial number or the box: serials starting G6G1 turn up on both generations, and a box can belong to another
unit. The 1st gen also has a 1 MP camera where the 2nd gen has 13 MP, and the board a 1st gen reports
is `crown`. On boot images before v1.0.1, a quick tap of the mute button to unmute leaves the camera
off until the unit is rebooted; the v1.0.1 boot image fixes that, and a unit installed earlier gets it
by [updating its boot image](install.md#updating-the-boot-image). The Echo Dot 3rd gen from 2018
(`donut`, model D9N29T) runs TECHO5 Dot, see [below](#the-echo-dot-3rd-gen-donut), and so
does the Echo Input (`cupcake`, model C1125P), see [below](#the-echo-input-cupcake). The Echo Dot
4th gen (`brownie`) and 5th gen (`cannoli`) and the Echo Pop 1st gen (`churro`, model C2H4R9) run TECHO5
Dot as well, each with its own install, see the TECHO5 Dot README
([4th gen](https://github.com/HuskerMinion/techo5-dot#echo-dot-4th-gen),
[5th gen](https://github.com/HuskerMinion/techo5-dot#echo-dot-5th-gen),
[Echo Pop](https://github.com/HuskerMinion/techo5-dot#echo-pop)). Other Echos (the
2019 Dot 3rd gen, the Dot with a clock, and so on) are **not** supported.

**Not an Echo: the Skylight Calendar 15 (150-CAL).** TECHO5 runs on this wall calendar too, with no
unlock: an installer works over adb from its stock firmware, after a full backup of the unit. It has
no microphone, so it's a screen and a speaker. It has its own guide:
[install-skylight.md](install-skylight.md).

**Not an Echo: the Lenovo Smart Clock, 1st gen (CD-24501F).** TECHO5 runs on this bedside clock on
Lenovo's own kernel. Its bootloader and verified boot have to be unlocked first, and the installer
builds the image on your computer, which needs Linux or WSL for that part. It has its own guide:
[install-sparrow.md](install-sparrow.md).

## What every device needs

- A **USB data cable** for the device's USB port (micro-USB on the Dot and the Spot). A charge-only
  cable won't work.
- **Home Assistant** with the ESPHome integration (built in).
- A Windows, Linux or macOS computer, set up as below. The unlock steps differ by system; see
  [Windows, Linux or macOS](#windows-linux-or-macos).

## Set up your computer (once)

The installers are Python 3 scripts that work the same on Windows, Linux and macOS. Nothing is compiled:
they download the release, check the manifest's signature against the project's key and every file
against its checksum, and build the Dot and Spot boot
images from your own unit's backup. You need Python 3, the Android platform tools (`adb` and
`fastboot`) and `git`:

- **Windows:** install [Python 3](https://www.python.org/downloads/) (tick "Add python.exe to PATH"),
  [Git for Windows](https://git-scm.com/download/win), and the
  [platform tools](https://developer.android.com/tools/releases/platform-tools) (unzip them and add the
  folder to PATH). In PowerShell or Command Prompt, type `python` where this guide says `python3`.
- **Linux** (Ubuntu or Debian): `sudo apt install python3 git adb fastboot`, then
  `sudo usermod -aG dialout $USER` and log in again, so the installers can open the device's USB serial
  console. If ModemManager is installed, stop it while installing (`sudo systemctl stop ModemManager`);
  it grabs new USB serial ports.
- **macOS:** `xcode-select --install` (Python 3 and git), then
  `brew install android-platform-tools` ([Homebrew](https://brew.sh)).

Check with `python3 --version` and `adb version`. The unlock threads on XDA also need a (free) XDA
account to download attachments.

## Echo Show 5 and Show 8

The Show 5 (1st and 2nd gen) and the Show 8 (1st gen) take the same steps; where they differ, the
board is called out — `checkers`, `cronos`, `crown`.

1. **Unlock it with amonet.** On a 2nd gen, follow
   [[UNLOCK][ROOT][TWRP][UNBRICK] Echo Show 5 2nd Gen (cronos)](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-5-2nd-gen-2021-cronos.4772596/)
   on XDA (source: [R0rt1z2/amonet, branch mt8163-cronos](https://github.com/R0rt1z2/amonet/tree/mt8163-cronos)).
   In short: with the Show on mains power, hold all three buttons until the screen says
   `=> FASTBOOT mode`, connect USB, and run the fastbrick step from the thread. It reboots into TWRP
   on its own; don't interrupt it.
   **Use amonet v2.0.1 or later.** An older one can leave the bootloader still locked while
   everything else looks like it worked, and the first sign is the installer being refused with
   `the command you input is restricted on locked hw` when it writes the boot image. That is the
   bootloader talking, not the installer (techo5 issue #19).
   On a **1st gen**, the same thing with the `checkers` tools:
   [[UNLOCK][ROOT][TWRP][UNBRICK] Echo Show 5 1st Gen (checkers)](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-5-1st-gen-2019-checkers.4762900/)
   (amonet branch `mt8163-checkers`). A unit fresh out of the box may have shipped with firmware too
   new to unlock, so read the version before letting it reach the internet.
   On a **Show 8**, the same again with the `crown` tools:
   [[UNLOCK][ROOT][TWRP][UNBRICK] Amazon Echo Show 8 1st Gen - 2019 (crown)](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-8-1st-gen-2019-crown.4766687/)
   (amonet branch `mt8163-crown`).
   *Check:* the Show boots into TWRP.

   **Shortcut: straight from TWRP.** Steps 2 to 4 can be skipped. Download the **2026-09-04** LineageOS zip
   from step 2 (`lineage-18.1-20260904-UNOFFICIAL-cronos.zip` on a Show 5 2nd gen,
   `lineage-18.1-20260904-UNOFFICIAL-checkers.zip` on a Show 5 1st gen, or
   `lineage-18.1-20260904-UNOFFICIAL-crown.zip` on a Show 8 1st gen), and with the Show still in TWRP and
   connected by USB, get the installer and run it:
   ```
   git clone https://github.com/HuskerMinion/techo5
   cd techo5
   python3 tools/install-show.py --lineage-zip ~/Downloads/lineage-18.1-20260904-UNOFFICIAL-cronos.zip --wifi "<wifi-name>"
   ```
   Replace `<wifi-name>` with your Wi-Fi network's name, and swap the zip's file name on a 1st gen Show 5 or Show 8
   (if the zip is in your `Downloads` folder or the parent folder, just the file name works too). It installs LineageOS only for its drivers, without starting it, and gives TECHO5 your Wi-Fi (it asks
   for the passphrase). It checks that the zip is for this board before erasing anything, and that its
   Wi-Fi driver matches TECHO5's kernel right after installing it; a wrong zip stops it there, with the
   Show still in TWRP to run again with the right one. Tested on the Show 5 2nd gen; the 1st gen and the Show 8 take the same command
   with their own zip. Then go to step 5. [docs/install.md](install.md#straight-from-twrp-without-starting-lineageos)
   has the details.
2. **Install LineageOS 18.1.** Follow
   [[ROM][UNOFFICIAL][11][cronos] LineageOS 18.1 for the Echo Show 5 (2021)](https://xdaforums.com/t/rom-unofficial-11-cronos-lineageos-18-1-for-the-amazon-echo-show-5-2021.4772598/).
   **Use the 2026-09-04 build, not the newest:** `cronos` v0.4,
   [lineage-18.1-20260904-UNOFFICIAL-cronos.zip](https://github.com/amazon-oss/releases/releases/tag/lineage-18.1-cronos-v0.4)
   (earlier ones lose audio after a few days). A **1st gen** takes R0rt1z2's `checkers` build of the
   same LineageOS, v0.7
   ([lineage-18.1-20260904-UNOFFICIAL-checkers.zip](https://github.com/amazon-oss/releases/releases/tag/lineage-18.1-checkers-v0.7)).
   A **Show 8** takes R0rt1z2's `crown` build, v0.5
   ([lineage-18.1-20260904-UNOFFICIAL-crown.zip](https://github.com/amazon-oss/releases/releases/tag/lineage-18.1-crown-v0.5));
   its guide is
   [[ROM][UNOFFICIAL][11][crown] LineageOS 18.1 for the Amazon Echo Show 8 (2019)](https://xdaforums.com/t/rom-unofficial-11-crown-lineageos-18-1-for-the-amazon-echo-show-8-2019.4766709/).
   TECHO5's kernel is rebuilt from the kernel of exactly that build, and LineageOS's Wi-Fi and Bluetooth
   drivers only load on the kernel they were built with. The builds of 2026-10-14 (`cronos` v0.5,
   `checkers` v0.8, `crown` v0.6) have a newer kernel and are not supported yet; the installer checks
   the version before it does anything.
   *Check:* LineageOS boots.
3. **Prepare LineageOS:** join your Wi-Fi, then in Settings → About → tap Build number seven times,
   and in Developer options turn on **USB debugging**.
   *Check:* `adb devices` on the computer lists the Show as `device`.
4. **Install TECHO5.** With the Show connected by USB and on LineageOS:
   ```
   git clone https://github.com/HuskerMinion/techo5
   cd techo5
   python3 tools/install-show.py --dry-run
   python3 tools/install-show.py
   ```
   It finds the Show on its own (and asks which, if more than one is plugged in), asks what to call
   it in Home Assistant, and asks once, with a summary, before anything is erased. The dry run
   downloads and checks the [latest release](https://github.com/HuskerMinion/techo5/releases/latest)
   (boot image with Bluetooth, root filesystem); the second run replaces LineageOS with TECHO5 and
   waits for the first boot, saying what it is waiting for as it goes. For a script, every question
   has a switch: `--serial <serial> --name "Kitchen" --force`. Turning on **Rooted debugging** first lets it keep a backup of LineageOS's boot
   image. Every step by hand, and troubleshooting: [docs/install.md](install.md).
   *Check:* the screen shows TECHO5's first run, one card for each step ([First run](setup.md#first-run)); the clock comes up once it is finished.
5. **Add it to Home Assistant**: see [After installing](#after-installing-every-device).

## Echo Dot (2nd gen)

These steps follow [@proffalken](https://github.com/proffalken)'s [write-up](https://gist.github.com/proffalken/377ae50146affe1886dddaaacb87926b)
of installing TECHO5 Dot from Linux, which found the exact Fire OS build that avoids SELinux boot
loops. Every command runs the same on Windows, Linux and macOS once the Dot is unlocked.

**Files you need**, and where each comes from:
- The **amonet-biscuit release ZIP**, attached to the
  [XDA thread](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-dot-2nd-gen-2016-biscuit.4761416/)
  (free XDA account needed). It holds `fastbrick.sh`, `fastbrick.bat`/`fastbrick.ps1`, `boot-root.zip` and
  the files they need. The unlock puts TWRP on the Dot.
- The **Fire OS update file**
  `update-kindle-biscuit_puffin-NS6574_user_7623_0013121734532.bin`, which the same thread links.
- `boot-root.zip`, from inside the release ZIP (step 3).
- The **TECHO5 Dot installer**, from `git clone https://github.com/HuskerMinion/techo5-dot` (step 6). It
  downloads the rest itself.

1. **Unlock it with amonet-biscuit.** Follow
   [[UNLOCK][ROOT][TWRP][UNBRICK] Echo Dot 2nd Gen / 2016 (biscuit)](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-dot-2nd-gen-2016-biscuit.4761416/)
   (source: [R0rt1z2/amonet, branch mt8163-biscuit](https://github.com/R0rt1z2/amonet/tree/mt8163-biscuit)).
   Use the release ZIP attached to the thread, not the bare git repository: it has `fastbrick.sh`
   (Linux/macOS), `fastbrick.bat`/`fastbrick.ps1` (Windows), `boot-root.zip` and the files they
   need — same as the Show's and Spot's amonet forks, so Windows works directly here too.
   - The Dot's only power input is its micro-USB port, and the same cable carries USB, so plug it
     into the computer, not a wall adapter. Hold the **Action** button while plugging the cable into
     the Dot; the light turns **green** (Amazon's factory fastboot mode).
   - Run `fastbrick.bat` (or `./fastbrick.sh` on Linux/macOS), check the device it found, and type
     `YES`. It ends with `Exploit most likely successful!` and reboots into TWRP (a **white** light).
   - To get back into TWRP later: unplug the micro-USB cable, hold **Volume Up**, plug it back in, and
     wait for the white light.

   *Check:* `adb devices` lists the Dot as `recovery`.
2. **Flash Fire OS 6574.1 into both slots.** TECHO5 Dot's Bluetooth kernel is built from this exact
   build's source (NS6574, build 7623), and its Wi-Fi driver is loaded from Fire OS's system partition,
   so other builds don't match. The file is
   `update-kindle-biscuit_puffin-NS6574_user_7623_0013121734532.bin` (the XDA thread links Amazon's
   update files). From TWRP:
   ```
   adb shell twrp wipe cache
   adb shell twrp wipe data
   adb push update-kindle-biscuit_puffin-NS6574_user_7623_0013121734532.bin /sdcard/update.zip
   adb shell twrp install /sdcard/update.zip
   adb reboot recovery
   adb shell twrp install /sdcard/update.zip
   ```
   Installing twice puts it in both A/B slots. A "no selinux policy bundled" warning in the install log
   means the build doesn't match; stop and get the right file.
3. **Root it.** Still in TWRP:
   ```
   adb push boot-root.zip /sdcard/
   adb shell twrp install /sdcard/boot-root.zip
   ```
4. **Trust this computer's adb key**, so Fire OS never needs to show an authorization prompt (the Dot
   has no screen to show it on):
   ```
   adb push ~/.android/adbkey.pub /sdcard/adbkey.pub
   adb shell "mkdir -p /data/misc/adb && cp /sdcard/adbkey.pub /data/misc/adb/adb_keys && chown 1000:2000 /data/misc/adb/adb_keys && chmod 640 /data/misc/adb/adb_keys"
   adb shell restorecon -v /data/misc/adb/adb_keys
   adb reboot
   ```
   On Windows the key is `%USERPROFILE%\.android\adbkey.pub`. (Run `adb devices` once first if the
   file doesn't exist yet.)
5. **Join Wi-Fi once in Fire OS (optional).** Complete the Alexa app's Wi-Fi step; skipping the rest of
   the Alexa setup is fine. The installer reads the saved network. You can skip this step and give the
   network to the installer instead with `--wifi "<network name>"` (it asks for the passphrase).
   *Check:* `adb devices` lists the Dot as `device`, and `adb shell id` says `uid=0`.
6. **Install TECHO5 Dot.**
   ```
   git clone https://github.com/HuskerMinion/techo5-dot
   cd techo5-dot
   python3 tools/install-dot.py --dry-run
   python3 tools/install-dot.py
   ```
   It finds the Dot on its own (and asks which, if more than one is plugged in), and asks what to call
   it in Home Assistant when it has no name yet. For a script: `--serial <serial> --name "Kitchen"`.
   The dry run checks the Dot, backs up every partition that
   boots it into `backups/<serial>/` (keep that folder: it's the way back), downloads and checks the
   release, and builds this Dot's boot image, writing nothing to the Dot. The second run installs, with
   Bluetooth, and waits for the first boot to report healthy. (The installer also works straight from
   TWRP after step 2, without steps 3 to 5.)
   *Check:* the installer ends with the Dot healthy and its Home Assistant port answering.
7. **Add it to Home Assistant**: see [After installing](#after-installing-every-device).

### The Echo 2nd gen (radar)

The Echo 2nd gen (2017, `radar`) is built like the Dot inside: the same chip, sound card,
microphones, light ring and buttons. It takes the Dot's release, installer and daemon, which
recognizes it when it starts and drives its speaker, which has an amplifier of its own. From
dot-v1.0.19 the release carries its own Bluetooth kernel. Supported, tested on one unit so far.

Its USB is only on pads inside the case, so the install starts with opening it. The steps are in
the [TECHO5 Dot README](https://github.com/HuskerMinion/techo5-dot#echo-2nd-gen). It plays through
Amazon's own speaker tuning, read from the unit's files.

### The Echo Dot 3rd gen (donut)

The 2018 Echo Dot 3rd gen (model D9N29T, `donut`) is a different machine from the Dot 2, with four
microphones and another chip, but it takes the same release, installer and updates, with a build of
the daemon of its own. It keeps its own kernel, and Bluetooth comes as modules built for it.
Supported, tested on two units so far. The 2019 refresh and the Dot with a clock have no known unlock.

It's unlocked with the kamakiri-donut kit, over wires soldered to test pads under the base. TECHO5
goes where the kit put TWRP (`swdl`, which the unlock boots as recovery), and its store is on
userdata. The steps are in the
[TECHO5 Dot README](https://github.com/HuskerMinion/techo5-dot#echo-dot-3rd-gen). The way back to
TWRP is the same `to-twrp --yes`; from TWRP,
`adb shell sh /data/techo5-store/techo5/back-to-linux.sh` returns to TECHO5.

### The Echo Input (cupcake)

The 2018 Echo Input (model C1125P, `cupcake`) is the Echo Dot 3rd gen's board without a speaker: sound
comes from its 3.5 mm line out or a Bluetooth speaker, it has one LED in place of the ring, and only the
action and mute buttons. It runs the Echo Dot 3rd gen's release, installer and daemon build as they
are. **Working on one unit** so far, so keep the installer's backups and report what you find.
**Update Fire OS to 6.5.7.5** (`NS6575/8338`) before installing, by sideloading it in TWRP if the unit
came on something older: on 6.5.3 the Wi-Fi firmware crashes about two minutes after boot and the Echo
Input drops off the network.

It's unlocked with the kamakiri-cupcake kit over its micro-USB socket, with no soldering, by hand as
[its XDA thread](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-input-2018-cupcake.4797603/)
says. Everything after that is as on the Echo Dot 3rd gen, from TWRP. The steps are in the
[TECHO5 Dot README](https://github.com/HuskerMinion/techo5-dot#echo-input).

### Going back to TWRP or Fire OS

TECHO5 Dot lives in the Dot's recovery partition, where TWRP was, and asks for recovery on every
boot, so holding + at power-on starts TECHO5, not TWRP, and flashing Fire OS again changes neither.
The installer keeps the way back:

- **While TECHO5 runs** (SSH switched on in Home Assistant): `to-twrp --yes` puts the Dot's own TWRP
  back and reboots into it. From TWRP, `adb shell sh /cache/techo5/back-to-linux.sh` returns to
  TECHO5.
- **From amonet's fastboot mode** (see the unlock thread), with the `backups/<serial>/` folder the
  installer made:
  ```
  fastboot -s <serial> flash recovery backups/<serial>/recovery.img
  fastboot -s <serial> flash misc backups/<serial>/misc.img
  fastboot -s <serial> reboot
  ```
  The first puts TWRP back; the second puts back the boot setting from before the install, so the
  Dot stops going straight to recovery. Then hold + at power-on for TWRP, or power on normally for
  Fire OS.

Prefer to keep Fire OS? [EchoLocal](https://github.com/ygelfand/echolocal), the project TECHO5's daemon
is built on, runs on the unlocked Dot's Fire OS 6 with its own installer, and is the gentler path.

## Echo Spot (1st gen)

1. **Check the Fire OS version.** amonet-rook supports Fire OS **5.5.6.9, 5.5.5.2 and 5.5.3.4** only.
   On the Spot: Settings → Device Options → Device Software Version. If it's older, let it update
   first.
2. **Unlock it with amonet-rook.** Follow
   [[UNLOCK][ROOT][TWRP][UNBRICK] Echo Spot 2017 (rook)](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-spot-2017-rook.4754878/)
   (source: [R0rt1z2/amonet, branch mt8163-rook](https://github.com/R0rt1z2/amonet/tree/mt8163-rook)).
   Everything goes through the micro-USB port under the back cover. The bench unit was unlocked from
   Windows with the thread's `fastbrick` step (fastboot: hold Volume Up, Volume Down and Mute at
   power-on); the thread also has the Linux route. Plan for the Spot's data to be wiped.
   *Check:* the Spot boots into TWRP.
3. **Install LineageOS 18.1.** Follow
   [[ROM][UNOFFICIAL][11][rook] LineageOS 18.1 for the Echo Spot (2017)](https://xdaforums.com/t/rom-unofficial-11-rook-lineageos-18-1-for-the-amazon-echo-spot-2017.4762459/).
   *Check:* LineageOS boots.
4. **Prepare LineageOS:** join your Wi-Fi, and in Developer options (tap Build number seven times to
   show them) turn on **USB debugging** and **Rooted debugging**; the installer needs adb as root.
   If the on-screen keyboard won't type digits in the Wi-Fi password, add the network from the
   computer with `adb shell cmd wifi connect-network "<network>" wpa2 "<password>"`.
5. **Back it up** from TWRP (`adb reboot recovery` from LineageOS), with the Spot connected by USB:
   ```
   git clone https://github.com/HuskerMinion/techo5-spot
   cd techo5-spot
   python3 tools/backup-spot.py --serial <serial> --include-system
   ```
   Keep `backups/<serial>/`: it's the way back to LineageOS and Fire OS.
6. **Install TECHO5 Spot**, booted back into LineageOS with rooted debugging on:
   ```
   python3 tools/install-spot.py --serial <serial> --build-only
   python3 tools/install-spot.py
   ```
   The first run captures what it needs from this Spot, downloads and checks the release, and builds
   the boot image, touching nothing else. The second finds the Spot, asks what to call it in Home
   Assistant, asks once, with a summary, before anything is erased, then replaces LineageOS with TECHO5,
   with Bluetooth, and waits for the first boot. For a script: `--serial <serial> --name "Kitchen" --force`. `--logo` also replaces the bootloader's
   Amazon picture (needs `python3 -m pip install pillow`).
   *Check:* the round screen shows TECHO5's first run, with what needs typing done from a phone ([First run](setup.md#first-run)); the clock comes up once it is finished.
7. **Add it to Home Assistant**: see [After installing](#after-installing-every-device).

## Giving a device to someone else

Every installer (`install-show.py`, `install-athena.py`, `install-skylight.py`, `install-thinksmart.py`, `install-sparrow.py`, `install-dot.py`, `install-spot.py`) takes `--for-someone-else`; a Dot installed that way gets its network over Bluetooth with Improv. It asks for no Wi-Fi network, name or key, and writes none, and the device's first start clears anything an earlier owner left (the list is in the [setup guide](setup.md#giving-a-device-to-someone-else)). It leaves a small marker on the device, which then starts its own setup (on a Show the screen shows it as soon as the install ends, and it can be unplugged and given away as it is; the others start it the next time they are powered on). The new owner's Home Assistant can add it with nothing typed. Backups, the image and the first boot are the same as usual. It cannot be used with `--name`, `--wifi`, `--key-file` or `--ssh-key`.

```
python3 tools/install-show.py --for-someone-else
```

## Letting Home Assistant add it with nothing typed

`install-show.py`, `install-athena.py`, `install-skylight.py`, `install-thinksmart.py` and `install-sparrow.py` take `--let-home-assistant-add` for a device you install for yourself. Name, Wi-Fi and SSH key are written as usual, but no Home Assistant key: none is printed or kept in `backups/<serial>/`, and a key an earlier install left on the device is removed. On its first start with a network, the device lets a Home Assistant add it for 30 minutes: choose **Add** under Discovered, with nothing to type, and Home Assistant sets the key. If nobody adds it in time, the window shuts with a random key, and the setup page's **Let a Home Assistant add this device** (Network) opens another. SSH, with `--ssh-key`, starts once Home Assistant has added the device: the device keeps SSH off while it has no key. Home Assistant sends the key it sets over your network unencrypted, as it does for ESPHome devices, so use it on a network you trust. Adding a device with nothing typed needs a recent Home Assistant (tested with 2026.9). It cannot be used with `--key-file` or `--for-someone-else`.

```
python3 tools/install-show.py --name "Kitchen" --let-home-assistant-add
```

## After installing (every device)

1. **Add it.** Home Assistant discovers it as an ESPHome device (Settings → Devices & services).
   Paste the encryption key the installer printed (unless first run's Home Assistant step was answered with **Add it**: that sets a new key, so choose **Add** on the discovered device instead, with nothing to type). It's also saved in
   `backups/<serial>/home-assistant.key` (a Show or Spot installed before 2026-09-19:
   `backups/<serial>/api.psk`); keep that folder. Installed with `--let-home-assistant-add`, there is
   no key to paste: choose Add within 30 minutes of its first start (see
   [above](#letting-home-assistant-add-it-with-nothing-typed)).
2. **Allow it to perform Home Assistant actions.** On the device's ESPHome entry → Configure, turn on
   **Allow the device to perform Home Assistant actions**. The radio favorites, phone call events and
   some screen features need it.
3. **Pick a wake word** on the device's Assist satellite: Okay Nabu, Hey Jarvis, Hey Mycroft, Alexa,
   and seven more (Computer, Jarvis, Home Assistant and others), the same on every device. The first
   four are the light ones; the other seven take about seven times the processor time (see the
   [voice settings](setup.md#7-voice)).
4. **Updates** from then on come from Home Assistant's update card: signed releases install into the
   spare slot and roll back on their own if they don't come up healthy. **Update channel** in Home
   Assistant is *stable* unless you change it; *dev* follows test builds, for a device being worked
   on. **Install updates automatically** (in Home Assistant, or on the setup page's System tab,
   under Updates) installs a new release by itself between 2 and 5 AM, while nothing is playing. It
   is off until you turn it on.
   A regression that shows up after an update has committed itself is undone with **Roll back** in
   Home Assistant (diagnostic): the device boots the release in its other slot again, which
   **Other slot** shows. It refuses unless that slot is one that committed itself, and installing
   updates automatically skips the release rolled back from until a newer one is out.
5. **Optional:**
   - [phone calls](phone.md) through your own SIP provider;
   - SSH (keys only) through the `ssh_keys` action and the SSH switch;
   - cameras, radio lists and weather from the device's Home Assistant actions (see [actions.md](actions.md));
   - [to-do and shopping lists](setup.md#to-do-and-shopping-lists) on a Show, the Skylight or the Panel;
   - the [baby monitor](setup.md#the-baby-monitor), on a device with microphones;
   - one settings dashboard for all your devices ([ha-dashboard.md](ha-dashboard.md#a-settings-dashboard-for-all-your-devices));
   - multi-room audio through [Music Assistant](https://www.music-assistant.io/) (each device is a
     Sendspin player).

   **What multi-room audio trusts.** The Sendspin player is on from the first boot and takes a
   connection from anything on the network, with no key and no pairing — that is what lets Music
   Assistant find a device and play to it with nothing to set up. It also means a program on your
   Wi-Fi can play audio into the room and set the volume without being invited. It cannot listen: the
   microphones are not part of it, and nothing it sends reaches Home Assistant.

   That is a deliberate choice for a device on a home network, not an oversight, and it is the one
   thing on from the start that trusts the network rather than a key. AirPlay and Spotify Connect, on
   every device but the Panel app, trust it the same way, but only once you turn them on. If your Wi-Fi has
   guests on it, or anything you would not hand a speaker to, turn the player off per device with the
   Sendspin switch in Home Assistant, and leave those two off.

   Inbound, a device takes nothing on Wi-Fi but what it serves: the Home Assistant API, mDNS, SSH
   (only while its switch is on), Sendspin, the setup page and its views, and AirPlay, Spotify
   Connect, DLNA, phone casting and the camera's RTSP stream and ONVIF discovery (only while theirs are). The Snapcast client listens on nothing: it dials the server it is
   given, only while its switch is on.

Next: **[Setting it up](setup.md)**, for photos, weather, cameras, music and the night settings.

### If Home Assistant does not find it

Home Assistant finds these devices over mDNS, the same way it finds ESPHome boards.

- **A different subnet or VLAN.** mDNS does not cross subnets on its own. Either put Home Assistant
  and the device on the same one, or set up an mDNS reflector on the router for `_esphomelib._tcp`
  (and `_sendspin._tcp` for multi-room audio).
- **Home Assistant in Docker.** A container on the default bridge network never sees mDNS, so nothing
  is discovered. Run it with `network_mode: host` (Docker Compose) or `--network host`; macvlan works
  too.
- **Add it by hand instead.** Settings → Devices & services → ESPHome → Add device, then the device's
  address, port 6053, and the encryption key from `backups/<serial>/`. This works without mDNS, as
  long as Home Assistant can reach the address.

### If it listens but does not answer out loud

The device wakes, the screen shows the answer, and nothing is spoken. That is almost always the voice
pipeline rather than the device: Home Assistant is replying in text only.

1. **Settings → Voice assistants**, and open the pipeline this device uses. That is the one marked
   Preferred, unless you picked another one in the device's Assistant list.
2. Look at **Text-to-speech**. If it says None, choose an engine (Piper, Home Assistant Cloud, Google
   Translate), press Update, and ask the device something again.
3. **Still silent with an engine set?** Try Home Assistant's speech straight at the device: Settings →
   Developer tools → Actions, search for `tts.speak`, put your text-to-speech entity in as the target,
   the device's media player entity in Media player entity, type a message and press Perform action.
   - If it speaks, the pipeline is what is wrong: back to step 2.
   - If it stays silent, the device's own log says whether any audio arrived. On the device's setup
     page, **Status → Download diagnostics** gives the last of it, and that file can go straight
     into an issue. With SSH on, the whole log is `/data/techo5-linux/techo5.log` (`echod.log` on
     the Dot).
4. **The reply's address.** Replies come from an address Home Assistant gives the device for the
   audio, at full quality, and play as the speech arrives. The device has to be able to reach that
   address. Where it cannot, it says so in its log (`the reply could not be fetched from Home
   Assistant`) and asks Home Assistant for the replies over its own connection instead, at 16 kHz,
   until it restarts; that reply is the one lost. Fixing the address (below) brings full-quality
   replies back after a restart. The **Reply delivery** setting only chooses how the audio is
   buffered: *Whole file* (the default) and *Streamed* fetch the reply once the agent has written it,
   *Early* while the agent is still writing it, when Home Assistant offers that (an agent that
   streams its answer): long answers start sooner, at the cost of a possible pause where the agent is
   slower than the speech.
5. **Home Assistant on HTTPS with its own certificate.** If Home Assistant's address is `https://` with
   a self-signed certificate, or one issued for a different name than the one the device is given,
   the device refuses the download and the log says `x509: certificate`. The fix that keeps checking
   is to give Home Assistant a certificate for the name it is reached by, and where that certificate
   comes from a certificate authority of your own, to give the device that authority on the setup page
   ([A certificate authority of your own](setup.md#a-certificate-authority-of-your-own)). Where a
   proxy in front of Home Assistant does the HTTPS and Home Assistant itself serves plain HTTP,
   setting its internal URL (Settings → System → Network, **Local network**) to the plain `http://`
   address on your network works too; where Home Assistant serves HTTPS itself, the internal URL has
   to be `https://` as well, or radio streams and replies get no answer. Otherwise turn on
   **Skip certificate checks**, a diagnostic switch on the device in Home Assistant. It covers what
   the device downloads for Home Assistant and the screen and the media it plays (replies and announcements, wake word
   models, slideshow pictures, radio and video streams), which is why it is off by default; the device's Settings screen shows
   *Certificate checks: Off* while it is on. Updates never use it: they always check GitHub's
   certificate and the release signature.

## Windows, Linux or macOS

| Step | Windows | Linux | macOS |
|---|---|---|---|
| Unlock: Show 5 (amonet-cronos) | Yes (fastbrick) | Yes | Use a Linux live USB |
| Unlock: Dot (amonet-biscuit) | Yes (`fastbrick.bat`/`fastbrick.ps1`, in the release ZIP) | Yes | Yes (`fastbrick.sh`, with `bin/fastboot-macos` from the v2.0.1 release ZIP) |
| Unlock: Spot (amonet-rook) | Yes (fastbrick, as on the bench unit) | Yes | A Linux live USB, or `fastboot -S 1G` (below) |
| LineageOS (Show 5, Spot) | Yes | Yes | Yes (TWRP and `adb` only) |
| Install TECHO5 on the Show 5 (`install-show.py`) | **Yes** | **Yes** | **Yes** |
| Fire OS 6574.1, root, adb key (Dot) | Yes | Yes | Yes |
| Install TECHO5 Dot (`install-dot.py`) | **Yes** | **Yes** | **Yes** |
| Install TECHO5 Spot (`install-spot.py`) | **Yes** | **Yes** | **Yes** |
| Install TECHO5 on the Show 8 2nd gen (`install-athena.py`) | **Yes** | **Yes** | **Yes** |
| Install TECHO5 on the Skylight (`install-skylight.py`) | **Yes** | **Yes** | **Yes** |
| Updates after that | Home Assistant | Home Assistant | Home Assistant |

**On Linux:**
- A serial terminal for working on a unit by hand: `screen /dev/ttyACM0 115200` (or `picocom`).
- If ModemManager is installed, stop it while working with serial consoles and the BootROM
  (`sudo systemctl stop ModemManager`); it grabs new USB serial ports.

**On macOS:**
- `screen` is built in, for working on a unit by hand: `screen /dev/cu.usbmodem* 115200`.
- The amonet BootROM steps need Linux. A live USB (Ubuntu) is more reliable than a virtual machine:
  the exploit re-enumerates USB mid-way, and VM USB passthrough often loses the device.
- The Dot's unlock runs straight from a Mac: amonet-biscuit's `fastbrick.sh` works in the Dot's
  fastboot mode, never the BootROM. This needs `amonet-biscuit-v2.0.1.zip`, the release attached to
  the [XDA thread](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-dot-2nd-gen-2016-biscuit.4761416/): its `fastbrick.sh` picks `bin/fastboot-macos` on macOS (a universal build, Apple
  Silicon and Intel), clears the quarantine flag macOS puts on it, and runs on macOS's own bash 3.2
  without `timeout`. The `mt8163-biscuit` branch on GitHub is still v2.0.0, which has none of this
  and ships only Linux and Windows `fastboot`; with that one, use a Linux live USB.
- The Spot's unlock also works straight from a Mac with Apple Silicon, tested on one unit
  ([#394](https://github.com/HuskerMinion/techo5/issues/394)). Its `fastbrick.img` is 32 bytes over the
  download size the Spot reports, so current `fastboot` refuses it; `-S 1G` makes it send the image
  whole. Use Google's current platform-tools, not an old Intel build under Rosetta. In the amonet-rook
  folder, with the Spot where `fastbrick.sh` expects it, run this loop, and stop it with Ctrl+C once
  the Spot shows TWRP (the first try is usually refused, a later one hangs and then TWRP comes up):

  ```
  while true; do perl -e 'alarm 8; exec @ARGV' fastboot -S 1G flash brick bin/fastbrick.img; sleep 1; done
  ```
- The installers work from Terminal once the device is unlocked (and, for the Show 5 and the Spot,
  on LineageOS).

**On Windows:** type `python` for `python3`. Git Bash is only needed for building images yourself
(each repository's `docs/building.md`).

## If something goes wrong

- **Before TECHO5 is installed:** each XDA thread has an unbrick section. Don't improvise with
  bootloader images; that is how Echos get hard-bricked.
- **After:** every TECHO5 device falls back to its previous slot, and then to a rescue environment
  with a USB serial console, if a boot doesn't come up healthy. The Show and Spot keep TWRP; the
  Dot keeps a copy of it (see [Going back to TWRP or Fire OS](#going-back-to-twrp-or-fire-os)). Each
  repository's docs describe the way back to LineageOS or Fire OS.
- **The installer stops on a checksum:** A download that fails its checksum is tried once more; if it fails again, the error says how many bytes arrived, to compare with the size on the release page (fewer means the connection dropped; the same number means antivirus or a proxy changed the file).
- Ask in the project's GitHub issues, with the device, the step and what it printed.

## Credits

The unlocks are the work of [R0rt1z2](https://github.com/R0rt1z2) and k4y0z (amonet, kaeru and the
Echo TWRP builds); LineageOS for these devices is R0rt1z2's and
[amazon-oss](https://github.com/amazon-oss)'s. TECHO5's daemon is built on
[EchoLocal](https://github.com/ygelfand/echolocal) by Yuri Gelfand. The Echo Dot steps come from
[@proffalken](https://github.com/proffalken)'s
[write-up](https://gist.github.com/proffalken/377ae50146affe1886dddaaacb87926b) of installing TECHO5
Dot from Linux, whose fixes also made the installers cross-platform.
