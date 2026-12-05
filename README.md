<p align="center">
  <img src="logo/polar.png" alt="Polar" width="260">
</p>

<p align="center">
  <b>Your Echo Show 8, with a modern and fluid interface, running Linux and no Amazon cloud.</b><br>
  <sub>Bear: <a href="https://www.svgrepo.com/svg/481536/polar-bear-3">Polar Bear 3</a> by Icooon Mono, public domain.</sub>
</p>

Polar is a fork of [TECHO5](https://github.com/HuskerMinion/techo5). It keeps what makes TECHO5 solid,
its Linux system, its voice and audio daemon and its Home Assistant (ESPHome) support, and replaces
everything you see with a new interface, written from scratch in [Slint](polar-screen/README.md).

## Supported devices

| Device | Codename | Supported |
| --- | --- | --- |
| Echo Show 8, 1st gen (2019) | crown | **Yes** |
| Echo Show 5, 1st and 2nd gen | checkers, cronos | No |
| Echo Show 8, 2nd and 3rd gen, other Echo devices | | No |

Polar's screen program draws the 1st gen Show 8's 800x1280 panel and reads its touch controller, so
the other Echo Shows would not get a usable screen, and the installer refuses them. For those, use
[TECHO5](https://github.com/HuskerMinion/techo5), which supports many more devices.

## What is different from TECHO5

* **A modern interface, redesigned.** Large clock and type, one consistent dark look on every screen,
  clear icons and generous touch targets, from the boot splash to the last setting.
* **Fluid without a GPU.** The interface is native code (Slint's software renderer, straight to the
  framebuffer): smooth animations and finger scrolling, no browser and no web page behind it.
* **A real music page.** Large cover art, a title that scrolls instead of being cut off, artist,
  controls and a time bar you can drag.
* **Settings you can find.** Quick settings a tap away, and a short, ordered settings screen: Display,
  Sound, Alarms, General and About.
* **A voice that converses.** Gemini realtime voice (Gemini 4 Live) shows your words and its answer as
  they are said, listens again when it asks you something, searches the web through Gemini 2.5, and
  keeps short notes of earlier conversations on the device (`memory.md`, beside its settings; delete it
  to forget them).
* **Settings from a browser.** Switch **Web settings** on in the Echo's General settings, and the page
  stays up on your network until you switch it off; each browser is let in once, by a tap on the Echo.
* **English and Italian**, switched from the settings.
* **Its own releases and updates**, signed, installed at night, with automatic rollback.

## What it does

* Clock, timers, alarms and reminders.
* A voice assistant, with Home Assistant or a realtime model.
* Music from Home Assistant, AirPlay, Spotify Connect and Bluetooth.
* Songs by voice from YouTube Music, through your own [Lavalink server](lavalink/README.md).
* Weather, calendar, to-do lists, notifications, calls, cameras, video and photos.

TECHO5's Home Assistant dashboards, decks, add-on screens, clock styles, skins, themes, night mode
and music library browser are not part of Polar.

Over Bluetooth there is no cover art: phones send it through a second connection (OBEX) that Polar
does not run. Over AirPlay it arrives.

## Installing

You install Polar directly: no TECHO5 installation comes first. You need the Echo's bootloader
unlocked and LineageOS 18.1 or TWRP on it, a data USB cable, Python 3, `adb` and `fastboot`.
[The unlock and what you need](docs/install.md#unlock-the-bootloader-first) are the same as TECHO5's.

**Installing erases LineageOS.**

    git clone https://github.com/fraa2a/polar
    cd polar
    python3 tools/install-show.py

The installer downloads Polar's latest release and checks it against its signed manifest. The kernel is
not changed by Polar, so the boot image is TECHO5's v1.6.64 for crown, downloaded unchanged and checked
against a pinned SHA-256. It also puts Polar's boot logo in place of Amazon's; `--amazon-logo` keeps
Amazon's.

### From a unit already running TECHO5

With SSH on, copy the release's root filesystem to the unit and install it into the spare slot. The
bootloader and kernel are not touched, and a system that does not come up is rolled back.

    scp -O polar-rootfs-vX.Y.Z.tar.gz root@<unit>:/data/techo5-linux/
    ssh root@<unit> '/usr/local/sbin/slotctl install /data/techo5-linux/polar-rootfs-vX.Y.Z.tar.gz && reboot'

Check the file first against the release's `SHA256SUMS`. If you had installed Polar v1.0.0 on top of
TECHO5, first delete `/data/polar` and `/data/techo5-linux/rc.local` on the unit, or the old program
keeps running over the new system.

## Updates

Polar checks [this repository's releases](https://github.com/fraa2a/polar/releases). A new one is
installed by itself between 2 and 5 at night, while nothing is playing or ringing, into the spare
slot; if it does not come up, the unit goes back to the one before. In **Settings, About** you can
check and install at once, or turn automatic updates off. Home Assistant shows the same update.

A unit only installs a manifest signed with Polar's release key.

## Building and releasing

* The daemon: Go, from `echod/`.
* The screen: Rust, from `polar-screen/`:
  `cargo build --release --target aarch64-unknown-linux-musl`
* The root filesystem: `tools/linux/deploy-rootfs.sh`, as [docs/building.md](docs/building.md) says.
  `.github/workflows/release.yml` has every step in order.

A `vX.Y.Z` tag builds, signs and publishes a release; its notes are `docs/releases/vX.Y.Z.md`. A fork
needs its own key: the public half in `echod/internal/update/trust.go` and `tools/techo5lib.py`, the
private seed in the `POLAR_SIGN_KEY` repository secret.

The other documents under `docs/` come from TECHO5 and describe TECHO5, including parts Polar no
longer has.

## Licence

[MIT](LICENSE), from TECHO5 ([NOTICE](NOTICE)). The built `polar-screen` is distributed under the
GPLv3, which Slint is used under.
