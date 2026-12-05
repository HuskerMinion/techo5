<p align="center">
  <img src="logo/polar.png" alt="Polar" width="260">
</p>

<p align="center">
  An Echo Show 8 turned into a Linux voice assistant and clock, with no Amazon cloud.<br>
  <sub>Bear: <a href="https://www.svgrepo.com/svg/481536/polar-bear-3">Polar Bear 3</a> by Icooon Mono, public domain.</sub>
</p>

Polar is a fork of [TECHO5](https://github.com/HuskerMinion/techo5). It keeps TECHO5's Linux system,
its daemon and its Home Assistant (ESPHome) support, and replaces everything on the screen with its
own interface, drawn by [Slint](polar-screen/README.md).

It is made for, and tried on, one device: the **Echo Show 8, 1st gen** (crown).

## What it does

* Clock, timers, alarms and reminders, with quick and full settings on the screen.
* A voice assistant, including Gemini realtime voice with Google Search.
* Music, weather, calendar, to-do lists, notifications, calls, cameras, video and photos.
* English and Italian.

TECHO5's Home Assistant dashboards, decks, add-on screens, clock styles, skins, themes and night
mode are not part of Polar.

## Installing

1. Put TECHO5 on the Echo with its installer, following
   [TECHO5's instructions](https://github.com/HuskerMinion/techo5#install), and turn SSH on.
2. Download the files of the [latest release](https://github.com/fraa2a/polar/releases/latest) into
   one folder, and run `sh install.sh <the unit's address> .`

Polar lives in `/data/polar` and is started by `/data/techo5-linux/rc.local`. The read-only system
and the bootloader are not changed. To go back to TECHO5, delete that folder and that file on the
unit and restart it. If Polar's daemon does not stay up after a boot, the system's is put back.

## Building

* The daemon: Go, from `echod/` (see [docs/building.md](docs/building.md)):
  `GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build ./cmd/echod`
* The screen: Rust, from `polar-screen/`:
  `cargo build --release --target aarch64-unknown-linux-musl`

A `vX.Y.Z` tag builds and publishes a release (`.github/workflows/release.yml`). The release's notes
are `docs/releases/vX.Y.Z.md`.

The other documents under `docs/` come from TECHO5 and describe TECHO5, including parts Polar no
longer has.

## Licence

[MIT](LICENSE), from TECHO5 ([NOTICE](NOTICE)). The built `polar-screen` is distributed under the
GPLv3, which Slint is used under.
