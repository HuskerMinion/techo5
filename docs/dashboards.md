# Home Assistant dashboards on the screen

The Echo Show, the Echo Spot, the Skylight and the TECHO5 Panel app can show a Home Assistant dashboard, as a page you open or in place
of the clock. There are two ways to do it, and they are for different things. Pick the one that
matches what you want before you set anything up.

| | **Drawn on the device** | **Streamed** |
|---|---|---|
| What you see | Your dashboard's content, drawn by the device in its own style, in your Home Assistant theme's colors | Your dashboard exactly as Home Assistant draws it |
| Custom cards, card-mod, button-card's JavaScript | Not drawn: a placeholder tile says which card it is | All of them |
| Taps | Instant | About a fifth of a second |
| Scrolling | Smooth | Soft while moving, sharp when it stops |
| Needs | The device's Home Assistant token ([below](#drawn-the-home-assistant-token)) | A small server, dashcast, running next to Home Assistant |
| Built-in pages (Energy, History, Logbook…) | No | Yes |

**Drawn is not a copy of your dashboard.** It reads the dashboard's cards and draws the kinds it
knows. For drawn mode, build a dashboard for the screen out of those cards. Don't expect it to look
like a dashboard built for a browser. If you want your dashboard exactly as you made it, use
Streamed.

This isn't the DashCast integration in Home Assistant's Marketplace. That one is for Chromecast and
Nest Hub. TECHO5's dashcast is its own program, and it streams dashboards to your Echo's screen.

## Quick start

Three ways, each a few steps. If you're not sure, start with the first: it needs nothing installed.
Every setting named here is on the device's page in Home Assistant (**Settings → Devices &
services → Devices →** your device, **Configuration** card).

**Drawn on the device** (Show and Spot)

1. Connect the device to Home Assistant: on its setup page, **Network** tab, **Connect to Home
   Assistant**, and sign in. Skip this if photos, cameras or the forecast already work on it.
2. Make a dashboard for the screen: **Settings → Dashboards → Add dashboard → New dashboard from
   scratch**. Put a few tile cards on it: lights, switches, covers, thermostats, fans, players.
3. Set **Dashboard** to *Drawn on the device* and **Dashboard to show** to the dashboard you made.

**Streamed**, your dashboard exactly as Home Assistant draws it, custom cards too (Show and Spot)

1. Run dashcast in Docker on a computer next to Home Assistant
   ([`dashcast/README.md`](../dashcast/README.md)). Note its address and the key you gave it.
2. On the device's setup page, **Screen** tab, **Dashboard server**: enter `address:9555` and the key,
   and save. It says whether it connected.
3. Set **Dashboard** to *Streamed* and **Dashboard to show** to any dashboard.

**Tessera**, pages of tiles you lay out in an editor (Show, Skylight and Panel; a preview)

