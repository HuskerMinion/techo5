# polar-screen

Polar's screen for the **Echo Show 8, 1st gen**: everything on the display, drawn with
[Slint](https://slint.dev)'s software renderer straight on the framebuffer. The unit has no usable
GPU driver, and this stays close to the panel's 56 frames a second where a browser does not.

## What it draws

The home screen is a row of pages you swipe between, as on an Alexa: the clock, the weather (once a
place is set on the web settings page) and the timer to set, with hours, minutes and seconds to raise
or lower. A blob floats at the top: the soonest timer with what is left of it, or the next alarm with
the time it rings; a tap opens it to pause, resume or cancel each timer.

The splash, the assistant's answer, the quick and full settings, ringing alarms, reminders and music
have pages of their own. Every other screen takes one of four
shapes, filled in by the daemon: a card (calls, notifications, announcements, questions, updates,
first run), a list (Wi-Fi, calendar, to-do, contacts), an entry with a keyboard (passwords, names,
the PIN) and a picture (video, cameras, photos, the rain map).

The words are English, or Italian when the screen's language is Italiano.

## How it works with the daemon

The daemon (`echod/internal/feature/polarui`) draws nothing. It runs this program, which it looks
for beside itself, then at `/data/polar/polar-screen` and `/usr/local/bin/polar-screen`, and listens
on `/run/techo5/polar.sock`. State and pages come as JSON lines; taps go back the same way. Pictures
are files of RGBA pixels in `/run/techo5`.

## Building

With Rust and the `aarch64-unknown-linux-musl` target, on Linux or Windows:

    cargo build --release --target aarch64-unknown-linux-musl

## Looking at it on a unit

`SIGUSR1` writes the picture to `/run/polar-screen.raw` (800 x 1280, RGBA), `SIGUSR2` steps through
the settings. `POLAR_SOCKET` points the program at a stand-in for the daemon.

## Licences

The code here is under the repository's MIT licence. Slint is used under the
[GPLv3](https://github.com/slint-ui/slint/blob/master/LICENSES/GPL-3.0-only.txt), so a built
`polar-screen` is distributed under the GPLv3. The text is set in Manrope and the big numbers in Unbounded, both under the SIL Open Font License
([Manrope](ui/fonts/manrope/OFL.txt), [Unbounded](ui/fonts/unbounded/OFL.txt)). The icons are Solar by 480 Design,
[CC BY 4.0](ui/icons/README.md).
