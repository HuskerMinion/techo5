# Plan: add-on home faces (face1) and the radio for add-ons (radio1)

Approved by the owner on 2026-12-08 (from D935: a Show as a dedicated radio). Two API stages, built
together on feat-face1, shipped when the owner says. Their first user is the TECHO5-Radio add-on
(separate repository, after these land).

## face1: an add-on's page as the home screen

An add-on granted `screen.face` can be chosen as the home screen: its page is drawn in the clock's
place whenever the clock would be drawn in the day. It takes the clock's place and nothing else:
everything that is drawn over the clock is drawn over the face too.

### Declaring it

- Capability `screen.face`. Requires `api1`, `screen1` and `face1` in the catalog entry's `requires`,
  and only beside `screen`. Shows and the Spot; the catalog refuses it on the Dots, as it refuses
  `screen.skin`. Never with `screen.hold` or `panel` (a face is the opposite of a held screen).
- Consent line, in every screen language: *Can be chosen as the home screen, shown instead of the
  clock when nothing else is on the screen.*
- Optional `addon.json` field `"face": {"time": true}`: the device draws a small time over the face
  (12/24-hour as Clock format says), top left on a Show, at the top of the circle on the Spot, in the
  skin's text color on a soft dark backing as the weather corner has. Absent or false: the add-on
  draws its own time, or none. This is the add-on's choice, not a device setting.

### Choosing it

- Only the owner chooses. There is no op by which an add-on chooses itself.
- The add-on's face is listed at the end of the existing **Clock style** choices (on-screen settings,
  setup page, Home Assistant's select) as *Name (Add-on)*, exactly as skin1 lists *Pack (Add-on)* at
  the end of the Skin choices. No new setting. Stored as `clock_style` = `addon:<add-on id>`.
- Listed while the add-on is installed with `screen.face` granted, running or not. Removing the add-on,
  or the owner taking the grant back, sets Clock style back to Classic (`""`).
- Clock position does not apply to a face (like the Dashboard, Agenda and World styles, it keeps the
  whole screen).
- "Swipe between clock styles" steps onto and off a face like any style.

### What is drawn

- The add-on's own page scene (`scene.set`/`scene.patch`, its images), on the whole screen with no
  name bar, as `screen.full` draws it, but with no × (it is the home screen, not a page that was
  opened). The device's own pill (microphones off, connection lost) stays where the clock has it.
- Fallback: while the add-on is not running, has crashed, or has set no scene within 10 seconds of
  the face being due, the device draws the Classic clock, and keeps the choice. The face comes back
  as soon as the add-on sets a scene. Never a blank or half-drawn screen.
- The add-on's card (`screen`) is not drawn over its own face.

### What outranks it

- Everything that outranks the clock today, unchanged: rings (alarms, timers), the doorbell, calls,
  voice turns, notices, PIN and network sign-in prompts, the settings, the drawer, the Dashboard
  (opened by hand, `dashboard_show`, or "Dashboard when idle"), Cast, other add-ons' pages, slideshow
  and camera views.
- Now Playing: wins over a face as it does over the clock, except for media the face's add-on
  started itself (`media.play`), and, for an add-on also granted `radio.control` (below), the built-in
  radio's stations. Then the face stays, since it shows what plays.
- Night: the night clock takes over as it does from every clock style. The add-on's card may stay on
  the night clock, dimmed, as today.
- Dimming and screen-off follow the clock's rules; a face does not keep the screen awake.

### Touch

- Taps on the add-on's blocks go to it as `touch` / `change`, as on its page. Taps elsewhere do
  nothing (no turn starts, no play/pause).
- The swipe down from the top edge opens the drawer, as on the clock.
- A sideways swipe: with "Swipe between clock styles" on, it is the device's (next style); with it
  off, it goes to the add-on as `swipe`.

### Ops and events

| Name | Kind | Fields |
| --- | --- | --- |
| `face.status` | op | answers `{"chosen": bool, "shown": bool, "reason": "..."}` |
| `face.state` | event | the same fields, sent when any of them changes |

`reason`: `unchosen` (Clock style is something else), `shown`, `preempted` (something outranks it),
`night`, `off` (screen dimmed off). An add-on can stop redrawing while it is not shown.

While shown as a face, `scene.patch` is held to one a second (patches beyond that are merged and
applied on the next second, not refused), so a ticking face can't keep the CPU busy all day.

### Costs

- eMMC: one config value written when Clock style changes; scenes and images stay in memory as
  today. About 0 MB/day added.
- Memory: the existing scene and 12 MB image budgets apply unchanged.

## radio1: the device's radio for add-ons

So an add-on can be a face and a remote for the device's own radio, instead of a second radio.

- Capability `radio.control`. Requires `api1` and `radio1`. On the devices that have the Radio page
  (screen devices). Consent line: *Sees this device's radio stations and plays them on its radio.*
- `radio.list` op: `{"stations": [{"name": "...", "source": "favorite" | "saved" | "nearby"}]}`, the
  stations the Radio page lists, in its order.
- `radio.play` op `{"station": "<name>"}`: plays it as a tap on the Radio page does
  (home.Feature.Play). `not_found` for a name not on the list. `busy` in quiet hours unless within 5
  seconds of a tap on the add-on's tile, card, page or face, as for `media.play`. At most 3 at once,
  then one every 5 seconds.
- `radio.stop` op: stops the built-in radio, only while a station of its own is what plays
  (`bad_request` otherwise).
- `radio.state` event: `{"playing": bool, "station": "...", "title": "...", "artist": "...",
  "live": bool}`, from the same place the Radio page reads (home.Feature.Radio), when it changes.
  Also an op `radio.status` answering the same.

## Order of work

1. face1 in echod (addonapi wire types, serve ops, addonhost, display for Show and Spot, setup page
   and HA select, catalog, locale), the fake device (`-png` draws the face), docs/addon-api.md.
2. radio1, the same layers.
3. Tests: serve op tests, catalog tests, display tests for face drawn / fallback / outranked / time
   corner, golden images for the face and its fallback on Show 5, Show 8 and Spot.
4. TECHO5-Radio add-on in its own repository: stations default to the device's list (radio1), with
  an option for its own list (media.play); layouts Modern, Dial and Retro; commands next station,
  previous station, play station.
