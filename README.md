<p align="center">
  <img src="logo/TECHO5_logo.png" alt="TECHO5" width="220">
</p>

<h3 align="center">Your Echo, rebuilt. Linux inside, Home Assistant in charge, no Amazon cloud.</h3>

<p align="center">
  <a href="https://github.com/HuskerMinion/techo5/releases/latest"><img src="https://img.shields.io/github/v/release/HuskerMinion/techo5?label=release&color=e9a23b" alt="Latest release"></a>
  <img src="https://img.shields.io/badge/Linux-Alpine-0D597F?logo=alpinelinux&logoColor=white" alt="Alpine Linux">
  <img src="https://img.shields.io/badge/Android-none-3a2c22" alt="No Android">
  <img src="https://img.shields.io/badge/Alexa-none-3a2c22" alt="No Alexa">
  <img src="https://img.shields.io/badge/Home%20Assistant-ESPHome%20API-41BDF5?logo=homeassistant&logoColor=white" alt="Home Assistant">
  <a href="https://awesome.alexgaoth.com/#q=techo5"><img src="https://img.shields.io/badge/listed%20in-awesome--reverse--engineered-ffb000?labelColor=0e0f0d" alt="Listed in Awesome Reverse-Engineered"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="MIT license"></a>
  <a href="https://buymeacoffee.com/huskerminion"><img src="https://img.shields.io/badge/Buy%20Me%20a%20Coffee-ffdd00?logo=buymeacoffee&logoColor=black" alt="Buy Me a Coffee"></a>
</p>

<p align="center">
  <a href="https://trendshift.io/repositories/241911"><img src="https://trendshift.io/api/badge/repositories/241911" alt="TECHO5 on GitHub Trending: Repository of the Day" width="250" height="55"></a>
  <a href="https://trendshift.io/repositories/241911"><img src="https://trendshift.io/api/badge/trendshift/repositories/241911/daily?language=Go" alt="TECHO5 on Trendshift: Go Repository of the Day" width="250" height="55"></a>
</p>

<p align="center">
  <a href="#what-it-does">What it does</a> ·
  <a href="#supported-devices">Devices</a> ·
  <a href="#install">Install</a> ·
  <a href="#whats-new">What's new</a> ·
  <a href="#screenshots">Screenshots</a> ·
  <a href="#stock-vs-techo5">Stock vs TECHO5</a> ·
  <a href="#made-possible-by">Credits</a>
</p>

---

**TECHO5** turns Amazon Echos and a few other smart displays into fast, private Home Assistant devices.
It replaces Fire OS and Alexa with Alpine Linux and one program that runs the whole device. Your voice
goes to your own Home Assistant, not to Amazon.

