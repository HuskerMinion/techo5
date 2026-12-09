<p align="center">
  <img src="logo/polar.png" alt="Polar" width="260">
</p>

<p align="center">
  <b>Your Echo Show 8 with a modern, fluid interface, running Linux and no Amazon cloud.</b><br>
  <sub>Bear: <a href="https://www.svgrepo.com/svg/481536/polar-bear-3">Polar Bear 3</a> by Icooon Mono, public domain.</sub>
</p>

<p align="center">
  <img src="docs/screenshots/clock.png" alt="The clock, with the next alarm floating at the top" width="720">
</p>

Polar turns the **Echo Show 8 (1st gen, 2019)** into a small, quiet home display: a big clock, timers,
alarms, music and a voice assistant, all on one dark interface drawn from scratch in
[Slint](polar-screen/README.md). It is a fork of [TECHO5](https://github.com/HuskerMinion/techo5) and keeps
its Linux system, its voice and audio daemon and its Home Assistant (ESPHome) support.

## The interface

The home screen is a row of pages you swipe between. Timers and the next alarm float at the top, and
the microphone and settings are always one tap away.

<table>
  <tr>
    <td width="33%"><img src="docs/screenshots/weather.png" alt="Weather and the next five days"></td>
    <td width="33%"><img src="docs/screenshots/timer-setter.png" alt="Setting a new timer"></td>
    <td width="33%"><img src="docs/screenshots/timers-open.png" alt="The running timers and the alarm, opened from the top"></td>
  </tr>
  <tr>
    <td align="center"><b>Weather</b><br>Now, and the next five days.</td>
    <td align="center"><b>Timers</b><br>Hours, minutes and seconds, raised or lowered by touch.</td>
    <td align="center"><b>Always in sight</b><br>Tap the pill at the top to pause or cancel.</td>
  </tr>
  <tr>
    <td><img src="docs/screenshots/music.png" alt="The music page with cover art, controls and a time bar"></td>
    <td><img src="docs/screenshots/assistant.png" alt="The assistant showing what it heard and its answer"></td>
    <td><img src="docs/screenshots/alarm.png" alt="A ringing alarm with Stop and Snooze"></td>
  </tr>
  <tr>
    <td align="center"><b>Music</b><br>Large cover art, a draggable time bar.</td>
    <td align="center"><b>Voice</b><br>Your words and its answer, as they are said.</td>
    <td align="center"><b>Alarms</b><br>Big targets to stop or snooze.</td>
  </tr>
  <tr>
    <td><img src="docs/screenshots/quick-settings.png" alt="Quick settings pulled down from the top edge"></td>
    <td><img src="docs/screenshots/settings-display.png" alt="The Display settings"></td>
    <td></td>
  </tr>
  <tr>
    <td align="center"><b>Quick settings</b><br>Swipe down from the top edge.</td>
    <td align="center"><b>Settings</b><br>Display, Sound, Alarms, General and About.</td>
    <td></td>
  </tr>
</table>

## Highlights

* **Fluid without a GPU.** The interface is native code (Slint's software renderer, straight to the
  framebuffer): smooth animations and finger scrolling, with no browser behind it.
* **One consistent dark look,** from the boot splash to the last setting, with large type, clear icons and
  generous touch targets.
* **A voice that converses.** Gemini realtime voice shows your words and its answer as they are said,
  listens again when it asks you something, searches the web, and keeps short notes of earlier
  conversations on the device (`memory.md`, beside its settings; delete it to forget them).
* **Music from where you already have it:** Home Assistant, AirPlay, Spotify Connect and Bluetooth, plus
  songs by voice from YouTube Music through your own [Lavalink server](lavalink/README.md).
* **Everything else a display should do:** clock, timers, alarms, reminders, weather, calendar, to-do
  lists, notifications, calls, cameras, video and photos.
* **Settings from a browser.** Switch **Web settings** on in the Echo's General settings and the page stays
  up on your network until you switch it off. Each browser is let in once, by a tap on the Echo.
* **English and Italian,** switched from the settings.
* **Its own signed updates,** installed at night, with automatic rollback.

Over AirPlay the cover art arrives. Over Bluetooth it does not: phones send it through a second
connection (OBEX) that Polar does not run.

## Supported device

| Device | Codename |
| --- | --- |
| Echo Show 8, 1st gen (2019) | crown |

Polar's screen program draws this model's 800x1280 panel and reads its touch controller, and the
installer refuses any other device.

## Installing

You install Polar directly: no TECHO5 installation comes first. You need the Echo's bootloader unlocked
and LineageOS 18.1 or TWRP on it, a data USB cable, Python 3, `adb` and `fastboot`.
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
installed by itself between 2 and 5 at night, while nothing is playing or ringing, into the spare slot;
if it does not come up, the unit goes back to the one before. In **Settings, About** you can check and
install at once, or turn automatic updates off. Home Assistant shows the same update.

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

Most other documents under `docs/` come from TECHO5 and describe TECHO5.

## Licence

[MIT](LICENSE), from TECHO5 ([NOTICE](NOTICE)). The built `polar-screen` is distributed under the
GPLv3, which Slint is used under.
