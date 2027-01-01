# TECHO5 Panel: Android tablets and the Meta Portal

TECHO5 Panel turns an Android tablet or a Meta Portal into a TECHO5 device. It's an ordinary
Android app with this repo's daemon inside, so no unlock and no root. Home Assistant adds it the way
it adds an Echo running TECHO5 (the ESPHome API), and it has the same wake words, screens, timers,
alarms, intercom and announcements as the Echo Shows.

The app, its install guide and its releases are in
[HuskerMinion/techo5-panel](https://github.com/HuskerMinion/techo5-panel). Start there.

Tested on:

| Device | Android |
|---|---|
| Amazon Fire HD 8 (10th gen) | Fire OS 7 |
| Samsung Galaxy Tab S6 Lite | Android 14 |
| Samsung Galaxy Tab A7, reported in [techo5-panel#20](https://github.com/HuskerMinion/techo5-panel/issues/20) | Android 12 |
| Samsung Galaxy Tab S4, reported in [techo5-panel#21](https://github.com/HuskerMinion/techo5-panel/issues/21) | Android 10 |
| Meta Portal (2nd gen) | Android 10 |
| Moderness MB1001 (Allwinner A133), reported in Discussion #837 | Android 13 Go |
| Amazon Echo Show 5 (1st gen) on its own Fire OS, reported in #865 | Fire OS 6 (Android 7.1) |

Other ARM tablets with Android 7.1 or later may work. They haven't been tried yet, so please say how
it goes in an issue on the app's repo.

## What's different from an Echo

The daemon is the same one, built with one more device type, so a fix lands on every device. What
Android does for the app instead:

- **Microphone and speaker.** The app records and plays through Android and passes the sound to the
  daemon over local sockets. Echo cancellation runs in the daemon, against what it played.
- **Volume.** The tablet's own volume: the daemon's volume steps set Android's media volume, so the
  tablet's buttons, its slider and Home Assistant all move the same level. Mute stays in the daemon,
  so Android's volume never goes to zero, and an alarm, a timer or a ring raises Android's volume to
  its own level while it sounds and puts it back after. A muted or quiet panel still rings.
- **Screen and touch.** The daemon draws its own screens and the app shows them, scaled to the
  tablet.
- **Updates.** The app updates itself, daemon and all, from its own releases. There's no Stable or Dev
  channel and no A/B slots on a panel. The update card in Home Assistant shows the app's version.
  Checking only looks; Install asks the app to install. With **Install updates automatically** on,
  it installs by itself in the same night hours as an Echo (2 to 5 am), when nothing is playing.
- **The tablet's own settings.** The panel is the tablet's home screen, so Android's own Settings
  (Wi-Fi, display, apps) can be hard to reach. **Settings → General → Android settings → Open** opens
  them over the panel; press Home or Back to come back. The row is behind the settings lock when it's
  on, and shows only with an app new enough to open them.
- **The tablet's other apps.** For the same reason, **Settings → General → Apps → Open** lists the
  apps the tablet's launcher would show; pick one and it opens over the panel, until Home or Back.
  Nothing is saved, and the row is behind the settings lock too. With **Tap on the clock** set to
  *Apps*, a tap on the clock opens the same list over the clock; a tap outside it puts it away.
- **Android camera.** Where Android exposes a front camera, Home Assistant gets a camera entity and
  a **Camera streaming** switch without a permission prompt at app start. Turning the switch on asks
  for camera access on the panel screen; turning it off ends capture and discards the cached still.
  Everything that watches the room through the camera needs **Camera streaming** on as well: the
  **Motion** and **Person** sensors, and the screen coming on when somebody comes near. With it off
  they see nothing, and the log says so once.
  With a camera login and the switch on, it serves RTP/JPEG over RTSP on port 8554. The app selects
  1280×720 preview where advertised, falling back to 640×480, and sends Android's JPEG without decoding and
  re-encoding it in the daemon. A separate full-size still request uses the camera's largest
  advertised picture mode. Home Assistant stills are cached in memory for one minute to avoid
  repeatedly pausing video preview. On a JBL Link View running Android Things 8.1, RTSP delivered
  1280×720 at about 14.5 fps and stills were 2592×1944; a fresh still caused a longest measured
  video-frame gap of 0.38 seconds. Other devices need testing. RTP/JPEG's 2040-pixel dimension
  limit applies to live video, not to the full-size stills.
- **Bluetooth LE proxy.** Android forwards nearby advertisements through the existing Bluetooth
  proxy, which is off by default: turn on **Bluetooth proxy** to forward them. The app requests
  location/nearby-device permission once that proxy is on and the app is in front. A separate **Bluetooth proxy connections** switch is off by
  default and requires an API encryption key. It lends one active GATT connection through Android;
  the shared proxy manager owns requests, retries and cleanup. Service discovery, characteristic
  and descriptor reads/writes, and notifications use real ATT handles, including when Home
  Assistant caches services. Pairing and cache clearing are not advertised. Android 8.1 descriptor
  handles require a framework accessor; if unavailable, the connection is refused. Devices with
  random Bluetooth addresses may not connect on Android 8.1. Bluetooth audio pairing stays in Android.
- **What it leaves out.** No LED ring or button events: the app passes on no keys, so the four button
  event entities aren't there. No Bluetooth audio, speaker or phone support from TECHO5
  (pair those in Android). No live camera video from Home Assistant or camera sound (other cameras
  show Home Assistant snapshots). Videos sent to it play in the app's own player, in app releases after
  0.1.486136 (#848), not the Echos' decoder. No AirPlay
  or Spotify Connect, no remote adb, and no firewall of its own. A call to a SIP account rings only
  when it comes from the provider.
- **`.local` names.** A Show looks up a name like `homeassistant.local` itself. A panel leaves
  names to Android, so a `.local` address works only where Android itself resolves it, which older
  versions don't. Home Assistant's IP address always works.
- **Microphone mute.** Home Assistant and the screen can apply a software cut to what the app records.
  A physical microphone switch may also silence Android capture without posting a switch event. The
  panel reports that flat capture as muted after three seconds, but does not save it as a software
  preference. Android still shows the microphone in use.
- **Microphone silenced.** Android can take the microphone away from an app (its privacy switch,
  another app). When the app has heard nothing but silence for 20 seconds, Home Assistant shows a
  Microphone silenced problem, which clears as soon as there's sound again. Home Assistant's mute
  switch is a separate software cut, which cannot override a physical cut.
- **Allwinner background restriction.** Some Allwinner tablets (A133, A523 and similar) ship a vendor
  background manager (`awbms`) that blocks the panel service on first launch, leaving nothing listening
  on port `6053`. Expand Android's restriction notification for TECHO5 Panel, tap **Remove restriction**,
  then force-stop and reopen the app.

## Portrait

A tablet can stand upright, in app releases after 0.1.495965. There's no setting: the way the tablet
stands decides.

- **Turning it.** Stand the tablet upright the other way and leave it for about 3 seconds. The screen
  turns with it, and the panel remembers the choice through restarts. A tablet lying flat, one held
  halfway between the two ways, one picked up and put down again within the 3 seconds and one with no
  tilt sensor stay as they were. The tilt is watched only while the panel is on the screen. A new
  install, and every install from before, is in landscape until the tablet is turned.
- **The dashboard fills the screen.** A *Streamed* dashboard
  ([dashboards.md](dashboards.md)) is drawn on the whole tall screen, and Home Assistant lays it out
  for that width, with fewer columns. Its handle, the volume bar, the "microphone off" pill, the
  drawer and the texts for a dashboard that is connecting or lost show over it. After a turn dashcast
  loads the dashboard anew for the new shape, so a heavy one takes a while to appear the first time.
  Dashboards drawn on the device and Tessera ones stay in the band.
- **Every other screen is in a band.** The clock, a voice turn, a ringing alarm, a call, music and the
  settings are drawn as they are in landscape, on a band across the middle that is as wide as the
  screen, with the skin's background color above and below. A screen that is dark on purpose keeps
  black around it: the startup picture, the red night clock and a screen that is off. Text in the
  band is smaller than it is in landscape.
- **Something over the dashboard.** A voice turn, a ring, a card, a call's bar, an announcement, the
  update's dialog or the apps list puts the dashboard aside and shows in the band, and the tall
  dashboard comes back when it has gone. The keyboard for a field tapped in the dashboard is in the
  band too.
- **Touch.** The two bands work like the bezel around an Echo's screen. A finger that comes down in a
  band and moves onto the page is a swipe from the page's edge, so the swipes in from the top and the
  bottom still work. A tap that stays in a band does nothing, except wake a dark screen. During a turn
  the screen is black for a moment, and touch comes back about a second after it.

## The panel build

For building the APK yourself, the app repo's
[docs/building.md](https://github.com/HuskerMinion/techo5-panel/blob/main/docs/building.md) has the
steps. It builds the daemon from a checkout of this repo. What that build is:

- **The `panel` Go build tag**, the Show's build with the hardware swapped out
  (`echod/internal/layout/device_panel.go` and the `_panel.go` files beside the Echos' ones).
- **GOOS=android, with the Android NDK's clang**, for `arm64` and for `arm` (GOARM=7), at API 25.
  A plain linux build does not work inside an app: Android's seccomp filter kills it the first time
  it starts a process (Go probes `pidfd_open`), and only GOOS=android steps around that.
- **Inside the APK** as `lib/arm64-v8a/libechod.so` and `lib/armeabi-v7a/libechod.so`, with the
  version stamped through `layout.Version`.
- **The app's sockets.** The daemon dials abstract sockets the app serves: `@techo5.mic`,
  `@techo5.spk`, `@techo5.screen`, `@techo5.ctl`, `@techo5.cam`, `@techo5.still`, `@techo5.ble` and `@techo5.gatt`. Both sides check the other runs as the app's own
  user id, so a socket another app took first is refused.
- **Files from the app.** Android hides the network interfaces from apps, so the app writes them to
  `files/net`; the wake word models come in the APK and go to `files/models`.
- **`panel_debug`** adds the debug tools for a debug APK only (an echo path recorder for measuring).
  Never in a release.

Its tests run on a PC like the Echos' (`go test -tags panel ./...`, GOOS=linux). A `panel-vX.Y.Z`
tag has CI build and attest both libraries, like the Echos' binaries, and an app release carries
those two as they are.
