# Installing TECHO5 on an Echo Show

Step by step, from an Echo Show running LineageOS to one running TECHO5. The 1st gen Show 5
(`checkers`), the 2nd gen Show 5 (`cronos`) and the 1st gen Show 8 (`crown`) take the same steps;
where a board differs, this says so, and the installer picks each one's own boot image out of the
release. Written from a first install on a second unit (2026-09-16), with the Show 8's names taken
from the crown release and `tools/install-show.py`; placeholders: `<serial>` is the unit's
adb/fastboot serial, `<address>` its IP address on your network, `<wifi-name>` your Wi-Fi network's
name (SSID), `<version>` a release such as `v0.2.7`.

**This erases Android.** LineageOS on the `system` partition is replaced by the TECHO5 slot store.
The one part of LineageOS TECHO5 keeps is its `vendor` tree (the Wi-Fi and Bluetooth drivers and
firmware): releases don't carry it, so it is copied into the store before the partition is erased.
`userdata` is kept (TECHO5 reads the Wi-Fi network Android saved from it), and TWRP stays in
`recovery`, so LineageOS can be put back with TWRP and its zip.

The 2nd gen Show 8 (`athena`) installs differently: no LineageOS, TECHO5's own 64-bit mainline kernel
written to `boot` and the TECHO5 image written to `system`, both from TWRP. Three screen panels
are tested so far (ILI9881C with BOE glass, JD9365 with KD/HSD glass, JD9365 with BOE glass (new)); the installer checks, and tries
the others with `--force-panel`. See [install-athena.md](install-athena.md).

## Unlock the bootloader first

**The bootloader has to be unlocked before any of this works.** Running LineageOS does not mean it
is: the unlock is a separate exploit, with a shorting trick to get the device into BROM mode, not a
`fastboot flashing unlock`. Without it the installer stops at the first write with

```
FAILED (remote: 'the command you input is restricted on locked hw')
```

- Show 5 **2nd gen** (cronos):
  [amonet-cronos](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-5-2nd-gen-2021-cronos.4772596/)
- Show 5 **1st gen** (checkers):
  [amonet-checkers](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-5-1st-gen-2019-checkers.4762900/)
- Show 8 **1st gen** (crown):
  [amonet-crown](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-8-1st-gen-2019-crown.4766687/)

**Unlocked before v2.0.0?** A Show 5 2nd gen unlocked with amonet-cronos 1.x is unlocked, but in
the older way: a microloader at the front of `boot` and `recovery` rather than kaeru, and fastboot
still says `unlock_status: false`. The installer fails on it at the same write. Flash
`amonet-cronos-v2.0.1.zip` in the unit's TWRP (the upgrade path the unlock thread gives), then run
the installer. Afterwards fastboot reports `product: CRONOS` and `unlock_status: true`, and TWRP is
3.7.0. Signs of the old unlock: TWRP 3.2.3, `fastboot getvar product` answering `CHECKERS`, and
`adb reboot recovery` from TWRP starting Android instead.

**`image is not a boot image`?** If `fastboot flash boot` prints `[amonet] Injecting microloader...`
and then fails with `FAILED (remote: 'image is not a boot image')`, the Show 5 2nd gen runs another
build of the unlock, one that rewrites the boot image on its way in. Nothing is written, and
`fastboot continue` starts the unit again. Flash `amonet-cronos-v2.0.1.zip` in TWRP as above. On a
Show 5 2nd gen the installer reads the unlock's version first (`fastboot getvar kaeru-version`;
v2.0.1 answers `2.0.0`) and stops before flashing when it is another one; `--any-unlock` flashes
anyway.

## What you need

- An Echo Show, **unlocked as above**, running LineageOS 18.1 — the 2026-09-04 `cronos` (v0.4),
  `checkers` (v0.7) or `crown` (v0.5) build, not a newer one — connected to your Wi-Fi in Android, with USB debugging on.
- Its power adapter and a USB **data** cable to the PC. Keep it on mains power while flashing.
- A Windows, Linux or macOS computer with `adb` and `fastboot` (Android platform tools).
- Home Assistant with the ESPHome integration.

## The quick way: one command

