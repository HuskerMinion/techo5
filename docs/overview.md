# TECHO5 in one page

What the device does, how it is built, and where to look. The porting plan is the history; this
is the state.

## What a TECHO5 is

An Amazon Echo (the Show 5 and Show 8, both generations, the Spot, the Dot 2nd to 5th gen, the Echo 2nd
gen and the Echo Input), a Lenovo ThinkSmart View, a Lenovo Smart Display 8, a 1st gen Lenovo Smart Clock or a
Skylight Calendar 15
running our own Linux image
instead of the vendor's system, or an Android tablet or Meta Portal running the same daemon inside an
app (TECHO5 Panel). One Go daemon, `echod`, does everything the device does; it is built per device
family (the Spot, the Dots and the Panel have build tags of their own, see [devices.md](devices.md)), and
the boot image, kernel and root filesystem differ per device. This page describes the Show 5 (MediaTek MT8163, "cronos"), the one the
project started on:

- **Voice satellite for Home Assistant** over the ESPHome API: local wake word (microWakeWord on
  the CPU), streaming to Home Assistant's pipeline, spoken replies, echo cancellation so the
  wake word works over music. It sounds like Home Assistant's own voice satellites: their recorded
  sounds for a wake word, muting and a finished timer are the defaults, and TECHO5's own notes are a
  choice (the Wake sound setting, and Home Assistant sounds under Sound & Voice). With echo
  cancellation on, the microphones stay open while the wake sound plays, so a request can follow the
  wake word in one breath. The sounds a request makes can be your own recordings, **Voice volume** and
  **Call volume** sit a few steps above or below the music volume, and spoken replies can play on any
  Home Assistant media player.
- **Screen**: clock and weather, the conversation as it happens, a now-playing page with song and
  artwork, a forecast page and a rain radar map, live views of Home Assistant cameras — the camera's own sound plays over the music, with a Mute
  control on the view — and of the Show's own camera, and
  a swipe-down settings screen with its categories down the left (Display, Sound, Alarms,
  Connections, Privacy, General) and each one's settings on a card beside them, a drawer in from the
  right edge with Cameras and Radio (and, once lists are chosen, a To-do tab with Home Assistant's to-do and
  shopping lists, on the Show, the Skylight and the Panel), and Wi-Fi setup with an on-screen keyboard. A new device walks
  through first run once: language and clock, Wi-Fi, time zone, name and room, Home Assistant, updates and a
  sound check.

  What each touch and swipe on a Show's clock does:

  ![Touch map of the clock](images/touch-map.svg)

- **Cast from a phone**: an Android phone sends a video, or its screen and sound, straight to the Show
  (the TECHO5 Cast app: share from YouTube or any video app). Off until turned on (Settings, Connections);
  paired by scanning a QR code the Show draws; the Show asks to Accept a phone before it casts; encrypted
  (Noise) on port 8940 with no server in between. See [cast.md](cast.md).

- **Timers and alarms**: voice timers from Home Assistant count down under the clock; alarms are set
  on the settings screen (Alarms) or with the `alarm_set` action, or followed from Home Assistant `input_datetime`
  helpers (`alarms_follow`), and ring from the device's own clock even when Home Assistant is down.
  A ringing timer or alarm takes the whole screen, lights a dark one, and offers Stop and Snooze
  (9 minutes unless changed); the alarm sound (Home Assistant, Beeps, Chimes, Bells, Gentle, Pulse or a recording of your own), whether it
  starts quiet and gets louder, the snooze length, and how long an alarm rings before it stops by itself (15 minutes, 5 to 60) are set on the Alarms card or in Home Assistant; the stop word, the action button and Home Assistant's Stop/Snooze buttons work too.
  Home Assistant can see one ringing: `binary_sensor.sounding` is on while any ring is active (including one a button silenced and not yet answered), `alarm_sounding` and `timer_sounding` say which kind, and the `sounding_what` text sensor names them (`alarm "Wake up", timer "Pasta"`). They are on every device.
