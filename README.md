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
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="MIT license"></a>
  <a href="https://buymeacoffee.com/huskerminion"><img src="https://img.shields.io/badge/Buy%20Me%20a%20Coffee-ffdd00?logo=buymeacoffee&logoColor=black" alt="Buy Me a Coffee"></a>
</p>

<p align="center">
  <a href="#whats-new">What's new</a> ·
  <a href="#built-on-echolocal">Built on EchoLocal</a> ·
  <a href="#why-techo5">Why</a> ·
  <a href="#screenshots">Screenshots</a> ·
  <a href="#stock-vs-techo5">Stock vs TECHO5</a> ·
  <a href="#install">Install</a> ·
  <a href="#under-the-hood">Under the hood</a> ·
  <a href="#community-projects">Community</a> ·
  <a href="#made-possible-by">Credits</a> ·
  <a href="https://github.com/HuskerMinion/techo5-athena">TECHO5 ATHENA</a> ·
  <a href="https://github.com/HuskerMinion/techo5-dot">TECHO5 Dot</a> ·
  <a href="https://github.com/HuskerMinion/techo5-spot">TECHO5 Spot</a> ·
  <a href="https://github.com/HuskerMinion/techo5-panel">TECHO5 Panel</a>
</p>

---

> **New in v1.6.85: the Echo Show 5 2nd gen on TECHO5's own Linux 6.18 kernel.**
> One command moves a 2nd gen Show 5 to 6.18, with the GPU drawing the screen and hardware video, and one
> command takes it back to 4.9. Add-ons can read the weather, the clock asks your router's time servers first, and
> Dot 4 and Dot 5 updates download only the files that changed.
> [What's new](#whats-new).

**TECHO5** (Tech Echo 5) is open firmware that turns smart displays and speakers into fast, private Home
Assistant devices, voice satellites where they have microphones: **Amazon's Echo Show 5 and Show 8**
(both generations of each), the **Echo Spot**, the **Echo Dot** 2nd, 3rd, 4th and 5th gen, the **Echo
2nd gen**, the **Echo Input** and the **Echo Pop**, Lenovo's **ThinkSmart View** desk display and the **Skylight Calendar
15** wall calendar. It replaces Fire OS and Alexa (or the device's own Android) with a small Alpine
Linux image and one Go daemon: a touch screen of its own on the Shows, the Spot, the ThinkSmart View and
the Skylight, and its light ring on the Dots. It started on the Show 5, which is where the name comes
from.

**No unlock needed: [TECHO5 Panel](https://github.com/HuskerMinion/techo5-panel)** is an Android app
with the same daemon inside, for the **Meta Portal** and **Android tablets** (Android 7.1 or later: a
Fire HD, a Galaxy Tab, a wall panel). It becomes the same Home Assistant voice satellite and screen,
and keeps itself up to date from its releases. Install the APK and add it in Home Assistant:
[docs/panel.md](docs/panel.md).

**Almost every Echo with a public unlock runs it.** [amonet](https://github.com/R0rt1z2/amonet) and
kamakiri open the 2016–2021 MediaTek Echos, saiyaku-athena opens the Show 8 2nd gen, and
[firebreak](https://github.com/Gamer92000/firebreak) opens the 2022 Echo Dot 5th gen and, through its
Echo 4th gen route, the 2020 Echo 4th gen and, with that route adapted, the 2020 Echo Dot 4th gen. All
of them run the same daemon:

| Device | Model | Repository | Status |
|---|---|---|---|
| <img src="docs/images/badges/cronos.png" alt="" width="36" align="absmiddle"> **Echo Show 5, 2nd gen** (2021, `cronos`) | C76N8S | this one; an optional move to TECHO5's own Linux 6.18 kernel ([docs/install.md](docs/install.md#the-2nd-gen-show-5-on-linux-618)) | In daily use |
| <img src="docs/images/badges/checkers.png" alt="" width="36" align="absmiddle"> **Echo Show 5, 1st gen** (2019, `checkers`) | H23K37 | this one, same binary; hardware notes in [techo5-checkers](https://github.com/HuskerMinion/techo5-checkers) | In daily use |
| <img src="docs/images/badges/crown.png" alt="" width="36" align="absmiddle"> **Echo Show 8, 1st gen** (2019, `crown`) | C7H6N3 | this one, same binary | In daily use |
| <img src="docs/images/badges/athena.png" alt="" width="36" align="absmiddle"> **Echo Show 8, 2nd gen** (2021, `athena`) | A8H3N2 | this one, same daemon on its own 64-bit mainline kernel; the story in [TECHO5 ATHENA](https://github.com/HuskerMinion/techo5-athena) | In daily use on two units |
| <img src="docs/images/badges/rook.png" alt="" width="36" align="absmiddle"> **Echo Spot, 1st gen** (2017, `rook`) | VN94DQ | [TECHO5 Spot](https://github.com/HuskerMinion/techo5-spot) | In daily use |
| <img src="docs/images/badges/biscuit.png" alt="" width="36" align="absmiddle"> **Echo Dot, 2nd gen** (2016, `biscuit`) | RS03QR | [TECHO5 Dot](https://github.com/HuskerMinion/techo5-dot) | In daily use |
| <img src="docs/images/badges/radar.png" alt="" width="36" align="absmiddle"> **Echo, 2nd gen** (2017, `radar`) | XC56PY | [TECHO5 Dot](https://github.com/HuskerMinion/techo5-dot#echo-2nd-gen), same release and daemon | Working on one unit |
| <img src="docs/images/badges/donut.png" alt="" width="36" align="absmiddle"> **Echo Dot, 3rd gen** (2018, `donut`) | D9N29T | [TECHO5 Dot](https://github.com/HuskerMinion/techo5-dot#echo-dot-3rd-gen), same release, its own daemon build | Working on two units |
| <img src="docs/images/badges/cupcake.png" alt="" width="36" align="absmiddle"> **Echo Input** (2018, `cupcake`) | C1125P | [TECHO5 Dot](https://github.com/HuskerMinion/techo5-dot#echo-input), the Echo Dot 3rd gen's release and daemon build | Working on one unit |
| <img src="docs/images/badges/brownie.png" alt="" width="36" align="absmiddle"> **Echo Dot, 4th gen** (2020, `brownie`) | B7W64E | [TECHO5 Dot](https://github.com/HuskerMinion/techo5-dot#echo-dot-4th-gen), its own daemon build; the installer builds its image from Amazon's update | Working on one unit |
| **Echo, 4th gen** (2020, `laser`) | L4S3RE | [TECHO5 Dot](https://github.com/HuskerMinion/techo5-dot#echo-4th-gen), its own daemon build; the installer builds its image from Amazon's update, as the Dot 4th gen's does | Working on one unit |
| <img src="docs/images/badges/cannoli.png" alt="" width="36" align="absmiddle"> **Echo Dot, 5th gen** (2022, `cannoli`) | C2N6L4 | [TECHO5 Dot](https://github.com/HuskerMinion/techo5-dot#echo-dot-5th-gen), its own daemon build, built per unit from its backup | In daily use on several units |
| <img src="docs/images/badges/churro.png" alt="" width="36" align="absmiddle"> **Echo Pop, 1st gen** (2023, `churro`) | C2H4R9 | [TECHO5 Dot](https://github.com/HuskerMinion/techo5-dot#echo-pop), the Echo Dot 5th gen's daemon build for its own 64-bit Linux 6.18 kernel; no rooting first | Working on one unit |
| **Lenovo ThinkSmart View** | CD-18781Y | this one, its own image, ported by [@tfitts](https://github.com/tfitts) and installed over EDL from stock Android ([docs/install-thinksmart.md](docs/install-thinksmart.md)) | Working on two units (community reports, [#655](https://github.com/HuskerMinion/techo5/issues/655)); its images come with every release since v1.6.72 |
| **Skylight Calendar 15**, no unlock | 150-CAL | this one, the same daemon on its own 64-bit mainline kernel, installed over adb ([docs/install-skylight.md](docs/install-skylight.md)) | Working on one unit; a screen and a speaker, no microphone |
| **Meta Portal**, no unlock | Portal (2nd gen), Android 10 | [TECHO5 Panel](https://github.com/HuskerMinion/techo5-panel), an app with the same daemon inside ([docs/panel.md](docs/panel.md)) | Tested on one |
| **Android tablets**, no unlock | Android 7.1 or later, ARM | [TECHO5 Panel](https://github.com/HuskerMinion/techo5-panel), the same app | Tested on a Fire HD 8 (10th gen), a Galaxy Tab S6 Lite and a Moderness MB1001 wall panel; other tablets may work |

Every other device amonet opens is a Fire tablet.

The **Skylight Calendar 15** is a wall calendar with a 1920x1080 touch screen. TECHO5 puts its own
64-bit mainline kernel and the same daemon on it, over adb, after a full backup. It has no microphone,
so it's a screen and a speaker: no wake word, voice, phone calls or intercom.

How it compares with EchoLocal, EchoMuse, echo-dot-assist, Kiosk Satellite and View Assist:
[docs/comparison.md](docs/comparison.md).

<p align="center">
  <img src="docs/screenshots/sunrise-show.gif" alt="The screen turning into a sunrise over the twenty minutes before an alarm: a dark red sky warming through orange to a pale gold, a sun climbing into it, the time readable throughout" width="560">
</p>

<p align="center">
  <em><strong>Waking to light.</strong> For up to half an hour before an alarm the screen becomes a
  dawn, on a curve that does most of its work near the end. Every frame here is drawn by the code
  the device draws with.</em>
</p>

## What's new

The bigger changes of September to December 2026. Every release lists the rest.

- 🐧 **The Echo Show 5 2nd gen on Linux 6.18, weather for add-ons, your network's time servers, smaller Dot
  updates** (v1.6.85, spot-v1.4.85, dot-v1.0.112). `tools/install-cronos618.py` moves a 2nd gen Show 5 already
  running TECHO5 to TECHO5's own Linux 6.18 kernel, with the GPU drawing the screen and hardware video; the 4.9
  system stays beside it, `techo5 tools kernel restore --to-4.9` (and `--to-6.18`) goes either way, and a 6.18
  kernel that doesn't settle within three starts goes back to 4.9 by itself
  ([install guide](docs/install.md#the-2nd-gen-show-5-on-linux-618)); an add-on allowed to read the weather
  gets the forecast the device shows ([#973](https://github.com/HuskerMinion/techo5/issues/973), thanks
  caboosesw); with no time server set, the clock asks the NTP servers your router offers over DHCP first and the
  Time server card says when it last synced ([#1098](https://github.com/HuskerMinion/techo5/issues/1098),
  [#1099](https://github.com/HuskerMinion/techo5/issues/1099), thanks kquinsland01); Echo Dot 4th and 5th gen
  updates download only the files that changed and build the new version beside the running one; the Spot's
  camera runs at about 29 frames a second, where it was about 16
  ([#1088](https://github.com/HuskerMinion/techo5/pull/1088), thanks samphonic); nearest device shares a wake
  word with up to 64 other devices ([#1090](https://github.com/HuskerMinion/techo5/issues/1090), thanks
  robertregina59); and [docs/network.md](docs/network.md) lists every internet host a device contacts
  ([#1102](https://github.com/HuskerMinion/techo5/issues/1102)).
- 🧩 **Install your own add-on, your music library on the screen, names on your router** (v1.6.84,
  spot-v1.4.84, dot-v1.0.111). The setup page's Add-ons card installs an add-on you made or were given from its
  address, after showing what it asks for; it never runs as root
  ([#966](https://github.com/HuskerMinion/techo5/issues/966)); Home Assistant can put the Music Assistant
  library up on a Show (`library_show`, [D1078](https://github.com/HuskerMinion/techo5/discussions/1078));
  the Echo Show 5 2nd gen gets a software mute beside the button's hardware latch
  ([#1083](https://github.com/HuskerMinion/techo5/issues/1083)); devices send their name as their DHCP
  hostname ([#1010](https://github.com/HuskerMinion/techo5/pull/1010), thanks meerkatzenwildschein);
  dashboard tiles say what their entities are doing in the screen's language
  ([#1093](https://github.com/HuskerMinion/techo5/issues/1093), thanks matzZz); the night clock wanders a few
  pixels against image retention ([#1065](https://github.com/HuskerMinion/techo5/issues/1065), thanks
  gurrier); the Spot draws its ring and rounded shapes anti-aliased
  ([#1085](https://github.com/HuskerMinion/techo5/pull/1085), thanks samphonic); and the Dots' system image
  is smaller, leaving more room for Dot 4 and Dot 5 updates
  ([#1073](https://github.com/HuskerMinion/techo5/issues/1073)).
- 🍿 **The Echo Pop, Amazon's other wake words, IPv6-only Wi-Fi** (v1.6.81 to v1.6.83, spot-v1.4.81 to
  spot-v1.4.83, dot-v1.0.108 to dot-v1.0.110). The Echo Pop 1st gen is supported on TECHO5's own Linux 6.18
  kernel, installed from stock with a backup first
  ([docs/install-churro.md](https://github.com/HuskerMinion/techo5-dot/blob/main/docs/install-churro.md));
  "Alexa (Amazon's engine)" works on the Echo Show 8 2nd gen
  ([#866](https://github.com/HuskerMinion/techo5/issues/866), thanks mactron254, stoney66 and doctorwho68)
  and can take Amazon's other wake words too (Computer, Echo, Amazon and the rest a Fire OS holds), ticked
  from a list your browser reads from the file in about 40 seconds, or from another Echo's file; a device on
  a Wi-Fi with no IPv4 stays connected over its own IPv6 address
  ([#1063](https://github.com/HuskerMinion/techo5/issues/1063), thanks samphonic); and a Tessera value too
  long for its line goes on two lines ([#1061](https://github.com/HuskerMinion/techo5/pull/1061), thanks chroma28).
- 🗣️ **Amazon's wake engine on the Echo Shows, wake words replaced in place** (v1.6.80, spot-v1.4.80,
  dot-v1.0.107, Panel 0.1.505092). A Show can use "Alexa (Amazon's engine)", taken on the device from its own
  Fire OS backup or Amazon's full update file for the same model, with nothing shipped or downloaded
  ([#866](https://github.com/HuskerMinion/techo5/issues/866), thanks abort-retry-ignore and anthony0585); the
  Echo 2nd gen's engine wakes on every "Alexa" again (thanks TimHorgan); an owner's own wake word sent again
  replaces its model while the device listens; Tessera tiles speak the screen's language and show their chosen
  second line ([#1031](https://github.com/HuskerMinion/techo5/pull/1031), thanks tioan;
  [#1048](https://github.com/HuskerMinion/techo5/issues/1048), thanks thegreentoolboxguy); "Ask to be let in"
  waits three minutes ([#1059](https://github.com/HuskerMinion/techo5/issues/1059), thanks greenmoos3); and the
  Dot 5 installer accepts Fire OS 8888
  ([techo5-dot#105](https://github.com/HuskerMinion/techo5-dot/issues/105), thanks Rutkv0).
- 🌙 **Night clock digits, thermostat presets, Bluetooth Wi-Fi setup from any browser** (v1.6.79,
  spot-v1.4.79, dot-v1.0.106, Panel 0.1.504012). The night clock's digits get a brightness of their own, 1 to 5
  ([#1037](https://github.com/HuskerMinion/techo5/issues/1037), thanks gurrier); a thermostat's sheet shows its
  presets ([#1021](https://github.com/HuskerMinion/techo5/pull/1021), thanks chroma28); Wi-Fi setup over
  Bluetooth works from Windows and Android browsers, with every pairing made during it removed afterward
  ([techo5-dot#122](https://github.com/HuskerMinion/techo5-dot/issues/122), thanks SkaFUU); the Echo Dot 4th
  gen with the AK5704 and MAX98396 is supported
  ([techo5-dot#121](https://github.com/HuskerMinion/techo5-dot/issues/121), thanks DanielParty); a Dot 4 or 5
  with Fire OS kept empties its spare slot when an update would not fit
  ([#1041](https://github.com/HuskerMinion/techo5/issues/1041), thanks martin-st-81); and Wi-Fi recovers when
  the router stops answering ([#1040](https://github.com/HuskerMinion/techo5/issues/1040), thanks MallosWho).
- 🛡️ **The alarm keypad first, replies once on Music Assistant, Wall Clock sync, add-on video** (v1.6.78,
  spot-v1.4.78, dot-v1.0.105, Panel 0.1.502118). A Home Assistant alarm going off now takes the screen from an
  add-on, so its disarm keypad is never hidden; a reply sent to a Music Assistant player no longer plays on the
  Echo as well ([D968](https://github.com/HuskerMinion/techo5/discussions/968), thanks appsmj); the Echo Wall
  Clock gets a last-sync sensor and a Sync button
  ([techo5-dot#117](https://github.com/HuskerMinion/techo5-dot/issues/117), thanks dzats2019); the Echo 2nd gen
  loads "Alexa (Amazon's engine)" ([#866](https://github.com/HuskerMinion/techo5/issues/866), thanks ghry5); the
  Meta Portal TV plays replies on its own speaker
  ([techo5-panel#18](https://github.com/HuskerMinion/techo5-panel/issues/18), thanks MallosWho); and add-ons get
  `delay_ms` for in-sync audio ([#1027](https://github.com/HuskerMinion/techo5/pull/1027), thanks gitze) and a
  hardware video API, which plays on the 6.18 Show 5 2nd gen build first.
- 🔁 **Swipe through your faces, Tessera graphs and covers, Dot 4/5 updates in place** (v1.6.77,
  spot-v1.4.77, dot-v1.0.104, Panel 0.1.501704). The Screen tab picks which clock styles and add-on home faces
  a swipe goes through, and can step through them on its own
  ([#974](https://github.com/HuskerMinion/techo5/issues/974)); Tessera draws sensor history, opens a sheet for
  a vacuum and shows what's playing (thanks tioan); running timers show on Now Playing; weather art can come
  now and then between photos ([#1001](https://github.com/HuskerMinion/techo5/issues/1001), thanks temp); and an
  Echo Dot 4th or 5th gen with Fire OS kept updates in place from Home Assistant
  ([techo5-dot#113](https://github.com/HuskerMinion/techo5-dot/issues/113)).
- 🚨 **Alarm panels on the dashboard, "Alexa (Amazon's engine)" on the Dots, `volume.set`** (v1.6.76,
  spot-v1.4.76, dot-v1.0.103, Panel 0.1.500465). A tap on an alarm panel's tile opens its arm buttons and a
  keypad for the code, which goes straight to Home Assistant; on Tessera an alarm going off wakes the screen
  with the keypad ([#999](https://github.com/HuskerMinion/techo5/issues/999)). The Dots can run Amazon's own
  wake word engine, copied from the unit's own Fire OS when chosen and run sandboxed, nothing of Amazon's
  shipped ([#866](https://github.com/HuskerMinion/techo5/issues/866)); add-ons can set the volume and mute
  ([#994](https://github.com/HuskerMinion/techo5/pull/994)); and Dutch is complete again.
- 👆 **Add-on pages that answer a voice request show right away, and `audio.state`** (v1.6.75,
  spot-v1.4.75, dot-v1.0.102, Panel 0.1.499182). A page an add-on puts up in answer to a voice request comes
  up at once with the turn drawn over it, and a follow-up question keeps it there
  ([#989](https://github.com/HuskerMinion/techo5/issues/989)); an add-on playing its own audio is told when the
  device needs the speaker ([#981](https://github.com/HuskerMinion/techo5/issues/981)); a login banner with
  the kernel, CPU temperature, muted microphones and boot slot on every device; and Spot settings rows that
  no longer cut their words off.
- 🔒 **The setup page over HTTPS or the tailnet only, alarm length, Shuffle and Repeat, Panel portrait**
  (v1.6.74, spot-v1.4.74, dot-v1.0.101, Panel 0.1.498258). Opt-in HTTPS with a certificate of your own
  ([#976](https://github.com/HuskerMinion/techo5/issues/976)) and a switch to open the setup page only over
  the tailnet ([#975](https://github.com/HuskerMinion/techo5/issues/975)); how long an alarm rings
  ([#977](https://github.com/HuskerMinion/techo5/issues/977)); Shuffle and Repeat on Now Playing; an add-on
  page that stands in for the forecast page ([#903](https://github.com/HuskerMinion/techo5/issues/903));
  a TECHO5 Panel that turns to portrait with the tablet ([#972](https://github.com/HuskerMinion/techo5/issues/972));
  and calls no longer woken by the other end's wake word ([#948](https://github.com/HuskerMinion/techo5/issues/948)).
- 🗣️ **Wake words from add-ons, and a certificate authority of your own** (v1.6.73, spot-v1.4.73,
  dot-v1.0.100). An add-on granted `wake.detect` can bring up to 8 wake words of its own, listed as
  "<word> (<add-on>)" in the wake word lists, and a wake it reports takes the same path as TECHO5's own
  ([#866](https://github.com/HuskerMinion/techo5/issues/866), [docs](docs/addon-wake-plan.md)). The setup
  page's Network tab takes a certificate authority of your own, for servers on your network with
  certificates from it ([#949](https://github.com/HuskerMinion/techo5/pull/949), thanks zstinnett). Add-ons
  hear when a reply's audio starts ([#962](https://github.com/HuskerMinion/techo5/issues/962), thanks
  Noursme); a follow-up turn opens as the question finishes, so a quick answer keeps its first word
  ([#960](https://github.com/HuskerMinion/techo5/issues/960), thanks gitze); saved Wi-Fi networks keep
  the one you chose last first ([#894](https://github.com/HuskerMinion/techo5/issues/894), thanks
  jukoe55); Now playing's "Strip at once" goes straight to the strip
  ([#964](https://github.com/HuskerMinion/techo5/issues/964), thanks FelixxMo); the clock's weather corner
  drifts a little against burn-in ([#892](https://github.com/HuskerMinion/techo5/issues/892), thanks
  nolraM-g); and the Echo 2nd gen no longer shuts off at full volume
  ([#951](https://github.com/HuskerMinion/techo5/issues/951), thanks thegreentoolboxguy).
- 📞 **Your voice gets through while the far end talks** (v1.6.72, spot-v1.4.72, dot-v1.0.99). During
  a call or Drop In the device tells someone speaking in the room from the far end's own sound: with
  Wake word during calls on, the wake word and the hang-up word work while the far end talks, and the
  far end's sound still can't end the call ([#484](https://github.com/HuskerMinion/techo5/issues/484),
  thanks rabacen; [#948](https://github.com/HuskerMinion/techo5/issues/948), thanks gungun974). Skip
  certificate checks now covers media streams and the other downloads (the updater stays checked), from boot
  ([#953](https://github.com/HuskerMinion/techo5/issues/953), thanks mzsven); a slideshow folder walk
  that breaks off keeps the photos it read ([#940](https://github.com/HuskerMinion/techo5/issues/940),
  thanks rubenzori86); calendar events with a DURATION end at their hour across a change of clocks
  ([#952](https://github.com/HuskerMinion/techo5/issues/952), thanks Xeltic69); installed add-ons show
  as rows on the setup page; and the Lenovo ThinkSmart View's images are built from the release tag
  and published with the release.
- 🖼️ **Slideshow photo source, On this day, and timers in Home Assistant** (v1.6.71, spot-v1.4.71,
  dot-v1.0.98). The slideshow's photos are set on the setup page or from Home Assistant: several
  folders or albums, folders left out, NAS system folders skipped (#940, thanks rubenzori86), a long
  press to hide a photo or folder, and On this day memories. The device's timers show in Home
  Assistant's timer list and can be controlled there (#755, thanks tioan). Stock wake words survive
  Purge cache and can be removed, put back or replaced; a frozen Show 5, Show 8 1st gen or Spot
  restarts itself; and the Echo Dot 4th gen plays Fire OS's own speaker tuning (#913, thanks
  donny741).
- 🔇 **Room audio stays out of conversations, and quick radio steps** (v1.6.70, spot-v1.4.70,
  dot-v1.0.97). An add-on allowed to hear the room gets nothing from the first ring of a call, Drop
  In or intercom, or the start of a talk through a camera, until a second after it ends; and back and
  forward tapped faster than stations start now land every step as a station (D935, thanks rajil).
- 🧩 **Add-on home faces, room audio and tone** (v1.6.69, spot-v1.4.69, dot-v1.0.96). An add-on can
  offer its page as the home screen, picked in Clock style, draw picture layouts and drive the
  built-in radio (`face1`, `look1`, `radio1`); one you allow can hear the room for sound alerts, never
  while muted and always with a mark on screen and a Home Assistant sensor (`mic1`); and one can shape
  the sound with tone filters (`sound1`), as the new Mid EQ add-on does with gitze's three mid bands
  ([#927](https://github.com/HuskerMinion/techo5/issues/927)). Also: Ogg radio streams, the Show's
  back and forward stepping through stations, and a Wi-Fi fix for the MT7668 Shows against nearby
  phones' sharing traffic ([#917](https://github.com/HuskerMinion/techo5/issues/917)).
- 🗣️ **Home Assistant's Voice Support** (v1.6.68, spot-v1.4.68, dot-v1.0.95). With Home Assistant
  2026.12's Next-generation voice and the Voice Support app, a device sends the two seconds before its
  wake word so Home Assistant can check the word a second time and, when several satellites hear it,
  let the clearest answer ([#795](https://github.com/HuskerMinion/techo5/issues/795)). Nothing to set;
  it only turns on for wake words the app checks.
- 🖌️ **Skins as packs, and skins from add-ons** (v1.6.67, spot-v1.4.67, dot-v1.0.94). Every skin is
  a pack of colors, fonts, card shapes and pictures that must read at 4.5:1 before it is used, with a
  new Field notes skin; an add-on can offer a skin of its own, with frosted or glowing cards kept
  readable over any picture (`skin1`, [docs/addon-api.md](docs/addon-api.md)). A Show with a camera
  joins Wi-Fi from a QR code ([#577](https://github.com/HuskerMinion/techo5/issues/577)); the
  free flash is trimmed weekly at night; auto-brightness ignores a hand reaching for the screen; an
  add-on's card can be one line by the clock
  ([#898](https://github.com/HuskerMinion/techo5/pull/898)); AirPlay no longer stutters on the Echo
  2nd gen ([dot#96](https://github.com/HuskerMinion/techo5-dot/issues/96)); and the Echo Dot 3rd gen
  plays through Amazon's own speaker tuning
  ([dot#73](https://github.com/HuskerMinion/techo5-dot/issues/73)).
- 🎨 **The GPU draws the screen on every Echo screen and the Skylight** (v1.6.66, spot-v1.4.66, dot-v1.0.93). The
  Show 5 1st and 2nd gen, the Show 8 1st gen and the Spot draw on their Mali-T720 and the Skylight on
  its Mali-G52, as the Show 8 2nd gen already did, so animated screens take much less of the
  processor; the clock on big screens is drawn again only when something on it changes; "stop" is
  heard over a loud reply at a normal voice
  ([#901](https://github.com/HuskerMinion/techo5/issues/901)); Confirm wake works on servers slower
  than a Pi 5 ([#795](https://github.com/HuskerMinion/techo5/issues/795)); the Skylight's volume
  buttons work; and a new boot image, flashed by hand, stops the hourly restarts on some 1st gen
  Show 5 units ([#917](https://github.com/HuskerMinion/techo5/issues/917)).
- 🧩 **Add-ons that follow the device** (v1.6.65, spot-v1.4.65). With `device1`, an add-on can
  follow voice turns, buttons, the device's state and the alarms, each behind its own consent line
  ([#882](https://github.com/HuskerMinion/techo5/issues/882)); pages can take the whole screen or stay
  out of the drawer ([#886](https://github.com/HuskerMinion/techo5/issues/886),
  [#887](https://github.com/HuskerMinion/techo5/issues/887)); turn looks style their words and can lie
  over the page, with the Show's listening light always on top
  ([#876](https://github.com/HuskerMinion/techo5/issues/876)); drawn graphs follow their rows and
  colors and calm skies move a little ([#877](https://github.com/HuskerMinion/techo5/issues/877));
  Home Assistant can change an alarm in place
  ([#881](https://github.com/HuskerMinion/techo5/issues/881)); and the installers put the TECHO5 logo
  at power-on on every screen model.
- 🔊 **Clearer voice replies, and the Echo Dot 4th gen** (v1.6.64, dot-v1.0.91). Replies and
  announcements play at the sound card's 48 kHz instead of Home Assistant's 16 kHz
  ([#858](https://github.com/HuskerMinion/techo5/issues/858)); "stop" stops Music Assistant too
  ([#868](https://github.com/HuskerMinion/techo5/pull/868)); the Echo Dot 4th gen installs from stock
  Fire OS in one run ([TECHO5 Dot](https://github.com/HuskerMinion/techo5-dot#echo-dot-4th-gen)); and
  the Panel plays videos sent to it ([#848](https://github.com/HuskerMinion/techo5/pull/848)).
- 📚 **Network libraries and Turn screen looks for add-ons** (v1.6.63). A share on your network (SMB),
  added once under System > Libraries, that add-ons such as Games can read; and add-ons can bring their
  own look for voice turns, on the screen or the Dots' light ring.
- ⏱️ **A Stop button for Home Assistant voice timers, a 24-hour Weather clock, plain SIP calls that
  ring** (v1.6.62).
- 🖥️ **Add-ons that hold or take over the screen, and the Lenovo ThinkSmart View** (v1.6.58, v1.6.59).
  An add-on's page can stay up while Home Assistant asks, or run full screen (the Browser add-on's
  YouTube TV app, the Games add-on); and an installer for Lenovo's ThinkSmart View desk display.
- 🏨 **Hotel Wi-Fi sign-in, and the setup page in 13 languages** (v1.6.57). A device can bring up its own
  hotspot so a phone can get through a hotel's or a guest network's sign-in page for it.
- 🥐 **The Echo Dot 5th gen** (dot-v1.0.86 and on), installed with firebreak, with updates from Home
  Assistant and an optional TECHO5-only mode.
- 💾 **About 95% fewer writes to the built-in storage, and add-ons from the setup page** (v1.6.53). Measured
  on an Echo Show 8 2nd gen, the device went from about 770 MB written a day to about 35 MB: Bluetooth's
  cache of nearby names lives in memory, the log is saved every few minutes (and at once on a warning),
  the journal commits once a minute, and wake clips bound for a trainer wait in memory. At the old rate
  a cheap eMMC could wear out in a few years; at the new one, even by a pessimistic guess, it should
  outlast the rest of the device by decades. The setup page has an Add-ons card: a signed list, a warning before
  every install, each add-on run as its own user ([docs/setup.md](docs/setup.md#add-ons)). The first
  listing, the [Plex player](https://github.com/HuskerMinion/techo5-plex), is installed from it once its
  next release is listed; until then it is installed by hand.
- 📞 **Call by wake word, Hang up bar, repeating alarms** (v1.6.28). A wake word can call a phone book
  contact ([#463](https://github.com/HuskerMinion/techo5/pull/463)), calls can keep the page on screen
  with a Hang up bar ([#459](https://github.com/HuskerMinion/techo5/pull/459)), and the Set an alarm
  blueprint understands repeating days ([#461](https://github.com/HuskerMinion/techo5/pull/461)).
- 🎙️ **External microphone processing and custom screens** (v1.6.27). An interface for a separately
  installed audio processing helper, off unless you choose External
  ([#407](https://github.com/HuskerMinion/techo5/pull/407), [docs/external-asp.md](docs/external-asp.md)).
  Other boards can add their own full-screen pages and show one when idle
  ([#447](https://github.com/HuskerMinion/techo5/pull/447)). AirPlay 2 works on the Show 8 2nd gen
  ([techo5-athena #5](https://github.com/HuskerMinion/techo5-athena/issues/5)).
- 🎶 **Snapcast, your own Headscale and a dark nursery** (v1.6.26). Every device can be a
  [Snapcast](https://github.com/snapcast/snapcast) client, in step with the house's other Snapcast
  speakers ([#406](https://github.com/HuskerMinion/techo5/pull/406)). Tailscale can join a
  [Headscale](https://headscale.net) server you run instead of Tailscale's, from the setup page or the
  `headscale_login` action ([docs/tailscale.md](docs/tailscale.md#your-own-headscale)). **Baby monitor
  light** turns the listening mark down to its dimmest or off, for a nursery kept dark
  ([#448](https://github.com/HuskerMinion/techo5/issues/448)).
- 📝 **To-do lists, a baby monitor and your own sounds** (v1.6.23). With echo cancellation on, you can
  speak right after the wake word, without waiting for the sound. A **To-do** tab in the drawer shows
  Home Assistant's to-do and shopping lists on the Show, the Skylight and the Panel. A private link
  plays the room's sound live in a phone's browser (**Baby monitor**, off until you turn it on), and the
  wake, volume, button, Bluetooth and Drop In sounds can be your own. **Voice volume** and **Call volume**
  sit beside the music volume, and the assistant's replies can play on another speaker. Pop-ups can be
  large or huge for reading across a room ([#396](https://github.com/HuskerMinion/techo5/issues/396)), the night clock can keep Next up
  ([#397](https://github.com/HuskerMinion/techo5/issues/397)), and a fan on a drawn dashboard opens speed, direction and presets on a long
  press ([#410](https://github.com/HuskerMinion/techo5/issues/410)). The Echo Dot and Echo 2nd gen get a ring that follows the music, and
  all of them a **Clearer speech** switch. Bluetooth devices such as Hue bulbs can be paired through the
  proxy ([#398](https://github.com/HuskerMinion/techo5/issues/398)), the Show 8 2nd gen uses the ondemand CPU governor
  ([#413](https://github.com/HuskerMinion/techo5/issues/413)), and the installers try a failed download again
  ([#393](https://github.com/HuskerMinion/techo5/issues/393)).
- 🌧️ **Rain on the glass, and a news update by voice** (v1.6.22). Rain on the weather page and
  the weather art gathers on the glass and runs down, and lightning strikes at random with a new bolt
  each time. The direct assistant plays a news update when asked. **Wi-Fi quiet hours** keeps the device
  off the Wi-Fi at night ([#391](https://github.com/HuskerMinion/techo5/pull/391)), and a repeating alarm
  can skip one morning from its wake-up light ([#360](https://github.com/HuskerMinion/techo5/pull/360)).
- 📊 **Wake scores, a privacy switch and new diagnostics** (v1.6.21). Voice request events carry
  the wake word's score and why a request was canceled ([#381](https://github.com/HuskerMinion/techo5/issues/381)),
  and **Send voice text** keeps what you say out of Home Assistant
  ([#383](https://github.com/HuskerMinion/techo5/issues/383)). New sensors show CPU usage, wake word load and
  the last boot reason ([#386](https://github.com/HuskerMinion/techo5/issues/386)). The Show 8 2nd gen gets an
  opt-in boot layer that falls back to the other slot by itself ([#340](https://github.com/HuskerMinion/techo5/pull/340)).
- ⏸️ **A longer pause before the device stops listening** (v1.6.20). **End of speech pause** sets how long
  a pause ends what you say, from 0.6 to 2 seconds, for anyone who stops to think mid-sentence
  ([#374](https://github.com/HuskerMinion/techo5/pull/374)). Clearing Music Assistant's queue now clears
  Now Playing at once ([#150](https://github.com/HuskerMinion/techo5/issues/150)), and a Tessera "go to page"
  tile opens its page ([#376](https://github.com/HuskerMinion/techo5/issues/376)).
- 👏 **A stricter clap, and "Alexa, stop" over a ring** (v1.6.19). **Clap sensitivity** adds a Strict
  choice for a room where a desk passes for a double clap, and the clap event carries what it measured
  ([#373](https://github.com/HuskerMinion/techo5/issues/373)). A wake word nearly heard over a ringing
  timer pauses the ring for the second try ([#372](https://github.com/HuskerMinion/techo5/issues/372)),
  and smaller **Calendar chips** fit a long list of calendars ([#371](https://github.com/HuskerMinion/techo5/pull/371)).
- 🌍 **Galician, and a Monday week** (v1.6.18). **Screen language** gains Galician, with its own voice
  words and dates ([#368](https://github.com/HuskerMinion/techo5/pull/368)), and Dutch for the labels
  and buttons ([#365](https://github.com/HuskerMinion/techo5/pull/365)). A **Week starts Monday** calendar
  switch, off by default ([#369](https://github.com/HuskerMinion/techo5/issues/369)), and a wake word
  threshold of its own for while the speaker plays ([#367](https://github.com/HuskerMinion/techo5/pull/367)).
- 🔠 **Text size and a dashboard layout** (v1.6.17). A **Text size** setting draws every word on the
  screen from 70% to 125% ([#363](https://github.com/HuskerMinion/techo5/pull/363)), and **Brightness**
  steps down to 5% for a dark room ([#362](https://github.com/HuskerMinion/techo5/pull/362)). Drawn
  dashboards wrap long tile names ([#357](https://github.com/HuskerMinion/techo5/pull/357)), show a
  dimmer's level as a bar ([#358](https://github.com/HuskerMinion/techo5/pull/358)), offer a *Name below*
  tile layout, and drop the room from a name under its room's heading. AirPlay 2 over IPv6 now really
  plays ([#343](https://github.com/HuskerMinion/techo5/issues/343)), and a third Show 8 2nd gen screen is
  tested ([#361](https://github.com/HuskerMinion/techo5/issues/361)).
- 🎙️ **Record takes of a word** (v1.6.16). The setup page can record takes of a wake word on the device's
  own microphones, after a press at the device, and hand them over as a zip for training
  ([#315](https://github.com/HuskerMinion/techo5/pull/315)). AirPlay 2 plays from a Mac or iPhone that
  connects over IPv6 ([#343](https://github.com/HuskerMinion/techo5/issues/343)), Now Playing goes once
  Music Assistant's queue is emptied ([#150](https://github.com/HuskerMinion/techo5/issues/150)), and
  more of the screen follows **Screen language**, with a [translation status page](docs/translating.md).
- 🌍 **French and Turkish on the screen** (v1.6.15). **Screen language** gains French
  ([#346](https://github.com/HuskerMinion/techo5/pull/346)) and Turkish
  ([#349](https://github.com/HuskerMinion/techo5/pull/349)). Every alarm can be turned off at once for a
  trip, and Home Assistant gets a Next scheduled alarm sensor
  ([#350](https://github.com/HuskerMinion/techo5/discussions/350)). A wake word sent from the setup page
  scores on the features it was trained on ([#352](https://github.com/HuskerMinion/techo5/issues/352)).
- 📖 **Long answers page along with the voice** (v1.6.14). An Assist answer too long for the screen
  is shown a page at a time, turning as the voice reads it, on the Show and the Spot
  ([#333](https://github.com/HuskerMinion/techo5/discussions/333)). The glance chips under the clock
  can keep one size ([#332](https://github.com/HuskerMinion/techo5/issues/332)), and a second AirPlay
  sender can take over from the first ([#334](https://github.com/HuskerMinion/techo5/issues/334)).
- 🌍 **German, Spanish and Italian on the screen** (v1.6.13). **Screen language** gains German
  ([#322](https://github.com/HuskerMinion/techo5/pull/322)), Spanish
  ([#327](https://github.com/HuskerMinion/techo5/pull/327)) and a first Italian draft
  ([#310](https://github.com/HuskerMinion/techo5/issues/310)), and the PIN pad and alarm editor follow
  the language too. The 2nd gen Show 8's camera pages and stream use its hardware JPEG encoder
  ([#320](https://github.com/HuskerMinion/techo5/pull/320),
  [#321](https://github.com/HuskerMinion/techo5/pull/321)), and calls can switch to WebRTC's echo
  canceller for their length ([#331](https://github.com/HuskerMinion/techo5/pull/331)).
- 📡 **The Panel is a Bluetooth proxy, and AirPlay can set the volume** (v1.6.12). On TECHO5 Panel,
  Android's Bluetooth now feeds Home Assistant's Bluetooth proxy, with one active connection lent
  through it ([#278](https://github.com/HuskerMinion/techo5/pull/278)); the Panel app also bridges the
  front camera and, on the JBL Link View, the raw microphone. On the Echos, **AirPlay sets the volume**
  makes an iPhone's or Mac's AirPlay slider the device's own volume
  ([#312](https://github.com/HuskerMinion/techo5/issues/312)), and Home Assistant can turn an alarm
  off and back on without deleting it (`alarm_turn_off` / `alarm_turn_on`,
  [#317](https://github.com/HuskerMinion/techo5/issues/317)).
- 🖥️ **The 2nd gen Show 8 draws its screen on its GPU** (v1.6.11). The Show 8 2nd gen's
  Mali GPU now draws the panel, which leaves the cores free, and an **Adaptive backlight** switch
  turns the backlight down on dark screens and draws the pixels brighter by as much, so the screen
  looks the same for less light
  ([#308](https://github.com/HuskerMinion/techo5/pull/308)). Its camera no longer hangs on a
  picture too big for the encoder's buffer ([#309](https://github.com/HuskerMinion/techo5/pull/309)).
  Also in v1.6.11: the **Bluetooth Secure Connections** switch now really reaches the controller
  ([#183](https://github.com/HuskerMinion/techo5/issues/183)), and the installers say when a unit
  restarts partway, what was erased and how to finish by hand.
- 🎚️ **Wake word scores, and wakesmith for words of your own** (v1.6.10). The setup page shows
  each wake word's score as it comes, so you can see how close a word gets in your room and pick a
  threshold that fits ([#314](https://github.com/HuskerMinion/techo5/pull/314)). To train a word
  of your own, [wakesmith](https://github.com/HuskerMinion/wakesmith) does it on your own computer
  from synthetic speech plus real voices: takes you record in the browser and the clips your devices
  kept. [Training a wake word](#training-a-wake-word-of-your-own)
- 🎵 **Now Playing follows several players** (v1.6.10). Pick more than one media player, and the
  screen shows whichever is playing. Also in v1.6.10: the 2nd gen Show 8's JD9365 backlight comes
  back from off ([#253](https://github.com/HuskerMinion/techo5/issues/253)), reminders speak on a
  Home Assistant that isn't in English ([#294](https://github.com/HuskerMinion/techo5/issues/294)),
  and Bluetooth proxy connections need an API encryption key.
- 🇯🇵 **Japanese, Louder speech and Dim after idle** (v1.6.9). The screen in Japanese
  ([#270](https://github.com/HuskerMinion/techo5/pull/270)), AirPlay 2 groups that play in step
  ([#311](https://github.com/HuskerMinion/techo5/pull/311)), a **Louder speech** switch for replies
  and announcements, **Dim after idle**, and four new skins.
- 🎵 **AirPlay 2 on every device** (v1.6.8). With the AirPlay switch on, an iPhone can group the
  device with other AirPlay 2 speakers, like a HomePod or a Sonos. The **AirPlay 2** switch keeps it
  to classic AirPlay if a group doesn't play in step. Its firewall ports are open only while the
  AirPlay 2 receiver runs.
- 🛰️ **NetBird** (v1.6.8). The other way, beside Tailscale, to keep a device in another house in
  your Home Assistant. No longer built in: it runs as tioan's add-on,
  [techo5-netbird](https://github.com/tioan/techo5-netbird). [docs/netbird.md](docs/netbird.md)
- 📶 **Also in v1.6.8.** Home Assistant can connect to Bluetooth devices through a Show, up to three
  at a time, with the new **Bluetooth proxy connections** switch
  ([#184](https://github.com/HuskerMinion/techo5/pull/184)). Weekend nights can have their own hours
  ([#305](https://github.com/HuskerMinion/techo5/issues/305)), and the Skylight's night clock now
  dims well below its old floor.
- 🌐 **Reach a device from away** (v1.6.7). An Echo Show, Echo Spot or Skylight can join your
  Tailscale network, so a device in another house stays in your own Home Assistant, and its setup page
  can be opened from afar with Remote setup. Off until you give it a key; over the tailnet only Home
  Assistant's encrypted connection, the setup page while Remote setup is on, and SSH when it's on get
  in. [docs/tailscale.md](docs/tailscale.md)
- 🆕 **The Skylight Calendar 15** (v1.3.0). Not an Echo: the 15-inch wall calendar (150-CAL) runs
  TECHO5 on its own 64-bit mainline Linux kernel. Touch, the calendar, photos, dashboards, music and
  the radio, Bluetooth, the light sensor and the clock work. It has no microphone, so there's no wake
  word or voice, and no phone calls or intercom. One command installs it over adb from its stock
  firmware, after a full backup of the unit; it has been tried on one unit. Install:
  [docs/install-skylight.md](docs/install-skylight.md)
- 📱 **TECHO5 on a tablet, no unlock** (v1.3.0). TECHO5 Panel is an Android app with the same daemon
  inside: Home Assistant adds it like an Echo, with the same wake words, screens, timers, alarms,
  intercom and announcements. No unlock and no root, on tablets and the Meta Portal. Tested on a Fire
  HD 8 (10th gen), a Galaxy Tab S6 Lite and a Meta Portal (2nd gen); other Android 8.0+ tablets may
  work. [TECHO5 Panel](https://github.com/HuskerMinion/techo5-panel), [docs/panel.md](docs/panel.md)
- 🗣️ **Also in v1.3.0.** Nearest device answers is now on by default, also on devices where it had
  been turned off. The Show 8 (both generations) draws some controls larger to fit its screen. The
  Show 8 2nd gen's kernel now picks its screen from the name the bootloader passes, so a unit
  installed with `--force-panel` gets its own screen's driver with the kernel update (ten screens
  known; only the BOE ILI9881C one tried on a unit; three tried since v1.6.17).
- 📷 **The Echo Show 8 2nd gen's camera works** (v1.2.24). Live on its own screen, a Home Assistant
  camera, and everything else the other Shows do with theirs (presence, person detection, gestures,
  your recorder). It's off while the device is muted or the shutter is closed. It comes with a new
  kernel, which the device installs on its own as a trial and puts back if it doesn't come up right.
  Also: a **Bluetooth Secure Connections** switch for phones that pair and then drop a second later
  ([#183](https://github.com/HuskerMinion/techo5/issues/183)); on the Dot, AirPlay recovers when it
  stops showing up after the first use
  ([techo5-dot#14](https://github.com/HuskerMinion/techo5-dot/issues/14)); and the camera's
  `/camera.jpg` and `/camera.mjpeg` pages now ask for the camera password and light the green dot
  while they're watched. **If something reads those pages with no password today** (a Home Assistant
  Generic Camera, a recorder), set a camera password and give it to that with Digest authentication,
  or it stops getting pictures. [docs/setup.md](docs/setup.md#4-cameras)
- 📅 **A calendar for the wall** (v1.2.23). The calendar's new look: a day and a week on their hours,
  a cleaner month, Coming up with each day's weather, event icons, countdowns, a filter for which
  calendars a screen shows, and the next event at the foot of the clock, each with its own switch
  under Settings > Display > Calendar. The screen can stay on when you say "lights off" in its room
  ([#179](https://github.com/HuskerMinion/techo5/issues/179)), light themes work over a photo, and
  the Show's music buttons are drawn like the rest of its buttons
  ([#173](https://github.com/HuskerMinion/techo5/issues/173)). Music Assistant finds a device it
  reaches by address again after the device restarts
  ([#182](https://github.com/HuskerMinion/techo5/issues/182)), a radio favorite Home Assistant didn't
  start says why on the screen ([#174](https://github.com/HuskerMinion/techo5/issues/174)), a
  slideshow folder set again is read again at once
  ([#180](https://github.com/HuskerMinion/techo5/issues/180)), and the log says why the ambient noise
  sensor has no reading ([#178](https://github.com/HuskerMinion/techo5/issues/178)). Thanks to
  [@christianschmidt](https://github.com/christianschmidt) and [@tibole](https://github.com/tibole).
  [docs/setup.md](docs/setup.md#calendar)
- 🔗 **Settings that follow you, a realtime voice, and a camera that knows a person** (v1.2.22).
  Pick a setting on the setup page and tick the other devices that should keep it in step: each one
  agrees first, and a device that was off catches up when it's back. A wake word can be answered by a
  speech-to-speech model at OpenAI, xAI or Gemini (it sends your voice to them, and they bill for it;
  off until you choose it, with a daily limit). With presence detection on, a Show or Spot can tell a
  person from anything else that moves, on the device.
- 🎥 **Your Echo as a camera for your recorder, and cameras by the grid** (v1.2.21). A Show or Spot can
  serve its own camera to Frigate or any NVR over RTSP and ONVIF, with a login and a green dot on the
  screen while it's watched; the Show shows up to six cameras at once, and go2rtc's streams join the
  list. Off until you turn them on.
- 🗣️ **The nearest Echo answers, and more you can run from home** (v1.2.21). With several devices in
  earshot, only the one that heard you best answers. Thermostats open their controls in Drawn mode
  ([#170](https://github.com/HuskerMinion/techo5/issues/170)); settings save to a file and restore;
  a signed remote API and live logs; timers pause and take extra time from Home Assistant; and an
  event on two calendars shows once. Thanks to [@remylpat](https://github.com/remylpat), and to
  [@wonderslug](https://github.com/wonderslug) for the Echo 2nd gen's own speaker tuning
  ([#169](https://github.com/HuskerMinion/techo5/pull/169)).
- 🔊 **The Echo 2nd gen** (dot-v1.0.19). The 2017 Echo (`radar`) runs TECHO5 Dot: the same release,
  installer and daemon as the Dot, with its own amplifier, the speaker filters from the unit itself and
  its own Bluetooth kernel. Its USB is only inside the case:
  [install steps](https://github.com/HuskerMinion/techo5-dot#echo-2nd-gen).
- 🌄 **Light only alarms, and a night that's easier to live with** (v1.2.20). An alarm can be a
  wake-up light with no sound ([#164](https://github.com/HuskerMinion/techo5/issues/164)), a tap can
  lift the night light on the Show ([#163](https://github.com/HuskerMinion/techo5/issues/163)), and the
  Spot's night clock comes sooner and goes dimmer
  ([techo5-spot#7](https://github.com/HuskerMinion/techo5-spot/issues/7)). Thanks to
  [@kevin909867](https://github.com/kevin909867) and [@paolofaz](https://github.com/paolofaz).
- ⚡ **The Show 8 2nd gen at full speed** (v1.2.19). Its kernel now scales the CPUs up to 1.99 GHz
  instead of leaving them at the bootloader's 1.1 to 1.2 GHz: about 55% faster on one core and 60% on
  all eight, ahead of a Raspberry Pi 5 on all cores, with temperature control. The kernel comes over
  the air from Home Assistant like any update. Numbers:
  [TECHO5 ATHENA](https://github.com/HuskerMinion/techo5-athena#speed)
- 🌅 **A wake-up light that stays on, and sounds and wake words of your own** (v1.2.19). The light
  holds at full between close alarms and through a snooze ([#161](https://github.com/HuskerMinion/techo5/issues/161)),
  and the setup page takes your own sounds and wake word models ([#160](https://github.com/HuskerMinion/techo5/issues/160)).
  Thanks to [@7rozen7ear](https://github.com/7rozen7ear).
- 🆕 **The Echo Show 8 2nd gen** (v1.2.16). TECHO5 now runs on the 2021 Show 8 (`athena`), on its own
  64-bit mainline Linux kernel: the first OS other than Fire OS on it. Screen, touch, all four mics,
  the speaker, Bluetooth, Wi-Fi and the light sensor work. The story and the board:
  [TECHO5 ATHENA](https://github.com/HuskerMinion/techo5-athena). Install:
  [docs/install-athena.md](docs/install-athena.md)
- 🌙 **The night clock on the Spot** (spot-v1.1.14). The Spot can show the Show's dim red night clock
  at night, or turn its screen off, instead of only dimming.
- 🔊 **Speaker gain** (v1.2.15, Show 5 units with the TAS5805M amp; also the Show 8 2nd gen and the
  Dot). Up to +6 dB more, kept across restarts. Thanks to
  [@OneWithNoFace](https://github.com/OneWithNoFace).
- 📱 **Your phone plays to the device** (v1.2.11 to v1.2.15). Pair a phone and play to the Show, Spot
  or Dot over Bluetooth; pause and play on either side reach the other. Thanks to
  [@tibole](https://github.com/tibole).
- ✋ **Cancel request** (v1.2.14). A button in Home Assistant ends a request that's running, at any
  step. Thanks to [@tibole](https://github.com/tibole).

<table>
<tr>
<td width="50%"><a href="docs/screenshots/show8/dashboard-drawn.png"><img src="docs/screenshots/show8/dashboard-drawn.png" alt="A dashboard drawn by the Echo Show 8 itself: tiles for a lamp, a fan, a scene, a porch light, a lock, the heat and the weather"></a></td>
<td width="50%"><a href="docs/screenshots/show8/dashboard-streamed.png"><img src="docs/screenshots/show8/dashboard-streamed.png" alt="The same dashboard streamed to the Echo Show 8 exactly as Home Assistant draws it, with a five-day forecast"></a></td>
</tr>
<tr>
<td><strong>Drawn on the device</strong>: instant, no server</td>
<td><strong>Streamed</strong>: exactly as Home Assistant draws it</td>
</tr>
</table>

**Home Assistant dashboards on the screen** (v0.9.0). The Echo Show and the Echo Spot can show a
dashboard as a page you swipe in from the left edge of the clock (on the Spot, from the ring menu),
or in place of the clock when nothing else is on the screen. There are two ways, picked per device in
Home Assistant:

- **Drawn on the device.** The device reads the dashboard's cards and draws them itself, in your
  theme's colors: tiles you can tap or slide for brightness, position and temperature, rows with
  switches, graphs, gauges, pictures and more. Taps are instant and nothing else is needed. With no
  dashboard picked, it builds a Rooms dashboard from your Home Assistant areas.
- **Streamed.** [dashcast](dashcast/README.md), a small server that runs next to Home Assistant
  (a Docker image for PCs and Raspberry Pis), opens the dashboard in a headless browser and sends the
  screen only what changes, encrypted with a key of your choosing. It looks exactly as Home Assistant
  draws it, custom cards included, and it can show built-in pages like Energy and History.

For a Show on a wall, a tap on the clock can open the dashboard, a few tiles can fill the whole
screen, and the clock comes back on its own after the time you choose.

Which to use, how to set it up and what each can do: **[docs/dashboards.md](docs/dashboards.md)**.

<table>
<tr>
<td width="50%"><a href="docs/screenshots/now-playing-cover.png"><img src="docs/screenshots/now-playing-cover.png" alt="Now playing from Music Assistant, with the album's cover behind the song"></a></td>
<td width="50%"><a href="docs/screenshots/spot/now-playing-cover.png"><img src="docs/screenshots/spot/now-playing-cover.png" alt="Now playing on the Echo Spot, with the album cover in a circle" width="300"></a></td>
</tr>
<tr>
<td colspan="2"><strong>Cover art for Music Assistant</strong> (v0.8.13). Music from Music Assistant, your own library included, now shows its album cover on the now-playing screen, the way radio stations already did. Music Assistant sends the picture itself, so there's nothing to set up. On the Spot it sits in a circle over the song.</td>
</tr>
</table>

- 💬 **Notifications from Home Assistant** (v1.2.7). An automation can put a notification on the
  screen: a title and a few lines, or its words over a picture, such as a doorbell's camera. It can
  chime and be read aloud, and Home Assistant gets an event when it is tapped or its time runs out. A
  Dot chimes and speaks. Thanks to [@wonderslug](https://github.com/wonderslug).
  [docs/actions.md](docs/actions.md#show-a-notification)
- 🎶 **What's playing, in Home Assistant** (v1.2.7). New sensors say what the device plays: the
  source, title, artist, album and whether it is playing or paused, for AirPlay, Spotify, DLNA, Music
  Assistant, a phone over Bluetooth and the radio. Thanks to [@maxvaega](https://github.com/maxvaega).
  [docs/setup.md](docs/setup.md#5-music)
- 🎚️ **Spotify's slider follows the device** (v1.2.7, not tested on a device yet). The Spotify app's
  volume slider and the device's volume are one: the slider sets the device, and the buttons, Home
  Assistant and night volume move the slider. If you use Spotify Connect, open an issue to say whether
  it works for you. [docs/setup.md](docs/setup.md#5-music)
- 🔤 **Fonts, and fonts of your own** (v1.2.7). The Show and the Spot can draw their words in one of
  nine other fonts instead of Go. A font file of your own fills in what those fonts lack, such as
  Korean, Chinese or Japanese song titles. [docs/setup.md](docs/setup.md#fonts-of-your-own)
- 📍 **A fixed network address** (v1.2.7, Show and Spot). Set on the screen, the setup page or from
  Home Assistant. A new address is tried before it is kept. Thanks to
  [@mawi13](https://github.com/mawi13). [docs/setup.md](docs/setup.md#9-a-fixed-address)
- 🎥 **Live camera video** (v1.2.7, off by default). With **Live camera video** on, a camera Home
  Assistant can stream shows as live video, with its sound, decoded on the device instead of
  snapshots. On the Show a camera's own RTSP address can be used for its picture and sound too, for
  less delay. Thanks to [@mawi13](https://github.com/mawi13).
  [docs/setup.md](docs/setup.md#4-cameras)
- 🌧️ **Rain sounds by voice** (v1.2.7). A ready-made automation plays a free online rain stream on
  the device that heard "play the sounds of rain".
  [docs/actions.md](docs/actions.md#play-rain-sounds-by-voice)
- 🔔 **A doorbell chime for Reolink doorbells** (v1.2.5). With the doorbell on a Reolink Home Hub or
  NVR, a press rings a classic three-tone door chime and puts its camera up on a Show or Spot, with no
  Home Assistant needed. [docs/setup.md](docs/setup.md#a-doorbell)
- 🔊 **Fuller sound** (v1.0.0). Music no longer sounds flat or dips when the bass hits: the volume
  now goes in front of the speaker's own tuning, as on Amazon's software, so the limiter only works
  near the top of the dial. Every volume step is as loud as it was. On every Echo.
- 🖼️ **A Show on the wall** (v1.0.0). A tap on the clock can open the dashboard instead of Assist, a
  few dashboard tiles can fill the whole screen, and a dashboard you opened goes back to the clock
  after the time you choose. All of it can be set from the setup page.
  [docs/dashboards.md](docs/dashboards.md)
- 🌍 **The clock in your language** (v1.0.0). With Screen language set to German, Spanish, French,
  Italian, Dutch, Portuguese or Russian, the clock's date, the forecast and the weather are
  written in it.
  [docs/setup.md](docs/setup.md#clock-and-home-screen)
- 🎶 **Now playing follows another speaker, and lyrics** (v1.0.0). Now playing can follow another of
  Home Assistant's players, a Sonos in the same room say: its song and cover show while the device
  plays nothing of its own, and the buttons control it. A Lyrics switch (off by default) shows the
  words in time with the music, from the free LRCLIB database, for Music Assistant, DLNA and followed
  players. [docs/setup.md](docs/setup.md#5-music)
- 👀 **Presence detection** (v1.0.0). The Show's and the Spot's camera can notice somebody near: a
  Motion sensor for Home Assistant, and the screen goes out when the room has been empty a while and
  comes back as you walk up. On the device only, nothing kept; off by default.
  [docs/setup.md](docs/setup.md#presence-and-gestures)
- ✋ **Cover the camera to stop an alarm** (v1.0.0). With Gestures on, a palm over the
  camera stops a ringing alarm or timer and sends Home Assistant an event. Off by default.
  [docs/setup.md](docs/setup.md#presence-and-gestures)
- 🔒 **A settings lock** (v1.0.0). Set a PIN and the Show and the Spot ask for it before their
  settings change; alarms, the volume, the brightness and everything else in daily use keep working
  for guests and kids. Off by default.
  [docs/setup.md](docs/setup.md#8-settings-lock)
- 📡 **DLNA, and FLAC** (v1.0.0). Every device can be a DLNA speaker that music apps and servers play
  to (BubbleUPnP, Jellyfin, Plex, a NAS), off until you turn it on. Streams in FLAC now play on the
  device too, alongside MP3 and WAV. [docs/setup.md](docs/setup.md#5-music)
- 📲 **AirPlay and Spotify Connect** (v0.9.25). Every device but the Panel app can be a speaker other
  apps play to (the Spot since v1.6.8), under the device's own name: AirPlay from an iPhone, iPad or Mac, and Spotify Connect
  from the Spotify app (Premium). Both are off until you turn them on, on the screen, the setup page
  or in Home Assistant, and what they play shows as now playing. Since v1.2.7 the Spotify app's
  slider follows the device's volume, and the device follows the slider. If something does not work,
  open an issue.
  [docs/setup.md](docs/setup.md#5-music)
- 🛡️ **A firewall on Wi-Fi** (v0.9.25). The Show and the Spot now take nothing in over Wi-Fi but what
  they serve, as the Dot already did.
- ⚙️ **Settings that are easier to find** (v0.9.25). The long settings cards are grouped under
  headings, with what is changed most at the top, and the setup page opens Sound & Voice with the
  volume, wake word, quiet hours and do not disturb. The Spot's screen and the setup page also offer
  the Audio output choice, for a device with a headphone jack.
- 🚪 **Talk through cameras** (v0.9.24): answer the door from another room, straight to a camera's
  own speaker. [docs/setup.md](docs/setup.md#talking-through-a-camera)
- 🗣️ **It stops listening when you stop talking** (v0.8.14). After the wake word, the device hears
  you finish and ends the turn itself, instead of waiting for Home Assistant. With a TV or other
  voices in the room, that used to mean 10 to 15 seconds of listening, or a turn that timed out and
  did nothing. A switch per device, *End of speech on the device*, puts it back the old way.
- 🌙 **A night light** (v0.8.12, v0.8.13). Night hours can dim the screen to a faint glow instead of
  turning it off, and the first touch only brings it up. Music playing at night no longer keeps it
  bright, and *Night light brightness* (1 to 10) in Home Assistant sets the glow.
  [Screenshot](docs/screenshots/night-light.png)
- 🎵 **Music that behaves** (v0.8.9 to v0.8.13). A mini player strip over the clock with its own
  controls, Done and a favorite star on the now-playing page, pause and play that keep your place
  with Music Assistant, and answers and announcements that play over the music, ducked, instead of
  stopping it. Two ways a device could end up saying "Playing" in silence are fixed.
  [Screenshot](docs/screenshots/now-playing-strip.png)
- ⏰ **Alarms and reminders** (v0.8.1 onward). An alarm or reminder can ring once on a particular
  day, each alarm can choose its own wake light, and reminders can be set by voice ("remind me
  every Wednesday at 8 to take the trash out") with the automation in
  [docs/actions.md](docs/actions.md#stop-a-ring-and-set-reminders-by-voice).
  [Screenshot](docs/screenshots/alarm-editor.png)
- 🔁 **A Restart button** in Home Assistant for every device (v0.8.13): restarts the TECHO5 software
  the way an update does, for when something is stuck and you'd rather not unplug it.
- 🌧️ **Sleep sounds** (v0.8.14). "Play the sounds of rain" no longer brings up the forecast, and a
  sound file served by Home Assistant shows its own name on the now-playing page. The sound comes
  from Home Assistant: a ready-made automation is in
  [docs/actions.md](docs/actions.md#play-rain-sounds-by-voice).
- 🎙️ **More by voice**, with ready-made Home Assistant automations in
  [docs/actions.md](docs/actions.md#set-cancel-and-list-alarms-and-change-the-volume-by-voice):
  set, cancel and list alarms ("cancel the 6 AM alarm", "what alarms do I have"), and change the
  volume on the speaker you're talking to rather than every speaker in the room.
- 📺 **The Echo Show 8** (v0.8.0) runs the same software, laid out for its bigger screen.
  [Screenshots](docs/screenshots/README.md#echo-show-8)

## Built on EchoLocal

TECHO5 started from **[EchoLocal](https://github.com/ygelfand/echolocal)** by Yuri Gelfand (MIT),
which already turns the Echo Dot 2 (`biscuit`, the same MT8163 family) into an ESPHome-native Home
Assistant satellite, with a single static Go daemon that drives the hardware directly. TECHO5's
`echod` is that daemon, vendored and ported to the Show 5's `cronos`, and much of it is still
EchoLocal's code: the wake word engine, the ALSA client and the service framework almost unchanged,
and the voice satellite, media player and component registry grown from EchoLocal's own. What TECHO5
added is the Show's hardware, the screen, the camera, Bluetooth, the update and
slot system, phone calls, and a minimal Alpine root filesystem in place of Android. See
[NOTICE](NOTICE) for the full attribution and EchoLocal's license.

## Why TECHO5

|  |  |
|---|---|
| 🐧 **Real Linux, no Android** | The Show boots straight into a minimal Alpine Linux root filesystem. No Android framework, no Google services, no app store: one daemon drives the microphones, speaker, screen, camera and radios directly. |
| 🚫 **No Alexa, no Amazon account, no Amazon cloud** | Your voice goes only to *your* Home Assistant, over its encrypted ESPHome API. The Show reaches the internet just for what you use: update checks against this repo, network time, radio streams with their song and cover lookups, the rain radar map, and the weather alerts (the National Weather Service's in the U.S., MeteoAlarm's in Europe). Voice and control keep working with the internet down, as long as your Home Assistant pipeline is local. |
| 🎙️ **Two wake words, two assistants** | microWakeWord runs on the device and listens for two wake words at once, each with its own Home Assistant assistant: "Okay Nabu" for a local one and "Hey Jarvis" for a cloud one, say. Each has its own sensitivity, sounds, ring and follow-up. Eleven words come with it ("Alexa", "Okay Nabu", "Hey Jarvis", "Hey Mycroft", "Computer" and more), and you can add your own. Say "stop", with no wake word, to stop an alarm, an answer or the music. Echo cancellation keeps it listening over music. [docs/setup.md](docs/setup.md#two-wake-words-two-assistants) |
| 🧠 **Voice without Home Assistant, if you want** | Instead of Assist, the device can use your own speech servers (Wyoming: faster-whisper and Piper) and a chat model (llama.cpp, Ollama or anything OpenAI-style). It sets timers and alarms, plays the radio, the news update you ask for (Fox, NPR, ABC or your own) and Music Assistant, changes the volume and calls other devices, and can look things up with SearXNG. Or answer a wake word with a realtime voice at OpenAI, xAI or Gemini, with your own key. [docs/setup.md](docs/setup.md#voice-without-home-assistant) |
| 🔐 **Secure by default** | SSH is keys-only and off until you turn it on; keys arrive only through Home Assistant or the installer's `--ssh-key`. The camera and screen web pages start closed, and a firewall lets in nothing on Wi-Fi but what the device serves. No password logins, not even in rescue. |
| 💾 **Easy on the flash** | The built-in storage is what wears out first on an old Echo, so TECHO5 keeps what changes often in memory: Bluetooth's name cache, temporary files, wake clips waiting to be sent. It saves its log every few minutes rather than every few seconds. Measured on a Show 8 2nd gen, about 35 MB written a day, roughly 95% less than before v1.6.53. |
| 🔄 **Updates that can't brick it** | Signed releases install over the air from Home Assistant's update card into the spare of two root filesystem slots, boot on trial, and fall back on their own if the new one doesn't settle. Follow the stable or the dev channel, and let it install on its own between 2 and 5 AM if you like. |
| 📺 **A screen that's actually useful** | Clock and weather, the conversation as it happens, a glance strip of chips from Home Assistant along the foot of the clock, a calendar, now playing with song, cover art and lyrics, your Home Assistant dashboards, forecasts, a live rain radar, official weather alerts (the National Weather Service's in the U.S., MeteoAlarm's in Europe), live cameras from Home Assistant or go2rtc, up to six at once, notifications, timers and alarms, Wi-Fi setup, Home Assistant's to-do and shopping lists, 13 themes, ten fonts, 15 languages (English and 11 others with the whole screen translated, Dutch nearly all of it, and Portuguese and Russian the clock and weather), and 16 clock styles you swipe between. Auto-brightness follows the room's light. |
| 📅 **A calendar on the screen** | Home Assistant's calendars, or any calendar's own iCal link: a day and a week on their hours, the month, Coming up with the weather, event icons and countdowns, pop-ups for the calendars you choose, and the next event under the clock. [docs/setup.md](docs/setup.md#calendar) |
| 🖼️ **Your photos, three ways** | From anything Home Assistant's media library can browse (its media folder, network shares, Immich), from Immich directly (an album, favorites, dates, a person), or kept on the device from the setup page. Behind the clock or as a screensaver, whole photos with blurred sides, two tall ones side by side, with date and place. [docs/setup.md](docs/setup.md#2-photos) |
| 🏠 **The whole house, even with Home Assistant down** | Announce to every device, in typed words or your own voice. Call one device from another, with an optional Drop In. Only the nearest device answers a wake word, on by default once the devices share a house word. Settings stay in step between the devices you pick. All of it goes device to device, signed with a house word you set. [docs/phone.md](docs/phone.md#calling-another-device-in-the-house), [docs/actions.md](docs/actions.md#announce-to-the-house) |
| 🎛️ **A stream deck** | TECHO5 Deck turns a Show into pages of buttons for OBS (scenes, stream, record, mute, sources) and for your computer (shortcuts, typing, apps, websites, scripts), through a small agent for Windows, macOS and Linux. It talks to them directly, so it works without Home Assistant. [docs/deck.md](docs/deck.md) |
| 🌧️ **Sleep sounds made on the device** | Rain, ocean, wind, a brook, a fire, crickets, a fan, a cabin, and white, pink and brown noise, two at once, made as they play so they never loop. The sleep timer stops them, or any music. Bass and treble are yours to set. [docs/setup.md](docs/setup.md#5-music) |
| 🎬 **Videos on the screen** | An address from Home Assistant's `play_video` action, or a video from a DLNA app or media server (BubbleUPnP, Jellyfin, Plex, Windows' Cast to device), plays full screen with its sound, on the Show and the Spot. H.264 at 720p plays best. Off until you turn it on, and a DLNA video from a new address asks on the screen first. [docs/video.md](docs/video.md) |
| 📻 **Weather and radio with no setup** | A new Show uses the forecast every Home Assistant has, and lists the radio stations near home from Home Assistant's Radio Browser. Pick another weather entity (your own station, say) on the screen, and keep your own favorite stations too. |
| ⏰ **Alarms that ring on their own** | Set on the screen, by Home Assistant, or followed from its helpers; they ring from the Show's own clock even when Home Assistant is down. Snooze included, and the screen can wake you with a sunrise before the sound. |
| 📲 **Cast from your phone** | Share a YouTube video, a file, or your whole screen from an Android phone ([TECHO5 Cast](https://github.com/asmsaifs/techo5-cast)) and it plays on the Show, picture and sound, encrypted and with no server between. Off until you turn it on, paired by a QR code on the screen, and the Show asks before a phone casts. [How it works](docs/cast.md). |
| 🎧 **Bluetooth, rebuilt** | Earbuds and speakers over A2DP, plus a Home Assistant Bluetooth proxy, on a kernel rebuilt with Bluetooth from the LineageOS source. |
| 📞 **A speakerphone again** | Calls through your own SIP provider: "call Alex" by voice, calls that ring on the screen, calls between your own devices, and a help call that alerts your phones and dials people in turn. Encrypted end to end to the provider, and off until you sign it in. [docs/phone.md](docs/phone.md) |
| 👶 **A baby monitor** | A private link plays the room's sound live in a phone's browser, on the Show, the Spot and the Dot. Off until you turn it on; the screen (or the Dot's light ring) shows when someone is listening, and the mute switch stops it. [docs/setup.md](docs/setup.md#the-baby-monitor) |
| 🔊 **Sounds and levels of your own** | Replace the volume, button, Bluetooth, listening-ended, Drop In and announcement sounds with your own, one at a time or as a sound pack. Replies and announcements, and calls, can each sit above or below the music volume, and spoken replies can play on any Home Assistant media player. [docs/setup.md](docs/setup.md#sounds-of-your-own) |
| 📷 **A camera you control** | The front camera becomes a Home Assistant camera entity, off unless something is watching, and physically off while the mute button is engaged. |
| 🛟 **Always recoverable** | A rescue environment with a USB serial console, and TWRP left in place: LineageOS is one flash away. |

## Screenshots

Straight from the device's own screen. **[All of them](docs/screenshots/README.md)**, including the
Echo Show 8 and the Echo Spot, are in [docs/screenshots](docs/screenshots/README.md).

| | |
|---|---|
| ![Clock with weather over a photo](docs/screenshots/clock.png) | ![An alarm ringing, with Stop and Snooze](docs/screenshots/ringing.png) |
| **Clock**, weather and your own photos behind it | **Alarm ringing**, big enough to hit half awake |
| ![Now playing from Music Assistant, with the album's cover](docs/screenshots/now-playing-cover.png) | ![The mini player strip over the clock](docs/screenshots/now-playing-strip.png) |
| **Now playing**, with the album's cover | **The mini player**, over the clock |
| ![The clock with a glance strip of chips from Home Assistant along the foot](docs/screenshots/clock-glance.png) | |
| **The glance strip**: chips from Home Assistant, only while they have news | |
| ![Settings: Display](docs/screenshots/settings-display.png) | ![Settings: Sound & Voice](docs/screenshots/settings-sound.png) |
| **Settings** by category, grouped under headings: brightness, night, look, home screen, weather | **Sound & Voice**: the speaker, then voice, quiet, music and cameras |
| ![Alarm editor](docs/screenshots/alarm-editor.png) | ![Settings: Privacy & Security](docs/screenshots/settings-privacy.png) |
| **Alarms** set on the device, no app needed | **Privacy**: every open door has a switch |
| ![Theme list](docs/screenshots/settings-theme.png) | ![Settings: Connections](docs/screenshots/settings-connections.png) |
| **Themes**: presets or your own colors | **Connections**: Wi-Fi, Bluetooth and the Home Assistant proxy |
| ![Weather with a five day forecast](docs/screenshots/weather.png) | ![The cameras drawer](docs/screenshots/drawer-cameras.png) |
| **Weather** now and for the week, with the rain radar a tap away | **Cameras and Radio**, a swipe in from the right |

<p align="center">
  <img src="docs/screenshots/sunrise-spot.gif" alt="The sunrise before an alarm on the Echo Spot's round face: the circle warming from dark red through orange to gold, a sun climbing from the bottom" width="300">
</p>

<p align="center">
  <em>The <strong>Echo Spot</strong> takes the same twenty minutes across its round face.</em>
</p>

## Stock vs TECHO5

| | Stock Echo Show (Alexa) | TECHO5 |
|---|---|---|
| Operating system | Fire OS (Android) | Alpine Linux, one daemon |
| Voice assistant | Alexa, in Amazon's cloud | Home Assistant Assist, with any pipeline you run, a different one for each wake word; or your own speech servers and chat model, with no Home Assistant |
| Where your voice goes | Amazon | Your Home Assistant, encrypted |
| Wake word | "Alexa", processed for Amazon | On the device, two at once: Alexa, Okay Nabu, Hey Jarvis, Hey Mycroft, seven more, or your own. Plus a "stop" word |
| Screen | Alexa cards and ads | Clock, weather, now playing, Home Assistant dashboards, cameras, timers, alarms, settings |
| Music | Amazon Music and skills | Home Assistant radio lists with cover art, Music Assistant (Sendspin), Home Assistant media, AirPlay 2 and Spotify Connect, DLNA, a phone over Bluetooth, sleep sounds made on the device |
| Timers and alarms | Alexa | Home Assistant timers on screen; alarms that ring without Home Assistant |
| Camera | Video calls, Drop In | A Home Assistant camera entity, off unless watched; a camera for Frigate or an NVR over RTSP and ONVIF, if you turn it on; presence and gestures, on the device only |
| Bluetooth | Speaker and phone audio | Audio to earbuds and speakers; Home Assistant Bluetooth proxy |
| Smart home | Alexa routines | Everything Home Assistant does |
| Updates | Amazon, automatic, whenever | From this repo's releases, when you press Install, or overnight if you choose; A/B slots with automatic fallback |
| Remote access | None | SSH with keys, off by default; Tailscale (or your own Headscale) on the Show, Spot, Skylight and ThinkSmart View for a device in another house, off until you give it a key, with Remote setup to open its setup page from afar |
| Listening on your network | Amazon's services | Home Assistant's encrypted API and the Sendspin player; SSH, web pages, AirPlay and Spotify Connect only when switched on, behind a Wi-Fi firewall. A signed-in phone keeps its own connection out to the provider |
| Calling | Alexa calling and Drop In | Phone calls through your own SIP provider (TLS and SRTP), placed from Home Assistant or by voice, answered on the screen; device to device calls and announcements in the house, even with Home Assistant down, and Drop In if you turn it on |
| Shopping, skills | Yes | **No** Amazon shopping or skills: those are Alexa cloud services. Home Assistant's to-do and shopping lists show on the Show's screen |

## How well does it hear?

| Device | Mics |
|---|:---:|
| Echo Show 5, 1st and 2nd gen | 2 |
| Echo Show 8, 1st and 2nd gen | 4 |
| Echo Spot | 4 |
| Echo Dot, 2nd gen | 7 |
| Echo Dot, 3rd gen | 4 |
| Echo, 2nd gen | 7 |
| Echo Input | 4 |
| Echo Dot, 4th gen | 4 |
| Echo Dot, 5th gen | 3 |
| Lenovo ThinkSmart View | 2 |

The Dot's seven are a ring of six plus one in the middle, the best array of the bunch.

The wake word runs on the device itself. After that, what you say goes to your Home Assistant
pipeline, so misheard words are mostly down to the speech to text you have set up in HA, not the
mics. There's echo cancellation too, so it can hear you over its own music.

You can tune a lot of it from Home Assistant: **Microphone gain**, **Microphone mixing** (all
averaged, center mic only, delay and sum, or beamformer), **Microphone leveling** (the automatic gain),
**Microphone noise reduction**, **Microphone echo cancellation** and the **Wake word threshold**. The
defaults are what worked best in my testing, but every room is different.
[Microphone settings](docs/setup.md#microphone-settings) says what each one does, its range and its
default.

If the device's own models don't hear your voice well, Home Assistant's wake word engine
(openWakeWord, say) can listen alongside it, or only check the wakes the device wasn't sure of:
[Wake word on Home Assistant](docs/setup.md#wake-word-on-home-assistant). **Keep wake clips** saves
what your room really says, so a model you train fits it:
[Wake word clips](docs/setup.md#wake-word-clips).

### Training a wake word of your own

For a word that isn't in the list, or one that hears your voice better, use
**[wakesmith](https://github.com/HuskerMinion/wakesmith)**, our wake word trainer. It trains microWakeWord models
(what TECHO5 runs) and openWakeWord models on your own computer, on an NVIDIA or Intel Arc GPU or the CPU alone, from a page in your browser. It mixes
synthetic speech with real voices: takes you record in the browser, your device's saved
[wake word clips](docs/setup.md#wake-word-clips), and Common Voice. Every model is scored on
recordings it never trained on, so you can compare runs before you pick a cutoff. Load the result on
the setup page like any other ([A wake word of your own](docs/setup.md#a-wake-word-of-your-own)),
and the setup page's wake word scores show how it does in your room.
[docs/training-wake-word.md](docs/training-wake-word.md) walks through it step by step, and the manual
way with microWakeWord's own tools for a language other than English.

On my Show 5 it hears me fine from across the room without raising my voice. With music playing I
have to raise my voice, and sometimes still need to tap the screen or a button to get it to hear me.

The standard Built-in microphone pipeline does not use Amazon's factory voice processing, so it's not
going to match Alexa at its best. An optional [External ASP interface](docs/external-asp.md) allows a
separately installed, compatible helper to process microphone audio instead. The standard installation
needs no such helper. The built-in processing has improved a lot over the releases though, and is still
getting better.

## Install

**New to this? Start with [Getting started](docs/getting-started.md)**: every step from a stock Echo
Show 5, Dot or Spot, with the unlock guides linked, what to check after each step, and notes for
Windows, Linux and macOS. Once it's in Home Assistant, **[Setting it up](docs/setup.md)** covers
photos, weather, cameras, music and the night settings, in order.

**Have an Echo Show 5 or a 1st gen Show 8? The short version is [Putting TECHO5 on an Echo Show](docs/show-quick-start.md)**:
four steps, from the unlock to Home Assistant.

You need a Show 5 **unlocked, with LineageOS 18.1 running or its zip at hand** (the installer can put it on
straight from TWRP, see [Getting started](docs/getting-started.md)) — 2nd gen with
[amonet-cronos](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-5-2nd-gen-2021-cronos.4772596/)
and [this ROM](https://xdaforums.com/t/rom-unofficial-11-cronos-lineageos-18-1-for-the-amazon-echo-show-5-2021.4772598/)
in its 2026-09-04 build (v0.4; the newer v0.5 is not supported yet), 1st gen with
[amonet-checkers](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-5-1st-gen-2019-checkers.4762900/)
and R0rt1z2's `checkers` build of the same LineageOS (v0.7) — a USB cable, a computer (Windows, Linux or macOS) with Python 3, `adb` and `fastboot`, and Home
Assistant. Each [release](https://github.com/HuskerMinion/techo5/releases/latest) carries everything
else: the boot image (with Bluetooth) and the root filesystem. Nothing is built.

```
git clone https://github.com/HuskerMinion/techo5
cd techo5
python3 tools/install-show.py
```

It finds the Show, asks what to call it and asks once before erasing anything (or takes
`--serial`, `--name` and `--force` from a script), downloads and checks the release, flashes the boot image, creates the slot store and installs over
the USB serial console, and prints where the Home Assistant key is kept. Later updates come from Home
Assistant. Every step by hand, and the fixes for what can go wrong: **[docs/install.md](docs/install.md)**.

> **Status:** in daily use on at least five 2nd gen Echo Show 5s, a 1st gen Show 5, two 1st gen
> Show 8s and two 2nd gen Show 8s, plus the Spot, the Dot 2nd gen and several Dot 5th gens, and working on an
> Echo 2nd gen, two Echo Dot 3rd gens, an Echo Input, an Echo Dot 4th gen, two Lenovo ThinkSmart Views and a
> Skylight Calendar 15. It's a hobby project, not a product: keep your backups, and expect rough edges.

**Echo Show 5 1st gen (2019, `checkers`)** installs with the same command: the installer sees which
generation it is talking to and takes that unit's boot image from the release. Everything works on it:
screen, touch, speaker, microphones, wake word, camera, the mute button and voice. One is in daily
use. The hardware notes
are in [techo5-checkers](https://github.com/HuskerMinion/techo5-checkers).

**Echo Show 8 1st gen (2019, `crown`)** installs with the same command as well. Its screen, touch,
speaker, four microphones, wake word, camera, lens cover and mute latch all work, and it takes slot
updates like the others. Two of them are in daily use. Two things worth knowing first: the model
number on the label tells the two Show 8 generations apart (C7H6N3 is the 1st gen, A8H3N2 the 2nd), where
a seller's listing, the serial number or the box may not, so go by the label when buying
second-hand. A unit installed before
v1.0.1 needs the new boot image so a quick tap to unmute no longer leaves the camera off
([updating the boot image](docs/install.md#updating-the-boot-image)).

**Echo Show 8 2nd gen (2021, `athena`)** installs differently. There's no LineageOS for it: after
the saiyaku-athena unlock, `tools/install-athena.py` puts TECHO5's own 64-bit mainline kernel and the
system on it from TWRP, backing up every partition first. Three of the screen panels Amazon used are
tested on that kernel; the installer checks yours, and others install with `--force-panel`. An opt-in
boot layer falls back to the other slot by itself if a new kernel doesn't start. Every step:
**[docs/install-athena.md](docs/install-athena.md)**. The story and the hardware:
[TECHO5 ATHENA](https://github.com/HuskerMinion/techo5-athena).

**Skylight Calendar 15 (150-CAL)** isn't an Echo and needs no unlock. On its stock firmware
(D156.V1.3) adb is open, and `tools/install-skylight.py` backs up the whole eMMC, then puts TECHO5's
own 64-bit mainline kernel and the system on it. The installer knows that one firmware and refuses any
other. It has been tried on one unit, and the way back in Loader mode hasn't been tried yet, so keep
the backup. Every step: **[docs/install-skylight.md](docs/install-skylight.md)**. The hardware:
[tools/linux/skylight](tools/linux/skylight/README.md).

## Under the hood

| Layer | What |
|---|---|
| Boot | Amazon's LK, unlocked with amonet; the LineageOS 4.9 kernel rebuilt with Bluetooth; a rescue initramfs that picks a slot. On the 2nd gen Show 8: saiyaku-athena and TECHO5's own Linux 6.18 kernel ([source](tools/linux/athena/kernel)), with an opt-in U-Boot boot layer that gives each slot its own kernel. On the Skylight Calendar 15: its stock U-Boot and TECHO5's own Linux 6.18 kernel ([source](tools/linux/skylight/kernel)). On the Lenovo ThinkSmart View: a signed lk2nd and TECHO5's own `msm8953-mainline` 7.1.3 kernel ([source](tools/linux/thinksmart/kernel)) |
| System | Alpine Linux armv7 in two root filesystem slots, read-only, with a trial-and-commit boot counter |
| Daemon | `echod`, one Go binary: audio, wake word, echo cancellation, screen renderer, touch, camera ISP, Bluetooth, updates |
| Home Assistant | The native ESPHome API: voice satellite, media player, camera, update entity, dozens of settings |

- [docs/overview.md](docs/overview.md): the one-page description of how it all fits.
- [docs/devices.md](docs/devices.md): master hardware, capability, and known-hazard matrix for every supported device.
- [docs/porting-plan.md](docs/porting-plan.md): how it was built, step by step, dead ends included.
- [docs/hardware.md](docs/hardware.md): the `cronos` hardware and the unlock path.
- [docs/camera-research.md](docs/camera-research.md): driving the camera's ISP from userspace.
- [docs/building.md](docs/building.md): building it yourself: where every input comes from
  (`tools/fetch-inputs.py`), and the daemon, kernel, boot image and root filesystem builds, for each OS.
- [tools/linux/README.md](tools/linux/README.md): the image tooling in detail.
- [docs/training-wake-word.md](docs/training-wake-word.md): training a wake word of your own with
  [wakesmith](https://github.com/HuskerMinion/wakesmith), or by hand in any language.
- [CONTRIBUTING.md](CONTRIBUTING.md): reporting problems, trying a build on your device, and pull requests.
- [Add-ons others have made](docs/external-asp.md#add-ons-others-have-made): extras made and kept by
  their authors, not by TECHO5, that run from userdata and outlast updates. Those in TECHO5's catalog are
  installed from the setup page ([Add-ons](docs/setup.md#add-ons)). Making one of your own:
  [running something at boot](docs/setup.md#running-something-of-your-own-at-boot), and
  [getting it listed](docs/setup.md#getting-an-add-on-listed).

## Sister projects

**[TECHO5 Dot](https://github.com/HuskerMinion/techo5-dot)** does the same for the Echo Dot 2nd
to 5th generation, the Echo 2nd generation and the Echo Input: Linux in place of Fire OS, every microphone,
Bluetooth speaker mode (not yet on the Dot 4th gen), signed updates. **[TECHO5 Spot](https://github.com/HuskerMinion/techo5-spot)** does it for the Echo Spot
(1st gen), on its round screen. All three run the same daemon source, built per device.
**[TECHO5 ATHENA](https://github.com/HuskerMinion/techo5-athena)** tells the story of the 2nd gen
Echo Show 8 port, which lives here in this repository.

## Community projects

Things people have built on or around TECHO5 and shared in
[Show and tell](https://github.com/HuskerMinion/techo5/discussions/categories/show-and-tell). They are
their authors' own projects, with their own licenses and support; add-ons are listed in the add-on
catalog on each device's setup page instead.

- [techo5-openhab](https://github.com/patrik-dev/techo5-openhab) (patrik-dev,
  [D1112](https://github.com/HuskerMinion/techo5/discussions/1112)): an Echo Show for openHAB instead of
  Home Assistant. It starts from rc.local and hands the Show back to TECHO5 if something goes wrong.
- [techo5-controller](https://github.com/gsotti/techo5-controller) (gsotti,
  [D1108](https://github.com/HuskerMinion/techo5/discussions/1108)): one dashboard for a whole fleet:
  settings set once for every device, a model or a group, drift detection, and an audit log.
- [mira-app](https://github.com/miraassist/mira-app) (miraassist,
  [D829](https://github.com/HuskerMinion/techo5/discussions/829)): an LLM voice agent behind TECHO5
  satellites, with its own wake word and a character per Echo.
- [Techo5-Deck-Menu](https://github.com/aptonline/Techo5-Deck-Menu) (aptonline,
  [D697](https://github.com/HuskerMinion/techo5/discussions/697)): a macOS menu bar app for
  [TECHO5 Deck](docs/deck.md).
- [WakeWordStudio_ha](https://github.com/Wadim-dev/WakeWordStudio_ha) (Wadim-dev,
  [D583](https://github.com/HuskerMinion/techo5/discussions/583)): a Home Assistant integration for
  training wake words to use on TECHO5.
- [house-ava](https://github.com/chaoticdopey/house-ava) (chaoticdopey,
  [D250](https://github.com/HuskerMinion/techo5/discussions/250)): an Alexa replacement that runs on
  TECHO5 without Home Assistant.

## Made possible by

TECHO5 exists because of these projects and the people behind them. The codename badges in the device
table are photos from Wikimedia Commons; who took each one, and its license, is in
[docs/images/badges/CREDITS.md](docs/images/badges/CREDITS.md).

**The path here**
- [EchoLocal](https://github.com/ygelfand/echolocal) (MIT, Yuri Gelfand): the daemon TECHO5 is built
  on (see [Built on EchoLocal](#built-on-echolocal)), and
  [go-esphome-device](https://github.com/ygelfand/go-esphome-device), the ESPHome device API it speaks.
- **amonet-cronos and kaeru** (k4y0z, [R0rt1z2](https://github.com/R0rt1z2)): the bootloader unlock
  and recovery that make any of this possible.
- **saiyaku-athena** ([R0rt1z2](https://github.com/R0rt1z2) with bengris32 and FieryFlames
  (jackmthws); thanks to nuno407 for the META mode idea): the unlock for the 2nd gen Echo Show 8,
  [on XDA](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-show-8-2nd-gen-2021-athena.4804958/).
- [u-boot-amazon-echo](https://github.com/nuno407/u-boot-amazon-echo) ([@nuno407](https://github.com/nuno407)):
  the A/B layer for U-Boot behind the 2nd gen Show 8's opt-in boot layer, and its installer support
  ([#340](https://github.com/HuskerMinion/techo5/pull/340)).
- The mainline Linux kernel, and everyone who brought the MT8183 into it for its Chromebooks: the
  2nd gen Show 8's kernel is built on their work.
- [vpavlin/mt8183-camera](https://github.com/vpavlin/mt8183-camera) (Václav Pavlín): cameras on MT8183
  Chromebooks with no ISP firmware, on BayLibre's and MediaTek's sensor interface and CAMSV drivers.
  The 2nd gen Show 8's camera runs on those drivers; its OV13855 register tables are Rockchip's.
- [@proffalken](https://github.com/proffalken): the
  [step-by-step install from Linux](https://gist.github.com/proffalken/377ae50146affe1886dddaaacb87926b)
  that [Getting started](docs/getting-started.md) and the cross-platform installers are based on.
- **LineageOS 18.1 for `cronos`** (unofficial, R0rt1z2), built on
  [Amazon's GPL kernel source](https://github.com/amazon-oss/android_kernel_amazon_mt8163): the
  kernel TECHO5 rebuilds and the vendor drivers it keeps. [TWRP](https://twrp.me/) stays as the way back.
- ShowAssist and the
  [View Assist Companion App](https://github.com/msp1974/ViewAssistCompanionApp) (Mark Parker): what
  ran the Show before TECHO5, and the first proof it could be a Home Assistant satellite.
- [jxlarrea/lineageos-echo-show-camera](https://github.com/jxlarrea/lineageos-echo-show-camera):
  the OV02B10 camera driver and sensor fixes, the privacy latch, and echo cancellation work on the
  Echo Show family.
- [bengris32/linux-mtk](https://github.com/bengris32/linux-mtk): the mainline MT8163 effort, a map of
  the hardware.
- The BQ Aquaris E10 GPL source release: MediaTek's ISP register map for this chip generation, which
  let the camera run from userspace.
- [@Empty2k12](https://github.com/Empty2k12): the first hardware findings from an Echo Show 5 1st gen
  (`checkers`), including the recipe that made its speaker play, in
  [pull request #2](https://github.com/HuskerMinion/techo5/pull/2).
- [@JonGilmore](https://github.com/JonGilmore): every 1st gen build tested on a real unit, two days of
  it. The microphones, the mute latch cutting their power, the camera and the spoken replies were all
  found or confirmed from what he reported.

**What runs on the device**
- [microWakeWord](https://github.com/kahrendt/microWakeWord) (Kevin Ahrendt), the
  [ESPHome wake word models](https://github.com/esphome/micro-wake-word-models), and
  [zserge/microwakeword](https://github.com/zserge/microwakeword) for Go.
- [Home Assistant](https://www.home-assistant.io/) and [ESPHome](https://esphome.io/): Assist, the
  native API, and the reason to build any of this.
- [Music Assistant](https://www.music-assistant.io/) and [Sendspin](https://github.com/Sendspin/sendspin-go).
- [Radio Browser](https://www.radio-browser.info/), through Home Assistant's integration or
  directly, for stations near home.
- The rain map and weather alerts: the U.S. [National Weather Service](https://www.weather.gov/) for
  the radar and the [alerts](https://www.weather.gov/documentation/services-web-api) (public domain),
  with the radar's map tiles from the [Iowa Environmental Mesonet](https://mesonet.agron.iastate.edu/)
  at Iowa State University; [RainViewer](https://www.rainviewer.com/api.html) for the radar outside the
  U.S.; NASA's [GIBS](https://www.earthdata.nasa.gov/engage/open-data-services-software/earthdata-developer-portal/gibs-api)
  for the Blue Marble map and NOAA's GOES satellites' clouds;
  [GeoNames](https://www.geonames.org/) (CC BY 4.0) for the town names; and
  [MeteoAlarm](https://meteoalarm.org) (EUMETNET, terms equivalent to CC BY 4.0) for the alerts in
  Europe and the outlines of its warning regions.
- [Alpine Linux](https://alpinelinux.org/), BusyBox, Dropbear, wpa_supplicant, [BlueZ](https://www.bluez.org/),
  [bluez-alsa](https://github.com/arkq/bluez-alsa) (arkq), and
  [webrtc-audio-processing](https://gitlab.freedesktop.org/pulseaudio/webrtc-audio-processing).
- Go libraries: go-mp3 (Hajime Hoshi), godbus, gorilla/websocket, zeroconf, mewkiz/flac, pion/opus,
  cobra, viper, protobuf and the Go fonts; for calls, [diago](https://github.com/emiago/diago) and
  [sipgo](https://github.com/emiago/sipgo) (Emir Aganovic), [Pion](https://github.com/pion) SRTP and
  RTP, and zaf/g711.

See [NOTICE](NOTICE) for licenses of code carried in this repository.

<details>
<summary>The older route: the daemon beside LineageOS (Windows, PowerShell)</summary>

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

</details>

## License

MIT. See [LICENSE](LICENSE) and [NOTICE](NOTICE).

TECHO5 isn't affiliated with Amazon. Echo and Alexa are trademarks of Amazon.com, Inc.