It started on the Echo Show 5, which is where the name comes from (Tech Echo 5). It now runs on Echo
Shows, Dots, the Spot and more. See [Supported devices](#supported-devices).

Have a Meta Portal or an Android tablet? [TECHO5 Panel](https://github.com/HuskerMinion/techo5-panel) is
an app with the same software inside. There's nothing to unlock.

I plan to support it for a long time.

<p align="center">
  <img src="docs/screenshots/sunrise-show.gif" alt="The screen turning into a sunrise over the twenty minutes before an alarm: a dark red sky warming through orange to a pale gold, a sun climbing into it, the time readable throughout" width="560">
</p>

## What it does

You say a wake word, and your own Home Assistant answers. Eleven wake words come with it, including Alexa,
Okay Nabu and Hey Jarvis, or you can train your own. Two can listen at once, each with its own assistant.
To stop an alarm or the music, just say "stop". ([Voice](docs/setup.md#two-wake-words-two-assistants))

There's no Alexa, no Amazon account and no Amazon cloud. If your Home Assistant pipeline is local, voice
and control keep working with the internet down.

On devices with a screen:

- A clock with the weather, in 16 clock styles, 13 themes and 13 languages.
- [Your photos](docs/setup.md#2-photos) behind the clock or as a screensaver. They come from Home
  Assistant, Immich or the device itself.
- What's playing, with the cover and lyrics.
- Your Home Assistant dashboards, cameras and calendar.
- Rain radar and weather alerts.
- A sunrise that fills the screen before your alarm, if you want one.
- The device's own camera in Home Assistant. It's off unless something is watching.

On nearly all of them:

- [Music](docs/setup.md#5-music) from Music Assistant (Sendspin), AirPlay 2, Spotify Connect, DLNA,
  Bluetooth and internet radio. Sleep sounds are made on the device.
- Alarms and timers. Alarms ring even with Home Assistant down.
- Announcements and [calls between your devices](docs/phone.md#calling-another-device-in-the-house), and
  Drop In if you turn it on.
- [Phone calls](docs/phone.md) through your own SIP provider.
- [Only the nearest device answers](docs/setup.md#the-nearest-device-answers) when several hear you, once
  they share a house word.
- [Add-ons](docs/setup.md#add-ons) from a signed catalog, or your own.

The Echo 4th gen can also be Home Assistant's [Zigbee or Thread radio](docs/zigbee-thread.md). So can the
Echo Plus 2nd gen ([its guide](docs/echo-plus-2-radio.md)).

The exceptions: the Skylight has no microphone, and TECHO5 Panel has no AirPlay, Spotify Connect,
Bluetooth audio or add-ons.

It also looks after itself:

- Updates are signed, and you install them from Home Assistant's update card. On most devices they go into a
  spare slot. If the new one doesn't come up right, the device goes back to the old one by itself. The Smart
  Clock is updated by hand for now.
- SSH is off, and it only takes keys. Web pages start closed, and a firewall lets in only what the device
  serves.
- It's easy on the flash. A Show 8 2nd gen writes about 35 MB a day, so an old Echo's storage lasts.

There's more, like a stream deck, a baby monitor, videos, casting from a phone, and voice without Home
Assistant. [Setting it up](docs/setup.md) covers all of it.

## Supported devices

| Device | Model | Start here | Status |
|---|---|---|---|
| <img src="docs/images/badges/cronos.png" alt="" width="36" align="absmiddle"> **Echo Show 5, 2nd gen** (2021, `cronos`) | C76N8S | [Quick start](docs/show-quick-start.md) | In daily use; optional Linux 6.18 ([guide](docs/install.md#the-2nd-gen-show-5-on-linux-618)) |
| <img src="docs/images/badges/checkers.png" alt="" width="36" align="absmiddle"> **Echo Show 5, 1st gen** (2019, `checkers`) | H23K37 | [Quick start](docs/show-quick-start.md) | In daily use; optional Linux 6.18 ([guide](docs/install.md#the-1st-gen-show-5-on-linux-618)) |
| <img src="docs/images/badges/crown.png" alt="" width="36" align="absmiddle"> **Echo Show 8, 1st gen** (2019, `crown`) | C7H6N3 | [Quick start](docs/show-quick-start.md) | In daily use; optional Linux 6.18 ([guide](docs/install.md#the-1st-gen-show-8-on-linux-618)) |
| <img src="docs/images/badges/athena.png" alt="" width="36" align="absmiddle"> **Echo Show 8, 2nd gen** (2021, `athena`) | A8H3N2 | [install-athena.md](docs/install-athena.md) | In daily use |
| <img src="docs/images/badges/rook.png" alt="" width="36" align="absmiddle"> **Echo Spot, 1st gen** (2017, `rook`) | VN94DQ | [install-rook.md](https://github.com/HuskerMinion/techo5-spot/blob/main/docs/install-rook.md) | In daily use; optional Linux 6.18 ([guide](docs/spot-618.md)) |
| <img src="docs/images/badges/biscuit.png" alt="" width="36" align="absmiddle"> **Echo Dot, 2nd gen** (2016, `biscuit`) | RS03QR | [install-biscuit.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-biscuit.md) | In daily use |
| <img src="docs/images/badges/radar.png" alt="" width="36" align="absmiddle"> **Echo, 2nd gen** (2017, `radar`) | XC56PY | [install-radar.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-radar.md) | Working on several units |
| <img src="docs/images/badges/donut.png" alt="" width="36" align="absmiddle"> **Echo Dot, 3rd gen** (2018, `donut`) | D9N29T | [install-donut.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-donut.md) | Working on several units |
| <img src="docs/images/badges/crumpet.png" alt="" width="36" align="absmiddle"> **Echo Dot, 3rd gen, 2019 model** (`crumpet`) | C78MP8 | [install-crumpet.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-crumpet.md) | Working on ten units (ported by [@Jer0](https://github.com/Jer0)) |
| <img src="docs/images/badges/cupcake.png" alt="" width="36" align="absmiddle"> **Echo Input** (2018, `cupcake`) | C1125P | [install-cupcake.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-cupcake.md) | Working on several units |
| <img src="docs/images/badges/lidar.png" alt="" width="36" align="absmiddle"> **Echo Plus, 2nd gen** (2018, `lidar`) | L9D29R | [install-lidar.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-lidar.md) | New, run on two units; has a [Zigbee and Thread radio](docs/echo-plus-2-radio.md) for Home Assistant |
| <img src="docs/images/badges/brownie.png" alt="" width="36" align="absmiddle"> **Echo Dot, 4th gen** (2020, `brownie`) | B7W64E | [install-brownie.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-brownie.md) | Working on several units; optional Linux 6.18 ([guide](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-brownie.md#dot-4-on-linux-618)) |
| <img src="docs/images/badges/ganache.png" alt="" width="36" align="absmiddle"> **Echo Dot, 4th gen with clock** (2020, `ganache`) | B7W644 | [install-ganache.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-ganache.md) | Working on several units; optional Linux 6.18 ([guide](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-ganache.md#linux-618)) |
| <img src="docs/images/badges/laser.png" alt="" width="36" align="absmiddle"> **Echo, 4th gen** (2020, `laser`) | L4S3RE | [install-laser.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-laser.md) | Working on three units; new [Zigbee and Thread radio](docs/zigbee-thread.md) for Home Assistant |
| <img src="docs/images/badges/cannoli.png" alt="" width="36" align="absmiddle"> **Echo Dot, 5th gen** (2022, `cannoli`) | C2N6L4 | [install-cannoli.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-cannoli.md) | In daily use on several units |
| <img src="docs/images/badges/cannoli.png" alt="" width="36" align="absmiddle"> **Echo Dot, 5th gen with clock** (2022, `cheesecake`) | C4E8S3 | [install-cannoli.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-cannoli.md) | New, run on very few units |
| <img src="docs/images/badges/churro.png" alt="" width="36" align="absmiddle"> **Echo Pop, 1st gen** (2023, `churro`) | C2H4R9 | [install-churro.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-churro.md) | Working on a few units. One that Fire OS has updated needs an extra option, and some can't be installed yet ([check yours](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-churro.md#which-units-can-be-installed)) |
| **Lenovo ThinkSmart View**, no unlock | CD-18781Y | [install-thinksmart.md](docs/install-thinksmart.md) | Working on several units (ported by [@tfitts](https://github.com/tfitts)) |
| **Lenovo Smart Display 8** (`amber`) | SD-8501F | [install-amber.md](https://github.com/HuskerMinion/techo5-lenovo/blob/main/docs/install-amber.md) | Working on one unit; the installer starts from Lenovo's software, and you build the image (ported by [@trader987](https://github.com/trader987)) |
| **Lenovo Smart Clock, 1st gen** (`sparrow`) | CD-24501F | [install-sparrow.md](docs/install-sparrow.md) | Working on two units; the installer builds the image on your computer (ported by [@SwayneManor](https://github.com/SwayneManor)) |
| **Skylight Calendar 15**, no unlock | 150-CAL | [install-skylight.md](docs/install-skylight.md) | Working on one unit; screen and speaker, no microphone |
| **Meta Portal**, no unlock | Portal (2nd gen) | [TECHO5 Panel](https://github.com/HuskerMinion/techo5-panel) | Tested on one |
| **Android tablets**, no unlock | Android 7.1 or later, ARM | [TECHO5 Panel](https://github.com/HuskerMinion/techo5-panel) | Tested on a Fire HD 8, a Galaxy Tab S6 Lite and a wall panel |

The Echo Dot 3rd gen with a clock is a different board and isn't supported.

On the 2019 Dot 3rd gen, the Dot 4th and 5th gen, the Echo 4th gen and the Echo Pop, Fire OS stays on the
device in its own slot. On the Dot 4th and 5th gen you can remove it.

Buying a used Show 8? Go by the model number on the label. C7H6N3 is the 1st gen and A8H3N2 is the 2nd.
The listing or the box may not tell them apart.

[docs/devices.md](docs/devices.md) has the hardware details for every device. Wondering how TECHO5 compares
with EchoLocal, EchoMuse, echo-dot-assist, Kiosk Satellite or View Assist?
[Pick your device](https://huskerminion.github.io/techo5/comparison/) and see them side by side, or read it
[as one page](docs/comparison.md).

## Install

Most Echos have to be unlocked first. The unlocks are other people's work, and your device's guide says
which one to use. It can go wrong and brick the device, so use one you can live without.

New to this? Start with [Getting started](docs/getting-started.md). It helps you find your device's guide,
set up your computer and add the device to Home Assistant.

Know which one you have? Go straight to its guide, under "Start here" in the
[device table](#supported-devices).

Once it's in Home Assistant, [Setting it up](docs/setup.md) covers photos, weather, cameras, music and
the night settings.

Want to talk to Claude, ChatGPT, Gemini or a model of your own? See
[Talking to an AI on your Echo](docs/ai-quick-start.md).

To ask for music by voice, see [Playing music by voice with Music Assistant](docs/music-assistant.md).

## What's new

**v1.6.94** (with spot-v1.4.94 and dot-v1.0.122):

- Music and your shopping list can be home pages on the Show.
- The doorbell can ring with your own recording.
- Amazon's "Alexa" works on the Echo Pop and the Echo Plus 2nd gen, with the engine from your own device.
  ([guide](docs/setup.md#alexa-with-amazons-own-engine))
- The Echo Plus 2nd gen plays with Fire OS's own speaker tuning.
- "Alexa, what time is it" in one breath keeps its first word when Home Assistant listens for the wake word.
- Pausing one device in an AirPlay group pauses only that one.

Older changes are in [docs/whats-new.md](docs/whats-new.md). Every
[release](https://github.com/HuskerMinion/techo5/releases) has the full list.

## Screenshots

These come straight from an Echo Show 8 and an Echo Show 5. Pick a theme, a skin and a clock style
to get your own look. There are [more here](docs/screenshots/README.md): now playing, alarms, weather,
settings and the Echo Spot.

| | |
|---|---|
| ![A voice turn on an Echo Show 8: a purple octopus listens in the corner while the question and answer show over a neon sunset](docs/screenshots/looks/turn-faces-octopus.png) | ![The Radio add-on on an Echo Show 8: a toy radio, an owl and a squirrel in a treehouse, with a list of stations](docs/screenshots/looks/radio-treehouse.png) |
| **A voice question**, with an octopus from the Faces add-on | **The Radio add-on**, in its Treehouse look |
| ![The clock on an Echo Show 8 in the Synthwave skin, with overlapping digits in front of a neon sunset](docs/screenshots/looks/synthwave.png) | ![The clock on an Echo Show 8 in the Linen theme, with overlapping dark and blue digits on a light background](docs/screenshots/looks/linen-overlap.png) |
| **Synthwave** skin, with the Overlap clock | **Linen** theme, with the Overlap clock |
| ![A flip clock on an Echo Show 8 in the Paper theme](docs/screenshots/looks/paper-flip.png) | ![The dashboard clock on an Echo Show 5 in the LCARS skin, with the next calendar event and the forecast](docs/screenshots/looks/lcars.png) |
| **Paper** theme, with the Flip clock | **LCARS** skin, with the Dashboard clock |
| ![The clock on an Echo Show 5 in the Prairie skin, over a photo of a windmill at sunrise](docs/screenshots/looks/prairie.png) | ![The clock on an Echo Show 5 in the TECHO5 BASIC skin, like the start-up screen of an old home computer](docs/screenshots/looks/techo5-basic.png) |
| **Prairie** skin, with the Overlap clock | **TECHO5 BASIC** skin |

## Stock vs TECHO5

| | Stock Echo (Alexa) | TECHO5 |
|---|---|---|
| System | Fire OS (Android) | Alpine Linux and one program |
| Assistant | Alexa, in Amazon's cloud | Home Assistant Assist, or your own speech servers and chat model |
| Where your voice goes | Amazon | Your Home Assistant, encrypted |
| Wake word | "Alexa" | Two at once: Alexa, Okay Nabu, Hey Jarvis and more, or your own |
| Screen | Alexa cards and ads | Clock, weather, dashboards, cameras, now playing, timers |
| Music | Amazon Music and skills | Music Assistant, AirPlay 2, Spotify Connect, DLNA, Bluetooth, radio |
| Alarms | Alexa | Ring on the device, even with Home Assistant down |
| Updates | Amazon's, whenever | From this repo, when you choose, with automatic fallback |
| Shopping and skills | Yes | No. Those are Alexa cloud services. |

## How well does it hear?

| Device | Mics |
|---|:---:|
| Echo Show 5, 1st and 2nd gen | 2 |
| Echo Show 8, 1st and 2nd gen | 4 |
| Echo Spot | 4 |
| Echo Dot 2nd gen, Echo 2nd gen, Echo Plus 2nd gen | 7 |
| Echo Dot 3rd and 4th gen, Echo Input | 4 |
| Echo 4th gen | 6 |
| Echo Dot 5th gen, Echo Pop | 3 |
| Lenovo ThinkSmart View | 2 |
| Lenovo Smart Display 8 | 4, two at a time |
| Lenovo Smart Clock, 1st gen | 2 |

On my Show 5 it hears me fine from across the room. With music playing I have to raise my voice. It
won't match Alexa at its best, since it doesn't use Amazon's voice processing, but it gets better with
every release.

The device listens for the wake word itself. What you say after that goes to your Home Assistant pipeline.
So if it wakes up but gets the words wrong, look at your speech-to-text before the mics. A bigger local model
or a paid cloud service can make a real difference; with a cloud one, what you say leaves your home.

Echo cancellation helps the device hear you over its own music.

You can tune gain, mixing, noise reduction and more from Home Assistant. See
[Microphone settings](docs/setup.md#microphone-settings).

Want a wake word that isn't in the list? [Train one](docs/training-wake-word.md) with
[wakesmith](https://github.com/HuskerMinion/wakesmith), our wake word trainer.

## Under the hood

| Layer | What |
|---|---|
| Boot | The device's own bootloader, a kernel, and a rescue system |
| Kernel | TECHO5's own mainline Linux on the Show 8 2nd gen, Echo Pop, ThinkSmart View, Smart Display 8 and Skylight, and as a choice on the Show 5 1st and 2nd gen, the Spot, and the Dot 4 with or without a clock. The others run the 3.18 to 5.4 kernel made for the device, rebuilt or as it came |
| System | Alpine Linux, read-only. Most devices have two slots, and a new version has to start properly before it stays |
| Daemon | `echod`, one Go program: audio, wake word, screen, touch, camera, Bluetooth, updates |
| Home Assistant | The native ESPHome API: voice satellite, media player, camera, update, settings |

| To read about | Go to |
|---|---|
| How it all fits, on one page | [docs/overview.md](docs/overview.md) |
| Building it yourself | [docs/building.md](docs/building.md) |
| How it was built, dead ends included | [docs/porting-plan.md](docs/porting-plan.md) |
| Reporting problems and sending pull requests | [CONTRIBUTING.md](CONTRIBUTING.md) |

## Built on EchoLocal

TECHO5 started from **[EchoLocal](https://github.com/ygelfand/echolocal)** by Yuri Gelfand (MIT), which
first made the Echo Dot 2 an ESPHome Home Assistant satellite with one Go program. TECHO5's `echod` began
as that program, ported to the Show, and has grown a great deal since. Most of EchoLocal's original code
is still in it, including the wake word engine, the audio client and the service framework. See
[NOTICE](NOTICE) for the full attribution.

## Sister projects

- **[TECHO5 Dot](https://github.com/HuskerMinion/techo5-dot)**: the Echo Dots, the Echo 2nd and 4th gen,
  the Echo Plus 2nd gen, the Echo Input and the Echo Pop.
- **[TECHO5 Spot](https://github.com/HuskerMinion/techo5-spot)**: the Echo Spot, on its round screen.
- **[TECHO5 Panel](https://github.com/HuskerMinion/techo5-panel)**: the Android app for the Meta Portal
  and tablets.
- **[TECHO5 ATHENA](https://github.com/HuskerMinion/techo5-athena)**: the story of the 2nd gen Echo Show
  8 port, which lives in this repository.

All of them run the same daemon source, built per device.

## Community projects

People have built these on or around TECHO5 and shared them in
[Show and tell](https://github.com/HuskerMinion/techo5/discussions/categories/show-and-tell). Each one is
its author's own project, with its own license and support.

- [techo5-openhab](https://github.com/patrik-dev/techo5-openhab) (patrik-dev,
  [D1112](https://github.com/HuskerMinion/techo5/discussions/1112)): an Echo Show for openHAB instead of
  Home Assistant.
- [techo5-controller](https://github.com/gsotti/techo5-controller) (gsotti,
  [D1108](https://github.com/HuskerMinion/techo5/discussions/1108)): one dashboard for a whole fleet of
  devices.
- [mira-app](https://github.com/miraassist/mira-app) (miraassist,
  [D829](https://github.com/HuskerMinion/techo5/discussions/829)): an LLM voice agent with a character
  per Echo.
- [Techo5-Deck-Menu](https://github.com/aptonline/Techo5-Deck-Menu) (aptonline,
  [D697](https://github.com/HuskerMinion/techo5/discussions/697)): a macOS menu bar app for
  [TECHO5 Deck](docs/deck.md).
- [WakeWordStudio_ha](https://github.com/Wadim-dev/WakeWordStudio_ha) (Wadim-dev,
  [D583](https://github.com/HuskerMinion/techo5/discussions/583)): train wake words from Home Assistant.
- [house-ava](https://github.com/chaoticdopey/house-ava) (chaoticdopey,
  [D250](https://github.com/HuskerMinion/techo5/discussions/250)): an Alexa replacement that runs without
  Home Assistant.

Add-ons are listed in the catalog on each device's setup page.

## Made possible by

TECHO5 exists because of these projects and the people behind them.

### The path here

- [EchoLocal](https://github.com/ygelfand/echolocal) by Yuri Gelfand (MIT) is the daemon TECHO5 is built
  on. See [Built on EchoLocal](#built-on-echolocal). TECHO5 also speaks to Home Assistant through
  [go-esphome-device](https://github.com/ygelfand/go-esphome-device), the ESPHome device API from the same
  author.
- **amonet-cronos and kaeru** by k4y0z and [R0rt1z2](https://github.com/R0rt1z2) are the bootloader unlock
  and recovery that make any of this possible.
- **saiyaku-athena** is the unlock for the 2nd gen Echo Show 8,
  [on XDA](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-8-2nd-gen-2021-athena.4804958/).
  It's by [R0rt1z2](https://github.com/R0rt1z2) with bengris32 and FieryFlames (jackmthws). Thanks to
  nuno407 for the META mode idea.
- [u-boot-amazon-echo](https://github.com/nuno407/u-boot-amazon-echo) by
  [@nuno407](https://github.com/nuno407) is the A/B layer for U-Boot behind the 2nd gen Show 8's opt-in
  boot layer. nuno407 added its installer support as well
  ([#340](https://github.com/HuskerMinion/techo5/pull/340)).
- The 2nd gen Show 8's kernel is built on the mainline Linux kernel, and on the work of everyone who
  brought the MT8183 into it for its Chromebooks.
- [vpavlin/mt8183-camera](https://github.com/vpavlin/mt8183-camera) by Václav Pavlín runs cameras on MT8183
  Chromebooks with no ISP firmware. It builds on BayLibre's and MediaTek's sensor interface and CAMSV
  drivers. The 2nd gen Show 8's camera runs on those drivers. Its OV13855 register tables are Rockchip's.
- [@proffalken](https://github.com/proffalken) wrote the
  [step-by-step install from Linux](https://gist.github.com/proffalken/377ae50146affe1886dddaaacb87926b)
  that [Getting started](docs/getting-started.md) and the cross-platform installers are based on.
- **LineageOS 18.1 for `cronos`** (unofficial, by R0rt1z2) is the kernel TECHO5 rebuilds and the vendor
  drivers it keeps. It's built on
  [Amazon's GPL kernel source](https://github.com/amazon-oss/android_kernel_amazon_mt8163).
  [TWRP](https://twrp.me/) stays as the way back.
- ShowAssist and the
  [View Assist Companion App](https://github.com/msp1974/ViewAssistCompanionApp) by Mark Parker ran the Show
  before TECHO5. They were the first proof it could be a Home Assistant satellite.
- [jxlarrea/lineageos-echo-show-camera](https://github.com/jxlarrea/lineageos-echo-show-camera) has the
  OV02B10 camera driver and sensor fixes, the privacy latch, and echo cancellation work for the Echo Show
  family.
- [bengris32/linux-mtk](https://github.com/bengris32/linux-mtk) is the mainline MT8163 effort. It was our
  map of the hardware.
- The BQ Aquaris E10 GPL source release has MediaTek's ISP register map for this chip generation. It let
  the camera run from userspace.
- Empty2k12 sent the first hardware findings from an Echo Show 5 1st gen
  (`checkers`), including the recipe that made its speaker play
  ([#2](https://github.com/HuskerMinion/techo5/pull/2)).
- [@JonGilmore](https://github.com/JonGilmore) spent two days testing every 1st gen build on a real unit.
  Those reports found or confirmed the microphones, the mute latch cutting their power, the camera and the
  spoken replies.

### What runs on the device

- The wake word: [microWakeWord](https://github.com/kahrendt/microWakeWord) by Kevin Ahrendt, the
  [ESPHome wake word models](https://github.com/esphome/micro-wake-word-models), and
  [zserge/microwakeword](https://github.com/zserge/microwakeword) for Go.
- Assist and the native API: [Home Assistant](https://www.home-assistant.io/) and
  [ESPHome](https://esphome.io/), the reason to build any of this.
- Music: [Music Assistant](https://www.music-assistant.io/) and
  [Sendspin](https://github.com/Sendspin/sendspin-go).
- Radio stations near home: [Radio Browser](https://www.radio-browser.info/), through Home Assistant's
  integration or directly.
- The system: [Alpine Linux](https://alpinelinux.org/), BusyBox, Dropbear, wpa_supplicant,
  [BlueZ](https://www.bluez.org/), [bluez-alsa](https://github.com/arkq/bluez-alsa) (arkq), and
  [webrtc-audio-processing](https://gitlab.freedesktop.org/pulseaudio/webrtc-audio-processing).
- Go libraries: go-mp3 (Hajime Hoshi), godbus, gorilla/websocket, zeroconf, mewkiz/flac, tphakala/go-flac, pion/opus, cobra,
  viper, protobuf and the Go fonts.
- Calls: [diago](https://github.com/emiago/diago) and [sipgo](https://github.com/emiago/sipgo) (Emir
  Aganovic), [Pion](https://github.com/pion) SRTP and RTP, and zaf/g711.

### Weather and maps

| What | Where it comes from |
|---|---|
| Radar in the U.S. | [National Weather Service](https://www.weather.gov/) (public domain), with map tiles from the [Iowa Environmental Mesonet](https://mesonet.agron.iastate.edu/) at Iowa State University |
| Radar everywhere else | [RainViewer](https://www.rainviewer.com/api.html) |
| Weather alerts in the U.S. | [National Weather Service](https://www.weather.gov/documentation/services-web-api) (public domain) |
| Weather alerts in Europe, and the outlines of its warning regions | [MeteoAlarm](https://meteoalarm.org) (EUMETNET, terms equivalent to CC BY 4.0) |
| The Blue Marble map, and the clouds from NOAA's GOES satellites | NASA's [GIBS](https://www.earthdata.nasa.gov/engage/open-data-services-software/earthdata-developer-portal/gibs-api) |
| Town names | [GeoNames](https://www.geonames.org/) (CC BY 4.0) |

### The badges

The codename badges in the device table are photos from Wikimedia Commons.
[CREDITS.md](docs/images/badges/CREDITS.md) says who took each one and its license.

[NOTICE](NOTICE) has the licenses of code carried in this repository.

## License

MIT. See [LICENSE](LICENSE) and [NOTICE](NOTICE).

TECHO5 isn't affiliated with Amazon. Echo and Alexa are trademarks of Amazon.com, Inc.