- **Echo Wall Clock**: the original wall clock's LED ring shows this device's running timers, the
  soonest as a filled run from twelve and every other one as a bright segment at its minute; a
  timer that ends pulses the ring. Off until paired from the setup page's Network tab or Home
  Assistant. The timers come from the device itself, not Home Assistant, so they keep counting
  while it is away. Tested on the Show 8 (1st gen, crown) and the Echo Dot 2nd gen; it should work on the other boards
  whose Bluetooth is the daemon's (checkers, cronos, athena, the Spot, the Echo 2nd gen, the Dot 3rd gen and the
  Echo Input), and not on the Panel, whose Bluetooth is Android's.
- **Weather**: a new device shows Home Assistant's own forecast (`weather.forecast_home`), or, when
  Home Assistant has none, the first weather entity it lists; any other
  weather entity is chosen on the settings screen (General, Weather), with the "Weather source"
  select, or with the `home_weather` action, and stays chosen. The forecast page (after a weather
  question, or Show beside Weather) has a Radar button: the rain map centered on Home Assistant's home
  zone, the last hour as a loop, over NASA's Blue Marble with a GOES satellite's clouds and the towns
  named. The radar comes from the National Weather Service in the lower 48 and RainViewer anywhere
  else; the "Radar source" setting (settings screen, or the `radar_source` select) can pick either
  always. "Show the radar" asks for it directly. On a Show, Home Assistant's `weather_show` and
  `radar_show` actions open the forecast and the rain map, for a dashboard button or an automation.