With Python 3, `adb`, `fastboot` and `git` (setup for each system:
[getting started](getting-started.md#set-up-your-computer-once)):

```
git clone https://github.com/HuskerMinion/techo5
cd techo5
python3 tools/install-show.py --dry-run   # download and check the release only
python3 tools/install-show.py
```

On Windows, type `python` instead of `python3`, and run it in Command Prompt or PowerShell. In Git Bash
put `winpty` before the command, or the Wi-Fi passphrase can't be asked for.

Run like that, it finds the Show (asking which, if several are plugged in), asks what to call it in
Home Assistant, and shows a summary and asks once before the first step that can't be undone. From a
script, give everything as switches instead: `--serial <serial> --name "Kitchen" --force`, and it asks
nothing (it also asks nothing, and stops rather than guess, when its input or output isn't a terminal).
A Show you are giving away takes `--for-someone-else` instead (no name, network or key is written); see
[Giving a device to someone else](getting-started.md#giving-a-device-to-someone-else).

It does steps 1 to 6 below: downloads the latest release and checks the boot image and root filesystem
against their checksums (a download that fails its checksum is tried once more, and the error says how many bytes arrived), keeps LineageOS's boot image in `backups/<serial>/` when adb is root (**Rooted debugging** on in Developer options), flashes,
creates the slot store over the USB serial console, provisions the name and
the Home Assistant key (kept in `backups/<serial>/home-assistant.key`), and waits for the first boot.
`--ssh-key ~/.ssh/id_ed25519.pub` also turns SSH on with your key. Then go to
[step 7](#7-add-it-to-home-assistant).

On Linux you may need to be in the `dialout` group for the serial console
(`sudo usermod -aG dialout $USER`, then log in again), and ModemManager, if installed, should be
stopped while installing (`sudo systemctl stop ModemManager`). The installer checks both before it
changes anything and says so; if the console still can't be opened later, it says that too while it
waits, and it can be fixed in another terminal without stopping the install.

### Straight from TWRP, without starting LineageOS

A unit fresh from its unlock sits in TWRP, and it doesn't have to start LineageOS at all. LineageOS is
only needed for the Wi-Fi and Bluetooth drivers on its system partition, which TWRP can install without
booting it. Download the **2026-09-04** LineageOS zip the getting started guide links
(`lineage-18.1-20260904-UNOFFICIAL-cronos.zip` for `cronos` v0.4,
`lineage-18.1-20260904-UNOFFICIAL-checkers.zip` for `checkers` v0.7, or
`lineage-18.1-20260904-UNOFFICIAL-crown.zip` for `crown` v0.5; a newer one is not supported yet), then,
with the unit in TWRP:

```
python3 tools/install-show.py --lineage-zip ~/Downloads/lineage-18.1-20260904-UNOFFICIAL-cronos.zip --wifi "<wifi-name>"
```

Replace `<wifi-name>` with your Wi-Fi network's name, and use `checkers` or `crown`'s zip file name on
those models (if you pass just the file name, the installer also checks `~/Downloads` and the parent
folder). Before the one question it saves the unit's small partitions (bootloader chain, logo and the rest) into
`backups/<serial>/partitions/`, each checked against its size. After it, it formats userdata (Fire OS's
data), installs the zip from TWRP, checks that its Wi-Fi driver is built for the kernel TECHO5 uses, and
goes on as above. `--wifi` asks for the network's passphrase and sends the unit only the WPA key made
from it. Without `--wifi`, the Show opens its Wi-Fi page by itself a little after it starts.

On a Show 5 (1st or 2nd gen) or a Show 8 1st gen (both from TWRP and from LineageOS) it also puts the TECHO5 logo in place of Amazon's at boot. The logo lives in the
unlock's bootloader (kaeru, in `expdb`), so it is only written over the kaeru it was made for, and read
back from the flash; if the read back is wrong, the saved `expdb` goes straight back. Any other unit
keeps Amazon's logo. `--amazon-logo` keeps it too. See [Boot logo](hardware.md#boot-logo-lk).

A Show that has no network it can join, or one in a house whose Wi-Fi it doesn't know, can also be
given one over its USB cable while it runs TECHO5:

```
python3 tools/show-wifi.py "<wifi-name>"
```

It asks for the passphrase, saves the network on the unit in place of the ones it had, restarts it, and says whether it joined.

If an install stops partway, after the boot image was flashed, the unit is left in the rescue
environment (its screen shows color bars, TECHO5 and a ticking clock, or RESCUE on a boot image built
from newer sources) and a re-run can't see it over adb; the installer says so. The
unit isn't lost: finish the install by hand on its USB serial console, as
[If the install stops at the slot store](#if-the-install-stops-at-the-slot-store) says.
`STORE=/store slotctl status` there says how far it got.

## By hand

The same steps, typed. On Windows work in Git Bash, which rewrites arguments that look like paths,
including paths on the device, so set `export MSYS_NO_PATHCONV=1` first or `adb push … /sdcard/…`
lands somewhere else. Linux and macOS shells need nothing extra.

If more than one Android or fastboot device is plugged in, pass `-s <serial>` to every `adb` and
`fastboot` command and check `adb devices -l` first.

## 1. Get the boot image

The boot image is the kernel plus the small rescue environment that sets a unit up. Two ways:

- **From a release (simplest).** Download `techo5-boot-<version>.img` — on an Echo Show 5 1st gen
  (checkers), `techo5-boot-checkers-<version>.img`, and on an Echo Show 8 (crown),
  `techo5-boot-crown-<version>.img`, each built against that board's own
  kernel and device tree — from the same
  [release](https://github.com/HuskerMinion/techo5/releases) as the root filesystem. The boot image
  changes rarely, so a release may not carry one for your model; when yours doesn't, take it from
  the newest earlier release that does. It carries no SSH key, so steps 4 and 5 are typed into the unit's
  **USB serial console**.
- **Built yourself with your own SSH key**, to SSH into the rescue environment instead:

  ```
  ssh-keygen -t ed25519 -f techo5_ed25519        # into your inputs directory
  ```

  then build the kernel and boot image as [docs/building.md](building.md) describes.

Either way the kernel is the LineageOS commit the Show's own kernel came from, so the vendor Wi-Fi
and Bluetooth modules load. Check before flashing:

```
adb -s <serial> shell uname -r      # must be 4.9.337-g8d928c5176cc
```

That is the 2026-09-04 LineageOS build (`cronos` v0.4, `checkers` v0.7, `crown` v0.5). The builds of
2026-10-14 run 4.9.337-g9ef8b783847e, a newer commit with a different kernel configuration, and are not
supported yet: flash the 2026-09-04 zip in TWRP, or install from TWRP with `--lineage-zip`.

## 2. Put the root filesystem on the unit

Download `techo5-rootfs-<version>.tar.gz` from the latest
[release](https://github.com/HuskerMinion/techo5/releases) and copy it to the unit's storage, which
TECHO5 can read from its rescue environment:

```
adb -s <serial> push techo5-rootfs-<version>.tar.gz /sdcard/Download/
adb -s <serial> shell md5sum /sdcard/Download/techo5-rootfs-<version>.tar.gz   # compare with your copy
```

## 3. Flash the boot image

```
adb -s <serial> reboot bootloader
fastboot devices                                  # exactly the unit you mean
fastboot -s <serial> flash boot techo5-boot-<version>.img    # or your own build/techo5-boot.img
fastboot -s <serial> continue
```

The unit boots the TECHO5 initramfs. With LineageOS still on `system` there is no slot store, so it
stays in the **rescue environment**: it joins the Wi-Fi network Android saved and shows a test screen,
color bars with TECHO5 and a ticking clock. That is exactly where you should be. (A boot image built
from newer sources puts **RESCUE** on the screen instead, with a line saying why — at this point, "No
slot store yet - normal at install".) Open a root shell on it:

- **USB serial console** (any boot image), at 115200 baud; press Enter for a `#` prompt:
  - Windows: a new "USB Serial Device (COMn)" in Device Manager; open it in PuTTY (connection type
    Serial).
  - Linux: `screen /dev/ttyACM0 115200` (or `picocom -b 115200 /dev/ttyACM0`).
  - macOS: `screen /dev/cu.usbmodem* 115200`.
- **SSH** (a boot image built with your key), within about a minute:

  ```
  ssh -i techo5_ed25519 root@<address>
  ```

> **The released boot image carries no key, and rescue will not invent one.** It reads
> `/data/misc/techo5/ssh/authorized_keys` off the unit's own storage and starts SSH only if that file
> has something in it. On a unit that has never had a key put there — which is every unit being
> installed for the first time — rescue has **no** network way in, and the USB serial console above is
> the only way to reach it. That is deliberate: a published image with a key inside would be a key
> everybody has. It does mean the serial cable is not a fallback, it is the route, so have one that
> carries data before you flash.

## 4. Create the slot store and install

In the rescue shell. `mkstore` is the step that erases LineageOS.

```
touch /tmp/stay                                   # keep the rescue environment up
cat /proc/idme/serial                             # the unit you mean
mkdir -p /data/techo5-linux
tar -cf /data/techo5-linux/vendor.tar -C /android/system vendor   # this unit's drivers and firmware
tar -tf /data/techo5-linux/vendor.tar | grep mt76x8_wlan.ko       # must list the Wi-Fi driver
```

Go on only if the last line listed the Wi-Fi driver: the next block erases the only other copy of
this unit's drivers. If it listed nothing, stop here and open an issue.

```
umount /android                                   # LineageOS's system, mounted read-only
PATH=/usr/local/sbin:$PATH
slotctl mkstore /dev/mmcblk0p12 --i-know-this-erases-it
tar -xf /data/techo5-linux/vendor.tar -C /store   # kept in the store from now on
STORE=/store slotctl install /data/media/0/Download/techo5-rootfs-<version>.tar.gz
[ -e /store/slots/a/vendor/lib/modules/mt76x8_wlan.ko ] || { mkdir -p /store/slots/a/vendor && cp -a /store/vendor/. /store/slots/a/vendor/; }
rm /data/techo5-linux/vendor.tar
STORE=/store slotctl status                       # slot a: trial 3
```

If `mkfs failed` mentions `libgcc_s.so.1`, the boot image predates the fix (one older than v0.2.8):
take the library from the root filesystem and run `mkstore` again.

```
tar xzf /data/media/0/Download/techo5-rootfs-<version>.tar.gz -C /tmp ./usr/lib/libgcc_s.so.1
cp /tmp/usr/lib/libgcc_s.so.1 /usr/lib/
```

## 5. Provision before the first boot

Still in the rescue shell. None of this is required, but each saves a step later.

```
mkdir -p /data/misc/techo5
printf 'Kitchen\n' > /data/misc/techo5/name       # the name Home Assistant shows

# The ESPHome encryption key. Keep the printed value for Home Assistant.
umask 077; head -c 32 /dev/urandom | base64 > /data/misc/techo5/psk; cat /data/misc/techo5/psk

# Only with a boot image built with your key: keep SSH after the switch to the slot. Otherwise
# skip these four lines; SSH stays off, and a key comes later from Home Assistant (ssh_keys).
mkdir -p -m 700 /data/misc/techo5/ssh
cp /root/.ssh/authorized_keys /data/misc/techo5/ssh/authorized_keys
chmod 600 /data/misc/techo5/ssh/authorized_keys
printf '{"security":{"ssh":true}}\n' > /data/misc/techo5/state.json   # only on a unit with no state.json yet
sync
```

## 6. Boot TECHO5

The rescue environment's PID 1 is a script, so a plain `reboot` does nothing:

```
/bin/busybox.static reboot -f
```

The first boot after `adb reboot bootloader` may stop at the bootloader ("hacked fastboot") once.
Continue it from the PC:

```
fastboot -s <serial> continue
```

The unit boots slot a, the daemon starts, and after five minutes of running the slot commits
(`slotctl status`: `good`).

## 7. Add it to Home Assistant

Settings → Devices & services: the unit appears under Discovered as an ESPHome device with the name
from step 5. Add it and paste the key printed in step 5 when asked. If it does not appear, add the
ESPHome integration by hand with host `<address>` and port 6053.

Installed with `install-show.py --let-home-assistant-add`, there is no key: choose Add within 30
minutes of the unit's first start on the network, with nothing to type, and Home Assistant sets one.
By hand, the same comes from leaving out the key in step 5 and writing an empty marker instead
(`: > /data/misc/techo5/adopt-on-first-start`); the daemon honors it once, and ignores it on a unit
that has a key. SSH, with `--ssh-key`, starts once Home Assistant has added the device: the device keeps SSH off while it has no key. Home Assistant sends the key it sets over your network unencrypted, as it does for ESPHome devices, so use it on a network you trust. Adding a device with nothing typed needs a recent Home Assistant (tested with 2026.9).

Then:

- **Time zone**: nothing to set. The unit starts on UTC and takes Home Assistant's zone as soon as it
  connects, and keeps it from then on. A unit with no internet can use a time server on your own
  network (setup page, Network, Time server), or takes Home Assistant's time when it connects.
- **Wake word**: the default is "Alexa". Change it on the device (swipe down from the top, Sound,
  Wake word) or in Home Assistant; the other follows.
- **Home Assistant access** (optional, for the forecast page, local radio stations and the radio's
  star, the list of weather sources, and cameras): on the device's setup page, **Network** tab, choose
  **Connect to Home Assistant** and sign in. Or create a long-lived access token on your Home Assistant
  profile page and run the `esphome.<device>_home_assistant` action with `url` (like
  `http://192.168.1.20:8123`) and `token`.
- **Weather**: Home Assistant's own forecast by default. To show another weather entity, use the
  settings screen (General, Weather), the "Weather source" select, or `esphome.<device>_home_weather`.
- **Radio**: three ways to get stations onto the device, none of which needs the others. See
  [Radio](#radio) below.
- **Security**: SSH, and the camera and screen pages on port 8181, have switches on the settings
  screen (Privacy) and in Home Assistant. SSH keys only come from Home Assistant (`esphome.<device>_ssh_keys`).
- **Updates**: the firmware update entity installs new releases into the other slot, reboots, and
  falls back if the new slot does not settle. The boot image is not part of an update; see
  [Updating the boot image](#updating-the-boot-image).
- The old Android integrations for the unit (ShowAssist, the View Assist companion) can be deleted.

## The microphone mute

On the **2nd gen Show 5** the mute works as on the 2nd gen Show 8, on LineageOS's kernel and on
TECHO5's own kernel alike: two mutes, one on top of the other.

- **The mute button** sets the hardware latch and the red light comes on. Only the button lets it go
  again: Home Assistant and the screen can't unmute it, and Home Assistant's switch goes straight back
  on when they try.
- **Home Assistant** (the **Microphone mute** switch) and **the screen** (the microphone switch in
  the settings sheet) mute in software: the microphones hand on nothing but silence, and they can
  switch them back on. The red light stays off for this mute, since it belongs to the button's latch;
  the screen shows **MICROPHONE OFF** at the top instead, even with **Show Microphone off** turned
  off. It is kept over a restart.
- **The button always wins.** Pressed while Home Assistant or the screen has muted the microphones,
  it sets the latch as well. Pressed again, it lets the latch go and **both mutes come off**: the
  microphones are live, Home Assistant's switch goes off, and the screen shows a short card saying so.

The table of what each step does, and what the screen shows, is in the 2nd gen Show 8's guide
([The microphone mute](install-athena.md#the-microphone-mute)); the 2nd gen Show 5 behaves the same.
The software mute is as strong as the device's own software; for a mute nothing on the device can
undo, use the button. The camera goes off with either mute.

On the **1st gen Show 5** and the **1st gen Show 8** there is one mute, the latch: muting from Home
Assistant or the screen sets it (red light), and only the button lets it go.

## Updating the boot image

A firmware update replaces the root filesystem and leaves the boot image (the kernel) alone. When a
release has a new boot image for your model, put it on over SSH. The release's notes say what a new
image changes. For the 1st gen Show 5 and the Show 8 it is `techo5-boot-checkers-<version>.img` or
`techo5-boot-crown-<version>.img`. A unit installed before v1.2.10 needs one so that it starts with
headphones plugged in instead of stopping at the logo, and one from before v1.0.1 needs one for the
camera after a quick tap to unmute. The 2nd gen Show 5 uses `techo5-boot-<version>.img`.

The MT8163 boot images (the 1st and 2nd gen Show 5 and the Show 8) of releases after v1.6.65 carry
the fix for #917: a late SPI interrupt after a timed out microphone transfer no longer restarts the
unit, and the microphones keep working after a failed transfer. An update from Home Assistant does
not bring it; flash the new boot image as below.

Turn **SSH** on, then from the folder you downloaded the image to:

```
scp -O techo5-boot-<board>-<version>.img root@<address>:/tmp/boot.img   # techo5-boot-<version>.img on a 2nd gen Show 5
ssh root@<address>
```

On the unit, check that the board is the one the image is for (`cronos`, `checkers` or `crown`), that the
checksum matches the release's `SHA256SUMS`, then write it to the boot partition and restart:

```
grep -o 'androidboot.product=[a-z]*' /proc/cmdline
sha256sum /tmp/boot.img
p=$(grep -l '^PARTNAME=boot$' /sys/class/block/mmcblk0p*/uevent); p=/dev/$(basename $(dirname $p))
[ -b "$p" ] && dd if=/tmp/boot.img of=$p bs=1M conv=fsync && sync && reboot
```

Settings, slots and Home Assistant are kept; only the kernel and the rescue environment change.
To go back, do the same with the image from the release you had before. If the unit no
longer starts, flash that image with fastboot as in [step 3](#3-flash-the-boot-image).

## Radio

There are three places a station can come from. Any of them works on its own.

**1. Radio Browser.** On a Show, swipe in from the right edge of the clock and choose Radio; on a
Spot, turn the dial to Radio. The device lists stations near home and popular ones. Where the lists
come from, and what plays a station, depends on the Home Assistant token:

- **With the token**, the lists come from the Radio Browser integration Home Assistant sets up by
  itself, and a station plays through Home Assistant: the device asks for it with
  `media_player.play_media` on its own player, and Home Assistant fetches the stream and converts it
  for the device. "Near home" is worked out from the location set in Home Assistant, so set that if
  the list looks like somebody else's country. The integration is optional: if it is not set up, the
  device asks radio-browser.info itself, as below, for stations near the place set on its setup
  page, or near Home Assistant's location when no place is set there.
  The hosts the device reaches are in [What a TECHO5 device contacts on the internet](network.md).
- **Without it**, the device asks radio-browser.info itself, for stations near the place set on its
  setup page, and plays the stream itself, with no Home Assistant in the path. Only MP3 stations are
  listed then, the kind the device plays on its own, unless the device's Music Assistant connection
  is set up and reachable to play the rest.

**2. Stations kept on the device (needs nothing at all).** Open the setup page (Settings, Privacy,
Setup page) and add a station as a name and the address of its stream. The device plays these
itself, so they work with Home Assistant switched off, which is the point of them. Only an `http` or
`https` address is kept. They appear under Radio as "On this device", beside the lists that need
Home Assistant.

  On a Dot these can be typed on the setup page but not yet started: the radio page belongs to the
  screen, and a Dot has none. Ask it for music through Home Assistant until that is fixed.

**3. Your own favorites in Home Assistant.** If you already have an input_select of stations and a
script that plays one, wire them up with the `esphome.<device>_home_radio` action (all of it in
[Wire up the radio page](actions.md#wire-up-the-radio-page)). The device calls the script over its
ESPHome connection, which needs **Allow the device to perform Home Assistant actions** turned on in
its ESPHome entry (Configure); without it, picking a favorite does nothing. Home Assistant refuses
the call without telling the device, so when nothing of the station shows up within a few seconds,
the screen says so: "Home Assistant didn't start the stream", asking about that setting, and the log
says `Home Assistant did not start the station`. Every argument has to be in the call, even the ones with a default: send `""` for those, or Home Assistant refuses the call
with `required key not provided`.

| Argument | What it is |
|---|---|
| `stations` | `input_select` entities whose options are station names, comma separated, listed in that order |
| `now` | an entity whose state names the station playing, shown on the screen while it plays |
| `service` | the script that plays a station, e.g. `script.radio_play_on_speaker` |
| `field` | the script's station argument (`""` for `station`) |
| `speaker_field` | the script's argument for which speaker to play on (`""` for `speaker`) |
| `speaker` | this device's media player entity, or `""` for the device to work it out itself |

The device calls that script with the station name and its own media player entity, and the script
decides what to play. A short script is enough:

```yaml
radio_play_on_speaker:
  fields:
    station: {}
    speaker: {}
  variables:
    urls:
      "KXYZ 101.1": "https://stream.example.org/kxyz"
      "The Mountain": "https://stream.example.org/mountain"
  sequence:
    - action: media_player.play_media
      target: { entity_id: "{{ speaker }}" }
      data:
        media_content_type: music
        media_content_id: "{{ urls[station] }}"
```

The `input_select`'s options are the station names the Favorites list shows, and the keys in `urls`
are the same names (without an " on TuneIn" or " on iHeartRadio" at the end, which the device drops
before it calls the script). In Home Assistant's script editor (**Edit in YAML**), leave out the
first line, which is the script's id, and paste the rest one level less indented.

**Stations from more than one place.** A station without a plain stream address can be played
another way in the same script. This one plays a stream address if it has one, a Radio Browser
station by its id (the `stationuuid` on radio-browser.info), and asks Music Assistant for anything
else by name, which is how TuneIn stations play (with the TuneIn provider added in Music Assistant):

```yaml
radio_play_on_speaker:
  fields:
    station: {}
    speaker: {}
  variables:
    urls:
      "KXYZ 101.1": "https://stream.example.org/kxyz.mp3"
    radio_browser:
      "The Mountain": "<stationuuid>"
    # This device's player from the Music Assistant integration, not its ESPHome one
    music_assistant_player: media_player.kitchen_2
  sequence:
    - choose:
        - conditions: "{{ station in urls }}"
          sequence:
            - action: media_player.play_media
              target: { entity_id: "{{ speaker }}" }
              data:
                media_content_type: music
                media_content_id: "{{ urls[station] }}"
        - conditions: "{{ station in radio_browser }}"
          sequence:
            - action: media_player.play_media
              target: { entity_id: "{{ speaker }}" }
              data:
                media_content_type: music
                media_content_id: "media-source://radio_browser/{{ radio_browser[station] }}"
      default:
        - action: music_assistant.play_media
          target: { entity_id: "{{ music_assistant_player }}" }
          data:
            media_id: "{{ station }}"
            media_type: radio
```

The device drops " on TuneIn" or " on iHeartRadio" from the end of a name before it calls the
script, so an option "BBC Radio 1 on TuneIn" reaches it as "BBC Radio 1".

**Done when.** `home_radio` is called once, from Developer Tools → Actions or a script; the device
keeps the wiring and follows the entities from then on, so it is called again only to change them.
The device only reads `now`. Have the play script (or an automation) set it to the station's name
each time one starts, with an `input_text` for instance. When the device cannot name a stream itself,
which is most of the time, it is the name the screen shows while a station plays and the name the
star saves:

```yaml
    - action: input_text.set_value
      target: { entity_id: input_text.radio_now }
      data: { value: "{{ station }}" }
```

**A station of your own.** The song and the cover come from iHeartRadio or TuneIn, looked up by the
station's name, so a station on neither shows only its name. If yours publishes what it plays (a
now-playing address, say), make `now` a template sensor whose state is the station's name and whose
attributes carry the song, named as a media player's: `media_title`, `media_artist`,
`media_album_name` and `entity_picture` (an address, or a path on Home Assistant such as
`/local/cover.jpg`). While the sensor names the station that plays, the device shows those instead of
asking a service, and follows them as they change. The device takes them for whichever station the
sensor names, so leave them empty for every other station, as below. With all of them empty, the
services are asked as before; once they have given a station a song, they stay its source while it
plays, so a moment between songs shows no song rather than a lookup.

```yaml
rest:
  - resource: https://radio.example.org/api/nowplaying
    scan_interval: 20
    sensor:
      - name: My station song
        value_template: "{{ value_json.title }}"
        json_attributes: [title, artist, cover]

template:
  - sensor:
      - name: Radio now
        state: "{{ states('input_text.radio_now') }}"
        attributes:
          media_title: >-
            {{ state_attr('sensor.my_station_song', 'title') if states('input_text.radio_now') == 'My Station' else '' }}
          media_artist: >-
            {{ state_attr('sensor.my_station_song', 'artist') if states('input_text.radio_now') == 'My Station' else '' }}
          entity_picture: >-
            {{ state_attr('sensor.my_station_song', 'cover') if states('input_text.radio_now') == 'My Station' else '' }}
```

Then pass `sensor.radio_now` as `now` in `home_radio`.

**The star on the player.** For Music Assistant music on a device with Music Assistant set up, the
star shows and toggles Music Assistant's favorite for the track instead (see
[Music library](dashboards.md#music-library)). Otherwise, tapping the star while a station plays
saves it to your favorites. The device does that by calling a script named exactly
`script.radio_favorite_add_station`, with one field, `station` (the station's name), using the Home
Assistant token. Nothing creates the script; without it the screen says "Couldn't save the station"
and names the script, and the log says `saving to favorites failed` with a `400`. This one adds the
station to the favorites `input_select`:

```yaml
radio_favorite_add_station:
  fields:
    station: {}
  sequence:
    - variables:
        options: "{{ state_attr('input_select.radio_stations', 'options') or [] }}"
    - condition: template
      value_template: "{{ station not in options }}"
    - action: input_select.set_options
      target: { entity_id: input_select.radio_stations }
      data:
        options: "{{ options + [station] }}"
```

The play script then has to know how to play the new name: the Music Assistant fallback above plays
any station by name. Options set with `input_select.set_options` last only until Home Assistant
restarts, when the helper's own list comes back; add a station you want to keep to the helper's
options too (Settings → Devices & services → Helpers).

**Nothing to set up for the audio itself.** Home Assistant transcodes a stream for the device
through its own ESPHome proxy, which is part of that integration: the URLs in the log with
`/api/esphome/ffmpeg_proxy/` in them are its doing, and there is nothing to install or configure.

**If the stream is dropped.** Those proxy streams end by themselves sometimes: after five minutes,
or thirteen, with no pattern. The device notices and asks for the station again three seconds later.
It will do that three times in ten minutes and then leave it off, since a station that will not stay
up is not going to. The log says `the stream ended by itself, putting it back on`. Music starting
again on its own is this, not a fault.

**If it says playing and nothing comes out.** Home Assistant and the screen show a station as
playing even when not a byte of it arrives. The device's log says why (setup page, Status →
Download diagnostics; with SSH on, `/data/techo5-linux/techo5.log`). Look for `playing media` with
the address the device was handed, then `playing media failed`, or
`media: the live stream dropped; fetching it again` with `ran=0s`: the stream ended before it began.
An address with `/api/esphome/ffmpeg_proxy/` in it is Home Assistant's own, made from the URLs in
its Settings → System → Network, and the device has to reach it exactly as written. If it cannot,
set the **Local network** (internal) URL there to an address the device can reach, with the scheme
Home Assistant answers on: `https://` if Home Assistant serves HTTPS itself, since a plain `http://`
address then gets no answer.

## If the install stops at the slot store

Once the installer has flashed TECHO5's boot image, the unit runs its rescue environment (the screen
says RESCUE, or shows color bars with TECHO5 and a clock) while the installer saves LineageOS's vendor
tree, erases the system partition into the slot store and installs the release into slot a. If the
installer stops there, for example because the unit restarted partway or its USB went away, the unit
isn't lost. The installer's message says whether anything was erased:

- **Nothing was erased yet** (it stopped while saving the vendor tree, or timed out waiting for the
  rescue console): LineageOS is still on the unit. Either finish by hand as below, or flash the
  LineageOS boot image the installer kept (`fastboot flash boot backups/<serial>/boot-lineage.img`)
  and run the installer again. If the wait timed out because the console could not be opened (on
  Linux, the `dialout` group or ModemManager; see [The quick way](#the-quick-way-one-command)), fix
  that first.
- **The system partition may be, or is, erased**: finish by hand as below.

Finish on the unit's USB console: a terminal on the port the installer named, at 115200 (`screen
/dev/ttyACM0 115200` on Linux, `screen /dev/cu.usbmodem* 115200` on macOS, PuTTY on Windows). The port can come back under another name
after a restart.

If the unit restarted by itself, also run these once it is back on the console, and attach what they
print to an issue (the installer saves the same to `slot-store-restart.txt` in the unit's folder under
`backups/` when it sees the unit come back):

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
5. Write the unit's name and Home Assistant key as [step 5](#5-provision-before-the-first-boot) does.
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
(`backups/<serial>/way-back-4.9.img`) and on the unit, so there are always ways back:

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
  `python3 tools/install-cronos618.py --host <address> --abort`.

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
4. Once 4.9 answers on the network: `python3 tools/install-cronos618.py --host <address> --abort`, so
   the unit's records say it is on 4.9 again.

If fastboot does not come up at all, the unlock's own recovery (see
[Unlock the bootloader first](#unlock-the-bootloader-first)) is the last way back.

## The 1st gen Show 5 on Linux 6.18

This is not released yet, and it is still being tested. A 1st gen Show 5 (`checkers`) running TECHO5 on
4.9 will move with `tools/install-checkers618.py`. Run it with `--dry-run` first: that checks the unit and
writes nothing. The 4.9 system stays on the unit beside 6.18. The installer keeps the unit's own 4.9 boot
image in its backup folder (`backups/<serial>/way-back-4.9.img`) and on the unit.

- **From 6.18:** `techo5 tools kernel restore --to-4.9`. The unit restarts into its 4.9 system.
- **Back to 6.18:** run the installer again. `restore --to-6.18` is for the 2nd gen only. On a unit where
  you chose 4.9, the installer asks you to type `CHOOSE-6.18` first (`--choose-618` in a script), and clears
  that choice once 6.18 answers. If 6.18 did not answer before the installer ended, it prints a
  `--finish-choice` command: run it once the unit is on 6.18.
- **During the install, while 4.9 still answers:**
  `python3 tools/install-checkers618.py --host <address> --abort`.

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

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| The daemon restarts every few seconds on a fresh install, log shows `slice bounds out of range` in `microwakeword` | v0.2.5 shipped damaged wake word models. Use v0.2.6 or later; on a unit already installed, copy good `.tflite` files over `/data/misc/techo5/models/`. |
| An update from Home Assistant fails with `context deadline exceeded` | The download was too slow, usually on 2.4 GHz next to the unit's own Bluetooth. Press Install again; from v0.2.5 the unit moves itself to the network's 5 GHz radio when one is in range. |
| An update from Home Assistant is slow, or fails with `nothing arrived` or `gave up after 2h0m0s` | The download is slow or keeps stalling. Newer builds keep what they fetched and carry on from there, on their own and on the next press of Install, and give up only after two hours. A download from the internet that crawls under 50 kB/s while the Wi-Fi is up gets one Wi-Fi reassociation (at most once every 6 hours); the log says `a download from the internet is crawling`. If it is still slow, reconnect the unit's Wi-Fi or restart it, then press Install again. |
| The screen shows "hacked fastboot" | A leftover `reboot bootloader` request: `fastboot -s <serial> continue`. |
| No SSH after the switch to the slot | SSH is off unless step 5 was done: turn on the SSH switch in Home Assistant and send a key with the `ssh_keys` action, or use the USB serial console. |
| A phone pairs over Bluetooth, then drops after a second or two | Some newer phones are dropped while the controller has Secure Connections on (#183). Turn off **Bluetooth Secure Connections** (Settings > Connections, the setup page's Sound tab, or Home Assistant), forget the device on the phone and pair again. See [Music](setup.md#5-music) for what it costs. |
| The device jumps to full volume when a computer plays to it over Bluetooth | The computer reports full volume once and turns its own sound down itself, often on Linux (#245). Turn off **Bluetooth sets the volume** (the setup page's Sound tab, or Home Assistant): the device then keeps its own volume. See [Music](setup.md#5-music). |
| The radio says playing and stays quiet | The stream never arrived. See "If it says playing and nothing comes out" at the end of [Radio](#radio). |
| Picking a favorite station shows "Home Assistant didn't start the stream" | Home Assistant refused the device's call to the radio script. Turn on **Allow the device to perform Home Assistant actions** in the device's ESPHome entry (Configure), then pick the station again. See [Radio](#radio). |
| The unit sits in rescue | No bootable slot. The screen says **RESCUE** with the reason on the last line (color bars with TECHO5 and a clock on an older boot image) until the rescue environment has a network and starts the daemon from a slot, which then takes the screen and keeps Home Assistant working while you look. `slotctl status` shows why. |

To go back to LineageOS: boot TWRP from `recovery` (run `/usr/local/bin/rebootto recovery` on the USB
serial console or over SSH), flash the LineageOS zip (which rewrites `system`) and the LineageOS boot
image.

## The older route: the daemon beside LineageOS

Before the Linux image, the daemon ran as an init service on LineageOS 18.1. That still works, on a
unit with USB debugging and rooted debugging enabled:

```powershell
cd echod
$env:GOOS='linux'; $env:GOARCH='arm'; $env:GOARM='7'; $env:CGO_ENABLED='0'
go build -trimpath -ldflags '-s -w' -o ../bin/echod-arm ./cmd/echod
cd ..
.\tools\install-cronos.ps1 -Serial <adb serial> -Name "Kitchen" -KeyFile .\kitchen.psk
```

The installer puts the daemon in place as an init service, switches Android to its null audio HAL
(the daemon owns the microphone and speaker), provisions the name, API key and wake word models, and
reboots. Home Assistant then discovers the device as an ESPHome node; paste the key when asked.
Android and any app on the screen keep running, silently.
