# TECHO5 add-on API plan

Status: stages 1 to 3, `hold1` and `turn1` have shipped. The reference for every level, the later ones
too, is [addon-api.md](addon-api.md); the dated status below is kept for history.

A local interface that installed add-ons use to extend the device: commands Home Assistant and voice
can call, words said on the device, its own timers, settings on the setup page, entities, and later a
screen drawn by the daemon. Meals, the Mealie add-on from #720, is the first user.

**Status (2026-11-27):** stage 1 (`api1`) merged, as written down in [addon-api.md](addon-api.md).
Stage 2 (`screen1`) built on `feat-addon-screen1`: part A, the protocol, the scene model and its
checks, the host's state and the interface the display implements; part B, drawing it on the Show and
the Spot, images, and the fake daemon's PNG. Stage 3 not started. Where a stage differs from this plan,
the sections [Stage 1 as built](#stage-1-as-built), [Stage 2 as built](#stage-2-as-built-part-a) and
[part B](#stage-2-as-built-part-b) at the end say how and why.

## What is already there

- **Safe running.** `feature/addons` installs only from the signed catalog and runs each add-on as a
  uid of its own, with no_new_privs, ulimits, its ports in `TECHO5-ADDONS` and a bounded log. Consent
  is a hash of the listing (`catalog.Shown`); an update that asks for more (`Asks.More`) asks again.
- **Knowing the caller.** `lib/peeruid` (`InstalledUID`) and `lib/panelsock` (`SO_PEERCRED`).
- **`requires` in catalog format 2**, so API levels can come one at a time.
- **Ways in and out.** Actions (`esphome.<device>_<action>`), bus events (`component.Fire`, as
  `esphome.techo5_gesture`), entities, followed states (`feature/hastate`). Entity, action and state
  lists are read once per connection, so a change takes a reconnect, as an install already does.
- **Device timers** (`timer.Start`, `Cancel`, `List`), rung by `ring`, stopped by the stop word, on the
  clock and the LED ring, saved only when one is set or ends.
- **Speech** through Home Assistant's announce on this device (`remind.Say`), under a speech claim that
  ducks the music and yields to the stop word.
- **A drawn screen** on the Show 5 (960×480), Show 8 (1280×800) and Spot (480×480). Drawer tabs come
  and go with what is set up (To-do), the model for an add-on's tab.
- **A signed local API**, `feature/remote`, and its rule: nothing that opens a door, listens, watches,
  records, updates or restarts.

## Goals and non-goals

Goals:

1. **What Kiosk Satellite plugins can do, for add-ons like Cook Mode:** commands from voice and Home
   Assistant, speech, timers, keep-awake, settings, entities, a screen of its own and a card over the
   clock.
2. **Safer than Kiosk Satellite.** Its plugins run inside the app with no sandbox, can draw over the
   system's own screens, and write to Home Assistant as the app's user with no scope. Here an add-on
   stays a separate process under its own uid, every capability is shown on the consent screen and
   enforced by the daemon, and the daemon draws every pixel.
3. **No new device settings.** What an add-on adds appears when it is installed and goes when it is
   removed. Its own settings belong to it, not to `state.json`.
4. **Each stage ships alone.** Stage 1 is useful with no screen at all, and on a Dot.

Not goals: add-ons drawing pixels themselves, a web view, code loaded into the daemon, add-ons
installed from Home Assistant or by voice, and reading the microphone or camera through the API.

## Transport and identity

**The socket.** For each running add-on with an `api` in its manifest, the daemon makes
`/run/techo5-addons/<id>/`, owned by the add-on's uid and `0700`, and listens on `api.sock` inside it.
The path goes to the add-on in `TECHO5_ADDON_API`. `/run` is RAM, so nothing touches the flash. The
folder goes when the add-on stops.

**Who is calling.** On every accept the daemon reads `SO_PEERCRED`. A uid that isn't the one this
socket was made for, or isn't an installed add-on that is switched on, is closed at once. Root is
refused too: an add-on that asks for root still talks as its id, through its socket, but a root shell
can't pose as it. The add-on id comes from the uid, never from anything in a message.

**Framing.** Each message is a 4-byte big-endian length, then that many bytes of UTF-8 JSON. Strict
decoding, as the catalog: unknown keys are refused.

| Message | Shape |
| --- | --- |
| Request (add-on to daemon) | `{"id": 7, "op": "timer.start", "args": {…}}` |
| Response | `{"id": 7, "ok": true, "result": {…}}` or `{"id": 7, "ok": false, "error": {"code": "denied", "message": "…"}}` |
| Event (daemon to add-on) | `{"event": "command", "data": {…}}` |

The first request on a connection is `hello`, with the add-on's API version; the daemon answers with
its own, the capabilities granted, and the device's family, screen size and language.

**Errors** are a fixed set: `bad_request`, `denied` (capability not granted), `unknown_op`,
`too_large`, `rate_limited`, `busy` (the speaker or screen is taken), `unavailable` (Home Assistant not
connected), `internal`.

**Limits.** At most 64 KB a message (256 KB for an image), 20 requests a second with a burst of 40,
4 connections per add-on, 64 requests outstanding. Past a limit the request is answered
`rate_limited` or `too_large`; an add-on that keeps on is disconnected for a minute, and its card says
so. The daemon reads each connection on its own goroutine with a deadline, so one slow add-on can't
hold up another or the daemon.

**Versioning.** `addon.json` gains `"api": 1`. The catalog names what a version needs in `requires`:
`api1` for stage 1, `screen1` for stage 2, `voice1` for stage 3. A device skips a version that requires
a level it doesn't speak, so an add-on can ship a newer version without breaking older devices. A new
op inside a level is additive; changing one is a new level.

## Capabilities

`addon.json` names what the add-on uses in `capabilities`, and the catalog entry repeats them, so
`Manifest.Matches` refuses one that differs. Each is one line on the consent screen, joining ports,
root and extra files in `catalog.Shown` and `Asks`: an update that adds one, or widens one (another
entity, another service), asks again. The daemon checks each request against them; none is a label.

| Capability | On the consent screen |
| --- | --- |
| `commands` | Adds commands Home Assistant and voice can call: *next step, start timer…* |
| `speak` | Says words on this device |
| `sound` | Plays short sounds on this device |
| `timers` | Sets timers that ring on this device |
| `keepawake` | Keeps the screen on while it is in use |
| `settings` | Has settings of its own on this page |
| `entities` | Adds entities to Home Assistant: *list* |
| `ha.read` | Reads these from Home Assistant: *entity ids or domains* |
| `ha.call` | Asks Home Assistant to run these actions: *services* |
| `screen` | Adds a page to this device's screen |
| `card` | Can show a card over the clock |
| `voice.events` | Knows when you talk to the device (and, if asked, *what you said*) |

`voice.events` with transcripts, `ha.call` and `ha.read` of anything outside the add-on's own entities
are shown in bold, as root is today.

## Stage 1: no drawing (`api1`)

**Commands.** `addon.json` declares them, each with a name and its arguments (string, number, bool;
required or not; a string's longest length):

```json
"commands": [
  {"name": "step", "args": {"to": {"type": "string", "max": 16}}},
  {"name": "start_cooking"}
]
```

They can be called three ways, and each reaches the add-on as a `command` event with the arguments
checked against the schema:

- **An action**, `addon_command` (`esphome.<device>_addon_command`, with `addon`, `command` and `args`
  as JSON), which a sentence trigger, a script or an intent calls. The action answers with what the
  add-on answers (up to 1 KB of text), so "next step" can have Home Assistant read the step aloud on
  the device that heard it. A blueprint in `docs/` makes the sentence triggers.
- **A button** entity per command with no required arguments (`button.<device>_<id>_<command>`).
- **Gestures**: there is no direct binding, and there won't be one, which would be a setting. The hold
  on the clock, the palm and the double clap already go to Home Assistant as `esphome.techo5_gesture`,
  and an automation calls `addon_command` from there.

An add-on not running answers `unavailable`, so a voice command says it rather than nothing happening.

**Events out.** `event.fire` puts `esphome.techo5_addon` on Home Assistant's bus with `addon`, `name`
and up to 1 KB of data, at most 2 a second.

**Speak.** `speak` takes up to 400 characters. The daemon asks Home Assistant to announce it here, as a
reminder does, so it is spoken by the household's TTS, ducks the music, waits behind a turn, a call or
a ring, and is stopped by the stop word. One add-on has at most 3 queued; `speak.cancel` drops them.
It needs Home Assistant (`unavailable` without it). Not at all in quiet hours (`busy`).

**Sound.** `sound.play` plays one of a fixed set (`chime`, `done`, `error`, `tick`) through the speaker's
chime path, or a WAV from the add-on's extra files (mono 16-bit, at most 5 seconds and 512 KB), pinned
by the catalog like any extra file. At most one a second; never in quiet hours.

**Timers.** `timer.start` (name, duration up to 24 hours), `timer.cancel` and `timer.list`. They are
the device's own timers: on the clock and the LED ring, rung by `ring`, stopped by the stop word and the
Stop button, and saved like the others, once when set and once when they end. Each carries its owner,
so an add-on lists and cancels only its own, at most 8 at once, and gets a `timer` event when one
rings and when it is stopped. Removing the add-on cancels its timers.

**Keep-awake.** `awake.hold` keeps the screen from dimming and going out for up to 30 minutes and
answers a handle; `awake.renew` extends it, `awake.release` ends it. It ends by itself when the time
runs out, the connection drops or the add-on stops, so a crashed add-on can't keep a screen on at
night. Night mode and a closed cover still win.

**Settings.** `addon.json` declares a schema; the setup page draws it on the add-on's card:

| Type | Notes |
| --- | --- |
| `string` | longest length |
| `secret` | never shown back, never exported or in diagnostics; the field says "set" or is empty |
| `bool` | |
| `number` | min, max, step |
| `select` | options from the schema |
| `entity` | a Home Assistant entity of the listed domains |

A `test` button, when declared, sends a `settings.test` event with the values in the form, and shows
the add-on's answer (ok, or up to 200 characters of why not). The values are kept in
`/data/techo5-addons/<id>/settings.json`, owned by root and `0600`, written only when Save changes
something, and sent to the add-on in `hello` and as `settings` when they change. They are the add-on's,
not the device's: not in `state.json`, not in Home Assistant, kept with the state folder when it is
removed with the box unticked. Changing them goes behind the setup page's Allow like everything else
there.

**Entities.** `addon.json` declares `sensor`, `binary_sensor`, `switch`, `select`, `button` and `number`
entities, at most 16, each with an object id that the daemon prefixes with the add-on's id. The add-on
sets their states (`entity.set`, at most 5 a second each) and gets `entity.command` events. They
appear on install and go on removal, each by a reconnect, as the update entity does. Their states are
not saved: an add-on sets them again after `hello`.

## Stage 2: the screen (`screen1`)

The add-on sends a **scene**: a tree of building blocks, which the daemon lays out and draws in its
own theme, fonts and colors, at the Show 5, Show 8 or Spot's size. No pixels from the add-on, except
images.

| Block | Holds |
| --- | --- |
| `column`, `row` | children, spacing, weight |
| `list` | sections with a heading, items; scrolls |
| `card` | children, an accent from the theme's palette |
| `text` | words, size (`small`, `body`, `title`, `huge`), weight, max lines |
| `image` | a URL the daemon fetches (http(s), on the LAN or Home Assistant) or bytes; JPEG or PNG, at most 256 KB and 1280×800 |
| `button`, `chip` | a label, an icon (Material Design Icons, as dashboards use), an id |
| `progress` | a value, or a countdown tied to one of the add-on's timers |
| `divider`, `spacer` | |

Every block that can be pressed has an id. A tap comes back as `touch` with the id; a swipe left or
right, and the back gesture, come back as `swipe` and `back`. Scrolling a list is the daemon's.
`scene.patch` replaces one block by its id, so a timer chip or a checked item doesn't resend the page.
At most 64 KB a scene, 500 blocks, 10 updates a second; a faster sender has its frames merged.

**Where it shows.**

- **A page.** One full-screen page per add-on, reached from a tab in the drawer named for the add-on,
  there while it is installed and running. `screen.open` from a command brings it up, so "start
  cooking" opens the recipe; it waits behind whatever is more pressing (a ring, a call, a turn, the
  settings), as the dashboard and Cast do. The page's top bar always carries the add-on's name and icon,
  drawn by the daemon.
- **A card.** One small card per add-on (at most a third of the screen, text, a chip, a progress, one
  image) that may stay over the clock: the step and its timer while cooking. One at a time on the
  screen, newest wins, the others keep their place and come back. The card is labeled with the
  add-on's name too, and goes with a swipe.

**What it can never do.** The daemon reserves the PIN pad and everything behind the settings lock,
the settings sheet, the setup page's and DLNA video's questions, Cast's Accept or Decline, alarm and
timer ring screens, the call screens, the camera's live view and first-run. When one is up, an
add-on's page and card are not drawn and get no touches, and nothing an add-on draws may sit over
them. A scene can't use the colors and layout of those questions: the theme offers no accept or
decline pair to a block, and the name bar can't be hidden. That is what keeps a page from passing for
a question the system asks.

**Memory.** Scenes and images are kept in RAM only, at most 8 MB of images per add-on, dropped first
under pressure and when the page goes; a URL is fetched again when needed. Nothing about a scene is
written down.

## Stage 3: voice and Home Assistant reads (`voice1`)

**Voice state.** With `voice.events`, the add-on gets `voice` events: `listening`, `thinking`,
`replying`, `idle`, as the screen's cue follows them. With transcripts granted as well (a separate,
bold line), it gets the words heard and the reply, as `esphome.techo5_voice` already gives Home
Assistant. Never audio. Privacy: what someone says in the kitchen reaches an add-on's author's code,
so the line says that plainly, and the card shows the add-on is listening to transcripts.

**Home Assistant reads.** `ha.read` names entity ids or whole domains. The daemon follows them through
`hastate` (declared before a connection, so an install reconnects), and sends `ha.state` events; an
`ha.get` answers the last known state. The daemon's Home Assistant sign-in and the ESPHome link are
never given to an add-on. `ha.call` (stage 1 or 3, see the questions) lets an add-on ask for one of
its listed services, which goes through the device's existing service call path, and only when Home
Assistant lets the device perform actions.

## Security

| Threat | Answer |
| --- | --- |
| Another process poses as an add-on | `SO_PEERCRED` uid against the installed list; socket folder `0700` under that uid; root refused |
| One add-on acts for another | id from the uid only; timers, entities, cards and settings carry their owner |
| An add-on gains more than agreed | capabilities pinned by the catalog and the consent hash; checked per request |
| The Home Assistant token leaks | never handed over; reads and calls go through the daemon, listed ones only |
| The daemon is flooded | size caps, rate limits, outstanding-request cap, per-connection goroutines and deadlines, disconnect on abuse |
| The screen is used to trick | daemon draws everything, name bar always shown, system questions reserved and never imitable |
| Microphone and transcripts | no audio ever; transcripts only with their own bold line |
| A crash leaves things on | keep-awake handles expire; timers and cards go with the add-on |
| Speech or sounds at 3 a.m. | quiet hours win; the stop word stops it |

Not copied from Kiosk Satellite: code in the daemon's process, a layer over system screens, writes to
Home Assistant as the device with no list, an unsigned store, and timers or keep-awake built by each
plugin on its own.

## Storage wear

The daemon writes nothing per message. Settings are written when Save changes them; timers when set
and when they end, as now; installing and removing write what they write today. Scenes, images, entity
states and queues live in RAM, and the socket is on `/run`. What an add-on writes itself is counted by
the write meter (branch `feat-addon-writes`), which warns above 50 MB a day.

## Languages

What an add-on sends (scene text, speech, setting labels, command answers) is the add-on's, in the
language it chooses; `hello` tells it the screen's language. What the daemon draws around it (the name
bar, the drawer tab's fallback, the consent lines, errors on the card) is localized like the rest of
TECHO5.

## Testing

- **A fake daemon**, `echod/pkg/addonapi/fake` (or `cmd/techo5-addon-fake`), that speaks the protocol on
  a socket, logs every request, fires commands and touches from the keyboard, and renders a scene to a
  PNG with the real layout code, so an author sees a page without a device.
- **The protocol written down** in `docs/addon-api.md`, with each op, event, error and limit.
- **A small Go client package**, shared by the fake and the daemon as `deckwire` is by the deck.
- **Conformance tests** in the daemon: peer check, framing, every cap and limit, capability refusal,
  handle expiry, cleanup on stop and removal.
- **Golden screens** (`tools/golden`) for each block on the Show 5, Show 8 and Spot, light and dark, and
  for the reserved screens with an add-on page under them.

## Rollout and Meals

| Stage | `requires` | Targets | Devices |
| --- | --- | --- | --- |
| 1: commands, events, speak, sound, timers, keep-awake, settings, entities | `api1` | the first Show release after it is built and tested, then the Spot and Dot | Show, Spot, Dot (keep-awake and screen-free parts) |
| 2: page, card | `screen1` | a later release, after stage 1 has been used | Show, Spot |
| 3: voice events, HA reads | `voice1` | after stage 2 | all |

How Meals maps:

- **Stage 1:** Mealie address and token as settings (token a `secret`, a `test` button that reaches
  Mealie); "start cooking", "next", "back", "go to step 3" and "start the timer" as commands, each
  answering the step text for Home Assistant to read; step timers on the device; a sensor with the
  current step. Useful by voice alone, with the step said aloud.
- **Stage 2:** the Shopping, Plan and Cooking views as one page with three tabs inside it (chips it
  marks `selected`), photos by URL, the recipes as list rows with their photo at the start, the servings
  as a `stepper`, "check off as I go" as a `toggle`, the step and its timer as a card over the clock,
  keep-awake while cooking.
- **Stage 3:** not needed; it might use voice state to pause a step's read-out while someone talks.

## Open questions for the user

1. Is `ha.call` in stage 1 (Meals doesn't need it), stage 3, or left out?
2. Should `speak` go through Home Assistant's TTS only (as reminders), or also take a WAV from the add-on?
3. Is one drawer tab per add-on right, or one **Add-ons** tab that lists them?
4. May a card sit over the clock at night, or only by day?
5. Does `voice.events` with transcripts ship at all?
6. Should the fake daemon and client live in this repository (as the deck agent does), or in a repository of their own?
7. Which release should stage 1 aim for, and should nachtschatt3n get the protocol draft on #720 before it is built?

## Decisions (2026-11-26)

- **Home Assistant calls:** not in stage 1. Stage 1 adds a local `media` capability instead: play a video or audio URL on this device, with pause, resume and stop, shown on the consent screen. `ha.call` comes in stage 3, limited to the services an add-on declares, each named on the consent screen; nothing touching users, auth or the device's own settings.
- **One Add-ons tab** in the drawer, with each installed add-on as a tile in it. An add-on's command may open its own page directly (stage 2), so voice lands on the right page without the extra tap.
- **Night:** an add-on's card may stay over the night clock, drawn in the night clock's dim colors.
- **Transcripts:** never by default; only behind a separate bold consent line, text only, never audio.
- **Process:** the draft goes to nachtschatt3n on #720 first; it can change from there.

## Stage 1 as built

What [addon-api.md](addon-api.md) describes is what was built. It follows the plan above and the
decisions, with these changes, each made for the reason given:

- **An `events` capability** for `event.fire`, with the line "Sends events of its own to Home
  Assistant." The plan put events in stage 1 without a capability, and every capability being a line
  that is enforced means putting something on Home Assistant's bus needs one too.
- **A `media` capability**, from the decisions: "Plays video and audio from the network on this
  device." It plays through `play_video`'s player and the media player, acts only on what the add-on
  started while that still plays, is refused in quiet hours (`busy`) as speech and sounds are, and has
  no video on a Dot.
- **Object ids are `addon_<id>_<name>`**, not `<id>_<name>`: under the prefix the add-on's update
  entity already has, so an add-on's entity or command button can never take the name of one of the
  device's own. A command and an entity of one add-on can't share a name.
- **Root add-ons cannot use the API.** The plan says root is refused on the socket and also that an
  add-on asking for root still talks through it; the two can't both hold, since the kernel says root
  for both the add-on and a root shell. So `api` with `"root": true` is refused in the manifest and in
  the catalog, and a device that cannot drop root for an add-on serves it no socket.
- **Timers stay when an add-on stops or crashes**, and are canceled when it is removed: they are the
  device's timers, and a kitchen timer should still ring when the add-on that set it restarts.
  They are **not written down**, unlike the plan's "saved like the others": each start and end
  rewrote and synced the whole config, as often as an add-on liked. After a daemon restart the add-on
  sets them again. They are shown as the add-on's ("Meals: rice"), start and cancel 8 at once and then
  one every 10 s, and **run out silently in quiet hours** (the add-on is told). The consent line says
  so. Keep-awake holds end when their connection drops, as planned.
- **The socket's folder is root's, 0711**, not the add-on's, 0700: only the socket is the add-on's,
  so it cannot fill /run, which is RAM.
- **Nothing is logged per message or connection**: each kind of line once a minute per add-on.
- **Entities** are set at most 5 times a second all together as well as each, and a state set again
  is not sent on. Entities are read again when an add-on is installed or removed (the list was read
  once, at start, which left the existing update entities waiting for a restart too); one whose key
  another has is left out rather than failing the link, and an add-on whose names would be another's
  is refused at install.
- **Media** plays at most 3 at once, then one every 30 s; an add-on's audio is fetched with a dialer that refuses the
  device itself, loopback and link-local; resume is refused in quiet hours too.
- **`media.state` and `media.status`**, under `media`, with no line of their own: an add-on that plays
  a film could not tell what the player was doing, so one stopped with the device's own Stop button
  went on counting as watched (the Plex add-on). The daemon tells it what its own media does (buffering,
  playing, paused, stopped with a reason: ended, device, replaced, error, addon), with the position and
  length when known, and `media.status` answers the same. Only its own media, never what else plays or
  what replaced it: telling one add-on what the room plays would be a capability of its own. Changes are
  gathered for half a second, a playing position said at most every 10 s, each end once, all in
  memory and nothing logged above Debug. `media.play` answers the media's id, which each event carries,
  so an add-on whose next play replaced its last can tell the two apart.
- **`speak.cancel` drops the words still waiting**; the ones being said are stopped by the stop word,
  as any announcement. Words are paced by the device's own sounding state, so the next waits for the
  last to be heard (at most a minute; 10 seconds when nothing sounds at all).
- **The `addon_command` action waits 4 seconds** for an answer: it runs on Home Assistant's
  connection, which waits with it. A settings test waits 10.
- **An event's data is strings by key**, at most 1 KB, and may not use `addon` or `name`, which say
  whose event it is.
- **"Keeps on" past a limit** is 20 requests refused for limits within a minute, which disconnects
  the add-on and refuses it for a minute; half a message has 5 seconds to arrive, and an add-on that
  leaves 128 messages unread is disconnected.
- **Entity commands from Home Assistant** reach the add-on as `entity.command`, and the entity keeps
  its state until the add-on sets it, so it never shows what didn't happen.
- **A WAV** may be 8 to 48 kHz, mono, 16-bit; the device resamples it.
- **Not built yet:** the blueprint for sentence triggers in `docs/`, the fake daemon's PNG of a scene
  (stage 2), and golden screens (stage 1 draws nothing on the device's screen).

Storage, per day on a device with one add-on in use: nothing per message, nothing per timer, and
nothing logged per message; a settings write each time Save changes them (a few hundred bytes, so a
handful of writes in a day of setting up, none after). What the add-on writes itself is its own.

## Stage 2 as built (part A)

Part A is the protocol and everything short of drawing: the `screen` capability, `screen1` in the
catalog, the scene model and its checks in `pkg/addonapi` (scene.go), the ops and events, the server's
keeping and merging of scenes (`pkg/addonapi/serve`, screen.go), the host's half and the interface the
display implements (`feature/addonhost`, screen.go), the fake daemon's scenes and keys, and the Go
client's. [addon-api.md](addon-api.md) says what was built. Where it differs from the plan, and why:

- **One `screen` capability**, not `screen` and `card`, with the line "Shows a page of its own under the
  Add-ons tab, and a small card over the clock, which may stay over the night clock, dimmed." The card
  is the page's glance, and two lines for one thing are two the owner cannot tell apart; the line says
  the night clock, as the decisions allow it there.
- **The API level stays 1.** The screen adds ops and events and changes none, so `addon.json` says
  `"api": 1` and a version with `screen` requires `screen1` beside `api1`. A device before stage 2
  skips it; the catalog refuses a version with `screen` that names the Dot.
- **Names.** `scene.set`, `scene.patch`, `screen.open`, `screen.close`, `card.clear`; events `touch`,
  `swipe`, `back`, `screen.state`. Where a scene goes is `"on": "page"` or `"card"`, and a touch says
  `on` too, so a page's and a card's ids may be alike.
- **A text's weight is `bold`.** The plan gave `weight` to both a row's child (its share of the room)
  and a text (its font); one key cannot be both, so a child's share is `weight` and a text is `bold`.
  Text also has `align`, and a chip `selected`, which the Shopping, Plan and Cooking tabs need.
- **Accents are the theme's roles**: `accent`, `dim`, `rules`. They follow the owner's theme and the
  night clock's dimming, and none is the green or red of Answer and Decline. Buttons have no accent at
  all. A test holds `Block` to its list of fields, so one that could name a color, a place or the name
  bar cannot be added without that test being looked at.
- **Only buttons and chips can be tapped**, and each must have an id; any block may have one, to be
  patched.
- **Depth 12**, a list's item counting two (its section is a level). A scene nests two in JSON for each
  level of blocks, so the message's nesting cap went from 16 to 32 (`MaxNesting`), for every message.
- **Image bytes count toward the scene's 64 KB**, as a message is 64 KB: bytes suit an icon, and a
  photo goes by address, which the daemon fetches (part B) to 256 KB. The plan's "256 KB for an image"
  message is not built; see the questions below. An address given as a number must be private or in
  100.64/10 (Tailscale), never loopback or link-local; a name is checked when it is fetched.
- **The card's limits** are blocks rather than pixels: `column`, `row`, `text` (not `huge`, 3 lines,
  200 characters), `chip`, `progress`, one `image` and `spacer`, at most 12 blocks 3 deep, checked at
  `scene.set`. That is what keeps it within a third of the screen; the display holds it to that too.
- **Merging**: scenes are never refused for their rate. Each set and patch is checked and kept at once,
  and the display is told at most 10 times a second, page and card together; it reads the latest. Only
  the connection's own 20 a second bounds the requests. `screen.open` is 3 at once, then one every 10 s
  (`rate_limited`, a strike): it takes the screen from whoever looks at it.
- **Scenes go with the last connection**, as well as when the add-on stops or is removed: a crashed
  add-on's page would otherwise keep buttons nothing answers. It sets them again after `hello`, as it
  does its entity states.
- **Touches only for what is in view.** The display says when a page or a card comes into view and
  goes (`Shown`, which the add-on hears as `screen.state`), marking it hidden under any reserved screen;
  a touch, swipe or back on what is hidden is dropped by the server, whatever the display sends. A
  swipe on the card is the daemon's: it puts the card away, and the add-on is told `dismissed`.
- **Back is the add-on's**, so a page can step back within itself; the name bar's way out (part B) is
  the daemon's and always leaves.
- **A device without a screen** refuses the screen's ops (`unavailable`): the server has no `Screen`
  until the display gives it one, and on a Dot the host never takes one.

The display's side (part B implements it): `serve.Screen`, which `addonhost.ScreenSink` names,

```go
type Screen interface {
	PageChanged(id string) // the add-on's page set, patched or gone
	CardChanged(id string) // its card set, patched or gone
	Open(id string)        // screen.open: bring the page up when nothing more pressing is
	Close(id string)       // screen.close, or the page gone with the add-on
	Dropped(id string)     // everything of the add-on's gone: its scenes and images (added after the reviews)
}
```

given with `addonhost.Get().SetScreen(sink)`. Each call says only that something may have changed and
must return at once; the display reads `Host.Scene(id, on)` (a `serve.Scene`: the root block, which is
never changed once given out, a revision and when it was set), lists the tiles with
`Host.ScreenTiles()`, and tells the host `Shown(id, on, shown)`, `Touch(id, on, block, rev)` (the
revision of the layout the tap was found in, since the reviews), `Swipe(id, direction)`, `Back(id)`,
`Left(id)` (the way out, since the reviews) and `DismissCard(id)`.

Storage: nothing per message. Scenes are in RAM, at most 64 KB each and two per add-on, and nothing
about one is logged or written.

Questions for part B, as decided (2026-11-27):

1. A larger message for image bytes: yes, as `image.put`, which a scene's image names.
2. A list item tappable as a whole: yes, by an id on the item.
3. `screen.open` at night: allowed only in answer to a person, and then it lifts the night light.

## Stage 2 as built (part B)

Part B is drawing it on the device and the fake daemon's PNG of a scene, and the three decisions
above. [addon-api.md](addon-api.md) says what was built. Where it differs from the plan or part A, and
why:

- **`image.put` and `image.drop`**, with the screen capability: a JPEG or a PNG of at most 256 KB and
  1280 by 800 kept under a name, which an image block shows by `name`. It is the one message that may
  be longer than 64 KB, to 352 KB (the image in base64 and the request around it), and a connection
  has one read and answered at a time: 64 waiting at 352 KB on each of 4 connections would be 90 MB.
  Inline `data` stays, as part A had it, for an icon within the scene's 64 KB.
- **8 MB of images an add-on**, put and fetched together, each counted as its pixels at four bytes (or
  its bytes, when more), since that is what it takes decoded; 64 names at once. **A put past it is
  refused**, `too_large`, rather than letting the least recently used go: the add-on knows what it put
  and what its scenes show, and an image let go behind its back would leave a hole in its page with
  nothing to say why, where a refusal says it at the put. Images fetched by address are the device's
  own copies, which it can fetch again, so those are let go, the least recently drawn first, for a put
  or another fetch. Images go with the last connection, as scenes do.
- **Images by address are fetched by the daemon** when the display first lays out a block that shows
  one, two at a time for each add-on, 10 seconds and 256 KB each, through a dialer that holds the
  address actually dialed (after DNS, after redirects) to netguard's rule (never the device, loopback,
  link-local, multicast) and to a private address or 100.64/10, or to Home Assistant's own host by the
  name the device was given. The sign-in is never sent. A failed fetch is tried again after a minute,
  and said in the log at most once a minute per add-on.
- **A list item with an id is tapped as a whole**, whatever its type; a button or a chip inside one is
  tapped as itself. Nothing else gained a tap: a text or an image outside a list is still only words.
- **`screen.open` only in answer to a person**: within 5 seconds of one of the add-on's commands being
  sent to it (from an action, by voice through one, or by its button), or a tap on its tile, its card
  or one of its blocks. Outside that it is `busy`, before its rate is counted, so an add-on cannot take
  the screen of its own accord at 3 a.m.; inside it, at night, opening lifts the night light as a long
  press does. `busy` rather than a new code: the codes are a fixed set an author's client already
  knows, and "the screen is not yours to take now" is what busy says. The window is per add-on and
  starts from the command's sending, so a command answered within the action's 4 seconds can open.
- **The Add-ons tab's tiles are rows** of the drawer, as its other tabs' are: the add-on's name and
  Open. The tab is there only while an add-on with the screen runs, so a device without one has the
  drawer it had; with five tabs already, the drawer and its strip widen by a tab's room again. **On a
  Spot** it is an Add-ons item on the ring menu, before Settings, which opens the page with one add-on
  and a dial of them (each its initials) with more.
- **The mark is the add-on's initials, or the catalog reviewer's icon, never the add-on's.** An icon
  the add-on chose could pass for one of the device's own (a lock, a phone), which the name bar is there
  to rule out; its initials in the theme's accent cannot, and neither can an icon a reviewer picked for
  it (below, after the maintainer's answers).
- **The way out** is the name bar's × on a Show and a round button at the foot of a Spot. The back
  gesture, which the plan left unnamed, is a swipe right from the left edge (the strip a swipe in to
  the dashboard starts from); other swipes left and right are the add-on's.
- **The page waits behind** a turn, a ring, a call, the settings and the PIN pad, the setup page's and a
  video's questions, Cast, a camera, the Wi-Fi and Bluetooth pages, the QR scan and camera test, the
  pages a turn or Home Assistant put up (the weather, the rain map, the calendar, an alert), the drawer
  and first-run, and on a Spot the ring menu, a reminder, an announcement and a notification too, each
  of which takes the whole face there. It is above the deck, the custom screens and the dashboard,
  which wait under it. The add-on is told `screen.state` as it comes and goes, settled once each frame
  whichever way the frame ended (a dark panel and first-run draw none).
- **It goes by itself** when the add-on stops, and after the Dashboard returns time without a touch
  unless something holds the screen awake: a page left up for nobody would keep the clock away.
- **The card takes the clock's foot**, the Next up card's place, and the Next up card and the glance
  chips wait under it: two cards and a strip in one band would each be cut. A tap on its body opens the
  page, which is the glance leading to the page. It is not drawn under the screensaver, the light before
  an alarm, the music, the drawer or an announcement's strip; over the night clock it is drawn in the
  clock's tone (the night clock keeps clear of it, as it does of Night clock shows Next up) and takes no
  finger.
- **What does not fit is cut** at the edge of the page's room or a card: nothing of a scene is drawn
  over the name bar or the way out, whatever its blocks ask for. A row with too little room has its
  words wrap first, the shortest kept whole, then its buttons and chips shortened alike.
- **Images are decoded and scaled away from drawing**, one at a time, and kept at the size they are
  drawn, 12 MB for the whole screen, the least recently drawn let go first; a frame draws what is ready
  and leaves the rest of the places empty. The add-on's 8 MB is the server's count of the bytes it
  holds; this is the screen's copy of what is on it.
- **The fake daemon's PNG** (`-png`, `-size show5|show8|spot`) is drawn by the display's own
  layout and drawing code (`display.RenderAddonScene`), in the theme of the build it was built with.

Storage, per day: nothing. Scenes, images and the screen's decoded copies are in RAM; nothing is
logged per message, per scene or per image (a failed fetch is said at most once a minute per add-on,
and opening a page once, as the deck's opening is).

The maintainer's answers, and what was built for them:

1. **A catalog icon, chosen by the reviewer.** A screen version's catalog entry may have `icon`,
   `mdi:` and a Material Design Icons name (`"mdi:chef-hat"`), checked against the icon font the
   display draws (`lib/mdi`): any other spelling (`hass:`, bare, capitals) or a name the font lacks is
   refused, and so is an icon on a version without the screen capability, which has nothing to mark.
   The device shows it on the add-on's row under the Add-ons tab, its item on the Spot's dial, its
   page's name bar and its card's label, and its initials without one. The rows now carry the mark
   either way (they had none), so a list with and without icons lines up. It is read from the catalog
   the device believes, for the version installed, each time the tiles are asked for: never from the
   manifest or anything the add-on sends, and never written on the device.
   **It is a field of the version, not of the add-on.** The plan said the entry; but every device
   reads the catalog strictly (`decodeStrict`), format 1 and format 2 alike, and one key it does not
   know beside an add-on's name has it refuse the whole catalog. Inside a version it rides on
   `screen1`, which the version needs anyway: a device before stage 2 skips the version whole, and
   `catalog.json` (format 1) leaves it out. So it needs no new feature name, `mkcatalog` signs it as it
   is written, and no older device notices it. The cost is that, like the rest of a version, it is fixed
   once published (`catalog.Unchanged`): a new icon comes with a new version.
2. **A dark panel at night is lit for an allowed `screen.open`.** Where the night turns the screen off
   (Screen at night set to off), a page the server allows to open (in answer to a person) turns it on,
   as a tap on the dark screen does; with the night light it lifts the night light, as before. It is
   lit without saving the screen as on (a tap saves it, as somebody choosing it), so nothing is written
   and the night's own rule puts it out again once the room has been quiet as long after the open as
   after a touch, as it does after the tap. A refused open never reaches the display.
3. **The night card.** Its name was drawn in the theme's dim and toned, too dark to read; the name is
   what says whose card it is, so it is now drawn in the night clock's own red. And as the night card
   takes no finger, its chips are not drawn there (nor a row or column left with nothing else), so it
   never shows something to press that would do nothing; its words, picture and progress stay. The
   add-on's scene is untouched: the layout is made from a copy, and by day the chips are back.

## Stage 2 as built (after the reviews)

Two reviews of parts A and B, one for correctness and one for security, found what follows; each is
fixed, with a test that would have caught it. [addon-api.md](addon-api.md) says the behavior. What
changed, and why:

- **A page waited for takes taps when it comes.** The display brings an add-on's page up before the
  add-on has set one (its tile tapped as it starts) and draws it waiting; the server dropped that
  `Shown(true)` for want of a page, and the display, which had said it, never said it again, so the page
  that came took no taps. The server now keeps what the display said whether there is a scene or not,
  and in view is that and a scene: the add-on is told `screen.state` shown the moment the page is set.
  The fake daemon's `tile` had the same fault, and the same fix.
- **Fetched images do not thrash.** A page whose images by address came to more than the 8 MB had
  each fetch let another go, the next layout fetch that one again, and so on, each a new revision
  that defeated the display's decoded copies. Now nothing the page or the card shows, or the display
  asked for in the last 5 seconds, is let go (for a fetch or a put); a newcomer with no room is not kept,
  its place drawn empty, and tried again after a minute; one let go is not fetched again for 10
  seconds; and an image's key is its add-on's id and its bytes' SHA-256, so the same bytes fetched or
  put again are the same key and are not decoded again.
- **Images are each add-on's own** (the reviews' first finding each). The keys were a revision and a
  name or an address, or an FNV hash of inline bytes, and the display's decoded pictures were one
  store for every add-on: two add-ons could name one key. Keys now begin with the add-on's id, inline
  bytes are hashed with SHA-256, and the display drops an add-on's pictures, failed marks and those on
  their way when it goes (`Screen.Dropped`), where before they stayed until pushed out.
- **A failed fetch makes way.** Fetches are two at a time an add-on; one that failed did not have the
  page laid out again, so the images waiting behind it were never asked for. Now a fetch done either
  way lays the scenes out again, and a timer lays them out again when a failed one's minute is up.
- **Remembered failures are held.** The server's "not before" list (failed, no room, let go) and the
  display's failed decodes grew with every address an add-on named. Both now forget what is due and,
  past 256, the oldest.
- **A tap is for the scene it was on.** Taps were matched by id alone: a tap read off a frame drawn
  before a `scene.set`, or before a patch that turned a button into another, went to the new one. A
  layout now carries its revision, the tap is sent with it (`Touch(id, on, block, rev)`), and the server
  sends it only if that block, what is in it and what it is in are unchanged since (a patch elsewhere
  leaves it be, so a page with a ticking progress still takes taps).
- **One open for each asking.** One person's action allowed `screen.open` three times in its 5
  seconds; now an open that succeeds uses it up, and so does the owner leaving the page by the way out
  or the back gesture (`Host.Left`), so an add-on cannot bring straight back a page somebody just put
  away. **Automations count**, as the maintainer decided: the add-on's own commands sent from Home
  Assistant (a button, an automation, voice) still allow an open, and the docs now say plainly that an
  automation running one at night lights the screen; the automation is the owner's.
- **The card says nothing of being seen**, as the maintainer decided. `screen.state` shown and hidden for
  the card told an add-on when the clock was in view, and so when somebody was in the room; only
  `dismissed` is left. The page's `screen.state` stays, as a page is opened by somebody. `card.clear`
  takes the card out of view at once, and a card set after it takes taps once the display has drawn it
  (the display says a card is in view again when its `scene.set` changes, not only its add-on).
- **The card is drawn at most once a second**, once in five over the night clock, and an add-on's
  pictures are decoded at most 8 at once, then 2 a second. A card patched ten times a second with a new
  picture each time kept a core decoding and drawing the clock all night. The page keeps its ten a
  second: somebody is looking at it.
- **Words hide and reorder nothing.** On top of C0 and the bidi overrides, a scene's words refuse C1
  controls, the bidi embeddings, isolates and marks, the zero-width characters, U+FEFF and the line and
  paragraph separators, and a character may carry at most 4 combining marks; a stack of dozens was
  drawn far over the lines around it. The card's content is drawn inside its box only: its layout is
  made for the tallest card and moved down, and could reach below a shorter one.
- **No PIN pad**, as the maintainer decided: ten or more buttons or chips in a row labeled with a digit
  each are refused, with an error that says why. Labels stay free text otherwise. (After a second look,
  below, ten anywhere in a scene are refused, a calculator's digits with them.)
- **The catalog's icon and name.** A device refused the whole catalog for an icon its font lacked, so a
  catalog signed against a newer font would leave an older device with none. The strict check is now
  `mkcatalog`'s (`Catalog.Publishable`), and a device draws the initials for an icon it lacks. An
  add-on's name with a control character or one that hides or reorders words is refused by `mkcatalog`
  too, and drawn without them by a device.
- **The Spot.** Its dial of add-ons named them by their place in a list asked for again every 2
  seconds, so one starting between the dial and the choice opened the wrong add-on; items are now
  `addon:<id>`. Its volume overlay counted as covering the page, which went out of view and back with
  each turn of the volume; the page now stays in view, dimmed under the volume. A call, whatever its
  phase, now covers the page, as on the Show.
- **Smaller ones.** `scaledPicture` answered no picture and no error for an image larger than its
  header; it is an error now. A new `scene.set` starts the page's lists at their tops (they were kept
  by position and survived a scene with other lists). The capability table names `image.put` and
  `image.drop`. Staticcheck's findings in the branch (raw invisible characters in tests, a uint8 compared
  past 255, the Spot's unused card height) are fixed.

Storage, per day: still nothing. The new state (what the display last said, revisions of patched
blocks, the "not before" list, decode budgets) is in RAM, bounded, and nothing new is logged.

A second look at those fixes found five more, each fixed with a test that fails without it:

- **A page up across a reconnect.** Dropping an add-on's scenes as its last connection closed also
  forgot that the display showed its page; the display, which had said so, said nothing new, so the page
  set after the reconnect took no taps and its add-on was never told it was shown. What the display
  shows now stays (it is the display's to say); only what the add-on was told goes, so it is told again.
- **The PIN pad by count, not by run.** The device's own pad (1 to 9, back, 0, OK) passed, as back ended
  the run at nine, and keycap labels ("1️⃣") were not digits. Now ten single-digit buttons or chips
  anywhere in a scene are refused, a keycap's variation selector and enclosing keycap set aside. A
  calculator's digits are refused with them: the rule is meant to be simple to state and to keep.
- **Format characters by class.** Refusing U+200B to U+200F by range refused the zero-width non-joiner
  Persian needs and the joiner of emoji sequences, and let through U+2060 to U+2064, the soft hyphen,
  U+180E and the tag characters. Words now refuse every format character (Cf), the controls and the
  separators, but take a non-joiner or joiner between two characters that are seen.
- **A card set again shows at once.** After card.clear and a new scene.set, the display held the card
  before it for up to a second (five at night), while the server, rightly, took none of its taps. A new
  scene.set now shows at once, at most once an interval, so setting a card over and over is drawn no
  more than twice as often as patching it.
- **The retry timer.** A timer stopped for a sooner one, but already firing and waiting for the lock,
  cleared the newer one's place, leaving two live. Each timer now has a generation, and only the one
  armed acts.

## Stage 2 as built (more blocks)

The maintainer asked for blocks that let many kinds of add-ons, not Meals alone, take a number or a
choice and show a list of things with their pictures, without digit keys and without anything that
could pass for the device's own questions. [addon-api.md](addon-api.md) says the behavior.

- **`stepper`**: a number from `min` to `max` in steps of `step`, its label and unit beside it, drawn as
  − value unit + with − and + round buttons of a button's size, faint at the ends. Checked strictly:
  finite numbers, at most 1e9 and 2 decimal places, `min` < `max`, the value within, a step above 0, at
  most 1000 steps (so a slider's worth of steps cannot be a list of a million numbers). The servings
  of a recipe without ten digit keys, which the PIN pad rule refuses.
- **`toggle`**: a label and an on and off switch, the accent's fill when on, a tap anywhere on it
  flipping it.
- **One event, `change`** `{id, on, value}`, for both: a number for a stepper (held to its range and
  places by the daemon, whatever the display sent), a bool for a toggle. One event rather than a value
  in `touch`, as `touch` means "this was pressed" and the add-on decides what follows, where `change`
  means "the owner set this to that" and the device has already shown it. It counts as a person asking,
  as every tap on an add-on's block does; a patch after it does not.
- **Shown at once.** The device shows the tap's number or state before the add-on answers, kept only
  while the add-on's scene still says what it said before the tap (and is the same `scene.set`): the
  add-on's patch, to agree or to set it otherwise, takes over, and a new scene drops it. Taps on − and +
  pass the same revision check as every tap, so a tap off a drawing older than a patch of the stepper is
  not sent.
- **`selected` chips are the add-on's.** The field was there; it is now documented as the add-on's to
  set (a tap sends `touch`, the add-on patches the group), drawn as the theme's picked chip, so no two
  chips can be an accept and decline pair.
- **A list row's picture or icon**: `name` or `url` (an image's rules and budget, counted among the
  page's images) or `icon` (an unknown one draws nothing) on a `row` that is a list's item, a square of a
  button's size at its start. Only there: a picture or an icon on a row anywhere else is refused, so it
  cannot be made into a mark beside a button.
- **Not on the night card**, as both are pressable, and neither counts toward the PIN pad rule, which
  counts single-digit buttons and chips only.
- **The fake daemon** draws them, and `change ID VALUE [page|card]` taps one.

Storage: nothing. What the screen shows ahead of the add-on is in RAM, one entry for each block tapped,
dropped as the add-on's scene moves on.

## Stage 2 as built (what does not fit)

Rendering a test add-on with the fake daemon found two faults in the layout:

- **A card's chip cut in half.** A card of words, a timer's bar and a row of chips held more than a card's
  third of a Show 8, and the chips were drawn cut at its foot.
- **A column drawn over the blocks below it.** In a row of weighted columns, a column of a picture, a
  bar, a toggle and a stepper was laid out at its full height in less room, and drawn over the status line
  and the Back button below it. The docs said it was cut; only the scene's outer edge was.

Now every block is laid out in the room its column, row or card gives it. Where there is too little, the
column's gaps narrow first and its pictures shrink (to a third at the least); a block that still does not
fit whole is left out: not drawn, and taking no finger. A picture, and a card's ground, are cut cleanly at
the room's edge instead, as they can be; a list keeps its room and scrolls, so a list's last row is cut by
the list's view and its faded edge, as before. A card is as tall as what it keeps.

Leaving out rather than scrolling a column: a column that scrolls inside a page that does not, beside a
list that does, is two scrolls a finger has to tell apart, and a list is already the way to more than
fits. Leaving out rather than refusing the scene: what fits depends on the screen (a Show 5, a Show 8, a
Spot) and on the owner's text size, which an add-on cannot know when it sets a scene; the fake daemon's
PNGs at each size show an author what is left out. The Show 5 cards' bars moved up a few pixels, as a
column's gaps now narrow where it is short of room; goldens of both cases are added on each screen.

One thing seen and left for later, and done since (below): by day the clock did not move up for the
card, as it does for the Next up card, so a card shorter than the clock's date line cut across the date.

After a look at it, two changes:

- **A page's column scrolls; only the card leaves out.** On a page a control the person needs (a
  stepper, a toggle, a button) vanishing on a Show 5 or a Spot is worse than a scroll. So a page's column
  that still has more than its room, after its gaps narrow and its pictures shrink, scrolls as a list
  does: the same swipe, the same thumb and faded edges, its blocks cut at its edges, taps only on what
  is seen, its offset the daemon's and kept with the lists'. A column that holds a list gives the list
  the room left and does not scroll itself, so there is never a scroll in a scroll. The card, a glance,
  still leaves out what does not fit whole. Drawing a block's parts (a timer's time, a stepper's
  number, a toggle's switch) now moves them with the block, as a list or a column scrolls it: in a list
  they had stayed where the block was laid out.
- **The clock makes room for the card.** By day the clock, its date and its timers' line move up clear
  of an add-on's card, the clock smaller where it must be, as they do for the Next up card, on the Show
  and on the Spot's classic face, whose weather, timer and missed-call lines wait under the card. The
  card goldens on every screen moved for it.

A look at those goldens found three more, done:

- **No slivers at a scroll's edges.** A block scrolled mostly out of a column's view left a few pixels
  of its words above the fade. In a list or a scrolling column, words and controls are now drawn, and
  take a finger, only when wholly in view; pictures are cut cleanly, while a third of one is seen. The
  lists' own edges are the cleaner for it.
- **A thumb gutter.** A scrolling column's thumb was drawn over a toggle at its right edge. Its blocks
  now keep clear of a gutter for the thumb, so neither the thumb nor a finger meant for it lands on one;
  on the Spot a column inside the circle has a straight thumb at its own edge, the circle's arc being the
  list's. A stepper narrower than − number + shrinks its buttons (to two thirds) rather than overlap
  them, and leaves out a label it has no room for rather than drawing a lone "…".
- **Every clock style makes room for the card.** The Show's styles draw into a box that now ends above
  the card, as for Next up; on a Show 5 the Agenda, the Sun, the Dashboard and the Analog had lines past
  their box, which they now leave out where it is short (the Analog leaving the weather to the weather
  corner, its dial and words smaller); a corner style at the foot is drawn above the card as at the
  center. On the Spot every face but the classic one is laid out for the whole circle, with no room to
  give, so it is drawn whole and smaller above the card, put down where it is not the face's ground so a
  photo behind shows through. A test draws each style on the Show 5, the Show 8 and the Spot with the
  card left out and holds the card's room to the ground; goldens of each are added.

A device test (a Show 8, the Ember theme, Comic Neue) found three more, done:

- **A toggle stood beside the next block.** In a row of a toggle and a stepper with a share each, the
  toggle's switch was drawn at the end of its half, right beside the stepper's label, where it read as
  the stepper's. A toggle or a stepper beside others in a row now keeps to its own width from the start
  of its share, its switch or its − number + by its label.
- **A sliver of a row's icon.** The rule that words show only whole did not cover a list row's icon or
  picture, so the edge of the list showed a piece of an apple. A list's item is now shown all together or
  not at all, its words, its picture and its icon (a block taller than the view, never whole in it, is cut
  by the view instead), and its tap follows what is shown.
- **The microphone pill over the name.** The device's pill across the top of the screen covered the
  add-on's name, which the name bar is there to show. Over a page it now sits in the name bar beside the
  way out, and the name keeps clear of it.

The demo's page is a golden in Comic Neue and Ember on the Show 5 and the Show 8, with the microphone
off; the page and the card were drawn in every font on offer and looked at.

A device test of the Sun style on a Show 8 (Comic Neue, the footer busy, no timer) found its weather
and daylight line under the card's top edge: the style's own rule let the line run 20 pixels past its
box. Over a card, every style's lines now fit above it, descenders and all, or are left out
(lineFits). The test of every style with a card now runs every font on offer, with and without a timer's
line, and with the footer busy and the Call button up; it failed for the Sun and the Agenda before.

The page going with the add-on's last connection is as decided: the display puts it away, and it does
not come back on its own when the add-on connects again; the docs now say so.

## Stage 3 as built (voice)

The voice half of stage 3: the `voice` events, and the words with them behind a capability of their own.
[addon-api.md](addon-api.md#stage-3-the-voice) says what was built. Where it differs from the plan, and
why:

- **Two capabilities, `voice.events` and `voice.transcripts`**, not one `voice.events` with transcripts
  "if asked". The plan and the decisions want transcripts behind a separate bold line; a line is a
  capability, pinned by the catalog and the consent hash and checked by the daemon, so the words are one
  of their own. An update that adds them asks for the box again, as any new capability does, and the
  update's card says their line whole (the part after its colon is the warning). `voice.transcripts` is
  refused without `voice.events`: the words ride on the voice events.
- **The lines.** `voice.events`: "Knows when somebody talks to this device (listening, thinking,
  answering), never what is said." `voice.transcripts`, in bold: "Gets the words of everything said to
  this device, and its answers, as text: what anyone near it says to it reaches this add-on's code." The
  plan's "Knows when you talk to the device (and, if asked, what you said)" became two lines, and the
  second says plainly where the words go, as the plan asks.
- **`voice1` and `"api": 1`.** As with `screen1`, the voice adds an op and an event and changes none, so
  the level stays 1 and a version with either capability requires `voice1` beside `api1`; a device before
  stage 3 skips it. The Dot may have it: it has a voice and no screen, and nothing here draws.
- **What the phases are.** The device's own `voice.Changed`, the state the screen's cue and words are
  drawn from, so an add-on is told exactly what the screen shows: a question Home Assistant asks is
  `replying` while it is said, and a turn woken by mistake goes from `listening` straight to `idle`.
- **The words follow Send voice text.** The plan gives an add-on the words "as `esphome.techo5_voice`
  gives Home Assistant"; with the device's Send voice text switch off, Home Assistant gets none, so no
  add-on does either, transcripts or not. The phases still go. Its card says it gets none then.
- **`voice.status`**, not in the plan: an add-on that connects (or reconnects) in the middle of a turn
  would otherwise not know until the next phase. It answers the phase only, never words, with or without
  transcripts, so the words reach an add-on only as they happen.
- **`idle` carries no words**, and an add-on with transcripts is told again when new words come within a
  phase (realtime voice can hear more than once in a turn); one without them is told phases only.
- **No rate limit of its own.** The events are the device's, not the add-on's requests: there are as
  many as there are turns, and an add-on cannot make more. The device's voice never waits for an add-on:
  it hands each state to a queue and goes on; one goroutine of the server's, there only while there is
  something to send, sends them in order to each connection that said hello. Two states in a row of the
  same phase are one (the latest words), and past 32 waiting the oldest go, as each says the turn so far.
  An add-on that stops reading is disconnected by the existing 128-message rule.
- **Where it shows that an add-on hears the words.** The plan says the card shows it. While an add-on
  granted transcripts is connected, its card on the setup page says so in bold: "Connected, and getting
  the words said to this device.", or "Connected; it gets no words while Send voice text is off." The
  card is where the owner manages the add-on (its state, its log, its limits, Remove), so the line stands
  beside what can be done about it, and nothing new is drawn on the device's screen, which a household
  looks at all day: a mark on the clock would be one more thing on every screen and every golden, for
  something the owner agreed to with a bold line. Left open: whether the screen should show it too (the
  microphone pill, or the Add-ons tab's row for an add-on that also has a page); `Host.Transcribing` is
  there for it.
- **The lines are translated**, in every screen language's catalog (`lib/locale`), with the card's two
  lines; the setup page, which is in English throughout, shows the English. The other consent lines are
  still only in the setup page's code, in English.

Storage, per day: nothing. The voice's queue and what was last sent are in RAM, a few hundred bytes;
nothing of the voice is logged at any level or written, and nothing is kept per add-on.
## Stage 3 as built (Home Assistant)

This is the Home Assistant half of stage 3: `ha.read` and `ha.call`, under `voice1`. Voice events are
the other half. [addon-api.md](addon-api.md) says what was built. It differs from the plan in these
ways, each for the reason given:

- **Entity ids, not whole domains.** `ha_read` lists entity ids, or one attribute of an entity as
  `entity:attribute`, at most 32. The plan let an add-on name a whole domain. The device follows Home
  Assistant over its ESPHome link (`hastate`), and that link subscribes one entity at a time, with no
  wildcard. Following a domain would take the Home Assistant token and its WebSocket API, which the
  plan keeps from add-ons. It would also hand an add-on every entity of a kind that the owner never saw
  named, such as every lock or every `device_tracker`. If domains are wanted later, the owner could pick
  entities in a setting of the add-on's (the `entity` setting type), which would also be a grant.
- **Three attributes are never read.** `access_token`, `entity_picture` and `entity_picture_local` carry a token that Home
  Assistant gives a camera's, an image's or a media player's picture. With it an add-on could fetch what
  Home Assistant guards. The catalog and the manifest both refuse them.
- **A call acts only on entities the add-on reads.** `ha.call` takes `action`, `entity_id` and `data`.
  Every entity id must be one the add-on lists in `ha_read`. The data may not hold `entity_id`,
  `device_id`, `area_id`, `floor_id`, `label_id`, `target`, `entities`, `group_members`, another
  action's own name for a target (a key ending in `_entity_id`, `_player` and the like), or any value
  shaped as an entity id the add-on does not read. Without this,
  a listed `light.turn_on` would act on every light in the house, which is a wildcard by another name.
  An action that takes no target, such as a script or a notification, is called without one. Data values
  are text, numbers or true/false, sent as text. They are never templates: the device sends only
  `data`, which Home Assistant does not render.
- **Some actions can never be listed.** The decisions ruled out "nothing touching users, auth or the
  device's own settings". The list in `pkg/addonapi/ha.go` spells that out. No add-on may call the
  actions of these domains: `homeassistant` (its `turn_on` reaches every domain, and it can restart Home
  Assistant), `hassio`, `backup`, `recorder`, `logger`, `system_log`, `auth`, `person`, `cloud`,
  `shell_command`, `python_script`, `pyscript`, `command_line`, `downloader`, `file`, `mqtt`, `zha`,
  `zwave_js`, `knx`, `modbus`, `matter`, `esphome`, `update`, `conversation`, `assist_satellite`,
  `assist_pipeline` and `intent_script`. The `esphome` domain holds this device's actions too, including
  its add-ons' own commands, which an add-on may not run itself. Eight single actions are refused too,
  because they set entities named in their data or write a file on Home Assistant's host:
  `scene.apply`, `scene.create`, `scene.delete`, `group.set`, `group.remove`, `camera.snapshot`,
  `camera.record` and `media_player.join`. The catalog refuses a listing that names one. The daemon
  checks again on every call.
- **"Does Home Assistant let the device perform actions?" is asked through the call itself.** Home
  Assistant tells a device nothing about the option. A call it refuses is a line in its own log and a
  repair, and the device hears nothing back. So every add-on call carries a call id, which asks Home
  Assistant to answer whether it ran (Home Assistant 2025.10 and later). Home Assistant answers only a
  device it lets perform actions. If a call gets no answer within 5 seconds, on a connection where Home
  Assistant has never answered one, the device takes it that the option is off. The add-on is told so
  in words that name the option (`unavailable`). For the next minute its calls are refused without
  being sent, so Home Assistant is not handed a repair for each one. A new connection tries again at
  once, and turning the option on reloads the device's entry, which reconnects. A Home Assistant older
  than 2025.10 never answers, so add-on calls are refused there. That is the safe way to be wrong.
- **Home Assistant's answer is passed on, and its data is not.** A call that Home Assistant ran is
  `ok`. One it refused (an unknown action, a bad value) is `bad_request` with Home Assistant's own
  words, at most 200 characters on one line. The device never asks for an action's response data
  (`wants_response`), so nothing more of Home Assistant reaches the add-on through a call.
- **Limits.** `ha.call` is allowed 5 at once, then one a second (`rate_limited`, which counts toward
  the disconnect for abuse). At most 4 calls of an add-on wait for Home Assistant at once (`busy`), and
  each waits at most 5 seconds. A call whose connection closes is let go. `ha.state` is sent at most 5
  times a second for each entity or attribute. A faster one's changes are gathered and the latest is
  sent. A value longer than 4 KB (a long list in an attribute) is cut on a character's boundary and
  marked `cut`.
- **Following starts on a reconnect, as planned.** What the installed add-ons read is handed to
  `hastate` while the entity list is read, which happens before Home Assistant connects. An install,
  a removal, and an update that changes `ha_read` each ask for the reconnect that already brings an
  add-on's entities.
- **What is granted is the overlap.** An add-on reads and calls only what its manifest lists and the
  owner agreed to, as with capabilities. An update that adds an entity or an action asks for the box
  again, and the consent digest covers both lists.
- **The consent lines are in bold and in English.** "Reads these from Home Assistant, as they change:
  *list*." and "Asks Home Assistant to run these actions, on the entities it reads and no others:
  *list*." They are bold as root is, since both reach past the add-on's own entities. The plan's
  Languages section says consent lines are localized. As built, every consent line is on the setup page,
  which is English throughout. None of the earlier lines is in the screen's catalogs
  (`internal/lib/locale`), so these two were not added there either. Translating the setup page is a
  separate job.
- **Nothing is logged per call or per state.** The device's own action path logs each call it sends.
  An add-on's call is marked quiet, so it is logged at Debug only. The not-connected line is skipped for
  it as well. Refusals go through the server's once-a-minute rule, as every other op's do.

Security: nothing of the link is handed over. The add-on talks to the daemon, the daemon talks to Home
Assistant, and only values and answers pass between them. The device's Home Assistant token, when it has one, the
ESPHome key and the link itself never reach an add-on. One thing to keep in mind: what is readable is
whatever the owner agreed to. A `person`, `device_tracker` or `camera` entity's state (home or away, a
zone) is readable once listed. The consent line names it, in bold, and the catalog's reviewer sees it.
Locks and alarms can be called once listed too (`lock.unlock`). The consent line names the action and
the entity, so the owner sees the front door before agreeing to it.

Storage, per day: nothing. States and calls live in RAM. Nothing is written per state or per call, and
nothing is logged above Debug for either.

## Hold the screen (`hold1`)

Built for #824 so owners can write their own kids'-lock, kiosk or "security system armed" add-ons driven
from Home Assistant without adding a device setting:

- **Catalog level and capability.** `requires: ["api1", "screen1", "hold1"]`, capability `screen.hold`
  beside `screen` and at least one command or `switch` entity (not available on the Dots or on the
  Skylight Calendar 15, whose volume buttons share one ADC line and are never reported held
  together). Bold consent line: "Holds the screen on its page when Home Assistant asks, with touches
  going only to its page and swipes nowhere; hold both volume buttons for 5 seconds or use this page
  to end it."
- **Gate.** `screen.hold` succeeds only within 5 seconds of Home Assistant calling one of the add-on's
  commands (`command`) or toggling one of its `switch` entities (`entity.command`), sharing the
  `screen.open` rate limit. Screen taps (`Asked`), non-switch entities, timers and startup cannot start
  a hold. `screen.release` and `screen.close` are always allowed.
- **On the screen.** The daemon keeps its name bar (mark and name) without the `×` close button (or the
  Spot's bottom button), ignores swipes and the Spot's long-press ring menu, suppresses non-critical
  pages and overlays, and yields only to calls, alarm and timer rings, setup let-in, network sign-in,
  critical notifications and voice turns before returning straight to the held page.
- **Owner escape hatches.** Holding **Volume Up and Volume Down together for 5 seconds** (which works on
  every supported screen board, including the ThinkSmart View with Volume Up on `gpio-keys`, Volume Down
  on `pm8941_resin`, and a mute slide switch, without tripping Amazon's hardware mute latch) or pressing
  **Release the screen** on the setup page clears the hold and closes the page.
- **Storage, per day: nothing.** Hold state lives in RAM only and clears on disconnect, stop or removal.

## Turn styles from add-ons (`turn1`)

**Status:** built and shipped in v1.6.63; where the build differs from this plan is in the two "as built"
sections below, and the reference is [addon-api.md](addon-api.md#turn-styles-turn1). The plan was
written on 2026-12-03. Chosen over live frames: an add-on
hands the daemon pictures once, and the daemon plays them, so no add-on code runs during a voice turn.

**Why.** New turn screen looks are asked for again and again (#52 orb, #251 "Siri", #264 face, #756 ring,
#854 faces); each one built in is a setting choice, golden screens and drawing code kept forever. A
pack lets anyone ship a look as an add-on, and the core list stops growing.

**Catalog level and capability.** `requires: ["api1", "screen1", "turn1"]`, capability `turn.style`.
Consent line (not bold: it sees nothing of what is said): "Adds a look to the Turn screen choices." It
may sit beside `voice.events` but needs nothing else. The screen part runs on the Shows and the Spot,
the ring part (below) on the Dot builds; not the Panel app (no add-ons).

**What the add-on sends.** One `turn.pack` call per connection (resent after a reconnect, as scenes are):
- `name` (at most 24 characters, the add-on's own name by default), shown in the Turn screen select.
- `place`: `above` (over the words, as Orb and HAL 9000), `beside` (left of the words, as Face), or
  `whole` (the Spot's circle). The daemon fits the frames into that room on each screen and keeps the
  words, captions, failed line and night dimming exactly as the built-in styles do.
- `phases`: for each of `waking`, `listening`, `thinking`, `replying`, `done`, `failed`, a list of
  frames (image names put with `image.put`), a frame rate (1 to 30) and `loop` or `once`. Missing
  phases borrow the nearest (`waking` from `listening`, `done` from `replying`, `failed` from `done`).
- Optional `voice`: for `listening` and `replying`, frames picked by loudness (2 to 8 steps, quiet to
  loud) instead of by time, laid over the phase's frames. This is the moving mouth or pulsing orb.
- Optional `night` frames for each phase; without them the daemon dims the day frames as it does now.

**Limits.** Frames are PNG or WebP, at most 600×600 and 256 KB each, 120 frames and 12 MB decoded per
pack, one pack per add-on. Decoded once when the pack arrives, never per frame. A pack past a limit is
`too_large`, and nothing of it is used.

**The select.** A received pack adds one choice to Turn screen: the pack's name. Choosing it saves
`addon:<id>` as the turn style. When the pack is not there (the add-on stopped, crashed, updated or was
removed), the turn screen draws Classic and the saved choice stays, so the look comes back when the
add-on does. Removing the add-on clears the choice back to Classic. No new device setting.

**Drawing.** The daemon plays the frames from memory at the screen's own pace, scaled once per screen
size, with the same frame budget as the Face style; the Show 5's fbdev path is the test case. The add-on
is not called during a turn and cannot change the pack mid-turn (a new `turn.pack` takes effect at the
next turn).

**The light ring (second part, same stage).** A pack may also carry `ring`: for each of `waking`,
`listening`, `thinking`, `replying`, `done`, `failed`, frames of 24 colors around the circle (clockwise
from the top), a frame rate and `loop` or `once`, with optional loudness frames as on the screen. The
daemon stretches the 24 points to the unit's own LEDs (Dot 2, Dot 3, Dot 5, Echo 2nd gen, Echo Input),
so an author never needs to know which ring it is. Limits: 240 ring frames per pack.
- **Only the turn.** A pack replaces the turn's animations and nothing else. Mute, timers and alarms,
  setup, errors, updates and the "can't reach Home Assistant" signal stay TECHO5's own and always win
  over a pack, at the same priorities as now, so a pack can never hide that the microphones are off.
  Night brightness and the ring light entity's brightness still scale a pack's colors.
- **The select.** On a device with a ring and no screen, a pack with `ring` adds a "Light ring" select
  (Classic plus each pack's name). It exists only while such an add-on is installed and goes with it,
  so it is the add-on's, not a new device setting. A Show or Spot ignores `ring`; a Dot ignores the
  screen frames, so one add-on can serve both.
- Built after the screen part; ships in the same release if ready, otherwise the next.

**Storage, per day: nothing.** The pack lives in RAM and goes with the connection; the only write is
the saved choice when the owner changes it.

**Testing.** Pack checks and limits in `pkg/addonapi`; the fake daemon draws a pack's phases to PNGs;
golden screens for a sample pack on Show 5, Show 8, Skylight and Spot; ring frames checked against each
ring's LED count in tests and on a Dot 3 by eye, with mute and a timer ring shown over a pack; a frame-time check on the Show 5
next to the Face style. A sample pack add-on (`techo5-turn-sample`, a simple orb) in the catalog, so
authors have one to copy.

## Turn styles as built (screen part)

Built on `feat-addon-turn1` (2026-12-03); the reference is [Turn styles](addon-api.md#turn-styles-turn1).
Where it differs from the plan above:

- **Frames have their own op and budget.** `turn.frame` puts a frame into the add-on's turn store, 12 MB
  and 120 frames, apart from `image.put`'s 8 MB for scenes: at four bytes a pixel the scene budget would
  hold about 20 frames of a useful size. `turn.frame`, like `image.put`, may pass the 64 KB message
  limit. So `turn.style` needs neither `screen` nor `screen1`, only `turn1`.
- **No `name` in the pack.** The choice is the add-on's catalog name, known from the install, so the
  select's options are there before the add-on connects and stay while it restarts. A name a built-in
  style has gets " (add-on)" after it.
- **No `waking` phase.** The screen has no phase between the wake word and listening; a pack that wants
  an opening plays `listening` once (`once`) or starts its loop with it. `done` is the answer lingering,
  `failed` the lingering of a turn that failed.
- **`loud` frames** are drawn over the phase's frame by time, and a phase may have only them.
- **Decoding** is once per pack, off the draw path; frames are scaled to fit a square of the room's
  shorter side, rounded down to 24 pixels so a band that moves a little with the words reuses them,
  kept up to 24 MB. A turn in a pack's look is drawn as often as its fastest phase plays (at least ten a
  second with `loud`), never faster than the bars.
- **Device check (2026-12-03):** on a Show 8 2nd gen the sample look (Pulse) was chosen
  from Home Assistant and played smoothly (the owner watched three turns). Benchmarked on its CPU,
  32-bit: a Pulse frame 4.9 ms at the Show 5's size and 13.8 ms at the Show 8's, the Face style 18.1 and
  27.9 ms.
- **Golden screens** added (a look above and beside the words, Show 5 and Show 8). A Show 5 check was skipped (2026-12-03, owner): no Show 5 here runs the public build; the benchmark above stands in for it.

## Turn styles as built (ring part)

- **Into the existing lists, not a new select.** Every device with a ring already has, per wake word, a
  Wake word effect, a Thinking effect and a Replying effect. A ring look is offered on those three by
  the add-on's name ("(add-on)" after a name a built-in effect has: the built-in default is Pulse) and
  stored as `addon:<id>`; chosen as the wake effect with the others on Default, it plays all three
  phases. No new setting. The plan's separate "Light ring" select would have been a second control for
  the same thing.
- **12 segments, not 24:** the rings are 12 segments on every model (led.Segments).
- **Listening, thinking, replying only:** a turn's ring claim ends with the turn, so there is no done or
  failed on the ring; failures keep their own effect (PriorityTrouble), over a look.
- **No loudness frames on the ring yet;** frames by time only.
- **Kept across restarts:** the settings are restored before the add-ons are loaded, and a stored
  effect the device does not know is corrected to None. A stored look is kept, and while its add-on is
  not running a turn shows Pulse. When the looks come, the lists are offered again and Home Assistant
  reconnects at the next idle moment to read them.
- **On a Dot,** `turn.frame` is checked and let go (no screen to draw it), so the same add-on serves
  every device.
- **Device check (2026-12-03):** on a Dot 3 (dot-v1.0.89 + this branch), Home Assistant
  listed "Pulse (add-on)" after the add-on connected; chosen as the wake effect it played blue
  listening, violet thinking and green replying over three turns ("ring looked good").

## Weather for add-ons (`weather1`)

Issue #973: a home face such as Daytimer should not need Home Assistant, or a weather account of its own,
to show the forecast the device already has. `weather1` adds the read-only capability `weather.read`
(an ordinary consent line), the op `weather.get` and the `weather` event: the weather now, today's high and
low, and the next 3 hours, with units and when it was fetched. It reads what home already keeps, from Home
Assistant's weather entity or, with no Home Assistant, the device's own forecast, and fetches nothing
more. The device's location and the provider's details are never given. Shipped in the next release; see
`addon-api.md`, "Weather (`weather1`)".

## Sounds you upload (`upload1`)

Issue #962: a Thinking Sounds add-on should play the owner's own sounds, not only the ones its release
pinned. `upload1` adds the capability `sound.upload` (an ordinary consent line, only beside `sound`): the
add-on's card on the setup page gets Upload and Delete for WAV files, checked as pinned sounds are, at
most 32 and 4 MB for each add-on, kept in a root-owned folder beside its state (`<id>/uploads`), through
its updates, and removed with it. The add-on lists them with `uploads.list` and the `uploads` event and
plays one with `sound.play`'s `upload`. Storage is written only at upload and delete. Custom animations
are not part of this stage. See `addon-api.md`, "Sounds you upload (`upload1`)".

## Calendar for add-ons (`calendar1`)

A home face or utility add-on can show upcoming events from the calendars the device already shows,
without needing Home Assistant or its own calendar account. `calendar1` adds the read-only capability
`calendar.read` (an ordinary consent line), the op `calendar.get` and the `calendar` event: up to 50
events not yet over that start within the next 14 days, carrying only each event's title and start/end
times. Hidden calendars are left out, and nothing is given about which calendar an event is on, its
description, location, feed address or color. See `addon-api.md`, "Calendar (`calendar1`)".

## Now playing for add-ons (`nowplaying1`)

Issue #1056: what an `audio.play` add-on plays should be shown and controlled the way the device's own
sources are. `nowplaying1` adds the capability `nowplaying` (a consent line of its own, only beside
`audio.play`), the op `nowplaying.set` (title, artist, album, source name, position and a cover, as an
https URL or the picture itself) and the `transport` event, answered with `transport.reply`. The device
keeps the last set and shows it while the add-on's audio is the one heard, or is paused; the add-on then
counts as the playing source, as a receiver does. A pause or a stop silences the add-on's audio at once
and asks the add-on; a pause it refuses ends the track, as for Spotify Connect. See `addon-api.md`,
`nowplaying.set` and `transport`.
