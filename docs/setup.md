# Setting it up

What to set up once TECHO5 is installed and the device is in Home Assistant, in the order that
works. [Getting started](getting-started.md) gets you to that point. Everything here can be changed
later, and most of it is optional.

Photos, weather, cameras, the screen and the settings lock are for devices with a screen: the Show
and the Spot. On a Dot, steps 1, 5, 7, 10, 11 and 13 apply, and so does **Wi-Fi quiet hours**, under [Night](#night).
The Echo Dots with a clock also have their clock display ([4th gen](#the-clock-on-an-echo-dot-4th-gen-with-clock),
[5th gen](#the-clock-on-an-echo-dot-5th-gen-with-clock)).

In the examples the device is named `office`. Use your own device's name: the actions are
`esphome.<node>_...` and the entities `switch.<node>_...` and so on.

The setup page, the camera stream and its ONVIF login, and a go2rtc server's login all cross your
network over plain HTTP or RTSP, as most home devices' do: they are made for a home network you
trust. Somebody on it who records a login can try passwords against it, so give each a long password
you use nowhere else.

If you filter outbound traffic, [What a TECHO5 device contacts on the internet](network.md) lists the
hosts each feature uses and which can be turned off.

## First run

The first time a TECHO5 device starts, it walks whoever plugged it in through seven steps: **Language
and clock**, **Wi-Fi**, **Time zone**, **Name and room**, **Home Assistant**, **Updates** and a **Sound
check** (a device with no screen has no **Language and clock**). A step that is
already done, such as Wi-Fi set by the installer, just shows what is set, with Next. Each step is kept
as it is finished, so a restart picks up where it stopped, and finishing it on any face (the screen or
the setup page) finishes it everywhere. Every step after the first has **Back**, to the step before:
going back undoes nothing (the network stays joined, Home Assistant keeps the device), the step just
shows what is set, with Next.

- **On a Show** (and the Skylight Calendar), the screen shows a card a step, starting and ending with
  the welcome card. Back is the **‹** key beside a step's title.
- **On a Spot**, the round screen shows the same steps, with the buttons stacked and **Back** at the
  top. What needs typing
  (another network, a name, a zone not in the clock's list) is done on a phone: **On a phone** opens
  the setup page, and the Spot asks for the tap that lets the phone in.
- **On a TECHO5 Panel**, the screen shows the same cards without **Wi-Fi** and **Updates**: the
  tablet's own settings join the network, and the app updates itself.
- **On a Dot, an Echo 2nd gen or a Dot 3rd gen**, there is no screen, so first run is on the
  [setup page](#the-setup-page). While it is still to do and nothing is connected, the light ring
  breathes **orange**, and a short press of the action button opens the setup page (as holding it does
  at any time). The page opens on first run, a form a step. Any device's setup page does the same
  while first run is still to do; **All settings** at its foot goes past it.

The steps:

- **Language and clock:** the screen's language, each written in its own words, and a 12- or 24-hour
  clock. The rest of first run switches to the language chosen at once, and choosing one picks the
  clock it usually goes with (12 hours for English, 24 for the others), which can be changed right
  there. It shows what is set now, so Next is one tap when that is right. Both can be changed in
  Settings later.
- **Name and room:** the room goes to Home Assistant as the device's suggested area, so it lands in
  that room when it is added. Once Home Assistant has the device, rooms are changed there. Renaming
  restarts the device's software, and first run comes back on the same step. The name also goes to
  your router as the device's network name (its DHCP hostname), so the router's list of devices, and
  its DNS if the router adds names there, shows it: lower case, with anything but letters a-z and
  digits made a dash, so a device named Anna's room shows as anna-s-room. A device with no name yet
  shows as techo5. A renamed device keeps telling the router its old name until it restarts or joins its Wi-Fi again: renaming restarts only the device's software, not the network client that sends the name.
- **Home Assistant:** **Add it** lets Home Assistant add the device with nothing typed, for 15
  minutes (Home Assistant 2026.9 or later). It sets a new encryption key, so the one the installer
  printed stops working. **Type the key** shows the address, port and key, with a QR code to scan
  it from a phone. **On its own** skips Home Assistant: alarms, timers, the radio and the clock work
  without it. A device installed for someone else has no key at all, so any Home Assistant can add it
  with nothing typed until one does. Home Assistant sends the key unencrypted, so add a device on a
  network you trust.
- **Updates:** turns **Install updates automatically** on, or leaves it off. An update that is
  waiting installs that night, between 2 and 5 AM, and nothing installs by itself until first run is
  finished.

A device that was already set up before first run came in never shows it: a Show whose welcome card
was put away, or any device Home Assistant has had.

## Giving a device to someone else

Install it with the installer's `--for-someone-else`: no Wi-Fi, no Home Assistant key and no name go
on it, and it starts in first run from the beginning, whatever it was before: its first start clears
everything an earlier owner left, as a reset does (the list below). A Show or a Spot with no
Wi-Fi goes past the welcome card to **Language and clock**, then **Wi-Fi**; a Panel has no Wi-Fi step, since
its tablet joins the network itself. A Dot or an Echo 2nd
gen with no Wi-Fi gets its network over Bluetooth with Improv
([Another Wi-Fi on an Echo Dot](#another-wi-fi-on-an-echo-dot)): its ring breathes orange while it
waits and pulses teal once it offers Improv, 45 seconds after it starts. Press any of its buttons
then, and send it the network.

To pass on a device that is already set up, use **Reset for someone else**: on the setup page under
**System**, on a screen under **Settings → General** (tap it twice), from Home Assistant with the
`reset_for_someone_else` action (`confirm: reset`), or on a Dot or an Echo 2nd gen by holding the
action button and volume down together for 10 seconds (the ring turns orange). Holding them also
does what each does alone on the way: the setup page opens, Bluetooth pairing starts and the volume
goes down. The device then restarts into first run. A reset clears:

- every Wi-Fi network it knows, so it leaves the network at once
- its name (it is named from its MAC address again) and its room
- Home Assistant's encryption key (none, so the next Home Assistant can add it with nothing typed),
  the device's access to Home Assistant (address and token), and realtime voice's key
- every setting, back to how a new install has it: alarms, timers, the house word, the radio
  stations, the dashboard, calendars, Music Assistant, the assistant's servers and keys, the theme,
  and automatic updates (off)
- the SIP account and the phone book
- the slideshow's photos, sounds and fonts of its own, wake word recordings and clips
- SSH keys, Tailscale's login and what the built-in NetBird left, Spotify's login
- the Tessera dashboard's layout, the time server, the time zone chosen on the device, and the
  certificate authority of your own
- crash reports and logs, which can hold names and addresses

It keeps the wake word models, the device's own MAC address and serial, and what the hardware has
measured of itself. It cannot be undone.

Your Home Assistant's entry for the device would only fail afterward, since the key it holds is gone.
A device that was given access to your Home Assistant with an administrator's token deletes its own
ESPHome entry there first. Otherwise, delete it from **Settings → Devices & services → ESPHome**.

## The setup page

Many steps here mention the setup page. It's the device's own web page, at
`http://<device address>:8181/setup` in a browser on the same network. It's off until you open it:
turn on the device's **Setup page** switch in Home Assistant, open it from the device's settings
screen, or on a Dot hold the action button. (On a device that is on Tailscale or NetBird you can keep it off the home
network with **Network → Setup page over VPN only**; see
[Tailscale](tailscale.md#setup-page-over-vpn-only).) It turns itself off again after seven minutes with nothing
asked of it, or an hour after it opened. To let a browser in, choose **Ask to be let in** on the page,
then answer at the device within three minutes: tap **Allow** on a device with a screen, or press the action
button on one without. There's no password: the answer at the device is what proves you are there. If
nobody answers, the page says so and offers to ask again.
For a device out of reach, such as a Dot on a shelf, Home Assistant can answer instead: **Setup page
asking** shows the address of the browser asking, and **Let in from Home Assistant** lets it in, the same
as a press on the device. A device with a screen says a browser was let in. This needs an API encryption
key on the device. It also means that anyone who can press buttons in your Home Assistant, or an automation or
voice assistant that can, is able to let a browser in without being at the device. The **Visit** link on the device's page in Home Assistant opens the setup page while
it's on (or a short list with it, if another of the device's pages is on too), so the whole thing can be done from Home Assistant: turn on **Setup page**, open it with
**Visit**, choose **Ask to be let in**, then press **Let in from Home Assistant**.
**Done**, at the top of the page, lets go of that browser at once, without waiting for the page to close.

The page opens on **Status**. Its **Resources** card shows how busy the processor is (and how many of its
cores are on), how hot it and the Wi-Fi chip are, how much memory and storage is used, how worn the flash
is, and the five programs using the processor most and the five holding the most memory, so a device
that has become slow or warm says what is doing it. A program's share is of the whole processor, all
its cores together. It is brought up to date every few seconds while the tab is open, and the readings
it doesn't have on a device are left out. If the connection drops, the card keeps its last readings
and tries again, up to 30 seconds apart. If the page closed or the browser is no longer let in, open it
again and ask to be let in. A TECHO5 Panel lists no programs, as Android shows an app only its own.

The page is written in the screen's language (**Screen language**, Settings → General), with the same
translations as the screen, and in English where a language has no words of its own yet or the screen is
set to *Match all* or *English*. There is no separate language choice on the page, and the browser's
language doesn't change it. Names and values stay as they are in every language: entity ids, Home
Assistant's names for the device's entities, network, add-on and product names, file names and addresses.

Passwords, keys and tokens all work one way on the page. A saved one is never shown: its field is
empty, and the page says whether one is saved. Leave the field empty to keep it, type a new one to
replace it, and tick **Show** to see what you are typing. Where one can be taken away on its own,
**Remove the saved one** does that.

SSH works only with a key: the device's **SSH** switch turns the server on, and the
[ssh_keys action](actions.md#set-the-ssh-authorized-keys) puts your public key on it. Log in as `root`.

## 1. Give the device access to Home Assistant

Do this first. Photos, cameras, weather and the radio lists all need it. The device fetches them from
Home Assistant itself, so it needs access of its own. The ESPHome connection Home Assistant uses to
talk to the device is not enough for this.

The easy way: open the device's setup page, **Network** tab, **Home Assistant access**. Check the
address it suggests (it guesses from where Home Assistant connected from; a hostname or IP address on
your own network, with the port, like `http://192.168.1.10:8123`) and choose **Connect to Home
Assistant**. Home Assistant's login page opens: sign in and approve, and you come back to the setup
page. The device now has a sign-in of its own, which renews itself and is listed under your profile in
Home Assistant (**Security**, **Refresh tokens**) with the device's address, where you can take it
back. For a device that shouldn't act as an administrator, sign in as a Home Assistant user without
administrator rights. **Disconnect** on the same page takes the sign-in back. A drawn dashboard with no
access shows a QR code that opens this page.

Or give it a long-lived access token, once:

1. In Home Assistant, open your profile (bottom left), then **Security**, and under **Long-lived
   access tokens** create one. Copy it; it is shown only once.
2. In **Developer Tools → Actions**, switch to YAML mode and run:

   ```yaml
   action: esphome.office_home_assistant
   data:
     url: "http://192.168.1.10:8123"
     token: "paste the token here"
   ```

Use Home Assistant's local IP address, as above with your own. A Show, a Spot or the Skylight
Calendar can also take a `.local` name like `homeassistant.local`: it looks the name up itself. The
Dot and the Echo 2nd gen can't, and on a panel it works only where Android looks `.local` names up.
Any address the device can reach on your own network works, including an `https://` name that your
local DNS points at Home Assistant or a reverse proxy on the LAN, as long as its certificate is valid
for that name (for one from a certificate authority of your own, see
[A certificate authority of your own](#a-certificate-authority-of-your-own); for a self-signed one,
see "Home Assistant on HTTPS with its own certificate" in [getting-started.md](getting-started.md)).
An address that only works from outside your home, such as a Nabu Casa URL, does not.

If a photo folder says **Couldn't open this folder**, the line under it says why: *Home Assistant
isn't set up here* is this step missing, *Address not found* a name the device can't look up (give the
IP address), *Can't reach Home Assistant* a wrong address or port, and *Home Assistant refused the
token* a token that was deleted or mistyped. A camera that shows `hass: no access configured` is this
step missing too. A panel needs this step like any other device.

Also turn on **Allow the device to perform Home Assistant actions** on the device's ESPHome entry
(Configure), as in [Getting started](getting-started.md#after-installing-every-device).

## 2. Photos

The slideshow shows photos from one of three places: Home Assistant's media library, an Immich
server the device reads itself, or photos kept on the device. Home Assistant's media library is the
usual one, and the steps below start with it.

1. **Put the photos where Home Assistant's Media page can see them.** The simplest is a folder in
   Home Assistant's media folder:
   - The **Samba share** add-on shows it as its own share called `media`.
   - The **Terminal & SSH** and **Studio Code Server** add-ons show it as `/media`.
   - Make a folder there, `photos` for example, and copy the pictures in.

   The **File editor** add-on only sees the config folder. A `media` folder made there is not
   Home Assistant's media folder, and the photos will not show up.

   Anything else the Media page can browse works too, such as an Immich album or a network share.

   **Immich without Home Assistant.** The device can read an Immich server itself. On the setup page,
   **Screen**, **Photos from Immich**: the server's address (like `http://192.168.1.20:2283`)
   and an API key made in Immich under **Account Settings > API Keys**, then **Save**. Pick **The whole
   library** or an album under **Photos to show**, then **Show these photos**. The key stays on the
   device and the page never shows it again; **Forget this server** removes it. Once set up, Immich and
   its albums are in the device's own **Photo folder** list too. Photos only, no videos; each is shown
   as Immich's preview of it.

   Under the album, on the same page, Immich's own choices narrow what shows: **Favorites only**,
   **Taken from** and **Taken through** (whole days on the device's clock; leave either empty for no
   limit), and **Of this person** (a name as Immich's People page has it). **Date and place** writes
   when and where each photo was taken at its foot on the screensaver, as Immich knows it. All are off
   until set, and are also entities in Home Assistant (**Immich favorites only**, **Immich first day**,
   **Immich last day**, **Immich person**, **Slideshow date and place**).

   **Photos on this device.** On the setup page, **Screen**, **Photos on this device**,
   **Add photos** takes pictures from a phone or computer. They are made screen-sized there before
   they are sent, and the device keeps up to 1,000. The slideshow shows them when it has no Home
   Assistant photos to show. **Remove all photos** deletes them.
2. **Check** that the photos show in Home Assistant under **Media → My media**. If Home Assistant
   can see them, the device can too.
3. **On the device**, swipe down for Settings, then **Display**:
   - **Slideshow**: **Background** puts the photos behind the clock. **Screensaver** takes over the
     whole screen after a while with nothing happening.
   - **Weather art** (`select.<node>_slideshow_weather_art_mode` in Home Assistant, also on the setup
     page under **Screen**): draws a landscape for the weather and time of day, with moving rain,
     snow and clouds. **Off** shows photos only; **Instead of photos** replaces photos with weather
     art (needs no photos and no Home Assistant); **Between photos** shows weather art for one photo
     interval after every five photos while weather is available, without skipping a photo. Replaces
     the retired `switch.<node>_slideshow_weather_art` entity, which shows as unavailable in Home
     Assistant until removed.
   - **Photo folder**: pick the folder, then **Use this folder**.
   - **Time per photo**, **Shuffle photos** and **Include subfolders** are optional.
   - **Show whole photo** shows each photo in full, with a blurred copy of it filling the sides.
     Off, a photo shaped like the screen (a landscape one on a wide screen) fills it, cropped; a photo
     of the other shape, such as a portrait one on a wide screen, is still shown whole on its blurred
     copy, so nobody loses their head. On the round Spot every photo fills the face, cropped, whatever its
     shape; turn Show whole photo on to see them whole there.
   - **Photo pairs** (the Show) puts two tall photos side by side, each filling half the screen,
     in place of one with blurred sides. A tall photo with no other near it in the list shows alone.
   - **Screensaver clock position** (on the setup page's Screen tab and in Home Assistant, not on the screen) puts the screensaver's clock at the top, in the middle or at the
     bottom, so it need not cover faces. The photo's date and place go to the other side: along the foot
     for a clock at the top or in the middle, at the top for a clock at the bottom. Top is where Small
     and Medium always were; Normal sits mid-screen as before at Top and Center.
   - **Date and place** writes the day each photo was taken at its foot on the screensaver. Immich
     says the place too. For any other source the day comes from the photo's own EXIF data, or else
     from a date in its file name (like `20260818_111018.jpg`); a photo with neither has no caption.
   - **Photo countdown** draws a thin, faint line along the foot of the screensaver (a ring round the
     edge on the Spot) that fills while each photo is up, so you can see when the next one comes. It
     starts again with each new photo, and with one you swiped to. Off at first.
   - With an Immich source, **Favorites only** is here too.

**The screensaver.** **Screensaver clock** (in Home Assistant, or on the setup page under **Screen**) is Off, Small, Medium or Normal. Medium is readable across a room without covering the
middle of the photo. **Screensaver weather** adds the sky's icon and the temperature to the clock.
**Photo countdown** (a switch in Home Assistant, a box on the setup page, a row under Display) shows
how much of each photo's time has gone, as above.
While the photos are up, a swipe left goes to the next photo and a swipe right to the one before,
back through the last 20. The photos on either side are kept ready in memory, so they show at once. The
photo swiped to stays up for twice the time per photo, five minutes at most, before the slideshow
carries on. Swipes there never change the clock style.

**Show screensaver** (a button in Home Assistant, on the Show, the Spot and the Panel) puts the
screensaver up now, as if the screen had been idle for the whole wait, for an automation such as
"everybody left" or "movie time". A tap takes it down as usual. A press does nothing when there is
no screensaver to show (Slideshow is not on Screensaver, or no photo has arrived yet), when the
screen is out, or while something else has the screen (a request, a call, a ring, the settings).
**Hide screensaver** (a button beside it) takes the screensaver down to the clock, as a tap does,
and the idle wait starts again from the press. It does nothing when no screensaver is up.

To have the screensaver only at the times an automation chooses, and never by itself after the wait
otherwise, leave **Slideshow** on **Background** or **Off** and let the automation switch it: set
`select.<node>_slideshow` to **Screensaver**, then press **Show screensaver**; to end it, set
Slideshow back, which takes the screensaver down and keeps it from coming back by itself. While
Slideshow is on Screensaver it is the ordinary screensaver: after a tap it comes back once the screen
has been idle for the wait. From
**Off** the first photo is fetched after the switch, so give it a few seconds before the press (a
press before a photo has arrived does nothing); from **Background** a photo is already there.

```yaml
# Up at 20:00 and down at 23:00. In between, a tap takes it down and it comes back after the
# idle wait; after 23:00 it does not come back by itself.
- alias: Photos in the evening
  triggers:
    - trigger: time
      at: "20:00:00"
  actions:
    - action: select.select_option
      target: { entity_id: select.office_slideshow }
      data: { option: Screensaver }
    - delay: 10
    - action: button.press
      target: { entity_id: button.office_show_screensaver }
- alias: Photos off at night
  triggers:
    - trigger: time
      at: "23:00:00"
  actions:
    - action: select.select_option
      target: { entity_id: select.office_slideshow }
      data: { option: "Off" }
```

The same settings are entities in Home Assistant, and the folders, exclusions, memories and hidden
items can be managed in three places:

- **On the setup page** (Show and Spot), under **Screen → Photo source**:
  - Browse folders with **Browse folders**, choose **Use this folder** for the primary source, or
    **Add this folder too** to combine multiple folders or albums into one slideshow. Extra sources
    are listed with a **Remove** button each.
  - Toggle **Include subfolders** and **On this day (memories)**, enter folder paths to exclude (one
    per line) or tick any of the primary source's top-level subfolders to leave them out, and check
    the last scan summary underneath (counting all sources together).
  - Manage **Hidden photos and folders** with per-item **Unhide** buttons or **Unhide all**.
- **As entities in Home Assistant**: `text.<node>_slideshow_source` (**Slideshow source**) sets the
  primary media source ID, `text.<node>_slideshow_extra_sources` (**Slideshow extra sources**,
  comma-separated) sets additional source IDs, `text.<node>_slideshow_exclude` (**Slideshow
  exclude**, comma-separated; a folder with a comma in its name goes in on the setup page, one per
  line) sets excluded folders relative to each source and rescans right away,
  `switch.<node>_slideshow_on_this_day` (**Slideshow on this day**) turns memories on or off,
  `sensor.<node>_slideshow_folder` shows the primary folder's name, and
  `sensor.<node>_slideshow_scan` shows the combined scan summary (photos found, folders walked,
  folders left out, and time). Home Assistant caps text entities at 255 characters: when a list saved
  on the setup page is longer, the entity shows as much as fits ending with `…` and ignores Home
  Assistant echoing that shortened value back, so longer lists are always kept safely from the setup
  page.
- **With the [`home_slideshow` action](actions.md#set-the-slideshows-photo-source)**, which also
  has the exclude rules, the list of NAS system folders skipped automatically (`@eaDir`, `#recycle`,
  `.@__thumb`, snapshots, trash folders, and similar), and a script example for setting the source
  and excludes on several Shows at once.

**Hiding a photo or folder on the screen.** Press and hold on any slideshow photo (Screensaver or
Background mode; on the Show, when **Hold on the clock** is off on Background mode) to open a small
sheet with **Hide this photo**, **Hide this folder** (only for a photo inside a folder of the
source, not one straight in it), and **Cancel** (plus **Menu** on the Spot's Background clock so
the ring menu stays reachable). Hiding a photo or folder saves it immediately,
moves the screen on at once, and leaves it out of future scans (hidden folders are not walked into).
Unhide individual items or all of them from the setup page under **Screen → Photo source**.

**On this day (memories).** Turn on **Slideshow on this day** (Home Assistant switch or the setup
page checkbox) to highlight photos taken on today's date in earlier years — or within ±3 days if
fewer than four photos match today exactly. Dates are read without opening the image files: from
the filename (`IMG_20180512_…`, `PXL_20180512_…`, `2018-05-12 …`, `20180512_…`), else from its
folder path (`…/2018/05/12/…`, `…/2018-05-12 …/`), else from Immich's listing date. When memories
exist for today, the slideshow plays them first on the first look after 05:00 local time and again
about once an hour, then returns to its normal rotation where it left off. Each memories run shows
collages first (up to 6 photos per collage on Shows with orientation-aware layouts and a top title
strip such as `On this day · 2018 · 2015`; 2 photos side by side inside the circle on the Spot,
paging until every memory has appeared once), followed by each memory photo alone with a localized
caption such as `8 years ago` (added to the normal caption when captions are on, or shown alone when
captions are off).

Given the folder that is already showing, `home_slideshow` (or setting `slideshow_source` to the
same value) reads it again, for photos added since; the photo up stays until the next one from the
new list is ready. Otherwise the device reads the list again every hour. Larger libraries (more than
20,000 photos) are sampled uniformly across all configured sources so every part of the library
shows up.

For **The whole library** on an Immich server with more than 20,000 photos, Immich picks the photos at
random, a new pick every hour. An album that large shows its newest 20,000. **On this day** asks Immich
for these days in every earlier year, so it finds them all in both.

## 3. Weather

With access set up (step 1), the clock shows Home Assistant's own forecast for your home with no
setup at all. To use a different `weather.*` entity, or none, use
[`home_weather`](actions.md#choose-the-weather-shown-on-the-idle-screen). Settings → Display also
has **Weather animation**, **Weather alerts** and **Radar source** (alerts are from the National
Weather Service in the U.S. and MeteoAlarm in Europe, by Home Assistant's country, so set the country
in Home Assistant's general settings).

## 4. Cameras

With access set up, the Cameras drawer (swipe in from the right edge; on the Spot, Cameras in the ring menu) lists every camera Home
Assistant has. That is the default (All) for a device never set. To show only some, with friendlier
names (These), or none of them (None), use the setup page (Cameras → Home Assistant cameras) or
[`home_cameras`](actions.md#choose-which-cameras-the-device-shows). A device that shares a Home
Assistant with other homes should be set to None or a list, so it does not offer the other homes'
cameras. An automation calling `home_show_camera` can still show any camera.

The setup page's **Camera list** (Cameras) sets the order of the drawer and the grid: the
cameras by name, one a line, the first at the top. Cameras not in the box go after the others, and an
empty box puts them back in the usual order. It also has **List this device's own camera**, on by
default. Turned off, the device's own camera is not in the drawer or the grid, and "show" does not
find it; an automation can still put it up.

To show a camera when something happens, like the doorbell, call
[`home_show_camera`](actions.md#show-a-camera-on-screen) from an automation:

```yaml
action: esphome.office_home_show_camera
data:
  entity: camera.front_door
  seconds: 60
```

With **Live camera video** on (a switch of the device's in Home Assistant, under its configuration; off
on a new device), a camera Home Assistant can stream (one that plays live in its own dashboard, from an
RTSP camera or an integration with a stream) is shown as live video, decoded on the device from Home
Assistant's HLS stream. Snapshots keep coming until the first moving frame, which takes a few seconds,
more when Home Assistant still has to start the camera's stream. The picture is a few seconds behind the
camera: HLS comes in parts a keyframe interval long. Other cameras, and any whose stream fails or that
the device cannot decode, are shown from snapshots, a few a second, as with the switch off. That's H.265
on most devices, and any stream over 1080p. The Echo Show 8 2nd gen and the Skylight Calendar play H.265
cameras live too (on TECHO5's own kernel), both up to 1080p at 30 frames a second, so pick a camera's
sub stream when its main one is bigger. A streamed camera's sound, when the view has one,
comes from the same stream, decoded on the device: as far behind the camera as the picture, where the
stream converted by Home Assistant and sent back was some twenty seconds. A stream with no sound in it
falls back to Home Assistant's way. A camera's sub stream (often called *fluent* or *sub*) is the better
choice: it is sharper than the panel needs anyway, starts sooner and costs less.

Where the image's decoder reads RTSP, a camera given an RTSP address for talking through it (below) is
heard from that address instead: live, a word said at the device comes back out of it through a
doorbell's own microphone in two to three seconds, against eight from the stream. A camera's picture
can be read from its own address too, beside the talking one on the setup page: give it a stream about
the screen's size (for a Reolink, `rtsp://<address>:554/h264Preview_01_sub`). Both use the cameras'
login, so both need **Talk through cameras** allowed, and both are used only with **Live camera
video** on: with it off the camera page shows snapshots and the sound comes through Home Assistant,
whatever addresses are set. The login is sent only protected (Digest): a camera that offers only Basic
(the password in the clear) is not read this way. Where an address cannot be read, the device falls
back to Home Assistant's stream, and on a device whose kernel cannot keep the decoder off its own
network (the Spot) it uses that stream only, and the setup page offers no picture address.
Each of these is a connection of its own to the camera: with Talk in use as well, a view can hold three
(picture, sound, Talk) on top of Home Assistant's own. A camera that allows fewer
refuses the last to ask: a picture or a sound then falls back as above, and Talk does not connect.

### How the camera view looks

Three settings choose how a camera put up on the screen looks. They are on the device's own settings
(Display → Pop-ups, under Camera time) and in Home Assistant, in the device's **Configuration** card.
Not on the Spot.

- **Camera picture**: *Whole picture* (the default) shows all of the camera's picture, as large as the
  screen takes it, with bars where its shape is not the screen's. *Fill the screen* fills the screen
  and cuts off what does not fit, at the top and the foot or at the sides; live video too. *Camera's
  own size* shows a snapshot at the size the camera sends it, in the middle of the screen, when it is
  smaller than the screen; a bigger one, and live video, are shown as with *Whole picture*.
- **Camera strips**: the strips at the top (the camera's name and the time) and at the foot (*tap to
  close*). *Solid* (the default) is a band of shade. *Fade* is a shade that fades into the picture,
  with the words centered in it, as far from the sides as from the top and the foot.
- **Camera strips shade**: how dark the strips are: *Light*, *Medium* (the default) or *Strong*.

The pictures in notifications are not changed by them.

### Talking through a camera

On the Show and the Spot, **Talk** on the camera page sends the device's microphones to the camera's
own speaker, for answering the door from the kitchen. It goes straight to the camera over its RTSP
stream (ONVIF two-way audio), so Home Assistant, go2rtc and Frigate are not needed for it. It works
with cameras that have a speaker and take G.711 audio, which includes most Reolinks.

1. Turn on **Talk through cameras** under Settings → Privacy & Security (**Talk to cameras** on the
   Spot), or its switch in Home Assistant. It is off on a new device.
2. Cameras on a Reolink recorder set up on the device (setup page → Cameras → Reolink cameras)
   need nothing more, as long as RTSP is turned on in the recorder's network settings. For any other
   camera, give its RTSP address under **Talk through cameras** on the same tab, with the cameras'
   login. For a Reolink camera that is `rtsp://<address>:554/h264Preview_01_main`. A camera left
   empty gets no Talk. The login is only sent protected (digest); a camera that asks for it in the
   clear is refused.

A tap on **Talk** starts it and another ends it. While it runs the button is red and counts down, the
view stays up, and neither the wake word nor the action button starts a question; a press of the
action button ends the talk. Music and radio are turned down while it runs, and the screen stays lit.
The microphones go out 12 dB quieter than they are for the voice assistant, since a doorbell's small
speaker distorts at that level and its own microphone picks it back up.
The room is only sent while the camera page is on the screen, so the talk also ends when the view
closes or anything covers it (a call, a ring, an announcement, the settings), when the microphones
are muted, the switch goes off, the camera hangs up (a camera's own app taking its speaker does
that), or after two minutes. If the camera will not take it, the page says why for a few seconds:
a camera on the recorder that has no speaker shows Talk too, and says it has no talk-back channel.

Cameras read straight from a Reolink recorder have no sound on the device, so for those Talk is
one-way: you are heard at the door, but the visitor is not heard on the device.

### Camera buttons

On the Show and the Spot, a camera's view can have up to four buttons that each run a Home Assistant
action: **Open gate** on the gate's camera, **Unlock** on the front door's. They sit along the foot of
the view, above the strip with Talk (on the Spot, stacked above Talk). They open gates and doors, so
every one asks first: the first tap lights it up with "Tap again: Open gate", and a second tap within
4 seconds runs it. The button says **Sent** for a moment once it has gone to Home Assistant, or why it
could not. A tap on a button never closes the view.

Set them on the setup page under **Cameras** → **Camera buttons**, one camera a line: the camera's
entity as the camera list has it (the section lists them), a colon, then the buttons split by commas,
each `Label=domain.service`, or `Label=domain.service:domain.object` for an action on an entity:

```text
camera.front_door: Unlock=lock.unlock:lock.front_door, Porch light=light.toggle:light.porch
go2rtc:gate: Open gate=script.open_gate
```

A label is 24 characters at most. An empty box takes every button off. An automation can set them with
[`home_camera_buttons`](actions.md#buttons-on-a-cameras-view). Home Assistant runs the actions as the
device's own, so they need **Allow the device to perform Home Assistant actions** turned on for the device
in its ESPHome integration's options; without it Home Assistant refuses them, and says so only in its own
log. The buttons stay on the device: a settings file neither carries them nor brings any in.

### Cameras from go2rtc

A [go2rtc](https://github.com/AlexxIT/go2rtc) server, which many homes run beside Home Assistant (or
inside Frigate), turns cameras of every kind into streams anything can read. Give the device its
address on the setup page (**Cameras**, **go2rtc cameras**, like `192.168.x.y:1984`) or with
the [`home_go2rtc`](actions.md#cameras-from-go2rtc) action, and every stream it has is a camera on
the device, by its name in go2rtc: on the Cameras drawer, and by voice ("show the porch"). Its
picture comes from go2rtc, and with **Live camera video** on, live video from go2rtc's RTSP port
(8554), with no camera's own login. Home Assistant is not asked, so they work with it down. Their
sound is not played yet.

Each stream can have a name of its own on the setup page, like "Doorbell" for `front_door_sub`. That
name is shown in the drawer and is what "show the doorbell" listens for. Nothing changes in go2rtc,
so other things that use the stream's name keep working. Left empty, the stream is called by its
name in go2rtc. Reading go2rtc's list again keeps the names.

A go2rtc with a login takes it in the address, as `http://user:password@host:1984`; the setup page
does not show the password again, and saving the address as shown keeps it. Saving the address again
reads go2rtc's list again; clearing it takes the cameras away. Live video uses the same login on
go2rtc's RTSP port, and only with Digest: a go2rtc whose RTSP login differs from its API's, or whose
RTSP offers only Basic, shows snapshots instead. The login goes to go2rtc's API over plain
HTTP, so give go2rtc a password of its own.

### A doorbell

The device can be a Reolink doorbell's chime, with no Home Assistant needed: a press of the button
rings the device and puts the doorbell's camera up for a minute (a Dot only rings). It rings for
every press, at any hour, like any doorbell, and for nothing else: somebody walking up to the door
does not ring it.

1. Put the doorbell on a Reolink Home Hub or NVR. On its own, a Reolink battery doorbell does not
   report its button to anything but the Reolink app; through a Hub it does.
2. In the Reolink app, on the Hub or NVR (not the doorbell), turn on **ONVIF** under
   `Settings > Network > Advanced > Server Settings`, and note its port (8000 unless changed).
3. On the device's setup page, under **Cameras**, set up the Hub or NVR in **Reolink cameras**,
   then choose the doorbell's camera under **Doorbell**. If the Hub's ONVIF port is not 8000, enter
   it there too. Save.

The Doorbell section then says whether the device is listening, and when the button was last
pressed. **Play the chime** plays it once, to hear it without going to the door. The chime is a
mechanical door chime's three tones, played twice, at the alarm volume or the volume the device is
at, whichever is louder. To ring with a recording instead, upload one as **Doorbell** under
[Sounds of your own](#sounds-of-your-own). A quiet recording is raised, up to three times, but one
recorded near full level rings loudest; a few seconds is long enough, since quick presses overlap.
During a call there is no chime and no camera: the call's page says "Someone's at the door" instead (a
Dot stays silent). Each press also puts an `esphome.techo5_doorbell` event on Home Assistant's bus, with
`camera` and `device`, for an automation that wants to know too.

> **Good to know**
>
> Reolink serves ONVIF over plain HTTP. The password itself is never sent, only a one-time digest of
> it, but anybody on the network can see the traffic, and could try to guess a weak password from
> it. A strong password, on a login of its own with as few rights as the Hub allows, is the tidy
> way. A view-only user may not be allowed to follow the Hub's events: if the Doorbell section says
> the login was refused, use an administrator's.

### Recording this device's camera

The camera of a Show or a Spot can be recorded like any other camera, by Frigate, go2rtc or an NVR, from
`rtsp://<device address>:8554/camera`. It is off on a new device.

1. On the setup page, under **Cameras** → **Camera streaming**, set a password (12
   characters or more) and, if you like, a user name (`camera` unless changed). Save. The password is
   never shown again; leave the field empty to keep it. Home Assistant can set the same login with the
   device's `camera_credentials` action (`username`, `password`), by the same rules, once you turn on
   **Camera login from Home Assistant**, a switch of the device's under its configuration (off by
   default), and only while the device has its encryption key, so the password never crosses the
   network in the clear.
2. Turn on **Camera streaming**, a switch of the device's in Home Assistant, under its configuration.

It never runs without a password. Turning it off, saving a new login and closing the lens cover each
cut off whoever is watching; the mute button stops the picture, as it stops the camera everywhere else.
While somebody is being sent the camera, a Show draws a small green dot in the top right corner of the
screen, over everything; a Spot shows its camera dot, as it does whenever its camera runs, unless its **Camera dot** setting is
**Only when watched**. With the
screen off, it lights at its dimmest to show the dot alone on black, so the room can still tell.

Two viewers at most watch at once, at up to 10 pictures a second (15 on a 2nd gen Show 8 whose kernel
has the JPEG encoder, below). The login is checked with Digest, so
the password does not cross the network in the clear, but the picture itself is not encrypted, and
Digest is MD5: somebody on your network who records a login can try passwords against it offline. Use a
long password of its own, not one you use anywhere else. An address that gets the login wrong 10 times
is refused for 15 minutes; a public IPv6 address is counted with the rest of its /64, since a device
can pick many there. After 50 wrong logins from anywhere within 10 minutes, every new login is refused
for 15 minutes, so a guesser who keeps changing addresses is stopped too. A recorder that logged in within
the last day is not kept out by that, only by wrong logins from its own address; one that shares an
address with a guesser (behind the same router, say) is refused with it.

The device has no video encoder, so the stream is a series of JPEGs (RTP/JPEG, over TCP only), not H.264.
On a 2nd gen Show 8 whose kernel has the MT8183's JPEG encoder, that encoder makes them rather than the
cores: the same 1056x784 pictures at up to 15 a second instead of 10, for about the CPU the cores took for
fewer, and about 5 Mbit/s in a lit room (15 in a dark one). On a 1st gen Show 5 on Linux 6.18 the MT8163's
encoder makes the stream's pictures, the camera pages' and Home Assistant's, at the sizes the cores made
them, for less of the CPU. ffmpeg, and Frigate and go2rtc with it, read the stream; a recorder that wants
H.264 has to re-encode it, which in Frigate is an ffmpeg output argument:

```yaml
cameras:
  kitchen_show:
    ffmpeg:
      inputs:
        - path: rtsp://camera:<password>@<device address>:8554/camera
          input_args: -rtsp_transport tcp
          roles: [detect, record]
      output_args:
        record: -c:v libx264 -preset veryfast -an -f segment -segment_time 10 -segment_format mp4 -reset_timestamps 1 -strftime 1
```

A recorder that adds cameras by ONVIF can take it from `http://<device address>:8181/onvif/device_service`
with the same login: one profile, its stream, and its snapshot while **Camera web access** is on. The
snapshot is the camera page's `/camera.jpg`, which takes the same login and lights the green dot while
it is read. The camera pages (`/camera.jpg` and `/camera.mjpeg`, there while Camera web access is on)
ask for that login too, so set a camera password before you use them; a browser the setup page has let
in needs none. **Since v1.2.24:** a Home Assistant Generic Camera, MJPEG camera or recorder that read
`/camera.jpg` or `/camera.mjpeg` with no login gets "401" until you set a camera password and give it the
user and password with **Digest** authentication (Basic is not taken). On the first-generation
Echo Show 5, `/camera.mjpeg?size=full` asks for the 1280×720 native camera stream instead of the
default 640×360 preview; it uses the same camera password and access controls. Full resolution
costs more CPU and network bandwidth. Other devices ignore this query parameter. Changing the
password ends the pages' open streams, and so does closing the lens cover. The device is not found by ONVIF discovery
unless you turn on **Camera discovery (ONVIF)**, a switch of the device's in Home Assistant, under its
configuration: then, while the stream is on, it answers WS-Discovery searches (3702/udp), so Home
Assistant's ONVIF integration lists it among the discovered devices. The answer tells anyone on your
network who asks the device's name, model and MAC address, which is why it is off by default; without
it, give the recorder the device's address. ONVIF and the pages are a login digest over plain HTTP, as on most
cameras: the password itself is never sent, but anyone who can watch your Wi-Fi traffic could replay a
captured login to the same page for a few minutes, and could see the pictures anyway.

To see the screen in Home Assistant, turn on **Screen web access** and add a Generic Camera with
`http://<device address>:8181/screen.png?key=<key>` as its still image URL. The setup page has the
address with its key under Privacy, **Screen page**, and a **New key** button that stops the old one
working. Without the key the page answers nothing but "403", except to a browser the setup page has let
in. `/screen.png` used to answer without a key: a Generic Camera set up with the plain address gets
"403" until you give it the address from the setup page. Keep the address private: if the
screen is showing the camera, a screenshot shows it too, and like the camera pages it travels over plain
HTTP.

## 5. Music

- **Music Assistant.** Each device is a Sendspin player, on from the first boot. Music Assistant
  finds it on the network with nothing to set up. To play music by voice through Home
  Assistant, follow [the Music Assistant guide](music-assistant.md). Several devices can play in sync as a group.
  Read [what this trusts](getting-started.md#after-installing-every-device) first if your Wi-Fi has
  guests on it. **Music Assistant player** under Settings → Sound turns it off.
  **Playback delay** (Settings → Sound, Home Assistant's **Sendspin delay**, and the setup page's
  Music Assistant section) holds a device back by 0 to 1000 ms, in 1 ms steps (10 ms on the screen),
  so it can match a player that is slower than it, such as a speaker on a PC's audio chain. Music
  Assistant's own **Static playback delay** only delays the player it is set for, and does not list
  this device's, so the delay is set here: the device places the group's audio that much later, it
  applies as soon as it is changed, even in a song that is playing, and 0 plays as Music Assistant
  schedules it.
  Since v1.6.49 (dot-v1.0.76, spot-v1.4.49) the device talks to Music Assistant encrypted, as Sendspin
  1.0 asks, and is known there by its encryption key, not its MAC address any more. That makes Music
  Assistant create a new player for the device, unless Music Assistant carries the old one over
  ([music-assistant/support#7199](https://github.com/music-assistant/support/issues/7199)). Move
  your automations and groups to the new player, or remove the old one.
- **Snapcast.** The device can also be a client of a [Snapcast](https://github.com/snapcast/snapcast)
  server, in step with the house's other Snapcast clients. In Home Assistant, set **Snapcast server**
  (Playback, Configuration) to the server's address, `192.168.1.20` or `192.168.1.20:1704` (1704
  when no port is given), and turn on **Snapcast**. The server then lists the device as a client
  under its Wi-Fi MAC address, and its group, stream, volume and latency are set there, as for any
  other client. **Snapcast state** says `connected`, or `playing` while the stream has sound. The
  device takes the speaker only while it hears something and lets it go after three seconds of
  silence, so the assistant, timers and announcements carry on as usual and duck it like any music.
  FLAC, Opus and PCM streams at 48 kHz play; a stream at another rate is refused, as Sendspin's is.
  Sendspin and Snapcast share the speaker's timed output, so use one of them at a time: turn the
  Sendspin switch off on a device that plays Snapcast.
- **Music by voice, and any station.** With a Music Assistant set up on the device (setup page →
  Sound → Music Assistant), "play some Eagles" plays from it, and a station in a format the device
  cannot play itself (most commercial radio streams) is played through it instead. The setup page
  says whether Music Assistant is reachable and the device connected to it. A device farther away,
  over a VPN, connects to Music Assistant itself; it needs to reach ports 8095 and 8927 on its host.
  A station asked for by name or frequency is looked for near the device first. **Music source**,
  under the same section, picks a service to search first (YouTube Music, Spotify, a folder of files);
  the rest of the library is searched only when it has nothing by that name. Naming the service picks
  one for that request: "play Taylor Swift on YouTube Music". This is for a device whose voice
  assistant [answers directly](#voice-without-home-assistant); under Home Assistant, its own Music Assistant support decides. **Music source** needs
  Music Assistant 2.10 or later.
- **AirPlay and Spotify Connect.** On every device but the Panel app, two switches make the device a
  speaker other apps play to, under its own name: **AirPlay** from an iPhone, iPad or Mac, and
  **Spotify Connect** from the Spotify app (Spotify Premium). Both are off until turned on, under
  Settings → Sound, on the setup page (Sound), or in Home Assistant. What they play shows as
  now playing, with the song's cover from Spotify. The Spotify app's volume slider and the device's
  volume are one: the slider sets the device to where it is, and the device's buttons, Home Assistant
  and night volume move the slider. With classic AirPlay (the **AirPlay 2** switch off), play, pause,
  next and previous on the device's screen, and play and pause from Home Assistant, reach the iPhone,
  and the song stays on the screen while it is paused, until half an hour after the iPhone lets go of
  the device (it does a few seconds after a pause); a pause or a play on the phone shows on the device
  too, and Stop pauses the phone as well. AirPlay 2 gives the device no way back to the phone: next and
  previous on the device do nothing, and a pause on the device pauses only that device. The phone and the
  other speakers play on, and play on the device joins them again where they are. Pausing and playing on
  the phone brings it back too. The phone's volume still reaches the device. An AirPlay app that gives the
  device no way back to it works the same way. With Spotify Connect, a pause on the device stops the
  stream there while the phone keeps playing until it is paused too. Anyone on the
  same network can play to the device while one is on, as with any AirPlay or Spotify speaker, and
  Spotify Connect keeps the login a phone hands it until it is turned off.

  If Spotify Connect shows up in the Spotify app and connects but skips every track, and the log has
  `error audio key 0 1`, Spotify is refusing librespot (the open-source player behind it) the key to
  play the track. It happens with librespot anywhere, not only on TECHO5, and on any version of it:
  Spotify has said it is phasing out devices of this kind, and only accounts that have played on one in
  the past year can keep using them, so there is no fix on the device side
  ([#366](https://github.com/HuskerMinion/techo5/issues/366), [#875](https://github.com/HuskerMinion/techo5/issues/875)).
  A way around it: Music Assistant's Spotify Connect plugin with Spotify's own Soloist engine, playing
  to the device as a Sendspin player. Choose the Music Assistant device in the Spotify app, and set the
  plugin's **Spotify App volume behavior** to **Synchronize Spotify App volume** for the phone's volume
  slider to work. When the device sees this error, it says so on its screen and on the setup page's
  **Play to this device** card.

  Every image from v1.6.8 and dot-v1.0.35 carries the AirPlay 2 receiver, so an iPhone can group the
  device with other AirPlay 2 speakers (a HomePod, a Sonos) and play to all of them at once. Where it
  can't run (it won't start, or the kernel can't take the firewall's AirPlay 2 rules, which the
  firewall's log says), the device is a classic AirPlay speaker, which plays on its own. A third
  switch, **AirPlay 2** (on unless turned off), keeps it to classic AirPlay when turned off: for a group it doesn't
  play in step with. The receiver keeps in step on its own, from how much of what it sent is still
  to be heard on the device, so it lands in the same place each time it starts or joins a group.
  If something doesn't work, open an issue.
- **AirPlay sets the volume.** Wherever AirPlay is (the Show, the Spot and the Dot), the
  **AirPlay sets the volume** switch (Settings → Sound, the setup page's Play to this device, or Home
  Assistant) is off by default, so nothing changes for a device that has AirPlay already (#312). Off,
  the volume slider on an iPhone, iPad or Mac only scales the stream, and the device's own volume,
  the one Home Assistant shows, stays where it is: two volumes, one on top of the other. On, the
  device passes the stream as it comes and the slider sets the device's volume: the slider's range
  (-30 dB to the top) is spread evenly over the device's 30 steps, and the slider at the bottom is
  step 0 (the device's mute is left alone). Night volume still caps a raise from the phone. The other
  way does not work: AirPlay gives the device no way to move the phone's slider, so it stays where
  the phone left it when a button or Home Assistant moves the device's volume, and the next move of
  the slider sets the device's volume again. It works for AirPlay and AirPlay 2 alike. Turning it on or off
  restarts AirPlay and Spotify Connect for a moment. Shared with the other devices like the rest of the speaker
  settings, when sharing is on.
- **DLNA.** On every device, the **DLNA** switch (Settings → Sound, the setup page's Play to
  this device box, or Home Assistant) makes the device a DLNA speaker, a "media renderer", under its
  own name. Music apps and servers on the network find it and play to it: BubbleUPnP on a phone,
  Jellyfin, Plex or Emby, a NAS's music app, foobar2000, Windows' Cast to device. It plays MP3, FLAC
  and WAV; most apps and servers convert anything else when asked. The song's name, artist and cover
  show as now playing, the app's volume slider sets the device's volume, and play, pause and stop go
  both ways. Moving within a song (the app's slider, DLNA's Seek) works for an MP3 or WAV file, and
  a FLAC that has a seek table (most do), when the server sends parts of a file, as Jellyfin, Plex,
  Emby, MiniDLNA and BubbleUPnP do: the device fetches the song again from the new place. A FLAC
  without a seek table, a live stream, and a server that only sends whole files can't be moved
  through, and the app is told so (it can ask the renderer which it can do, and Seek is listed only
  when it works). An MP3's new place is worked out from the file's length, or from its own table of
  contents when it has one, so in a variable bit rate file without one it can land a second or two
  off. It is off until turned on: anyone on the
  same network can play to it while it is on, as with any DLNA speaker, and can also ask what it is
  playing. Only the app that sent the song is told its address and description whole; anyone else
  asking is told them with whatever looks like a login in each address blanked (a Plex server's
  `X-Plex-Token`, an `api_key`, a Subsonic server's password), so the token some servers put in
  them is not handed to every device on the network. With **Video** and **DLNA video** on as well (Show and Spot), it takes videos too
  ([Video](video.md)). A program of your own on the device (one started from `rc.local`, see
  [Running something of your own at boot](#running-something-of-your-own-at-boot)) can use it as
  well, at `http://127.0.0.1:8181/dlna/device.xml`, while the DLNA switch is on: a video sent from
  the device itself plays without the question on the screen when the program runs as root (one
  started from `rc.local`, which only someone with a root shell could have put there) or is an add-on
  you installed from the [Add-ons](#add-ons) card, whose warning says it can drive the device. A
  program on the device running as any other user is asked about, as a device on the network is. A
  program that passes on requests from other
  devices on the network has to check them itself: the question is not asked for them. The device fetches the song or video from the address it is given, which
  cannot be the device itself.

  <a id="plex"></a>**Plex.** Casting from Plex runs this way, as an add-on:
  [techo5-plex](https://github.com/HuskerMinion/techo5-plex) makes the device a player in Plex apps
  and hands what they cast to the renderer. It is installed on each device you want to cast to; its
  README says how. It needs DLNA, Video and DLNA video on.

  <a id="dlna-next-and-previous"></a>**Next and previous.** A DLNA renderer has no queue: the app
  or program that sends it songs does. So next and previous pressed on the device, for a song or
  video the renderer is playing (the Now Playing buttons on the Show, a swipe on the Spot, the
  video's back and forward, the next song word for a song), are passed on to the app that sent it,
  when it subscribed to the renderer's AVTransport events and said it acts on them (below), to skip
  in its own queue and send the next song with `SetAVTransportURI` as it would at a song's end. UPnP has no word for this, so it is one of TECHO5's own state variables in a
  `LastChange` event of its own (listed in the AVTransport description):

  ```xml
  <Event xmlns="urn:schemas-upnp-org:metadata-1-0/AVT/">
    <InstanceID val="0">
      <X_TECHO5_Request val="next:3"/>
    </InstanceID>
  </Event>
  ```

  `val` is `next` or `previous`, a colon and the press's number: `next:3`, then `previous:4`. The
  number goes up by one with each press, from 1 when the daemon starts, and never repeats while it
  runs, so two presses of next in a row are `next:5` and `next:6`: a controller can take a value
  that differs from the last one it saw as a new press.

  A place chosen on the device's own screen (the bar on Now Playing or under a video's controls) is
  sent the same way, as `seek`, a colon, the place in whole seconds from the start, and then the
  number, which is shared with next and previous: `seek:95:7` is "go to 1:35", the seventh request.
  The number is always after the last colon. It is sent only for a song or video the renderer can't
  move through itself (a live transcode, as a Plex add-on might send) that says how long it is: one
  the renderer can move through it moves itself, as for the app's Seek, and the app sees the new
  place in the position it reads. The controller can send the stream again from that place with
  `SetAVTransportURI`.

  Each request goes only to a controller that said it acts on it, and only to the one that sent
  the song or video playing: it names the requests it acts on in an `X-TECHO5-Requests` header on
  its AVTransport SUBSCRIBE, `X-TECHO5-Requests: next, previous, seek` for all three (any of them
  alone works too). Most controllers (Home Assistant's DLNA player, Music Assistant, BubbleUPnP)
  send no such header and ignore TECHO5's own requests, so buttons that asked them would do
  nothing: with no such subscriber, the device offers no back and forward on a DLNA video, the
  next song word only fires its event (`asked: false`), the buttons on the Now Playing page and a
  swipe on the Spot do what they do for a station, and a song or video the renderer can't move
  through has no bar to tap. The events that follow a request (the state changing) don't carry it
  again, and the state sent on subscribing never has one. The song here plays on until the
  controller sends another. Controllers that don't know the variable ignore it, as UPnP says to.

  A controller that sends a film again from a place as one continuous stream (a transcode that
  begins at 0:53:00, say) can say where in the whole film the stream begins, so that the screen
  shows the film's own time and a place chosen on the bar is asked for in it. It is TECHO5's own
  `start` attribute on the `res` of the description, in its own namespace:

  ```xml
  <res protocolInfo="http-get:*:video/mp2t:*" duration="0:44:00"
       xmlns:techo5="urn:techo5:dlna" techo5:start="0:53:00">http://...</res>
  ```

  `duration` stays the stream's own length (here the 44 minutes left of a 1:37:00 film), as do the
  positions the renderer reports; `start` is `H:MM:SS`, and a seek the screen asks for is in the
  whole film's time (`seek:3300:8` for 0:55:00).
- **Pair a phone with an Echo Pop.** Hold **Mute + Volume Up** together for three seconds.
  Release when the light pulses blue and select the Pop in your phone’s Bluetooth settings.
  This works without Wi-Fi or Home Assistant. Nearby phones can pair for two minutes.
  Repeat the hold to close pairing early. With Wi-Fi, you can also use **Sound → Bluetooth →
  Pair a phone** on the setup page. Holding Mute alone for five seconds still starts Improv Wi-Fi setup.
- **A phone over Bluetooth.** On the Show, the Spot and the Dot, the **Bluetooth phone**
  switch, in Home Assistant, lets a phone play to the device as to any Bluetooth speaker. For two
  minutes the device can be found and paired with, with no scan for speakers, and a phone connects
  from its own Bluetooth settings, a new one or one paired before; on the Dot the ring pulses blue
  meanwhile. Once the phone's audio is up the window closes, the phone is remembered, and the switch
  stays on while it is connected: turning it off disconnects the phone. The **Bluetooth audio**
  sensor names the connected phone, as the phone calls itself (often with its owner's name), and a
  phone paired in pairing mode shows there and turns the switch on too. A phone that went away may
  not come back by itself: it can connect from its own Bluetooth settings, and **Bluetooth reconnect
  phone** calls the remembered phones until one answers. Anyone nearby can pair while the switch is
  on, as in pairing mode, and a phone that joined stays remembered, so **Bluetooth forget phones**
  forgets every phone and keeps the speakers and earbuds. On the Dot a phone may not get in while
  the Dot is connected to a Bluetooth speaker. Tried on a Dot, a Show and a Spot.
  **Turn the Bluetooth proxy off** on a device a phone plays to: the proxy keeps scanning on the same
  radio, and the phone's sound stutters or drops while it does (#105).
- **Bluetooth proxy connections.** On the Show, the Spot, the Echo Dot 2nd and 5th gen and the Echo 2nd gen, the **Bluetooth proxy connections**
  switch in Home Assistant, off by default, lets Home Assistant connect to BLE devices through the
  device, up to three at a time, the way an ESP32 proxy does: an integration that controls a device (a
  humidifier, a lock, a light) can reach it, not only read what it advertises. It works only while the
  **Bluetooth proxy** is on too, and only when Home Assistant's link to the device has an
  encryption key (the API encryption key you added it with): in the clear, anyone on the network could
  reach those devices. With it on, Home Assistant may route any such device through this one
  whenever it hears it best, and many BLE devices take one connection only, so leave it off unless a
  device needs it. Connections end when Home Assistant disconnects or either switch is turned off.
  Pairing is supported too: a device that must be bonded before it works, such as a Philips Hue
  Bluetooth bulb, can be paired and unpaired from Home Assistant through the device, with no code to
  enter. Only that device is bonded or forgotten; the phones and speakers paired to the device are not
  touched. Cache clearing is not supported.
  Scanning pauses for the second or two a connection takes. Devices that authenticate in their own protocol work. Tried on
  a Spot with a Boneco H400 through the Boneco integration; the Show has not made an LE connection yet.
  Tried on an Echo Dot 5th gen with a Xiaomi Flower Care plant sensor, whose battery Home Assistant
  reads over a connection; the scan goes on during and after it, and Wi-Fi was unaffected. The Echo Dot
  3rd gen scans only, with no switch. The Echo 2nd gen and the Echo Dot 2nd gen make connections but do not offer pairing.
  Tried on an Echo Dot 2nd gen with an Oclean X toothbrush. Pairing through the Dot 5th gen was tried with a Philips Hue
  Bluetooth bulb through the Philips Hue BLE integration.
- **Bluetooth, the rest of it.** A phone playing to the device has one volume, the device's: its
  volume slider moves the device's volume, and the device's buttons and Home Assistant move the
  slider (night volume still caps a raise from the phone), unless **Bluetooth sets the volume** is
  off (below). Pause and play on the device, by voice or
  from Home Assistant, reach the phone over Bluetooth, and so do next and previous on the screen of
  a Show or a Spot and the **Next track** and **Previous track** buttons in Home Assistant (its
  media player has no next or previous for the device: the ESPHome API has no such command). The
  buttons skip whatever the device can skip, as the next song word does: a phone's song, an
  iPhone's over AirPlay, Music Assistant's queue (which may start its next song when nothing plays);
  with nothing else to skip to they do nothing. A pause
  or a play on the phone is followed here, so the song picks up where it was paused whichever side
  plays it again, for half an hour after the pause. A phone takes the
  speaker once it plays: after a second and a half of music, which is not heard, over anything
  playing or paused here (Music Assistant, AirPlay, Spotify Connect, DLNA, the radio, another phone).
  An app that opens the phone's audio without playing anything (a browser does, coming back to the
  screen) or a click does not take it, and with nothing loaded a phone takes it at once. A phone
  still playing when something else takes the speaker is paused, another phone included, and playing
  it again on the phone takes the speaker back; with two phones, the last to start playing has it. A
  phone that ignored the pause takes the speaker back once the phone that has it is paused on the
  phone or stops, but not after AirPlay, Spotify Connect or Music Assistant played, or after a pause
  or a stop on the device. While earbuds or a speaker are connected, a phone's audio goes on to them.
  A short rising tone says a Bluetooth device connected and a falling one that it went, except in
  quiet hours and during a call. **Forget**, under the earbuds or speaker in **Settings →
  Connections** (it asks twice), or the **Bluetooth forget** button in Home Assistant on any device,
  forgets them, so new ones can be paired.
- **Bluetooth sets the volume.** On the Show, the Spot and the Dot, the **Bluetooth sets the
  volume** switch (the setup page's Sound tab, or Home Assistant) is on by default, as it
  always was: a phone's or a computer's volume slider is the device's volume. **The device jumps to
  full volume when a computer plays to it: turn it off.** A Linux computer (PipeWire or PulseAudio)
  often reports full volume once and then turns its own sound down itself, which took the device to
  100% and left it there, for Music Assistant afterward too (#245). Off, the device keeps its own
  volume: the phone's or the computer's slider only makes its own sound quieter, never louder than the
  device's volume, nothing a phone sends changes the device's volume, and the device's buttons and
  Home Assistant no longer move the phone's slider. Turning it either way takes effect at once, on
  a phone that is playing too. Turned off while a phone plays, the phone's slider stays where it was
  and now turns its own sound down from there; turned on, the phone's slider jumps to the device's
  volume. Shared with the other devices like the rest of the speaker settings, when sharing is on.
- **Bluetooth Secure Connections.** On the Show, the Spot and the Dot, the **Bluetooth Secure
  Connections** switch (Settings → Connections, the setup page's Sound tab, or Home Assistant)
  is on by default, as it always was. **A phone pairs, then drops after a second or two: turn off
  Bluetooth Secure Connections.** Some newer phones do that with it on (a POCO F8 Pro on Android 16,
  #183); with it off they pair the older way and stay. What it costs: a phone set to pair
  only with Secure Connections cannot pair at all, and Low Energy pairing falls back to the older,
  weaker kind too. The device's own pairings (speakers, earbuds and phones playing to it) are
  classic Bluetooth only, so none of them uses LE pairing. The Bluetooth proxy's pairing of other
  devices at Home Assistant's request is separate and not affected. Changing it turns Bluetooth off and on again: whatever is connected drops for a moment and
  may need connecting again. It is this device's own, never shared with the other devices or carried
  by a settings file. The 2nd gen Show 8 on TECHO5's own kernel and the Lenovo Smart Clock
  have it off already, and no switch.
- **Radio.** The Radio drawer and its favorites are set with
  [the radio actions](actions.md#wire-up-the-radio-page). While a station plays, the **Radio station**,
  **Radio artist** and **Radio title** sensors say what's on (the artist and title when the station's
  service reports them), for an automation or a dashboard to use. On a Show, the previous and next
  buttons on Now Playing and the music strip step through the current station list.
- **Now playing.** What the device is playing has sensors of its own, for an automation or a dashboard
  to use, since the media player itself cannot carry a song's name: **Now playing source** (AirPlay,
  Spotify, DLNA, Music Assistant, Bluetooth or Radio), **Now playing title**, **Now playing artist**,
  **Now playing album** and **Now playing state** (playing, paused or idle). The names are as the app
  or the station's service sent them. A phone over Bluetooth sends none the device reads, so only the
  source is filled in for it; Radio is whatever the **Radio station** sensor names, with its title and
  artist. A Music Assistant track is named by the service it plays from when Home Assistant says which
  (Spotify, Plex, YouTube Music, Tidal, Qobuz, Deezer, Apple Music, SoundCloud, Jellyfin, Radio for
  Radio Browser and TuneIn, Library for its own files), on the sensor and on the Now Playing page alike.
  This needs the device's access to Home Assistant
  ([step 1](#1-give-the-device-access-to-home-assistant)); without it, or for another
  provider, it stays Music Assistant. While the device holds a track the state says whether it is
  playing or paused; once it lets the track go the others are empty and the state reads idle. When an
  app is paused on the phone, the
  device keeps the track paused or lets it go a few seconds after the phone stops sending, depending
  on the app, so an automation should go by the state rather than by how long a pause takes. A Music
  Assistant track paused or stopped while it played here stays named, with the state paused, for up to
  half an hour from the pause, held with play on it until **Done**, though the media player reads idle
  meanwhile. The full Now Playing page puts itself away 30 seconds after the pause (see **Now playing**
  under the screen settings). Something else played to the device in that time is named while it
  plays, and the paused track comes back once it ends. A video, and a followed player's song (below),
  are not named here. The Panel app has no AirPlay or Spotify Connect, so those never show there. Anyone
  who can play to the device can put a title there, and the titles go into Home Assistant's history
  and logbook like any sensor's.
- **Now playing follows** (also the **Now Playing follows** select in Home Assistant): other Home
  Assistant media players, a Sonos in the same room for example. Tick as many as you like on the
  screen; the select in Home Assistant picks one and shows the first one ticked. A player added to
  Home Assistant is on the screen's list within the hour, and in the select once the device next
  connects to Home Assistant. While this device
  plays nothing of its own, Now Playing shows a followed player's song and cover, and its buttons
  control it. With several playing, it shows the one that started last, and when that one stops,
  another that is still playing. **Done** puts it away until the next song without stopping it (over
  this device's own music the same button says **Stop**, and ends the music). Needs
  the device's access to Home Assistant ([step 1](#1-give-the-device-access-to-home-assistant)).
  On the Spot, a swipe across a followed player's page skips to the next or previous song. **Stop**
  on a followed page puts it away and leaves the other player playing.
  The speaker button on Now Playing (beside forward on the Show, and on the music strip; beside the
  picture on the Spot) opens a volume control: on the Show a slider across the foot of the page,
  which you tap or drag along; on the Spot the ring, turned as for the dial's Volume. On a followed
  player's page it is that player's volume, named for it and shown as a percentage, sent to Home
  Assistant as `media_player.volume_set` a few times a second at most while you drag, and the level
  where you let go always goes. A change made in Home Assistant or the speaker's own app shows on it
  as it happens, and turning a muted player up unmutes it. Otherwise it is this device's own volume.
  It goes away after a few seconds untouched, and on the Show on a tap or a swipe off the slider, on
  the Spot on a tap. A swipe up or down on a followed player's page (with **Swipe for volume** on)
  also sets that player's volume. A player that takes no volume from Home Assistant leaves both to
  this device's own, as everywhere else. The volume buttons, the clock and the Spot's menu always set this device's own speaker.
- **Lyrics** (Show, also a switch in Home Assistant, off by default): the words of the song on Now
  Playing, the line being sung and the next one, in time with the music. They come from
  [LRCLIB](https://lrclib.net), a free lyrics database, so the song's title and artist are sent there.
  Words are only kept in time for music whose position is known: Music Assistant, DLNA when the app
  says how long the song is, and a followed player. Radio stations, AirPlay and Spotify show the song
  without words.
- **Sleep sounds.** Two selects in Home Assistant, **White noise layer 1** and **White noise layer
  2**, each play a sound the device makes itself: white, pink or brown noise, rain, ocean, a brook,
  wind, fire, crickets, a fan or a cabin. Pick one alone, or one in each to mix them, crickets under
  wind say. They are made as they play, so they never loop and take no storage. **None** in both
  stops them.
- **Sleep timer** (Settings → Sound, or the **Sleep timer** select in Home Assistant): whatever is
  playing stops after 15 minutes to 2 hours. Nothing rings when it does. It isn't kept over a
  restart, so a device that restarts in the night comes back quiet.
- **Clearer speech** (a switch in Home Assistant, off by default): while a reply or an announcement
  plays, the speaker's tuning takes its bass lift down, so words come through with less boom. Music
  keeps the full tuning. It needs **Speaker EQ** on. On a Dot 2nd generation it can also let you use
  **Speaker gain** for louder replies without the bass distorting.
- **Bass and treble** (Settings → Sound, or **Bass** and **Treble** in Home Assistant): -6 to +6 dB
  each. They change the speaker's own tuning, so they need **Speaker EQ** on, a switch in Home
  Assistant that is on unless you turn it off. The Lenovo Smart Clock, Smart Clock Essential and Smart
  Display 7 have no such tuning: there the two work by themselves, whatever **Speaker EQ** says, and a boost
  is held under the loudest the speaker plays without one. The Smart Clock Essential doesn't show
  **Speaker EQ** or **Clearer speech**, as its own EQ is always on. The Echo Pop, the Echo Input, the ThinkSmart View, the Skylight
  and the Panel don't have them yet, and don't show them.
- **LED ring** (Echo Dot 2nd, 3rd and 5th generation and Echo 2nd generation): a light in Home Assistant,
  under the device's configuration. Assist leaves it alone unless you expose it (**Settings → Voice
  assistants → Expose**), so "lights on" in its room doesn't light the ring too. A Home Assistant that
  already had it exposed keeps it that way until you change it there. Its brightness also turns down the
  effects that have colors of their own, such as **Rainbow** and **Fireplace**.
- **Timer countdown color** and **Ringing color** (every device with a light ring, in Home Assistant): the
  color and brightness of a running timer, and of anything that rings: timers, alarms and critical
  notifications. **Ringing color** also has the effect, **Pulse** unless you choose another. The ring shows a
  new color or effect for two seconds. They are lights in Home Assistant, for its color picker, and turning
  them off changes nothing. A silent timer with a color of its own keeps it.
- **Timer countdown style** (every device with a ring of LEDs, in Home Assistant): **Circular** shrinks the
  countdown around the ring, and it ends near the back of the device. **Mirrored** shrinks it on both sides,
  and it ends in the middle of the front.
- **Light ring that follows the music** (Echo Dot 2nd, 3rd and 5th generation and Echo 2nd generation, in
  Home Assistant): choose **Follows the Music** in **Ring follows the room**, the same select that
  lights the ring from the sound of the room. While music plays (music, radio, AirPlay, Spotify or
  Sendspin) the ring gets brighter and dimmer with the level, the bass, middle and treble each light a
  third of the ring, and every beat swells the light and moves the colors on a step. The colors are a
  calm run of blue, teal, violet and magenta. It listens to what the device plays, not to the
  microphones, so it follows the music at any volume, and the assistant's replies, alarms and the
  wake sound do not move it. When nothing plays the ring is dark and shows what it would otherwise:
  the **LED ring** light as you set it, or nothing. Its brightness follows the **LED ring** light's
  brightness, so turn that down for a dimmer ring; with that light off it shows at full. A
  conversation, a muted microphone, a timer or an error covers it as they cover the other choices,
  and it comes back afterward. The listening takes little of the processor, and **None** stops it.

## 6. The screen

These are on the Show under Settings → **Display**, and are entities in Home Assistant. Most are on
the Spot too, in its settings.

### The screen and the room's lights

The screen is a light in Home Assistant (`light.<node>_screen`), in the device's area. Assist picks the
lights a sentence like "lights off" or "turn off the kitchen lights" means by their domain and area,
so a screen that is exposed to Assist goes out with the lamps, on every device in the room.

There are two ways to keep the screen out of them:

- **Untick the screen's light** under **Settings → Voice assistants → Expose** in Home Assistant (or on
  the entity's own **Voice assistants** settings). Assist then leaves the screen alone, and nothing
  else about the light changes.
- **Turn on Screen ignores room light commands** (off at first; on the Show and the Spot under
  Settings → **Display** as **Ignore room lights**, on the setup page's **Screen** tab, and in
  Home Assistant). The screen's light keeps its entity ID and does what it always did, but Home
  Assistant shows it under the device's **Configuration**, and does not expose a configuration entity
  to Assist when it first sees it. Home Assistant also leaves a configuration entity out of what an
  area, a device or a label targets, and out of the dashboards it makes itself: an automation that
  turns off a room's lights no longer turns off the screen, while one that names `light.<node>_screen`
  by its entity ID still does. Use **Screen power**, or the light's entity ID, where the screen should
  still go out with the room. The device reconnects to Home Assistant to tell it, once it is idle.

A device Home Assistant already knows keeps the exposure Home Assistant chose for its screen before:
it does not look again when the entity changes. So with the setting on, untick the screen's light
once under **Settings → Voice assistants → Expose** as well, and keep Screen power exposed.

**Screen power** (`switch.<node>_screen_power`) is there whichever way the setting is. It turns the
screen off and on again at its brightness. It is a switch, not a light, so "lights off" never reaches
it, and it is the one to name by voice: "turn off the kitchen echo screen power", or give it an alias
like "kitchen screen" under its **Voice assistants** settings in Home Assistant.

### Smoother touch (Show 8 2nd gen)

On the Show 8 2nd gen, the screen is drawn by the processor, which on its own speeds up only after a swipe
has started. While a finger is on the screen, and for about four seconds after the last one lifts, the Show
holds both processor clusters at their top speed and runs its own screen code on the faster cores. What it
starts (a video, AirPlay) keeps every core. Both go back as they were when the four seconds are up.

Two switches in Home Assistant (configuration entities, both on by default) work at once, with no restart:

- **Touch boost** turns the whole thing off and on again.
- **Touch boost: fast cores (experimental)** is the part that runs the Show's own screen code on the faster cores. Off, a
  touch still raises the clocks but moves nothing; on a Show 8 2nd gen that is noticeably less smooth, so
  it is there to turn off if something misbehaves while you touch the screen. It only matters while
  **Touch boost** is on.

Leave both on unless the Show runs warm or something behaves differently while you touch the screen. The
other Shows don't have the switches.

### Night

- **Night hours**: when the night starts and ends. **Weekend night starts** and **Weekend night ends** in
  Home Assistant give the weekend other hours, for the nights that end on a Saturday or a Sunday
  morning, so Friday and Saturday nights can start later and end later; *Same as other nights* is the
  default. **At night** picks what the night does: on a Show,
  dark, a faint glow, or a clock alone; on a Spot, dimmed, a clock alone, or dark. The clock alone is the
  night clock, the time in dim red on black (**Night clock** picks *Red*, *Red LED* or *Flip*), with
  **Night light brightness** in Home Assistant setting how bright it is (on a Show, never brighter than
  the screen already is); on a Show or a Spot also **Night clock brightness** under Display (**Night light brightness** when the night clock is off), 1 to 10 from a faint glow, shown on the screen as it is
  changed at night. During the night only a call
  wakes a Show's screen, or a tap when **Tap on the clock** is set to *Dashboard*, which opens the
  dashboard ([docs/dashboards.md](dashboards.md)). A press and hold on a Show's glow or night clock
  brings the screen back as by day, and so does a tap when **Tap lifts the night light** is on (off at
  first; it comes before the dashboard's tap); the night light comes back after a minute and a half
  with nobody touching the screen. On a Spot a tap lights the screen, dimmed, and a
  press and hold lights it and opens the ring menu; the night clock comes back, or the screen goes off
  again, after a minute and a half. When the night starts, Night clock is chosen, or the settings or
  the menu close, the Spot's night clock comes up after 10 seconds instead. A Spot with no hours set has a night of 10 PM to 7 AM.
- **Night clock shows Next up and notifications** (a switch in Home Assistant and a row under Display, off
  at first; it applies when **At night** is the clock alone): by default the night clock is the time
  alone and a notification waits for the first touch. With the switch on, a Show's night clock also
  carries the **Next up** card, or the glance chips when there are any, along the foot, and a
  notification sent at night is drawn on it at once and tapped away as usual. Everything is drawn in the
  night clock's dim red and the screen never gets brighter than the night light, so nothing lights the
  room. A picture notification still waits for a touch. A Spot has no Next up card or glance chips, so
  there the switch covers notifications only: the card takes the round face in dim red, and a tap puts it
  away and leaves the night clock.
- **Night clock shows the next alarm** (Echo Show 5 and Show 8, a switch in Home Assistant and a row under
  Display, on at first; it applies when **At night** is the clock alone): the night clock says, small
  and under the time, when the next alarm rings, such as *Alarm 7:30 AM*, with the day when it is not
  today or tomorrow (*Alarm Mon 7:30 AM*). It is the device's own alarms and the Home Assistant alarms
  it follows, whichever comes first, over their weekdays and around a skipped one, and a snoozed alarm
  as *Snoozed until*; reminders are left out, since they are said rather than rung. With no alarm on,
  the line is not there. It is drawn in a dimmer shade of the night clock's red and moves a few pixels
  through the night, so the panel keeps no shadow of it.
- **Clock shows the next alarm** (Echo Spot, a switch in Home Assistant and a row under Display, on at
  first): the same line on the Spot, under the time on the night clock, and by day on the **Classic** clock
  style under the date and weather. The other clock styles fill the round screen and don't have it.
- **Night warmth** (Show, a switch in Home Assistant, off at first): a warmer, lamp-like white on the
  screen through the night hours. Not on the Spot or the Panel app.
- **Night mode** switch in Home Assistant: start or end the night now, from a bedtime automation for
  example. Set Night hours to **Controlled by Home Assistant** to leave the night to the switch alone. After five
  minutes without Home Assistant, the hours you set before take over until it is back.
  See [Turning the night on from an automation](actions.md#turning-the-night-on-from-an-automation).
- **Wi-Fi quiet hours** (a switch in Home Assistant, off at first), with **Wi-Fi quiet hours start**
  and **Wi-Fi quiet hours end** (01:00 to 07:00 until set): for a home that turns its access point
  off at night. The device leaves the Wi-Fi as the hours start and joins again as they end, instead of
  joining another network it knows or searching all night. Meanwhile Home Assistant can't reach it and
  nothing that needs the network works, but alarms and timers set on the device still ring. These
  hours are separate from Night hours. A device restarted during them, or whose clock isn't set yet,
  stays on the Wi-Fi. Turned on during the hours, it leaves the Wi-Fi at once, and Home Assistant can't
  turn it off again until they end: restart the device, or join the network by hand on its screen's Wi-Fi page: either way it stays on the Wi-Fi until the hours next start. Not in the
  Panel app, whose Wi-Fi is the tablet's. The device's remote API can read these three settings but not
  change them, and a settings file neither carries them nor brings them in.

### Clock and home screen

- **Clock format**, **Clock position** and **Date color** (Date color on the Show only). Clock
  format is *12-hour*, *12-hour, no AM/PM* or *24-hour*; *no AM/PM* leaves it off the clock face
  only, so an alarm's or an event's time in a line of text still says which. Clock
  position puts a smaller clock at the foot of the screen, in a bottom corner or between them
  (*Bottom left*, *Bottom center*, *Bottom right*), so a photo stays in view. Every style goes there
  except *Dashboard*, *Agenda* and *World*, which keep the whole screen. On the Spot, Clock position is
  *Center* or *Bottom*: the *Classic*, *Flip*, *LED*, *Sun* and *Glow* styles go small at the foot of
  the circle, and the others stay in the middle. Also in Home Assistant.
- **Weather position** (on the Show): *Top left*, where the weather has always been, or *Top right*.
  At the top right, a weather alert's badge sits beside it (the weather shortens to the temperature and
  its icon to make room) and a Corner timer goes under it. Also in Home Assistant.
- **Glance chip size** (on the Show): the text size of the glance strip
  under the clock. *Automatic* uses the small text and drops to the tiny text when that fits more
  chips, so the size can change as chips come and go. *Small* and *Tiny* keep one size; with *Small*,
  a chip that does not fit is left off. Also in Home Assistant.
- **Chips while music plays** (on the Show): *Hide*, the default, puts the glance chips away while the
  music strip is up. *Above the strip* keeps them in a row over the strip, and the clock and date move
  up to make room. That row always uses the tiny text, whatever Glance chip size says. Also in Home
  Assistant.
- **Clock style**: how the clock looks all day. *Classic*, *Big*, *Flip*, *LED*, *Analog*, *Words*
  (the time in words), *Sun* (the sun's path from sunrise to sunset), *Dashboard* (the next events
  and the week's weather), *Binary* (the time in lights, one column per digit, counted 1, 2, 4, 8
  from the bottom), *World* (the time here and in other places), *Agenda* (the coming week's
  events beside the time, each day under its heading), *Glow* (soft colors drifting behind the
  time), *Nixie* (each figure glowing orange in a glass tube), *Stack* (the hours over the minutes,
  large), *Overlap* (very large figures, each laid a little over the next) and *Weather* (the time
  and date large on the left, the weather as large on the right with the highest and lowest of the
  next 24 hours, readable across a room). On the Spot the *Agenda* shows four events at a time
  (three under a running timer or a missed alarm) and, when more are coming, turns to the next ones
  every 10 seconds. Swipe left or right
  across the clock for the next style or the one before; its name shows for a moment, and a swipe
  the other way puts the last style back. Installed add-ons that offer a home face (`screen.face`)
  appear at the end of the list as *Name (Add-on)*, falling back to *Classic* whenever the add-on is
  not running. The night clock keeps its own look. Also in Home Assistant
  and on the setup page's Screen tab.
- **Weather page**: what comes up after a weather question and when you tap the weather on the
  clock: *TECHO5*'s own forecast page, or an installed add-on that offers one (`screen.standin`),
  listed as *Name (Add-on)*. Shown only while such an add-on is installed; if the add-on is not
  running or does not open its page within 2 seconds, TECHO5's page comes up instead. The radar and
  weather alerts stay TECHO5's. On the setup page's Screen tab, and in Home Assistant as
  `select.<device>_weather_page`.
- **Sunrise entity** and **Sunset entity** (setup page, Screen tab, under Clock style; empty by
  default): Home Assistant timestamp sensors with the times the sun really comes up and goes down at
  home, for a house where hills or buildings hide the horizon. The *Sun* style's arc, the night sky
  (when the weather takes its night icons) and weather art follow them; otherwise the times are worked
  out from where home is. A sensor's time is used when it is today, or tomorrow, which a "next
  sunrise" sensor shows once today's is past: tomorrow's less a day stands for today's. A sensor that
  is unavailable, is not a time, holds a time on another day, or leaves sunrise after sunset falls back
  to the worked-out time, each sensor on its own. A state with no offset is read in the device's time
  zone. Settings files carry both.
- **Brightness** (Settings → Display): on the screen it moves in steps of 5 from 5 to 30, then in
  steps of 10 up to 100. With auto-brightness on, it is the most the screen goes to. In Home
  Assistant it is the brightness of the **Screen** light.
- **Auto-brightness** (Settings → Display, or **Screen auto-brightness** in Home Assistant): on a
  device with a light sensor, the screen follows the room's light, up to the brightness you set. On
  the Show, **Dimmest** (**Auto-brightness dimmest** in Home Assistant) sets how dark it goes in a
  dark room. Both are shares of **Brightness**, not levels of their own: with the **Screen** light at
  10%, the screen stays at or under 10% however bright the room is. A brighter room is followed at
  once, a darker one only once it has lasted three seconds, so a hand reaching for the screen and
  shading the sensor doesn't dim it. It is the backlight itself that changes, not a layer drawn over
  the picture.
- **Video brightness** (Show and Panel, in Home Assistant, 0 by default): the least the screen is lit
  while a [video](video.md) is on it, whatever **Brightness** and auto-brightness say, for a screen kept
  low that is too dark to watch on. It goes back when the video ends. 0 leaves it as it is. It holds at
  night too, over the night's own rule for a video.
- **Dim after idle** (Show and Panel, Never by default; Settings → Display, or **Dim after idle** in Home
  Assistant): after 1 to 30 minutes with no touch, no voice turn and, with Presence detection on,
  nobody seen near, the screen fades down to its **Dimmest** share of the brightness. A touch, a turn
  or somebody coming near brings it straight back. Not at night, which has its own rules, and not
  while a call, an alarm, a timer or the settings are up.
- **Dim screen** and **Screen dimmed** (Show and Panel, in Home Assistant): the **Dim screen** button
  takes the screen down to its **Dimmest** now, as Dim after idle would, and the device brings it back
  up itself at the next touch, turn or somebody near, or when the **Screen** light is set. It does
  this even with Dim after idle at Never. A press does nothing at night, on a screen that is out, or
  while something is going on. **Screen dimmed** is a binary sensor that is on while the screen is
  down at its Dimmest, by the button or by Dim after idle. The **Screen** light keeps its brightness
  the whole time.
- **Font**: the font of every word the screen draws: the clock, the date, the weather, the settings
  and the rest (not the icons). *Go*, the screen's own and the default, *Inter*, *MuseoModerno*,
  *Exo*, *Overpass*, *Saira*, *Comic Neue*, *Open Sans*, *Google Sans Flex* or *Go Mono*. Each is sized so a line
  takes about the room it takes in Go, and a new choice shows at once. A character a font doesn't
  have, like the ♪ in "♪ playing", is drawn in Go. Under Look, also **Screen font** in Home Assistant
  and on the setup page's Screen tab.
- **Text size** (70% to 125%, 100% by default; on the Skylight up to 150%, 125% by default): how large every word the screen draws is, in every
  font and skin. Buttons and dashboard tiles keep their size, and settings rows grow a little above
  100%; a word too long for its place is cut short with an ellipsis, as it is in a language with
  longer words. At a large size, the *Name below* **Dashboard tile layout** gives long tile names more
  room. A new size shows at once. Under Look, below Font, also **Screen text size** in Home Assistant.
- **Skin** (Show, Spot and the Panel app; Settings → Display → Look, or **Screen skin** in Home
  Assistant): a whole look over the theme and the font. The Panel app wears skins as the Show does. On
  the Spot a skin brings its colors, font and filter; the frames, backdrops and the eye drawn around
  the clock are the Show's. The theme and custom colors you chose, and your font when the skin has
  its own, are kept for when the skin is taken off, and their rows say so. The red night clock stays
  red under any skin, and on the Spot so do the muted ring and the camera's mark: while one of them is
  up, E-ink's paper-and-ink filter is off. On the Show it's the same for the "microphone off" pill at
  the top (on the Skylight and tablets, which have no red mute light to say it) and the red Talk button while a camera's Talk is on: while either is on the screen, the
  filter is off. **Big and plain** is white on black with yellow for what stands out, in Inter, with
  nothing behind the clock: the easiest to read across a room. **Control room** is near-white on dark
  gray with green, inside a thin console frame with three status lights at the top left. **Prairie**
  is a sunrise over the Nebraska Sandhills behind the home clock (a public domain U.S. Fish and
  Wildlife Service photo, darkened so the words stay clear), warm white with wheat gold. **Earthrise**
  is the Earth rising over the Moon, Apollo 8's photo (NASA, public domain), white with the Earth's blue,
  the Moon's ground darkened under the date. All four keep their words at 7:1 contrast or more. **LCARS** is a starship console: black, with orange,
  peach, lavender and blue, the tall narrow Antonio font, and the console's frame of elbows and colored
  bars around the home clock. **E-ink** is ink on paper, and photos turn black and white.
  **Synthwave** is a neon sunset over a grid, the sun only behind a clock in the middle. **HAL 9000** is
  black and red with the computer's eye at the top right (not behind the Overlap style, whose figures
  reach into that corner). **Commodore 64** is the home computer's blue screen in its light blue
  border, in an 8 by 8 pixel font drawn in its style: the home clock is its start-up screen, the
  banner, READY., the time as PRINT TI$ answers it in big characters, the date and weather, a line for
  each timer and the next alarm, and the cursor blinking as the computer's does (it redraws the screen
  three times a second for that). The border is thin and even all round, and the screen fills the
  rest; the characters are always a whole number of the panel's pixels, so they stay sharp and square,
  with more columns on a wide panel and the clock as big as fits. **TECHO5
  BASIC** is the same screen with TECHO5's banner: the version running, the device's memory and how
  much of it is free. On the Spot both bring their colors and font. On the turn screens a skin brings
  its ground and colors too, except at
  night. **Field notes** is dark ink on cream paper with a blue accent, in Google Sans Flex. A skin an add-on
  offers is in the same list, after the built-in ones. **None** puts back the theme and font you chose. It costs a little time on each frame.
  Pip-Boy, Amber terminal, Matrix, Blueprint and Game Boy were taken out in v1.6.9, being hard to read
  on some screens: a screen that wore Pip-Boy, Amber terminal or Matrix wears Control room, Blueprint
  Prairie, and Game Boy Big and plain.
- **Swipe between clock styles**: on by default. Turn it off (setup page, Screen, or the
  switch in Home Assistant) so a swipe across the clock leaves its style alone. It's off whenever
  **Tap on the clock** is *Nothing*, too.
- **Faces in swipe rotation** (setup page, Screen tab): choose which built-in clock styles and
  installed add-on home faces take part in a swipe across the clock (and in auto-cycle), and set
  their order with the **Up** and **Down** buttons. By default every installed face takes part in
  the usual order. Faces that are later removed are skipped, and newly installed add-on faces are
  added at the end. If the current face is unticked, it stays on screen until you swipe, which goes
  to the first ticked face.
- **Auto-cycle through the chosen faces** (setup page, Screen tab, or the **Auto-cycle faces**
  switch under Settings → Display): off by default. Turn it on and type how many seconds each face
  stays up: 10 seconds at least, 30 seconds when it is turned on without a number typed. Auto-cycle
  steps through the ticked faces in order. It pauses during a voice turn, sheet,
  alarm or timer ring, Now Playing or any overlay, and while the screen is off or dimmed to the
  night light, and never wakes the screen. Home Assistant's **Clock style** select and the setup
  page keep showing your saved face while auto-cycle displays another one, so nothing is written to
  flash on each step; a swipe across the clock while auto-cycle is on turns to the next face the
  same way, showing it without saving it, and the cycle keeps stepping from there. A device that
  had auto-cycle on with one of the old minute intervals keeps it, at the same pace counted in
  seconds.
- **Swipe for volume**: on by default. Turn it off (setup page, Screen, or the switch in Home
  Assistant) so a swipe up or down on the clock, now playing, the weather or the Bluetooth page leaves
  the volume alone (on now playing following another player, that player's volume: see **Now playing
  follows**), for a screen that hands keep brushing. The volume buttons still work, and so do
  the swipe down from the top for Settings and the swipe up from the bottom for the Deck.
- **World clock places** (setup page, Screen tab): the World style's places, as time zone
  names with commas between them, like `America/Chicago, Europe/Paris, Asia/Tokyo`. Up to three; the
  Spot shows the first two. Leave it empty for New York, London and Tokyo.
- **Answer time** (Settings → Display → Pop-ups, or **Answer time on screen** in Home Assistant): how
  long a voice turn's words stay on the screen once it is over: 5 seconds (the default), 10 or
  20 seconds, or until tapped. A tap clears them at any length.
- **Now playing layout** (Display → Home screen). **Classic** is the default. **Modern** puts
  square artwork beside the track details and transport controls on rectangular screens with room
  for the layout. It takes effect immediately and is saved across restarts. Elapsed time and duration
  appear with a bar when the source reports both, as Music Assistant over Sendspin and DLNA can: under
  the song on Modern, beside the line above the song on Classic. Tap the bar, or slide a finger along
  it, to move within the song, for a Music Assistant track on this device's queue (it needs the Music
  Assistant token on the setup page) and a DLNA song that can be moved through (see
  [DLNA](#dlna-next-and-previous)). For anything else, Spotify Connect and AirPlay included, the bar
  only shows where the song is. This setting applies to the full page.
- **Now playing** (the full page, or a strip over the clock). Once the music is
  paused or stopped for 30 seconds, the full page goes by itself: to the strip when the setting uses
  one, otherwise back to the clock, or to the dashboard when **Dashboard when idle** is on (the Spot
  has no strip, so its clock face). A strip left by the page going by itself goes too once the music
  has been paused for 10 minutes. The track is still held
  for half an hour, so play picks it up again and the page comes back. A page you bring back while it
  is paused, with the clock's word for the music or a tap on the strip's song, stays another 30 seconds.
- **Theme** (Show): a preset, or **Custom colors** of your own. On the screen, tap a color for each part.
  On the setup page's Screen tab, **Themes**, each of the five colors has a color picker and a
  `#rrggbb` box; they start from the theme the screen wears now. **Match the accent** fills in the
  ground, text, dim text and rules from the accent's hue, for a dark or a light theme, and you can
  change any of them after. The dark and light themes each keep a Custom of their own.
- **Theme mode** (Show): the screen has a dark theme (the Theme it always had) and a light theme
  (*Paper* until you choose another), both set on the setup page. *Dark*, the default, wears the dark
  theme as before. *Light* wears the light one. *Auto* follows the light sensor: the light theme in a
  lit room, the dark one in a dim room, once the room has stayed that way about a minute. In Home
  Assistant: **Theme mode** (*Dark*, *Light*, *Auto*), **Theme** (the dark theme) and **Light theme**;
  neither theme select changes when the mode does. On the screen, Settings → Display → Theme sets the
  theme it is wearing. The night clock keeps its own look.
- **Tap on the clock** (Show and Spot): *Assist*, as it always was, *Dashboard* to open the
  dashboard, *Deck* to open TECHO5 Deck (Show only; until a deck has buttons, a tap still starts
  Assist), or *Nothing*, for a panel you only talk to. On a TECHO5 Panel tablet there is also
  *Apps*, which opens the list of the tablet's other apps over the clock (behind the settings lock
  when it's on).
  A tap on an empty spot of an add-on's home face does the same; its buttons keep their own taps.
  A voice request under way still takes the tap. On the Spot, a long press still opens the ring
  menu, whichever you pick. Also on the setup page's Screen tab. See
  [Dashboards](dashboards.md) for the rest of a panel setup.
- **TECHO5 Deck** (Show): pages of buttons for OBS Studio, opened with a swipe up from the bottom
  edge of the clock. Set up on the setup page's Screen tab. See [TECHO5 Deck](deck.md).
- **Video** (Show and Spot): videos full screen from Home Assistant's `play_video` action and, with **DLNA
  video** on, from DLNA apps. Off on a new device. On the setup page's Screen tab. See
  [Video](video.md).
- **Screen language** (Settings → General): the language of the screen. German, Catalan, Dutch, French, Galician,
  Italian, Japanese, Polish, Romanian, Spanish, Turkish and Valencian translate the whole screen, settings included (Dutch
  almost all of it). Portuguese, Russian and Lithuanian write the clock's day and date, the forecast's days, the weather's
  words and the alarm after the date; the rest stays in English, as with *Match all* or *English*.
  Untranslated messages fall back to English ([how far each language is](translating.md)). The setup
  page follows it too. It also picks which words the screen listens for. It
  doesn't change what the assistant understands or says, which is set by Home Assistant's pipeline.
  A device set to Valencian back when that was the only Catalan keeps it: the saved choice moves to
  Valencian's own key once, and the device says once that Catalan can be chosen now.
- **Turn screen**: how a voice request looks. This one is on the Spot too. An answer too long for the
  screen is shown a page at a time, turning as the voice reads it. **Classic** is the words,
  **Wave** is glowing lines, **Bars** is an LED-style equalizer, **VU meters** are two moving-needle
  meters, **Orb** is a ball of light (cool while it listens, violet while it thinks, warm while it
  answers) and **HAL 9000** is the computer's red eye, all moving with the voice. **Face** is a little
  face of glowing strokes with the words beside it (under it on the Spot): wide eyes while it listens,
  a squint and a sideways mouth while it thinks, a mouth moving with the answer, and smiling eyes after
  ([see it move](screenshots/turn-face.gif)). **Cue light** leaves
  the screen as it is (the clock, the dashboard, the music, the photos, an add-on's page, the night clock) and shows the
  request as a light along the top edge instead, with a microphone on it while the device listens: it
  breathes while the device listens, runs while it thinks and stays on while it answers. On the Spot
  it's the rim. **Cue and captions** adds what was heard and the answer as captions at the bottom of
  the screen, up to four lines (three on the Spot), cut with "…" if the answer is longer. They sit
  above the music strip, the Now Playing buttons and the Tessera page's dots rather than over them.
  **Rainbow** (the Show; not the Spot or the Panel app) is a cue too: a glow of
  pinks, violets, blues and oranges round the whole edge of the screen that moves with the voice,
  along the top and bottom only while the device thinks, and what was heard and the answer on a card
  of frosted glass a little above the middle. An answer longer than the card's four lines scrolls up
  through it as it is said, and stays on its last lines once it is; a very long one is cut after 40
  lines, which stay on the card while the voice says the rest. A request opens with a gold globe at
  the right edge and a wave of pink crossing the screen. During night hours it is Cue and captions
  instead (red over the night clock), so the colors don't light the room.
  The screen under a cue keeps working: a tap there does what it always does, and a tap on the
  captions (or Rainbow's card) puts them away. Stop a request by voice or with the stop word. A page
  with buttons to answer (a call, a ringing alarm, the settings, a camera) gets neither the light nor
  captions over it. When an add-on opens its page in answer to a voice turn (such as a picker list
  answering a voice search), that page shows right away under every Turn screen: cue screens leave it
  up as usual, page-replacing screens draw their picture and captions over it, and taps go straight to
  the page. A follow-up question about it is drawn over it the same way; a new request later waits
  in front of it as usual. A page that shows what an answer is about has page-replacing screens draw only
  their light over it, and any new request takes the screen from it.
- **Timers** (Show; **Timers on the clock** in Home Assistant): how running timers show on the clock.
  **Line** is the soonest under the date with a thin bar, as before. **Ring** is a ring for each (up
  to three) that empties as it runs, and on the Analog style a wedge on the dial from the minute hand
  to where it will be when the soonest ends. **Corner** is a small badge at the top right, so the
  clock keeps the whole screen. **Banner** is a card for each across the foot. **Big** puts the
  soonest's countdown in place of the clock, with the time of day under it. A finished timer rings
  the same way in every style. A tap on the timers, in any style, opens **Alarms & Timers**, which
  lists every running timer, those past the "+1" included, each with **Stop**. A timer set by voice is
  Home Assistant's, and has Stop there when the device has its Home Assistant token (the one the drawn
  dashboards use) and Home Assistant is 2026.12 or later, which keeps each device's voice timers in a
  timer list of its own; otherwise it shows "From Home Assistant" and is stopped by voice or in Home
  Assistant. The Spot's **Alarms & Timers** card has the same Stop for voice timers.
- **Subtle mute ring** (Spot, under Settings → **Display**, on the setup page's Screen tab, and in Home
  Assistant): the red ring shown while the microphones are muted is drawn thin and in a dimmer red, so it
  doesn't light up a dark room.
- **Show Microphone off** (Show, ThinkSmart and Spot, under Settings → **Display**, on the setup page's
  Screen tab, and in Home Assistant as `switch.<node>_show_microphone_off`, on at first): while the
  microphones are muted, a red **Microphone off** pill sits at the top of a Show's screen and
  **MICROPHONE OFF** sits over the Spot's clock. Turn the switch off to leave that to the red light on a
  Show's mute button or to the Spot's red mute ring, which says it already; a lost Wi-Fi or Home
  Assistant is still shown. The night clock never shows the pill either way. On the Show 5, the
  1st gen Show 8 and the 2nd gen Show 8 on TECHO5's kernel, a mute from Home Assistant or the screen doesn't light the
  red light, so the pill always shows for it ([The microphone mute](install.md#the-microphone-mute)).
  The Panel app has no mute light, so it always shows it and doesn't have the switch.
- **Camera dot** (Spot, in Home Assistant): **Whenever the camera runs** (the default) lights the green
  dot at the top of the rim for presence and person detection too, which stay on the device. **Only when
  watched** lights it only while a picture leaves the device: a stream, a camera page, or Home
  Assistant's camera entity, a live view or a snapshot.
- **Idle ring** (Spot, in Home Assistant): the gray ring around the screen while nothing else is on it.
  Turn it off for a dashboard or a clock without it. Mute, listening, replies, timers and Bluetooth
  pairing still show on the rim.

### Dashboards

Show a Home Assistant dashboard on a Show, a Spot, a Skylight or a Panel — drawn on the device,
streamed through dashcast, or laid out in Tessera. See [Dashboards](dashboards.md) for the full
setup.

**Opening one view in another mode.** You do not need to change the saved **Dashboard** setting to
mix modes (for example, keeping a fast Drawn dashboard as your main screen while opening one custom
card view in Streamed mode). Call [`esphome.<node>_dashboard_show_view`](actions.md#show-or-hide-the-dashboard)
with `path` and `mode` (`drawn`, `streamed` or `tessera`):

- The view opens in that mode without changing your saved **Dashboard** setting or path. Only one
  renderer runs at a time; leaving the view closes it and restores the saved mode.
- When `mode` differs from your saved mode (and your saved mode is not **Off**), the view is a
  **secondary view** with a **two-level swipe**: swiping in from the left edge (or tapping the
  handle; on a Spot, picking **Clock** in the ring menu) returns to your saved dashboard first, and
  a second swipe goes back to the clock. Calling `dashboard_show_view` with `mode` again replaces the
  secondary view (always one level, never a stack). `dashboard_hide`, "go home" and **Dashboard
  returns to the clock after** end the secondary view and go straight back to the clock. If your
  saved mode is **Off**, a single swipe goes straight to the clock.
- A dashboard card can call the action directly with no script in between — for example, a Mushroom
  card on a Drawn dashboard opening a Streamed view:

```yaml
type: custom:mushroom-template-card
primary: Second view
icon: mdi:view-dashboard
tap_action:
  action: perform-action
  perform_action: esphome.office_dashboard_show_view
  data:
    path: dashboard-example/second-view
    mode: streamed
```

### Calendar

The calendar page opens from the date under the clock. Under Settings → **Display** → **Calendar**,
once a calendar is shown, and on the setup page's Screen tab. Each is also in Home
Assistant.

- **Opens on**: the view the date opens, and the voice assistant and `calendar_show` too: *Month*
  (the default), *Week*, *Day* (today) or *Coming up*. *Week* opens the month while Week view is off.
  The next event on the clock still opens its own day.
- **Day timeline**: a day on its hours, with the day's weather, the now line on today, ‹ › and a
  swipe for the day before or after. Off shows the day as a list.
- **Coming up, one line each**: one line per event, each day with its weather.
- **Month details**: *Full* shows start times and the coming week's weather on the month, and event
  icons on screens bigger than the Show 5. *Simple* shows events of several days as spanning bars,
  the past days dimmed and today's number in a pill, and the rest as bars. It starts at Full on the
  Show 8 and bigger, Simple on the Show 5.
- **Event icons**: a small picture before a title like "Birthday", "Trash day" or "Dentist".
- **Countdowns**: "in 25 min" on today's events.
- **Week view**: seven days on their hours, and a Day, Week and Month switch over the month. It
  starts on for the Show 8 and bigger, off for the Show 5.
- **Week starts Monday**: the month's rows and the week's days start on Monday. Off by default, so
  the week starts on Sunday.
- **Calendar chips**: *Normal* (the default) or *Small*: with Small, the calendars' names over the
  month stay at the header line's smaller size on rows of their own too, so many calendars take less
  of the month.
- **Next up on the clock**: the next event at the foot of the clock, with its countdown, when the
  glance strip has nothing else to show. A tap opens its day.
- **Next up within**: how far ahead the next event on the clock looks, and the one after it: *Today
  or 12 hours* (the default: an event that is on, starts any time today or starts within 12 hours),
  or *1 hour*, *3 hours*, *6 hours* or *12 hours*. An event that is already on always counts.
- **Dashboard events**: which events the Dashboard clock style lists: *Coming week* (the default) or
  *Today only*. With nothing left today, the list says "Nothing else today" (or "Nothing today" on a
  day that had no events at all).
- **Weather in the calendar**: the forecast on the days.

**Calendars from Home Assistant.** Every calendar Home Assistant already has is offered here, with
nothing more to set up on the device: Google Calendar, CalDAV (iCloud and others), Microsoft 365, a
Remote Calendar, its own Local Calendar, each a `calendar.` entity. Pick them under Settings →
**General** → **Calendars**, or with the
[`calendar_sources` action](actions.md#choose-the-calendars-shown). Each device keeps its own list, so a
desk can show one person's calendar and the kitchen the family's. The device reads them with the
token from [step 1](#1-give-the-device-access-to-home-assistant); no calendar password is ever on it.

**Calendars from a link.** A calendar that isn't in Home Assistant can be added by its iCal
address, on the setup page's **System** tab, under **Calendars from a link**: a name and
the address. Google Calendar has it under Settings, the calendar, **Secret address in iCal format**;
iCloud gives a link when you share a calendar as a **Public Calendar**; Outlook has **Publish a
calendar** under Settings, Calendar, Shared calendars (the ICS link). Anyone with the address can
read the calendar, so the page never shows it again. The device reads it itself every 15 minutes.

Sharing Week view or Month details from a big screen sets that value on a linked Show 5 too, as if
it had been chosen there.

With more than one calendar, the chips over the month turn a calendar off or on for this screen:
its events leave every view, the clock and its event pop-ups. With many calendars, "+N" opens a list
of them all. That choice stays on the device: it isn't shared or saved in a settings file.

### To-do and shopping lists

The Show, the Skylight and the Panel app can show Home Assistant's to-do lists: the Shopping List
integration, Local To-do, Google Tasks, Todoist, anything that makes a `todo.` entity. They are off
until you choose lists. Pick them on the setup page's **Screen** tab, under **To-do
lists**, or with the [`todo_lists` action](actions.md#choose-the-to-do-lists-shown). Each device keeps
its own, so the kitchen can show the shopping list and a desk the chores.

Once a list is chosen the drawer (swipe in from the right edge) has a **To-do** tab: each list is a
heading with its open items under it. A tap on an item marks it done in Home Assistant, and it leaves
the list. Items already done aren't shown. The tab reads each list from Home Assistant with the token
from [step 1](#1-give-the-device-access-to-home-assistant), reads it again when Home Assistant says it
changed, and at least once a minute while it is open. The
[`todo_show` action](actions.md#show-the-to-do-lists) opens it from an automation.

By voice, with Home Assistant's Assist, "add milk to the shopping list" already works: Assist handles
its lists itself, and nothing here is needed. With the
[voice assistant without Home Assistant](#voice-without-home-assistant) the device has the same two
requests of its own, for the lists chosen here: "add milk to the shopping list", and "what's on the
shopping list". Name the list as Home Assistant does ("shopping" finds "Shopping List"); with one list
chosen the name can be left out.

### Fonts of your own

The screen's fonts draw Latin letters, and Go adds Greek and Cyrillic. Words in other scripts, such as
a Korean song title or a Japanese calendar event, show as boxes. A Show or a Spot whose screen language is
Japanese downloads a Japanese font of its own (kana and the everyday kanji, about 0.6 MB) into the fonts
folder, so most Japanese draws there with nothing added. A font of your own fills that in: the
screen draws any character its font and Go don't have from it. Each one that works is also offered at the end of **Font**, above, to draw the whole screen.

Emoji need nothing of your own. The first time the screen has an emoji to draw (in a calendar event,
a notification or a song title, say), the Show or Spot downloads Microsoft's Fluent Emoji and Google's
Noto Emoji, about 1 MB together, into the fonts folder, and draws emoji in color from then on (Noto
draws the few Fluent lacks, in black and white; the night clock draws them in its red). They're drawn a character at a time: a family shows as its people side by side, a flag as its
two letters, and a skin tone is left out. A font of your own that has emoji is used instead.

On the setup page's Screen tab, under **Fonts of your own**, choose a `.ttf`, `.otf` or
`.ttc` file to send it to the device, and use **Remove** to delete one. Or put the file in the
device's fonts folder over SSH ([Set the SSH authorized keys](actions.md#set-the-ssh-authorized-keys)):
`/data/misc/techo5/fonts`. The Echo Dot has no screen and no fonts folder.

- [Noto Sans CJK](https://github.com/notofonts/noto-cjk) has Korean, Chinese and Japanese. Use one of
  its static fonts (`Sans/OTF/Korean/NotoSansCJKkr-Regular.otf` and the like, about 16 MB), not a
  variable font: a variable font is drawn at its default weight, which is often the thinnest.
- A file can be at most 32 MB, and the fonts together 96 MB. Up to 8 fonts are used, tried in the
  order of their file names, so name them `1-korean.otf`, `2-japanese.otf` to choose.
- From a collection (`.ttc`) the first font is used.
- A font is read from the device's storage as letters are drawn, not loaded into memory whole.
- A new, replaced or removed font shows within a few seconds, with no restart. A file that isn't a
  font the device can draw is left unused, and so is one that goes wrong while drawing; the setup page
  lists it and says why.

### Presence and gestures

- **Presence detection** (Show and Spot, off by default; Settings → Display → Presence, or the
  **Presence detection** switch in Home Assistant): the camera notices somebody moving near the device.
  Home Assistant gets a **Motion** sensor (motion) for automations. It sees movement, not somebody
  sitting still, and turns off 90 seconds after the last movement. **Presence sensitivity** (1 to
  100, 50 to start with) sets how much has to move: above 50 it also counts smaller changes, so
  somebody across the room is seen, at the cost of more false triggers. It was named Presence before; on
  a device already set up its entity ID still ends in `_presence`, so automations keep working.
  **Screen off when nobody is near** (5 minutes to start with, or Never) puts the screen out once the
  room has been empty that long and lights it again when somebody comes near. Never at night, and never during a conversation,
  a call, an alarm or with the settings open. The wake word lights it too, even when the camera can't
  see who said it, and it goes out again after the same wait once nobody is seen. Nothing the camera sees is kept or sent: a couple of
  times a second the newest frame is compared with the last as a small grid of brightness, on the
  device. The mute button and the lens shutter stop it, and then the screen is left as it is. On a
  Show 8 or 1st gen Show 5 with a boot image older than v1.0.1, a quick tap of the mute button to
  unmute leaves the camera switched off inside Amazon's kernel: **hold the mute button for a second**
  (it chimes and stays unmuted; if it mutes instead, tap it to unmute) and the camera, presence and
  camera stills come back, or restart.
  The v1.0.1 boot image fixes it ([updating the boot image](install.md#updating-the-boot-image)); with
  it, holding the button mutes like a tap. The 2nd gen Show 5 is not affected.
- **Presence detection on the Echo Dot 4th and 5th gen** (off by default; the same switch, sensor and
  sensitivity in Home Assistant): the Dot plays a tone too high to hear and listens for somebody moving
  in the room. **Motion** turns off 30 seconds after the last movement. Nothing is measured while the
  Dot plays anything else. Keep it away from things that move air: with several computers a few feet
  away, their fans held Motion on all the time, and the same Dot worked as it should in a quiet room.
- **Person detection** (Show and Spot, off by default; the **Person detection** switch in
  Home Assistant, which works only with Presence detection on): tells a person from anything else
  that moves, such as a curtain, a pet or the light changing, and can see somebody sitting still.
  While it is on, a small model looks at the middle square of the camera's picture every second and a
  half, whether anything moved or not, as 96 by 96 shades of gray, on the device, and Home Assistant
  gets a **Person** sensor (occupancy). It turns on when the last three looks score 0.6 or more on
  average, where 1 is surely a person, and stays on for a minute after the last time they did.
  **Person confidence** (diagnostic, 0 to 100%) is that average; it is unknown while the switch is
  off or the camera is not watching. The model is TensorFlow's person detection example: small
  enough for these processors, and a modest judge. It often misses a person far from the camera or
  half out of the picture.
  Nothing it sees is kept or sent. The model isn't built in: the device downloads it (about 300 KB)
  the first time person detection is turned on, and keeps it. Until it has arrived, the **Person**
  sensor stays off; the screen goes by presence detection's own motion either way, so it is never
  put out for want of the model.
- **Gestures** (Show and Spot, off by default; the **Gestures** switch in Home
  Assistant): cover the camera with your palm, hand on or almost on the lens, for half a second to
  three seconds. It stops a ringing alarm or timer, and Home Assistant gets an `esphome.techo5_gesture`
  event (`gesture: cover`, `device`) for automations. A hand held a few inches away is not counted:
  the camera cannot tell it from somebody leaning in. On the Spot, hold it for a second or two, and the
  room needs some light: in a dark room it can't see a cover, and in a dim one it may miss some. While
  Gestures is on the camera looks eight times a second, which costs a little more than presence alone.
- **Clap gesture** (every device, off by default; the **Clap gesture** switch in Home
  Assistant): two sharp claps 0.15 to 0.7 seconds apart, then quiet, send Home Assistant an
  `esphome.techo5_gesture` event with `gesture: double_clap` and the `device`, for an automation to
  act on. One clap, applause, a knock at the door, a door, footsteps or somebody talking is not two
  claps. It does not listen while the device plays music or a sound of its own, rings, or is in a
  request or a call. Only the event leaves the device: one microphone is read on it, as the wake
  word already reads them.
  - **Clap sensitivity** (Home Assistant, Normal by default): **Strict** for a room where a phone
    set down or two knocks on a hard desk pass for a double clap. It wants louder claps, brighter
    ones and two that match more closely, so clap a little harder.
  - The event also carries what the two claps measured, for an automation to leave out what isn't
    a clap in your room: `first_db` and `second_db` (how far each rose over the room, in dB),
    `first_brightness` and `second_brightness` (Normal wants 0.5 or more, Strict 0.8) and
    `apart_ms`. Watch a few real claps and a few false ones in Developer tools, Events, listening
    to `esphome.techo5_gesture`, then add a condition with a number between the two, such as
    `{{ trigger.event.data.first_brightness | float(0) >= 0.9 }}`.
- **Hold on the clock** (Show, off by default; the **Hold on the clock** switch in Home Assistant):
  a finger held on the clock for half a second sends the same event with `gesture: hold`. Only on
  the clock itself, with nothing else on the screen (not over the screensaver, a card or the night
  clock): every other page keeps its taps as they are. With it on, a slow tap on the clock is a
  hold, so tap quickly to open what a tap opens. The clock shows **OK** in its middle for a moment
  when a hold has been sent.
- **Touched** (Show, Spot and Panel; always there): a binary sensor in Home Assistant that is on
  while somebody uses the screen. It comes on as a finger lands, anywhere and for anything, a tap
  that only lights a dark screen too, stays on while a finger is down, and goes off 30 seconds after
  the last one lifted, so tapping on keeps it on. An automation that puts the screen out after a
  while can wait for it: `binary_sensor.<node>_touched` off `for:` 5 minutes. It says only
  that the screen was touched, not where. To dim rather than put it out, the automation presses
  **Dim screen** instead: the device brings the screen back up at the next touch or turn by itself,
  so nothing has to undo it.

## 7. Voice

To have an AI answer, start with [Talking to an AI on your Echo](ai-quick-start.md).

**Speaker gain** is an optional speaker boost on Echo Dot (2nd, 3rd and 5th gen), Echo 2nd gen,
Echo Spot, Show 5 2nd gen units with a TI TAS5805M (or mainline amplifier volume), and Show 8 2nd gen.
It appears beside the speaker controls in Settings → **Sound** (on devices with a screen), on the setup
page under **Speaker and voice**, and in Home Assistant's **Playback** configuration. Other Show units
do not offer it. The setting is saved and restored before audio starts, including
after reboots and software updates.

The default is **0 dB**, the amplifier's normal gain. Choose 0 to reset it, or raise it in
1 dB steps up to +6 dB. This boosts all internal-speaker audio, including voice, music and
alarms; the usual volume and night volume still work. Higher gain can distort or crackle,
especially at high volume or with raised bass or treble. Start low and reduce the boost if
that happens; +6 dB is a setting limit, not a guarantee of clean output on every track.

**Louder top volume** (Echo Dot 2nd gen only; off by default; the setup page under **Speaker and
voice**, and the **Louder top volume** switch in Home Assistant) makes the top of the volume range
louder: steps 0 to 16 are unchanged, and the steps above go into the speaker's tuning hotter, up to
8 dB at step 30. Like Speaker gain, it can distort on some music at the top steps; turn it off if it
does.

**Headphone jack sleeps when idle** (devices with a headphone jack, which leaves out the Echo Input:
its line out is its speaker; off by default; the setup page under **Speaker and voice**, and the
switch in Home Assistant's **Playback** configuration) switches the jack's output off after 10
seconds of silence and back on before the next sound. Powered speakers on the jack then stay quiet
between sounds instead of hissing. The cost is a small pop each time the output switches off and on,
and the first sound after a quiet spell starts a quarter of a second or more later; music played in
sync with other rooms keeps its place and is missing that first moment instead. It acts only while
the jack alone is playing (**Headphones / AUX**, or **Automatic** with something plugged in), not
with **Speaker and headphones**.

**Louder speech** (off by default; Settings → **Sound**, the setup page under **Speaker and
voice**, and the **Louder speech** switch in Home Assistant) compresses replies and announcements on
their way to the speaker: the quiet parts of words come up by 8 dB and the loud ones by less, about
3 to 5 dB louder on average, with the peaks held under full scale.
Music, alarms, the intercom, and what is sent for transcription or into a call are not
changed. It works on every device with Speaker gain or without it.

On the **Echo Dot (2nd gen) and the Echo (2nd gen)**, **Speaker gain** raises the speaker driver
in the audio chip, in Home Assistant's **Playback** configuration and on the setup page (the Dot
has no screen). It is off (0 dB) by default. Each dB is added at every volume step, most
noticeable near the top. It applies to the speaker only: the headphone jack and Bluetooth speakers are not changed.
High settings can distort, and they make the wake word harder to catch over loud music, since
the music reaching the microphones is louder too.

Under Settings → **Sound**, or on the device's Assist satellite in Home Assistant:

- **Wake word**: Okay Nabu, Hey Jarvis, Alexa and others. Choosing none is fine if you only want
  the screen and music. Okay Nabu, Hey Jarvis, Hey Mycroft and Alexa run on microWakeWord and cost
  little. The other seven (Computer, Jarvis, Hey Friday, GLaDOS, HAL, Marvin and Home
  Assistant) run on openWakeWord, which takes about seven times the processor time: around three
  quarters of a core on an Echo Dot, Echo 2nd gen or Spot, against about a tenth. They work, with less
  headroom for everything else, so on those devices pick one of the first four if any of them suits.
  Does **Hey Jarvis** miss a high voice? See
  [Hey Jarvis and high voices](#hey-jarvis-and-high-voices).
  Small children the device rarely hears? Try [Alexa with Amazon's own engine](#alexa-with-amazons-own-engine).
  It fixed that for one family's 5-year-old ([#1471](https://github.com/HuskerMinion/techo5/issues/1471)).
- **Wake word threshold** (0.5 to 0.99): the score the wake word has to reach. Higher wakes by
  mistake less often; lower hears you more easily. If it wakes by mistake, raise it a step at a time
  (0.90, 0.93, 0.95) and watch **Last wake score** on the device in Home Assistant: a false wake that
  scored 0.91 is gone at 0.93. The setup page shows the scores as they come too
  ([Watching the wake word scores](#watching-the-wake-word-scores)). Called Wake word sensitivity
  before v1.2.8.
- **Wake word threshold (playing)** (0.5 to 0.99): the wake word's separate cutoff while the speaker
  plays and echo cancellation is active, a ringing timer or alarm included. Until you change it, the device keeps the old behavior:
  0.10 below the normal threshold, but no lower than 0.50. Once set, it is independent of the
  normal threshold. The screen sets the first wake word; Home Assistant has one for each assistant.
- **Wake word on Home Assistant** and **Confirm wake with Home Assistant** (both off by default, under the device's microphone settings in Home Assistant):
  let Home Assistant's own wake word engine listen as well as the device, or check a wake the device
  wasn't sure of. See [Wake word on Home Assistant](#wake-word-on-home-assistant) below.
- **Wake**, a button for each wake word, and **Cancel request**, in Home Assistant. Wake starts
  listening for that assistant, as its wake word would. Cancel request ends a request that is
  running, listening, thinking or replying, as a tap on the action button does, and with it
  anything else playing at that moment, like an announcement. With no request running it does
  nothing. The device's Assist satellite says whether one is running, so a tile can show it and start
  or stop it.
- **Wake word effect**, **Thinking effect** and **Replying effect**, for each wake word in Home
  Assistant, on the Dot: what the ring shows while the device listens, waits on an answer and
  replies. An automation can show another for the step a request is in, without changing these, with
  [`voice_effect`](actions.md#show-an-effect-on-the-ring-during-a-request).
- **Quiet hours** and **Do not disturb**. Pick one of the listed quiet hours, or **Custom** for your own start
  and end: on the screen, on the setup page (Sound), or with **Quiet hours start** and **Quiet hours end** in
  Home Assistant, to the quarter hour. On a Dot, use the setup page or Home Assistant. Setting a start or an
  end turns quiet hours on; **Off** turns them off.

**End of speech pause** (0.6 to 2 seconds, 0.6 by default; the device's microphone settings in Home
Assistant, beside **End of speech on the device**) is how long you have to stay quiet before the
device takes you as finished. If a pause to think cuts your request off, raise it a few tenths at a
time. A longer pause means a television or other voices in the room, when one of their words falls
into it, keep a turn going longer. With Home Assistant, it applies after a wake word with **End of
speech on the device** on; Home Assistant decides for a follow-up. Home Assistant also ends a turn
itself, after 0.7 seconds of quiet by default, so for a longer pause here set the device's **Finished
speaking detection** to **Relaxed**, 1.25 seconds. In a quiet room nothing longer than that has an
effect with Home Assistant. With realtime voice and voice without Home Assistant it applies to every
turn.

**Microphone pre-roll with wake sound** is a switch in Home Assistant (the device's microphone
settings), off by default, for a request said in one breath with the wake word. With a wake sound, a request starts
where the wake word was heard, so the end of the word stays out of it. The device hears the word a
moment after it ends, though, and the first syllables of a request said without any break can fall
before that moment and be lost. Turn this on to reach back a quarter of a second further, as a request
with no wake sound does. It only takes effect with **Microphone echo cancellation** on, and the end of
the wake word then reaches speech-to-text with the request.

With one of Amazon's wake words the device knows when the word ended. A request with no wake sound, or
with this switch on, then starts there instead of a quarter of a second back. The Echo 2nd gen's older
engine does not say, so there it stays a quarter of a second.

On the setup page (Sound) or in Home Assistant, **Night volume** turns the device down to that
level as quiet hours start, if it is louder, and back to where it was as they end. Turned up or down
during the night, it stays where it was put. Changing Night volume during the night moves the device to
the new level, and 0 (no night volume) puts it straight back. A muted device stays muted. Alarms and
timers keep their own **Ring volume**. The Spotify app's volume slider moves down with the device when
night volume turns it down, and during quiet hours it cannot turn the device up past the night volume.
The Music Assistant volume slider cannot turn the device up past the night volume during quiet hours
either, but it does not move when night volume turns the device down.
A DLNA app cannot turn the device up past the night volume during quiet hours either.

### Voice volume and call volume

The device's **volume** is what the buttons, the **Volume** slider (`0` to `30`) on the device's Controls card, and Home Assistant's media player move, and it is what music
plays at. Two more levels sit beside it, as steps from the volume (the same 30 steps), so a home can have
quiet replies over loud music, or the other way round.

- **Voice volume** is for the assistant: replies, announcements (`tts.speak` and the announce action) and
  what the device says. Never music, and not a camera's own sound, which plays at the volume.
- **Call volume** is for the intercom and phone calls.

Both are set in Settings → **Sound** on the device, on the setup page (Sound) and as number
entities in Home Assistant. **0 is the same as the volume**, which is how a device plays that never
touched them, so nothing changes until you do. -5 is five steps quieter than the volume, 5 is five steps
louder. They move with the volume: turn the music up and the replies and calls go up with it, keeping
the gap. A muted device, or one at volume 0, is silent. In quiet hours a raise stops at the night volume
(or where the volume already is, if somebody turned it up past that); lowering is never held back. A
call volume of -30 makes calls inaudible, so keep it above that where calls matter. They are saved over
a restart, are in a settings file, and are not shared between devices, since how loud a room wants them
depends on the room. Music stays on the volume itself. Alarms and
timers keep their own **Ring volume**.

### Microphone settings

These are under the device's microphone settings in Home Assistant. They work in this order on what
the microphones hear: the gain, the mixing, the echo cancellation, the noise reduction, then the
leveling. The wake word, the request sent to Home Assistant, the clips and the sensors all hear the
result, so a change here changes all of them.

- **Microphone gain** (0 to 59 dB, 20 by default, which is where Amazon ran it): the analog gain on the
  microphones' converters. Turning it up makes everything louder, the room as much as you, so it buys
  level, not a cleaner signal, and it leaves less room before a loud voice up close clips. Leveling
  (below) already brings speech up, so raise the gain only if the device misses you from across the
  room with leveling on. The Smart Clock Essential's converter has no gain to set: there it is done in
  software, with the same effect.
- **Microphone mixing**: how the microphones are combined into the one channel everything hears. **Center mic** and **All
  microphones** are always offered. **Delay and sum** is too on the Show 8s, the Spot, the Echo Dot 2nd and 3rd
  gen, the Echo 2nd gen and the Echo Input, but not on the Show 5, which has two microphones; the Echo Dot 4th
  and 5th gen offer **Superdirective beam** in its place. On the Echo Show 8 1st gen the three are:
  - **All microphones** (the default): the four averaged. No steering, so nothing to get wrong, and a
    little less of whatever only one microphone hears, like a tap on the case.
  - **Center mic**: one microphone alone. The Show 8 has no center microphone, so this is the first
    of the four.
  - **Delay and sum**: the four lined up toward whichever of six directions is loudest, then added.
    Its delays are worked out for the Echo Dot's ring of seven, not for where the Show 8's four
    microphones sit, and the difference across an array this small is under two samples, so on a
    Show 8 it comes out close to **All microphones**.

  **Beamformer** is offered only on the Echo Dot 2nd gen and the Echo 2nd gen, whose own Amazon
  coefficients it reads, and **Superdirective beam** only on the Echo Dot 5th gen and the Echo Dot 4th gen, whose microphones' places were measured (see below).
- **Microphone echo cancellation** (on by default) and **Microphone echo canceller** (**Built-in** by
  default, or **WebRTC** where the image has it): take what the device itself plays out of what the
  microphones hear, so a wake word or a request over music or a reply is heard.
- **Microphone noise reduction** (off by default): takes out the steady part of the room, like a fan,
  an air conditioner or a fridge. It learns the room's noise from the moments nobody is speaking and
  turns each band down by up to 20 dB where it hears only that noise. Speech and anything as sudden
  as speech go through. There is no strength setting. It cannot take out other voices or a television,
  which are not steady.
- **Microphone leveling** (on by default): the device's automatic gain. It brings speech toward
  -23 dBFS, by at most 27 dB, follows only sound that stands well over the room's own noise, so a quiet
  room is not raised, turns down quickly (about half a second) and up slowly (about five seconds), and
  keeps peaks under -3 dBFS. It starts at 20 dB after a restart. Turning it off and on again makes it
  start over.
- **Room sensitivity** (4 to 20 dB, 8 by default): how far over the room's noise counts as something
  happening, for what reacts to how loud the room is, like the light. It does not change what is sent
  to Home Assistant.

**What Home Assistant does with it.** The device asks Home Assistant for its own auto gain and noise
suppression on every request, and Home Assistant applies them to what it receives before
speech-to-text. On Home Assistant 2026.6 or later the device also sends each request on two channels:
one exactly as described above, and one leveled again toward the level Home Assistant's auto gain aims
for (-16 dBFS for the speech, with peaks kept under -1 dBFS, at most 24 dB more, never bringing the
room's own noise to within 20 dB of the speech). The leveling is set from the wake word before the
request is sent and carries over from one request to the next, so a short command is at that level
from its first syllable. Home Assistant picks the channel from what your speech-to-text says it
prefers: the leveled one for an engine that prefers auto gain (an engine that says nothing is taken
to, and a Wyoming engine says what its server reports), and the other for one that prefers neither,
such as Home Assistant Cloud's newer speech-to-text. There is no setting for it. Older Home Assistant gets
the one channel, as before. Only the request is leveled this way; the wake word, wake word clips and
calls are not.

**Short commands.** The device takes you as finished once it has heard you speak for at least three
tenths of a second and then heard nothing near your level for the **End of speech pause** (above). It
measures you against the loudest thing in the request so far. Without a wake sound that is usually the
end of the wake word, which reaches the request: a short command said much more softly than the wake
word can count as the pause, and the request ends that long after the word. The log line **end of speech
heard here** shows the loudest level (`peak`), the level counted as quiet (`off`), how many tenths of a
second counted as speech (`speech`) and the pause it waited for (`quiet_needed`). With a wake sound the
device starts measuring once the sound is over, so the wake word does not count. If short commands
are cut, raise **End of speech pause**, or turn **End of speech on the device** off so Home Assistant
alone decides, and set Home Assistant's **Finished speaking detection** as it suits you. If they lose
their first syllable, see **Microphone pre-roll with wake sound** above.

### External microphone processing

Home Assistant has two entities under the device's microphone settings:

- **Microphone ASP selected** (configuration select): chooses **Built-in** or **External** microphone
  processing. **Built-in** is the default. The choice is saved and restored after a restart.
- **Microphone ASP active** (diagnostic text sensor): shows which processor is actually supplying audio
  to wake word detection, speech recognition and other microphone listeners.

**Built-in** uses TECHO5's normal microphone processing. **External** requests a separately installed,
compatible audio processing helper. Choosing External does not install a helper, and a standard TECHO5
installation works without one. The helper runs as root with no sandbox isolation.

With Built-in selected, External ASP is dormant: no external helper is launched, no PCM is exchanged with
an external process, and no external audio processing is performed. The normal TECHO5 audio pipeline and
sensors continue unchanged.

When External is selected, TECHO5 starts the helper in the background. **Microphone ASP active** stays at
Built-in during startup and changes to External only after the helper is ready and has successfully
processed its first PCM frame.

Selecting External does not stop TECHO5's built-in audio processing. The normal processing pipeline
continues to run, supporting features such as the ambient noise sensor, sound direction detection and
room sensitivity measurements. Double-clap detection also continues to use the raw microphone capture
independently of the selected processor.

Only the final mono audio supplied to wake word detection, speech recognition and microphone history is
switched to External. Keeping Built-in processing running also allows TECHO5 to fall back immediately if
the external helper fails.

A malfunctioning or stuck helper can briefly interrupt listening before TECHO5 falls back to Built-in.

If the helper is missing, incompatible, fails to start or stops processing correctly, TECHO5 falls back
to Built-in. The selected value remains External, so the two entities can show different values. TECHO5
does not automatically retry a failed External attempt while the daemon continues running.

To retry manually, change **Microphone ASP selected** to Built-in, then back to External.

See [External microphone ASP](external-asp.md) for the helper interface, requirements and limitations.

On a device whose audio DSP does this work, the helper takes over the microphones instead, and there is a
gap of a few seconds when it starts or stops. See
[Capture providers](external-asp.md#capture-providers).

### The Echo Dot 5th gen's microphones

The Echo Dot 5th gen has three microphones in an L, 22.5 mm a side, under the top. Their places were
measured on a unit, so it can tell which way a voice comes from, as the Echo Dot 4th gen's four can; no other device here does. Three
things use that.

**Superdirective beam** is a choice of **Microphone mixing** (the device's microphone settings in Home
Assistant), and the Dot 5's default (the Echo Dot 4th gen keeps **All microphones**). The others are **Center mic** and **All microphones**. It
listens toward whoever spoke last and turns down sound from everywhere else, the room's reflections
included. While the device plays music or speaks, the beam stops turning and puts a null on the Dot's
own speaker, which it learns from what is being played. That is where it helps most, and the
further away you are, the more: replayed over 114 wake words said about 6 m away with the device's
own music at 0 to 65% volume, it caught 79, against 60 for Center mic. A meter away the two catch
about the same, with or without music. It costs about a fifth of one core more than Center mic. If
the wake word is harder to catch with it in your room, choose **Center mic**.

On the Echo Dot 5th gen the beam is for the wake word. What you say after it comes from the center
microphone, which makes a request over music easier to understand. In 24 requests on one Dot, with music
playing, 15% of the words came out wrong, against 28% from the beam. It uses a little more of the
processor while something plays. To use one microphone for both, choose **Center mic**. The Echo Dot 4th
gen uses the beam for both.

**Toward Talker** is a ring effect: a blue ring with a cyan arc pointing at whoever is talking, which
eases round as they move. Choose it as a **Wake word effect** (or Thinking or Replying effect) in Home
Assistant, as with any other effect. It points over music too, since the direction is found with the
device's own speaker taken out. Where the device cannot tell, it glows evenly. The Echo Pop never can, so
there it always does. On a ring set to another
color, the ring and the arc follow that color.

**Reactor** plays a whole request as one light. A spark runs from the front round both sides and closes
at the back, the ring breathes while it listens and brightens as you talk, two arcs turn against each
other while it thinks, the words of the reply roll round from the front as they are heard, and at the end
the ring goes out one light after another. Choose it as the **Wake word effect** and leave Thinking and
Replying on **Default**; chosen as one of those, it plays that part. It follows the reply itself, not the
volume, and takes the ring's color. On a Bluetooth speaker it can run a little ahead of the sound.

**Send wake word direction** (a switch under the device's microphone settings in Home Assistant, off
by default) fills **Wake word direction**: where the wake word that opened the last request came from,
in degrees clockwise from the back of the device (the power socket) seen from above. It is set as the
word is heard, before the request starts, so an automation on the request can read it, for example to
turn on the lamp on the side the person is standing. It holds until the next wake word. With the switch
off, the sensor reads unknown and the direction stays on the device. It is off by default because it
says where somebody is in the room, like **Presence detection**. A settings file never turns it on,
and neither does the remote API.

The direction is found all the time while the beam is chosen, since it steers by it. With **Center
mic** or **All microphones**, it is found only while something needs it: Send wake word direction is
on, a wake word plays Toward Talker, or a ring effect such as Room Compass is showing. Otherwise
nothing is spent on it.

### Two wake words, two assistants

The device listens for two wake words at once, and each one starts its own voice assistant. Use one
for a local assistant and the other for a cloud one, or one for each person in the house.

On the device's page in Home Assistant, the Assist satellite has an **Assistant** and a **Wake word**
for each of the two. Pick the first pair, then the second. A wake word left empty is off. The screen
and the setup page choose the first wake word; the second is chosen in Home Assistant. If you choose
the second one's word on the screen or the setup page, the two words change places; the settings
below stay with the place. If the second calls a contact, or is
answered by realtime voice or an add-on, the first word is dropped instead.

Each wake word's own settings are on a sub-device of its own in Home Assistant, **<name> assistant
1** and **<name> assistant 2**:

- **Wake**: a button that starts that assistant by hand, as its wake word would.
- **Wake word threshold**: how sure the device has to be (see above).
- **Wake word threshold (playing)**: its independent threshold during playback (see above).
- **Wake word tone**: the sound it makes when it wakes.
- **Wake word effect**, **Thinking effect** and **Replying effect**: what the ring shows (the Dot
  only: a Show or Spot has no ring). With all three set to None for both wake words, and **Ring on
  failure**, **Ring follows the room** and **Ring while muted** set to None too, a firmware update
  also leaves the ring dark: no teal chase while it installs and no teal ring through the restart.
  So does a start or restart: no walk while it waits for Home Assistant and no comet when it
  connects (a Dot that still needs setting up still breathes orange). Otherwise the update ring and
  the start-up ring show, dimmed during quiet hours.
- **Reply delivery**: when the device starts on the answer, which always comes at full quality from the
  address Home Assistant serves it at. *Whole file* (the default) fetches it once the agent has
  written it, with a fixed cushion; *Streamed* does the same through the **Reply buffer** you set;
  *Early* starts while the agent is still writing it, through the Reply buffer too.
- **Follow-up time**, **Follow-ups in a row** and **Follow-up tone**: listening after an answer,
  below.
- **Max listening time** (5 to 60 seconds) and **Max thinking time** (5 to 300 seconds): how long a
  request may listen, and how long it waits for an answer.
- **Recordings kept**: how many of the last requests are kept as audio
  ([actions.md](actions.md#list-saved-voice-recordings)).
- **Call on wake word**: **Off**, or a contact in the phone book the wake word calls instead of
  starting the assistant ([phone.md](phone.md#calling-a-contact-on-a-wake-word)).

Either wake word can also be answered by [realtime voice](#realtime-voice) instead. The
[voice request events](actions.md#voice-request-events) say which one was heard (`slot` is `1` or
`2`).

**Both wake words share one conversation in Home Assistant.** Everything said through either of them
joins the same chat, so the two assistants see each other's turns: ask the second one about a timer
the first one set and it may say it knows nothing about it, or that the first one's answer was wrong.
The chat ends after five minutes without a request. This is Home Assistant's, not the device's: it
keeps one conversation for each Assist satellite rather than for each assistant, so a device can't
separate them today ([#328](https://github.com/HuskerMinion/techo5/issues/328)). An assistant with a
long-term memory of its own remembers across conversations too, whichever wake word was used.

**Listening after an answer.** After an answer, the device can listen again without the wake word.
**Follow-up time** (0 to 30 seconds) is how long, and **Follow-ups in a row** (0 to 10, 0 for no
limit) how many times. At 0 seconds it listens again only when the assistant asks a question, and a question is
always listened for, whatever the two are set to. **Follow-up tone** is the sound it makes as it listens again. For the first wake
word, the setup page has the same under **Voice**, **Listening after an answer**.

To end the conversation sooner, say only "thank you", "that's all", "never mind" or "goodbye" (or the
same in the screen's other languages). The answer to it is the last thing said, and the device stops
listening, even after a question. Said with more, like "thanks, and what time is it?", it's an
ordinary turn. Only "stop" or "off" ends it too, in any language a ringing alarm is stopped in, unless the
answer is a question ("Which timer?"). Realtime voice says nothing to it: the conversation is over at once.
"Stop the music" and "turn it off" are ordinary turns.

**The stop word.** Say "stop", with no wake word, while the device is making a sound: it stops a
ringing alarm or timer, an answer, an announcement or the music, and it ends a video playing on the
screen (music is paused, a video stopped). Said while the device waits on an answer, it gives the request up,
as the action button does, from a second after you finished speaking. After an alarm it also lets go of a wake light held on, even with nothing playing. With nothing else to stop it does nothing, so "stop the timer" said to Home Assistant
isn't cut off. **Stop word threshold** (on the device's microphone in Home Assistant, 0.70 to start
with) sets how sure it has to be. At the top of its range, the stop word is off. A "stop" that came
close and wasn't heard leaves a `wake near miss` line with `slot=101` in the device's log, and shows in
the setup page's [scores](#watching-the-wake-word-scores). Said over an answer with echo
cancellation active, it counts as close from further under the threshold than other words do: how
close it came there is what says whether to lower the threshold. How close a "stop" said over an
answer came is also in the log, one line an answer (see
[Watching the wake word scores](#watching-the-wake-word-scores)).

**Stop word**, beside the threshold, picks the word: **Stop**, the English one that comes with the
device and the default, or one of the wake word models the device has, such as a "Stopp" of your own
trained on German voices, sent the way [a wake word of your own](#a-wake-word-of-your-own) is. The
word chosen does everything the built-in one does, at the same threshold and with the same allowance
over a ring or an answer, and the built-in one isn't listened for while it does. The list leaves out
the wake words chosen now (a word can't open a turn and stop one at once) and a model of your own
called "Stop", which couldn't be told from the built-in one: give it another name. If the model
chosen goes from the device, or is chosen as a wake word, the built-in **Stop** listens in its place,
the list shows **Stop** and the device's log says why. The choice is kept, so the word comes back with
the model. Like the [hang-up word](phone.md#a-hang-up-word), it is the device's own: a settings file
doesn't change it, and the remote API can read it but not change it.

With the wake word first, a ringing alarm or timer stops when what's heard is a stop and nothing
else: "stop", "turn off the timer", "stop the alarm, please", or the same in the screen's languages
and in Portuguese, Russian and Hebrew ("Stopp", "Wecker aus", "apaga la alarma", "arrête l'alarme",
"выключи будильник"). The ring ending is the answer: the request ends there, quietly, and Home
Assistant's reply to it isn't played, even when the stop word heard the "stop" and ended the ring
first. A video playing on the screen stops the same way: "stop", "stop playing" or "stop the video"
(and the same in those languages: "Stopp das Video", "arrête la vidéo") after the wake word ends the
video and the request with it, quietly, instead of going to Home Assistant, which has no video of the
device's to stop. With a ring over the video, the ring is what stops. A sentence with anything more in
it ("stop the music") goes to Home Assistant as any other.

**What was said, in Home Assistant.** The **Last wake word**, **Last heard** and **Last reply**
sensors say which wake word started the last request, what the device heard and what it answered,
for the logbook or a dashboard. Like any sensor, they go into Home Assistant's history, as plain text
for as long as the recorder keeps it, and so do the [voice request events](actions.md#voice-request-events).
To keep the words on the device, turn off **Send voice text** on it in Home Assistant: **Last heard**
and **Last reply** stay empty, and the events leave out what was heard and the reply, keeping the rest
(how it ended, the timings).

A reply's audio tags, words in square brackets such as `[whispers]` or `[calm]` that tell a voice how
to speak, are left out of the reply on the screen, **Last reply** and the events.

### Realtime voice

A wake word can be answered by a speech-to-speech model at OpenAI, xAI (Grok) or Google (Gemini) in
place of its usual assistant: answers start almost as soon as you stop, in a natural voice. **It sends
what you say, as audio, to that company while you speak, and they bill for it, by the amount of audio
heard and spoken.** It is off until you choose a wake word for it, on the setup page only: Home
Assistant has no switch for it.

1. Get a key from the provider (an OpenAI or xAI API key, or a Gemini API key from Google AI Studio).
2. On the setup page, under **Voice**, **Realtime voice**: choose the provider, paste the key, set the
   most minutes a day (30 to start with), and tick the wake word to answer with it. Save.

The key is never shown again; leave the field empty to keep it. Choosing another provider or relay
clears it, so a key is never sent where it was not given for. **Relay** is optional: a server on your
network in place of the provider's address, which can hold the key itself; it has to be a `wss://`
address, since your voice goes through it. A settings file never chooses a wake word for realtime
voice, and one that moves it to another provider or relay leaves every wake word off it. A file saved
before realtime voice existed leaves the device's realtime voice as it is.

Each wake word turn opens a session of its own. For five minutes after an answer, the next one is told
the last few exchanges first, so "switch it off again" finds a model that knows what "it" is: what the
provider wrote down as heard, which tools the model called and with what, and what it answered, never
what a tool answered, only whether it failed or was still running. Of a turn that looked something up
outside the house (the web, a calendar, a to-do list, a script, an add-on) only your words and the calls
up to the lookup are told, not the answer, and nothing of a follow-up after it, so nothing read there
reaches a later turn. This is stricter than the assistant, which keeps such an answer: "and the day
after?" with a new wake word after a weather report finds a model that knows your question but not the
report. It is kept in the device's memory only, and telling it logs only how many exchanges, not their
words. The stop word lets go of it, also when nothing is playing, and so do the action button when it
stops something (with nothing to stop it asks a question, which is told them) and a restart; after a
change of provider, key, relay, model, voice, Home Assistant token or house tools it is not told again.
It goes to the provider as a few lines of text, billed as input. With
**Follow-up time** set for the wake word (see **Listening after an answer**), the device listens again
after a realtime answer, with the follow-up tone, and keeps the same session open through the
follow-up, so the model has the conversation; **Follow-ups in a row** limits how many. At 0 seconds it
does not listen again, even after a question (Home Assistant's "the assistant asked" doesn't reach
realtime voice): say the wake word again for the next question. The device decides when you have finished
speaking, whatever **End of speech on the device** is set to, and at the wake word's listening limit
what it heard so far is answered; the stop word, the action button and another wake word stop an answer as they stop any
other. Its speech plays as any
answer does, so an alarm, a ring or a call cuts it off. A turn ends after five minutes whatever
happens. The minutes a day count all the time a session is open, not only speech, and once they are
used up the wake word chimes and sounds its failure tone until the next day. The setup page shows the
minutes used today. The provider's model and voice are its own unless you name them; the device names
gpt-realtime and marin for OpenAI, grok-voice and Ara for xAI, and Gemini's native audio model and
Puck. If the provider refuses the model you named, because it has been retired or its quota is used up, its
own model answers instead, which may cost more; the log says which one was refused and which one answered.
The next turn tries yours again.

What is in **Anything the assistant should know**, under **Voice assistant**, is added to the device's
own instructions and sent at the start of every session, whichever way **Answered by** is set, so its
length is billed with each one: see [Voice without Home Assistant](#voice-without-home-assistant),
step 6.

To do things in the house, add Home Assistant's **Model Context Protocol Server** integration, make a
Home Assistant user of its own for it with no administrator rights, and give a long-lived token of that
user in **Home Assistant token for its MCP server**: the model then has the tools Assist has, for the
entities exposed to Assist. The token is for that Home Assistant only: when the device is given
another Home Assistant's address, the token is cleared. Leaving Home Assistant clears it too. Without it, it has the device's own abilities (timers, alarms, the radio,
the volume). Either way the same rule as for the device's own assistant holds: once a turn has read
the web, a calendar or anything else from outside, nothing that changes anything runs in it, and none
of the provider's own tools (its web search, code, files) are ever turned on.

Of a tool's description in Home Assistant, the first 1,024 bytes go to the model and the rest is cut, so
the model never sees it: put first what the tool does and when to use it. A character with an accent or
an umlaut is two bytes or more, so in most languages that is fewer than 1,024 characters. A tool is
left out altogether when Home Assistant lists more than 128 (the first 128 are taken), when its name is
not a tool's name (letters without accents, digits, `_`, `.` and `-`, at most 64), when its parameters
are more than 4,096 bytes as JSON, or when it has the name of one of the device's own. The log says so.
A warning names each tool whose description is cut, with how many bytes it has, and the tools left out
for their number or their names, when the tools are first listed and again whenever Home Assistant's
list has changed, not at every wake word; a tool left out for its parameters or for a name that is
taken is named at each wake word. Nothing of a description's words is logged.

Of Home Assistant's tools, only its own intents (turning a light on, setting the volume), the two
that read the house's state and the time, and the one that has a voice assistant announce something
count as not reading from outside. Every other tool counts as if it had: a script, a sentence of your
own, another integration's tool. After one of them nothing else that changes anything runs until the
next wake word, follow-ups included, so a house whose Assist tools are scripts can do one thing per
wake word. **House tools** changes that for the tools you name, one a line, as Home Assistant's MCP
server lists them (`script__movie_night` for the script `script.movie_night` from Home Assistant
2026.12 on; the log names each tool as it is called): a tool on the list counts as acting in the
house only, so several can run in one turn and in its follow-ups.
**List a tool only if nothing it answers with was written by someone outside your home.** What a tool
answers goes to the model, and words from mail, a feed, a calendar, a media title, a shopping list
someone else can write to or the web can carry instructions aimed at it; with the tool on the list,
the model could then go on to act in your house. A script that starts a scene and answers nothing is
the kind to list. The list is for tools that do something: after one of them the model's answer is
taken as an action's, so a sentence that only says again how it began before the call is left out,
which a listed tool that looks something up may lose a short answer to.
A name with `calendar`, `todo`, `search`, `web`, `news`, `feed`, `mail`, `message` or `weather` in it
counts as reading from outside whatever is listed, and a tool that is not listed is treated as before.
The list is empty to start with, and it is this device's own: a settings file neither carries it nor
changes it. It names that Home Assistant's tools, so it is cleared for you when the device leaves
Home Assistant, is given another Home Assistant's address or is signed in with another one, which is
also when the token above is cleared. Removing or replacing the token on this page leaves the list as
it is. The log names the tools whenever the list changes.

An entity whose state is free text written by someone outside your home can carry instructions aimed
at the model: a media player's title (an internet radio station names its songs), the companion app's
last notification sensor, a mail or feed sensor, a text helper, a calendar. Home Assistant hands those
to the model with the rest of the house when it reads the house's state, which this device does not
treat as outside words. Do not expose such entities to Assist.

Every session starts with the device's instructions, what you wrote under **Anything the assistant
should know** and every tool the model may call, all sent again at each wake word. A provider that
bills by the token bills them as text with the session's first answer, on top of the audio, and with
many scripts exposed to Assist they can be most of what a wake word costs. The log says how large
they are. `session open` has them in characters (`instructions_chars`, `tools_chars`) and about how
many tokens both come to (`about_tokens`), an estimate made on the device that is more often high
than low. `session accepted` follows when the provider says it has taken the session as it was sent,
as OpenAI does; Gemini is waited for before `session open` and has no such line. `session start
measured` is what the provider counted going into the first answer: `text_tokens`, how many of them
it had kept from before and bills for less (`cached_tokens`), and `factor`, its count over the
device's estimate. It is read from OpenAI and Gemini, not from xAI. A session that was told the last
exchanges (`the session has the last exchanges`) has them in `text_tokens`, since the provider
counts them as text going into that answer, and not in `about_tokens`, so its `factor` is higher by
as much. `Home Assistant's tools listed` comes when their list has changed: how many tools there
are, how many characters they are as they are sent, how many descriptions were cut (`cut`) and the
three largest by name. A description is cut at 1,024 bytes and the model never sees the rest, so put
what matters first. To make a session smaller, shorten the largest tools' descriptions in Home
Assistant or expose fewer scripts to Assist. The log has sizes and tools' names, never the text
itself.

### Replies on another speaker

By default the assistant's replies come out of this device. Under **Replies play on** (the setup page,
**Voice**) you can type a Home Assistant media player instead, like `media_player.kitchen_dot`, for a room
with a better speaker. Each reply is then sent to that player as an announcement, so music there is
turned down while it speaks and carries on afterwards. On another TECHO5 speaker, picked by its own media
player and not its Music Assistant one, it plays like that speaker's own replies, with its **Louder
speech**. The device uses its own Home Assistant access
for this. Leave the box empty to go back to this device. Anything that is not a `media_player.` id is
refused.

The same setting is the **Replies play on** text entity in Home Assistant (a configuration entity, empty
for this device), so an automation can send replies to another player only while it's on, for example an
amplifier: set it to the player when the amplifier turns on and clear it when it turns off. A value the
page would refuse changes nothing there either.

What goes and what stays:

- Replies from Home Assistant's voice assistant go to the player.
- The built-in assistant ([Voice without Home Assistant](#voice-without-home-assistant)) and
  [realtime voice](#realtime-voice) make their audio on this device and have no address to hand over,
  so their replies stay on this device.
- This device's own sounds stay on it too: the wake sound, timers, alarms and announcements.
- If Home Assistant or the player does not take a reply, that reply plays on this device, and the log
  says so once until it works again.
- With Reply delivery set to *Early*, the player is handed the reply as soon as Home Assistant starts
  making its speech, so a long answer starts there while the agent is still writing it, as it does on
  this device. Otherwise the reply is sent once it is written.
- Home Assistant makes the replies at full quality (48 kHz), for the player as for this device's own
  speaker, so they sound as good on the other speaker as it can play them. Choosing a player or
  clearing the box takes effect with the next reply.

Listening again after a reply: this device cannot hear when another speaker finishes. It waits for the
length of the reply plus two seconds, then listens, so a question gets its answer without the wake
word. If the player is in the same room it may hear the end of the reply: set that wake word's **Follow-up time**
to 0 (a question from the assistant is still listened for). Saying "stop" silences this device, not the other player.

### Voice without Home Assistant

The device can answer with no Home Assistant at all: your own speech servers and a chat model of
your choice. What you say goes to a speech-to-text server, the words to the chat model, and the
answer to a text-to-speech server, then out of the speaker as any answer is.

- The speech servers are Wyoming ones, the kind Home Assistant uses: faster-whisper for speech to
  text and Piper for text to speech, each given as `host:port`.
- The chat model is any server with an OpenAI-style endpoint, such as llama.cpp's server or
  Ollama, given as an address like `http://192.168.x.y:8080/v1`, with a model name if the server has
  several, and a key if it needs one.

What the model can do is the device's own: start, list and cancel timers; set, list and delete
alarms and reminders; stop what is ringing or playing; set the volume; find, play and keep radio
stations; play a news update; play music from Music Assistant, once one is set up on the device; call another device in
the house; read the device's calendars and the weather, here or somewhere else; add to and read
the device's [to-do lists](#to-do-and-shopping-lists); and put the forecast, the rain map or the
calendar on the screen. It remembers the conversation for five minutes,
for a follow-up. The town set under **Where this device is** goes into what the model is told, so
its answers and web searches are about your town unless you name another place.

With a [SearXNG](https://github.com/searxng/searxng) server's address it can also look things up on
the web, like scores, news or opening hours, and read the pages it finds. SearXNG needs its JSON
format turned on (`search.formats` in its `settings.yml`). Once a request has read the web, a
calendar or a to-do list, nothing in that request can change anything, so words from outside can't make it act.

An add-on can give the assistant commands of its own, for direct and realtime voice. You agree to that
when you install the add-on, and the page says what the add-on sends out. An add-on's answer counts as
words from outside too. After one, only the same add-on's commands can still change anything in that
conversation.

To set it up, open the setup page, **Voice**, **Voice assistant**:

1. **Answered by**: *Speech and a chat model, directly*.
2. **Speech to text** and **Text to speech**: the two Wyoming servers. **Voice** is the Piper voice
   (like `en_US-lessac-medium`; empty is the server's own), and **Language** what you speak (empty
   is English).
3. **Chat model endpoint**, and **Model** and **Key** if the server needs them. The key is never
   shown again; **Remove the saved one** clears it.
4. **Web search**, if you want it: the SearXNG server's address. **Page reader**, if you want that
   too: a [page reader](../tools/page-reader/README.md)'s address. A page is read through it when it
   has almost no text as it comes (it fills itself in with scripts, like a store's hours) or the site
   answers with an error, as some do to anything that is not a browser.
5. **News updates**, if you want your own. Asked for the news, the assistant plays the newest
   episode of a short news podcast, one that is put out again every hour or so: "play the Fox news
   update", "play NPR News Now", "what's the news". ABC News Update, Fox News Hourly Update and NPR
   News Now are built in. Add others one a line, a name and then the podcast's feed address, like
   `City Radio https://example.com/news.xml`. The first one you add is the one played when no
   source is named; with none added, the assistant asks which.
6. **Anything the assistant should know**: a name, a tone, or what the house wants it to know, at
   most 6,000 characters. It is added to the device's own instructions and sent to the model with
   every conversation, so with realtime voice a longer text is billed again at the start of every
   session. Short, specific rules that don't contradict each other are followed better than long
   descriptions, as OpenAI's prompting guide for its realtime models recommends. The provider also
   limits how long the instructions and the house's tools may be together (OpenAI's gpt-realtime:
   16,384 tokens for the two, by its
   [developer notes on the Realtime API](https://developers.openai.com/blog/realtime-api)), so with
   many Home Assistant tools exposed, keep it shorter.
7. **Save**. All three servers are needed, or the page says so and keeps what you had.

Every wake word is answered this way then, except one set for [realtime voice](#realtime-voice).
**Answered by** *Home Assistant* puts it back on Assist.

What it doesn't do: control the house. It has no lights, switches or other Home Assistant entities,
only what the device itself can do. For the house, use Home Assistant's Assist, or realtime voice
with Home Assistant's MCP server.

### A wake word of your own

Most microWakeWord models work, from a collection like
[TaterTotterson/microWakeWords](https://github.com/TaterTotterson/microWakeWords) or one you train
yourself. To train one, use [wakesmith](https://github.com/HuskerMinion/wakesmith): it runs on your
own computer, from a page in your browser, and mixes synthetic speech with takes you record and the
device's [wake word clips](#wake-word-clips), so the model learns your voices and your room. Each
model is scored on recordings it never trained on, so you can compare runs before you pick one.
[training-wake-word.md](training-wake-word.md) walks through it step by step, and the manual way
with microWakeWord's own tools for a language other than English.

Each model comes as two files, a `.json` and a `.tflite` with the same name (for example
`echo.json` and `echo.tflite`).

Not every model works: the device runs microWakeWord models with its own small engine, which doesn't
have every operation ESPHome's does. A model that needs one it lacks is refused when you add it, with
the operation named ([#190](https://github.com/HuskerMinion/techo5/issues/190)). Models built with
residual connections or pooling (`ADD`, `AVERAGE_POOL_2D`, `MAX_POOL_2D`) run.

The quickest way is the device's setup page:

1. Open the setup page and go to **Voice**, **Wake words of your own**.
2. Choose the `.json` and the `.tflite`, then **Add wake word**. The device checks that it can run the
   model before it keeps it, and says why if it can't. The phrase in the `.json` (`wake_word`) is what
   it is called.
3. Pick it in **Wake word** on the setup page or on the device straight away. Home Assistant picks it
   up once the device is idle, usually within seconds (it reconnects to the device, so it waits for
   any request, call or alarm to finish), and then has it in the device's **Wake word** list on the
   Assist satellite.
4. Say it a few times from where you'll use it, and watch it on the setup page's
   [wake word scores](#watching-the-wake-word-scores) to pick its **Wake word threshold**.

A wake word sent from the page, or added through Home Assistant, is scored on exactly the features
its model was trained on. The words that came with the device run on an approximation that their
thresholds are set for, and some models of your own score next to nothing on it
([#352](https://github.com/HuskerMinion/techo5/issues/352)). A word added through Home Assistant
before TECHO5 scored it this way moves over by itself the next time the device connects, so its
**Wake word threshold** may want setting again.

Only microWakeWord models are taken (`"type": "micro"` in the `.json`), with a `.tflite` of at most
1 MB, and up to 20 sent this way. **Remove** takes a word sent from the page or a stock word that
came with the device off the device; words downloaded from Home Assistant aren't removed there (use
**Purge cache** in Home Assistant to clear unused words downloaded from Home Assistant — it leaves
the stock words, words sent from the setup page, and any word currently in use alone). A removed
stock word stays gone across reboots; **Put the stock words back** brings any missing stock words
back from the image straight away without touching your own words (on TECHO5 Panel they come back
the next time the app starts).

You can also replace a stock word with one of your own: sending a model whose phrase matches a stock
word's id (for example "Hey Jarvis", `hey_jarvis`) replaces the stock file under that same id, so
Home Assistant's Voice Support still matches it by id. Removing that upload brings the stock word
back.

A wake word the device is listening for can be replaced: send the new model with the same phrase and
the device listens for it straight away, with nothing to choose in Home Assistant (the id stays the
same). If the device can't load the new one, it goes on listening for the one before and the page
says so (or, if that one won't load again either, says the word is off until you choose one again). It can't be removed while it's chosen: pick another one first. A word chosen as the [stop
word](#two-wake-words-two-assistants), the [volume down word](#the-volume-down-word), the [volume up
or next song word](#the-volume-up-and-next-song-words) or the [hang-up word](phone.md#a-hang-up-word)
can be neither removed nor replaced, even while it's off (for being a wake word too, or with no music
or call): set that word's list to **None**, **Stop** or another word first. To send a retrained word
to several devices at once, use the [remote API](#11-the-remote-api).

Or, through Home Assistant:

1. Put both files in Home Assistant's `custom_wake_words` folder, inside its config folder (next
   to `configuration.yaml`). Make the folder if it isn't there.
2. Restart Home Assistant. It reads the folder once and keeps what it found, so a word added later
   only shows up after a restart; reloading the device's ESPHome entry is not enough.
3. Pick the new wake word in the device's **Wake word** list, on the Assist satellite in Home
   Assistant. The device downloads it from Home Assistant and keeps it.

### Alexa with Amazon's own engine

Want "Alexa" heard the way a stock Echo hears it? Pick **Alexa (Amazon's engine)** as your wake word.
It runs Amazon's own wake word engine on the device instead of microWakeWord, locked down in a sandbox.

TECHO5 doesn't ship or download any of Amazon's files. The engine comes from your own device's Fire OS,
so you bring the file.

**Echo Dots and the Echo Plus 2nd gen** that still have Fire OS on them copy the engine by themselves when
you pick it ([#866](https://github.com/HuskerMinion/techo5/issues/866)). Nothing else to do.

**The Echo Pop** does the same when its Fire OS has the engine. Some older ones don't. Then it needs a file
from you, as the Shows do.

**Echo Shows and the Echo Spot** (Show 5 1st and 2nd gen, Show 8 1st and 2nd gen) need a file from you.
So does a Dot that no longer has Fire OS. Until the engine is on the device, the choice reads
**Alexa (Amazon, not set up)**. Pick it once the engine is there. Before that the device listens for its
other wake word instead, or for **Okay Nabu**, and **Wake word problem** says what is missing.

#### Getting the engine onto a Show or Spot

The engine has to come from this exact model. Extra words don't: they can come from another Echo's file
later ([Other Amazon wake words](#other-amazon-wake-words)).

For the engine, you need one of these:

- the Fire OS backup made when you installed TECHO5 (the installer's backup, or a TWRP backup), or
- Amazon's full update file for this model (`update-kindle-<model>-….bin`). Where you get it is up to
  you. TECHO5 doesn't point to one.

Then:

1. Open the device's setup page and find **Amazon's engine and wake words, read on this computer**
   under the wake words.
2. Choose your file and click **Read the file on this computer**. Your computer does the reading, so
   even a big update file only takes seconds.
3. Click **Copy Amazon's engine and the ticked words** and wait for it to finish.
4. Pick **Alexa (Amazon's engine)** as the wake word in Home Assistant. No reboot needed.

The file never leaves your network. The device only gets the parts it keeps.

You can also use **Have this device read the file instead**. The device then
reads it over your network, which takes a lot longer: several minutes for an update file. Keep the
page open and the computer awake until it says **Done**.

#### Other Amazon wake words

Your file may hold more words than Alexa, like Amazon, Computer or Echo. After reading it, the page lists
them with tick boxes. Tick the ones you want and they get copied along with the engine. Each one shows
up as its own choice, like **Amazon (Amazon's engine)**.

**Your file has no other words?** An Echo Dot's file usually holds only Alexa. Once the Dot has Amazon's
engine, choose the full update file of an Echo Show instead, on the Dot's own setup page. Only the words
you tick are copied; nothing else in the file is used. Someone put Computer on an Echo Dot 3 this way.

The words on the device are listed above **Save these wake words to this computer**. You pick one as the
wake word in Home Assistant.

Have words on one Echo that another doesn't? Use **Save these wake words to this computer** on the first
one. That saves a small word file (no engine in it). Then choose that file on the other Echo, once it has
Amazon's engine, to add the words there.

Used echo-dot-assist before? The `.tar` its **Save all** button made works here too. Once this Echo has
Amazon's engine, choose the file as it is and tick the words you want. Only the Amazon wake words are
read. Not every set has been tried on every Echo: if a word never wakes, pick Alexa again and tell us.

#### When the file is refused

| What the page says | What it means |
| --- | --- |
| This file is for athena; this is a cronos. | The file is for a different model. The engine has to come from this model's file (cronos is the Show 5 2nd gen, athena the Show 8 2nd gen). Once the engine is on, another Echo's file can still add its extra words. |
| This is an incremental update. | Use a full update file or a backup instead. |
| This file has no wake words besides Alexa. | Nothing extra to copy. Alexa itself still works. |

An encrypted backup, or a file with no engine in it, is refused too. Nothing is kept from a refused file.

#### When it never wakes

Some older Fire OS engines don't work with TECHO5. One from Fire OS 6.5.5.9 heard "Alexa" but never woke a
Show 8 1st gen, and one from 6.5.4 crashed on an Echo Dot 3. The device then turns the word off, and
**Wake word problem** in Home Assistant says to copy the engine from a newer file.

Use Amazon's full update file for the same model, with a newer Fire OS. 6574.1 worked on that Show 8.

#### What ends up on the device

Only the engine and the models you need: the "Alexa" models for US English and the device's language,
plus any words you ticked. Without US English on the device, you get another language it has. That's about 30 to 65 MB with Alexa alone. It lives in
`/store/techo5/vendor-wake` on the Dots and `/data/misc/techo5/vendor-wake` on the Shows and the Spot.

The file is read by a locked-down helper that can't write files or reach the network. Everything it picks
out is checked again before it's kept, and nothing is sent anywhere.

### The volume down word

Music loud enough can drown out the wake word. A word of your own can turn it down with no wake
word before it, and with the music down the wake word is heard again.

- **Volume down word** (on the device's microphone in Home Assistant) picks it from the wake word
  models the device has. **None**, the default, is off. Send yours from the setup page first
  ([A wake word of your own](#a-wake-word-of-your-own)). Home Assistant reads the list as it connects:
  one sent from the setup page shows up within seconds, but one Home Assistant downloaded (by choosing
  it as a wake word) only at the next connection, so reload the device's ESPHome entry to see it
  sooner. One word can't do both: while the word chosen is also a wake word (or has a wake word's
  phrase), it is off as the volume down word, and it comes back once it isn't.
- Heard while music plays, it turns the volume down five steps, with the volume chime. Said again, it
  goes down again. It does nothing during a call, a talk through a camera or a request, or while an
  alarm or timer rings (say "stop" to end a ring or a request), and nothing with the speaker muted or
  with only the device's own white noise playing.
- It is listened for only while music plays, and for ten seconds after, so the gap between two
  tracks doesn't turn it off. With nothing playing, it costs nothing. If its model goes from the
  device, the list shows **None** and the word is off, but the choice is kept: send the model again
  and it comes back. One that fails to load, or fails on the music, is left off: the
  list still shows it and the device's log says why. It comes back when you choose it again (pick
  **None**, then the word), when a model is sent or removed, or when the device starts again.
- **Volume down word threshold** (0.90 to start with) sets how sure it has to be. It gets none of the
  allowance the wake words get while the speaker plays: it is only ever said over
  music, and it acts at once (a moment later with the volume up or next song word listening too: see
  below). At the top of its range, it is off. Its scores don't show in **Last wake score**, and **Keep
  wake clips** keeps none of it: the device's log has each one (`wake detected` and `wake near miss`,
  with `slot=103`), and so does the setup page's
  [scores](#watching-the-wake-word-scores).

Each time it acts, it fires a [command word event](actions.md#command-word-events). Train it the
way [Training a wake word of your own](training-wake-word.md) describes, with the device's own music
recorded as a negative set: that is what it has to tell the word apart from.

### The volume up and next song words

Two more words act on the music the same way, with no wake word: **Volume up word** turns it up five
steps, and **Next song word** skips to the next song. Each has its own list and threshold next to
**Volume down word** on the device's microphone, works as the volume down word does (heard only while
music plays, never during a call, a talk through a camera, a request or a ring, nothing with the
speaker muted, no allowance while the speaker plays), and is off until you choose a word.

- **Next song word** asks whoever is sending the music for the next song when the device can ask:
  Music Assistant, a phone playing over AirPlay or Bluetooth, or a DLNA app or program that listens to
  the renderer ([DLNA next and previous](#dlna-next-and-previous)). With nobody to ask (a client that
  sends one track at a time, the device's own radio stations, or a sender like Spotify Connect, or DLNA
  with nobody listening, that can't be asked) it only fires the [command word event](actions.md#command-word-events), with
  `asked: false`, and whoever plays the music skips on that.
- One model can't be two of these: chosen for more than one, it listens only as the first, in the
  order volume down, volume up, next song. The others keep their choice and listen again once it's
  free. A wake word can't be one either, as for the volume down word.
- With more than one of them listening, a word acts a moment later (about half a second): one thing
  said can reach two of them ("turn it down" scoring for the volume up word too), so the words heard
  together wait until each has peaked, and only the surest acts. The device's log names the one left
  out.
- Each device acts on what it hears by itself. Devices playing together in one Music Assistant or
  AirPlay group each ask for the next song when they hear the word, so with the next song word on more
  than one of them, one "next song" can skip more than once. Choose it on one device in the group.
- Each one loaded is one more model running while music plays. The device's log has their scores
  with `slot=104` (volume up) and `slot=105` (next song), and the setup page shows them as they come
  ([Watching the wake word scores](#watching-the-wake-word-scores)).

### Wake word clips

For training a wake word model of your own on what your room really says and hears, the device can
keep short clips of the wake word itself ([wakesmith](https://github.com/HuskerMinion/wakesmith) takes a
folder of them as real voices). Turn on **Keep wake clips** on the setup page, under **Voice**, or in
Home Assistant, on the device's microphone (for example "Office microphone"). It is off by default, and
set for each device. Turning it off on the setup page asks you to tick **Delete the wake clips on this
device** first, since it deletes them.

While it is on, the device keeps the four seconds of audio up to each of these, sorted by kind:

- **wake**: a wake not taken as a mistake (below) within 30 seconds. Mostly the word said on purpose,
  but not always: a false wake followed by talk, from a TV that kept going, for example, lands here too.
- **mistake**: a wake with nothing said after it, so most likely a false wake.
- **noise**: a wake followed only by what speech-to-text writes for noise ("Thank you."). Mostly false
  wakes too, but listen first: somebody may have said the word.
- **nearmiss**: a word that scored at least 0.5 but stayed under the threshold. Somebody not being
  heard, or a sound like the word; listen to each before using it.

Each clip comes with its score, the threshold it was judged against, the wake word model and the time
in UTC. The device keeps the newest 100 of each kind (about 51 MB at most) and deletes the oldest as
new ones come in. Nothing is kept during a call, the intercom or a talk through a camera, for a few
seconds after one starts or ends, or for a few seconds after the stop word. A clip of less than a second
of audio (just after a mute, for example) isn't kept either. **Wake clips** and **Wake clips by kind** show how many there are.

**Turning Keep wake clips off deletes every clip on the device.** Copy off the ones you want first:
while it is off, the actions below answer with an error. If the device can't save the setting (a
full or failing state folder), the clips are deleted all the same, but the next start finds the switch
still on and keeps clips again: turn it off once more after the restart.

To get them off the device, call the `wake_clips` action to list them and `wake_clip_audio` to fetch
each one, the same way kept voice recordings are fetched; see [actions.md](actions.md#list-saved-wake-word-clips).
With SSH on, they're also in `wake-clips/` in the device's state folder (`/data/misc/techo5`, or
`/data/misc/echolocal` on a Dot), one folder for each kind. Each `.wav` has a `.json` beside it with the
same details, and the file name holds the time, the assistant, the score and the threshold:
`20261012-213301-123-s1-p0.79-c0.90.wav` (UTC, to the millisecond).

The clips are what the microphones heard in your room. They stay on the device until you copy them
off; keep them on your own machine.

#### Sending clips to a trainer

Instead of copying clips off by hand, the device can upload each new one to a wake word trainer on
your home network or your Tailscale network. It is off by default. Choose where under **Voice**,
**Send wake clips to** on the setup page. Home Assistant can turn sending on or off with the **Send wake
clips to** select once an address is saved on the setup page, but it can't set the address or the token.
It only works while **Keep wake clips** is on, except for the takes **Record wake word** makes (below).

- **Off**: nothing is sent.
- **Tater Trainer**: run its Docker image
  ([microWakeWord-Trainer-Nvidia-Docker](https://github.com/TaterTotterson/microWakeWord-Trainer-Nvidia-Docker))
  somewhere on your network and enter its address, `http://<trainer>:8789`. Clips land in its
  **Captured Audio** to be reviewed there: a wake as a wake, a near miss as a close miss, and a mistake
  or noise as a false trigger. Each is filed under the wake word model's name with its version taken
  off (`hey_jarvis_v2` is `hey_jarvis`) when Tater has a word by that name, and is left unassigned for
  you to sort otherwise. Tater Trainer asks for no token.
- **wakesmith**: in [wakesmith](https://github.com/HuskerMinion/wakesmith), create a token under
  **Device upload**, then paste its address (`http://<host>:8765`, its default port) and the token here.
- **Custom**: your own receiver, in the format below. The address is its base and the token is sent as a
  bearer token when there is one.

**Test** asks the saved address whether a trainer is there (Tater Trainer's `/api/session`, or
`/api/clips/ping` with the token for the others) and says what it found. **Kinds of clip to send**
(wake, near miss, mistake, noise) are all on to begin with; clear the ones you don't want to send.

What is sent, and when:

- Only clips kept **after** you chose where to send them. The moment is saved when the target is set
  (or changed; a device whose clock isn't set yet asks you to try again in a minute), so what the device
  kept before is never uploaded, and neither is what it kept while
  sending was off. A device that has sent nothing yet but has clips from last week sends none of them.
  Clips kept before the device's clock was set can be dated earlier than the moment you turned sending
  on, and are then not sent.
- One clip at a time, the oldest first, no faster than one every two seconds. A clip that has gone is
  marked in its `.json` with `sent_at`. If the trainer can't be reached or answers with an error that
  may pass (a 5xx, 408 or 429), the device waits 5 seconds, then 10, doubling up to 10 minutes, and
  tries again; it starts over once a clip goes through. A clip the trainer refuses for good (400, 415 or
  422) is marked `send_failed` with the status and not tried again, so one bad file never holds the
  rest; five in a row stop sending, since that is more likely the settings. A 401 (the token was
  refused), a redirect, 403, 404, 405, 413 or any other answer that is about the address and not the
  clip stops sending too, with the answer shown in **Wake clip sending**, and the clips are kept: it
  starts again when you save the settings. Tater Trainer answering without `"ok": true` stops it the same
  way. If a clip goes through but the device can't write that down, it is not sent again until the
  device restarts, and the status says so.
- The newest 100 clips of each kind are still all the device keeps, so a clip that has not been sent by
  the time it is pushed out is gone, and sending never uses more disk. **Wake clips unsent** shows how
  many are waiting, and **Wake clip sending** the last problem.
- Where clips wait: on TECHO5 Linux, a new clip of a kind that is sent waits in RAM, not on the
  device's flash, and is deleted once the trainer has it, so it no longer shows in `wake_clips` or the
  **Wake clips** counts after that. Kinds you chose not to send, every clip while sending is off, and
  the takes from **Record wake word** are kept on flash as before. A clip still waiting after 30
  minutes (the trainer is down), or once the clips waiting fill their room in RAM (a sixty-fourth of
  the board's memory, from 4 MB to 16 MB: about 8 MB with 512 MB, about 16 MB with 1 GB or more), moves
  to flash and waits there, and so does every clip waiting when the daemon stops for a restart or a
  reboot. A power cut loses what was waiting in RAM. On Fire OS and a Panel clips always wait on the
  device.
- Only to your home network or your Tailscale network. The address has to be a private one
  (`192.168.x.y`, `10.x.y.z`, `172.16.x.y` to `172.31.x.y`, a Tailscale address, `100.64.x.y` to
  `100.127.x.y` or `fd7a:115c:a1e0::`, or another link-local address or `fc00::/7`), or a name, like a
  `.local` one, that resolves to one. An IPv6 address with a zone (`fe80::1%eth0`) is not supported. That is checked when you save, and again before every clip, and the connection
  is made only to such an address. Redirects are not followed. `http` and `https` both work. `https`
  is checked as usual; with an `http://` address the token and the clips cross the network unencrypted,
  so use `https` (and **Trust this certificate**) where your trainer supports it. A certificate from a
  [certificate authority of your own](#a-certificate-authority-of-your-own) saved on the setup page is
  checked against it, with nothing to trust here. A self-signed certificate (wakesmith with `--https`, for example) is refused until
  you press **Test**, check the SHA-256 fingerprint the page shows against your trainer's, and press
  **Trust this certificate**. The device then sends only to a trainer showing exactly that certificate,
  and says "certificate changed" if it ever shows another. Changing the address forgets the trust.
- The token stays on the device. The setup page never shows it again, a settings file and the
  diagnostic bundle leave it out, and the remote API can only read where clips go. Home Assistant can
  turn sending on or off once an address is saved on the setup page, and can't set the address or the
  token.
- **Turning Keep wake clips off deletes every clip on the device, the ones not yet sent with them.**
  Takes from **Record wake word** waiting to be sent go with them, unless **Send wake clips to** is
  **wakesmith**: then they stay until they reach it.

**The format a custom receiver gets**, for anyone building one. For each clip:

```
POST {url}/api/clips
Authorization: Bearer <token>            (only when a token is set)
Content-Type: multipart/form-data
```

with two parts:

- `meta`: `application/json`, for example
  `{"name":"20261012-213301-123-s1-p0.79-c0.90","device":"office","kind":"wake","at":"2026-10-12T21:33:01Z","slot":1,"model":"hey_jarvis","score":0.79,"cutoff":0.9}`.
  `name` is the file's name without `.wav`, `device` the device's node name as Home Assistant spells it in its actions (`esphome.living_room_wake_clips` is `living_room`), the same in `X-Source-Device`, `kind` is
  `wake`, `mistake`, `noise` or `nearmiss`, and `at` is UTC.
- `audio`: `audio/wav`, 16 kHz mono 16-bit, about four seconds, with the filename `<name>.wav`.

Errors are best answered as JSON, `{"ok": false, "error": "..."}`: the `error` text is shown in **Wake clip sending** and by Test. Answer with any 2xx when you have it (`{"duplicate": true}` for one you already had counts as sent), 401
for a token you refuse, 400, 415 or 422 for a clip you will never take, and 5xx, 408 or 429 for a try
later. Any other answer, a redirect included, stops the device from sending until its settings are saved
again. The test is `GET {url}/api/clips/ping` with the same header: answer 2xx.

Tater Trainer gets its own format instead: `POST {url}/api/upload_captured_audio_raw` with the WAV as the
body, and the details in `X-Audio-Format`, `X-Original-Name`, `X-Source-Device`, `X-Wake-Word`,
`X-Event-Type`, `X-Captured-At`, `X-Max-Probability`, `X-Probability-Cutoff` (these last two on
microWakeWord's own 0 to 255 scale, which is what it reads) and `X-Notes` headers.

#### Record wake word

For wakesmith, the device can record a counted run of takes of its own wake word and send each one as
an example of the word. Start it with **Record wake word** under **Sound & Voice** on the screen of a
Show or a Spot (choose **Takes to record**, 5 to 50, 20 to begin with, and **Seconds between takes**, 2
to 10, 3 to begin with, then **Start**), or under **Record takes of a word** on the setup page, which on
a Dot is the only way in: the device then waits a minute for **Start** on its screen or a press of the
action button. It needs **Send wake clips to** set to **wakesmith** and the device's clock set; until
then it says which to set first. **Start** in the device's own settings is the consent by itself; a run
asked for on the setup page also needs **Record takes of a word** switched on (Privacy & Security), as
any recording a browser asks for does. While takes of a word recorded on the setup page wait there to be
downloaded, a run waits until they are downloaded or thrown away. The count and the gap are remembered
until the device restarts.

The takes are of the wake word in the first slot that has one. With two wake words loaded, a **Wake
word** row under **Start** on the screen, and a **Wake word** choice on the setup page, say which word
the run is of; − and + switch between them. Like the count and the gap, the choice is remembered only
until the device restarts, and a chosen word that is no longer loaded goes back to the first one.

Before each take the device beeps; say the wake word after the beep. The screen says which take it is
("Take 7 of 20") and when to say it, and has **Stop**; a Dot's ring pulses amber for the whole run.
Between takes, move around the room or turn on a fan or the TV, so the takes are not all alike. A take
the device didn't hear (nothing stood out from the room, or the word was said over the beep) is asked
for again with the same number, and nothing is sent for it; three in a row end the run. The device
doesn't answer its wake word during the run, and nothing said in it becomes a wake clip. Stop, the
action button, a mute, a call or a ring end it, and the takes so far still go. **Send wake
clips to** moving off that wakesmith or its address, or **Record takes of a word** being turned off,
ends it too, and deletes the takes still waiting. Anything else the device plays during a take (an announcement, a
reminder, a chime, the music) is never kept as one. The setup page closing doesn't end a run that has
started.

Each take is the frame the wake word scores (after the noise reduction while it is on) with a little of
the room either side, cut to one take, and sent the same way as a clip, with the same address checks,
pacing and backoff, to wakesmith only (not Tater Trainer or Custom), whether or not **Keep wake clips**
is on. They wait in a `take/` folder beside the clip folders until they are sent, the newest 100 at
most, and each is deleted once wakesmith has it, or refuses it for good (400, 415 or 422). All the
takes still waiting are deleted when **Send wake clips to** moves off wakesmith or to another address,
when **Record takes of a word** is turned off, and when **Keep wake clips** is turned off while takes
have no wakesmith to go to. Their `meta` is `name`, `device`, `"kind": "take"`,
`at`, `word` (the wake word's model name, what a clip sends as `model`), `index` (which take of the run,
from 1), `run` (one id for the whole run), `frame` (`"heard"` with the noise reduction on, `"plain"`
with it off) and `front` (the wake word's front end: `"tflm"`, `"zserge"` or `"oww"`).

### Watching the wake word scores

The setup page shows what each word the device listens for is scoring, so a threshold can be picked by
watching instead of by reading the device's log. It is under **Voice**, after **Wake words of
your own**, on a device with microphones.

- The table has each word listened for right now: the wake words, the stop word, the hang-up word
  during a call, and the command words while music plays. For each it gives the model, its slot as the
  log numbers it (`slot=104`), its threshold, and what a score is judged against now. During
  playback with echo cancellation active, wake words use their **Wake word threshold (playing)**, which can
  be higher or lower than the normal threshold. The stop word has a
  fixed 0.10 allowance over a ring, an answer or an announcement, and none over music alone;
  command words and the hang-up word during a call get none.
- **Last heard** lists the latest detections, near misses, wakes the device was unsure of (with
  **Confirm wake with Home Assistant** on: a score over its threshold but under the wake word's), and
  words that became ready or were taken out, each with the numbers its line in the log has.
- A near miss is a word that scored at least 0.5 and stayed under what it was judged against. Over a
  ring, an answer or an announcement with echo cancellation active, the stop word also counts one from 0.15 under what it is
  judged against, if that is lower (never under 0.30): it is then judged against 0.50 at any threshold
  up to 0.60, and a try that came close would leave nothing behind. With a 0.60 cutoff that is from
  0.45, with 0.50 from 0.35; in a quiet room it is 0.5, as for every other word. The ones under 0.5 have
  the floor they were judged by at the end of the log line (`floor=0.35`), and the cutoff in force when
  the word peaked (for a "stop" said just as an answer ends, the one for playback). While the device's own alarm, timer or
  reply sounds, the stop word's floor is 0.20 instead, and a near miss from there hushes the ring or turns the
  reply down for a moment so the next "stop" is heard. A wake word's near miss over the reply doesn't turn it
  down: with a voice close to the wake word, the reply itself can score as one. Otherwise they are only listed and logged: they don't
  duck the music or get kept as a wake clip, as a near miss from 0.5 up still does.
- **Watch** draws each word's highest score in the last two seconds as a bar, with a line where its
  cutoff is, and adds what is heard as it happens. Scores just after a wake or an unmute, while the device
  holds detections back, don't count toward the bar. Without script, **Refresh** brings the table and the
  list up to date.

To pick a threshold, press **Watch** and say the word ten times from where people say it. Real tries
that peak just under the line mean the threshold can come down a step; a sound that isn't the word
peaking over it means it should go up. The thresholds themselves are set in Home Assistant or on the
device's screen.

The scores are numbers, never audio, and are kept only in memory: the last 64 events, and the peaks
from moment to moment only while the page is watching, for ten seconds after its last look. They are
behind the press like the rest of the page, and watching doesn't keep the page open.

A "stop" said over an answer is easy to miss on the bar, so the device's log keeps one number of it,
the way it keeps `wake detected` and `wake near miss`: as each answer ends, a `stop word over the
reply` line has the stop word's highest score while the answer was on its way and playing, and the
cutoff it was judged against. It is the best of the whole answer, so to compare, say "stop" once an
answer, and let a few answers play with nothing said.

### Recording takes of a word

For training a wake word, or a command word, on what this device really hears, the setup page can
record takes of it on the device's own microphones and hand them over as a folder of WAVs, ready to
import into wakesmith as [real voices](training-wake-word.md#3-add-real-voices), or to use as
[your own voices](training-wake-word.md#4-add-your-own-voices) when training by hand. It is under
**Voice**, after **Wake word scores**, on a device with microphones.

It needs **Record takes of a word** switched on, under Privacy & Security on the device's screen or in
Home Assistant (a Dot has the switch in Home Assistant). It is off on a new device, the Remote API can
only read it, and a settings file never turns it on.

1. Type the word the way you say it, choose whether the takes are of the word or of something that
   sounds like it (a negative set, for the model to learn is not the word), and press **Record**.
2. The device plays a short note and waits a minute for a press: the action button on a Dot (its ring
   pulses white while it waits), or **Start** on the screen of a Show or a Spot, behind the settings
   lock if there is one. The setup page alone can't start a recording. Pressing **Record** again while it
   waits changes the word but not the minute, and after three in a row that nobody started (each
   within ten minutes of the one before), asking is refused for ten minutes.
3. A chime says it has started. Say the word, wait a second and say it again, 20 to 30 times, near and
   far, facing the device and facing away. The screen says it is recording, with **Stop** on it, and a
   Dot's ring pulses amber. Mute the other devices nearby first: they hear it too.
4. **Stop** on the page or the screen, the action button, or two minutes ends it with a second chime,
   and it is cut into one take for each time the word was said.

Then listen to the takes on the page and download them: a zip with a folder of 16 kHz mono 16-bit
WAVs, one take each with a little of the room either side, and a `takes.json` that says where each came
from in the recording and what was left out and why (too short or too long for a word, said while the
device was making a sound, cut off by the start or the end of the recording, or more than 60 takes; a
word begun in the second after the start chime is left out, since part of it may have been lost to the
chime). A folder of takes of something like the word is named `not_` and the word.

It won't start while the microphones are muted, during a call, the intercom, a talk through a camera,
an announcement being recorded or a ring, while a request is running, or while anything is playing
(pausing it is enough), since the takes would carry it. A mute, a call, a talk through a camera or an
announcement during a recording throws it away; a ring ends it and keeps the takes from before, and the
stop word still stops the ring. A word said while it records, or in the second after, doesn't wake the
device, act as a command or the stop word, or get kept as a wake clip.

How this differs from [Wake word clips](#wake-word-clips): clips are kept only around a detection or a
near miss, so a word with no model yet gives none, and each is the four seconds up to the event rather
than a take with the room either side. Takes are the word said on purpose, into this device's own
microphones, before there is any model. And unlike a phone next to the device, they are what the wake
word itself hears: the microphones mixed and leveled the same way.

The takes are kept only in memory, never on the device's storage, and only for the browser that asked
for them: another browser let into the page can't see them, download them or record over them. They
are gone when you throw them away, record again, switch Record takes of a word off, restart the device,
or within a few seconds of the setup page closing, and a download still running stops there too. They
come to your browser over the setup page, on your own network without encryption. They are your own
voices: keep them on your own machine.

### Recent voice requests

The last 10 voice requests the device took are listed on the setup page, under **Voice**, after
**Send wake clips to**, on a device with microphones. Newest first, each line shows the time, which
assistant (slot) answered, the wake word's score, what was heard, the reply, how it ended (completed,
stopped, interrupted, cut_off, answered_elsewhere or wake_rejected, or no_speech or error), and how long listening,
thinking and replying took, where the device has those times. Refresh brings it up to date, and Clear
empties it.

It is kept only in memory: never written to storage, never in the diagnostics download, never sent
anywhere, and gone when the device restarts. It is filled from the same place as the
`esphome.techo5_voice` event, so it matches it, and it follows **Send voice text**: with that off, the
words are not kept here either, and the lines say so. A device without microphones doesn't have it.

### Wake word on Home Assistant

The device listens for the wake word itself. Two switches on the device in Home Assistant let Home
Assistant's own wake word engine help. Both are off by default. Use them when the device's models
don't hear you well, for example when they were trained on voices that don't sound like yours, or
when you want a model the device can't run.

Home Assistant needs a wake word engine first: add one, such as the openWakeWord add-on or its
Wyoming integration, and pick it and the wake word in the voice assistant the device uses (Settings →
Voice assistants). Home Assistant listens for one wake word per voice assistant.

- **Wake word on Home Assistant**: while the device is idle, it sends its microphone audio to Home
  Assistant all the time, and Home Assistant's engine listens for the wake word too. It uses the first
  voice assistant's wake word. When Home Assistant hears it, the device chimes and the request goes on
  as usual, with no extra delay. You can speak right after the wake word, without waiting for the
  chime, as with the device's own wake word. With the wake sound off, the device listens for a moment
  (up to about 0.2 seconds) to hear if you went straight on. If you did, it starts a new request so
  the first word isn't lost, and Home Assistant shows a short, empty one before it. The device's own
  wake words still work alongside: a wake the device hears itself first closes the stream, which can
  add up to about a second before the chime, and a word both hear opens one request. After a request, an announcement or a question from Home Assistant, the stream starts again
  on its own.
- **Confirm wake with Home Assistant**: the device keeps listening, and only asks Home Assistant
  about a wake of the first wake word that it wasn't sure of. A wake that scores at least **Confirm
  threshold** (0.70 to start with) but under the **Wake word threshold** sends Home Assistant about two
  to three and a half seconds of audio: the two seconds before the wake, and up to one and a half after
  while Home Assistant listens. If its engine hears the wake word, the request goes on. If not, nothing
  happens: no chime and nothing on the screen. A wake over the Wake word threshold works as before and
  sends nothing extra. On a Raspberry Pi 5 with openWakeWord, Home Assistant answered in about half a
  second, so a confirmed wake chimes about that much later. **Last wake score** shows a confirmed
  wake's score, which helps when setting the thresholds.

  A steady sound that scores close to the wake word, like the TV, could be asked about over and over,
  so checks are spaced out: at least 5 seconds apart, and longer after each one Home Assistant doesn't
  hear, up to a minute. A wake the device or Home Assistant does hear starts that over. Nothing is asked
  about for a few seconds after a call or a talk through a camera, so none of it is sent.

  **Confirm below nearest-device score** (0 to 30 dB, 0 = off) checks wakes over the Wake word
  threshold too, in a house with **Nearest device answers** on. A TV across the room can score as
  high on the wake word model as someone at the device, but it doesn't stand out as clearly. When
  this device answers a wake that it heard less clearly than this number (the `clarity` in the
  log's "nearest device: answering" line, before any **Nearest device offset**), it asks Home
  Assistant first, as above, and answers only if Home Assistant hears the word too. A value of 8 is a
  good start: real wakes at the device usually score well over 10. A wake that can't be checked (Home
  Assistant restarting, the device busy, or an alarm or timer ringing, which a wake word silences at
  once as always) is answered as usual, and the 5-second spacing doesn't hold these back, so the
  setting only drops a wake Home Assistant's engine didn't hear. With no other TECHO5 device in the
  house to compare with, there's no score and nothing changes. With a slow Home Assistant (over a
  second to answer), the first moment of a request said straight after the wake word can be cut off.
  From v1.6.94 the scores are higher in a quiet room, so look at yours in the log again and raise the
  number if a TV gets past it. It needs Confirm wake with Home Assistant on, and it checks the first wake word only.

What to know before turning them on:

- **Privacy.** With Wake word on Home Assistant, everything said in the room goes to Home Assistant
  while the device is idle, not just what follows the wake word. Confirm sends about two to three and a
  half seconds at a time, only for a wake the device wasn't sure of, and spaced out as above.
- **Network.** Wake word on Home Assistant sends about 32 KB a second from each device, all day.
  Home Assistant runs its engine once for every device streaming to it.
- **What stays on the device.** The stop word, a ringing alarm or timer, announcements, calls and
  talking through a camera are always handled on the device. A wake word Home Assistant hears over a
  ringing alarm or timer silences it, as the device's own does. Nothing is sent during a call, a talk
  through a camera, or while the microphones are muted, and turning a switch off stops sending at once.
- **If Home Assistant can't listen** (it's restarting, or its voice assistant has no wake word
  engine), the device goes back to listening for itself and tries Home Assistant again later.
- Confirm does nothing while Wake word on Home Assistant is on, since Home Assistant is already
  listening.
- **If Home Assistant never confirms a wake**, check the wake word in each voice assistant (**Settings →
  Voice assistants**). One saved with an older version of the engine can have an ID the engine no
  longer lists, such as `hey_jarvis_v0.1` where it now lists `hey_jarvis`. Home Assistant shows no
  error for it and answers no to every check. Pick the wake word again from the list. After 10 checks
  in a row that Home Assistant didn't hear, the device's log says so.

#### Hey Jarvis and high voices

The **Hey Jarvis** that comes with TECHO5 misses high voices more than low ones
([#1325](https://github.com/HuskerMinion/techo5/issues/1325)). openWakeWord has a Hey Jarvis of its own that
hears them much better: about 97% of women's voices in our test on a computer, against 68%. It isn't part
of TECHO5, and the setup page can't add it, but Home Assistant can listen with it:

1. Add the openWakeWord add-on to Home Assistant.
2. Go to **Settings → Voice assistants**, open the assistant your device uses, and pick openWakeWord and
   **Hey Jarvis** as its wake word.
3. On the device's page in Home Assistant, turn on **Wake word on Home Assistant**.

While it's idle, the device then sends its microphone sound to your Home Assistant all the time. If you don't
want that, **Okay Nabu** hears high voices better than the Hey Jarvis on the device. openWakeWord's models are
free for personal use, not for commercial use
([license](https://github.com/dscripka/openWakeWord#license)).

### The nearest device answers

**Nearest device answers** is a switch of the device's in Home Assistant, under its configuration, on
by default; it does nothing until the devices share a house word. With two devices in earshot, Home Assistant answers whichever reaches it first,
which is the faster one and not always the one you spoke to. With this on, a device that hears its
wake word tells the others how clearly it heard it and waits a moment to hear from them, and only
the one that heard it best answers. The others go back to listening. It is on on
every device unless you turn it off; they need the same house word, set on each device's setup page
or handed from one device to another ([Adding a device to the house](#adding-a-device-to-the-house)),
which signs what they tell each other so nothing else on the network can silence them. Make it a long
phrase, 16 characters or more: anything on the network that hears the devices can try words until one
fits. The house word is case-sensitive: it has to match exactly, capitals included. When another device refuses this one's
announcements for having a different word, the setup page names it next to the house word for an
hour, and the log says so.
With the switch on and no house word, the setup page and the device's log say it is doing nothing, and the **House word** diagnostic in Home Assistant reads `Not set`.

The wake sound doesn't wait for that. A device that heard its wake word for sure and clearly chimes the
moment it hears it, as a device on its own does, and the devices decide while you go on talking. The
one that answers opens its turn without a second sound; the others go quiet: nothing on their screen
or ring, no ducked music, and nothing sent to Home Assistant. That is why the listening screen, and on
a Dot the ring light, comes up one window after the chime: only on the device that answers. So two devices that both heard you both
chime, and the chime of one that didn't answer may be heard faintly at the start of what the other
sends. A wake that may not open anything still chimes only once it does, as before: one the device
wasn't sure of, one heard faintly (Confirm below nearest-device score), one said over the device's own
reply, and one held for a moment to see if a command word such as "next song" was meant. So does a
wake word over a ringing alarm or timer, which silences the ring and then chimes, and a device on a
release before this one. An alarm or timer that starts ringing during the window drowns the chime, so
the device that answers silences it and chimes again. When Home Assistant's Voice Support is checking
wakes (below), the wake sound also waits for Voice Support's answer rather than playing at the word,
so only the device that answers chimes and a turned-down wake stays silent.

How clearly is how far the wake word stood out from that device's own room, so a device with hotter
microphones or in a louder room does not win for that alone. Nothing you say during the wait is
lost: it is sent with the rest. A device that has already answered keeps the turn, even if a device
that heard you better speaks up a moment later; and a device that could not answer just then (Home
Assistant out of reach, say) does not take part, so it never silences one that could. If no other
device answers in time, for whatever reason, the device answers as it would without this, so the
worst a fault can do is what happened before: two devices hear you and Home Assistant picks the
faster. A wake word heard by Home Assistant's own engine (above) is settled by Home Assistant as
before.

A wake the device wasn't sure of and asks Home Assistant about (Confirm wake with Home Assistant,
above) takes part too. As it asks, it tells the others how clearly it heard the word. A device that
heard it for sure but less clearly waits for Home Assistant's answer, up to about two seconds,
instead of answering at once. If Home Assistant hears the word, whichever device heard it more clearly
answers; if not, the one that was sure answers. The log on the waiting device says "nearest device:
waiting on a device asking home assistant". A device on a release before this one doesn't wait, and
answers as it did before.

**Nearest device window** (100 to 500 ms, 300 to start with) is how long a device waits to hear from
the others. Every wake word waits this long before its turn opens. A wake heard for sure and clearly
chimes at once anyway unless Home Assistant's Voice Support is checking wakes; the ones listed above
(not sure, faint, over the device's own reply, held for a command word, over a ring) chime only when
the turn opens, after the wait. Raise it if two devices
sometimes both answer, or a nearer one loses; lower it if the wait is noticeable on those. **Nearest device offset** (-30 to 30 dB, 0 to
start with) is added to how clearly this device heard you: raise it on a device that loses when you
speak right beside it, lower it on one that answers from across the room. The log shows each
device's score on every wake word. If the device that heard you best loses Home Assistant during the
wait, the others have already stood down: you hear that one's error, as you would with only one
device, and say it again.

A bridge to another system's satellites can take part too: it advertises itself as a device
(`_techo5._tcp`) and answers `POST /nearest`. If its record carries the TXT entry `calls=0`, it takes
part in Nearest device and nothing else: no device offers it for intercom calls, announcements or
settings sharing, and the setup pages don't list it among the house's devices.

### Voice Support (Home Assistant 2026.12)

Home Assistant 2026.12's Voice Support app checks a satellite's wake word a second time on the
server: it hears the wake word again and ends a wake that wasn't the word, and when several
satellites of any make hear one wake word, it lets the one that heard it most clearly answer and
quiets the others. There is nothing to set on the device. Every TECHO5 device with microphones tells
Home Assistant it can take part. Home Assistant asks for it only when the Voice Support app is
running and every wake word active on the device is one the app checks ("Okay Nabu", "Hey Jarvis"
and "Hey Mycroft" in its 0.3.0). A device whose wake word the app doesn't know works exactly as
before.

When Home Assistant asks, a turn opened by the device's own wake word sends the two seconds up to the moment it
heard the word, and the 0.3 seconds after it, ahead of the command, with the word's id and how surely the device heard it. The
device's own end of speech, its "did you say anything" check and turn recordings leave that audio
out. While Voice Support is checking a wake, the wake sound is held instead of playing at the word:
it plays once Voice Support accepts the wake, or after one second if no verdict has arrived yet (with
no second sound if acceptance comes later). A wake the app turns down makes no sound at all — no wake
sound, no error sound and no red light — while microphone audio still streams from the moment the turn
opens so nothing said during the wait is lost. When Voice Support is not checking (older Home
Assistant, the app off, direct pipeline, realtime voice, add-on wake words or wake calls), the wake
sound plays as before. During a call,
or just after one, the device sends no wake audio when less than a second of it is free of the call.
The log says "home assistant requested wake word audio" when Home Assistant asks for it and "stopped
requesting" when it no longer does. Nearest device answers keeps working beside it: the devices
still decide among themselves first, so Voice Support sees one of them.

### Adding a device to the house

Instead of typing the house word on every device, type it on one and hand it to the others from there.
A device that was reset or replaced is added again the same way.

1. On the new device's setup page, in the Announcements card (Voice tab, or Sound on a device without
   microphones), press **Join a house**. This works the same on every device, with or without a screen
   (on a Dot, hold the action button to open the setup page). For three minutes the device says on the
   network that it has no house word and takes an offer of one; **Stop** ends that sooner.
2. On the setup page of a device that has the word, the new one is listed as **New device nearby**,
   with its address, within a few seconds: press **Add to this house** next to it.
3. Both show the same six-digit code: that setup page, and the new device's screen. A device without a
   screen shows it on its own setup page (hold the action button to open it), which shows it by
   itself, large, with the name and address of the device offering it.
4. On the new device, tap **Allow** if the codes match. On a device without a screen the light ring
   pulses green while the offer waits, from two seconds after it came, and a press of the action
   button then allows it; at any other time the button does what it always does. A screen locked with
   a PIN asks for the PIN first.
5. Back on the first setup page, **The codes match: send the word** comes up once the new device has
   allowed it. Press it.

The new device keeps the word as if it had been typed. If the codes differ, press **Cancel** on the
setup page or **Not now** on the new device: something else on the network is in between. If joining
keeps failing, type the house word on the new device instead: it does the same.

How it stays safe:

- Nothing joins by itself. Join a house needs a browser let into the new device's setup page, Add one
  let into the setup page of a device in the house, and Allow somebody at the new device. A device
  nobody opened to join takes no offer, doesn't say it has no word, and answers nothing more on its
  web port than before.
- The two devices make fresh keys for this one handover (X25519), and the code comes from both keys and
  both names. The device offering the word commits to its key before it sees the other's, so a device in
  between can't pick keys that give both sides the same code: it gets two different codes, which is
  what comparing them catches.
- The word is sent only once the new device has allowed it, with its answer signed by a key from the
  exchange. The word travels encrypted (AES-256-GCM) with a key from the exchange and bound to it. A
  changed, replayed or late message is refused and ends the offer.
- Each side shows where the other is on the network. The setup page adding a device warns when two
  devices answer to its name, or when its address changed in the last few minutes; Add goes only to
  the address it showed. The new device says the address the offer came from, and warns when that is
  not where the device of the name it gave is.
- An offer lasts three minutes and carries one handover. A new device takes one offer at a time, held
  to the exact address it came from. If a second offer comes once one has shown its code, even from the
  same address, neither is taken and the device stops taking offers: its setup page says two offers
  came at once, and **Join a house** opens it again. Whatever offered last is never taken for the
  device you pressed Add on, and a press of the button as an offer has only just come allows nothing. A device takes at most three offers
  in ten minutes from any one place on the network (an IPv6 sender counts by its /64) and twelve from
  all of them; a device in the house makes at most five Adds in ten
  minutes. Only the device that made an offer can cancel it or send anything more for it.
- A device that already has a house word takes none this way, so a word that is set can't be changed
  from the network. To change it, type it on the setup page.
- The word, the keys and the code are never written to the log.

On a device without a screen the code is only on its setup page. Compare it there before pressing the
action button: a press without comparing still works, but then nothing checks that the word went to
that device and not to something in between.

### Sounds of your own

The sounds a voice request makes can be recordings of your own. On the setup page, go to **Sound**,
**Sounds of your own**. Each sound has **Play**, which plays what the device plays now,
quietly; a file to choose and **Upload** to send a recording for it; and, once it has one, **Use the
device's own** to go back to the stock sound. The device checks a file as it arrives and refuses one it can't play, with
the reason, so the sound before it stays. Nothing is converted on the device: send a WAVE file in the
format below.

Or copy a WAVE file named for the sound into the device's sounds folder over SSH
([Set the SSH authorized keys](actions.md#set-the-ssh-authorized-keys)). The folder is
`/data/misc/echolocal/sounds` on an Echo Dot, and `/data/misc/techo5/sounds` on everything else.

| File | Plays in place of |
|---|---|
| `wake_word_triggered.wav` | the wake sound, and a follow-up's, where **Wake sound** is Home Assistant |
| `failure.wav` | the falling notes when a request cannot be served |
| `canceled.wav` | the notes when a request is dropped |
| `timer_finished.wav` | a finished timer, and the Home Assistant alarm sound |
| `alarm.wav` | an alarm, where **Alarm sound** is **Your own** (without one it rings with the Home Assistant sound) |
| `mute_switch_on.wav`, `mute_switch_off.wav` | muting and unmuting the microphones |
| `listening_ended.wav` | the moment the device stops listening and waits for the answer (silent without one) |
| `button_press.wav` | a button held (the mute button's hold) |
| `volume_change.wav` | each press of volume up or down |
| `bluetooth_connected.wav` | a Bluetooth device connecting |
| `drop_in.wav` | the chime before a Drop In opens a room's microphones |
| `announcement.wav` | the chime before an announcement, spoken or recorded |
| `intercom_ring.wav` | the ring of every incoming call, intercom or phone, where **Call ring** is **Your own** |
| `doorbell.wav` | the chime when somebody presses the [doorbell](#a-doorbell) |

The timer and mute files play where **Home Assistant sounds** is on, and an alarm set to the
Home Assistant sound plays `timer_finished.wav` either way. A file has to be 16-bit, at
48 kHz, mono or stereo, and at most 10 seconds long. It plays at the level it was recorded at, as the
stock sounds do. The microphones stay open while the wake sound plays, and echo cancellation takes most
of the sound out of what is sent, so words said straight after the wake word are kept (and, with
**Microphone pre-roll with wake sound**, the ones said before the device had heard the word). Some of a
loud or long wake sound can still reach speech-to-text, mostly in the first request after a restart,
before the canceller has learned the speaker, so a short, quiet wake sound works best. If you turn
**Microphone echo cancellation** off, the device goes back to waiting for the wake sound to fade before
it listens, and a long one then cuts off the first words. The wake word is not acted on while the unmute
sound plays and for a moment after, so the device does not take its own sound for the word: a long
`mute_switch_off.wav` keeps it deaf for as long. ffmpeg converts anything else:

```sh
ffmpeg -i chime.flac -ac 1 -ar 48000 -c:a pcm_s16le wake_word_triggered.wav
```

The volume, button, Bluetooth, listening-ended, Drop In and announcement sounds are quick, so they may be at most
2 seconds long; the others keep 10 seconds. A sound that is too long is refused with the reason.
The wake sound is the one for **Wake word tone** (**Wake sound** on the screen) set to **Home Assistant** on each assistant; the built-in tones
(chirp, ding, rise) stay as they are.

**Sound packs** keep all of this together. **Save sound pack** (under **Sounds of your own**)
downloads one `sounds.soundpack` file holding every sound of your own, and **Load sound pack** puts
the sounds from such a file on a device. A pack holds sounds only: no settings and nothing private. Loading
checks every sound the way an upload is checked, and refuses the whole pack if anything is wrong
or if it holds anything else (other file types, folders, paths, or more than 12 MB). The sounds a
pack does not hold stay as they are.

A new or changed file plays the next time its sound does, with no restart, and deleting it brings the
stock sound back. A file the device cannot play leaves the stock sound playing, and the log says why.

Alarms and timers work by voice, on the screen, and from Home Assistant. See
[docs/actions.md](actions.md) for all of them. Snoozed by mistake? Turn the alarm off, and its snooze
goes with it; turn it back on and it rings at its next time. A one-time alarm is already off once it
has rung, so delete it instead, or cancel the snoozes: the Snoozed row on the screen, or Cancel snoozes
on the setup page. An alarm followed from a Home Assistant helper works the same way when its on/off
switch is turned off.

**Alarm sound** (the Alarms card, the setup page, or Home Assistant) picks what alarms ring with.
**Your own** rings with `alarm.wav`, sent from **Sounds of your own** above; it can be up to 10 seconds,
and plays again after a short pause for as long as the alarm rings.

**Gets louder** (the Alarms card, the setup page, or **Alarm gets louder** in Home Assistant) starts an
alarm quiet, 30 dB under its ring volume, and brings it up evenly to the ring volume over 30 seconds, 1,
2 or 5 minutes. **Full at once**, the default, rings at the ring volume from the first chime. Timers
always ring at full.

**Said as it rings** (the Alarms card, the setup page, or **Alarm words** in Home Assistant) is what
an alarm says after its first chime: **Its words** (the default) says the words an alarm was given,
**The time and its words** says the time first ("7:05 AM. Take the trash out"), so an alarm with no
words still says something, and **Nothing** leaves the ring alone. The time follows the clock's 12
or 24 hour setting; AM and PM are said only with the screen language on English or all languages,
and otherwise a 12 hour time is the hour and minutes alone. A Dot has no clock setting, so it says a
12 hour time. Words that only say "alarm" are not said. The chime holds back for up to nine seconds
while they are said. Home Assistant speaks them, in its assistant's voice and language, so with Home
Assistant out of reach the alarm rings without them.

**Wake with light** lights the room for a while before an alarm: the screen on a Show or a Spot, the
light ring on a Dot. Set the default on the Alarms card, the setup page, or **Wake light minutes** in
Home Assistant, and give an alarm its own in its editor (5 to 30 minutes, or off).
Once an alarm with a wake light rings, the light stays at
full while it rings and while it is snoozed. When you stop it, the light stays at full until the
next alarm if that alarm's own wake light has already started; otherwise it goes off. So with half
an hour of light, alarms at 8:00 and 8:30 are one light from 7:30 until the second is stopped, and
an 8:00 alarm snoozed until 8:36 carries the light on to a 9:05 alarm. A stop with nothing ringing
turns a held light off: the stop word, the action button, a tap on the light's page, or **Stop alarm
or timer** in Home Assistant. That is also why a stray "stop" the device hears with nothing playing
lets a held light go. On the device a snoozed alarm still comes back, just without the light
held until then; Home Assistant's Stop cancels the snoozes as well. Turning a Show's screen off while
the light is held keeps it off until that light is over or the next alarm rings. **Wake light
brightness** (percent) and **Wake light color** (like `#ff9b1a`, empty while off) show it in Home
Assistant, for room lights to follow; see [docs/actions.md](actions.md#follow-the-wake-light).

**Skip** on the light's page, on a Show, leaves that one occurrence out while the light is coming up
before a normal repeating alarm: the alarm keeps its on/off and its days, and its next morning is its
usual one. A light-only alarm is not offered it — its light is all it is — and neither is a one-off,
a reminder or a silent alarm. The press is answered on the device by a card that names the alarm and
says what came of it and which moment it was about, shown at night as soon as the press releases it;
Home Assistant hears nothing of that card, which is the device's own. The skip stays through a restart,
isn't saved in a settings file, and goes when the alarm is deleted.

**Light only** in an alarm's editor (and on the setup page) makes it a wake light and nothing more:
the light comes up as above, and at the alarm's time there is no sound and nothing to dismiss; the
night ends instead, so the screen is back as by day until the night hours next start. The light
stays at full for 30 minutes after the alarm's time, so room lights following it do not go dark at
wake time, then goes off. A stop with nothing ringing turns it off sooner, as above, and so do
an alarm that rings in that half hour ending, stopped or rung out (a snooze keeps it),
and turning the light-only alarm off or deleting it. The half hour is not saved: a restart inside
it turns the light off. A
light-only alarm always has a light: its own, the default, or 30 minutes when both are off; its
editor's **Wake with light** row shows the minutes it gets. On a Dot, which has no screen, it is the
light ring's sunrise and nothing else: no sound, and no night to end.

**Wake with** in an alarm's editor (and on the setup page) wakes with music in place of the alarm
sound: a station from the radio's list, as the radio page shows it, or one of Music Assistant's
favorite playlists, albums or radio stations (with a music library set up on the device). On a Dot,
set it on the setup page or with the [alarm_wake_with action](actions.md#wake-with-music). The music
plays on the device's own speaker at the **Ring volume**, not the music volume, for as long as the
alarm rings, so a volume turned down (or muted) the night before doesn't make it quiet; the music
volume is back as it was when the alarm ends. The alarm is a ring as any other: it shows, **Gets
louder** brings the music up from quiet to the ring volume, a press that quiets the ring quiets the
music, and Stop stops it. Snooze pauses a Music Assistant favorite and resumes it where it was when
the snooze ends; if that doesn't work within 4 seconds (the queue is gone, say), the favorite starts
again from the top. A radio station is live, so there is nowhere to resume from: Snooze stops it and
it starts again when the snooze ends. If the music isn't heard within 8 seconds, stops for 8 seconds
while the alarm rings, or can't play at all (no network, Music Assistant not set up or not answering,
the station gone from the list), the alarm sound rings instead, so nobody oversleeps. With the ring
volume at 0 the alarm sound rings, silent, as it would for any alarm. The wake light works as with
any alarm. A light-only or silent alarm has no **Wake with**.

A dashboard card can open the alarms on a Show or a Spot: see
[docs/dashboards.md](dashboards.md#alarms).

### How loud the room is

**Ambient noise sensor** (a switch of the device's in Home Assistant, under its configuration; off
on a new device) gives Home Assistant an **Ambient noise** sensor: how loud the room has been over
the last five seconds, in dBFS, rounded to a whole decibel and sent when it moves by 2 or more. Use
it to turn the voice down when the house is quiet at night, or to notice the TV is on in another
room. Only the number leaves the microphones, never sound, and with the switch off the sensor reads
unknown.

It holds its last reading while the device makes a sound of its own (an answer, music, an
announcement, a ring) and for a second after, and through a voice request, a call or a talk through
a camera, so the device's own voice and yours talking to it never show in it. It reads unknown while
the microphones are muted (**Microphone mute** on). If it stays unknown with the
microphones live, the device log says why each time the reason changes: look for `ambient noise has no
reading`.

dBFS is measured against the loudest sound the microphones can take, which is 0, so a room reads
below it, and a quieter room reads lower. It is not a calibrated sound level. **Microphone gain**
moves it by the same number of decibels, and **Microphone mixing** moves it too: **All microphones**
and **Delay and sum** read a steady room lower than **Center mic** does, and **Beamformer** (offered
on some devices) leans toward the loudest thing in the room. Set both first, then watch the sensor
for a day to learn your room's quiet and loud readings. Sound from another speaker in the room
counts, like any other noise.

### The baby monitor

**Baby monitor** (a switch under Privacy & Security on a Show's or a Spot's screen, and in Home
Assistant on every device with microphones; off on a new device) plays the room's sound, live, in a
browser on your home network. It is for listening to a nursery or a sickroom from a phone in the next
room. A Skylight Calendar has no microphone and does not offer it.

**Who can hear.** Only a browser that has the link, on your own network. Turn the switch on and the
setup page shows the link under Privacy, **Baby monitor**: this device's address and `/baby`,
with a long random key in it (128 random bits, which nobody can guess). Open it on a phone or computer
and tap **Tap to listen** (a browser plays sound only after a tap). It works in Safari on an iPhone, in
Chrome and in Firefox, with no app, but only while the page is open on the screen: a phone that locks
or a tab left for another stops the sound. To listen through the night, keep the screen on and the
phone charging, or use a computer or tablet that stays awake. Back on the page, the sound comes back by
itself. Keep the link private, as you would a password: anyone who has it
can listen while the switch is on. **New link** on the setup page replaces the key, ends everyone
listening and stops the old link working. The link is on your network without encryption, as the setup
page is, so use it on a network you trust. Up to three browsers can listen at once. With the switch
off, the monitor's pages are not there, and an open page is cut off. The key is kept while the switch
is off, so a link you saved still works when you turn it on again.

**What shows it.** While anyone listens, a Show or a Spot draws an amber dot at the top of the screen
(a dark screen keeps its dimmest light to show it), a Dot pulses its light ring amber, and Home
Assistant has a **Baby monitor listening now** sensor, so an automation can tell you. The **mute**
stops the sound at once, ends the listeners, and the page says the microphones are muted; an open
page starts again by itself a few seconds after you unmute. Voice keeps working while someone listens.

**A dark nursery.** **Baby monitor light** (on the setup page under Privacy, with the
link, and in Home Assistant) sets how the device shows a listener:

- **Normal**, as above.
- **Dimmest**: a Show or a Spot draws the dot in a dark amber, and a dark screen stays at its dimmest
  backlight; a Dot lights one segment of its ring, steady, at the least amber it can show.
- **Off**: nothing shows, and a dark screen stays dark.

Dimmest and Off make it harder, or impossible, for anyone in the room to see that the microphones are
being heard. Use them only in a room where everyone knows the monitor is there, such as a sleeping
baby's. They change only the baby monitor's light: the camera's dot and every other light stay as they
are. The **Baby monitor listening now** sensor works the same whatever you pick. Like the switch, the
remote API can read it but not change it, and a settings file or settings sharing never carries it.

**The sound.** It is what the wake word hears, after echo cancellation and leveling, at 16 kHz mono,
a fraction of a second behind the room (the page keeps about a fifth of a second in hand). On an
iPhone, turn the ringer switch on and the volume up, or the browser plays nothing. The remote API can read the switch but not change it; a saved settings file and
settings sharing neither carry it nor change it, and the diagnostics download only says whether it is on. After a restart it comes
back as you left it.

## 8. Settings lock

A **settings lock** (Show and Spot, off by default) is a PIN the device asks for before its settings
change, so guests and children can use the device without changing how it is set up. The settings
screen still opens without it, and how the device looks, sounds and is used here stays open to
everyone: alarms and timers; the volume, bass and treble, the headphone output and the microphone; the
wake word (while one is set: where none is, choosing one would turn listening on, so that asks for
the PIN), the wake sound and the speaking voice; quiet hours, do not disturb and the sleep timer; the
brightness and the night; the skin, theme, colors, font, text size and clock; and how the clock,
pop-ups, photos and calendar look. What the device connects to, shares or takes from other systems
asks for the PIN: everything under Connections, Privacy & Security and General (Wi-Fi, Bluetooth,
SSH, updates, the time zone, the screen language), streaming and Music Assistant on the Sound card,
which calendars and photo folders it shows, presence detection, the speaker gain, and the wake word's
threshold, which decides how much it hears and sends on. So does what reaches past the device: Now
playing following another player (which puts that player's controls here), a camera's sound on this
speaker, the call button (which dials the phone book), and Ignore room lights (which changes the
light Home Assistant's automations see). The voice assistant itself is chosen in Home Assistant. A
setting behind the lock shows a padlock after its name and asks for the PIN when it is tapped. The PIN pad shows which setting it is for, and the setting changes once the
PIN is right. Once the PIN is in, the rest stay open until the settings close or are left alone for
two minutes. Set it under Settings → Privacy & Security, on the setup page (Privacy), or with the
[settings_lock_pin action](actions.md#set-the-settings-locks-pin). Five wrong tries in a row make
the device wait before it takes another. The **Settings lock** switch in Home Assistant shows
whether it is on; turning it off removes the PIN. The setup page turns it off too, after a box is
ticked to say the settings are then open to anyone at the screen.

While the lock is on, the PIN is also asked for when **Allow** is pressed on the setup page.

For a device a child uses, **Ask for the PIN to open Settings** (off by default; under the Settings
lock row in Settings → Privacy & Security, and on the setup page under Privacy) puts the PIN pad up
before the settings screen opens at all: from the swipe down from the top edge, from the Spot's
menu, and when Home Assistant opens the settings. Cancel, or a wrong PIN, leaves them shut, and the
same five tries apply. Once the PIN is in, the settings open with nothing behind the lock asking
again until they close. It only does anything while a PIN is set, and turning it off is behind the
PIN like the lock's other settings. A saved settings file neither carries it nor changes it.

Whether the lock is on or not, the settings screen closes by itself after a minute with nobody
touching it, and the lock is back on as it closes. It stays up while something is being done in it:
the PIN pad, an alarm open in its editor, the custom colors, or the Wi-Fi and network address pages.

## 9. A fixed address

The device gets its address from the router (DHCP). On an Echo Show or an Echo Spot (not an Echo
Dot) it can be given a fixed one instead, for example one from a range the router does not hand out:
open the setup page, go to **Network → Network address**, choose **Fixed**, and type the
address (`192.168.1.50`, or `192.168.1.50/24` with its prefix), the gateway, and DNS servers if they are not the gateway. On an Echo Show the
same is on the screen, under Settings → Connections → **Network address**, with a keypad; the
[network_address action](actions.md#set-the-network-address) does it from Home Assistant.

A new fixed address is tried before it is kept. If another device already answers for it, or the
gateway does not answer from it, the device keeps the setting it had, and the setup page says why. A
restart in the middle of the trial comes back on the setting that worked last. Once kept, the address
is used as it is at every start, the way any device with a fixed address does, even when the router is
still starting up.

The address belongs to the Wi-Fi it was set on. On another network, or when its gateway has not
answered for five minutes (a router moved to another subnet, say), the device takes an address from
the router instead, so it can still be found; the setting itself is kept. It goes back to the fixed
address by itself once it is on that Wi-Fi again and the gateway answers, checked every minute (after
an attempt that did not hold, half an hour later). Saving the same address again tries it again at
once, and on another network makes it that network's address.

After a change the setup page is at the new address, and the browser has to be let in there again.
Home Assistant follows the device by itself, about two minutes after the change: it first has to notice
that the old connection is gone. To go back to DHCP, choose **Automatic**.

### IPv6

On a network with IPv6, the device's IPv6 addresses are on the setup page's **Status** tab and under
**Network → Wi-Fi**, below the IPv4 address, and an Echo Show or Echo Spot shows the first one on the screen
under Settings → Connections. A unique local address (`fd…`) comes first: it stays the same when the ISP
changes the prefix. That address stays the same from one start to the next on the same network, so a Home
Assistant that reaches the device only over IPv6 can be set up with it once (ESPHome integration, the address
and port 6053) and finds it again after a restart. It is made from a secret the device makes the first time and
keeps on its data partition, never from its hardware (MAC) address; erasing the data partition makes a new one.
Connections the device opens itself use short-lived temporary addresses. An Echo Dot 2nd gen or an Echo 2nd gen on the 3.18
kernel cannot do this, and keeps an address made from its MAC.

### Wi-Fi country

A Show 8 2nd gen, a Skylight and a ThinkSmart View set their Wi-Fi country once they join a network: the country the router
announces, or, if it announces none, the one their time zone names (America/Chicago is the US). On the
world setting they had before, 5 GHz channels are found more slowly and used at lower power. With neither,
the world setting stays. Other devices keep their Wi-Fi driver's own setting.

### Staying on one band

Every few minutes a Show, the Spot, a Skylight, a ThinkSmart View or a Smart Clock looks for a stronger 5 GHz radio of your network and moves its link to one it finds.
On a mesh that steers its devices between its own units, the radio it moves to can be one it cannot join: the
link is gone until it gives up after half a minute, and tries again half an hour later. A song or a stream does
not ride that out. The Dots don't do this.

The **Prefer 5 GHz** switch in Home Assistant (a configuration entity, on by default) turns that off. With it off
the device stays on the band its Wi-Fi joined, and takes off a channel it had held the link to. The Wi-Fi still
picks a band when it joins, and the network can still move the device itself; to keep it on 2.4 GHz for good,
do that in the router or the mesh app (pin the device, or give it a 2.4 GHz-only network). It is saved on the
device and is not copied by a settings file from another.

### School, college or work Wi-Fi

Some networks sign each person in with a username and a password (WPA2 Enterprise, 802.1X),
such as eduroam and many school and workplace networks. Get the settings from the network's own Wi-Fi
instructions:

- **On the setup page:** under **Network → Wi-Fi**, pick the network (a scan marks it "username
  and password"), put the password in **Passphrase**, and open **School or work network**. Fill in
  the **Username**, the **Sign-in method** (PEAP with MSCHAPv2 is the most common; TTLS with PAP or
  MSCHAPv2 are there too), and the **Server name**: the domain the instructions give for the
  sign-in server or its certificate, such as `school.edu`. The device sends the password only to a
  server whose certificate comes from a known authority and carries that name, so a look-alike
  network can't collect it. **Don't check the server** is for networks whose instructions say not to
  validate the certificate. Some schools sign their server with a certificate of their own; a join that fails with the right
  username and password there needs **Don't check the server** too. **Anonymous identity** is only for networks that give one.
- **On an Echo Show's screen:** a network marked "login" asks for the username, then the password,
  then the server name, and uses PEAP with MSCHAPv2. An empty server name joins without checking the
  server. For another method, use the setup page.

The password is kept on the device, readable only by it, as Wi-Fi passphrases are.

### Hotel and guest Wi-Fi with a sign-in page

Some networks let a device on only after someone signs in on a web page: hotels, some campuses and
guest networks, open or with a password. The device has no browser, so it signs in with your phone:

1. After joining, the device checks whether the network lets it on, by asking
   `http://connectivitycheck.gstatic.com/generate_204` for its empty answer, as phones do. It asks again
   every 2 minutes while a sign-in is wanted; once online, every 20 minutes on a network that wanted a
   sign-in since the device started and every hour on any other, so a sign-in that runs out is noticed.
   A check that gets no answer waits longer each time, up to an hour. While Home Assistant is connected
   it doesn't check at all: the network clearly lets the device on. If the network wants a sign-in,
   the screen says **This network wants you to sign in on a web page**, and the pill at the top says
   **Wi-Fi sign-in needed** until it's done. Tap the pill to see the notice again (on a Spot, tap the
   clock).
2. On an Echo Show, press **Sign in with your phone**. The Show opens a Wi-Fi network of its own,
   named `TECHO5-` and four characters, with a new password each time. Both are shown on the screen
   with a QR code that joins it.
3. Join it on your phone: scan the code, or pick the network and type the password. The phone shows
   the network's sign-in page, as it does on any such network. If it doesn't, open any `http://` site.
4. Sign in there. The network sees only the Show, so the sign-in lets the Show on. The Show then stops
   its network and says it's online, and your phone goes back to its own Wi-Fi.

The Show's network stops by itself after 10 minutes, on **Cancel**, when the Show moves to another
network, and on a restart. When a sign-in runs out later (many hotels end one after a day), the screen
says so again and the same steps sign in again. There's no setting for any of this: the button only
shows when a sign-in is wanted.

What it can and can't reach:

- It starts only from a press on the Show's screen: never from Home Assistant, the setup page or the
  tailnet.
- The password is shown only on the screen. It isn't logged, kept or sent to Home Assistant.
- From the Show's network a phone reaches the network's gateway, the sign-in page and the internet. It can't reach the network's other devices (other guests, or the devices of a home
  network), anything on the Show (the setup page, SSH, Home Assistant's port, the music receivers, the
  camera, add-ons), or the tailnet. The Show passes no pages through: the sign-in goes from the phone
  to the network.
- The hotspot is for one phone. Another that joins with the same password is cut off once the first
  phone has its address.
- Screenshots of the Show's screen (`/screen.png`) cover the password and the code.
- Nothing is written to the device's storage, and the logs say only when it started and stopped and
  how many phones joined.

Which devices: the Echo Show 5 1st gen has been tried. The Echo Show 5 2nd gen and Echo Show 8 1st gen
have the same MT7668 Wi-Fi chip. On MT7668 boards the Wi-Fi driver runs without its Wi-Fi Direct side
(which nearby Apple devices' AirDrop flooded, [#917](https://github.com/HuskerMinion/techo5/issues/917)) and switches it on when you start the hotspot, which
takes about half a minute. Others get the button only if their Wi-Fi has the second interface it needs
(`ap0`); on a device where it won't start, the screen says so once and from then on shows only the notice. The
Echo Spot does the same on its round screen, with the code, the network's name and the password one
above the other. Its network is on the same channel as the Spot's own Wi-Fi, so on a 5 GHz network the
phone joins it on 5 GHz, and on one of the 5 GHz channels shared with weather radar it can't start (the
screen says so). The Echo Dot 3rd gen, the
Echo Input, the Echo Dot 2nd gen and the Echo 2nd gen sign in by voice (below); the Echo Dot 2nd gen
and the Echo 2nd gen need a kernel from a TECHO5 release that has the Wi-Fi fix for it (on an older one,
or the Echo 2nd gen's Linux 6.1, they only say a sign-in is wanted). The Echo Dot 4th and 5th gen say a sign-in
is wanted and how else to get on, without the hotspot. The tablets don't check.

On those Dots, which have no screen, the Dot speaks instead (the Echo Input through what is plugged
into its line out):

1. When the network wants a sign-in, the Dot says so once, and to **hold the action button** for a
   second to sign in with your phone. In quiet hours it waits until they end.
2. Hold the action button until the tone. The Dot opens its network and says its name (`TECHO5-` and
   four characters, spelled out) and its password: 16 digits, said one at a time in four groups of
   four. The ring pulses violet while the network is up.
3. Join it on your phone and sign in as above. **Press** the action button to hear the name and the
   password again (a press stops a ringing alarm or timer first); **hold** it to stop the network.
4. The Dot says when it's online, when the 10 minutes are up, and when its network stops. In quiet
   hours it says these only right after a press.

The password is said only on the Dot's own speaker. While a Bluetooth speaker plays the Dot's sound,
the Dot says **Turn off Bluetooth to hear the password** instead, and a Bluetooth speaker that connects
while the password is being said stops it. While the password is said the microphones hear nothing: no
wake word, recording, baby monitor or call picks it up.

While a sign-in is wanted, the hold is the sign-in's, not the second assistant's or the setup page's;
while the Dot's network is up, every press of the action button is the sign-in's. A longer hold still
starts Bluetooth pairing, and takes back a network that hold had just started. The same rules as on a
Show apply: only the button starts it, the password is said and never logged or sent to Home
Assistant, and the phone reaches only the network's sign-in page and the internet.

Without the button, use the network's own way to register a device, if it has one: many schools and
some hotels have a page for registering a device by its Wi-Fi address (MAC). The setup page shows the
address under **Network → Wi-Fi**, and an Echo Show shows it on its Wi-Fi page and in the notice. A
travel router that signs in for you works too.

### The ring while a Dot starts

After a start, the ring of a Dot or an Echo 2nd gen walks around in cyan while it waits for Home Assistant:
it is running, but can't answer a wake word yet. When Home Assistant connects, a comet runs once and the ring
goes dark. With no Home Assistant, the walk stops by itself after five minutes. For a Dot used without Home
Assistant, such as an AirPlay speaker, turn the walk off on the setup page under **System → Ring while
starting**. While first run is still to do, the ring breathes orange instead, for as long as it takes.
During quiet hours all of it is dimmed, and with every ring effect set to None (see **Wake word effect**)
there is no walk and no comet at all; the orange of first run still shows.

### The clock on an Echo Dot 4th gen with clock

The Echo Dot 4th gen with clock runs the Echo Dot 4th gen's build, and its LED clock is found when the
device starts. It shows the time as hours and minutes with a steady colon, in the device's time zone,
and dashes until the clock has been set from the network. The upper dot at the right-hand end is lit
while a timer is running, and the lower one while an alarm is set (the next alarm, a snoozed one
included; reminders are left out). While a timer runs, the clock shows the soonest one's time left
instead of the time: minutes and seconds under an hour (*04:59*), hours and minutes from an hour up
(*1:30*, with no leading zero). While a timer rings, it shows *00:00*, blinking once a second.

After a question about the weather ("what's the temperature", "will it rain"), the clock shows the
temperature outside for 15 seconds in place of the time: whole degrees and a degree sign, with no colon
(*9°*, *-3°*). It is the temperature of the device's **Weather source**, in that entity's unit, and the
words are the ones a Show opens its forecast on, so a question about a room's temperature leaves the
time up. A running timer's countdown stays over it, and the time stays when no temperature is known.

Four settings in Home Assistant, under the device's configuration:

- **Clock display** (a switch, on at first): off leaves the whole readout dark, dots and all.
- **Clock display brightness** (1 to 100%, 40% at first): how bright the clock is, from very dim to the
  brightest it can be. With adaptive brightness on, this is how bright it gets in a well-lit room, so
  turn it up or down until it suits you there; it still goes very dim in a dark room.
- **Clock display adaptive brightness** (a switch, on at first): the clock follows the room's light from
  the Dot's light sensor, at the brightness above from about 200 lux up and dimmer as the room gets
  darker, down to the lowest level meant to stay visible in a dark room. The light is averaged over a
  few seconds, so the clock follows a light switched on or off within a few seconds while a moment's
  shadow barely moves it. The clock fades from one level to the next over a second, for this, quiet
  hours and the brightness above alike. Off, the clock stays at the brightness above. On a unit whose
  light sensor isn't found, it works as off, and the log says so.
- **Clock format** (*12-hour* at first, or *24-hour*): *12-hour* leaves the hour's leading zero dark
  (*9:05*), *24-hour* shows it (*09:05*). It is the same setting as a Show's clock format.

During quiet hours the clock is dimmed to 15% of the brightness, as the ring's status lights are; with
adaptive brightness on too, the dimmer of the two is used. Nothing dims it while a timer or an alarm
rings.

A Dot without the clock has none of these settings, and neither does one whose clock is on another LED
chip than the TI LP5036 measured on one unit (2026-12-21): its clock stays dark. For a look at the
readout itself, with SSH on, `echod tools clock show 12:34` writes it (`--timer` and `--alarm` light
the dots), `echod tools clock walk` lights one LED at a time, and `echod tools clock off` darkens it.
The daemon writes over it at its next change, within a minute while **Clock display** is on.

### The clock on an Echo Dot 5th gen with clock

This Dot has a dot display, so it shows more than the Dot 4's clock. Everything above works here too: the time,
timer countdowns, the temperature after a weather question, dimming, and the same four settings. These are extra:

| What | How it works |
| --- | --- |
| Volume | Change the volume and the display shows it for a couple of seconds, such as `50%`. |
| Your own words | Send text from Home Assistant with [`display_text`](actions.md#show-words-on-the-clock-display). Long text scrolls. |
| Alarm dot | The lower dot lights when an alarm is due in the next 24 hours. Turn it off with **Clock alarm dot**. |
| Digit style | **Clock digit style** changes how the digits look: *Rounded* (at first), *Square*, *Slim* or *Bold*. *Square* was drawn by [josha145](https://github.com/josha145). |

**Clock display** off keeps all of it dark, even while an alarm rings.

Of the SSH commands above, `echod tools clock show` and `off` work on this display, and `walk` doesn't.

### The clock on a Lenovo Smart Clock Essential

This clock (the one with Alexa) works as the Echo Dot 4th gen's does, with the same four settings, and
shows more beside the time: the weekday, AM or PM in 12-hour format, and the temperature, humidity and
weather of the device's **Weather source**. A dot is lit while an alarm is set. There is none for a timer.

- **Temperature unit** (*Celsius* or *Fahrenheit*): the unit the clock shows the temperature in. Until
  you choose one, it is the weather source's own.

The alarm button snoozes a ringing alarm with the first press. Holding the action button and volume down
together does not reset this clock for someone else, as it does a Dot.

### Another Wi-Fi on an Echo Dot

An Echo Dot or an Echo 2nd gen has no screen to pick a network on, so it takes one over Bluetooth
with [Improv Wi-Fi](https://www.improv-wifi.com), the way an ESPHome device does. The Echo Dot 4th gen
cannot yet: its Bluetooth does not work yet. Home Assistant
finds it on its own (it shows up under **Settings → Devices & services** as an Improv device, if
Home Assistant has Bluetooth), and so does [improv-wifi.com](https://www.improv-wifi.com) in Chrome or
Edge on a phone or a computer with Bluetooth.

- **Hold the mute button for five seconds.** The Dot plays the pairing tone, its ring pulses teal,
  and it is ready for a network at once: let go then. Holding the button on to 20 seconds switches
  the Dot off (the mute button is its power key). The microphones stay as they were: the hold is
  for Improv, not for muting. Hold it again to stop.
- **Or let it start by itself.** A Dot that still has no address 45 seconds after starting offers
  Improv once, by itself. Then it takes a network only after a press of any of its buttons, so
  nobody else in Bluetooth range can move it onto a network of theirs.

The ring pulses teal for as long as Improv is offered, and stays teal for the moment after a network
was joined. Send the network's name and passphrase. Spaces a phone's keyboard adds at the ends are
forgiven: a name no network around has is taken without them if one has it that way, and a
passphrase that does not join with them is tried once without. The Dot joins it, keeps the networks
it knew as well, and hands back its address. A passphrase it cannot join with leaves it on the network it
had, and it says so with the failure tone. It stops offering Improv after five minutes with nothing
sent, after fifteen minutes in any case, and ten seconds after a network was joined. Improv itself is
not encrypted, which is why it is only offered this briefly. While it is offered, the Bluetooth proxy
pauses, and Home Assistant sees its scanner stopped; it carries on by itself afterwards.

On the stock 3.18 kernel of the Echo Dot 2nd gen and the Echo 2nd gen, bluetoothd cannot advertise
by itself. The Dot then advertises Improv through the same radio the Bluetooth proxy uses, and
bluetoothd still serves it, so it works the same.

### A certificate authority of your own

If Home Assistant, Music Assistant, a wake word trainer, a video stream or another server on your
network has an HTTPS certificate from a certificate authority of your own (one made with step-ca or
OpenSSL, or by a router or a NAS), give the device that authority: setup page, **Network** tab,
**Certificate authority of your own**. Paste the authority's certificate, from
`-----BEGIN CERTIFICATE-----` to `-----END CERTIFICATE-----`, and choose **Save**. The device then
checks those servers' certificates against it, for the name it was given, as it does a public one,
instead of refusing them.

- One certificate: the authority's own. The page refuses a private key, more than one certificate, a
  server's certificate rather than an authority's, an authority that can't sign certificates (its key
  usage leaves out keyCertSign), and an authority that has expired or is not yet valid. While the
  device's clock isn't set yet (just after it starts, before it has the time from the network) it
  refuses every certificate, since their dates can't be checked: try again a minute later.
- The box takes one PEM certificate of up to 8192 characters, each line ending counted as one. That is
  the length of the certificate's text, not its key size: an authority's certificate is far shorter
  (about 1.9 KB with an RSA-4096 key, 1.2 KB with RSA-2048 and 0.7 KB with ECDSA P-384, measured with
  OpenSSL). A longer paste is refused with "That is longer than one certificate (8 KB at most)."
- Only a version 3 authority certificate that says CA:TRUE in its basic constraints is taken. An old
  version 1 certificate has no basic constraints and is refused: issue the authority's certificate
  again as a version 3 CA certificate (CA:TRUE; with OpenSSL, `-addext basicConstraints=critical,CA:TRUE`
  or the `v3_ca` extensions) and paste that.
- It is trusted beside the public authorities, never in their place, for any name the device connects
  to itself (wake word model downloads too), except updates. Saving another replaces it; **Remove**
  takes it away.
- Tailscale trusts it too: what the device's Tailscale connects to over HTTPS, its control server
  (Tailscale's, or [your own Headscale](tailscale.md#your-own-headscale)), its DERP relays and its
  login, is checked against it as well as the public authorities. That is on purpose: a self-hosted
  Headscale often has a certificate from a home's own authority, and with that authority saved the
  device can join it, with nothing else to set.
- The card shows its subject, its SHA-384 fingerprint, in the form
  `openssl x509 -noout -fingerprint -sha384 -in ca.pem` prints it, and the day it expires, with a
  warning from 30 days before.
- Saving or removing it restarts the device's software, which is back in about a minute: the
  certificates the device trusts are read as it starts. A call in progress is waited out first.
  Saving the one saved already, or removing with none saved, changes nothing and restarts nothing
  (unless the one saved could not be put to use as the software started: saving it again restarts it).
- Updates never trust it: they check GitHub's certificate and the release signature only, and so do
  the add-on catalog and add-on downloads.
- Wi-Fi with a username and password (WPA-Enterprise) doesn't use it: the network's server is checked
  against the public authorities only.
- Pictures and media the device fetches for an add-on are checked like the device's own connections,
  against it too. An add-on program's own connections are checked against the public authorities only,
  and so are the Spotify Connect and AirPlay receivers'.
- It is set and removed on the setup page only: Home Assistant can neither see it nor set it, though a
  reset for someone else, from Home Assistant as from anywhere, removes it. A settings file neither
  carries it nor brings one in. It is kept on userdata and outlasts updates.

### The setup page over HTTPS

The setup page is plain HTTP on port 8181 unless you give the device a certificate for it. If you
have one for the device's name (from Let's Encrypt, or your own authority), set it on the **Network**
tab under **Setup page over HTTPS**: the certificate, then any intermediates, and its private key (PEM,
no passphrase). It is checked first: the key must be the certificate's, the chain in order, the
certificate for serving, naming a host (a DNS name or an address) and valid now. A pair that fails
leaves the one in use as it is.

- With one in force the same pages as on port 8181 are also served on port 8443 (announcements and the
  camera views too, under the same switches), and a plain-HTTP request for the setup page's own
  addresses is redirected there when the certificate covers the name you used; reached by an address
  or a name it does not cover, the page stays plain HTTP. Nothing else on 8181 changes: announcements between
  devices, Home Assistant's cameras, the screenshot page, ONVIF and DLNA stay plain HTTP. After the
  redirect you are let in again: the sign-in cookie is per address, and HTTPS has a cookie of its own
  (`__Secure-techo5_setup`), so a sign-in over plain HTTP, which crossed the network in clear text,
  doesn't carry over to HTTPS, and one over HTTPS never stands in the way of signing in over plain HTTP
  once HTTPS is off again.
- If the certificate expires, is not valid yet, is removed, or can't be read, or the clock is not set,
  the page is plain HTTP again at once, and the card and Home Assistant say so. Nothing is ever locked
  out.
- Home Assistant: the switch **Setup page HTTPS** turns it off (certificate kept) or on; the sensor
  **Setup page HTTPS state** shows `on, expires 2027-02-01`, `expired ..., serving plain HTTP` and so
  on; the actions `setup_https_certificate` (`certificate`, `key`) and `setup_https_remove` set, renew
  and remove it. The first needs the Home Assistant link to have an encryption key (it carries a
  private key), and a script can call it every 60-90 days.
- The page takes the key only over HTTPS, over the VPN, or from the device itself: over plain HTTP
  from your home network the form is replaced by a line saying so, and the key would cross the network
  unencrypted. Set the first certificate with the Home Assistant action, or over the VPN. The key is stored on the device only (0600), is never shown, logged or returned,
  and a reset removes it. Writes: one small file per renewal, a few KB.

### Updating from your own network

A device you keep off the internet can get its updates from a folder on your own network. Home Assistant's
update card and its Install button work as before.

1. On a computer that is online, copy a release into a folder:

   ```
   tools/mirror-release.sh v1.6.73 /srv/www/techo5
   ```

   For an Echo Spot or an Echo Dot, add its repository at the end: `HuskerMinion/techo5-spot` or
   `HuskerMinion/techo5-dot`.
2. Serve that folder with any web server, such as nginx.
3. On the setup page, under **Updates**, type its address in **Update from**, for example
   `http://nas.local/techo5/`, and save.

For the next release, run the script again into the same folder. Leave **Update from** empty to go back to
GitHub.

While a folder is set, the device doesn't ask GitHub for updates, also when the folder can't be reached: the
card then says *Can't reach the update source*. The stable and dev channels don't apply.

The folder can't change what gets installed. The device checks the release's signature, and every file
against it, just as it does for GitHub. An older release is still refused.

| Good to know | |
| --- | --- |
| The address | Starts with `http://` or `https://`, with no login, `?` or `#` in it |
| `https://` with your own certificate authority | Works once you have added it (see "Home Assistant on HTTPS with its own certificate" in [getting-started.md](getting-started.md)) |
| Redirects | Only within the folder's own host |
| A web server that can't send part of a file, such as `python3 -m http.server` | Works, but the device downloads the whole release each time, and starts again after a break |
| A release copied long ago | Can have run out, and is then not offered: copy the newest one |
| A reset for someone else | Empties the field |
| A settings file | Doesn't carry it |
| The Panel app | Doesn't have the field: the app updates itself |

## 10. Saving the settings

On the setup page, **System**, **Download settings** saves everything the device is set to as a
file, `techo5-settings.json`. **Restore settings from a file** takes one back: from this device
after a reinstall, or from another device to start this one off the same way. You are shown which
parts would change first, and nothing changes until you press **Restore and restart**; the device
then restarts to use them and is back in about a minute. Anything changed on the device while you
were deciding stays.

The file leaves out what should not travel: keys and passwords (Home Assistant's, Music Assistant's,
Immich's, the doorbell recorder's, the dashboard server's, the assistant's, realtime voice's (its key and its Home Assistant token),
the wake clip trainer's, OBS's and paired computers'), cameras' stream addresses and their login, calendars' private addresses, the settings
lock's PIN, the house word, and any user, password or key written into an address. A restore keeps
the device's own, but only for the same server: if the file points a setting at a different server,
that setting's key or password is left empty for you to enter again. The page shows every server
address the file changes, old and new, and names what will need entering again, including calendar
links and paired computers that only the device the file came from has.

A restore never opens a door on the device or has it listen or watch. Its privacy switches (SSH, the
camera and screen pages, talking through cameras, recording takes of a word, the baby monitor), AirPlay, Spotify
Connect, DLNA, Sendspin, Snapcast, casting from a phone, Tailscale, Wi-Fi quiet hours, the
Bluetooth proxy, video and the addresses allowed to send it video, the diagnostics settings, Drop
In, sending the room to Home Assistant's wake word engine (streaming or confirming), keeping wake
word clips and recordings, presence and gestures, the remote API, camera streaming and its login, the
ambient noise sensor, the clap gesture, nearest device answers, hold on the clock, the update channel
and where it updates from, and automatic updates, live camera video, and a choice of no wake word all stay as they are, and so do its
paired Bluetooth speaker, its amplifier's gain and anything it is in the middle of (a snooze, a
timer). Wi-Fi networks, SSH keys and a fixed address are not part of the settings and are never in
the file.

The file is still personal: it holds where the device is (for the weather), addresses on your home
network, user names and the assistant's instructions. Keep it somewhere private, and don't post it
or attach it to an issue; the diagnostics download is the one made for that.

### Sharing settings with the other devices

Settings can be kept in step between devices, setting by setting, each with the devices you choose,
or copied to other devices once. It is off on every device until you turn it on, on each one that is
to take part: **Settings sharing** in Home Assistant, or **Shared settings** under **System** on the
setup page. Every device needs the same house word (Voice), since what one device sends another
is signed with it.

What turning it on allows, plainly: any device of the house can then copy the settings listed below
to this one, except those this one keeps, and can ask to link a setting with it. Nothing links this
device by itself: a link is made here, by ticking a device, or by accepting another device's request
here.

- **Linked settings.** On the setup page, open a group (Speaker, Screen, Night and so on) and tick,
  for a setting, the devices it is to be kept in step with, then save. Each device ticked is asked;
  until it accepts, its box says *asked*. On that device, **Asked to link** lists the request with
  **Accept** and **Decline**. Once accepted, the two settle on whichever has the more recent change,
  and from then on a change to that setting on either, from the screen, Home Assistant or the setup
  page, reaches the other within a few seconds. A request that could not be delivered, the device
  being off say, is sent again, soon at first and then less often, up to once a day, and whenever you
  save; after a week with no answer it says *no answer* and is not sent again. A declined request is
  remembered: the same device asking again for the same setting is turned down without being shown,
  for good. Only the device that declined can undo it, by ticking the other device for that setting
  itself. A device linked with several passes a change on to the rest, so a
  group stays in step. There is no main device: every change is numbered one past the last, and the
  latest number wins, whatever any device's clock says. A device that was off or unreachable when a
  change was made is sent it again, soon at first and then less often, and as soon as it is back on
  the network, every linked setting is sent to it, so the two end with the later of each. **Last
  from** shows which device a value came from. Untick a device to take it out of the link; it is told,
  and unlinks too. A setting is linked with 16 devices at most.
- **Keep mine.** Ticked for a setting, nothing another device sends changes it here, linked or copied;
  the device that sent it is told it was kept.
- **Copy once.** Under **Copy once**, tick the settings and the devices, and press **Copy**: this
  device's values go to them once, with no link, and the page shows what each device took. Home
  Assistant can do the same with [`copy_settings`](actions.md#copy-settings-to-other-devices). A copy
  counts as the latest change on the device it lands on, so where that setting is linked there, it is
  passed on to the rest of the link as a change made there would be.

**Anything the assistant should know** can be shared too, under **Voice assistant** in the list. Only
that text goes, never a key or a server's address, and it stays out of the log. When you link it, a
device with no text takes the other's. If both have one, one of them replaces the other, so save a copy
of anything you want to keep first. **Copy once** always replaces the text on the other device. The text
crosses your own network unencrypted, like the other shared settings, so leave out what nobody else on it
should read.

Only everyday settings can be shared: the speaker's sound, how an answer is shown and spoken, what the
assistant should know, alarms' sound and snooze, the screen, night, photos' timing and look, calendar pop-up timing and the calendar's look, the
dashboard's behavior, and how a call rings and whether a camera's own sound plays. Never what opens the device to the network or has it listen or
watch (the same list a restore leaves alone, above), and never a password, a key, a server's address
or the device's name. Also never anything about the microphones: what they hear, how readily and how
long they listen, and how readily a stop word stops something. Nor the signs that they are listening
or muted (wake word tones and effects, the follow-up tone, the mute light, quiet hours), how loud an
alarm rings, severe weather alerts, do not disturb for calls, which photos and calendar events a screen
shows, or which outside services are told where the house is or what is playing (the weather and rain
map sources, lyrics). A device that has no such setting (a Dot has no
screen) says so and is left alone, and so does one with sharing off.

## 11. The remote API

For scripts and tools that are not Home Assistant. It reads what the device is and what its settings
say, changes its everyday settings, follows its log as it is written, and takes a wake word of your
own as the setup page does (which can change the model a chosen wake word listens with: see [Wake
words over the API](#wake-words-over-the-api)). It never changes a privacy or
security setting (SSH, the camera and screen pages, the setup page, Drop In, talking through cameras,
recording takes of a word, the baby monitor, presence and gestures, sending the room to Home Assistant, keeping clips, calls, Bluetooth pairing and
the proxy, AirPlay, Spotify Connect, DLNA, video, Sendspin, the settings lock, updates, restarts, camera
streaming, the ambient noise sensor, the clap gesture, hold on the clock, nearest device answers, the microphone mute, the wake words' thresholds and
listening time, the stop word's model, Send voice text, Wi-Fi quiet hours, Snapcast, casting,
Tailscale, the setup page over VPN only, settings sharing, an add-on's entities and its switch, any diagnostic entity, or the API itself): those
it can read, not change. It never runs Home Assistant actions, and it carries none
of what was said to the device or what it answered.

1. On the setup page, **Privacy**, **Remote API**, press **Make a key**. The key is shown
   once, on that page (the one time it crosses your network): copy it. The device does not keep the
   key, only a secret made from it, in its own settings file, which never goes out in the diagnostics
   download or a saved settings file. A lost key cannot be shown again; make a new one, which stops
   the old one working and ends any log being followed with it.
2. Turn on **Remote API** in Home Assistant (a switch of the device's, under its configuration), or on
   the screen (Show and Spot, **Privacy & Security**). Off on a new device.

It is on the device's web port, `http://<device>:8181/api/v1/`, on your own network and without
encryption, so every request is signed with the key rather than carrying it: a request seen on the
network cannot be sent again or changed, and the key is not in it. A request is signed over its
method, its path and query, the time, a fresh nonce and its body, and the device refuses one more than
30 seconds from its own clock. In Python:

```python
import hashlib, hmac, json, secrets, time, urllib.request

KEY = "the key from the setup page"
DEVICE = "http://192.168.x.y:8181"

def call(method, path, body=b""):
    secret = hmac.new(b"techo5-remote v1", KEY.encode(), hashlib.sha256).digest()
    ts, nonce = str(int(time.time())), secrets.token_hex(12)
    msg = "\n".join(["v1", method, path, ts, nonce, hashlib.sha256(body).hexdigest()]) + "\n"
    sig = hmac.new(secret, msg.encode(), hashlib.sha256).hexdigest()
    req = urllib.request.Request(DEVICE + path, data=body or None, method=method,
                                 headers={"X-Techo5-Remote": f"v1 {ts} {nonce} {sig}"})
    with urllib.request.urlopen(req) as r:
        return r.read()

print(call("GET", "/api/v1/device"))
call("POST", "/api/v1/entities/night_volume", json.dumps({"state": 3}).encode())
```

What it answers:

| Request | What it does |
| --- | --- |
| `GET /api/v1/device` | The device's name, model, software and how long it has been running. |
| `GET /api/v1/entities` | Every setting and reading the device has, as Home Assistant sees them: `id`, `name`, `kind` (switch, number, select, text, button, sensor, binary_sensor, text_sensor), `state`, whether it is `writable` here, and a number's `min`, `max`, `step` and `unit` or a select's `options`. |
| `POST /api/v1/entities/<id>` | Changes one: `{"state": true}` for a switch, a number for a number, one of the options for a select, a string for a text, and nothing for a button, which presses it. A setting that is not writable here answers 403. |
| `GET /api/v1/logs` | The log as server-sent events: the last 200 lines, then each line as it is written, for up to 30 minutes; two at a time at most. |
| `GET /api/v1/deck` | The [Deck](deck.md) (Show only): its grid, pages and buttons, the paired computers and the apps each one's agent lists, and the actions, colors and limits a button can have. |
| `PUT /api/v1/deck/pages/<n>` | Replaces page `<n>`'s buttons (counted from 0) with a JSON array of buttons; `<n>` one past the last page adds a page, up to 10. Answers the deck as `GET` does. |
| `DELETE /api/v1/deck/pages/<n>` | Removes page `<n>`; the pages after it move up. Answers the deck as `GET` does. |
| `POST /api/v1/wakewords` | Sends a [wake word of your own](#a-wake-word-of-your-own), as the setup page does: see [Wake words over the API](#wake-words-over-the-api). |

The log has the device's name, serial number, Wi-Fi networks, Bluetooth devices, passwords and keys
taken out, as the diagnostics download does, along with addresses and logins, and what was said and
answered and the names of timers, alarms and reminders replaced by how long they were; it still names rooms and other devices, so treat it as private. Turning the API off or making a new key ends a log being followed. An address that
sends requests that do not check out is turned away for a minute after ten of them; nobody else is,
except that a public IPv6 address is counted with the rest of its /64.

### The Deck over the API

For an app that edits the [Deck](deck.md) away from the setup page. `GET /api/v1/deck` answers:

```json
{
  "cols": 4, "rows": 3,
  "pages": [
    {"buttons": [
      {"label": "Live", "action": "obs_scene", "scene": "Live"},
      {"label": "Mic", "icon": "microphone-off", "color": "red", "action": "obs_mute", "input": "Mic"},
      {"label": "Backup", "action": "pc_run", "computer": "Studio"},
      {"action": "pc_open", "computer": "Studio", "value": "Safari"},
      {}
    ]}
  ],
  "computers": [{"name": "Studio", "connected": true, "apps": ["OBS", "Safari"]}],
  "obs": {"addr": "192.168.x.y", "password_set": true},
  "actions": [{"id": "", "label": "Empty", "api": true}, {"id": "obs_scene", "label": "Switch scene", "api": true},
              {"id": "pc_keys", "label": "Press keys", "api": false}],
  "colors": ["", "blue", "green", "red", "orange", "purple", "gray"],
  "limits": {"cols_min": 2, "cols_max": 6, "rows_min": 1, "rows_max": 4, "pages_max": 10,
             "text_max": 256, "value_max": 4096}
}
```

(`actions` lists all ten; three are shown here.) A page's buttons are its squares row by row, `{}` an
empty one; a button has `label`, `icon` (a Material Design icon name), `color` (empty is the action's
own), `action`, and what the action needs: `scene` (`obs_scene`, and `obs_source` with `source`),
`input` (`obs_mute`), `computer` and `value` (the `pc_` actions). A computer is named only, with whether
its agent answered the last time it was asked and the apps it lists; never its address or pairing key,
and OBS's password is never shown, only whether one is set. A **Press keys**, **Type text** or **Run
script** button is shown without its `value` (the keys, the text or the script), which may be a
password typed into your session; it is still kept as it is when sent back that way.

`PUT /api/v1/deck/pages/<n>` takes the page's buttons as the same JSON array, at most the grid's
`cols` × `rows`; squares not sent are empty. A button is checked as the setup page checks it (a scene
button needs its scene, and so on), and a field the device does not know is refused, not left out.
The API may make fewer kinds of button than the setup page, because a key in a script is not a person
at the setup page:

- It may make and change OBS buttons, and **Open app** (`pc_open`) buttons for a computer that is
  paired, opening one of the apps that computer's agent lists (`apps` above); not a website.
- It may not make **Press keys**, **Type text** or **Run script** buttons (`pc_keys`, `pc_type`,
  `pc_run`), since those act in your signed-in session. Nor may it change, move or remove one made on
  the setup page: send it back unchanged in its place. A page that has one cannot be removed here.
- Any button sent back exactly as `GET` showed it, in its place, is kept as it is, so an app need not
  understand every button to change one.

A request that breaks a rule is answered 400 with the reason, such as `row 1, button 3 presses keys,
types or runs a script on a computer: it is changed or removed on the setup page; send it back
unchanged`, and nothing is saved. A page that is saved is written to the device's settings once. The
settings lock (the screen's PIN) guards the settings on the screen, not the API: the API is guarded by
its key.

### Wake words over the API

For somebody who trains their own wake word again and again, on several devices. `POST
/api/v1/wakewords` takes the same two files as the setup page's **Add wake word**, as
`multipart/form-data`: the `.json` as the field `manifest`, then the `.tflite` as `model`, at most
16 KB and 1 MB. It is signed like every other request, over the whole body. The files are checked as
the setup page checks them, and a word with the same phrase replaces the one sent before under the
same id, even one the device is listening for: it listens for the new one straight away. If the new
one won't load, the device puts the old one back and answers 400 saying it goes on listening for the
old one; if the old one won't load again either, or can't be put back, the 400 says that word is off
until a wake word is chosen again in Home Assistant. Sending the same two files again changes
nothing. A word chosen as the stop, volume or hang-up word is not replaced. It answers:

```json
{"id": "hey_x", "phrase": "Hey X", "replaced": true, "listening": true}
```

`replaced` is whether it took the place of one under that id, and `listening` whether one of the
device's wake words in Home Assistant is set to it. Anything wrong with the files is answered 400 (413
for a body too big) with the reason in plain words. Home Assistant is made to read the device's list
again once the device is idle.

A device takes at most 6 wake words that change what it keeps in any hour; one more is answered 429,
with a `Retry-After` header, and nothing is written. The same two files sent again are always taken and
not counted. The body of a wake word has 30 seconds to arrive (other requests 10), and one that does not
arrive in time is answered 408 but not counted toward the ten that turn an address away.

This route is the one exception to what the API may change: replacing a word the device is listening
for changes the model it listens with, at once, even though the wake word chosen in Home Assistant
(its id) stays the same. It never chooses which word the device listens for: pick a new word in Home
Assistant as usual.

Sending `hey_x.json` and `hey_x.tflite` to several devices, with `call` changed to take a content type:

```python
import hashlib, hmac, secrets, time, urllib.request, uuid

KEY = "the key from the setup page"  # each device has its own key
DEVICES = {"http://192.168.x.y:8181": KEY}

def call(device, key, method, path, body=b"", content_type=None):
    secret = hmac.new(b"techo5-remote v1", key.encode(), hashlib.sha256).digest()
    ts, nonce = str(int(time.time())), secrets.token_hex(12)
    msg = "\n".join(["v1", method, path, ts, nonce, hashlib.sha256(body).hexdigest()]) + "\n"
    sig = hmac.new(secret, msg.encode(), hashlib.sha256).hexdigest()
    headers = {"X-Techo5-Remote": f"v1 {ts} {nonce} {sig}"}
    if content_type:
        headers["Content-Type"] = content_type
    req = urllib.request.Request(device + path, data=body or None, method=method, headers=headers)
    with urllib.request.urlopen(req) as r:
        return r.read()

def form(manifest, model):
    boundary = uuid.uuid4().hex
    body = b""
    for name, filename, data in (("manifest", "hey_x.json", manifest), ("model", "hey_x.tflite", model)):
        body += (f"--{boundary}\r\nContent-Disposition: form-data; name=\"{name}\"; "
                 f"filename=\"{filename}\"\r\nContent-Type: application/octet-stream\r\n\r\n").encode()
        body += data + b"\r\n"
    body += f"--{boundary}--\r\n".encode()
    return body, f"multipart/form-data; boundary={boundary}"

body, content_type = form(open("hey_x.json", "rb").read(), open("hey_x.tflite", "rb").read())
for device, key in DEVICES.items():
    print(device, call(device, key, "POST", "/api/v1/wakewords", body, content_type).decode())
```

If you would rather keep the word in Home Assistant, put both files in its `custom_wake_words`
folder: after Home Assistant restarts, a device listening for that word fetches the new model under
the same id by itself and listens for it. A copy sent from the setup page or this API under that id
is never replaced by Home Assistant's, though: the one you sent stays until you remove it.

## 12. Reaching the device from away

An Echo Show, Echo Spot, Skylight or ThinkSmart View can join your Tailscale network, so a device in another house
stays in your own Home Assistant, and its setup page can be opened from afar with **Remote setup**, or kept off the home network with
**Setup page over VPN only**.
Off until you give it a key: see [Tailscale: reaching a device from away](tailscale.md). It can also
join your own Headscale server instead of Tailscale's. NetBird is no longer built in: it runs as an
add-on, [techo5-netbird](https://github.com/tioan/techo5-netbird), made and kept by its author (see [NetBird](netbird.md)).

## 13. An Echo Wall Clock

The original Echo Wall Clock — the round one with the LED ring and a sixty-minute dial — can show
this device's timers. It is off until turned on. Turn on **Wall clock** (the setup page's
Network tab, or Home Assistant), choose **Pair the clock** on the setup page, or press the **Pair
wall clock** button in Home Assistant, and then put the clock in pairing mode (hold its center
button until the middle LED pulses amber). Start the search first and the clock second: the device
looks for a clock for two minutes, pairs with it, trusts it and remembers its address; the **Wall
clock status** sensor says what it is doing, from Connecting to Connected or Waiting for the clock.
A clock that cannot be reached is retried less and less often — ten seconds, then twenty, doubling
to fifteen minutes — so a clock that is out of range, or out of batteries, is not paged thousands of
times a day and is not kept awake by the attempts. It reconnects on its own within about fifteen minutes
of coming back, and turning **Wall clock** off and on, or pairing, tries again at once.
A clock that was paired to an Echo must be unpaired from Alexa first, since it stays paired to one
controller. If you know the clock's address, type it under **Clock address** instead and Save.

The device sets the clock's time on its own: when the clock connects, again 5 and 30 seconds later (a
clock just reset can miss the first), and every 30 minutes after that, as an Echo does. This isn't a
setting. In Home Assistant, **Wall clock last sync** says when the clock was last sent the time, and
the **Sync wall clock** button sends it now; with no clock connected, the button does nothing, since
the next connect sets the time anyway.

Once connected, the device asks the Bluetooth controller to put the clock's link into **sniff
mode**, where the clock's radio listens only at 1.28-second anchors instead of in every slot. The
kernel leaves sniff whenever there is a packet to send or receive, and the device asks again a few
seconds after it has sent something — and at least once a minute — so the clock sleeps between the
periodic time update and the odd timer change. This is not a setting: there is no useful reason to
choose the more power-hungry mode. It depends on the controller; where the controller refuses, the
clock still works and stays in active mode. A timer rings from the clock's own copy of its end time,
so sniff mode does not delay the ring.

The clock is a display and the timers are this device's own: a timer set by voice or on the screen
shows the same, and keeps counting while Home Assistant is away. The soonest-ending timer is drawn
as a filled run from twelve, and every other running timer as a bright segment at its minute. A
timer that ends pulses the ring; one that is canceled or paused puts its marker out. The clock's
time comes from the device, so its time zone has to be right.

Pairing uses the same Bluetooth radio as the Bluetooth proxy, so the proxy's scan pauses while the
clock is looked for and starts again afterwards. A Dot that is being set up over Bluetooth (Improv)
has the radio lent out: **Pair the clock** says the radio is busy rather than searching underneath
the setup connection; try again once Wi-Fi setup has finished.

Tested on a Show 8 (1st gen, crown) and an Echo Dot 2nd gen (biscuit). It should work on the other
boards whose Bluetooth is the daemon's — checkers, cronos, athena, the ThinkSmart View, the Spot, the
Echo 2nd gen, the Dot 3rd gen, the Echo Input and the Echo Dot 5th gen — but not on the Panel, whose
Bluetooth is Android's. The Skylight and the Echo Dot 4th gen have not been tried.

## More

- [Dashboards](dashboards.md): Home Assistant dashboards on the screen.
- [A dashboard for your devices](ha-dashboard.md): controls and health sensors for every device in
  Home Assistant, and a script that stops them all.
- [Phone calls](phone.md) through your own SIP provider.
- [Actions](actions.md): everything Home Assistant can ask the device to do, with examples.

### The buttons in Home Assistant

Each of the device's buttons is an event entity in Home Assistant: **Mute button**, **Volume down
button** and **Volume up button**, and on the Dots, the Echo 2nd gen and the Echo Input an **Action
button** too. Only the buttons the device has are listed: the Shows and the Spot have no action
button, and the Echo Input has only its action and mute buttons. The device acts on a press itself as well; the events are there so an automation can act on one too.

- `press`: a short press, as it is let go. A volume key reports it as it goes down.
- `hold`: held for 0.7 seconds, as it happens.
- `long_hold`: held on for longer, on the devices that tell a long hold apart.
- `double_press` and `triple_press` (action button only): a second or third press within 0.4
  seconds of the one before. Each press still reports `press` first, so nothing waits to see whether
  another is coming: a double press is `press`, `press`, `double_press`, and a triple goes on with
  `press`, `triple_press`. An automation for a single press that should stay quiet on a double can
  wait half a second for a `double_press` before it acts.

### Add-ons

Add-ons are programs others have made for TECHO5, such as
[techo5-plex](https://github.com/HuskerMinion/techo5-plex), which makes a Show a player in Plex apps.
They run on the device from userdata, so they outlast updates, and are installed, updated and removed
on the setup page's **Add-ons** card (**System** tab). The card has four parts:

- **Available:** the add-ons in TECHO5's catalog, each with its author, what it does, its version and
  the TECHO5 version it needs, a link to its own page, and what it asks for: the network ports it needs
  opened, whether it runs as root, any extra files it downloads beside its program (by name and
  size), and roughly how much memory and storage it uses. One made for
  another kind of device or another model, one that needs a newer TECHO5, one whose release can't be
  installed from the card yet, and one that needs more memory than the device can spare are listed
  too, grayed out with the reason.
- **Installed:** whether each one is running, how much it writes to the device's storage a day,
  **Start** and **Stop**, the last lines of its log, **Update** when the catalog has a newer version,
  **Remove**, and a link to its own page if it has one.
- **Install your own add-on:** for an add-on that isn't in the catalog, from the address of its entry
  ([Your own add-ons](#your-own-add-ons), below).
- **Found on this device, not from the catalog:** programs started by hand from `rc.local` (below).

Some companions run beside Home Assistant rather than on the device, and aren't on this card.
[VoicePrint](https://github.com/HuskerMinion/techo5-voiceprint) knows who is speaking to each device and
tells the assistant, so "my calendar" means the person who asked. It works as a speech-to-text step in
the Assist pipeline, for every TECHO5 device, Dots included, and installs as a Home Assistant app or a
Docker container.
[t5ks-bridge](https://github.com/kilroyma/t5ks-bridge), by kilroyma, lets TECHO5 devices and Kiosk
Satellite devices in one house agree on which of them answers a wake word: it relays Nearest device's
claims between the two. It runs as a Docker container beside Home Assistant.

Every install shows this warning first, and you have to tick the box under it to go on:

> **Add-ons run on this device with access to its microphones, speaker, network and your Home Assistant
> connection.** They are made and kept by their authors, not by TECHO5. Being listed here means it was
> looked over when it was added. It doesn't mean it's safe, that it will keep working, or that later
> versions were checked. Only install add-ons from people you trust.
>
> [ ] I understand the risk and want to install **name** by **author**.

Installing is only possible on the setup page, behind its Allow on the device (or the action button on
a Dot), never from Home Assistant, a voice command or the screen, so the warning is always seen. An
update that asks for more than the version before (a new port, root, or an extra file that is new or
changed) shows the warning and the box again. Home Assistant gets an **update** entity for each installed add-on, like the firmware's: it can
install an update from there when the update asks for nothing new, or only for ordinary things: a
command, an entity, a Home Assistant entity to read (`ha_read`), or a capability whose line on the setup
page is not in bold. The release summary lists all of it ("New in this version: ...") before you press
Install, and Install there agrees to it. An automation that installs updates agrees to it too, with
nobody reading the list.

These always need the setup page, where the warning and the box are:

- a capability in bold, a Home Assistant action, or a library folder
- a port, root, or a new or changed extra file
- a new entity to read, for an add-on that may call Home Assistant actions: an action may act on any
  entity the add-on reads
- a list too long for the summary, which holds 255 characters

The summary then says to use the setup page. If the listing changes between the summary and the press, the
install is refused and the summary is asked for again.

Home Assistant also gets a **switch** for each installed add-on, *Add-on name* under Configuration, which
does what **Stop** and **Start** on the card do. Off keeps the add-on installed but stopped, also after a
restart, until you turn it on again. The switch says whether the add-on should run: one that keeps crashing
still shows on, and the card says why. While the add-on is being updated or removed, or when the device can't
save the change, the switch does nothing and goes back.

How the device runs them:

- **Only from the catalog**, or an entry you give yourself ([Your own add-ons](#your-own-add-ons)).
  The catalog (`catalog.json` in
  [techo5-addons](https://github.com/HuskerMinion/techo5-addons), published as `catalog-v2.json` and
  `catalog.json`, below) is signed with the
  same key as TECHO5's own releases, over text of its own so it can never pass for a firmware manifest,
  and the device believes it only with that signature. It names each version's download and its SHA-256,
  and the manifest it ships (`addon.json`) by its hash too, as well as any extra files it brings: the
  device refuses a download that doesn't match, and an add-on whose manifest asks for more than the
  catalog shows or names other extra files than the catalog pins. A signed catalog expires a
  month after it was signed (every TECHO5 (Show) release signs it again): past that, installed add-ons keep running
  but nothing is offered, and the card says why. A device never goes back to an older catalog than one
  it has seen.
- **What you agreed to.** The install and update forms carry back what the card showed; if the catalog
  changed in between, nothing is installed and the card shows the new listing.
- **Not as root.** Each add-on runs as a user of its own, never given to another add-on, with its
  `state` folder as its home, unless its manifest asks for root (something like a VPN, which makes a
  network interface needs it); the card then says so in bold. It can't gain privileges through a setuid
  program (no_new_privs), has at most 128 processes and threads and a bounded address space (512, with no address bound, for one allowed to run its own display server, `panel1`), can't read
  TECHO5's state or logs, and can't use Bluetooth or publish names through Avahi on the system bus.
  When it stops or is removed, everything its user still runs is killed, and what it left in `/tmp`
  and `/dev/shm` goes.
- **Only its ports.** The ports an add-on declares are opened on Wi-Fi while it runs, one rule each, in
  a chain of the daemon's own (`TECHO5-ADDONS`) at the top of the firewall, and closed again when it
  stops or is removed.
- **Kept running.** It is started after the daemon is up, and restarted if it stops, waiting longer each
  time; after five quick crashes in a row it is left stopped, and the card says so until **Start**.
- **A bounded log**, at most about 512 KB on the device's storage, shown on its card. What it keeps in
  its `state` folder is held to four times the storage its listing gives, at most 256 MB over it (and at least 64 MB); one that
  grows past that is stopped, and the card says so.
- **Its writes measured.** Every ten minutes the device reads how much each running add-on has
  written to its storage (the kernel's `write_bytes` in `/proc/<pid>/io`, for its program, everything
  under it and anything else its user runs), and the card says "Writes about N MB a day to storage",
  over the last day, or from what it has seen once the add-on has run for an hour. Writes to `/tmp`,
  `/run` and `/dev/shm` are memory and don't count. TECHO5 itself writes about 35 MB a day; an add-on
  that writes more than 50 MB a day is said in the log and on the card, as it wears the device's
  storage (the eMMC) faster, but it isn't stopped for it. The figures are kept in memory only, so they
  start again when TECHO5 restarts, and a process that leaves the add-on's tree and exits between two
  looks takes its last ten minutes' writes with it.
- **Memory checked first.** An add-on that would leave less than 100 MB of memory for TECHO5 is not
  installed or started, and the card says why; one that can't start for memory is tried again, like a
  crash. An Echo Dot 2nd gen has about 445 MB free.
- **Updates are tried first.** The new version is downloaded beside the old one and checked, then
  started; if it doesn't stay up for a minute, the old one goes back, its extra files with it, and the
  card says so. A device that loses power in the middle of an update puts the old version back when it
  starts again.
- **Remove** stops it, closes its ports and deletes its folder, `/data/techo5-addons/<id>`. What
  it keeps (its settings, an account it was linked to) is kept for installing it again unless you tick
  the box to delete it too.

An add-on can also use TECHO5's **add-on API** ([addon-api.md](addon-api.md)) to answer commands from
Home Assistant and voice, say words, set timers that ring on the device, keep the screen on, add
entities to Home Assistant, or play a video. Each thing it uses is a line on its card above the
warning, it gets only those, and an update that uses something new asks for the box again. An add-on
with settings of its own has them on its card, under **Its settings**, with **Save** and sometimes
**Test**; they are kept beside the add-on, not in the device's settings or a backup, and a secret
(a token, a password) is never shown again once saved.

Some add-ons can show a camera on the screen and take still pictures from it. Tick the cameras you allow
under **Cameras** on the add-on's card. Every camera on the device's list is there, and none is ticked at
first. The add-on's name is on the screen the whole time, and a tap closes the camera. There is no time
limit, so an add-on can keep a camera up for as long as you want to watch it.

Some add-ons can have the device listen on after an answer, so you can say "next" without the wake word. Set
the longest time under **Listening on** on the add-on's card: 20 to 90 seconds, 30 at first. The screen
shows the add-on's name and the time left. Say "stop" or tap that sign to end it. With
direct voice it goes on for as long as you keep asking. Realtime voice needs the wake word again after 5
minutes, and counts its minutes while it waits. Nothing is sent until somebody speaks, but then anybody
talking near the device is heard, not only you. It doesn't work with Home Assistant's own voice assistant.

Some add-ons can answer a wake word themselves, with a voice service of their own. Tick the wake word under
**Wake words it answers** on the add-on's card. Everything said near the device then goes to the add-on, from
the wake word until the conversation ends. The consent screen says where it sends the sound. You can talk
over its answers. Say "stop" to end it, or press the action button on a Dot. A conversation lasts 5 minutes at most and
counts toward the minutes a day under [Realtime voice](#realtime-voice), 30 unless you changed them. To give
the wake word back to your assistant, untick it. Removing the add-on does that too.

An add-on is a program on the device, so TECHO5 trusts it as it trusts itself: a video it sends to the
device's own DLNA renderer plays without the question on the screen, for example. That is what "access
to … your Home Assistant connection" in the warning means.

The Echo Show builds (Show 8 2nd gen and Skylight included), the Echo Spot and the TECHO5 Dot builds run
add-ons; a Dot only while it runs TECHO5's Linux, not Fire OS. TECHO5 Panel doesn't: Android 10 and
later don't let an app run programs it downloads, and its setup page says so in a line instead of the
card.

#### Your own add-ons

**Install your own add-on**, on the same card, installs an add-on that isn't in the catalog: one you
are writing, or one you want to try before asking for a listing
([#966](https://github.com/HuskerMinion/techo5/issues/966)). You give it the address of the add-on's
**entry**: one add-on written exactly as the catalog lists one (the same fields as an entry of
`catalog.json` in [techo5-addons](https://github.com/HuskerMinion/techo5-addons)), hosted anywhere,
your GitHub releases for example:

```json
{
  "id": "my-addon",
  "name": "My add-on",
  "author": "you",
  "summary": "What it does, in a line.",
  "repo": "https://github.com/you/my-addon",
  "versions": [{
    "version": "0.1.0",
    "min_techo5": {"show": "v1.6.73", "spot": "v1.6.73", "dot": "v1.6.73"},
    "binaries": {
      "arm": {"url": "https://github.com/you/my-addon/releases/download/v0.1.0/my-addon-arm", "sha256": "…", "size": 1234567}
    },
    "manifest": {"url": "https://github.com/you/my-addon/releases/download/v0.1.0/addon.json", "sha256": "…", "size": 321},
    "ports": [{"proto": "tcp", "port": 32600, "why": "its page"}],
    "root": false,
    "memory_mb": 20,
    "disk_mb": 5
  }]
}
```

**Look at it** fetches the entry and shows it the way the card shows a catalog add-on: its name, author
and version, where it came from, the ports it asks for, every capability of the add-on API it uses,
the extra files it downloads, and its memory and storage. Nothing is installed until you tick the box
and press Install. It then installs like a catalog add-on: its program, its `addon.json` and its extra
files are checked against the SHA-256 in the entry, it runs as a user of its own, only the ports it
declares are opened, and every limit above applies (memory, storage, its log, its writes measured, an
update tried for a minute first).

What is different, because nobody has looked it over:

- **It never runs as root.** An entry or an `addon.json` that asks for root is refused, and so is a port
  below 1024, which only root can listen on. A device that could not run it as a user of its own
  installs none.
- **The warning says so.** Above the warning every install shows, the consent screen says: *This add-on
  is not from TECHO5's catalog and has not been looked over. It comes from the address you gave, and
  nobody but you vouches for it.*
- **It is marked "Your own"** wherever it shows: on its row on the card, in the row's details with the
  address of its entry, in Home Assistant (its switch and its update entity are named *Add-on name (your
  own)*, and the update entity says it is not from the catalog), and in the logs.
- **Only from the setup page.** It is installed, checked for an update and updated only there. Home
  Assistant can't install an update of it, even one that asks for nothing new, and no add-on can ask
  for one. Nothing checks its address by itself: **Check its entry for an update** on its row fetches
  the same address again, and a newer version in it is offered there, with the address it came from
  and the start of the new program's SHA-256, so you see what Update would install. One that asks for more than you
  agreed to (a port, a capability, a new or changed extra file) shows the consent screen again.
- **Not an ID from the catalog.** An entry whose `id` the catalog already has is refused. If the catalog
  lists the same ID later, yours keeps running, stays "Your own", and is never updated or replaced from
  the catalog; its row says the catalog has it now. To move to the catalog's, remove yours without
  ticking the box that deletes what it keeps, then install it from **Available**: its settings and what
  it keeps carry over, as they are kept by ID. That is also how an add-on moves over once it is listed.
  A device that has never fetched a catalog has nothing to compare with, and takes any ID.
- **The address needs https**, checked against the certificate authorities TECHO5 comes with and a
  [certificate authority of your own](#a-certificate-authority-of-your-own) if you saved one. Plain
  `http://` works only for an address on your own network (a private, link-local or Tailscale address,
  or a `.local` name that resolves to one), so you can serve the entry and the files from a laptop
  while you work on it: `python3 -m http.server` in the folder is enough. Shared address space
  (`100.64.0.0/10`, Tailscale's) counts as your network; IPv6 unique-local (`fc00::/7`) and link-local
  (`fe80::/10`) addresses do too. The device itself, loopback and multicast never do. That is decided by the address
  the device actually connects to, after every redirect, not by how the address is written, and an
  https address is never redirected to plain http. An entry fetched over https has to name https
  downloads, which may be anywhere, a server on your own network included; one fetched over plain
  http from your network may name plain http ones there too.
- **Its mark on the screen is its initials.** The catalog's reviewer chooses an add-on's icon; an
  `icon` in your entry is read and not used.
- **Everything else is as for an entry in the catalog.** The entry is read as a device on this build
  reads an entry of `catalog-v2.json`: a version whose `requires` names a feature this build doesn't
  have (`files`, `api1`, a level of the add-on API) or whose `min_techo5` for this kind of device is
  newer than the device is left out, and an entry with no version left is refused, saying a newer
  TECHO5 is needed. Its extra files (`"files"`, pinned in the entry) are fetched, checked and run as a
  catalog add-on's are, and so are its `place` and `category`. If its `addon.json` declares the add-on
  API (`"api"`), it gets its socket and every capability you agreed to, as a catalog add-on with the
  same entry would, and nothing more ([addon-api.md](addon-api.md#trying-your-add-on-on-your-own-unit)).
  It is refused anything a catalog add-on would be refused, on every kind of device that has the card.
- **Not over a removed catalog add-on's things.** When you remove a catalog add-on and keep what it
  stores, an entry of your own with the same ID is refused while those are there, even once the
  catalog stops listing it: they may hold what it signed in with. What your own add-on kept is its
  own, and comes back when you install it again.
- **Not one of the programs found on the device.** *Found on this device, not from the catalog* lists
  programs put on the device by hand, outside TECHO5's add-ons; an add-on of your own is not one of
  them, is never listed there, and installing one leaves them as they are.

The device remembers only that the add-on is your own and the address of its entry, in the add-on's own
folder, in a file only TECHO5 itself can read; nothing is added to the device's settings or a settings
file. Home Assistant sees only its name, its version, its update and that it is your own, never the
address. Don't put a secret (a token, a signed link) in the entry's address if you can avoid it: the page,
the logs and error messages show the address without its query (`?…`), but it is kept whole on the
device to fetch from again.

#### Getting an add-on listed

The catalog has its own repository, [techo5-addons](https://github.com/HuskerMinion/techo5-addons).
Open its [Submit an add-on](https://github.com/HuskerMinion/techo5-addons/issues/new?template=submit-addon.yml)
form with your add-on's repository and the release to list. Its
[README](https://github.com/HuskerMinion/techo5-addons#for-authors-getting-an-add-on-listed) says in
full what an add-on needs and how it is reviewed. In short, it needs:

- release assets for `arm` (and `arm64` if you build one), static binaries that run on TECHO5's Linux,
  and any extra files the program needs beside it (below);
- an `addon.json` in the same release, such as techo5-plex's:

  ```json
  {
    "id": "techo5-plex",
    "version": "0.2.0",
    "command": ["techo5-plex"],
    "args": ["-data", "{state}"],
    "ports": [
      {"proto": "tcp", "port": 32500, "why": "Plex apps control the player"},
      {"proto": "tcp", "port": 32501, "why": "its link page"},
      {"proto": "udp", "from": 32410, "to": 32414, "why": "Plex finds players"}
    ],
    "root": false,
    "page": "http://{device}:32501/",
    "memory_mb": 40
  }
  ```

  `command` is the program's name (the binary is installed under it), `{state}` is the add-on's own
  folder for what it keeps, which outlives updates, and `{device}` is the device's address as the
  browser reached it. A port below 1024 is refused unless it runs as root, and one of TECHO5's own is
  refused always.

- **Extra files**, when the program needs more than itself: another project's release it unpacks, a
  model. `addon.json` names them, `"files": ["netbird.tar.gz"]`, and the catalog entry pins each one
  as it pins the binary (an https URL, its SHA-256 and its size), under the TECHO5 build that gets it,
  `arm` or `arm64`, whatever is inside: an `arm` program that unpacks another project's `linux_arm64`
  archive lists that archive under `arm`:

  ```json
  "requires": ["files"],
  "binaries": {
    "arm": {"url": "https://github.com/example/techo5-netbird/releases/download/v0.2.0/techo5-netbird-arm", "sha256": "…", "size": 9000000}
  },
  "files": {
    "arm": [
      {"name": "netbird.tar.gz", "url": "https://github.com/netbirdio/netbird/releases/download/vX.Y.Z/netbird_X.Y.Z_linux_arm64.tar.gz", "sha256": "…", "size": 15000000}
    ]
  }
  ```

  The device downloads and checks each one as it does the program, and installs them read-only (root's,
  `0644`) in the add-on's `bin` folder beside the program, under those names; an update, going back,
  and removal treat them as part of the program. The program finds that folder in
  `TECHO5_ADDON_BIN`, and its `state` folder in `TECHO5_ADDON_STATE`. Names are plain file names
  (letters, digits, `.`, `-`, `_` and `+`, not starting with a dot, not ending in `.part`, not the
  program's own name, and neither another's name nor the program's followed by a dot), at most
  8 of them and 128 MB together, and every build lists the same names, since one `addon.json` serves
  them all. An add-on downloads nothing else at run time: what it runs is what was looked over. A
  version with extra files says so in `"requires": ["files"]` (below).

- **`requires`**, the features a version needs beyond the catalog's first format (today only
  `files`). The catalog is format 2: a device skips a version that requires a feature it doesn't know,
  rather than refusing the whole catalog, and an add-on with no version it can read is shown grayed out
  as needing a newer TECHO5. Everything else stays strict: a key the format doesn't know is refused
  anywhere but in a version skipped this way, so a version that uses a new field has to require the
  feature that brings it, and one that requires a feature has to use it.

  A version with the add-on API's screen (`"requires": ["api1", "screen1"]`) may also carry an
  `icon` the reviewer chooses, `mdi:` and a Material Design Icons name (`"icon": "mdi:chef-hat"`): the
  add-on's mark on the device's screen in place of its initials
  ([addon-api.md](addon-api.md#stage-2-the-screen)). The add-on cannot set it.

  Devices up to v1.6.53 read only format 1, and refuse the whole catalog for one field they don't
  know. So the catalog is published as two files from the one source: `catalog-v2.json`, everything in
  format 2, which newer devices fetch first, and `catalog.json`, format 1 as before, with every version
  that requires anything left out (and an add-on with nothing left, left out too), which older devices
  go on reading. A newer device takes `catalog.json` only while `catalog-v2.json` isn't published.
  Both carry one serial, so a device that has believed one never takes an older one of either, and
  each is signed under its own text, so neither's signature passes for the other's.

We look it over, as with techo5-sound-ai and techo5-netbird, add an entry for that version to the
catalog and sign it. A version requesting `mic.listen` (`"requires": ["api1", "mic1"]`) is listed
only if it analyzes the audio on the device and sends results, not audio (short alert clips may be
played back on the local network once the owner turns that on; see [Room audio](addon-api.md#room-audio-mic1)), and
keeps nothing on flash except what the owner explicitly asks it to save; its README must say what it
detects, what it sends and whether it keeps alert clips. `go run ./cmd/mkcatalog -manifest addon.json` (from `echod`) checks a manifest the
way a device does. Each new version gets a new entry: a version is never trusted because an earlier
one was. A listing that has to come out stays in the catalog marked withdrawn, with the reason: devices
that have it say it's no longer listed and suggest removing it, but don't remove it themselves.

For the maintainer: `tools/sign-catalog.ps1` signs the catalog from a techo5-addons checkout:
`-Catalog`, else `$env:TECHO5_ADDONS`, else `techo5-addons` beside this checkout (which also covers a
worktree beside it), else `E:\projects\techo5-addons`. It signs only a `catalog.json` that is committed
in a checkout at its `origin/main`, with `mkcatalog` built from a clean checkout of this repository at
its `origin/main`. It checks the catalog (`mkcatalog`), refuses one whose `serial` is below the
published one's, or the same serial with different entries (the same entries again only renew the
expiry; a device never takes an older catalog than it has) or that changes a version published in
either file, writes `catalog-v2.json` and `catalog.json` from it, signs both with the release key, and
publishes the four files (with `catalog-v2.json.sig` and `catalog.json.sig`) on this repository's
`addons` release, which is what devices fetch. `tools/release.ps1` runs it with every release, as a dry run before it publishes
anything and for real at the end, and attaches the catalog to the release as well (its `-AddonCatalog`
is passed on as `-Catalog`). Once the `addons` release has `catalog.json`, it checks against
`catalog-v2.json` as well and refuses to sign without it, as `catalog.json` alone doesn't hold every
version; the one signing that first publishes `catalog-v2.json` says so with `-FirstFormat2`
(`release.ps1 -FirstFormat2Catalog`), which is refused once it is published. `mkcatalog -pin URL=FILE` prints the url, sha256 and size an entry pins a
downloaded file by; with `-file NAME` as well, it prints an extra file's pin under that name.

### Running something of your own at boot

`rc.local` keeps working exactly as before for anything installed by hand, and is the way to run
something that isn't in the catalog. The Add-ons card lists what it can see of such programs, under
**Found on this device, not from the catalog**, with the same warning (and no box): the programs on
userdata that `rc.local` names, and those running from userdata now. It shows their paths only, and
can't update or remove them. When an add-on you installed by hand is in the catalog, remove its lines
from `rc.local` (and its firewall lines), reboot, and install it from the card.

An update replaces the root filesystem, so anything added to it is gone afterwards; userdata is what
outlives an update. A script at `/data/techo5-linux/rc.local` that is executable is started once at
the end of every boot, in the background, and its output is kept in
`/data/techo5-linux/rc.local.log`. One previous boot's output is kept beside it as
`rc.local.log.1`, so a helper that prints a lot cannot fill userdata:

```sh
ssh root@<address>
cat > /data/techo5-linux/rc.local <<'EOF'
#!/bin/sh
# started at every boot, and left running
exec /data/somewhere/helper
EOF
chmod 755 /data/techo5-linux/rc.local
```

Keep what it runs on userdata too, for the same reason. It is not restarted if it exits, and nothing
stops it at shutdown: write it to run for as long as the device is up, or to handle its own
supervision. A script that does not exit is not waited for, and one that fails cannot hold up the
daemon.

Every build that boots TECHO5's Linux runs it: the Echo Show builds (Show 8 2nd gen included), the
Skylight and the Echo Spot, and the TECHO5 Dot builds for the Echo Dot 2nd gen, the Echo 2nd gen, the
Echo Dot 3rd gen and the Echo Input. On the Dot builds it is started last, after the daemon has been
let start and the check that commits an update is under way. Their logs are also kept to about 1 MB
each while the device is up, so a long boot's earlier output moves to `rc.local.log.1`. A Dot has no
clock that keeps time while it is off, so the time may not be set yet when the script starts: wait for
it before anything that needs it, such as a certificate check. TECHO5 Panel
is an Android app, not a Linux image, so it has no `rc.local`.

The Dot builds are small. The Echo Dot 2nd gen has about 445 MB of its 481 MB free with everything
running, and the Echo Dot 3rd gen about 420 MB of its 470 MB when idle, with about 1 GB free on
userdata. A helper that uses up the memory can get the daemon stopped, and an update that cannot keep
the daemon up is rolled back, so keep what runs there light. The Echo Spot has 2 GB of memory.

The device's firewall lets in from the network only the ports TECHO5 serves (and, while a phone line
without encryption is signed in, that line's SIP server to its port). It runs once, early in
the boot, before the network and before `rc.local`, and is not run again when the network changes,
so rules a script adds stay for as long as the device is up. A helper that listens on a port of its
own opens it in a chain of its own, put first in INPUT (a rule appended after TECHO5's is never
reached), for IPv4 and IPv6 alike. For a TCP port 32500, say:

```sh
for T in iptables-legacy ip6tables-legacy; do
	$T -N MYHELPER-IN 2> /dev/null
	$T -F MYHELPER-IN
	$T -A MYHELPER-IN -p tcp --dport 32500 -j ACCEPT
	$T -C INPUT -i wlan0 -j MYHELPER-IN 2> /dev/null || $T -I INPUT 1 -i wlan0 -j MYHELPER-IN
done
```

Run again, it leaves one copy of each. Use the `-legacy` tools: the kernel has no nftables. The chain
lets the port in and nothing else, and what it does not take goes on to TECHO5's rules as before.
Talking to the daemon on the device itself, at `127.0.0.1`, needs no rule: loopback is never filtered.

Anyone with SSH or a root shell can leave a script here that runs at every boot, so only put
something here you trust.

## Questions and problems

Open an [issue on GitHub](https://github.com/HuskerMinion/techo5/issues). Say which device and
version (Settings → General → Updates shows it), what you did and what happened. Answers there help the next person
too.

Attach the device's diagnostics if you can: open its setup page (Settings → Privacy → Setup page, or
the device's **Setup page** switch in Home Assistant on a Dot; the **Visit** link on the device's page
in Home Assistant opens it), go to **Status** and press
**Download diagnostics**. It holds the last of the device's log, its recent wake word detections and
near misses, and what it is set to. Addresses, network names, keys and
serial numbers are replaced before you get it, but give it a read before you post it.

To watch the log as it happens, press **Follow the log live** next to it. The page shows the last few hundred
lines, newest at the bottom, then each new line as the device writes it. **Pause** stops the page scrolling
(lines that come meanwhile are held and shown when you press **Follow**), the menu hides everything below a
level (info, warnings, errors only), the box keeps only lines with the text you type, and **Download** saves
what is shown. It needs a browser that has been let in with a press on the device, like the rest of the setup
page, and it stops when the page closes. Two browsers can follow at once. A line is cleaned the same way as in
the diagnostics download before it leaves the device; names of rooms and devices can still show, so look
before you share it. The log is kept in memory only (the last 500 lines), and a browser that cannot keep up
misses lines rather than slowing the device. The words of voice requests are hidden here as they are in the
log itself unless **Send voice text** is on; the text of an announcement you send the device is shown.