- **Weather alerts** (U.S. and Europe): the official alerts in force at home put a badge on the
  clock (a pill on the Spot) and pills over the rain map; a tap opens the alert's whole text, swiped
  sideways to the next. On a Show, while none at home is orange or red (Severe or Extreme), the
  alert's page has **Mark as read**: the clock's badge stays off until the alerts at home change (a
  new one, a higher level or another event) or end, and the rain map still shows them. It is kept
  until a restart. Home Assistant's country picks where they come from. In the U.S. they are
  the National Weather Service's, with their storm polygons and counties outlined on the map. In a
  country MeteoAlarm covers they are [MeteoAlarm](https://meteoalarm.org)'s, the national weather
  services' own warnings, yellow, orange or red, in the words the service issued them in: in the
  screen's language where the service issues that language, else in English. Home's MeteoAlarm
  regions are found from its location: the regions it lies in, and the coastal waters off it. They
  come from MeteoAlarm's own region file, some 30 MB, downloaded when home is first looked up and
  again only when MeteoAlarm publishes a new one (asked once a month); only the regions near home
  are kept on the device. The U.K., Switzerland, Sweden, Norway, Estonia, Ukraine and Israel send
  each warning with its own outline instead, which is matched against home's location. Every 10
  minutes while the screen is drawing (the longest MeteoAlarm's
  [terms](https://meteoalarm.org/en/live/page/terms-and-conditions) let what is shown lag behind
  meteoalarm.org), the feed is asked whether it changed, and read again (a few megabytes for a big
  country) only when it did, or after an hour. With no country set in Home Assistant, MeteoAlarm is
  still used for a home in one of its regions, but **a home in a country whose warnings come as
  outlines (the U.K., Switzerland, Sweden, Norway, Estonia, Luxembourg, Ukraine, Andorra, Israel)
  gets no alerts without Home Assistant's country**, since the source follows the country. On unless
  turned off ("Weather alerts" on the settings screen, or the `weather_alerts` switch). They are a
  convenience, not an alert device: they make no sound, and a device that is off, offline or dark at
  night can miss one. For warnings that must wake you, keep a weather radio or your phone's
  emergency alerts. MeteoAlarm's terms ask redistributors to say: time delays between this device
  and the www.meteoalarm.org website are possible. For the most up-to-date awareness information as
  published by the participating National Meteorological and Hydrological Services, please refer to
  www.meteoalarm.org.
- **Radio**: the drawer's Radio side lists the stations, with a choice of list at the top. Favorites are the stations wired with
  `home_radio` (Home Assistant `input_select` lists played through a script). With a Home Assistant
  token, Local stations (within 100 km of home) and Popular worldwide come from Home Assistant's
  Radio Browser integration and play through `media_player.play_media` on the device's own player,
  with no setup. Stations play on the device's own speaker or on Bluetooth earbuds; song, artist and
  cover come from iHeartRadio or TuneIn behind the page, and for the BBC's own networks from the BBC.
- **Camera**: the front camera as a Home Assistant camera entity (plus JPEG and MJPEG over HTTP
  when switched on). Auto-exposure meters a center-weighted zone grid, so a window behind somebody
  no longer sets it, and the tone curve finds black and lifts the middle of a backlit frame. Off
  unless something is looking, and off while the mute button is engaged.
- **Baby monitor**: a private link plays the room's sound live in a phone's browser, on devices with
  microphones. Off until you turn it on in Privacy & Security; the screen (or the Dot's light ring)
  shows when someone is listening, and the mute switch stops it. See
  [setup.md](setup.md#the-baby-monitor).
- **Phone calls** through a SIP provider (TLS and SRTP): placed from Home Assistant (`phone_call`) or
  by voice through an automation, answered on the call page, device to device calls, an
  `esphome.techo5_phone` event per step. Off until `phone_account` signs the device in. See
  [phone.md](phone.md).
- **Bluetooth audio** to earbuds or a speaker, and from a phone on the Show, the Spot and the Dot; a
  Bluetooth proxy for Home Assistant, off by default: scanning, and on the Show and the Spot active
  connections too (through BlueZ) behind a switch of their own, also off by default, so integrations
  that control a BLE device can reach it.
- **Security**: nothing is open to the network by default except Home Assistant's encrypted link
  and the Sendspin player. SSH (keys only), the camera page and the screen page each have a switch
  on the settings screen (Privacy) and in Home Assistant, all off on a new device. SSH keys come only from Home
  Assistant (`ssh_keys` action) or an installer's `--ssh-key`, and live on userdata; the image carries none.
- **Time zone**: taken from Home Assistant on each connection (the POSIX rule it sends ESPHome devices)
  and kept on userdata, so the images carry none and a unit keeps its zone while Home Assistant is
  away; a new unit is on UTC until its first connection. A zone chosen on the device (Settings,
  General, Time zone) holds over Home Assistant's until Follow Home Assistant is chosen again; the Common
  zones work even on an early image with no zone database.
- **Clock**: set from time servers on the internet (NTP). A time server on your own network, like a
  router's, can be set on the setup page (Network, Time server) and is asked first. A device that
  reaches no time server at all takes Home Assistant's time when it connects; once NTP has set the
  clock, Home Assistant's time doesn't change it. On a Dot, a new time server is asked from its next
  restart.
- **Updates**: two root filesystem slots with a trial and automatic fallback; a release that
  carries a rootfs tarball installs over the air from Home Assistant's update entity.

## How it is built

| Layer | What | Where |
|---|---|---|
| Bootloader | Amazon's LK, unlocked with the amonet/kaeru chain; our logo goes into kaeru's copy of LK in `expdb`, never the stock `lk` | `tools/linux/patch-lk-logo.py`, `docs/hardware.md` |
| Kernel | LineageOS cronos 4.9 rebuilt with Bluetooth and MODVERSIONS, vendor Wi-Fi/BT modules | `tools/linux/build-kernel.sh`, `patch-dtb.py`, `build-image.sh` |
| Mainline kernel | The Show 8 2nd gen (athena) and the Skylight run TECHO5's own 64-bit mainline kernel instead of a vendor one | `tools/linux/athena/kernel`, `tools/linux/skylight/kernel` |
| Root filesystem | Alpine armv7 plus our overlay, built on Linux (in WSL on Windows), two slots in the store on the `system` partition | `tools/linux/mkrootfs.sh`, `wsl-build.sh`, `deploy-rootfs.sh`, `rootfs/` overlay, `slotctl` |
| Daemon | Go, one binary, features as components registered at init | `echod/` |
| Audio | ALSA directly on the vendor PCM devices; MAX98396 amplifier controls; echo canceller in `hardware/mic` | `echod/internal/hardware/{speaker,mic}` |
| Screen | Framebuffer, our own renderer, touch from the input device | `echod/internal/hardware/{screen,touch}`, `feature/display` |
| Camera | Sensor interface, CSI-2 receiver, ISP timing generator and DMA programmed from userspace through the ISP driver's register windows | `echod/internal/hardware/camera`, `docs/camera-research.md` |
| Bluetooth | Vendor `/dev/stpbt` bridged to `/dev/vhci` by `btbridge`; BlueZ and bluez-alsa | `echod/cmd/internal/btbridge` (`echod/cmd/btbridge` on its own; in the Echo Dots, a hard link to echod through `echod/cmd/internal/multicall`), `echod/internal/lib/{bluez,bluealsa}`, `feature/btaudio` |
| Home Assistant | ESPHome device API (go-esphome-device), state subscription, device actions, REST with a long-lived token for weather and camera proxies | `feature/api`, `feature/hastate`, `feature/home`, `lib/hass` |
| Updates | Manifest with binaries and a rootfs; slot devices install through `slotctl` | `echod/internal/update`, `tools/release.ps1`, `echod/cmd/mkmanifest` |

The normal microphone path uses TECHO5's built-in processing. An optional
[External microphone ASP interface](external-asp.md) allows a separately installed, compatible helper to
process native capture PCM before the downstream mono stream is selected. The standard configuration
needs no external helper.

## Working on it

- **Build the daemon**: `GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build ./cmd/echod` in
  `echod/`. `-tags spot` builds the Echo Spot's, and `-tags dot` the Echo Dot 2nd gen's and the Echo 2nd gen's; the other
  Dots add tags of their own ([devices.md](devices.md)).
- **Get in**: send your public key with the `esphome.<device>_ssh_keys` action and turn on the
  SSH switch (Home Assistant, or Privacy on the settings screen). Switching it off stops the listener; open
  sessions stay.
- **Try a build on the bench**: copy the binary over SSH to `/run/echod-test`, bind it over `/usr/local/bin/techo5`
  (`mount --bind /run/echod-test /usr/local/bin/techo5`) and kill the running daemon; the supervisor
  restarts it, and the next reboot brings the release back. `deploy-rootfs.sh`
  is the real path: it builds a rootfs and installs it into the spare slot, on trial.
- **See the screen from the PC**: turn on Screen web access, then `http://<device>:8181/screen.png` with `?sheet=<category>`
  (or `cameras`/`radio` for the drawer), `?list=<row>` for a row's list of choices, `?theme=<name>`, `?radio=<station>`, `?wifi=list|keyboard` to put pages up first.
  The plain screenshot needs the key the setup page shows (`?key=`, under Privacy, Screen page); the options that put those pages up change what the
  device is doing, so they need a browser the setup page has let in — open the setup page in the same
  browser and press the button on the device first, or they answer 403.
- **Logs**: `/data/techo5-linux/techo5.log` on the device (`echod.log` on the Dot); `dmesg` for the
  kernel.
- **Slots**: `slotctl status`, `slotctl install <tar.gz>`, `slotctl switch <a|b>`; a trial slot
  commits after five minutes of a healthy daemon.
- **Release**: GitHub Actions builds the daemon from the release tag, and `tools/release.ps1` signs the manifest for
  those binaries and publishes the release Home Assistant will offer. The switches it needs, and the order of the steps, are in the Releases
  section of [building.md](building.md#releases-maintainer).

## Known gaps

- The Bluetooth proxy on the Show and the Spot has no beacon: BlueZ owns the controller. Its active
  connections have no cache clearing, and on the Dot 2nd and 3rd gen, the Echo 2nd gen and the Echo Input the
  proxy only scans. It stays off by
  default until it has run a while.
- The screen page has no login, and the camera pages take the stream's Digest login (or a browser
  the setup page has let in). Both are for a trusted network, and off until switched on. The rescue environment (boot image) of a release accepts only SSH keys already on userdata; one built without
  `--no-key` still trusts the key built into it.
- Song metadata rests on three services' undocumented endpoints (iHeartRadio, TuneIn and the BBC); when one changes shape the page
  falls back to the station logo.
- Exposure knows the middle of the frame, not faces: somebody off to one side of a window is still
  metered as the edge.
- Camera stills can show a faint horizontal seam near the top edge; not yet investigated.
- The Wi-Fi keyboard offers letters, digits and common symbols; no other alphabets.