1. Install the [Tessera](https://github.com/MaxGramser/homeassistant_espscreen) add-on in Home
   Assistant.
2. Turn on **Tessera screen**. The device restarts, and a second device, "*name* tessera", appears.
3. In the device's ESPHome integration options, turn on **Allow the device to perform Home Assistant
   actions**.
4. In Tessera, lay out tiles for the device and save. **Tile settings** on the tessera device says
   *Synced*.
5. Set **Dashboard** to *Tessera*.

**Then open it:** on a Show, swipe in from the left edge of the clock; on a Spot, hold a finger on the
screen and pick **Dashboard** from the ring menu. To make it the main screen, turn on **Dashboard when
idle** (it shows in place of the clock), or set **Tap on the clock** to *Dashboard*. **Dashboard
returns to the clock after** sets how long one you opened stays up.

The rest of this page has the details.

## Timers over the dashboard

On a Show, the Skylight and the Panel, a running timer shows at the bottom right of the dashboard, with
its name and the time left. With more than one, you see the next to finish and how many more there are.
Tap it to open **Alarms & Timers**. It goes away when no timer is running. This works the same for drawn,
streamed and Tessera dashboards.

On a Spot, the ring around the edge of the screen shows the time left, as it does on the clock.

## Drawn: the Home Assistant token

A drawn dashboard needs no server, but the device reads your dashboards from Home Assistant itself,
so it needs access to Home Assistant. Without it the screen shows a QR code to the device's setup page
and says how to connect it. If photos, cameras or the forecast already work on the device, this is
done and there's nothing to do.

The easy way: on the device's setup page, **Network** tab, choose **Connect to Home Assistant** and
sign in with Home Assistant's own login. The device gets its own sign-in, listed in your Home
Assistant profile (**Security**, **Refresh tokens**) by the device's address, where you can take it back. A Home Assistant user without
administrator rights is fine for this.

Or give it a long-lived access token, once, with the device's `home_assistant` action:

1. In Home Assistant, open your profile (bottom left), then **Security**, and under **Long-lived
   access tokens** create one. Copy it; it is shown only once.
2. In **Developer Tools → Actions**, switch to YAML mode and run the action, with your device's node
   name in place of `office` (start typing `home_assistant` and pick yours from the list), Home
   Assistant's local address, and the token:

   ```yaml
   action: esphome.office_home_assistant
   data:
     url: "http://192.168.1.10:8123"
     token: "paste the token here"
   ```

The device keeps both from then on. The setup page's **Screen** tab says whether the device has access
to Home Assistant, and with none, points to **Connect to Home Assistant** on the **Network** tab. More on the address (a
`.local` name, `https://`) is in [setup step 1](setup.md#1-give-the-device-access-to-home-assistant)
and under [the action itself](actions.md#connect-the-device-to-home-assistant).

## Turning it on

Everything is on the device's page in Home Assistant: **Settings → Devices & services → Devices →**
your device. In the **Configuration** card (expand it if it ends in "+ N entities not shown"). The
setup page's **Screen** tab has the same settings, except which dashboard to show and **Dashboard without its header**:

- **Dashboard**: *Off*, *Drawn on the device* or *Streamed*, and on the Show, the Skylight and the Panel app *Tessera*
  ([Tessera screens](#tessera-screens-preview)).
- **Dashboard to show**: which dashboard, from a list of yours and their views. The list updates by
  itself within about five minutes of a dashboard being added, renamed or removed, when the device
  reconnects to Home Assistant for a moment to show it. Each view is a choice of its own, and the list
  holds 100: past that, every dashboard still has its first view listed, and some later views are
  left out (`dashboard_path` reaches any of them). *Automatic* is the Rooms
  dashboard when drawn, and your default dashboard when streamed. Home Assistant's built-in pages are
  at the end, marked *(streamed only)*, and after them the web pages your dashcast server lists, as
  *Web: name* ([Web pages](#web-pages)).
- **Dashboard when idle**: shows the dashboard instead of the clock whenever nothing else is on the
  screen.
- **Dashboard returns to the clock after**: how long a dashboard you opened stays up untouched before
  the clock comes back: 30 seconds, 1, 2, 5 or 10 minutes, or *Never*. It's 10 minutes until you
  choose. A dashboard Home Assistant put up (`dashboard_show`) stays until it's hidden.
- **Dashboard tiles** (Show only, drawn only): *Normal*; *Large*, taller tiles across the whole
  width; or *Fill the screen*, which lays a view of up to nine tiles out over the whole page, like
  four lights in a 2×2 grid. A view with anything other than tiles on it is drawn *Large*. A view
  with **one** heading, markdown or tile card on it is a [warning page](#a-warning-page-one-large-card).
- **Dashboard tile layout** (Show only, drawn only): *Side by side*, a tile's icon beside its name and
  state; or *Name below*, a smaller icon and the state along the top and the name under them, across
  the tile's whole width. Name below tiles are a little taller, and a long name has more room, which
  suits a large **Text size**. It works with every size of **Dashboard tiles**.
- **Show dashboard handle** (Show only, on by default): the short bar on the dashboard's left edge that
  says how to leave it. At night it is drawn in the night light's dim red instead of its day light. Off, it
  is not drawn and a tap at the edge goes to the page; a swipe in from the left edge still puts the
  dashboard away.
- **Dashboard without its header** (streamed only): hides Home Assistant's top bar, which on a small
  screen takes a real slice of it. It works on your dashboards and on the built-in pages (Energy,
  History, Logbook and the rest), with nothing to install and no change to the dashboards themselves,
  so phones and tablets still see them as they were. On Energy the bar also holds its view tabs, so
  they go with it. It needs a dashcast image newer than v0.9.5; an older one shows the bar.

  If you would rather hide the bar in a dashboard's own configuration, the
  [kiosk-mode](https://github.com/NemesisRE/kiosk-mode) card (HACS) works with dashcast too:
  `kiosk_mode:` with `kiosk: true` at the top of the dashboard's YAML. That applies to everyone who
  opens that dashboard, so give the screen a copy of its own.

Each device has its own settings, so the kitchen and a bedroom can show different dashboards.

## Using it

**Echo Show**

- Swipe in from the **left edge** of the clock to open the dashboard. The same swipe, or saying
  "go home", takes it away. When the dashboard is the idle page, that brings the clock up for two
  minutes.
- Or set **Tap on the clock** to *Dashboard* (on the screen under Settings → Display, on the setup
  page, or in Home Assistant), and a tap on the clock opens it. With **Dashboard returns to the clock
  after** set to a minute, that makes a hallway panel: a tap for the dashboard, the clock back when
  you walk away, and the wake word for Assist. At night, a tap on the night light or the night clock
  opens it too, at the night light's level (to turn on a light in the dark, say), and the night
  screen comes back when it closes. With any other choice, the night screen ignores a tap.
- The screen's own edges still work over it: down from the **top** is the settings, in from the
  **right** the drawer. A finger that starts on a tile always goes to the tile, even at an edge.
- **Opening a view in another mode:** [`esphome.<node>_dashboard_show_view`](actions.md#show-or-hide-the-dashboard)
  takes `path` and `mode` (`drawn`, `streamed` or `tessera`) to open one view in another mode
  without changing the saved **Dashboard** setting. When `mode` differs from the saved mode (and the
  saved mode is not **Off**), the first swipe in from the left edge (or tap on the handle) returns
  to your saved dashboard, and the next swipe goes to the clock. `dashboard_hide`, "go home" and
  **Dashboard returns to the clock after** go straight to the clock. A Mushroom button on a Drawn
  dashboard can call `esphome.<node>_dashboard_show_view` directly with `perform-action` (see
  [Show or hide the dashboard](actions.md#show-or-hide-the-dashboard)).

**Echo Spot**

- Hold a finger on the screen for the ring menu, and pick **Dashboard**. Pick it again (it then says
  *Clock*) to go back.
- Or set **Tap on the clock** to *Dashboard* (on the Spot under Settings → Display, on the setup
  page, or in Home Assistant), and a tap on the clock opens it. The red night clock still only lights
  up when tapped.
- On the dashboard, a finger held still and then lifted brings the ring menu up.

**Drawn dashboards**

- **Tap** a tile or a row to do what it says: lights, switches and fans toggle, covers open or close,
  players play or pause, scenes and scripts run, a card's own tap action does what it is set to (a
  *Toggle* on a scene turns it on, and on a button presses it, as in Home Assistant).
- **Slide** a finger along a light, cover, thermostat, fan or media player to set its brightness,
  position, temperature, speed or volume. A fan slides only when it can set its speed, and it moves in
  the steps the fan takes. The tile fills as you slide, and it is set when you let go. A tile
  you can slide has a track along its foot, with a bar on it up to the level; a light that is off keeps
  the empty track.
- **Tap a thermostat** whose card sets no tap of its own:
  - on the Show (a long press too), for a sheet over the page, headed with the tile's name (the
    card's own where it sets one, as Wiser names every room's thermostat the same): the temperature
    where it is, the one it is set to with a step down and up (the low and the high of a range in
    heat/cool), its modes, its presets when it has any (eco or away, or a Wiser room's boosts for 30
    minutes to 3 hours, its cancel and its next scheduled step; more than the screen holds go a page
    at a time, the last chip **More**), and **Done**. A preset is named in Home Assistant's words,
    and the one it is on is lit, or said after its mode on the line under its name when it is none
    of them, as a Wiser room's "Boost 42m" is. The tile says it too, in the mode's place: "21° ·
    Boost 42m to 22.5°".
  - on the Spot, which has no room for a sheet, a tap on the left third of its tile sets it a step
    cooler, and on the right third a step warmer; the middle does nothing. A thermostat that is off
    or keeps a range has no one temperature to step.
- **Tap a vacuum** whose card sets no tap of its own: on the Show (a long press too), for a sheet
  with start or pause, return to dock, spot clean, locate, and its suction speeds when it has them. A
  vacuum tile whose card sets a tap of its own keeps it and opens no sheet.
- **Long press** (Show only; on the Spot a long press is the ring menu):
  - on a light that has whites or colors, for a sheet of them. The light follows your finger.
  - on a fan, for a sheet with an on/off switch, its speed (a slider, in the steps the fan takes), its
    direction (forward or reverse) when it can turn either way, and its preset modes when it has any.
    Each control is there only when the fan has it. A fan tile whose card sets a tap of its own has
    no sheet.
  - on a media player, for a sheet with its controls, its volume, the speakers it can be grouped
    with, and, with Music Assistant, your favorite playlists and radio stations. The favorites need
    the device's token to belong to a Home Assistant administrator; with any other token the sheet
    says so and shows the rest. Its **Library** button opens the whole music library (see
    [Music library](#music-library)).
  - The sheet opens while your finger is still down. On a tile that has no sheet (a lock, a cover, a
    switch) a long press does nothing: only a tap works the tile.
- **Drag** up and down to scroll.

**Streamed dashboards** work as the page itself does: tap, and drag to scroll. On the Echo Show (and the
Skylight and Panel builds), tapping a text field on the page (a search box, a text helper, Assist's text box) brings up the
device's keyboard, starting from what's already in the field. Each key goes to the page as you type,
so a card's search follows along. **Done** presses Enter and puts the keyboard away; **Cancel** puts
it away. A password shows as stars, and in a text area Done doesn't add a new line. This needs a dashcast
server from TECHO5 v1.6.37 or newer; an older one shows no keyboard. The keyboard has English letters
and symbols only, and a field in a frame from another site on the page doesn't bring it up.

## Alarms

On the Echo Show and the Echo Spot, a card can open the device's alarms: give it a tap action that
navigates to `#techo5-alarms`. The settings open on Alarms & Timers, to add an alarm or open one in
its editor; **Done** goes back to the dashboard.

```yaml
type: button
name: Alarms
icon: mdi:alarm
tap_action:
  action: navigate
  navigation_path: "#techo5-alarms"
```

Home Assistant itself has no view of that name, so the same card does nothing in a browser.

## Weather

On the Echo Show and the Echo Spot, a card can open the weather page on the device it is tapped on:
give it a tap action that navigates to `#techo5-weather` for the forecast, or `#techo5-radar` for the
rain map, the page a question about the weather brings up. On a dashboard shared by several devices,
each opens its own page, which the `weather_show` and `radar_show` actions can't do, as they name one
device. On a dashboard opened from the night light, the page shows over the red night clock at the
night light's level, and the dashboard comes back after it. A device set to no weather does nothing.

```yaml
type: button
name: Rain map
icon: mdi:weather-pouring
tap_action:
  action: navigate
  navigation_path: "#techo5-radar"
```

Home Assistant itself has no view of these names, so the same card does nothing in a browser.

## Music library

On the Echo Show (and the Skylight and Panel builds), a drawn dashboard can open Music Assistant's
whole library over the page, to browse it and play from it. The Echo Dot and the Echo Spot don't
have it.

**Opening it**

- Long press a media player for its sheet, and tap **Library**. The button is there when Music
  Assistant plays to that player, and the library plays on it.
- Or give any card a tap action that navigates to `#techo5-library`. With an `entity` (a media
  player), the library plays on Music Assistant's player for it, found the way the media sheet finds
  it. Without one, it plays on this device.
- Or from Home Assistant, with the [`library_show` action](actions.md#show-the-music-library), on a
  tab of your choosing: an automation, or a spoken "show my playlists" with a sentence trigger.

```yaml
type: button
name: Music
icon: mdi:bookshelf
entity: media_player.kitchen
tap_action:
  action: navigate
  navigation_path: "#techo5-library"
```

Home Assistant itself has no view of that name, so the same card does nothing in a browser. If no
Music Assistant player can be found, the library still opens for browsing, Play and Shuffle are
grayed out, and a line at the top says so.

**What it shows**

- Tabs along the top for **Artists**, **Albums**, **Playlists**, **Tracks**, **Radio** and search
  (the magnifier). Each tab is a grid of large covers with names under them; artists are round.
  Drag up and down to scroll. More of the library is loaded as you near the end.
- If Music Assistant's library has saved tracks but no artists or albums of its own, the Artists and
  Albums tabs are made from those tracks, and say "From your saved tracks". An empty tab says so,
  with a button to the search.
- Tap an artist for its picture, its albums in a row you drag sideways, and its top tracks. Tap an
  album or a playlist for its cover, **Play** and **Shuffle**, and its tracks with their lengths.
  **Back** goes back to where you were, and **Done** closes the library.
- Tap a track in an album, playlist or artist's top tracks to play from that track onward, in order
  and up to 100 tracks in all. Tap a search hit or a radio station to play that item alone. **Play**
  and **Shuffle** play the whole album, playlist or artist. Whatever plays replaces what was
  queued. What you tapped lights up, and the library closes. It returns to Now Playing when the
  music plays here, or to the media sheet of the speaker you opened the library from.
  The **Library** button on Now Playing returns to the library. While Music Assistant music plays,
  the round **Queue** button in the footer opens the Queue tab to show what plays next. AirPlay,
  Bluetooth and the device's own stations have no queue there, so they have no Queue button.
- Search opens the on-screen keyboard. It finds artists, albums, playlists, tracks and radio
  stations, in the library and in your music services, each kind in a row of its own.
- A second row of tabs has **Podcasts** and **Audiobooks**, with icon tabs for favorites, recently
  played, the queue and browsing. A series of audiobooks is one tile that opens its parts in order.
  Both tabs start with **Continue listening**, what you have started, a tap away. A started book or
  episode has a bar along its cover, and a finished one a check.
- A book's page has its authors, narrators, publisher, year, length and description above its
  chapters, and **Resume at** the place Music Assistant kept (the same on every device and in Music
  Assistant's own app, for the user the device's token belongs to) or **Start over**. Hold a book or
  an episode for the same, its details, Play next and Add to queue.
- While an audiobook or a podcast episode plays, Now Playing and the music strip have back and
  forward 30 seconds in place of previous and next, and a speed button (0.75× to 2×).
- While Music Assistant music plays on the device, the star on Now Playing and the music strip (and
  on the Echo Spot's music face) shows whether the track is one of Music Assistant's favorites, for
  the user the device's token belongs to, and is filled when it is. Tap an empty star to add the track
  to the favorites, and a filled one to take it out. For a station or stream this device plays, and
  for a player followed from another room, the star saves what plays as before and fills in once
  saved. Music another sender plays to the device has no star ([The star](radio.md#the-star)).

**What it needs**

The library is read from Music Assistant directly, with the address and token set on the setup page
(**Sound**, under **Music Assistant**). Without them, the library says so and shows nothing
else. The music plays through Home Assistant, as the media sheet's favorites do.

## What drawn mode draws

| Home Assistant card | On the device |
|---|---|
| Tile, button, entity, light, thermostat, and the Mushroom entity cards | A tile: icon, name, state, tap; a slider for lights, covers, thermostats, fans and media players. A name too long for its tile is drawn smaller, then on two lines, and only what still does not fit is cut short with …. Under a heading (or a Glance or Entities card with a title, for its own tiles or rows), a name Home Assistant gives the entity is shown without the heading in front of it: under *Master Bedroom*, "Master Bedroom ceiling light" is "Ceiling light". A name the card gives is shown as it is |
| Entities | A card of rows, with a switch for anything on or off |
| Glance, Mushroom chips | Tiles |
| Heading, Mushroom title | A heading |
| Markdown | A card of text (formatting reduced to plain words) |
| Mushroom template | A tile, with its templates rendered by Home Assistant |
| Sensor, history graph, statistics graph, mini-graph-card, apexcharts-card | A graph of the recent history. An apexcharts-card has one for each of its `series`, over its `graph_span` up to 48 hours, a series with an `offset` left out |
| Gauge | A gauge, with its severity colors |
| Picture entity (a camera), picture glance, picture | The picture; a camera updates every few seconds. A tap does what its `tap_action` says, such as opening a room's view. The only card of a view fills the screen, the whole picture shown, kept as sharp as the screen. A picture that won't load says so on its card and is tried again in 30 seconds, then less often; an image picked in Home Assistant's media browser (`media-source://`) is fetched through Home Assistant. An image follows its server's caching headers: `Cache-Control: no-store` or `no-cache` has it fetched again when the page next changes (every 2 seconds at most), `max-age` keeps it that long (up to 10 minutes), an `ETag` or `Last-Modified` is checked rather than fetched whole, and with none it is fetched every 10 minutes |
| Picture elements | Its picture (`image` or `camera_image`) drawn whole, at its own shape; as the only card of a view it fills the screen. Each element is a tap where its `style` puts it, with `left` and `top` in % as the element's center, the way Home Assistant places it, and `width` and `height` in % when given. A `transform` replaces that centering, as in Home Assistant: `translate(x, y)`, `translateX(x)` and `translateY(y)` in % move it on their own axes, and a move in pixels counts as none. A tap does what the element's `tap_action` says; a service button runs its own `action` (or `service`) with its `data` and `target`. An icon shows its icon, in the style's `color` when it gives one; a state icon and a state label show their entity, the label's words on a see-through pill so they read on any picture; a service button shows its title. An image and a state badge are only their tap, the picture being what shows them. An element whose style makes it invisible (`opacity: 0`, a transparent `color` such as `transparent`, `#00000000` or `rgba(0, 0, 0, 0)`) is drawn as nothing and is still a tap; one with `display: none` or `visibility: hidden` is neither drawn nor a tap, as in Home Assistant. Conditional elements follow their conditions; custom elements, and ones placed in pixels or with `right` or `bottom` rather than `left` and `top`, are left out. A picture up to 4096 by 4096 is shown (a 16-bit PNG up to about 2900 by 2900); one larger, or one that won't load, says so, and its elements are still placed and tapped. It can have the [weather over its picture](#weather-over-a-picture) |
| Any card whose `tap_action` has a `confirmation` | Shown, but a tap does nothing: there is no way to ask first on the device, so it is not done on one tap |
| Grid, vertical and horizontal stack, layout-card | Their cards, in place. A grid of pictures with `columns` set is a gallery, up to three across, one per row in a narrow column; a grid without `columns` stays one under another here, where Home Assistant would put three across |
| Conditional, and any card's or section's *visibility* | Hidden when its conditions are not met, as Home Assistant would, including screen-width rules and time rules (`after`, `before` and `weekdays`, at the device's time and looked at again each minute). A state or number condition names its entity as `entity` or `entity_id`; one that names no entity is about the card's own entity, as in Home Assistant. One that names no entity where the card has none of its own (a section, a conditional card), or a state condition with neither `state` nor `state_not`, is never met, so the card stays hidden |
| Anything else | A tile naming the card, saying it is shown when streamed |

Sections are laid out in columns, as Home Assistant lays out a sections view: two on an Echo Show,
one on the Spot. A dashboard Home Assistant generates by itself (the default *Overview*, until you
take control of it) is drawn as the Rooms dashboard: every area, with its lights, switches,
thermostats, covers, players, locks, doors and windows.

Within a section, tiles sit two abreast on a Show. A tile card's **grid_options** (the Layout tab in
Home Assistant's card editor) change that for one tile: `columns: 12` (or `full`) puts it on a line
of its own across the whole section, and `rows: 2` makes it twice as tall (up to four), with a bigger
badge and text to match. For a big "All lights" tile above the rest:

```yaml
type: tile
entity: light.all_lights
grid_options:
  columns: 12
  rows: 2
```

Any other width is drawn as a normal tile. On a view with only a few tiles, **Fill the screen** keeps its even grid and
ignores grid_options; larger views still follow them.

A change you save in Home Assistant's dashboard editor shows on the device within a second or two.

A tap that opens another view keeps the page you tapped on up until the new view and its
full-screen pictures are ready, for a second and a half at most. The last few pictures are kept, so
going back to a view you just left draws it at once.

### Weather over a picture

A Picture elements card can have the weather over its picture: rain, snow, sleet, hail, fog or wind, as on
the weather page. The buttons and labels stay on top and work as before. Add `techo5_weather: true` to the
card in its YAML:

```yaml
type: picture-elements
image: /local/my-house.png
techo5_weather: true
elements: []
```

It shows the weather the device shows, from the same source. **Weather animation** turns it off with the
rest. A storm is rain without lightning, and a clear or cloudy sky leaves the picture as it is. The weather
stands still while something is over the picture, such as a light's card or the volume.

### Fade to a new picture

A picture card can fade from the old picture to the new one when its picture changes, as the photo slideshow
does. Add `techo5_fade: true` to the card in its YAML:

```yaml
type: picture
image: /local/photo-of-the-day.jpg
techo5_fade: true
```

It works on Picture, Picture entity, Picture glance and Picture elements cards, and on pictures in a grid. The
fade takes just under a second. It is off unless you add it.

Live cameras never fade. A **Local File** camera does, since it shows a photo from Home Assistant's disk. The
first picture on a page doesn't fade, nor one that is fetched again and is the same.

The device looks at a camera every 5 seconds. It looks for any other new picture when the image's server says
to, or every ten minutes when it says nothing.

### Card colors

A tile card's `color` (and Mushroom's `icon_color`) is used: Home Assistant's names (`red`, `amber`,
`deep-orange`, `blue-grey` and the rest of its palette), `var(--red-color)`, `#rgb`, `#rrggbb`, `rgb(r, g, b)`
or a list of three numbers. It tints the tile's round badge and its icon. As in Home Assistant, a
sensor shows its color always, while a light, switch, cover or other thing that is on or off shows it
only while it is on; an unavailable tile never does. `primary`, `accent` and names the device doesn't know
leave the theme's colors in use.

### A warning page: one large card

With **Dashboard tiles** on *Fill the screen*, a view of exactly one heading, markdown or tile card
is drawn as a page of that card alone, with its words as large as the screen takes them, so it can be
read across a room:

- **Heading**: one big line (or a few, for a long one) in bold, with the subtitle under it.
- **Markdown**: its title, smaller, above its paragraphs; the paragraphs are set as large as they fit.
- **Tile or entity card** with no slider or switch: the icon, the state in very large letters, and the name under it. If the
  tile has no state to show, the name is the large line. A tap on the page does what the tile's tap does.

A `color` on the card fills the whole page with it, with white or black words, whichever reads better.
A heading and a markdown card take `color` the same way (Home Assistant doesn't define one for them;
the device reads it). With no color, the page uses the theme's. A view with anything more than that one
card, or any other **Dashboard tiles** setting, is laid out as usual. A single tile that has a slider
(a light's brightness, a cover's position, a thermostat, a fan's speed) or a switch keeps its usual full-screen tile, so
the slider and switch still work; only a tile without controls gets the full page.

This takes the place of a separate "drawn text size": the page's words are fitted to the screen's size,
so **Text size** does not change them. To use it, make a dashboard whose view has just that card, for
example:

```yaml
type: markdown
content: "# HOME SERVER DOWN"
color: red
```

For a pop-up that needs no dashboard, see
[Reading it from across the room](actions.md#reading-it-from-across-the-room).

### A dashboard for the screen

The simplest way to get a good drawn dashboard is to make one for it: in Home Assistant, **Settings
→ Dashboards → Add dashboard → New dashboard from scratch**. Use a sections view, and the cards
from the table above. Then pick it in **Dashboard to show**. A card's visibility can hide it on
narrow screens, so one dashboard can show more on a phone than on the Show.

### A room at a time (Spot)

With **On-device dashboard layout** set to **Rooms** (the device's **Configuration** card, or the setup
page's **Screen** tab; **Cards** is the page of cards above), the Spot draws a drawn dashboard one
room at a time, on a page that never scrolls. Each section of a sections view that has a **heading**
card is a room. What goes where comes from the kind
of card, not its order:

| In the section | On the Spot |
|---|---|
| The heading card | The room's name, at the top. A tap lists the rooms, with how many lights each has on; a tap on one opens it. |
| The heading's badges with no action | The line under the name: each badge's icon and what it shows (its state, its name, or both, as its content says). |
| The heading's badges with an action (a tap, a hold or a double tap that is not *Nothing*) | Round buttons, up to four, lit while their entity is on. A tap does the badge's tap action; a hold or a double tap does nothing yet. |
| Tiles directly in the section | The big tile in the middle, one at a time: ‹ › or a swipe across it goes to the next. A tap does its tap. The dial along the rim sets its level (a light's brightness, a cover's position, a thermostat's temperature, a fan's speed or a player's volume): slide a finger along the rim and let go to set it. A light follows while you turn (about every half second), so you can watch the room change; everything else gets its level once, when you let go. |
| The first grid (or horizontal stack) | A row of small tiles, three at a time; a swipe across them goes to the next three. |
| The section's background (*Background* in the section's settings) | The room's ground: its color over the page at its opacity, as Home Assistant draws it, whatever skin is worn. Without a color, the page's card color. |
| A card's visibility | Kept: a card Home Assistant hides, by an entity's state, a number, the time of day or the weekday, is not there on the device either. A condition about the person signed in (user, location) does not hide anything, as the device signs in as nobody in particular. |
| Anything else | Left out here, so a graph or a markdown card can stay on the dashboard for the browser. |

Badge and section visibility work as in Home Assistant. A badge for a CO₂ level that is shown only
while it is high appears on the Spot only then. A badge or a tile whose tap is *Toggle* on a scene
turns the scene on, as in Home Assistant.

The page opens on the room whose heading is the name of the device's own area in Home Assistant
(ignoring case, spaces and punctuation), or on the first room. When the dashboard is put away, it
opens there again next time. The pill at the foot opens the ring menu, as a long press does. To hide it, turn off
**Show menu button on the Rooms page**, on the device's **Configuration** card or the setup page's
**Screen** tab. A dashboard without any section with a heading is drawn as cards.

```yaml
type: sections
sections:
  - cards:
      - type: heading
        heading: Office
        badges:
          - entity: sensor.office_temperature
          - entity: binary_sensor.office_occupied
          - entity: scene.office_focus
            icon: mdi:target
            tap_action:
              action: toggle
      - type: tile
        entity: light.office_overhead
      - type: tile
        entity: light.office_desk
      - type: grid
        cards:
          - type: tile
            entity: scene.office_evening
          - type: tile
            entity: switch.office_fan
```

## Setting up Streamed

Streamed needs **dashcast**, a small server that runs a headless Chrome next to Home Assistant. It
is a Docker container of its own, not a Home Assistant add-on. It
opens the dashboard at the device's screen size and sends the device only what changes, as pictures.
It sends where the screen was touched back, and replays it on the page. The connection is encrypted
with the key you give both ends, and dashcast only ever shows dashboards: Settings and the other
admin pages are refused. See
[`dashcast/README.md`](../dashcast/README.md) to run it with Docker.
For devices that must be shown as different Home Assistant users, see
[More than one Home Assistant user](../dashcast/README.md#more-than-one-home-assistant-user).

Then tell the device where it is, either:

- on the device's **setup page**, **Screen** tab, **Dashboard server**: the address
  (`host:9555`) and the key; or
- with the action **`esphome.<node>_dashboard_server`**, `address` and `key`.

…and set **Dashboard** to **Streamed**. Saving the server on the setup page tries it at once and says
whether it works: connected, can't reach it, or it didn't take the key.

The streamed page is your real dashboard, with everything on it. The device's demo mode for
screenshots does not cover it.

When the screen turns off, dashcast keeps the dashboard ready for 5 minutes, so it is back at once
when the screen wakes; after that it loads again, Home Assistant's logo first. If your screens stay
off for long, whoever runs dashcast can keep it ready longer with `DASHCAST_WARM_FOR`, and set how many
are kept with `DASHCAST_WARM_COUNT` ([`dashcast/README.md`](../dashcast/README.md#settings)).

### Web pages

dashcast can also show web pages that aren't Home Assistant's: a status page, a photo site, an art
feed, a page of your own. Whoever runs dashcast lists them by name in `DASHCAST_PAGES`
([`dashcast/README.md`](../dashcast/README.md#web-pages)), and each appears in **Dashboard to show**
as *Web: name*. Choose one with **Dashboard** set to *Streamed*:

- **As the screensaver:** turn on **Dashboard when idle**, and the page shows in place of the clock
  whenever nothing else is on the screen.
- **As a page of your own:** open it the way you open a dashboard. Touches go to the page, except at
  the screen's edges, which take it away as they do a dashboard.

A device asks for a page by its name only, and dashcast opens it apart from Home Assistant, with no
sign-in in it, and keeps it on its own site. A web page can't be drawn on the device: it needs
*Streamed*. If the screen says a page's address "goes on to" another site, list that address in
`DASHCAST_PAGES` instead.

## Tessera screens (preview)

**Preview.** Tried with the Tessera add-on on a Show 5: the layout arrives, the page draws it and taps
work. Not every kind of tile is drawn yet (see the end of this section).

[Tessera](https://github.com/MaxGramser/homeassistant_espscreen) is a Home Assistant add-on that lays
out pages of tiles in an editor and sends them to the screens it knows. The Echo Show can be one of
those screens, and so can the Skylight and a tablet with the Panel app. Not the Spot: Tessera has no
layout for its round screen.

You need the Tessera add-on installed in Home Assistant.

1. On the device's page in Home Assistant, turn on **Tessera screen** in the **Configuration** card.
   The device restarts. After that it has a second device in Home Assistant, "*name* tessera", with
   the entities Tessera looks for: **Tile settings**, **Screen firmware**, **Device name**,
   **Screen layout** and **Screen features**.
2. Open Tessera. The device is listed as a screen. Its grid is 4 by 2 on the Show 5, 4 by 3 on the
   Show 8 and 5 by 3 on the Skylight. On a tablet it follows the screen: 3 cells on the short side
   (2 below 600 pixels) and as many on the long side as fit, so 4 by 3 on a 2560x1600 tablet. A
   tablet's first start with Tessera on tells the add-on a Show 8's grid until the screen opens.
   For more or bigger tiles, pick another grid in **Tessera grid** (the device's **Configuration**
   card): it offers the grids whose cells stay at least 120 pixels each way, such as 6 by 3 or 8 by 4
   on the Show 5. *Automatic* goes back to the screen's own. Re-arrange the tiles in Tessera after a
   change.
3. Add tiles to its pages and save. **Tile settings** on the tessera device says *Synced* once the
   layout has arrived.
4. Set **Dashboard** to *Tessera*. The layout is now the dashboard page: swipe in from the left edge
   to open it, or turn on **Dashboard when idle** to have it in place of the clock.

Taps call Home Assistant actions from the device, so the device needs **Allow the device to perform
Home Assistant actions** turned on in its ESPHome integration options.

On the page:

- The top bar has the page's title, its items from Tessera, and the time. The items take the room beside
  the title; on a page without a title they start at the left, and the time stays at the right.
- Tap the arrows beside the page dots along the foot, tap a dot, or swipe left or right to go to
  another page. A detail page has a back arrow at the top left.
- Tap a tile to do what it's for: lights, switches, fans, input booleans, automations and remotes turn on or
  off; a cover opens, closes or stops; a scene or script runs; a button is pressed; a media player
  plays or pauses (on Music Assistant's player when it is the one playing, as its play/pause key does).
  Sensors show their value and unit, large.
- A sensor's tile set in Tessera to show a graph (its **Display** *Graph*) also draws the sensor's last
  hours as a line, as the drawn dashboard's graph cards do: beside the value on a tile two cells wide and
  one row high, above it on a taller tile, beside the icon on a single cell. A tile too small for a line
  shows just the value.
- A remote's tile turns it on or off. Tessera's remote card, with its activities and keypad, isn't drawn
  here, and a remote's key set to *Perform action* does nothing on a tap.
- Tap a thermostat to open its controls: the temperature with − and +, its modes, and its presets
  when it has any.
- Tap or long-press a vacuum to open its keys: *Start* (*Pause* while it cleans, or *Stop* if it
  can't pause) and *Dock*, which sends it back to its dock, with what it is doing above them. A vacuum
  whose integration doesn't report `supported_features` gets *Start* and *Dock* only; an unavailable
  one opens no sheet. Where the vacuum offers them, the sheet also has *Spot*, *Locate* and its
  suction levels, a page at a time when they don't all fit (*More* shows the next). A vacuum that cleans by area (Home
  Assistant 2026.3 or later) shows its rooms: tap them in the order they should be cleaned, each shows
  its place, and *Clean N rooms* sends them to `vacuum.clean_area`. The rooms are the areas linked to
  the robot's segments in its entity settings in Home Assistant (*Map vacuum segments to areas*), on
  the map it is on now; rooms on more than one floor show one floor at a time. Until any are linked,
  the sheet says where to link them. A key is there only when the vacuum's integration offers it.
- Locks: a tap on an unlocked lock locks it. A tap on a locked lock asks first: the tile turns red
  and says *Tap again to unlock*. Tap again within 4 seconds to unlock. If the lock's tile in
  Tessera is set to lock only, a tap never unlocks it.
- Garage doors, gates and doors (a cover whose device class is garage, gate or door) ask first in the
  same way: a tap on a closed one, or on its open key, turns the tile red and says *Tap again to open*.
  Tap again within 4 seconds to open it. Closing one takes a single tap.
- Press and hold a tile to open the same sheets the drawn dashboard has: a light's whites and colors,
  a thermostat's or a fan's controls, a media player's controls, volume, Music Assistant favorites and speakers.
  The favorites and speakers are read with the device's Home Assistant token, as on the drawn
  dashboard, and the favorites need it to belong to an administrator.
- Slide a finger along a light to set its brightness, along a fan to set its speed, along a cover to
  set its position, or along a thermostat to set its temperature.
- A camera's tile set in Tessera to show the camera (its display `live`) shows it filling the tile, or
  all of the picture with fit `contain`, with its name along the foot over a shade (none with overlay
  `none`). It is the camera's latest snapshot, fetched with the device's Home Assistant token every few
  seconds while the page is up (the tile's refresh, where it gives one), so it needs the
  `home_assistant` action, as the drawn dashboard does. Where the camera view plays the camera live
  over RTSP (**Live camera video** on, and go2rtc's stream or a picture address on the setup page; see
  [Cameras](setup.md#4-cameras)), the tile plays it live too, at a few frames a second. Until the first
  picture comes, and for a camera tile not set to show the camera, it is an icon and a name. Tap it to
  put the camera up on its own. The device says `own_pictures` in its **Screen features**, the word for
  a screen that fetches its cameras' pictures itself. Tessera doesn't take that word yet: it offers
  cameras only to its own boards that draw pictures, and turns a layout with a camera down
  ([#356](https://github.com/HuskerMinion/techo5/issues/356)).
- A media player's tile two cells wide or two rows high shows the cover of what it plays, or has paused
  or stopped on, filling the tile behind its words, as Tessera's own screens draw a large media card. The cover is
  fetched through Home Assistant's proxy for the player with the device's Home Assistant token, as a
  camera's snapshot is, so it needs the `home_assistant` action too. Until it comes, and for a player
  with no picture, the tile is drawn as before.
- A weather tile two cells wide or two rows high shows the forecast: days side by side, or one a line
  on a tile one cell wide.
- Bigger tiles show the controls Tessera gives them (the tile's **Controls** in the editor): a
  thermostat's − and + and its modes, a media player's back, play/pause and next or its volume, a
  cover's open, stop and close or its position, a light's brightness, a fan's speed. A tile two or
  more cells wide and one row high gets its first control beside its name. Press and hold still opens
  the full sheet.
- The play/pause, next and back keys, on a tile or its sheet, go to Music Assistant's player when it is the
  one playing, as on the drawn dashboard, so every grouped speaker follows.
- A tile shows what you asked for at once, then whatever Home Assistant says. Tile backgrounds from
  Tessera are drawn as tints, in the device's own colors.
- A reading on a tinted background draws its icon, graph and bar in that background's color. A light
  that is on is drawn in its own color, its `rgb_color` or the warmth of its white, and a binary sensor
  that is on has an outline.
- A tile too low for its icon above its words, on a grid of many rows, has its words beside the icon.
- A tap beside the tiles, where there is none, starts a voice turn while **Tap on the clock** is
  *Assist*, as a tap on the clock does.
- Two of Tessera's plugins are drawn by the device itself: **World clock** (up to three places, each
  with its dial, or its time in digits, and how far it is from here; a tap on the tile turns the dials
  to digits and back) and **Custom card** (the parts a template sensor lists in its `elements`
  attribute: values, bars, rings, rows and text). The device names them as its own when the add-on
  asks, so the add-on sends it their tiles; install the plugin in Tessera to have it in the editor. A
  tile of any other plugin says *Plugin missing*, and a Custom card's `image` part shows its number,
  as the device takes no pictures from plugins.

What the device tells Tessera it takes: every tile size its grid has room for (single, wide, tall,
square, the whole page, and spans like 3x2), and up to eight pages. Tessera leaves out everything
else. A tile Tessera sets to open its card on a tap opens the sheet, where there is one.

Not drawn yet: meters, the alarm card, Tessera's alerts and screensaver. The sheets' changes go to Home Assistant as the device's own actions, the
same way taps do. The layout is kept on the device, so a restart doesn't lose it.

Turn **Tessera screen** off to stop. The device restarts and no longer offers the tessera device.
If Home Assistant still lists it as unavailable, delete it from the device's page.
