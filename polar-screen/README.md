# polar-screen

Polar's screen for the **Echo Show 8, 1st gen**: a second program next to the daemon, drawn with
[Slint](https://slint.dev)'s software renderer straight on the framebuffer. The unit has no usable
GPU driver, and this stays close to the panel's 56 frames a second where a browser does not.

## What it draws

The splash, the clock, the assistant's answer, timers, ringing alarms and timers, reminders, music, the weather,
the quick settings (swipe down) and the full settings. The daemon's own pages are still used for the
rest: Wi-Fi and address setup, the camera test, the PIN pad, calls, video, photos, the calendar,
first run and updates. So are all pages when this program is not running.

The words are English, or Italian when Screen language (full settings, General) is Italiano; the full
settings come from the daemon, which has more languages.

## How it works with the daemon

The daemon listens on `/run/techo5/polar.sock` (`echod/internal/feature/display/polar_screen.go`).
While nothing of its own needs to be seen it lends this program the panel, and this program takes the
touchscreen. State and the settings come as JSON lines; taps go back the same way.

## Building

With Rust and the `aarch64-unknown-linux-musl` target, on Linux or Windows:

    cargo build --release --target aarch64-unknown-linux-musl

## Trying it on a unit

It needs a daemon built from this repository ([docs/building.md](../docs/building.md)). Copy the
binary and `run.sh` into one folder on the unit and run `sh run.sh`. `SIGUSR1` writes the picture to
`/run/polar-screen.raw` (800 x 1280, RGBA), `SIGUSR2` steps through the settings.

## Licences

The code here is under the repository's MIT licence. Slint is used under the
[GPLv3](https://github.com/slint-ui/slint/blob/master/LICENSES/GPL-3.0-only.txt), so a built
`polar-screen` is distributed under the GPLv3. The clock's font is Unbounded, under the
[SIL Open Font License](ui/fonts/unbounded/OFL.txt). The icons are Solar by 480 Design,
[CC BY 4.0](ui/icons/README.md).
