# Getting started

Every device has its own guide. Find yours below, set up your computer, and follow the guide from top to
bottom. Then come back here for [Home Assistant](#after-installing-every-device).

One warning first. Most of these have to be unlocked, and the unlocks use bootloader exploits. Unlocking
wipes the device, and if something goes wrong it can brick it. So use one you can live without, keep it
powered, and never pull the power or the USB cable while anything is being written.

## Which device do you have?

The model number is on the bottom of the device, or in the Alexa app under the device's settings. When you
buy second-hand, go by that label. The listing, the box and the serial number can all be wrong.

| Device | Model | Codename | Guide | How hard |
| --- | --- | --- | --- | --- |
| Echo Show 5, 2nd gen (2021) | C76N8S | `cronos` | [Echo Show](show-quick-start.md) | Moderate |
| Echo Show 5, 1st gen (2019) | H23K37 | `checkers` | [Echo Show](show-quick-start.md) | Moderate |
| Echo Show 8, 1st gen (2019) | C7H6N3 | `crown` | [Echo Show](show-quick-start.md) | Moderate |
| Echo Show 8, 2nd gen (2021) | A8H3N2 | `athena` | [Echo Show 8 2nd gen](install-athena.md) | Harder |
| Echo Spot, 1st gen (2017) | VN94DQ | `rook` | [Echo Spot](https://github.com/HuskerMinion/techo5-spot/blob/main/docs/install-rook.md) | Moderate |
| Echo Dot, 2nd gen (2016) | RS03QR | `biscuit` | [Echo Dot 2nd gen](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-biscuit.md) | Moderate |
| Echo, 2nd gen (2017) | XC56PY | `radar` | [Echo 2nd gen](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-radar.md) | Harder: you open it up |
| Echo Dot, 3rd gen (2018) | D9N29T | `donut` | [Echo Dot 3rd gen](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-donut.md) | Harder: you solder wires |
| Echo Dot, 3rd gen (2019) | C78MP8 | `crumpet` | [Echo Dot 3rd gen, 2019](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-crumpet.md) | Harder: you solder wires |
| Echo Input (2018) | C1125P | `cupcake` | [Echo Input](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-cupcake.md) | Moderate |
| Echo Plus, 2nd gen (2018) | L9D29R | `lidar` | [Echo Plus 2nd gen](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-lidar.md) | Harder: you wire up USB. New, run on one unit |
| Echo Dot, 4th gen (2020) | B7W64E | `brownie` | [Echo Dot 4th gen](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-brownie.md) | Harder: you wire up USB |
| Echo Dot, 4th gen with clock (2020) | B7W644 | `ganache` | [Echo Dot 4th gen with clock](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-ganache.md) | Harder: you wire up USB |
| Echo, 4th gen (2020) | L4S3RE | `laser` | [Echo 4th gen](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-laser.md) | Harder: you wire up USB |
| Echo Dot, 5th gen (2022) | C2N6L4 | `cannoli` | [Echo Dot 5th gen](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-cannoli.md) | Harder: you wire up USB |
| Echo Dot, 5th gen with clock (2022) | C4E8S3 | `cheesecake` | [Echo Dot 5th gen](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-cannoli.md) | Harder: you wire up USB |
| Echo Pop, 1st gen (2023) | C2H4R9 | `churro` | [Echo Pop](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-churro.md) | Harder, and only some units |
| Lenovo ThinkSmart View | CD-18781Y | | [ThinkSmart View](install-thinksmart.md) | Easier: no unlock |
| Lenovo Smart Display 8 | SD-8501F | `amber` | [Smart Display 8](https://github.com/HuskerMinion/techo5-lenovo/blob/main/docs/install-amber.md) | Harder: you build the image |
| Lenovo Smart Clock, 1st gen | CD-24501F | `sparrow` | [Smart Clock](install-sparrow.md) | Harder: you unlock it and build the image |
| Skylight Calendar 15 | 150-CAL | `skylight` | [Skylight Calendar](install-skylight.md) | Easier: no unlock |
| Meta Portal and Android tablets | | | [TECHO5 Panel](panel.md) | Easier: it's an app |

Not in the table? Then it isn't supported. The Echo Dot 3rd gen with a clock looks like the
one without, but it's a different board.

## Set up your computer (once)

You need Python 3, git, and Android's `adb` and `fastboot`. A few guides need more, and they say so.

- **Windows:** install [Python 3](https://www.python.org/downloads/) and tick "Add python.exe to PATH". Then
  install [Git for Windows](https://git-scm.com/download/win). Unzip Android's
  [platform tools](https://developer.android.com/tools/releases/platform-tools) and add that folder to PATH.
  Use PowerShell or Command Prompt, and type `python` where a guide says `python3`.
- **Linux** (Ubuntu or Debian): run the commands below, then log out and back in.
- **Mac:** run `xcode-select --install` for Python 3 and git. Then run
  `brew install android-platform-tools` ([Homebrew](https://brew.sh)).

```
sudo apt install python3 git adb fastboot
sudo usermod -aG dialout $USER
```

On Linux, also stop ModemManager while you install, if you have it. It grabs the device's USB console:
`sudo systemctl stop ModemManager`.

Check that it worked with `python3 --version` and `adb version`.

You'll also want a USB cable that carries data. Lots of cables only charge, and those won't work. The unlock
threads on XDA need a free account to download the files.

### Which computer works for the unlock

The installers run on Windows, Linux and Mac. Some unlocks are pickier:

| Unlock | Windows | Linux | Mac |
| --- | --- | --- | --- |
| Echo Show 5 and Show 8 1st gen | Yes | Yes | Use a Linux live USB |
| Echo Dot 2nd gen | Yes | Yes | Yes |
| Echo Spot | Yes | Yes | [Worked on one Spot](https://github.com/HuskerMinion/techo5-spot/blob/main/docs/install-rook.md#unlocking-from-a-mac), or use a Linux live USB |

For the others, see the device's guide. Use a live USB, not a virtual machine. The device drops off USB and
comes back partway through, and a virtual machine often loses it.

## Echo Dot (2nd gen)

This has its own page now:
[Echo Dot 2nd gen](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-biscuit.md).

## Going back to TWRP or Fire OS

For the Dot 2, the Echo 2nd gen, the 2018 Dot 3 and the Echo Input, it's in the
[Dot details](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/dot-details.md#going-back-to-twrp-or-fire-os). For anything else,
look at the end of the device's guide.

## Giving a device to someone else

Add `--for-someone-else` to the install command. For example:

```
python3 tools/install-show.py --for-someone-else
```

It doesn't ask for Wi-Fi, a name or a key, and it clears any that were there. The new owner sets it up the
first time they plug it in, and their Home Assistant can add it with nothing to type. On a Dot, they send it
the Wi-Fi over Bluetooth.

You can't combine it with `--name`, `--wifi`, `--key-file` or `--ssh-key`. What gets cleared, and how to pass
on a device that's already set up, is in
[Setting it up](setup.md#giving-a-device-to-someone-else).

## Letting Home Assistant add it with nothing typed

You can skip the key on your own devices too. `install-show.py`, `install-athena.py`,
`install-skylight.py`, `install-thinksmart.py` and `install-sparrow.py` take `--let-home-assistant-add`:

```
python3 tools/install-show.py --name "Kitchen" --let-home-assistant-add
```

Once it's on your network, you have 30 minutes to choose **Add** under Discovered. Home Assistant sets the
key itself. This needs a recent Home Assistant. I tested it with 2026.9.

Home Assistant sends that key over your network unencrypted, as it does for every ESPHome device. So do this
on a network you trust.

Missed the 30 minutes? Open the device's setup page, go to Network, and choose **Let a Home Assistant add this
device**. If you also passed `--ssh-key`, SSH starts once Home Assistant has added the device. You can't
combine this with `--key-file` or `--for-someone-else`.

## After installing (every device)

1. In Home Assistant, go to Settings → Devices & services. The device should be waiting under Discovered.
   Click Add and paste in the key. The installer tells you the key or where it saved it, usually
   `backups/<serial>/home-assistant.key`. Did you choose **Add it** in the device's first run? Then there's
   nothing to paste.
2. Open the device's ESPHome entry, click Configure, and turn on **Allow the device to perform Home Assistant
   actions**. Radio favorites, phone call events and some screens need it.
3. Pick a wake word on the device's Assist satellite. Okay Nabu, Hey Jarvis, Hey Mycroft and Alexa are the
   light ones. The others work the processor harder ([Voice](setup.md#7-voice)).

That's it. Photos, weather, cameras, music and the night settings are in **[Setting it up](setup.md)**.

### Updates

Updates come through Home Assistant's update card. They're signed, and the device checks the signature.

Most devices keep the old version, and go back to it by themselves if the new one doesn't come up. If you
notice a problem later, press **Roll back** in Home Assistant. Some Dots only have room for one version
while Fire OS is kept, so there's nothing to go back to. Their guides say so.

**Install updates automatically** installs new releases between 2 and 5 AM, when nothing is playing. It's off
until you turn it on. Leave **Update channel** on *stable* unless you want test builds.

### Who can play sound on it

Music Assistant can find the device and play to it with no setup, because the Sendspin player is on from the
start. It doesn't ask for a key. So anything on your Wi-Fi could play sound in the room or change the volume.
It can't listen, because the microphones aren't part of it.

If guests use your Wi-Fi, turn off the **Sendspin** switch in Home Assistant. AirPlay and Spotify Connect work
the same way, but they're off until you turn them on. What else a device listens for is in
[network.md](network.md).

### If Home Assistant does not find it

Home Assistant finds devices with mDNS. Three things usually get in the way:

| What's different | What to do |
| --- | --- |
| The device is on another subnet or VLAN | Put both on the same one, or set up an mDNS reflector on your router for `_esphomelib._tcp`. Add `_sendspin._tcp` for multi-room audio. |
| Home Assistant runs in Docker | Run it with `network_mode: host`. On Docker's default network it never sees mDNS. |
| You can't change either | Add it by hand: Settings → Devices & services → ESPHome → Add device. Use the device's IP address, port 6053 and the key. |

### If it listens but does not answer out loud

The screen or ring shows it heard you, but it says nothing. Usually Home Assistant is only answering in text.

1. In Home Assistant, go to Settings → Voice assistants and open the assistant this device uses. Look at
   **Text-to-speech**. If it says None, pick one, click Update, and ask again.
2. Still silent? Go to Settings → Developer tools → Actions and run `tts.speak`, with this device's media
   player as the player. If that speaks, the problem is in the assistant from step 1.
3. If that's silent too, open the device's setup page and use **Status → Download diagnostics**. Look for one
   of these lines:

| The log says | What to do |
| --- | --- |
| `the reply could not be fetched from Home Assistant` | The device can't reach the address Home Assistant gave it. In Home Assistant, go to Settings → System → Network and set **Local network** to an address the device can reach. If Home Assistant serves HTTPS itself, it has to start with `https://`. Then restart the device. |
| `x509: certificate` | Home Assistant uses its own certificate, and the device doesn't trust it. Give the device [your certificate authority](setup.md#a-certificate-authority-of-your-own). |

If you can't fix the certificate, there's a **Skip certificate checks** switch on the device in Home Assistant.
It's off for a reason: with it on, the device accepts any certificate for replies, pictures and radio.
Updates are always checked.

## If something goes wrong

- **During the unlock:** go to the XDA thread and look for its unbrick section. Don't try other bootloader
  images. That's how Echos get bricked for good.
- **During the install:** the installer says how far it got, and the device's guide has a table of fixes. If a
  download fails its checksum twice, an antivirus or a proxy may be changing the file.
- **After the install:** a device that can't start goes to a small rescue system. The way back is in its
  guide.

Still stuck? Open an issue on GitHub. Say which device you have and which step you're on, and paste what it
printed. Leave out your serial number and your key.

## Credits

The unlocks for the Shows, the Spot and the Dot 2 are the work of [R0rt1z2](https://github.com/R0rt1z2) and
k4y0z: amonet, kaeru and the Echo TWRP builds. LineageOS for these devices is by R0rt1z2 and
[amazon-oss](https://github.com/amazon-oss). TECHO5's daemon is built on
[EchoLocal](https://github.com/ygelfand/echolocal) by Yuri Gelfand.

[@proffalken](https://github.com/proffalken) wrote up
[installing on an Echo Dot 2 from Linux](https://gist.github.com/proffalken/377ae50146affe1886dddaaacb87926b).
Our Dot 2 steps come from that, and its fixes made the installers work on every system.
