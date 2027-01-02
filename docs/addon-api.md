# The add-on API

An add-on installed from TECHO5's catalog can talk to the device it runs on: answer commands from Home
Assistant and voice, say words, play short sounds, set timers that ring on the device, keep the screen
on, have settings of its own on the setup page, add entities to Home Assistant, and play a video or
audio. This is level 1 of the API (`api1`). Stage 2 (`screen1`) adds a page of the add-on's own and a
card over the clock, drawn by the daemon from a scene the add-on sends: see
[Stage 2: the screen](#stage-2-the-screen). Stage 3 (`voice1`) tells an add-on when somebody talks to
the device, and, only with a capability of its own, what was said (see
[Stage 3: the voice](#stage-3-the-voice)); and it lets an add-on read the Home Assistant entities it
lists and ask Home Assistant to run the actions it lists, through the device (see
[Stage 3: Home Assistant](#stage-3-home-assistant)). Stage 4 (`device1`) tells it more about the
device, read only: how each turn went, near misses of the wake word, button presses, the device's
state, its alarms and timers, its clock and units, and that it is about to be stopped (see
[Stage 4: the device](#stage-4-the-device-device1)). The plan it was built from is in
[addon-api-plan.md](addon-api-plan.md); later levels have plans of their own:
[face1-plan.md](face1-plan.md) (`face1`, `radio1`), [libraries-plan.md](libraries-plan.md)
(`library1`), [mic1-plan.md](mic1-plan.md) (`mic1`) and [addon-wake-plan.md](addon-wake-plan.md)
(`wake1`). An add-on can also answer a wake word itself, with live voice: see
[Live voice](#live-voice-talk1) (`talk1`).

Everything here is checked by the daemon on every request. An add-on gets only the capabilities its
catalog entry lists, which the owner saw on the consent screen before ticking the box.

For Go there is a client in [`echod/pkg/addonapi`](../echod/pkg/addonapi), and a fake daemon to test
against without a device, [`echod/cmd/techo5-addon-fake`](../echod/cmd/techo5-addon-fake), which runs
the device's own server code.

## Declaring it

`addon.json` says the API level and the capabilities it uses, and declares its commands, settings and
entities:

```json
{
  "id": "meals",
  "version": "0.1.0",
  "command": ["meals"],
  "ports": [],
  "root": false,
  "memory_mb": 20,
  "api": 1,
  "capabilities": ["commands", "speak", "timers", "settings", "entities"],
  "commands": [
    {"name": "next"},
    {"name": "step", "args": {"to": {"type": "string", "max": 16, "required": true}}}
  ],
  "settings": {
    "fields": [
      {"key": "address", "label": "Mealie address", "type": "string", "max": 200},
      {"key": "token", "label": "API token", "type": "secret"}
    ],
    "test": true
  },
  "entities": [
    {"domain": "sensor", "id": "step", "name": "Step", "text": true}
  ]
}
```

The catalog entry repeats the level, the capabilities, the commands' names and the entities, and
requires `api1`:

```json
{"version": "0.1.0", "requires": ["api1"], "api": 1,
 "capabilities": ["commands", "speak", "timers", "settings", "entities"],
 "commands": ["next", "step"], "entities": ["sensor.step"], "...": "the rest as for any version"}
```

A device that does not speak `api1` skips the version rather than refusing the catalog. A manifest that
differs from its entry in any of these is refused at install. An update that adds a capability, a
command or an entity asks for the box again. `mkcatalog -manifest addon.json` checks a manifest as a
device would.

An add-on that runs as root cannot use the API: the daemon refuses root on the socket, so a root shell
can't pose as an add-on. The catalog refuses a listing that asks for both.

### Scratch memory (`tmp_mb`)

An unprivileged add-on (`"root": false`) that needs memory-only scratch space larger than or separate
from the shared `/tmp` (for example browser caches, unpacked archives or shader caches that should
never touch eMMC) may set `"tmp_mb"` (`1` to `256`) in both `addon.json` and its catalog entry (which
must include `"tmp1"` in `requires`). While the add-on runs, the daemon mounts a dedicated `tmpfs`
(`mode=0700,nosuid,nodev,noexec`, owned by the add-on's user and capped at `tmp_mb` MB) at
`/run/techo5-addons/<id>/tmp`, passes that path in `TECHO5_ADDON_TMP`, counts `memory_mb + tmp_mb`
against available RAM (and caps simultaneous scratch mounts across running add-ons to a third of
device RAM), and unmounts and empties the folder whenever the add-on stops.

### Capabilities

Each is one line on the consent screen, word for word:

| Capability | On the consent screen | Ops |
| --- | --- | --- |
| `commands` | Adds commands Home Assistant and voice can call: *next, step*. | `command.reply` |
| `assistant` | **Lets this device's voice assistant run these commands by itself, and gives their answers to the AI service it uses: *look*.** Under it, also in bold: **What it sends out, in its author's words: *your `sends`*** | none: its calls are `command` events (requires `assistant1`; only beside `commands`; Shows, Spot and Dots) |
| `events` | Sends events of its own to Home Assistant. | `event.fire` |
| `speak` | Says words on this device. | `speak`, `speak.cancel` |
| `sound` | Plays short sounds on this device. | `sound.play` |
| `sound.upload` | Plays sounds you upload for it on this page. | `uploads.list`; the `uploads` event; `sound.play`'s `upload` (requires `upload1`; only beside `sound`; Shows, Spot and Dots) |
| `sound.tone` | Changes the tone of everything this device plays, with up to 5 filters, within 6 dB. | `tone.set`, `tone.clear` (requires `sound1`; Shows, Spot and Dots) |
| `volume.set` | Changes the volume of this device and mutes or unmutes its speaker. | `volume.set` (requires `volume1`) |
| `weather.read` | Reads this device's weather and forecast: now, today's high and low, and the next few hours. | `weather.get`; the `weather` event (requires `weather1`) |
| `calendar.read` | Reads the calendars this device shows: the titles and times of events now and in the next two weeks. | `calendar.get`; the `calendar` event (requires `calendar1`) |
| `timers` | Sets timers that ring on this device (silent in quiet hours). | `timer.start`, `timer.cancel`, `timer.list` |
| `keepawake` | Keeps the screen on while you use it. | `awake.hold`, `awake.renew`, `awake.release` |
| `settings` | Has settings of its own on this page. | `settings.get`, `settings.reply` |
| `entities` | Adds entities to Home Assistant: *sensor.step*. | `entity.set` |
| `media` | Plays video and audio from the network on this device. | `media.play`, `media.pause`, `media.resume`, `media.stop`, `media.status` |
| `radio.control` | Sees this device's radio stations and plays them on its radio. | `radio.list`, `radio.play`, `radio.stop`, `radio.status`; the `radio.state` event (requires `radio1`; the Shows and the Spot; refused on the Dots) |
| `audio.play` | Plays its own audio on this device's speaker, whenever it runs, and is told when the device needs the speaker (a call, a voice request, an alarm). | `audio.state` events; `audio.sock`, beside the socket in `TECHO5_ADDON_API`, takes what `panel`'s does (S16_LE, 48000 Hz, stereo) for as long as the add-on runs, on every device, the Dots too. The PCM is not checked: anything but S16_LE, 48000 Hz, stereo plays as noise at the user's volume. Connect to play, close when quiet; after 3 s with nothing sent the speaker is given back to what was playing, and the next audio takes it again, with the connection left open. While `audio.state` says the stream is held, it keeps its place however long it is quiet. Quiet hours do not silence it: as for music, the night volume (none unless one is set) turns the device down once as they start and holds what a phone's or a room's volume slider may raise it to afterwards; the device's own buttons still go higher. Not with `panel` (requires `audio1`). |
| `nowplaying` | Shows what it plays on this device and gets the play, pause and skip buttons pressed for it. | `nowplaying.set`, `transport.reply`; the `transport` event (requires `nowplaying1`; only beside `audio.play`) |
| `screen` | Shows a page of its own under the Add-ons tab, and a small card over the clock, which may stay over the night clock, dimmed. | `scene.set`, `scene.patch`, `screen.open`, `screen.close`, `card.clear`, `image.put`, `image.drop` (stage 2, requires `screen1`) |
| `screen.full` | Can show its page on the whole screen, without the name bar; the × in its corner and a swipe down from the top always leave it. | none: its page is drawn on the whole screen (requires `screen1` and `page1`; only beside `screen`, never with `screen.hold`; not on the Dots) |
| `screen.face` | Can be chosen as the home screen, shown instead of the clock when nothing else is on the screen. | `face.status`; the `face.state` event (requires `screen1` and `face1`; only beside `screen`, never with `screen.hold` or `panel`; the Shows and the Spot; refused on the Dots) |
| `screen.standin` | Can show its page in place of TECHO5's forecast page, if you choose it. | the `page.show` and `page.hide` events; `screen.open` in answer to `page.show` (requires `screen1` and `standin1`; only beside `screen`, with `"stands_in"`; the Shows and the Spot; refused on the Dots) |
| `screen.hold` | **Holds the screen on its page when Home Assistant asks, with touches going only to its page and swipes nowhere; hold both volume buttons for 5 seconds or use this page to end it.** | `screen.hold`, `screen.release` (requires `screen1` and `hold1`; only beside `screen` and a command or `switch` entity; not on the Dots or the Skylight Calendar 15) |
| `panel` | **Takes the whole screen to run its own display, receiving touches and playing audio through this device; swipe down from the top edge, hold both volume buttons for 5 seconds, or use this page to leave it.** | `panel.take`, `panel.release`; `panel.state`, `panel.touch`, `panel.key`, `panel.input` events, `audio.sock`, and `seat.sock` on DRM leases (requires `screen1` and `panel1`; only beside `screen`; not on the Dots) |
| `video.stream` | Streams video from its panel through this device's hardware video decoder. | `video.stream.open`, `video.stream.control`, `video.stream.close`; `video.stream.state` events and `video.sock` (requires `screen1`, `panel1` and `videostream1`; only beside `panel`; only where the device has a hardware video decoder and a DRM panel, today the Echo Show 5 2nd gen on the 6.18 build; elsewhere `video.stream.open` answers `unavailable`) |
| `turn.style` | Adds its own look for voice turns, on the screen or the light ring, shown while you talk to this device. It never sees what is said. | `turn.frame`, `turn.pack`, `turn.clear` (requires `turn1`; the screen look on the Shows and the Spot, the ring look on the Dots) |
| `screen.skin` | Adds its own skin for the whole screen: colors, cards and a picture behind them, chosen with the Skin setting. It sees nothing on the screen. | `skin.file`, `skin.pack`, `skin.clear` (requires `skin1`; the Shows and the Spot; refused on the Dots) |
| `voice.events` | Knows when somebody talks to this device (listening, thinking, answering), never what is said. | `voice.status`; the `voice` event (stage 3, requires `voice1`); the `turn` and `near_miss` events (stage 4, requires `device1`) |
| `voice.transcripts` | **Gets the words of everything said to this device, and its answers, as text: what anyone near it says to it reaches this add-on's code.** | the words in the `voice` event (stage 3, requires `voice1`; only beside `voice.events`) |
| `answer.entities` | **Is told which Home Assistant entities an answer is about, whichever they are, the rooms they are in, and the state they are in for two minutes: lights, locks, temperatures and the like, never cameras, people or calendars, and never what was said.** | the `answer.entities` and `answer.state` events (requires `voice1` and `answer1`; only beside `voice.events`; never sent on the Dots) |
| `answer.control` | **Controls the Home Assistant entities an answer is about when somebody touches its page or card, and is told their state for as long as that goes on: lights, switches, fans, humidifiers, heating and cooling, blinds, playback and volume. Never locks, alarms, scenes or scripts, and it opens nothing Home Assistant has as a door, garage, gate or window.** | `answer.call` (requires `answer1`; only beside `answer.entities` and `screen`) |
| `mic.listen` | **Hears the room through this device's microphones, all the time, as audio: anything said or played near it reaches this add-on's code.** | `mic.start`, `mic.stop`, `mic.status`; `mic.state` events and `mic.sock` (requires `mic1`; Shows, Spot and Dots) |
| `wake.detect` | **Adds wake words to this device and starts a voice turn whenever it reports hearing a wake word you chose from it.** | `wake.register`, `wake.unregister`, `wake.status`, `wake.report`; `wake.active` events (requires `mic1` and `wake1`; only beside `mic.listen`; Shows, Spot and Dots) |
| `talk` | **Answers a wake word you choose for it. From then until the conversation ends, everything said near this device goes to this add-on as sound, and it can send it to an internet service.** Under it, also in bold: **Where the sound goes, in its author's words: *your `sends`*** | `talk.ready`, `talk.state`, `talk.flush`, `talk.end`; the `talk.start` and `talk.ended` events, and a socket for each turn (requires `talk1`; Shows, Spot and Dots) |
| `ha.read` | **Reads these from Home Assistant, as they change: *light.example, weather.example (its temperature)*.** | `ha.get`; `ha.state` events (stage 3, requires `voice1`) |
| `ha.call` | **Asks Home Assistant to run these actions, on the entities it reads and no others: *light.turn_on*.** | `ha.call` (stage 3, requires `voice1`) |
| `buttons` | Is told when this device's buttons are pressed; the device still does what it always does. | the `button` event (stage 4, requires `device1`) |
| `buttons.claim` | Takes presses of this device's action button for itself; the device then leaves those presses to it. | `buttons.claim`; claimed presses as `button` events (requires `claim1`; only where there is an action button: the Echo Dots but the Echo Pop, the Echo Input and the Echo 2nd gen) |
| `device.state` | Knows whether the microphones are muted, the volume, whether the speaker is muted, the screen, night, Do not disturb and quiet hours, and whether Home Assistant and Wi-Fi are connected, with the signal's strength. | `device.status`; the `device.state` event (stage 4, requires `device1`) |
| `alarms.read` | Sees the alarms and timers set on this device. | `alarms.list`; the `alarms` event (stage 4, requires `device1`) |
| `library.read` | **Reads the files in the folders of your network libraries that you choose for it: *Your game collection (.nes, .gba, .chd); System firmware files*.** | `library.status`, `library.list`, `library.stat`, `library.open`, `library.close`, `library.forget`; `library.state` events and `files.sock` (requires `library1`; not on the Dots) |
| `listen.longer` | **Can keep the device listening for a while after an answer, without the wake word. What is said near it in that time goes to your voice service.** | `listen_seconds` in `command.reply` (requires `listen1`; only beside `assistant`; Shows, Spot and Dots) |
| `camera.view` | **Shows the cameras you choose on this screen, and takes still pictures from them while they are shown.** | `camera.list`, `camera.open`, `camera.still`, `camera.close`; the `camera.state` event (requires `camera1`; the Shows and the Spot; refused on the Dots) |
| `ble.connect` | **Connects to these Bluetooth devices when they are near this device, and talks to them: *ES-SNG01*.** | `ble.connect`, `ble.disconnect`, `ble.write`, `ble.subscribe`; the `ble.seen`, `ble.state` and `ble.value` events (requires `ble1`; only with `"ble"`; every device with Bluetooth) |

`commands`, `settings` and `entities` are declared in `addon.json` exactly when their capability is
listed, and so are `ha_read`, `ha_call`, `libraries` and `assistant` (below). The `screen.hold`, `panel`,
`voice.transcripts`, `answer.entities`, `answer.control`, `mic.listen`, `wake.detect`, `ha.read`, `ha.call`, `library.read`, `camera.view`, `ble.connect`, `listen.longer` and `assistant` lines are drawn in bold,
as running as root is, and every capability's consent line is in every screen language's catalog.

An update that adds only commands, entities, `ha_read` entries or capabilities not in bold can be installed
from Home Assistant. The whole list must fit in its release summary, 255 characters. Anything else new
needs the setup page.

### Commands

Each has a name (lowercase letters, digits and underscores, starting with a letter, at most 32) and
arguments, each a `string` (with `max`, its longest length, at most 1024), a `number` or a `bool`, and
`required` or not. At most 32 commands with 8 arguments each. A command may not have the name of one
of the add-on's entities.

### Commands for the voice assistant

The device's own voice assistant, direct or realtime, can call your commands (`assistant1`). Ask it
"what am I holding?", and it can call a camera add-on's `look` and say the answer. Home Assistant's
own assistant does not get these commands. It uses [`addon_command`](#from-home-assistant).

```json
"capabilities": ["commands", "assistant"],
"commands": [{"name": "look", "args": {"question": {"type": "string", "max": 200}}}],
"assistant": {
  "commands": [
    {"name": "look", "description": "Looks through the camera and says what it sees. question is what the person wants to know."}
  ],
  "sends": "Sends pictures from this camera to the AI service you set up"
}
```

List 1 to 8 of your commands. The `description`, at most 500 characters, tells the model what the
command does and what its arguments mean. The arguments keep the types and limits they have in
`commands`.

`sends`, at most 160 characters, says what leaves the house and who gets it. Say so if nothing does. It is
on the consent screen, and catalog review checks it against what the add-on does.

The catalog entry repeats `assistant` as it is and requires `assistant1`. The owner agrees on the setup
page, never with Install in Home Assistant. An update that adds a command for the assistant, or changes
`sends`, asks for the box again.

What to expect when the assistant calls:

| | |
| --- | --- |
| The call | A `command` event with `"from": "assistant"`. Answer with `command.reply`, as always. |
| The answer | Up to 4 KB of text. The rest is cut. The model puts it in its own words. |
| Time, realtime voice | 10 seconds. Then the model is told it is still running, and waits up to 60 more in the background. A late answer is told with the next thing said in the same conversation. |
| Time, direct voice | 30 seconds. |
| At once | One call at a time for each add-on. A second one is refused until the first is answered or its time is up. |
| The screen | You may open your page (`screen.open`) or take the panel (`panel.take`) for 5 seconds, or once the spoken reply is over. You may not hold the screen. |
| Not connected | The assistant does not see the commands. |
| The tool's name | `addon_<id>_<command>`, at most 64 characters. |

Words from outside can't make the assistant call you. Once a conversation has read the web, a calendar,
a to-do list or another add-on's answer, your commands are refused. Your answers count as outside words
too: after one, the assistant can't set an alarm or change anything else in that conversation. Only your
own commands still run, so a second look works, until it reads or looks up something else: alarms,
timers, the state of the home. That way your answer can't have the assistant fetch things for you.

### Listening on (`listen1`)

Somebody cooking wants to say "next" and not the wake word every time. With `listen.longer`, your
answer to a command the assistant called can ask the device to listen on once the answer has been said:

```json
{"id": 7, "op": "command.reply", "args": {"call": 12, "ok": true, "text": "Step 3: fold in the flour.", "listen_seconds": 60}}
```

```json
"requires": ["api1", "assistant1", "listen1"],
"capabilities": ["commands", "assistant", "listen.longer"]
```

Ask again with each answer. The device decides the rest:

| | |
| --- | --- |
| `listen_seconds` | 1 to 90. The owner sets the most your add-on gets on its card: 20, 30, 45, 60 or 90 seconds, 30 at first. A longer ask is cut to it. |
| In a row | Direct voice: as long as somebody goes on asking, never more than 5 minutes after the last thing said. Realtime voice: a little under 5 minutes from the wake word, as its session ends then. After that the wake word is needed again. |
| Never | In quiet hours, with Do not disturb on, muted, in a call, while something rings, or while an add-on draws the whole screen (`panel`). |
| What ends it | "Stop", "that's all", the wake word, the mute button, or a tap on the sign on the screen. |
| The screen | Your page stays up, in this and in every later turn, however it was opened. A turn shows its light and words over it, never a picture. The device adds a sign with your add-on's name and the time left. |
| Which answers | Only to a call with `"from": "assistant"`, in time to be said. Anywhere else it is ignored. Without the capability the reply is refused (`denied`). |

You never get what is heard. The device keeps the sound to itself until somebody speaks, then sends it to
the voice service, as with any question. Other people talking in the room count as speaking too. Music
stays quiet while the device listens.

In Go, `Client.ReplyCommandListen` answers this way. In the fake daemon, `assistant NAME` says how long you
asked for.

### Settings

| Type | Notes |
| --- | --- |
| `string` | `max`: longest length |
| `secret` | `max`: longest length; never shown again on the page, never kept in a refused form, never in a backup |
| `bool` | a box |
| `number` | `min`, `max`, `step` |
| `select` | `options` |
| `entity` | a Home Assistant entity id of one of the `domains` |

At most 16 fields. With `"test": true` the card has a Test button.

### Entities

`sensor` (a number, with `unit`; or words, with `"text": true`), `binary_sensor`, `switch`, `select`
(with `options`), `button`, `number` (with `min`, `max`, `step`, `unit`) and `text` (with `max`), at most 16, each with an
`id`, a `name` and an `icon` (`mdi:…`) if it likes. Each is named in Home Assistant as the add-on's
name followed by the entity's, and Home Assistant builds the entity ID from that name, so the Meals
add-on's *Step* sensor is `sensor.<device>_meals_step`. (Their object ids on the device's side are
`addon_<id>_<entity id>`, the add-on id's dashes as underscores.)

An entity may set `"category"` to `"config"` or `"diagnostic"` (leave the key out for neither), and Home Assistant lists it under
"Configuration" or "Diagnostic" on the device page instead of with the controls. A `sensor` or `binary_sensor` can only be
`"diagnostic"`: Home Assistant does not add one as `"config"`. For an entity Home Assistant
already knows, a new or changed category shows after the integration is reloaded or Home Assistant
restarts. A catalog version
whose entities have one must require `category1`: older firmware would refuse the field, so it skips
the version. `techo5-addon-fake` prints each entity that has a category when it starts.

A `text` is a field the owner types into in Home Assistant. `"max"` is its longest length in characters,
a whole number up to 255 (left out or 0: 255); it takes no `unit`, `min` or `step`, and there is no password
kind, so it is not the place for a secret. Text with a control character (a newline, a tab) or past `max` is
not passed to the add-on, and `entity.set` of it is refused. It reads "unknown" until the add-on sets it.
It is separate from a `settings` value of the same name: the add-on decides which of the two wins. A catalog
version with one lists `"text.<id>"` and must require `text1`, so older firmware skips the version.

An add-on's entities and command buttons are on the device's own page. A catalog version may give them
one of the device's other pages instead, with `"place"`: `"playback"`, `"microphone"` or `"ring"`, one
page for the whole add-on. It is set in both `addon.json` and the catalog entry, the two saying the
same, and the entry requires `place1`; older firmware skips the version. A device that goes back to
older firmware with such a version installed does not run it until it is updated again. Which add-ons are on those
pages is so decided where they are listed: an add-on installed by hand has no catalog entry and stays
on the device's page. A device without the page (no ring on a screen, no microphone page where it
cannot hear) keeps them on its own page.

Home Assistant builds a new entity's ID with the page's name
(`number.<device>_playback_squeezelite_delay`). The device keeps an entity's unique ID when an update
changes only the page, and asks Home Assistant to reconnect; whether Home Assistant then shows an entity
it already knows on the new page, keeping its ID and history, is up to Home Assistant and has not been
checked on a live one yet. An update that also changes an entity's declared ID (its `id` in `addon.json`)
makes a new one; changing only its display name keeps it. Home Assistant older than 2025.7 has no sub-pages and lists everything on the
device's page. `techo5-addon-fake` prints the page its `addon.json` asks for when it starts.

### Home Assistant reads and calls

`ha_read` lists what the add-on reads from Home Assistant, at most 32. Each entry is an entity id
(`light.example`) or one attribute of an entity (`weather.example:temperature`). Whole domains and
wildcards are not allowed. `access_token`, `entity_picture` and `entity_picture_local` are never read,
because they carry a token. `ha_call` lists the actions it may ask Home Assistant to run (`light.turn_on`), at most 16, with
no wildcard. The catalog entry repeats both, and an update that adds to either asks for the box again. Install from Home Assistant agrees to new `ha_read` entries (the update's release summary lists them first), unless the add-on has `ha_call` actions: an action may act on any entity the add-on reads, so for such an add-on a new entity to read always needs the setup page, as does any new `ha_call` action.

```json
"capabilities": ["ha.read", "ha.call"],
"ha_read": ["light.example", "weather.example:temperature"],
"ha_call": ["light.turn_on", "light.turn_off"]
```

Some actions can never be listed, whatever the owner would agree to: every action of `homeassistant`,
`hassio`, `backup`, `recorder`, `logger`, `system_log`, `auth`, `person`, `cloud`, `shell_command`,
`python_script`, `pyscript`, `command_line`, `downloader`, `file`, `mqtt`, `zha`, `zwave_js`, `knx`,
`modbus`, `matter`, `esphome`, `update`, `conversation`, `assist_satellite`, `assist_pipeline` and
`intent_script`, and also `scene.apply`, `scene.create`, `scene.delete`, `group.set`, `group.remove`,
`camera.snapshot`, `camera.record` and `media_player.join`. These are Home Assistant itself, its users
and sign-ins, backups, logs and the recorder, code and raw device networks, files, this device's own
ESPHome actions (and every other device's), firmware updates, the voice pipeline and its satellites
(announcements on every speaker), and actions that act on entities named in their data.

## Connecting

The daemon makes `/run/techo5-addons/<id>/api.sock` before the add-on starts, owned by the add-on's
user with mode `0600`, in a folder of root's with mode `0711` (the add-on can reach its socket, and
put nothing beside it), and gives its path in `TECHO5_ADDON_API`. The socket stays through the
add-on's restarts and goes when it stops.

Who connects is the kernel's word (`SO_PEERCRED`): a user that isn't the add-on's, isn't an installed
add-on switched on, or is root, is closed at once. The add-on's id comes from that, never from a
message.

## Framing

Each message, either way, is a 4-byte big-endian length and then that many bytes of UTF-8 JSON, at most
64 KB. Only the answer to a `camera.still` is longer, up to 353,624 bytes. Messages are read strictly: a key that isn't known, a key given twice or in another case, keys
that aren't lowercase ASCII letters, digits and underscores, more than 256 keys in an object, nesting
deeper than 32 (a scene nests two for each level of its blocks), or anything after the value refuses
the message.

| Message | Shape |
| --- | --- |
| Request | `{"id": 7, "op": "timer.start", "args": {"name": "rice", "seconds": 600}}` |
| Response | `{"id": 7, "ok": true, "result": {"id": "local:abc"}}` |
| Refusal | `{"id": 7, "ok": false, "error": {"code": "denied", "message": "…"}}` |
| Event | `{"event": "command", "data": {…}}` |

A request's `id` is the add-on's to choose; its response carries it back. A message that can't be read
at all is answered with id 0.

## Errors

| Code | Means |
| --- | --- |
| `bad_request` | the arguments are wrong, or the first request wasn't `hello` |
| `denied` | the capability for it was not granted; for `answer.call`, also an entity or an action that is not for it; for `ha.get` and `ha.call`, also an entity, attribute or action its `ha_read` or `ha_call` does not list |
| `unknown_op` | no such op at this level |
| `too_large` | a message, or a field, past its limit |
| `rate_limited` | past a rate limit |
| `busy` | a queue is full, a count is reached, or it is quiet hours; for `screen.open`, nobody asked for the page, or another add-on holds the screen; for `answer.call`, nobody has just touched the add-on's page or card for this answer; for `screen.hold`, Home Assistant has not just called one of the add-on's commands or switches; for `tone.set`, another add-on already holds `sound.tone` |
| `unavailable` | Home Assistant is not connected, or what it needs isn't there; for `ha.call`, also that Home Assistant does not let the device perform actions; for library ops, no folder chosen or share unreachable |
| `not_found` | a library path does not exist (`library1`), `radio.play` names a station not on the device's radio list (`radio1`), or `sound.play`'s `upload` names a sound not uploaded for it (`upload1`) |
| `internal` | the device could not do it (the reason stays in the device's log) |

## Limits

- 64 KB a message; one that says it is longer is answered `too_large` and skipped, and one claiming
  more than 1 MB is hung up on. An `image.put` (with `screen`), `turn.frame` (with `turn.style`) or
  `skin.file` (with `screen.skin`) or `nowplaying.set` (with `nowplaying`) may be up to 345 KB, 353,624 bytes (256 KB of image in base64, and 4 KB for
  the rest of the request); a connection has one of those read and answered at a time, the next waiting for it.
- 20 requests a second on a connection, with a burst of 40, counted as each message arrives, before
  it is read.
- 4 connections per add-on, 64 requests waiting for their answers on each.
- Half a message has 5 seconds to arrive in full. An add-on that stops reading what it is sent is
  disconnected once 128 messages wait for it.
- 20 requests refused for limits, or that don't read, within a minute disconnect the add-on, and
  refuse it, for a minute. Its card says so. A header claiming more than 1 MB counts as one.
- The device's log says each kind of refusal at most once a minute for each add-on; a connection
  refused while the add-on is disconnected, or has all its connections, says nothing.

## Ops

### hello

The first request on every connection. `args`: `{"api": 1}`, the level the add-on was written for.
The result:

```json
{"api": 1, "addon": "meals", "capabilities": ["commands", "speak"],
 "device": {"family": "show", "board": "cronos", "name": "Kitchen", "width": 960, "height": 480, "language": "en", "version": "v1.7.0"},
 "settings": {"address": "http://mealie.local:9000", "token": "…"}}
```

`name` is the device's own name, the one it announces, not a name it was given later in Home
Assistant. A rename restarts the daemon, so the new name comes with the next `hello`. A release that
does not tell it leaves it out.

`width` and `height` are 0 on a device without a screen. `settings` is there with the `settings`
capability, secrets and all: they are the add-on's.

### command.reply

Answers a `command` event that has a `call`: `{"call": 3, "ok": true, "text": "Step two: stir."}`, the
text at most 1024 characters (4 KB for a call from the voice assistant). With `ok` false, `text` is why
not, which Home Assistant's action fails with.

### event.fire

`{"name": "step_changed", "data": {"step": "3"}}` puts `esphome.techo5_addon` on Home Assistant's bus
with `addon`, `name` and the data's keys beside them (which may not be `addon` or `name`). The data is
at most 1 KB as JSON, and each of its values is a string. The name is lowercase letters, digits and
underscores, starting with a letter, at most 32 characters. At most 2 a second.

### speak

`{"text": "…"}`, at most 400 characters, is announced on this device by Home Assistant, as a reminder
is: in the household's voice, ducking the music, waiting behind a turn, a call or a ring, and stopped
by the stop word. The add-on's words are said one after another, at most 3 waiting (`busy` past
that); the result is how many are queued, these included: `{"queued": 2}`. `unavailable` without Home
Assistant, `busy` in quiet hours.

### speak.cancel

Drops the add-on's words not yet said: `{"dropped": 2}`.

### sound.play

`{"name": "chime"}` plays one of `chime`, `done`, `error` and `tick` over whatever is playing;
`{"file": "ding.wav"}` plays a WAV among the add-on's extra files, pinned by the catalog: mono, 16-bit
PCM, 8 to 48 kHz, at most 5 seconds and 512 KB. With `sound.upload`, `{"upload": "rain.wav"}` plays a
sound the owner uploaded for it (see [Sounds you upload](#sounds-you-upload-upload1)). Exactly one of
the three. At most one a second; `busy` in quiet hours.

### timer.start, timer.cancel, timer.list

`timer.start` `{"name": "rice", "seconds": 600}` (more than 0, at most 24 hours; a name of at most 64
characters) sets one of the device's own timers and answers `{"id": "local:…"}`. It counts down on
the clock and the ring, shown as the add-on's ("Meals: rice"), rings, and is stopped by the stop word
and the Stop button. In quiet hours it runs out without a sound. An add-on has at most 8 at once
(`busy`), starts and cancels them 8 at once and then one every 10 seconds (`rate_limited`), and lists
(`{"timers": [{"id", "name", "left", "total", "running"}]}`) and cancels (`{"id": "local:…"}`) only
its own. Its timers stay when it stops or crashes, and are canceled when it is removed. They are not
written down: after the daemon restarts, `timer.list` is empty and the add-on sets them again.

### awake.hold, awake.renew, awake.release

`awake.hold` `{"seconds": 900}` (at most 30 minutes) keeps the screen from dimming after idle and
going out for an empty room, and answers `{"handle": "…", "until": "…"}`. `awake.renew`
`{"handle": "…", "seconds": 900}` makes it last that long from now, and `awake.release`
`{"handle": "…"}` ends it. A hold ends by itself when its time runs out, its connection drops or the
add-on stops. At most 4 at once. Night mode and a closed cover still win.

### settings.get, settings.reply

`settings.get` answers `{"values": {…}}`, as saved. `settings.reply` answers a `settings.test`:
`{"call": 4, "ok": false, "text": "Mealie says the token is wrong"}`, at most 200 characters, which
the card shows.

### entity.set

`{"id": "step", "state": "Chop the onions"}` sets one of the add-on's entities: a number for a
sensor (words, at most 255 characters, for a text one), `true` or `false` for a binary sensor or a
switch, one of a select's options, a number within a number's bounds, or a text's words, at most its `max`
characters with no control character. A button has no state. At most 5
a second for each entity, and 5 a second for all of them together; setting the state an entity has
already costs nothing and is not sent on. States are not saved: set them again after `hello`.

### media.play, media.pause, media.resume, media.stop

`media.play` `{"url": "https://…", "kind": "video", "title": "Step 3", "start_ms": 754000}` plays a
video full screen (not on a Dot: `unavailable`), or with `"kind": "audio"` audio on the speaker, from
an http or https address of at most 2048 characters, never from the device itself, loopback or link-local, whatever the name
resolves to. Its `title` is at most 100 characters, without control characters. Optional `"start_ms"` (`0` to `86400000`, `"video"` only) begins a seekable video that
many milliseconds in; a live stream with no length starts where it is. Optional `"referer"` (`"video"` only,
an http or https address) is sent as the `Referer` with the fetches, the parts of a playlist included, for
a server that sends its streams to its own pages only, and `"user_agent"` (`"video"` only, at most 256
plain ASCII characters) as the `User-Agent`, for one that answers only the players it knows. A version
whose add-on sends either requires `fetch1`, which the catalog cannot infer, so older firmware skips the
version. The Panel app does not send them. The referer goes along unchanged where a server redirects, to another
site or from https to http too: give the site's address only (`https://example.com/`), plain ASCII with no
user or password in it, which is refused, and never a token or anything private. At most 3 at once, then one
every 30 seconds. It answers `{"media": "7"}`, the id the `media.state` events of what it started
carry. `media.pause`, `media.resume` and `media.stop` act on what the add-on started, while it is
still what plays, and on nothing else (`bad_request`). `media.play` and `media.resume` are `busy` in
quiet hours, unless called once within 5 seconds of a tap on the add-on's tile, card or page on this
device's own screen.

### media.status

Answers what the add-on's latest media is doing, as a `media.state` event says it: the latest it
started that still plays, else how the latest ended, else `{"state": "idle"}` when it has started
nothing since the daemon started. It never says anything about media the add-on did not start.

### nowplaying.set

With `nowplaying` (`nowplaying1`), what an `audio.play` add-on plays, for the now playing screen, the
`now_playing_*` sensors and the transport buttons, as the device's own sources have them:

```json
{"source": "Lyrion", "title": "So What", "artist": "Miles Davis", "album": "Kind of Blue",
 "playing": true, "position": 12.5, "duration": 545, "art_data": "…"}
```

Each set is the whole of the track and replaces the last one; `{}` clears it. Every field is optional.
A field that is `null` counts as left out; one of the wrong type, or one not listed here, is
`bad_request`. `source` is the name shown, the add-on's own when left out or only spaces. `position` and
`duration` are seconds, from 0 to 10,000,000, for the progress bar: send a set on a new track, pause,
resume and seek, not every second: at most 4 times a second after a burst of 10 (`rate_limited` past
that). A position past the duration is not checked. The cover is `art`
(an https URL without a login in it, at most 2048 bytes) or `art_data` (the picture itself, a JPEG, PNG or WebP of at most
256 KB, in base64, for a source on the local network that serves covers over http), not both; a message
with `art_data` may be as long as an `image.put`. An `art` that is not a plain `https://` address or is too long, or both
covers at once, is `bad_request`; an `art_data` past 256 KB is `too_large`. Whether `art` is an address
that answers and `art_data` a picture shows only when the device reads it: the set is taken, and the
track has no cover. Names (`source`, `title`, `artist`, `album`) are at most 256 characters, not bytes,
or `too_large`. They are a file's tags, so what is not seen in them is taken out, not refused, before
they are counted: control characters (a line break too) and the characters a page's words may not hold
(zero-width, direction marks and the like); bytes that are not UTF-8 become U+FFFD. A device without a
screen (the Dots) shows nothing; the track is there for Home Assistant, and a pause or a stop by voice or
from Home Assistant reaches the add-on the same way.

The device fetches `art` itself: over https, through at most three redirects that stay https, from the
internet or the LAN but never from the device's own addresses, loopback or a link-local address, and at
most 256 KB of it, as for `art_data`. The server's certificate is checked, unless the owner has turned
**Skip certificate checks** on, which covers this fetch too. A cover that could not be fetched is
asked for again when the track starts anew (another title, the same one from the start, or the track back
on the screen), not at every set; a larger one, or one on a server whose certificate the device does not
accept while it checks, goes as `art_data`.

What the device takes on the add-on's word:

- `source` is free text: it is shown on the screen and is the `now_playing_source` sensor's state as
  given, cleaned like the other names; the device does not check it against the add-on's own name.
- While the track says `playing`, the device counts as playing music: the nightly automatic update and
  other work that waits for a quiet device wait, as they do for the device's own music. An add-on's audio
  without a track does not count.

The device keeps the last set and shows it for as long as this add-on's audio is the one playing, or is
paused:

- A set before the audio changes nothing until the audio is heard.
- Other music takes it off the screen. When the add-on gets the speaker back, so does its track, with
  whatever it was last set to.
- When the audio stops for 3 seconds while the set still says `playing`, the track goes too. So does a
  track said to be playing, by a set after a pause or by an `ok` to a play, whose audio is not heard
  within 3 seconds; it is back when the audio is heard.
- A call or a voice turn changes nothing.
- A paused track stays up, so play remains reachable. It ends when other music starts, or after 30
  minutes paused, as the device's own paused track does; the add-on is not told, and playing again brings
  it back. A cast or a Snapcast room may leave it up, as they do the device's own paused track.
- `{}` clears it, and so does the add-on's last connection closing.

When the add-on's track comes up, the device's own track ends, as it does when a phone starts AirPlay:
replaced, not stopped (for media an add-on started, `media.state` says `replaced`, not `device`), and a
phone that was sending is not told, as when one receiver takes over from another.

### transport.reply

Answers a `transport` event: `{"call": 3, "ok": true}`, or `"ok": false` when the source cannot do it;
an `ok` left out is `false`. It is `bad_request` when no transport command waits for that `call`: one
never asked, answered already, past its 4 seconds, or a `command`'s or a settings test's call, which it
does not answer.

## Events

### command

`{"call": 3, "command": "step", "args": {"to": "3"}, "from": "action"}`: a command called from Home
Assistant, or by the voice assistant (`"from": "assistant"`), its arguments checked against its declaration. With a `call`, Home Assistant waits up to 4
seconds for a `command.reply`, and answers with its text (the assistant [waits longer](#commands-for-the-voice-assistant)); without one (`"from": "button"`, a press of
the command's button) nothing waits. A command, like a `settings.test`, goes only to the connection
that said hello first, where the other events go to every connection.

### timer

`{"id": "local:…", "name": "rice", "state": "ringing"}`: one of the add-on's timers rang (`ringing`),
its ring was stopped (`stopped`), or something other than the add-on canceled it (`canceled`). One
that ran out in quiet hours is `ringing` with `"quiet": true`: it made no sound, and no `stopped`
follows.

### settings

`{"values": {…}}`: the owner saved new settings on the setup page.

### settings.test

`{"call": 4, "values": {…}}`: the owner pressed Test, with these values in the form (a secret left
empty is the one saved). Nothing is saved. Answer with `settings.reply` within 10 seconds.

### audio.state

`{"held": true}`: whether the device holds this add-on's `audio.sock` stream, with the `audio.play`
capability. Sent once after `hello`, with what it is then, and after that when it or `delay_ms` changes, so an event may repeat
`held` as it was.

`delay_ms` (not sent where the device does not say): how long what the device has taken off `audio.sock`
takes to be heard, to the millisecond. It changes with the output (a jack, a Bluetooth speaker) and the
driver tuning, also while a stream plays. What is still in the socket is not in it: the add-on adds its own. Nor is the extra
delay of a Bluetooth speaker the device plays to. It counts the device's add-on audio ring as full, which
it is while a stream plays steadily; just after the stream starts or catches up after a gap, the ring is
emptier and the value runs up to about 85 ms high.

The stream is held while something else has the speaker: a call or drop in, a notification's chime,
other music, and, with
*Music during a turn* set to Pause, a reply or announcement, a voice turn, a ringing timer or alarm and
talk back. (With it set to lower the music, those only lower the stream, and nothing is sent.) What is
sent to `audio.sock` while held is read at playing speed and thrown away, so stop reading the source,
pause it, or, for live radio, carry on. Keep the connection open: closing it gives up the stream's place,
and `held` is then `false`. When the other music stops, the stream gets the speaker back by itself,
as the device's own music does, and `held` turns `false`: be ready to play again then, however long it
was held. To take the speaker back sooner, open a new connection to `audio.sock`. A stream that has
sent nothing yet is not held.

### transport

`{"call": 3, "command": "pause"}`: a button for the add-on's track was pressed on the screen, with the
device's buttons, by voice or from Home Assistant, with the `nowplaying` capability. `command` is `play`,
`pause`, `stop`, `next` or `previous`. Answer with `transport.reply` within 4 seconds. Like a `command`,
it goes only to the connection that said hello first.

- `pause`: the device has silenced the add-on's audio already, and the progress bar stands still. On
  `ok` the track stays up, paused, also when the add-on closed `audio.sock` before it answered. On a
  refusal or no answer the track ends, as for a sender a pause does not reach.
- `stop`: silent at once, and the track ends whatever the answer.
- `play`: on `ok` the audio is heard again and the track shows playing at once, the progress bar running
  on from where it stood; no set is needed for that. Send the audio within 3 seconds, or the track goes
  until it comes.
- `next`, `previous`: passed on; a refusal changes nothing.

The silence is the add-on's, not one connection's: a new `audio.sock` connection is silent too. Without
a play on the device, the audio stays silent until the add-on starts anew: it has sent nothing to
`audio.sock` for 3 seconds, has had no `audio.sock` connection for 3 seconds, or `playing` goes from
false to true. Audio sent after such 3 seconds is heard without a set, also after a stop, and the
track then shows playing: the device shows what is heard. It stays paused if the add-on's own set
said so: one that says not `playing` with no pause or stop on the device before it, or that names
another track after the add-on has answered. A set that says `playing` does not lift a pause or a
stop that is not answered yet. An `ok` to a pause or a stop counts as false, so the next set that
says `playing` is a new start, and a play in the source's own app soon after a pause on the device
is heard. A live source that refused the pause and only names its next song stays silent.

### media.state

What media the add-on started is doing, sent as it changes, with the `media` capability. It is only
ever about the add-on's own media: never about what else plays, and an add-on whose media something
else replaced is told `replaced`, not by what.

```json
{"media": "7", "kind": "video", "state": "playing", "position_ms": 754000, "duration_ms": 7260000}
{"media": "7", "kind": "video", "state": "stopped", "reason": "device", "position_ms": 761000}
```

| Field | Means |
| --- | --- |
| `media` | `media.play`'s id for it |
| `kind` | `video` or `audio` |
| `state` | `buffering` (started, or moved through, and not yet seen or heard), `playing`, `paused`, or `stopped` |
| `reason` | with `stopped`: `ended` (played to its end), `device` (stopped on the device: its Stop button, the stop word, Home Assistant, the sleep timer, the Video switch), `replaced` (by the add-on's own next `media.play` of that kind, or by anything else), `error` (could not be fetched or played), `addon` (the add-on's own `media.stop`) |
| `position_ms` | how far into it the device is, in milliseconds, when it can tell |
| `duration_ms` | how long it is, when it says: a video that has a length; audio and live streams have none |

A change of state is sent within half a second, changes that come together as one event (the latest),
so at most two a second besides each media's end. While it plays, its position is sent at most every
10 seconds, and not at all while it is paused. Its end, `stopped`, is sent once, at once, and nothing
of that media after it: an add-on whose next `media.play` replaced its last hears of that end before
anything of the next. A video paused because something covers it (a call, a ring) is `paused`, and
`playing` again when it carries on. The events go to every connection that has said hello; one that
connects later asks `media.status`.

### entity.command

`{"id": "cooking", "state": true}`, or `{"id": "next", "press": true}` for a button: Home Assistant set
one of the add-on's entities (for a text, `state` is the words written). The add-on carries it out and sets the state itself with `entity.set`,
so the entity never says what didn't happen.

## Stage 2: the screen

With the `screen` capability an add-on has a **page** of its own, a tile under the Add-ons tab that
opens full screen under a name bar, and a **card**, a small one over the clock (at most a third of the
screen), that may stay over the night clock, drawn in its dim colors. It draws neither: it sends a
**scene**, a tree of blocks, and the daemon lays it out and draws it in the device's own theme, fonts
and colors, at the screen's own size: 960 by 480 on a Show 5, 1280 by 800 on a Show 8 or a ThinkSmart View,
1920 by 1080 on the Skylight Calendar 15, 480 by 480 on the Spot. No pixels come from the add-on but its
images.

**Where it shows.** On a Show the drawer (a swipe in from the right edge of the clock) has an
**Add-ons** tab while an add-on with the screen runs, with a tile for each, a row whose Open button brings its page up. On a
Spot the ring menu (a long press) has an **Add-ons** item: with one such add-on it opens its page, with
more a dial of them, each marked by its mark (below). The page fills the screen under the name bar: on a
Show along the top, with the way out (×) at its end; on a Spot a band across the top of the circle,
with the way out at the foot. What the scene holds is laid out inside the room left, each block inside
the room its column, row or card gives it, never drawn over the block beside or below it, over the bar
or the way out. Where a column has too little room, its gaps narrow and its pictures shrink (to a third
at the least); a page's column that still has more than its room scrolls, as a list does (a swipe up or
down on it, a thumb and faded edges while there is more, its blocks cut cleanly at its edges, a tap only
on what is seen, and a gutter at its right edge for the thumb, which never lies over a block), so
every button, stepper, toggle and page dot on a page can be reached. In a list or a scrolling column, words and
controls are drawn, and take a finger, only whole: one the view's edge would cut waits until it is
scrolled fully into view, so the edges never show a sliver of a line; a list's item, with its row's
picture or icon, is shown all together or not at all; a picture of its own is cut cleanly. A toggle or a
stepper sharing a row with others keeps its switch or its − number + beside its label, at its own width
from the start of its share, so it never stands beside the next block as if it were that block's. The card, a glance at
the clock, does not scroll: what does not fit whole in it is left out (its chip row, say, rather than
half a chip), and it is as tall as what it keeps, at most a third of the screen. On the page:

- a tap on a button, a chip or a list item with an id sends `touch`, and on a stepper's − or +, a
  toggle or a page dot `change`, for what the finger was on: a tap
  the device read off a drawing of the page from before a change to that block (a new `scene.set`, or a
  patch of it, of something in it or of something it is in) is not sent, as the page under the finger is
  no longer the one drawn;
- a swipe up or down scrolls the list (or the column that has more than its room) under the finger (the
  first, if it is on none), which the daemon
  draws with a thumb and faded edges while there is more; a new `scene.set` starts the page's lists at
  their tops again (a patch leaves them where they are);
- a swipe right that starts at the left edge is the back gesture (`back`); any other swipe left or
  right is `swipe`;
- the way out puts the page away whatever the add-on says, and so does the add-on stopping (or its last
  connection closing), or the
  page being left untouched as long as a dashboard opened by hand is (the Dashboard returns setting,
  10 minutes unless chosen), unless something holds the screen awake (`awake.hold`).

The card sits along the foot of the clock, where Next up is (the Next up card and the glance chips wait
under it until it goes, and the clock, its date and its timers' line move up clear of it, the clock
smaller where it must be, as they do for Next up, in every clock style; a style with lines too many for
the room left, on a Show 5, leaves some out (the Agenda's date, the Sun's date, the Dashboard's weather
line, the Analog's own weather line, which the weather corner then has), a clock style at the foot is
drawn above the card as at the center, and on a Spot every face but the classic one, laid out for the
whole circle, is drawn whole and smaller above the card), as tall as what it holds and never more than a third of the screen, under the
add-on's name; on a Spot along the foot of the face. Of several add-ons' cards the one set last shows.
A tap on a chip sends `touch`; a tap anywhere else on the card brings the add-on's page up (and counts as
somebody asking, below); a swipe across it puts it away (`screen.state` with `dismissed`). It is drawn
anew at most once a second, and once in five seconds over the night clock, however often the add-on
sets or patches it: a card patched ten times a second (a changing picture, say) would otherwise keep the
device drawing the clock all night. The page, which somebody is looking at, is drawn up to 10 times a
second. Over the
night clock it is drawn in the clock's dim red, nothing on it brighter than the clock itself, its name
in the clock's own red so it can always be read, and takes no finger: a touch on a night light is the
night light's, as everywhere. So its chips are not drawn there (nor a row left empty without them), and
it never shows something to press that would do nothing.

**A line card.** A card set with `"form": "line"` (`scene.set`, below) is drawn as one line by the clock
instead, as an ambient screen puts a small fact beside its time: the add-on's mark at its start, as on its
name bar, in place of its name, so it is still clear whose line it is; then what it holds, its words one
line each, cut with an ellipsis where they run out of room; small padding round them, no box, and no wider
than that. It is as tall as the mark and its padding (52 pixels on a Show 5, 70 on a Show 8, 48 on a
Spot; at a larger text size as tall as a line of its words, if that is more) and at most as wide as the
card. Over a clock across the middle it sits along the foot in the
middle, where the card goes, under the date, which moves up clear of it as for the card. Over a clock at
the foot that keeps its place there (Clock position: the compact clock, or a style's small version in a
corner or between them), it sits just above the clock, on its side, and the clock stays in its corner as
it is without a card, the glance chips at the foot under it as well (the card and a line along the foot
have them wait); a style that keeps the whole screen at the foot as well, the big timer and the night
clock have it along the foot in the middle. On a Spot it is along the foot of the face in the middle, the
face moving up or drawn smaller above it as for the card. Its words stand on whatever is behind them as
the clock's own do: on a slideshow photo with the soft patch and the dark edge the clock's small words get,
over the night clock in its dim red. A tap on it brings the add-on's page up (and counts as somebody
asking), and a swipe across it puts it away, as on the card; only where the room round the date for a
finger reaches into the line's top, with a calendar shown, is a tap the date's, which opens the calendar. It holds only `row`, `text` (`small`
or `body`, bold or not, one line: no line break and `max_lines` at most 1), one `image`, no taller than the
mark, and `spacer`: a `text` or an `image` on its own, or one row of them, and nothing else, so nothing on
it is a target of its own. None of them has a `weight`: a share of the room would stretch the line across
the card's width, and a line is as wide as what it holds. Its patches keep the form and are checked in it; a `scene.set` of the card
without one sets it back to the card. A version whose add-on sends a line card declares `"card1"` beside
`"api1"` and `"screen1"` in its catalog entry's `requires`: because the form is sent at run time rather
than declared in `addon.json`, the catalog cannot infer `card1` itself, and listing it makes devices from
before line cards skip that version instead of refusing each `scene.set` with a `form` (`bad_request`, as
for any key they do not know). A version that does not list it sends the card.

A version with the `screen` capability requires `screen1` beside `api1` in the catalog, and names no Dot, which has no
screen; the API level in `addon.json` stays 1.

**The icon.** A screen version's catalog entry may have an `icon`, chosen by whoever reviews the
listing, not by the author: `"icon": "mdi:chef-hat"`, `mdi:` and the name of a
[Material Design Icons](https://pictogrammers.com/library/mdi/) icon, as Home Assistant names one. It is
the add-on's mark on its row under the Add-ons tab, its item on the Spot's dial, its page's name bar and
its card's label; without one the mark is its initials. `mkcatalog` refuses, before it signs, a name
the device's icon font does not have; a device reading a catalog refuses only any other spelling
(`hass:`, a bare name, capitals) and an icon on a version without the screen capability, and draws the
initials for an icon its font lacks, so a catalog signed against a newer font never leaves an older
device without a catalog. The add-on's name on the name bar, its row and its card is its listing's,
which `mkcatalog` holds to words with no control character and none that is not seen or reorders words
(as a scene's words, below); a device draws it without any such character. Nothing in `addon.json` or anything the add-on sends can set or change
it. It is a field of the version, not of the add-on, so that it rides on `screen1`: every device before
stage 2 skips such a version whole, where a key it does not know beside the add-on's name would have it
refuse the whole catalog, and `catalog.json` (format 1) never has it. Like everything else in a version,
it is fixed once published; a new icon comes with a new version.

```json
{"version": "0.2.0", "requires": ["api1", "screen1"], "api": 1,
 "capabilities": ["commands", "screen", "timers"], "icon": "mdi:chef-hat", "...": "the rest as for any version"}
```

A device without the screen's ops skips the version. On
a device with no screen for add-ons, every screen op is answered `unavailable`.

**What a page can never do.** The name bar over the page, with the add-on's name and its mark, is the
daemon's and cannot be hidden or covered: not even by the device's own pill (the microphone off, a lost
connection), which over a page sits in the name bar beside the way out, the name kept clear of it. A
page's chips in the bar (below) come after the name and before the pill and the way out, never over any
of them. On a Show the time is at the end of the bar, before the pill and the way out, when the name and the
chips leave room for it; it never moves them. The mark is the icon the catalog's reviewer chose for the
version (below), or without one the add-on's initials; never an icon the add-on picks, which could pass
for one of the device's own (a padlock, a phone). Nothing in a block names a color, a position or a size in
pixels: a card is marked with one of the theme's own colors by name, a list section's heading with one of
six named colors kept readable on the theme, and there is no accept or decline color on anything that can
be pressed. The PIN pad and everything behind the settings lock, the settings sheet, the setup page's and
DLNA video's questions, Cast's Accept or Decline, alarm and timer ring screens, the call screens, the
camera's live view and first-run are the device's: while one is up, an add-on's page and card are not
drawn and get no touches. That is what keeps a page from passing for a question the device asks.

### Scenes

A scene is one block, the root, holding the rest. Every block has a `type`, and may have an `id`
(lowercase letters, digits and underscores, starting with a letter, at most 32), unique in its scene,
by which `scene.patch` replaces it. A block may have only its type's fields; any other is refused, as an
unknown key is.

| Block | Fields | Notes |
| --- | --- | --- |
| `column`, `row` | `children`, `spacing`; a page's root column also `bar` | top to bottom, start to end; `bar` is the page's chips for its name bar (below) |
| `list` | `sections`: each `{"heading": "…", "color": "…", "items": [blocks]}`, `spacing`; as a page's root also `bar` | scrolls, which is the daemon's; `spacing` sets the padding around each item (`normal` when omitted); `color` on a heading is one of `amber`, `sky`, `green`, `rose`, `violet`, `teal`, `accent` (the default) or `dim`, kept readable on the theme; no list inside a list; a `row` that is an item may have a picture or an icon at its start (below) |
| `card` | `children`, `spacing`, `accent` | `accent` is one of the theme's: `accent`, `dim`, `rules` |
| `text` | `text`, `size`, `bold`, `align`, `max_lines` | `size`: `small`, `body` (the default), `title`, `huge`; `align`: `start`, `center`, `end`; line breaks kept |
| `image` | `url`, `name` or `data`, `fit` | one of the three; `fit`: `contain` (the default) or `cover` |
| `button` | `label`, `icon`, an `id` | a tap sends `touch` |
| `chip` | `label`, `icon`, `selected`, an `id` | a tap sends `touch`; `selected` for a row of tabs, the add-on's to set |
| `stepper` | `label`, `value`, `min`, `max`, `step`, `unit`, `size`, an `id` | a number from `min` to `max` in steps of `step` (1 if none), drawn as − value unit +; `size`: `body` (the default, a button's height) or `small` (a chip's); a tap on − or + sends `change` |
| `toggle` | `label`, `on`, an `id` | an on and off switch beside its label; a tap sends `change` |
| `dots` | `count`, `value`, an `id` | page dots, as the device's own: `count` dots (2 to 50), the one at `value` (from 0) lit; a tap on another sends `change` |
| `progress` | `value` or `timer` | `value` from 0 to 1, or `timer`, one of the add-on's own timers by `timer.start`'s id, counted down with the clock's |
| `divider`, `spacer` | | |

**Steppers and toggles** take a number or a choice without keys. A stepper's `value`, `min` and `max`
are required, and `step` is 1 unless given; each is finite, at most 1e9 either way and of at most 2
decimal places, `min` is less than `max`, `value` lies between them, `step` is more than 0, and the range
holds at most 1000 steps; its `unit` is words of at most 16 characters ("people", "min"). − and + are
round buttons of a button's size, the one at the end of the range drawn faint and doing nothing. With
`"size": "small"` the stepper is as tall as a chip, and − and + are round buttons of a chip's size, for
a page that needs its room for other things (the servings over a recipe's ingredients); it works and is
drawn as the default one otherwise. Both heights are the device's, as a chip's is: the add-on picks
one of the two, never pixels. A daemon from before the small stepper refuses a stepper with a `size`
(`bad_request`), as it refuses any field it does not know, and changes nothing; an add-on that runs on
one too can set its scene again without it. A tap on − or + moves the number one step, held to the
range, and a tap anywhere on a toggle flips it: the device shows the new number or state at once and
sends `change` (below). The add-on may patch the block
to set it otherwise (to refuse 13 servings, say), and what it patches is what shows; a new `scene.set`
shows what it sets. Both are pressable, so neither is drawn on the card over the night clock, and
neither counts as a digit key, whatever its label.

**Page dots.** A `dots` block shows which of an add-on's pages is up, as the device's own page dots
do, and turns to another with a tap: a recipe's steps, say. `count` is from 2 to 50 and `value`, the
dot lit, a whole number from 0 to `count` − 1; both are required. Each dot is drawn small and faint in
the theme's colors, the lit one larger in its accent, so which is lit reads by its size as well as its color,
and each has a place to tap at least 48 pixels wide and tall around it, however small the dot. The dots
sit in the middle of the room the block has (give it a `weight` in a row to center them between two
buttons); with more dots than that room holds, it shows as many as fit around the lit one, at least
three, so the lit dot has a neighbor either side to go on to; with less room than that, none. A tap on another dot lights it at once on the screen and sends `change`
with its number, as a stepper's − and + do; a tap on the dot lit already sends nothing. The add-on may
patch the block to light another, and what it patches is what shows. Page dots
are pressable, so they need an `id`; they turn a page, so a card, which has none, cannot hold them. A
device from before page dots refuses a scene that has them (`bad_request`, "there is no block"), as it
would any block it does not know: an add-on that wants to run on one too can check the device's
`version` in `hello` and send chips there instead.

**Picked chips.** A chip's `selected` draws it as the theme's picked chip (the accent, as the device's
own tabs are), never a color of its own. A tap does not pick it: it sends `touch`, and the add-on patches
the chips of the group, picked and not, so a row of tabs or a single choice is the add-on's to keep.

**Chips in the name bar.** A page's root (a `column` or a `list`) may have a `bar` of up to 4 chips,
a view switcher's (Shopping, Plan, Cooking), which the daemon draws in the name bar after the add-on's
name, where the device's own pages have theirs, so they cost the page no room. Each is a `chip` as any
other: a label, an icon or both, an `id` unique in the scene, `selected` for the view on the page; a tap
sends `touch` with its id, `scene.patch` by its id changes it (picking another view is a patch of the
chips, as for any row of tabs), and it counts toward the page's blocks and its digit keys. They are drawn
at their own widths after the name, in the theme's chip colors, never over the name or the way out. When
the name and all of them do not fit there whole beside the way out (a long name, a narrow screen, the
Spot, whose name bar is a band across the top of the circle), they are drawn instead as a row at the top
of the page, all of them, as the add-on would have put them, and the page starts under it (as far below
as the root column's `spacing`). The device's own pill (the microphone off, a lost connection) keeps its
place at the end of the bar while it is up: the chips stay in the bar only if they all still fit whole
before it, and are otherwise the row at the top of the page for as long as it shows, so no chip's label is
ever cut and every view stays in reach. A page on the whole screen (`screen.full`) has no name bar: its
chips are always that row, at the top beside the × and the pill when they all fit there whole, and
otherwise under them. Only a page's root has a `bar`; a card, which has no name bar, a block below the
root and any other type refuse it. A device before this was added refuses a scene with a `bar`
(`bad_request`, as an unknown key); an add-on that also runs on older releases can tell them by
`hello`'s `device.version`, and send its chips as a row of its own there.

```json
{"type": "column", "spacing": "small",
 "bar": [
   {"type": "chip", "id": "view_shopping", "label": "Shopping"},
   {"type": "chip", "id": "view_plan", "label": "Plan"},
   {"type": "chip", "id": "view_cooking", "label": "Cooking", "selected": true}],
 "children": [{"type": "text", "id": "step", "text": "Stir the onions", "size": "title"}]}
```

**A list row's picture or icon.** A `row` that is a list's item may have, at its start, a small square
picture, by `name` (one put with `image.put`) or `url` (by an image's rules, counted among the page's
images and its 8 MB), or an `icon` (`mdi:…`; one the device's font does not have is drawn as nothing);
not both. The row is tapped by its `id` as before. A row anywhere else has neither.

`spacing` is `none`, `small`, `normal` (the default) or `large`. Any child of a row or a column may have
a `weight`, from 1 to 12: its share of the room the children without one leave. A button or a chip has
a label, an icon (`mdi:…`, as Home Assistant names one) or both, and must have an `id`. It is as wide
as its icon and label, padded, unless a weight in a row gives it more; then it draws them together in its
middle, as it does an icon alone. A label cut to fit (with "…") starts at its padding. Buttons and
chips can be tapped, and so can a list's item that has an `id`, as a whole, whatever its type: a row of
a recipe's picture and name, say. A button or a chip inside such an item is tapped as itself; a tap
anywhere else on the item sends the item's id.

An image is one of three:

- `name`: one the add-on put on the device with `image.put` under that name (below). This is the way
  for a photo the add-on has: sent once, shown by every scene that names it. A scene may name one that
  is not put yet; its place is drawn empty until it is.
- `url`: fetched by the device, never by the add-on's code, from an http or https address on the LAN or
  at Home Assistant's own host, with no user or password in it. The rule is held on the address
  actually dialed, whatever a name resolved to and wherever a redirect led: a private address (10/8,
  172.16/12, 192.168/16, fc00::/7) or one in 100.64/10, as Tailscale uses, and never the device itself,
  loopback, link-local or multicast; only the host Home Assistant was given as may be another address.
  The device's Home Assistant sign-in is never sent with it. It may take 10 seconds and 256 KB; one
  that fails is tried again after a minute, and its place is drawn empty meanwhile.
- `data`: a JPEG, a PNG or a WebP's bytes (base64 in JSON), which count toward the scene's 64 KB, so bytes suit
  an icon; the header is checked when the scene is set.

Each is at most 256 KB and 1280 by 800 pixels, either way up, and the device decodes it away from
drawing, so a page is drawn at once with the places of images still to come left empty.

```json
{"type": "column", "children": [
  {"type": "row", "children": [
    {"type": "chip", "id": "shopping", "label": "Shopping"},
    {"type": "chip", "id": "cooking", "label": "Cooking", "selected": true}]},
  {"type": "text", "id": "step", "text": "Step 2 of 5\nStir the onions", "size": "title", "max_lines": 3},
  {"type": "image", "url": "http://192.168.1.20:9000/api/media/recipes/1/images/original.webp", "fit": "cover"},
  {"type": "progress", "id": "timer", "timer": "local:abc"},
  {"type": "row", "children": [
    {"type": "button", "id": "back", "label": "Back", "icon": "mdi:arrow-left"},
    {"type": "spacer", "weight": 1},
    {"type": "button", "id": "next", "label": "Next", "icon": "mdi:arrow-right"}]}]}
```

**No PIN pad.** A scene, page or card, with ten or more buttons or chips anywhere in it whose labels
each read as a single digit is refused (`bad_request`, saying so): that is a PIN pad (the device's own
has 1 to 9, then back, 0 and OK), and the PIN pad is the device's own. A digit in any script counts
(fullwidth, Arabic-Indic, circled, Roman numerals), as does a keycap ("1️⃣": variation selectors and the
enclosing keycap are not counted), a digit in one pair of brackets ("(0)", "[1]"), and a letter or mark
drawn like one: O, o, Q, D, l, I and |, and the Greek and Cyrillic look-alikes of O and I. So does a button or chip with
no label whose icon draws a digit or such a letter (`mdi:numeric-7-circle`, `mdi:alpha-o`). A keypad of
digits is refused too, short of ten: three or more rows, in one column, card or list section, of
exactly three buttons or chips (spacers and buttons with other icons and no label aside) labeled with one or two characters
each, six or more of whose keys read as digits in the sense above. A page's name bar chips count as a
row ahead of its root's own rows (and of each of a root list's sections), since they can be drawn as a
row at the top of the page. So a calculator's digit keys are
refused; a number pad an add-on needs is a list or chips of other labels ("10", "+1"). A grid of letters,
emoji, arrows or icons (a remote, a D-pad, a soundboard, a game board) is taken. Labels are otherwise
free text.

**The card** holds only `column`, `row`, `text` (not `huge`, at most 3 lines and 200 characters),
`chip`, `progress`, `stepper`, `toggle`, one `image` and `spacer`: at most 12 blocks, 3 deep. Nothing on it scrolls or is a
button, and it has no page dots; it is a glance at the clock, and the page is where the add-on is used. A tap on one of its chips
sends `touch`, and on a stepper's − or + or a toggle `change`; a swipe puts the card away. Of several add-ons' cards the newest shows, and the others
keep their place behind it. A line card (`"form": "line"`, above) holds less: a `text` (`small` or `body`,
one line) or an `image`, or one `row` of them and `spacer`s, none with a `weight`.

### Limits

| Limit | |
| --- | --- |
| A scene, as JSON | 64 KB, after a patch as well as when set (and a message is 64 KB too) |
| Blocks | 500 on a page, 12 on a card, every one counted |
| Depth | 12 on a page, the root being 1, a child one more, a list's item two more than its list; 3 on a card |
| Words | a text block 1000 characters (200 on a card), a label 40, a heading 64; no control characters (C0, DEL, C1) but a text's line breaks, none that reorder text (U+202A to U+202E, U+2066 to U+2069, U+061C), no format characters (Unicode's Cf: the zero-width characters, U+2060 to U+2064, the soft hyphen, U+180E, U+FEFF, the tag characters), but a zero-width non-joiner or joiner (U+200C, U+200D) between two characters that are seen, as Persian and emoji sequences need; no line or paragraph separator (U+2028, U+2029), and at most 4 combining marks on a character |
| Digit keys | fewer than 10 buttons or chips in a scene labeled with one digit, or something drawn like one, each; no 3 rows of three keys of one or two characters in one column, card or list section with 6 or more of them digits or drawn like one (a PIN pad's keys, which is the device's own) |
| Lines | `max_lines` at most 20 (3 on a card, 1 on a line card) |
| Page dots | 2 to 50 in a `dots` block |
| Name bar | at most 4 chips in a page's `bar`, each held to a chip's limits |
| Images | 32 on a page, 1 on a card; 256 KB and 1280 by 800 pixels each; an address at most 2048 characters |
| Images kept | 8 MB an add-on, those put and those fetched together, each counted as its pixels at four bytes (or its bytes, when more); 64 put at once |
| Drawing | the page at most 10 times a second; the card at most once a second, once in 5 seconds over the night clock |
| Decoding | an add-on's images are decoded for the screen 8 at once, then 2 a second; the rest are drawn empty until their turn |
| `screen.open`, `screen.hold`, `panel.take` | one for each time a person asks (`screen.hold`: only Home Assistant calling a command or switch); 3 at once, then one every 10 seconds, the three together. The one `screen.open` an `answer.entities` allows is not counted |

A scene past a size, a count, a depth or a length is answered `too_large`; any other fault, `bad_request`.
Either way nothing changes. An add-on may set and patch as fast as its connection allows (20 a second):
each is checked and kept at once, and what is drawn is the latest, at most 10 times a second, so a
faster sender's frames are merged, never queued.

### Ops

#### scene.set

`{"on": "page", "scene": {…}}` sets the whole scene of the add-on's page, or with `"on": "card"` its
card, which shows over the clock at once. A `progress` tied to a timer must name one of the add-on's
own. `{"on": "card", "form": "line", "scene": {…}}` sets the card as a line card (above; its version
requires `card1` in the catalog); `form` is `line` or left out, and only the card has one.

#### scene.patch

`{"on": "page", "id": "timer", "block": {"type": "progress", "timer": "local:def"}}` replaces the block
of that id, wherever it is in the scene, so a chip's time or a ticked item does not send the page again.
The new block keeps the id (it may leave it out, and may not give another). The patched scene is held to
every limit; a patch of an id the scene does not have is `bad_request`.

#### screen.open, screen.close

`screen.open` asks for the add-on's page to be brought up, in answer to somebody: so "start cooking"
opens the recipe. It is allowed only for 5 seconds after an answer it is told of
([`answer.entities`](#showing-it)) or after a person asked something of the add-on, which
is one of its commands sent to it (from Home Assistant, by voice, or by its button), one of its switch
or text entities set from Home Assistant (a text since v1.6.87), or a tap on its
tile, its card or one of its blocks (a command that comes during a voice turn keeps that window open
until the turn ends, at most 30 seconds, and it starts again when the voice goes back to `idle`);
at any other time it is answered `busy`, and nothing is brought
up. Each time a person asks allows one open: an open that is answered `ok` uses it up, and so does the
owner putting the page away (the name bar's way out, or the back gesture), so a page somebody just
closed is not brought straight back. A command counts as somebody asking whoever runs it: a Home
Assistant automation that runs one of the add-on's commands (a schedule, a sensor) is a request too,
and its open lights the screen at night like any other. That is the owner's automation, and theirs to
choose; an add-on cannot run its own commands. Allowed at night, it lifts the night light, as a long press does, since somebody asked for the
page; and where the night turns the screen off (Screen at night set to off) it turns the screen on for
the page, as a tap on the dark screen does. Either way the night takes the screen back by its usual
rules, once the room has been quiet as long as after a touch. It still waits behind whatever is more pressing (a ring, a call, the settings, any
screen the device reserves), as the dashboard and Cast do, and `screen.state` says when it is in view.
When `screen.open` or `screen.hold` brings the page up during a voice turn, or while that turn's
answer is still on the screen (in answer to it, such as a picker list for a voice search), the page
shows right away with the turn drawn over it: its light, picture and captions, whatever **Turn screen**
is set to. The page keeps its taps, and a turn that follows straight on (a follow-up question about
the list, say) is drawn over it too. A turn begun later, from a quiet screen, is a new request: the page
waits behind it, as a page opened by hand from the drawer or the card always does.
It is `bad_request` with no page set.
A page that a `screen.open` brings up in answer to a voice turn's [`answer.entities`](#showing-it) is the
exception under a **Turn screen** that takes the whole screen: it shows what the answer is about, so only
the turn's light is drawn over it, with no picture and no words (a failed request still says so), and any
new request takes the screen from it, the page waiting behind. Cue light, Cue and captions, Rainbow and an
add-on's look with `over` are drawn over it as chosen.
`screen.close` asks for the page to be put away (and ends a `screen.hold` if the add-on was holding the
screen).

#### screen.hold, screen.release

With `screen.hold` (which requires `hold1` beside `api1` and `screen1` in the catalog, `screen` in
`capabilities`, and at least one command or `switch` entity so Home Assistant can trigger it; not
available on the Dots, which have no screen, or on the Skylight Calendar 15, whose two volume buttons
share one ADC line and are never reported held together, so they cannot release a held screen),
`screen.hold` brings the add-on's page up and holds the screen on it:

- It is allowed only within 5 seconds of Home Assistant calling one of the add-on's commands
  (`command`) or switching one of its `switch` entities (`entity.command`), and uses up that request as
  `screen.open` does; at any other time — on boot, on a timer, or after a screen tap — it is answered
  `busy`. `bad_request` with no page set.
- While held, the daemon's name bar still shows the add-on's mark and name, with no `×` button (nor the
  round way out at the foot on a Spot); swipes and the Spot's long press for the ring menu go nowhere;
  taps on the add-on's blocks still send `touch` and `change`; and the page does not close on the idle
  wait (night dimming still runs by its usual rules).
- Settings, drawers, cameras, calendars, weather, reminders, announcements, non-critical notifications,
  pop-ups, Cast, custom screens, the deck and video stay out of the way while the screen is held. Calls,
  alarm and timer rings, the setup page's let-in, hotel or guest Wi-Fi sign-in, critical notifications
  and voice turns still show as usual, and return straight to the held page when they finish.
- `screen.release` lets the hold go and leaves the page up normally (with its close button and idle
  wait back); `screen.close`, the add-on stopping, its last connection closing, or another add-on taking
  a hold ends it too.
- The owner can always end a hold without Home Assistant: hold **Volume Up and Volume Down together for
  5 seconds** on the device, or press **Release the screen** on the add-on's card on the setup page
  (where the card notes in bold: "Holding the screen on its page."). Both put the page away and send
  `screen.state` `{"on": "page", "shown": false}`.

#### panel.take, panel.release

With `panel` (which requires `panel1` beside `api1` and `screen1` in the catalog and `screen` in
`capabilities`; not available on the Dots, which have no screen), an add-on can run its own display
server (such as `cage` on DRM/KMS or `Xorg` on `/dev/fb0`) full screen while TECHO5 mixes its sound
and handles every way out:

- `panel.take` (`{}`) is allowed within 5 seconds of a tap on the add-on's tile, card or page, one
  of its Home Assistant commands or `switch` entities, or a command the voice assistant calls (an `answer.entities` does not allow it, nor take
  such a request away), and uses up that request once `panel.take`
  succeeds. When a command arrives during a voice turn on the device, answer the command first so the
  device can speak its reply; a `panel.take` answered `busy` (`voice`) while the turn is still active
  does not use up the 5-second window or a rate-limit token, and the 5-second window restarts when the
  voice turn returns to `idle`.
  Before answering, the daemon stops painting, releases DRM master (`techo5-gpu`) or leaves `/dev/fb0`
  idle, keeps the backlight lit and a keep-awake hold active, and hands `/dev/dri/card*`,
  `/dev/dri/renderD*` and `/dev/fb0` (`0600`) to the add-on's user.
- It answers `{"kind": "drm" | "fbdev", "device": "/dev/dri/card0", "render_node": "/dev/dri/renderD128", "connector": "DSI-1", "width": 800, "height": 1280, "rotation": 270, "audio_socket": "/run/techo5-addons/<id>/audio.sock", "audio_rate": 48000, "audio_channels": 2, "seat_socket": "/run/techo5-addons/<id>/seat.sock", "inputs": [{"path": "/dev/input/event7", "name": "8BitDo Pro 2", "kind": "gamepad"}]}` and sends `panel.state` `{"active": true}`. On `"drm"`, `rotation` is the Wayland `wl_output` transform (`270` on portrait Echo Show 5 and 8 and Lenovo ThinkSmart View, `0` on landscape panels) and `seat_socket` is a `0600` Unix stream socket (`SO_PEERCRED`-checked) speaking the `seatd` wire protocol for one seat (`seat0`), so a Wayland compositor such as `cage` can run with `LIBSEAT_BACKEND=seatd SEATD_SOCK=<seat_socket>` and participate in disable/enable seat handshakes while `echod` retains and manages DRM master on the leased card node (all other device paths are refused). If the seat socket cannot be made, the panel is still leased and `seat_socket` is omitted (`video.stream.open` then answers `busy`). On `"fbdev"`, `rotation` is the clockwise rotation in degrees (`90` for Xorg `Rotate "CW"` on portrait Echo Show 5 and 8, `0` on Echo Spot) and `seat_socket` is omitted.
- Built-in touchscreen and button `/dev/input/event*` nodes stay `0600 root:root` in the daemon; calibrated contacts in the upright visible frame (`0..VisibleW-1`, `0..VisibleH-1`) arrive as `panel.touch` `{"id": 0, "phase": "down" | "move" | "up" | "cancel", "x": 120, "y": 80}` (`id` `0..9` identifies each simultaneous finger from `"down"` through `"up"` or `"cancel"`, `0` for a single finger), and a short tap of the Action button arrives as `panel.key` `{"key": "back"}`. Any Bluetooth game controllers or keyboards explicitly paired on the device have their `/dev/input/event*` nodes lent (`0600`) to the add-on's user while `active` is true (`inputs` on `panel.take`, and `panel.input` `{"inputs": […]}` whenever one connects or disconnects mid-session) and reclaimed on release.
- Connecting to `audio_socket` (`AF_UNIX`, `SOCK_STREAM`, checked by `SO_PEERCRED`) streams raw interleaved `S16_LE`, 48000 Hz, 2-channel PCM (`4` bytes per stereo frame) at unity gain through TECHO5's speaker player, following its volume steps, ducking, quiet hours, Bluetooth sink and wake-word echo reference at exact 48 kHz codec pace.
- `panel.release` (`{}`) after closing the display nodes restores `0600 root:root`, resets the framebuffer and `techo5-gpu`, repaints TECHO5 and sends `panel.state` `{"active": false, "reason": "addon"}`.
- Swiping down from the top edge (`y <= 20`, `dy >= 72`: `"gesture"`), holding **Volume Up and Volume Down together for 5 seconds** (`"buttons"`), pressing **Release the screen** on the setup page (`"device"`), starting a voice turn (`"voice"`), or any ringing alarm/timer, doorbell, call, PIN prompt, network sign-in or critical/let-in notice (`"preempted"`) reclaims the panel at once and sends `panel.state` `{"active": false, "reason": "…"}`.

#### image.put, image.drop

`{"name": "photo_1", "data": "…"}` keeps a JPEG, a PNG or a WebP (base64, at most 256 KB and 1280 by 800
pixels either way up, its header checked) on the device under the name, for image blocks of that
`name` to show; a put of the name again replaces it, and every scene that shows it is drawn again.
`{"name": "photo_1"}` to `image.drop` lets it go. Both answer `{"used": 2000000, "budget": 8388608}`:
how much of its 8 MB the add-on's images take now, each counted as its pixels at four bytes (or its
bytes, when that is more), which is what it takes decoded.

A put that would take the add-on past 8 MB is refused, `too_large`, and nothing it put is let go to
make room: drop one first. Images the device fetched by address count toward the same 8 MB, but are
its own copies, which it can fetch again, so they make room for a put or another fetch, the least
recently drawn first, but never one the page or the card shows now, nor one drawn in the last 5
seconds: that would leave a hole in what is on the screen. One let go is not fetched again for 10
seconds. An image by address with no room left (the page shows more than 8 MB of them) is not kept,
its place drawn empty, and tried again after a minute, as one that failed is. Images are kept in RAM only, never written to the device's storage, and go with the add-on's
last connection as its scenes do.

#### card.clear

Takes the add-on's card away from over the clock. It is out of view at once: no tap reaches it, nor a
card set after it until the device has drawn that one.

### Events

#### touch

`{"id": "next", "on": "page"}`: a tap on one of the add-on's buttons or chips, or on a list's item with
an id, on its page or its card. Only for what is in view.

#### change

`{"id": "servings", "on": "page", "value": 5}`, `{"id": "warm", "on": "card", "value": true}` or
`{"id": "step_dots", "on": "page", "value": 3}`: a tap that changed one of the add-on's steppers (the
number it made it, held to its range and places), toggles (its new state) or page dots (the dot it lit,
from 0, always one of the block's) on its page or its card. One shape for all three: `value` is a
number for a stepper and page dots and true or false for a toggle. Only for what is in view, and only
off a drawing of the block as it is now, as for `touch`. A tap on a stepper, a toggle or a dot is a tap
on the add-on's block, so, as any such tap, it counts as a person asking (`screen.open`); the add-on's
patch after it does not.

#### swipe, back

`{"direction": "left"}` or `"right"`: a swipe across the page in view. `back` (no data): the back
gesture on the page in view. What it does is the add-on's: a step back within its page, or
`screen.close`. The name bar's own way out is the daemon's, and always leaves.

#### screen.state

`{"on": "page", "shown": true}` (with `"held": true` while the add-on holds the screen): the add-on's
page came into view, changed its hold while in view, or went out of it (`false`), as when
the owner leaves it or a ring covers it. A page brought up before the add-on set one (its tile tapped as
it starts) comes into view the moment it is set. `{"on": "card", "shown": false, "dismissed": true}`: the
owner swiped the card away; it is gone until the next `scene.set` of the card. Of the card nothing else
is said: it comes and goes with the clock, and when it is in view would tell an add-on when somebody is
in the room looking at the clock.

### The whole screen (`screen.full`)

With `screen.full` (which requires `page1` beside `api1` and `screen1` in the catalog, and `screen`
beside it), the add-on's page is drawn on the whole screen, with no name bar: for a page meant to be
browsed from across the room, a wall of posters or channels, that would lose a row to a bar that only
carries the add-on's name. The device still owns the way out. On a Show it draws a × in a round button
in the top right corner, over the scene, after it, so nothing in a scene can cover or move it; on a Spot
the way out is at the foot of the circle, as on any page there. A swipe down that starts within a name
bar's height of the top edge leaves too; one that starts lower scrolls a list, as on any page. The
device's own pill (the microphone off, a lost connection) goes beside the ×. Everything else is as for any
page: the scene is laid out in the screen less its margins, the back gesture and the add-on's swipes
reach it, and a page held with `screen.hold` has no way out drawn and the top swipe does nothing. The
add-on can put its own title in its scene. It is a line on the consent screen, and a catalog reviewer
lets it through only for a page that needs the room.

### Out of the drawer (`"drawer": false`)

An add-on with the `screen` capability whose page is only ever brought up by a command or an event, never
opened by hand (a picker that comes up in a voice flow, say), may set `"drawer": false` in both
`addon.json` and its catalog entry (which must then include `"page1"` in `requires`). It has no tile
under the drawer's Add-ons tab (on a Spot, no item on the add-ons dial), and with no other add-on with a
tile the tab is not there. Nothing else changes: it runs, answers its commands and entities, its page
opens when it brings it up (`screen.open`, in answer to somebody), and the setup page lists it as any
other add-on, where the owner can always stop or remove it. Without the `screen` capability the field is
refused, and `"drawer": true` is the same as leaving it out. A catalog reviewer lets it through only for a
page that is brought up by a command or an event: a page meant to be browsed at leisure keeps its tile.

### What stays

Scenes and images are in memory only, the add-on's own: another add-on can neither see nor patch them,
and touches go only to the add-on whose block was tapped. The device's decoded copies of its images are
kept under its id and the bytes' SHA-256, so one add-on's image never stands for another's, and go with
it too. Its page, its card and its images go when its last connection closes,
when it stops and when it is removed, so a crashed add-on leaves no buttons that nothing answers; it
sets them again after `hello`. A page that was up is put away then (`screen.state` shown false is not
sent: the connection it would go to is gone), and does not come back by itself when the add-on connects
again: the owner opens it again from its tile, or the add-on with `screen.open` in answer to somebody.
Only a page opened before the add-on had set one (drawn waiting for it) is in view the moment the add-on
sets it. Its tile is under the Add-ons tab while it runs, unless it is out of the drawer (`"drawer": false`).

## Turn styles (`turn1`)

An add-on with `turn.style` gives the device a look for its voice turns: pictures for each phase of a
turn on the screen, colors for the light ring, or both, given once, which the daemon plays while
somebody talks to the device. The add-on's name, as its catalog listing gives it, becomes a choice on
the Turn screen setting (in Home Assistant and on the device) where there is a screen, and on each wake
word's Wake word effect, Thinking effect and Replying effect lists where there is a ring, there while
the add-on is installed ("(add-on)" after a name an effect of the device's own has, such as Pulse). Nothing of the add-on runs during a turn: the daemon
decodes the frames when the pack arrives and draws them itself, in the room the built-in pictures
have, with the turn's words, captions and night dimming exactly as for them. The add-on sees nothing of
what is said; with `voice.events` beside it, it knows when a turn happens, as any such add-on does.

Like scenes and images, frames and the pack are kept in RAM only and go with the add-on's last
connection: put them again after `hello`. While there is no pack (the add-on stopped, is restarting, or
its pack is still being decoded) a turn chosen in its look is drawn as Classic, and the choice stays.
Removing the add-on takes the choice away, and the setting reads Classic.

### turn.frame

`{"name": "mouth_2", "data": "<base64>"}` keeps one frame by name (lowercase letters, digits and
underscores, starting with a letter): a JPEG, a PNG or a WebP of at most 256 KB and 600 by 600 pixels,
with transparency where the picture should let the screen show through. It answers
`{"used": 4718592, "budget": 12582912}`: frames count four bytes a pixel, at most 12 MB together, and at
most 120 frames. A put of a name again replaces that frame; a frame the pack shows, put again, is
decoded again. Like `image.put`, a `turn.frame` may be longer than the 64 KB of other messages. Each put
is a request like any other, held to 20 a second: put a pack's frames at ten a second or so, which for
50 frames takes five seconds after `hello` (turns look Classic until the pack is set).

### turn.pack

```json
{"place": "above",
 "phases": {
   "listening": {"frames": ["glow_1", "glow_2", "glow_3"], "fps": 8, "loud": ["ring_0", "ring_1", "ring_2"]},
   "thinking":  {"frames": ["spin_1", "spin_2", "spin_3", "spin_4"], "fps": 12},
   "replying":  {"frames": ["glow_1"], "fps": 1, "loud": ["mouth_0", "mouth_1", "mouth_2", "mouth_3"]},
   "done":      {"frames": ["smile_1", "smile_2", "smile_3"], "fps": 10, "once": true},
   "failed":    {"frames": ["sad"], "fps": 1, "night": ["sad_dim"]}}}
```

- `place`: `above`, over the words across the screen, as the Orb is drawn; or `beside`, at the left of
  the words, as the Face is. The Spot's round screen has no room beside, so either is drawn above.
- `over` (optional): what the pictures are drawn over. `plain`, or left out: the turn's own page, the
  pictures and the words on a plain ground, as the Orb and the Face are drawn. Anything else lays them
  over the page that is up, see "Over the page" below.
- `shade` and `at` (optional, only when laid over the page): how dark the shade behind the pictures is,
  and a place of the look's own for them.
- `phases`: `listening` (a turn opened), `thinking` (Home Assistant is working on an answer),
  `replying` (the answer is being said), `done` (the answer said, its words still up) and `failed`
  (the turn ended without one). `listening` is required; a phase left out borrows: `thinking` and
  `replying` from `listening`, `done` from `replying`, `failed` from `done`.
- In a phase, `frames` play in order, `fps` a second (1 to 30), over and over, or once with the last
  held (`once`). `loud` (2 to 8 frames, quiet to loud; `listening` and `replying` only) picks a frame by
  how loud the voice is, drawn over the frame by time: a mouth, a swelling ring. A phase may have only
  `loud`. `night` frames are played in place of `frames` while the screen is dimmed for the night;
  without them the daemon dims the day frames.
- The device draws a turn as often as its fastest phase asks (at most 30 a second), and ten a second
  where a phase follows the voice, or as often as that phase's or the pack's `fps` if that is more. After
  each frame it waits at least as long as the frame took to draw, so that the voice and the reply have
  the processor: a screen that takes more than half a frame's period to draw it shows fewer frames.

The daemon scales every frame to fit the room, its shape kept, in the middle. Every name must be a
frame put already; the pack replaces the last one, and a pack that is refused leaves the last one in
place. A frame that does not decode leaves the whole pack out, as Classic.

#### Over the page

With `over` the look is not a page of its own: the page that is up stays (the clock, a photo, a
dashboard), a turn screen of the device's own is drawn over it as it is, and the daemon lays the
pack's pictures over the page with it:

```json
{"place": "beside", "over": "rainbow", "shade": 0.6,
 "phases": {"listening": {"frames": ["eyes_1", "eyes_2"], "fps": 8},
            "replying":  {"frames": ["eyes_1"], "fps": 1, "loud": ["mouth_0", "mouth_1", "mouth_2"]}}}
```

- `over` names the turn screen, by the value the Turn screen setting keeps for it: `cue` (Cue light:
  the light along the edge), `captions` (Cue and captions: the light, and the words over the foot of
  the page), `rainbow` (Rainbow: the glow round the edge and the words on a card of glass). Or `page`:
  the page with no words of the device's, for a look that says all of it itself. The device's light
  that it is listening stays, under `page` too, and is drawn over the add-on's pictures wherever `at`
  puts them: no look hides that the microphones are open.
- The list is not closed. Any turn screen of the device's that leaves the page up can be named, and
  one a later version adds can be named from that version on, with no change to this API. A device
  that does not have the turn screen named (an older version, a Spot or a tablet asked for Rainbow),
  and a name of a turn screen with a page of its own (`orb`, `face`), draw the pack as `plain`: so a
  pack is never refused for its `over`, and one pack serves every device.
- `place` `above` puts the pictures in the middle across the page: over Rainbow in the room between the
  top of the screen and the card, over a cue between the light and the captions. `beside` puts them at
  the right of the page; over Rainbow the card moves to the left, narrower. In either, the pictures are
  in the largest square the room holds.
- `at` (optional) puts them where the look says instead: `{"x": 0.5, "y": 0.3, "size": 0.4}`, the
  middle of the pictures across and down the screen (0 to 1) and their side as a part of the screen's
  shorter side (0.05 to 1). They are kept on the screen whatever it says. With `at`, Rainbow's card
  stays in the middle.
- `shade` (optional, 0 to 1; left out, 0.6): the page under the pictures can be as bright as paper, so
  the daemon darkens a soft oval behind them, by `shade` in its middle and by nothing at its edge. 0
  is none, 1 is black behind the pictures. Rainbow's card and its words are left as they are.
- Over Rainbow the pictures come and go with its light, never on the screen without it. Over the cues
  they are up while the cue is: with `captions` through `done` and `failed`, while the words are up;
  with `cue` and `page` until the answer has been said, since nothing of such a turn is left on the
  screen after it. They play by time and by the voice's loudness as on a page of their own, and the
  page is drawn again as fast as they play while they move. Frames are best drawn with transparency
  round them: whatever they do not cover is the page.
- Everything the turn screen does stays as it is: taps go to the page, a tap on the captions puts them
  away, and a page waiting on an answer from somebody (a call, the PIN, a camera) gets neither the cue
  nor the pictures. At night, and over the red clock face, Rainbow gives way to the light and captions
  as it does by itself, and the pictures are drawn with those, dimmed, or as the pack's `night` frames.
- An older device, from before `over`, refuses a pack with `over`, `shade` or `at` (`bad_request`,
  since it does not know the keys): an add-on that wants both sends the pack again without them.

On the Spot the face that is up stays the same way, under `cue`, `captions` and `page`: the pictures are
in the middle of the round face, above the captions when there are some, whichever `place` the pack
gives (or where `at` says), and the rim says the turn as it always does, under `page` too.

The fake daemon draws such a look over its home page with the turn screen it names, each phase a
moment into a turn.

A pack may also, or only, have a ring look, for the Dots:

```json
{"ring": {
   "listening": {"frames": [["4fc3f7","1a5f80","000000","000000","000000","000000","000000","000000","000000","000000","1a5f80","4fc3f7"]], "fps": 1},
   "thinking":  {"frames": [["4fc3f7","000000","000000","000000","000000","000000","000000","000000","000000","000000","000000","000000"], ["000000","4fc3f7","000000","000000","000000","000000","000000","000000","000000","000000","000000","000000"]], "fps": 12},
   "replying":  {"frames": [["ffffff","ffffff","ffffff","ffffff","ffffff","ffffff","ffffff","ffffff","ffffff","ffffff","ffffff","ffffff"]], "fps": 4, "once": true}}}
```

Each frame is the ring's 12 segments, clockwise from the top, as `rrggbb` (`000000` leaves a segment
dark); `fps` and `once` are as for the screen, at most 120 ring frames in all. `listening` is required,
and `thinking` and `replying` borrow it when left out; the ring shows a turn only in these three, and
goes back to its resting look when the turn ends. Chosen as the Wake word effect with Thinking and
Replying left on Default, the look plays all three; chosen on one of the lists, it plays that phase.
The ring's own signals (a muted microphone, a timer ringing, a failure, a volume change) are drawn over
a look as over the device's own effects. While the add-on is not running, a turn chosen in its look
shows Pulse, the default wake effect. A pack with only a ring look has no `place`.

On a Dot, `turn.frame` checks a frame as a Show does and lets it go, so one add-on, sending the same
frames and pack, serves every device.

### turn2

`turn2` adds four optional fields to `turn.pack` for screen looks (`phases` required; ring-only packs
may not set them). Every field is optional, and a version whose pack relies on any of them declares
`"turn2"` beside `"api1"` and `"turn1"` in its catalog entry's `requires`: because `turn.pack` is sent
at run time rather than declared in `addon.json`, the catalog cannot infer `turn2` automatically, and
listing `"turn2"` makes devices from before `turn2` skip that version instead of refusing the pack.

```json
{
  "place": "beside",
  "fps": 6,
  "heading": {
    "position": "above",
    "phases": {
      "listening": {"phase_name": true},
      "thinking": {"text": "Checking"},
      "replying": {"phase_name": true}
    }
  },
  "words": {
    "heard_color": "#8ecae6",
    "reply_color": "#ffd166",
    "weight": "bold",
    "letter_spacing": 2,
    "align": "center"
  },
  "font": "Comic Neue",
  "phases": {
    "listening": {"frames": ["glow_1", "glow_2"]},
    "thinking": {"frames": ["spin_1", "spin_2", "spin_3"], "fps": 12},
    "replying": {"frames": ["glow_1"], "loud": ["mouth_0", "mouth_1", "mouth_2"]}
  }
}
```

- `heading` (optional): a short heading drawn by the device for `listening`, `thinking` and `replying`
  (any non-empty subset of those three phases). `position` is `"above"` (default) or `"below"` the
  turn's words. Each phase sets either `"text"` (at most 32 characters, cleaned and checked like other
  add-on text) or `"phase_name": true` to show the device's own translated phase name in the screen's
  language, never both. The `replying` heading stays while the answer lingers (`done`) so the words do
  not jump, and the heading follows night dimming like the words do.
- `words` (optional): styles what was heard and the answer, or suppresses them completely:
  - As an object (all keys optional):
    - `heard_color` and `reply_color`: `#rrggbb` hex colors. At night the device dims chosen colors
      into its warm red palette so a pack does not light up a dark room.
    - `weight`: `"regular"` (default) or `"bold"`.
    - `letter_spacing`: extra pixels between characters at the Show 5 scale, `0` to `8`, scaled for
      other screens.
    - `align`: vertical alignment of the words band beside the picture (`place` `"beside"` on Shows):
      `"top"`, `"center"` (default) or `"bottom"`.
  - As the string `"none"` (`{"place": "above", "words": "none", "phases": ...}`): a picture-only
    look where the device draws no heard or answer words (nor caption text when laid over `captions`).
- `font` (optional, at most 80 characters): the name of a font the owner has installed on the setup
  page (the same custom fonts used for the screen and clock), matched case-insensitively against the
  font's name on the setup page, its family name, or its file name with or without extension. Add-ons
  never ship font files, and the device's built-in fonts (Comic Neue among them) are never matched,
  only the owner's; if the device has no matching installed font, it falls back silently to its
  own font.
- `fps` (optional, `1` to `30`): a pack-wide frame rate used by any phase whose own `fps` is omitted;
  a phase's `fps` (`1` to `30`) overrides the pack's rate for that phase. Every phase with `frames`
  must end up with an `fps` (its own or the pack's).

On the Echo Spot's round screen the heading is drawn centered above (or below) the words, letter
spacing scales to the smaller face, and `align` beside the picture does not apply. On Echo Dots, which
draw a light ring rather than words, `turn2`'s screen fields are ignored.

### turn.clear

Lets the pack and every frame go; turns in the add-on's look are drawn as Classic until the next
`turn.pack`.

## Skins (`skin1`)

An add-on with `screen.skin` gives the device a whole-screen look written as data: a JSON skin pack
and optional PNG or JPEG images covering the palette, a built-in font, card shapes and fills, how
active tiles show their state, an optional panel filter, an optional home clock backdrop, and a
background behind the clock and drawn dashboard. Nothing of the add-on runs while the screen is drawn,
a skin pack carries no font files (only fonts the device already ships) and no sounds, and the add-on
sees nothing on the screen.

A version that uses `screen.skin` declares `"api": 1` and `"capabilities": ["screen.skin"]` in
`addon.json`, repeats both in its catalog entry with `"skin1"` beside `"api1"` in `"requires"`, and
names `"show"`, `"spot"`, or both in `min_techo5` — never `"dot"`. The catalog refuses a version with
`screen.skin` that names the Dot, and on a device without a screen every skin op is answered
`unavailable`.

```json
{"version": "0.1.0", "requires": ["api1", "skin1"], "api": 1,
 "capabilities": ["screen.skin"], "min_techo5": {"show": "v1.6.67", "spot": "v1.4.67"},
 "...": "the rest as for any version"}
```

An installed add-on granted `screen.skin` appears after the built-in skins on the **Screen skin**
select (in Home Assistant and on the device) as `"Pack name (Add-on name)"`, or the add-on's name
alone before its first pack arrives (and when the pack's name is the same as the add-on's). The pack
name is the first pack's: a later pack with another name keeps the label until the device restarts,
so the list Home Assistant reads does not change with each pack. A label
that is already a built-in skin's or another add-on's has the add-on's id added, `"LCARS [its-id]"`.
Files and the pack are kept in RAM only, never written to storage, and go with the add-on's last connection,
when it stops, or on `skin.clear`: put them again after `hello`. While the add-on is restarting or
stopped (or before its pack arrives), the owner's choice stays selected on **Screen skin** (keeping
the last pack's label while restarting so the option list does not churn) and the screen wears no
skin until the pack is back. Removing the add-on takes the choice away, and the setting reads None.

Put every image file the pack names first with `skin.file`, one at a time, then send the pack JSON
with `skin.pack`. Every file the pack names must have been put, and every file put must be named by
the pack: an extra file not referenced by the pack makes `skin.pack` refused. To drop a file when
updating a pack, call `skin.clear` first, then put the files the new pack uses and send `skin.pack`.

### skin.file

`{"name": "weave.png", "data": "<base64>"}` keeps one image file of the add-on's skin pack by name,
checked before any pixels are decoded. It answers `{"used": 65536, "budget": 16777216}`: how much of
`MaxSkinBudget` (16 MB) the add-on's put skin files take in RAM, each counted as its pixels at four
bytes each, eight for a 16-bit PNG (`width × height × 4` or `× 8`, or its raw byte length when
larger; `addonapi.SkinFileCost`).

- **Name**: 1 to 32 lowercase ASCII letters, digits, `-` and `_`, followed by `.png`, `.jpg` or
  `.jpeg` (`^[a-z0-9_-]{1,32}\.(png|jpg|jpeg)$`).
- **Format**: PNG or JPEG only (no WebP), matching the file extension (`.png` must be a PNG header;
  `.jpg` and `.jpeg` must be a JPEG header).
- **Dimensions**: 1 to 2560 pixels on each side, and at most 2,304,000 pixels in all (1920 by 1200).
- **Size and count**: at most 256 KB (`MaxImage`, 262,144 bytes) of image data per file, at most 8
  files in a pack, at most 16 MB (`MaxSkinBudget`) of decoded pixel budget across all put files, and
  at most 4 MB (4 MiB) across the manifest JSON and all raw file bytes together when `skin.pack` runs.
- Like `image.put` and `turn.frame`, a `skin.file` message may be longer than the 64 KB of other
  messages (up to 345 KB, 353,624 bytes), read and answered one at a time per connection and held to the 20 requests
  a second limit. Putting a name again replaces its bytes; a pack already in force keeps the bytes it
  was checked with until the next `skin.pack` is accepted.

### skin.pack

`{"pack": {…}}` gives the device the pack's JSON manifest (as a JSON object, within the 64 KB message
limit). The device checks the pack whole against the files put so far and answers
`{"warnings": […]}` (with `warnings` omitted when empty). Unknown fields anywhere in the JSON, empty
input, `null`, or trailing data are refused. If any check fails, the pack is refused whole
(`bad_request`) with every reason in the error message, and any pack already in force stays as it was.
If the files are cleared or the connection closes while the pack is checked, the device answers
`unavailable`. The pack in force given again, with no file put since, is answered as it was, without
being checked or drawn anew. Otherwise an add-on's packs are checked one at a time (`busy` while one
is) and at most once a second, taken or refused (`rate_limited`, saying how long to wait).

- `skin` (required): format version; must be `1`.
- `id` (required): 1 to 24 lowercase ASCII letters and digits (`a-z`, `0-9`). It is the pack's own id;
  the device keys an add-on's choice on **Screen skin** by the add-on's id, so it never collides with
  a built-in skin or another add-on.
- `name` (required): 1 to 24 printable characters after trimming leading and trailing whitespace, with
  no control characters.
- `colors` (required): every color is an exact `#rrggbb` hex string:
  - Required: `ground` (screen background), `accent` (primary highlight), `text` (main text), `dim`
    (secondary text) and `rules` (dividers and card outlines).
  - Optional: `card` (card and tile surface; omitted, derived from `ground` by adding 18 per channel
    on dark grounds or subtracting 12 on light grounds, clamped to 0..255) and `on` (active tile
    color; omitted, copied from `accent`).
- `font` (optional): one of the fonts the device ships: `""` (Go, the default), `inter`,
  `museomoderno`, `exo`, `overpass`, `saira`, `comicneue`, `opensans`, `googlesansflex`, `gomono`, or
  the skin fonts `antonio` and `c64`. An unknown font name does not fail validation: the device clears
  `font` to `""`, draws in the default font, and returns a warning in `warnings`.
- `filter` (optional): `""` (none) or `"eink"` (monochrome paper-and-ink filter applied to panel rows;
  lifted on frames with status or safety colors such as the red night clock, muted-microphone mark,
  live Talk, or Spot camera mark).
- `clock` (optional): `{"backdrop": "…"}` — `""`, `"none"`, or one of the device's built-in home clock
  backdrops (`lcars`, `c64`, `basic`, `synthwave`, `hal`, `prairie`, `earthrise`, `controlroom`),
  drawn on Echo Show home clocks.
- `card` (optional):
  - `radius`: `0` to `40`, in pixels at the Show 5's 960 px width (scaled to other screens and capped
    at half the card's shorter side). `0` draws square corners; leaving `radius` out keeps each card's
    own default corner radius.
  - `outline`: `0` to `4`, stroke width in Show 5 pixels, drawn in `colors.rules` (`0` or omitted for
    none).
  - `fill`: `""` (default fill), `"solid"` (flat `colors.card`), `"gradient"` (top-to-bottom from
    `colors.card` to `card.gradient`, which is required as `#rrggbb`), or `"texture"` (tiles
    `card.texture`, required as a file name put with `skin.file`, at its own pixel size over the card
    fill).
  - `shadow`: `0` to `1`, drop shadow strength (`0` or omitted for none).
  - `blur`: `0` to `1`, frosted glass: a card that sits on the backdrop (the home clock's panels, the
    drawn dashboard's tiles) shows what is behind it blurred, this far, under its fill made
    see-through by as much, but never so far that the words read under 4.5:1 over what is behind
    it (a photo the pack does not carry thickens the fill). A frosted card draws no `texture`.
    Drawers, sheets and other cards over a page keep their plain fill.
  - `glow`: `0` to `1`, a soft light of `colors.accent` around those same cards.
- `on` (optional): `{"style": "…"}` — how active dashboard tiles indicate their state: `""`, `"fill"`
  (tints the card toward `colors.on`, or the entity's own color, stepped back if needed to keep text
  at 4.5:1), `"glow"` (soft outer halo plus tinted fill), `"brightness"` (fills adjustable tiles from
  the left to their level; falls back to `"fill"` on non-adjustable tiles), or `"outline"` (stroked
  border in the active color).
- `background` (optional): `{"kind": "…", "image": "…"}` — what sits behind the home clock and drawn
  dashboard on Echo Shows: `""` or `"color"` (plain `colors.ground`), `"image"` (scales
  `background.image`, required as a file name put with `skin.file`, to cover over `colors.ground`; on
  the home clock a named `clock.backdrop` or an active slideshow wins), or `"slideshow"` (places the
  active photo slideshow behind the drawn dashboard as well as the clock, with a dark wash). On the
  Echo Spot, the round screen keeps its plain ground for all background kinds.

**Readability.** Every foreground role — `text`, `dim` and `accent` — must reach at least **4.5:1**
WCAG contrast against every surface it can sit on:

- `colors.ground`,
- `colors.card` (explicit or derived),
- all 16 steps of the card gradient (channel by channel from `colors.card` to `card.gradient`) when
  `card.fill` is `"gradient"`,
- every cell mean in a 16 by 16 grid (or fewer cells along a side shorter than 16 px) of
  `card.texture` (with semi-transparent pixels composited over `colors.card`), and
- every cell mean in a 16 by 16 grid of `background.image` (with semi-transparent pixels composited
  over `colors.ground`).

Solid surfaces report every failing pair; gradients and images report the worst failing step or cell
per failing foreground color. Each failure reads `<role> #<rrggbb> on <surface> #<rrggbb> reads at
<ratio>:1; 4.5 is needed`, for example:

```
the skin pack is refused: dim #666666 on the ground #000000 reads at 3.66:1; 4.5 is needed
```

In Go, `addonapi.ValidSkinPack(pack, files)` checks a pack and its files as the device does (all but
the font, which only the device knows), the files' 16 MB budget included, so an add-on's own tests can hold its pack to it:

```go
func TestTheSkinFits(t *testing.T) {
	if _, err := addonapi.ValidSkinPack([]byte(packJSON), map[string][]byte{"weave.png": weavePNG}); err != nil {
		t.Fatal(err)
	}
}
```

### skin.clear

Arguments: `{}`. Lets the add-on's skin pack and every file it put go; the screen wears no skin until
the next `skin.pack`.

### Example

A complete pack JSON (with a dark pine-and-brass palette and a tiled card texture):

```json
{
  "skin": 1,
  "id": "pinebrass",
  "name": "Pine & Brass",
  "colors": {
    "ground": "#0f1a16",
    "card": "#192923",
    "text": "#eef2eb",
    "dim": "#a6b8ae",
    "accent": "#e0b65c",
    "rules": "#2f473e",
    "on": "#f0c96e"
  },
  "font": "opensans",
  "card": {
    "radius": 12,
    "outline": 1,
    "shadow": 0.3,
    "fill": "texture",
    "texture": "weave.png"
  },
  "on": {
    "style": "brightness"
  },
  "background": {
    "kind": "color"
  }
}
```

In Go, using `Client.PutSkinFile`, `Client.SetSkinPack` and `Client.ClearSkin`:

```go
c, err := addonapi.Dial(ctx, "")
if err != nil {
	return err
}
defer c.Close()

if _, err := c.PutSkinFile(ctx, "weave.png", weavePNG); err != nil {
	return err
}
warnings, err := c.SetSkinPack(ctx, packJSON)
if err != nil {
	return err
}
for _, w := range warnings {
	log.Printf("skin warning: %s", w)
}
// Keep the connection open while the skin is offered; closing it drops the pack.
for ev := range c.Events() {
	if ev.Event == addonapi.EventShutdown {
		_ = c.ClearSkin(ctx)
		return nil
	}
}
return c.Err()
```

### Testing with the fake daemon

Run the add-on against `techo5-addon-fake` to validate files, readability and JSON rules without a
device, and pass `-png` to render previews of the skin across four screens:

```
cd echod
go run ./cmd/techo5-addon-fake -manifest ../path/to/addon.json -png preview.png -- ../path/to/your-addon
```

The fake logs the skin pack as accepted (or every reason a device would refuse it) and writes
`preview-skin-clock.png`, `preview-skin-dashboard.png`, `preview-skin-settings.png` and
`preview-skin-drawer.png`.

## Home faces (`face1`)

An add-on with `screen.face` lets the owner choose its page as the device's home screen instead of the
clock during the day: its page scene (`scene.set`, `scene.patch`, its images) is drawn on the whole
screen whenever the clock would be drawn, with no name bar and no × close button. It takes the clock's
place and nothing else: everything that outranks the clock outranks the face too.

A version that uses `screen.face` declares `"api": 1` and `"capabilities": ["screen", "screen.face"]`
in `addon.json`, repeats both in its catalog entry with `"screen1"` and `"face1"` beside `"api1"` in
`"requires"`, and names `"show"`, `"spot"`, or both in `min_techo5` — never `"dot"`. The catalog
refuses `screen.face` on the Dots, refuses it without `screen`, and refuses it beside `screen.hold` or
`panel` (a face yields to everything the clock yields to, the opposite of a held screen).

```json
{"version": "0.1.0", "requires": ["api1", "screen1", "face1"], "api": 1,
 "capabilities": ["screen", "screen.face"], "min_techo5": {"show": "v1.6.70", "spot": "v1.4.70"},
 "...": "the rest as for any version"}
```

An optional `"face"` object in `addon.json` (`"face": {"time": true}`, allowed only with
`screen.face`) asks the device to draw a small time over the face in the owner's 12- or 24-hour
**Clock format**: top left on a Show, at the top of the circle on the Spot, in the skin's text color
on a soft backing in the theme's ground color. Absent or `false`, the add-on draws its own time or none.

`"face": {"timers": true}` (`face2`) says the face draws the running timers itself, from
[`alarms.read`](#alarmslist-and-alarms-alarmsread), which it needs. A Show then leaves its own timer
display off that face whatever **Timers on the clock** says, *Big* included; the Spot keeps its timer
rim. A timer that finishes still rings on the device's own page, and the Classic clock drawn while the
add-on is not running shows the timers as ever. List `"face2"` in `"requires"` beside `"face1"` and
`"device1"`: firmware from before it refuses the key.

`"face": {"music": true}` (`face3`) says the face shows what Music Assistant plays on the device itself,
with its own controls; the add-on gets both from Home Assistant, not from the device. A Show then leaves
Now Playing and the music strip off that face while Music Assistant plays here or is paused, whatever
**Now playing** says. Spotify Connect, AirPlay, DLNA, Bluetooth, the radio and a followed room keep them, and so does
Music Assistant while the add-on is not running or has no page scene. The Spot keeps Now Playing. List
`"face3"` in `"requires"` beside `"face1"`: firmware from before it refuses the key.

Only the owner chooses a home face; there is no op by which an add-on chooses itself. Every installed
add-on granted `screen.face` is listed at the end of **Clock style** (on-screen settings, the setup
page and Home Assistant's select) as `"Name (Add-on)"`, stored as `clock_style` = `"addon:<id>"`. It
stays listed while installed (running or not) so restarts keep the choice. Removing the add-on, or
taking `screen.face` back, sets **Clock style** back to Classic. **Clock position** does not apply to
a face, and **Swipe between clock styles** steps onto and off a face like any built-in style.

### Drawing, fallback and outranking

- The device draws the add-on's page scene on the whole screen with no name bar and no ×. The device's
  own status pill (microphones off, connection lost) stays where the clock has it, and the add-on's own
  card (`screen`) is not drawn over its own face. On a Show, a running timer in the `"big"` style
  outranks the face (not one that draws the timers itself, `face2`), while the other timer styles, the weather alert badge, and the missed-call/missed-alarm
  line draw over the face as they do over the clock (the Spot keeps its timer rim over the face).
- **Fallback**: while the add-on is not running, has crashed, or has not set a page scene (including if
  none arrives within 10 seconds of the face being due), the device draws the Classic clock and keeps the
  owner's choice. The face returns as soon as the add-on sets a page scene.
- **Outranking**: rings (alarms, timers), the doorbell, calls, voice turns, notices, PIN and network
  sign-in prompts, settings, the drawer, the Dashboard, Cast, other add-ons' pages, slideshow and
  screensaver, sunrise wake light, camera views, video and the night clock all outrank the face,
  unchanged. Dimming and screen-off follow the clock's rules; a face does not keep the screen awake.
- **Now Playing**: wins over a face as it does over the clock, except for audio the face's add-on
  started itself (`media.play`), and for the device's built-in radio when the face's add-on is also
  granted `radio.control` (`radio1`), where the face stays up so it can show what plays. External
  streams (Sendspin, Spotify, AirPlay) and followed rooms still win over the face, but on a Show not
  Sendspin over a face that shows Music Assistant's music itself (`face3`).
- **Touch**: taps on the add-on's blocks reach it as `touch` and `change` on `page`, and vertical
  swipes scroll its lists. A tap anywhere else does what the owner's **Tap on the clock** says, as on
  the clock: *Assist* (the default) starts a voice turn, or stops what the device is playing or saying.
  The add-on is not told of it. Swiping
  down from the top edge (and edge swipes on a Show, or a long press on the Spot) still opens the
  device's own overlays as on the clock. Sideways swipes step **Clock style** while **Swipe between
  clock styles** is on, or go to the add-on as `swipe` when it is off.

### `face.status` and `face.state`

`face.status` (takes `{}`) answers whether this add-on is chosen on **Clock style**, whether its face
is shown now, and why:

```json
{"chosen": true, "shown": true, "reason": "shown"}
```

The `face.state` event sends the same fields whenever any of them changes. `reason` is one of:

| `reason` | Meaning |
| --- | --- |
| `unchosen` | **Clock style** is set to something else (`chosen` and `shown` are `false`) |
| `shown` | The add-on's face is the active home screen (`chosen` and `shown` are `true`) |
| `preempted` | Chosen, but something that outranks the clock is on the screen |
| `night` | Chosen, but the night clock is showing |
| `off` | Chosen, but the screen is off |

An add-on can stop updating its scene while `shown` is `false`. While shown as a face, `scene.patch`
on `page` is held to one a second: patches arriving faster are merged and applied on the next second
rather than refused, so a ticking face cannot keep the device busy all day.

In Go, `Client.FaceStatus` calls `face.status` and `Event.Decode` reads `addonapi.EventFaceState`
into `addonapi.FaceStatus`.

### Testing a home face with the fake daemon

When `addon.json` grants `screen.face`, `-png page.png` also writes `page-face.png` (whole screen, no
name bar, no ×, and the small time overlay when `"face": {"time": true}` is set) each time the page
changes. From the keyboard, `face shown`, `face preempted`, `face night`, `face off` and
`face unchosen` move the home face between states and send `face.state`.

## Stand-in pages (`standin1`)

An add-on with `screen.standin` can stand in for one of TECHO5's own pages, for now only the forecast
page, when the owner chooses it. Its `addon.json` names the pages in `"stands_in"`, and every installed
add-on that names `"weather"` is offered on **Weather page** (the setup page's Screen section and Home
Assistant's `select.<device>_weather_page`) as `"Name (Add-on)"` after **TECHO5**, stored as
`weather_page` = `"addon:<id>"`. The select is there only while such an add-on is installed; removing
the add-on, or taking `screen.standin` back, sets it back to TECHO5. An add-on never chooses itself.

A version that uses it declares `"api": 1`, `"capabilities": ["screen", "screen.standin"]` and
`"stands_in": ["weather"]` in `addon.json`, repeats all three in its catalog entry with `"screen1"` and
`"standin1"` beside `"api1"` in `"requires"`, and names `"show"`, `"spot"`, or both in `min_techo5`, never
`"dot"`. The catalog refuses `screen.standin` without `stands_in`, `stands_in` without the capability,
any page other than `"weather"`, and either on the Dots.

```json
{"version": "0.3.0", "requires": ["api1", "screen1", "standin1"], "api": 1,
 "capabilities": ["screen", "screen.standin"], "stands_in": ["weather"],
 "min_techo5": {"show": "v1.6.73"}, "...": "the rest as for any version"}
```

### When the page comes up

With an add-on chosen, the device sends it `page.show` (on `Events`) instead of putting its forecast
page up, in three places:

- a weather question, once the answer is done (`"why": "question"`);
- the assistant asking for the weather or radar page, the same path (`"why": "question"`);
- a tap on the clock's weather (`"why": "tap"`).

Everything else that puts the forecast up (a Home Assistant action, the settings sheet, weather alerts)
stays TECHO5's, and the radar and alerts stay with TECHO5.

```json
{"page": "weather", "why": "question", "radar": false, "entity": "weather.home", "day": null, "place": null}
```

`radar` asks for the rain map rather than the forecast: an add-on without one opens nothing, and the
device shows its own. `entity` is the device's **Weather source**, so the page shows the forecast the
clock does. `day` and `place` are reserved and `null` for now; ignore fields you do not know.

For `addonapi.StandInOpenWindow` (5 seconds) after `page.show`, the add-on may `screen.open` its page
once without a person's ask and without counting against its open rate. Then:

- **Fallback**: if the add-on is not running or connected, or has not opened its page within
  `addonapi.StandInFallback` (2 seconds), the device puts its own page up. The screen is never left as
  it was after a question.
- **Closing**: a page brought up by a question closes after `addonapi.StandInQuestionShow` (30 seconds)
  without a touch, as the forecast page does; a touch starts the time again. A page brought up by a tap
  stays until it is closed.
- **`page.hide`** (`{"page": "weather"}`) goes to the add-on when the page it put up leaves the screen:
  closed, timed out, or outranked by anything that outranks an add-on's page. It can stop drawing then.

### Testing a stand-in page with the fake daemon

When `addon.json` grants `screen.standin`, `standin question`, `standin question radar` and
`standin tap` send `page.show`, and the fake says whether the add-on opened its page within the 2
seconds or a device would have shown its own; `standin hide` sends `page.hide`.

## The device's radio (`radio1`)

An add-on with `radio.control` sees the stations on the device's Radio page, starts any of them on
the device's own radio, stops the built-in radio, and follows what it is playing. It is only the
built-in radio: it never sees or controls Bluetooth, AirPlay, Spotify, Music Assistant, a followed
room, or another add-on's audio, and it cannot invent URLs or station names outside the device's
station list.

A version that uses `radio.control` declares `"api": 1` and `"capabilities": ["radio.control"]` in
`addon.json`, repeats both in its catalog entry with `"radio1"` beside `"api1"` in `"requires"`, and
names `"show"`, `"spot"`, or both in `min_techo5` — never `"dot"`. A Dot has no Radio page, so the
catalog refuses `radio.control` on the Dots and every `radio.*` op answers `unavailable` there.

```json
{"version": "0.1.0", "requires": ["api1", "radio1"], "api": 1,
 "capabilities": ["radio.control"], "min_techo5": {"show": "v1.6.71", "spot": "v1.4.71"},
 "...": "the rest as for any version"}
```

When an add-on holds both `screen.face` (`face1`) and `radio.control` (`radio1`) and is chosen as
the home face, its face stays over Now Playing while a built-in radio station is playing.

### `radio.list`

Arguments: `{}`. Answers the stations currently on the device's Radio page:

```json
{"stations": [
  {"name": "KEXP 90.3", "source": "favorite"},
  {"name": "BBC Radio 6 Music", "source": "favorite"}
]}
```

`source` is `"favorite"` (Home Assistant favorites), `"saved"` (stations kept on the device), or
`"nearby"` (Radio Browser's local or popular worldwide list). Because the Radio page shows one
configured source list at a time, every entry in `stations` carries that list's source. When no
stations are listed, `stations` is `[]`.

### `radio.play`

`{"station": "KEXP 90.3"}` starts the named station on the device's built-in radio, the same way a
tap on the Radio page does.

- Returns `not_found` when `station` is not on the list `radio.list` returns, and `bad_request` when
  empty or containing control characters.
- Returns `busy` during quiet hours unless the owner tapped the add-on's tile, card, page or face on
  this device within the last 5 seconds (the same window as `media.play`).
- Rate limited to at most 3 plays at once, then one every 5 seconds (`rate_limited`).

### `radio.stop`

Arguments: `{}`. Stops the built-in radio. Allowed in quiet hours. Returns `bad_request` when no
built-in radio station is playing (so it never stops Bluetooth, AirPlay, Spotify, Music Assistant, a
followed room, or another add-on's media).

### `radio.status` and `radio.state`

`radio.status` (takes `{}`) answers what the built-in radio is doing now:

```json
{"playing": true, "station": "KEXP 90.3", "title": "Take It Easy", "artist": "Eagles", "live": true}
```

When no built-in radio station is active (or while something other than the built-in radio is
playing), `radio.status` answers `{"playing": false, "station": "", "title": "", "artist": "", "live": false}`.

The `radio.state` event sends the same fields to every add-on granted `radio.control` whenever the
built-in radio's state or now-playing metadata changes. Bursts of changes are coalesced (at most
every 250 ms) and duplicate states are not re-sent.

In Go, `Client.RadioList`, `Client.RadioPlay`, `Client.RadioStop` and `Client.RadioStatus` call the
ops, and `Event.Decode` reads `addonapi.EventRadioState` into `addonapi.RadioState`.

### Testing the built-in radio with the fake daemon

`techo5-addon-fake` exposes a small built-in station list covering `favorite`, `saved` and `nearby`
(omitted on `-family dot`, where every `radio.*` op answers `unavailable`). From the keyboard,
`radio list`, `radio play NAME`, `radio stop`, `radio pause`, `radio resume`, `radio title TEXT` and
`radio artist TEXT` change the fake radio's state and send `radio.state`.

## Cameras (`camera1`)

An add-on with `camera.view` shows cameras in the device's own viewer. It lists the cameras you ticked
for it, opens one, switches to another, takes a still of the one on the screen, and closes it.

The owner ticks each camera on the add-on's card on the setup page. Every camera on the device's list
is offered: its own, Reolink, go2rtc and Home Assistant's. None is ticked at first. The add-on gets a
camera's name and an ID that stays the same. It never gets an address, a login or an entity ID.

A version that uses it requires `camera1` beside `api1`, and names no Dot:

```json
{"version": "0.1.0", "requires": ["api1", "camera1"], "api": 1,
 "capabilities": ["commands", "camera.view"], "...": "the rest as for any version"}
```

### camera.list

Takes `{}`. The list is empty until the owner ticks a camera.

```json
{"cameras": [{"id": "cam-5f0c1d2e3a4b5c6d", "name": "Front door"}]}
```

### camera.open

`{"camera": "cam-5f0c1d2e3a4b5c6d"}` shows that camera until somebody closes it. There is no time limit.
Add `"seconds"`, from 5 to 86400, to have the view close by itself.

A view opens only in answer to a person: within 5 seconds of one of the add-on's commands, switches or
texts, or a tap on its tile, card or page. As for [`screen.open`](#screenopen-screenclose), a command
that comes during a voice turn keeps that time open until the turn ends, a command counts whoever runs
it, a Home Assistant automation too, and each time somebody asks allows one view. The add-on's page can
come up with it.

While the add-on's own view is up, `camera.open` switches it to another camera, and nobody has to ask.

The view starts without sound. At night it lights a screen the night put out, and the night only dims it
while it is up.

| Answer | When |
| --- | --- |
| `busy` | nobody asked, another camera view is up, an add-on holds the screen, the screen is turned off, or the device needs it (a call, an alarm, a keypad) |
| `not_found` | the camera is not ticked for the add-on, or is no longer on the device's list |
| `unavailable` | the device's own camera is muted or covered, or this is a Dot |
| `rate_limited` | past 5 at once, then one a second |

### camera.still

Takes `{}`. Answers the picture on the screen now, at the size it is shown, at most 256 KB, in base64:

```json
{"camera": "cam-5f0c1d2e3a4b5c6d", "width": 853, "height": 480, "jpeg": "/9j/4AAQ..."}
```

It works only while the add-on's own view is up, at most once a second. It is `unavailable` while the
camera has no live picture, or the device's own camera is muted or covered, and `busy` while something
covers the view, such as a call, or the screen is off. TECHO5 writes nothing to flash for it.

### camera.close

Takes `{}`. Closes the add-on's own view, and no other. It answers ok when none is up.

### camera.state

Sent when the add-on's view goes up, changes camera or ends:

```json
{"open": true, "camera": "cam-5f0c1d2e3a4b5c6d"}
{"open": false, "camera": "cam-5f0c1d2e3a4b5c6d", "why": "closed"}
```

| `why` | Means |
| --- | --- |
| `closed` | somebody closed it at the device |
| `time` | the `seconds` it was given are up |
| `replaced` | another camera, a doorbell or a notification's picture took its place |
| `addon` | the add-on closed it |
| `stopped` | the owner took the camera's tick away |

### What the owner always has

- The add-on's name and *tap to close* are on the view the whole time. A tap closes it at once, and nothing asked before
  the tap brings it back. On a Show
  a swipe up or down does too.
- "Go home" closes it by voice.
- A doorbell, a notification's picture or a camera somebody opens takes its place. A call or an alarm is
  shown over it.
- It closes when the add-on stops, is removed or loses its last connection.

### Catalog review rule for `camera.view`

An add-on that sends pictures anywhere says so, and to whom, in its catalog description and its README.
One that does so from a command the voice assistant calls says it in `assistant`'s `sends` as well.

In Go, `Client.CameraList`, `Client.CameraOpen`, `Client.CameraStill` and `Client.CameraClose` call the
ops, and `Event.Decode` reads `addonapi.EventCameraState` into `addonapi.CameraState`.

### Testing cameras with the fake daemon

`techo5-addon-fake` has three cameras, all ticked, with plain colored pictures. From the keyboard,
`camera close`, `camera replace` and `camera untick` end the view and send `camera.state`. With
`-family dot` every `camera.*` op answers `unavailable`.

## Bluetooth LE devices (`ble1`)

An add-on runs as a user of its own and cannot use the radio. With `ble.connect` it asks TECHO5 to
connect to a Bluetooth LE device, such as a kitchen scale, a plant sensor or a thermometer, and to pass
writes and notifications between them. It names the devices it is for in `addon.json`, by the name they
advertise, and the consent line lists those names, so the owner agrees to exactly them:

```json
{"capabilities": ["screen", "ble.connect"], "ble": ["ES-SNG01"]}
```

The catalog entry repeats `ble` and requires `ble1`:

```json
{"version": "0.1.0", "requires": ["api1", "ble1"], "api": 1,
 "capabilities": ["screen", "ble.connect"], "ble": ["ES-SNG01"], "...": "the rest as for any version"}
```

At most 8 names, each the whole advertised name (the complete local name, else the shortened one), 1 to
29 bytes, printable, without spaces at either end. An update that adds a name asks for the box again.

While an add-on with `ble.connect` is connected to the API, TECHO5 listens for those names, actively so a
name sent only in the scan response is heard too. Listening is not connecting: Home Assistant's Bluetooth
proxy keeps working, and a device the proxy holds for Home Assistant is not given to an add-on (`taken`).

The Echo Dot 3rd gen, the Echo Input and the Echo Plus 2nd gen make no Bluetooth LE connections, so
there every `ble.*` op answers `unavailable` and nothing listens for an add-on's names.

### ble.seen

Sent when a device with one of the add-on's names is heard, at most once every 2 seconds for each. New
addresses are told of 8 at once, then one a second; one past that is told of when it is heard again. An
add-on is kept at most 64 devices to connect to, the one heard longest ago dropped first, so a device
that keeps changing its address floods neither:

```json
{"address": "D0:01:02:03:04:05", "random": true, "name": "ES-SNG01", "rssi": -61}
```

The add-on hears of no other device, and is never told what else is near.

### ble.connect

`{"address": "D0:01:02:03:04:05"}` connects to a device the add-on was told of in a `ble.seen` within the
last 2 minutes, with the address type it was heard with. It answers ok as the connection starts; a
`ble.state` says when it is up, with the services the device has, or that it failed. An add-on holds one
connection at a time, and all add-ons together at most 2.

| Answer | When |
| --- | --- |
| `not_found` | no `ble.seen` for that address in the last 2 minutes |
| `busy` | the add-on holds a connection, or is making one, or add-ons hold 2 already |
| `unavailable` | the device has no Bluetooth, or makes no connections (above), or it is off |
| `rate_limited` | past 3 at once, then one every 5 seconds |

### ble.disconnect

Takes `{}`. Ends the add-on's connection, with a `ble.state` whose `why` is `addon`; ok when there is none.

### ble.write

`{"service": "1a10", "characteristic": "1a11", "data": "VaqXAAEBmA==", "response": true}` writes 1 to 512
bytes (base64) to a characteristic of the connected device, with a write request when `response` is true
and a write command otherwise. A UUID is 16-bit (`"1a10"`) or 128-bit, in any case. At most 20 at once,
then one every 50 ms. `not_found` when the device has no such characteristic, `unavailable` without a
connection.

### ble.subscribe

`{"service": "1a10", "characteristic": "1a12"}` turns on the characteristic's notifications (or
indications), which then come as `ble.value`. At most 8 for a connection; they end with it.

### ble.state

Sent when the connection comes up or ends, and answers `ble.connect` and `ble.disconnect`:

```json
{"address": "D0:01:02:03:04:05", "connected": true, "services": ["00001a10-0000-1000-8000-00805f9b34fb"]}
{"address": "D0:01:02:03:04:05", "connected": false, "why": "lost"}
```

| `why` | Means |
| --- | --- |
| `failed` | the connection could not be made |
| `lost` | the device went away or ended it |
| `addon` | the add-on ended it |
| `taken` | Home Assistant's Bluetooth proxy holds the device |
| `stopped` | the owner took the add-on's Bluetooth devices away, or the radio was held (pairing) as it connected |

### ble.value

A notification from a subscribed characteristic, at most 50 a second:

```json
{"service": "00001a10-0000-1000-8000-00805f9b34fb", "characteristic": "00001a12-0000-1000-8000-00805f9b34fb", "data": "VaoQAAUAAAD1AWs="}
```

The connection ends when the add-on stops, is removed or loses its last connection to the API.

In Go, `Client.BLEConnect`, `Client.BLEDisconnect`, `Client.BLEWrite` and `Client.BLESubscribe` call the
ops, `addonapi.BLEUUID` makes a 16-bit UUID whole, and `Event.Decode` reads `addonapi.EventBLESeen`,
`addonapi.EventBLEState` and `addonapi.EventBLEValue` into `addonapi.BLESeen`, `addonapi.BLEState` and
`addonapi.BLEValue`.

## Looks (`look1`)

A `canvas` root block lets an add-on with `screen.face` (`face1`) or `screen.full` (`page1`) draw a
picture layout — a background image drawn `cover` across the whole screen, with existing simple blocks
placed in fractional boxes over it (such as a vintage radio face, a photo clock, or an instrument
panel). It uses no new capability: the add-on puts its images with `image.put` and sends the `canvas`
as its page scene with `scene.set`, updating individual slots with `scene.patch`.

A `canvas` is allowed **only** as the root block of a home face (`screen.face`) or of a full-screen
page (`screen.full`). Anywhere else — on a card (`card`), on an ordinary name-bar page (an add-on with
only `screen`), or nested inside another block — the daemon refuses it with `bad_request`.

A version that sends `canvas` scenes sets `"looks": true` in `addon.json` (allowed only with
`screen.face` or `screen.full`), repeats `"looks": true` in its catalog entry, and lists `"look1"` in
`"requires"` beside `"api1"`, `"screen1"`, and `"face1"` or `"page1"`. Without `"looks": true` in
`addon.json`, the daemon refuses `canvas` scenes with `bad_request`. The catalog also infers `"look1"`
from `"looks": true`, so devices built before `look1` skip the version cleanly rather than refusing its
scenes at runtime.

```json
{"version": "0.1.0", "requires": ["api1", "screen1", "face1", "look1"], "api": 1,
 "capabilities": ["screen", "screen.face"], "looks": true,
 "min_techo5": {"show": "v1.6.72", "spot": "v1.4.72"},
 "...": "the rest as for any version"}
```

### The `canvas` block

```json
{
  "type": "canvas",
  "image": "bg",
  "font": "saira",
  "slots": [
    {
      "id": "station",
      "box": [0.08, 0.16, 0.84, 0.14],
      "color": "#f4e3c1",
      "block": {"type": "text", "size": "title", "bold": true, "align": "center", "text": "KXYZ 101.1 FM"}
    },
    {
      "id": "play",
      "box": [0.40, 0.68, 0.20, 0.16],
      "block": {"type": "button", "id": "play", "label": "Play", "icon": "mdi:play"}
    }
  ]
}
```

| Field | Meaning |
| --- | --- |
| `image` | Optional. Name of a background image previously put with `image.put` (`ValidName`), drawn `cover` across the whole screen. Omit or `""` for the theme's ground. |
| `font` | Optional. One of the fonts the device ships (the same names skin packs accept): `""` (screen default), `"inter"`, `"museomoderno"`, `"exo"`, `"overpass"`, `"saira"`, `"comicneue"`, `"opensans"`, `"googlesansflex"`, `"gomono"`, `"antonio"`, or `"c64"`. Unknown fonts are refused with `bad_request`. |
| `slots` | Ordered list of slots drawn over the background. |

Each entry in `slots` has:

| Field | Meaning |
| --- | --- |
| `id` | Required unique slot name (`ValidName`: lowercase letters, digits and underscores, starting with a letter). Used by `scene.patch` and validation errors. May match `block.id` on a pressable block (for example, slot `"play"` holding button `"play"`). |
| `box` | Required `[x, y, w, h]` as finite fractions `0..1` of the screen (`w > 0`, `h > 0`, `x >= 0`, `y >= 0`, `x + w <= 1`, `y + h <= 1`). |
| `block` | Required existing block of type `text`, `button`, `chip`, `image`, `progress`, `dots`, `stepper`, or `list`, with its normal fields and limits. Containers (`column`, `row`, `card`), `divider`, `spacer`, `toggle`, and nested `canvas` are refused. |
| `color` | Optional `"#rrggbb"` hex color for a `text` slot's ink. Allowed only on `text` slots (buttons and chips always keep the device's own theme colors). |
| `press` | Optional `true` on an `image` slot (`look2`): a tap on the picture sends `touch` with the slot's `id`, as a button's tap does with its own. Allowed only on `image` slots. |

**A picture that takes a tap** (`look2`). Buttons and chips always wear the device's theme. To draw
your own control instead, such as "NEXT" lit in an LED panel's dots, put it as an image and set
`"press": true` on its slot. The picture is drawn at the slot's box as it is. What takes the finger is
grown to the device's button size around it, as for any tappable slot. A version that sets `press`
lists `"look2"` in `"requires"` beside `"look1"`: firmware from before it refuses the key.

The device can't read a picture, so a scene may have at most 4 of them that take a tap, and the PIN-pad
checks count each one as a key drawn like a digit. They are for a few controls of your own, never a
keypad.

```json
{"id": "next", "box": [0.82, 0.82, 0.16, 0.15], "press": true,
 "block": {"type": "image", "name": "next_leds"}}
```

`scene.patch` replaces a slot's `block` by its slot `id`, keeping the slot's `id`, `box` and `color`.
The whole resulting canvas is re-checked at every `scene.patch`, and the one-a-second patch merge still
applies while shown as a home face.

### Guardrails and readability

The daemon validates the whole canvas at `scene.set` and `scene.patch` and refuses any violation with
`bad_request` naming the offending slot and reason:

- **Screen bounds**: every slot's `box` must stay inside `[0, 1]` in both axes.
- **No overlap with device chrome**: no slot may overlap the device's status pill (top center on a Show
  home face; top right beside the `×` close button on a Show `screen.full` page), the `×` close button
  (top right on Show `screen.full`; foot center on Spot `screen.full`), or the face's small time
  overlay when `addon.json` sets `"face": {"time": true}` (top left on Show; top center on Spot).
- **Spot circle**: on the Echo Spot (`480x480`), `box` fractions are of the circle's square and every
  corner of every slot must lie inside the inscribed circle (center `(0.5, 0.5)`, radius `0.5`). Slots
  extending into the clipped corners are refused.
- **Minimum tap size**: at draw time, any tappable slot (`button`, `chip`, `stepper`, `dots`, or a
  `list` with tappable items) smaller than the device's button height is grown around its center to at
  least the button height in both directions, clamped inside the screen, inside the Spot's circle, and
  clear of device chrome and the small time overlay (shifting inside rather than shrinking below button
  size where possible).
- **Readability fallback (4.5:1)**: at draw time, every `text` slot is checked at WCAG 4.5:1 contrast
  against the decoded background pixels under its box at the screen's size (the same 16×16 cell-mean
  rule skin packs use). Any text slot that fails 4.5:1 is drawn in the theme's text color on a soft
  rounded backing in the theme's ground color, re-fitting the text inside the backing's padding so text
  is never unreadable or clipped.
- **System screen guardrails**: the PIN-pad digit-key checks (including across canvas slots),
  block/image/byte limits, and hidden character checks apply across all slots as on any scene.

### Look pack folder format

Add-ons that ship or load user-provided looks use a shared look pack folder format:

```text
my-radio-look/
├── look.json        # the canvas block JSON without embedded image bytes
├── bg.png           # background named "bg" in look.json (PNG or JPEG)
└── badge.jpg        # optional extra image for an image slot named "badge"
```

- `look.json` is the `canvas` block itself (strict JSON, no unknown keys), naming its background and
  any `image` slots by `image.put` name (`ValidName`, without file extension).
- Each image file beside `look.json` is a PNG or JPEG named `<name>.png`, `<name>.jpg`, or
  `<name>.jpeg`, where `<name>` is a lowercase `ValidName` matching `look.json`. Two files may not
  share the same stem (for example `bg.png` and `bg.jpg`).
- All image files in the folder together must decode to at most **8 MB** (`addonapi.MaxLookBudget`,
  matching `addonapi.MaxImageBudget`), counted at 4 bytes per pixel (8 for 16-bit PNG).
- At runtime, the add-on puts each file with `image.put` under its stem name and sends `look.json` to
  `scene.set`.

### Checking a look before sending (`ValidLook`)

In Go, `addonapi.ValidLook(lookJSON, files, opts)` checks a look pack offline in an add-on's tests or a
look editor, modeled on `addonapi.ValidSkinPack`. It parses `look.json` strictly, checks every image
file's header and the 8 MB decoded budget, validates the canvas against `opts` (screen dimensions, Spot
circle, face/full pill and close button, face small time, known font, slot block types), and checks
every `text` slot that sets a `color` at 4.5:1 against the decoded background under its box (a slot
without one is left to the device's readability fallback), returning every failure
together. `addonapi.ValidCanvas(root, opts, timer)` runs the runtime validation rules on a `Block`
directly.

### Testing a canvas with the fake daemon

`techo5-addon-fake` supports `look1` canvases out of the box when `addon.json` sets `"looks": true`
and grants `screen.face` or `screen.full`. With `-png out.png`, it renders the canvas using the
device's own layout and readability fallback code for `-size show5`, `-size show8` or `-size spot`
(writing `out-face.png` as well for `screen.face`).

## Libraries (`library1`)

With `library.read`, an add-on reads files from folders of the owner's network libraries (SMB shares
configured once on the setup page). The daemon does the network side itself: the add-on never sees the
share's address, user or password, only relative paths inside the folder the owner picked for each use.
A version that uses `library.read` requires `library1` beside `api1` in the catalog, and names no Dot
(`library1` is on the Echo Shows and the Spot). The API level stays 1.

The owner picks a folder for each use on the add-on's card after installing. Until then, the use's
state is `none`, and ops on that use are answered `unavailable`.

### Declaring `libraries` in `addon.json`

An add-on with `library.read` declares `"libraries"`, listing up to 2 uses (folders) it wants. Each
entry has an `id` (lowercase letters, digits and underscores, starting with a letter, at most 32
characters, unique), a `for` description named in the consent line and shown on the card (non-empty, at
most 64 characters, no control or hidden characters), and an optional `write` flag (must be `false` or
omitted in `library1`, which is read only):

```json
{
  "id": "games",
  "version": "0.1.0",
  "command": ["games"],
  "ports": [],
  "root": false,
  "memory_mb": 40,
  "api": 1,
  "capabilities": ["library.read"],
  "libraries": [
    {"id": "roms", "for": "Your game collection (.nes, .gba, .chd)"},
    {"id": "bios", "for": "System firmware files", "write": false}
  ]
}
```

The catalog entry repeats `libraries` exactly, in the same order and with the same words, and an
update that adds a use asks for the box again.

Every path passed to a library op is relative to the use's folder, `/`-separated, cleaned, valid
UTF-8, at most 1024 bytes, with no leading `/`, no `..` or `.` segments, no trailing `/`, no `//`, no
backslash, no colon and no NUL or control characters. `""` names the folder itself (for `library.list` and
`library.stat`; `library.open` requires a file path). Paths that violate these rules, or symlinks that
lead out of the folder, are refused (`bad_request`).

### Ops

#### `library.status`

Arguments: `{}`. Answers the current state of each use declared in `addon.json`:

```json
{"uses": [
  {"use": "roms", "state": "ok", "name": "NAS games"},
  {"use": "bios", "state": "none"}
]}
```

`state` is `"ok"` (chosen and reachable), `"unreachable"` (chosen, share did not answer or refused)
or `"none"` (no folder chosen yet). `name` is the friendly name the owner gave the library, omitted
for `"none"`, and never the share's address.

#### `library.list`

Lists up to 500 entries of a folder, sorted by name, omitting hidden and system files. Pass the
previous answer's `cursor` to read the next page:

```json
{"use": "roms", "path": "snes", "cursor": ""}
```

Result:

```json
{"entries": [
  {"name": "hacks", "dir": true, "size": 0, "mtime": 1700000000},
  {"name": "zelda.sfc", "size": 1048576, "mtime": 1700000000}
], "cursor": "500"}
```

`mtime` is Unix seconds. `cursor` is opaque: pass it back as it came, and never make one yourself.
It is omitted on the last page.

#### `library.stat`

Returns metadata for one file or folder:

```json
{"use": "roms", "path": "snes/zelda.sfc"}
```

Result:

```json
{"name": "zelda.sfc", "size": 1048576, "mtime": 1700000000}
```

Answers `not_found` if the path does not exist, or `unavailable` if no folder is chosen or the share
is unreachable.

#### `library.open`

Opens a file for range reads over the data socket. Set `"keep": true` for a file read repeatedly (such
as a game image) so the device copies it into its cache on first open and serves later opens of the
unchanged file without network traffic; without `keep`, nothing is written to flash:

```json
{"use": "roms", "path": "psx/ff7-disc1.chd", "keep": true}
```

Result:

```json
{"handle": 1, "size": 712000000, "path": "/data/techo5-libraries/views/techo5-games/roms/psx/ff7-disc1.chd"}
```

`path` comes with a file opened with `keep` and served from the cache: a read-only path to it that only
the add-on's own user can open, with the file's own name and extension, for a program that opens files
by path (an emulator core). While the add-on holds the handle open, the cache never makes room by
dropping the file, and a `library.forget` of it waits for the last `library.close`, so a program that
reads it lazily or opens the path again (a disk swap) finds it there. Otherwise the path lasts until the
file leaves the cache (`library.forget`, the cache making room, the owner's Free up space) or the owner
chooses another folder; open the file with `keep` again to have it back. A file leaves by being
unlinked, never rewritten, so a copy already open stays whole. A file kept in the cache opens even
while the share does not answer, as it was last kept.

Handles are numbered from 1 per add-on. Opening more than 16 handles at once is answered `busy`. All
open handles are closed and forgotten when the add-on's last JSON connection closes or the add-on
stops.

#### `library.close`

Closes an open handle:

```json
{"handle": 1}
```

The answer has no `result`. Closing an unknown handle is answered `bad_request`.

#### `library.forget`

Lets a kept file go from the device's cache, and its `path` with it: `{"use": "roms", "path":
"psx/ff7-disc1.chd"}`. A file that is not kept is not an error. `library.list` and `library.stat` mark
a kept file `"kept": true`, so an add-on can show what is on the device.

### Events

#### `library.state`

Sent to every connected session that has said `hello` whenever a library's state changes (the share
goes unreachable or comes back, or the owner picks or removes a folder):

```json
{"use": "roms", "state": "unreachable", "name": "NAS games"}
```

While a share is unreachable the device tries it again every minute, so an add-on can wait for this
event instead of asking. It waits longer, up to ten minutes, while the share answers but fails again within
a minute. After the share refused the sign-in or access, it does not try again by itself.

### Data socket (`files.sock`)

File bytes are read over a separate Unix stream socket, `/run/techo5-addons/<id>/files.sock`, created
beside `api.sock` (`0600`, owned by the add-on's user) while the add-on is granted `library.read`. The
daemon checks `SO_PEERCRED` on every connection, refusing root and any other user just as on
`api.sock`.

Requests are 20 bytes each, big-endian:

| Offset | Size | Field | Means |
| --- | --- | --- | --- |
| 0 | 4 | `tag` | `uint32` chosen by the add-on, echoed in the answer |
| 4 | 4 | `handle` | `uint32` handle from `library.open` |
| 8 | 8 | `offset` | `uint64` byte offset (at most `2^63 - 1`) |
| 16 | 4 | `length` | `uint32` bytes to read (at most 1 MB) |

Answers are a 12-byte big-endian header followed by `length` bytes:

| Offset | Size | Field | Means |
| --- | --- | --- | --- |
| 0 | 4 | `tag` | `uint32` echoed from the request |
| 4 | 4 | `status` | `0` ok, `1` EOF (short read at end of file; returned bytes are what remained), `2` bad handle, `3` read length exceeds 1 MB, `4` read failed |
| 8 | 4 | `length` | `uint32` byte count of the body that follows |

Answers may arrive out of order by `tag`, so an add-on can pipeline up to 8 concurrent reads on one
connection. A malformed request (truncated, or `offset` past `2^63 - 1`) or sending more than 8
in-flight requests closes the connection.

### Limits

| Limit | |
| --- | --- |
| Uses (`libraries`) | 2 per add-on; `for` at most 64 characters; `write` refused in `library1` |
| Path | 1024 bytes, relative, `/`-separated, cleaned, no `..`, no backslash, no colon, no control characters |
| `library.list` | 500 entries per answer; paginate with `cursor` |
| Open handles | 16 per add-on (`busy` past that); closed when the last connection closes or the add-on stops |
| Data socket read | 1 MB (`1048576` bytes) per request (`status = 3` past that) |
| Data socket concurrency | 8 reads in flight per connection (connection closed past that); 4 data connections per add-on |

### Testing with the fake daemon

Pass `-library use=DIR` (repeatable) to `techo5-addon-fake` to serve local folders for the add-on's
uses without an SMB share:

```
cd echod
go run ./cmd/techo5-addon-fake -manifest ../path/to/addon.json -library roms=/path/to/roms -- ../path/to/your-addon
```

Uses omitted from `-library` report state `"none"`. In Go, `Client.LibraryStatus`, `LibraryList`,
`LibraryStat`, `LibraryOpen` and `LibraryClose` call the JSON ops, `addonapi.DialLibraryData` opens
`files.sock` (returning a `*LibraryData` whose `ReadAt` pipelines concurrent reads safely up to 8 in
flight), and `addonapi.LibraryStateOf` decodes `library.state` events.

## Stage 3: the voice

With `voice.events` an add-on is told when somebody talks to the device: the `voice` event, each time
the device's voice goes into another phase of a turn, as the screen's cue follows it. With
`voice.transcripts` as well, a capability of its own whose line on the consent screen is in bold, the
same events carry the words heard and the reply, as the device's `esphome.techo5_voice` event gives them
to Home Assistant. Neither carries audio: room audio is a capability of its own, `mic.listen` ([Room audio](#room-audio-mic1)). A version that uses either requires `voice1` beside
`api1`, so a device before stage 3 skips it; `voice.transcripts` is refused without `voice.events`. The
voice is on every device, the Dot too.

```json
{"id": "kitchen", "api": 1, "capabilities": ["voice.events", "voice.transcripts"], "...": "the rest as for any add-on"}
{"version": "0.2.0", "requires": ["api1", "voice1"], "api": 1, "capabilities": ["voice.events", "voice.transcripts"], "...": "..."}
```

### voice.status

Answers the phase the device's voice is in now, `{"state": "idle"}` between turns, for an add-on that
connects in the middle of one. In `replying`, `"audio": true` is included once the reply's audio has
reached the speaker. It never carries words, with or without transcripts.

### voice

```json
{"state": "listening"}
{"state": "thinking", "heard": "turn on the kitchen light"}
{"state": "replying", "heard": "turn on the kitchen light", "reply": "Turned on the light"}
{"state": "replying", "heard": "turn on the kitchen light", "reply": "Turned on the light", "audio": true}
{"state": "idle"}
```

| Field | Means |
| --- | --- |
| `state` | `listening` (a turn opened: the wake word, the button, a follow-up, or a question from Home Assistant), `thinking` (Home Assistant has the words and is working on an answer), `replying` (Home Assistant has handed over the answer, or a question it is asking, and the device is fetching or receiving its speech), `idle` (the turn is over, however it ended) |
| `audio` | `true` once the first audio of the reply (or of a question Home Assistant asks) has reached the speaker; absent on the first `replying` event and in every other phase. Never sent if no audio arrives (an empty reply, a failed fetch, or a turn canceled before audio starts) |
| `heard` | with `voice.transcripts`: the words heard in this turn, once they are known |
| `reply` | with `voice.transcripts`: the answer, once it has come |

The phases are the ones the screen's cue shows, in the order the device goes through them; a turn may
skip one (a turn woken by mistake goes from `listening` to `idle`). `replying` arrives as soon as Home
Assistant hands over the answer, before a slow TTS engine finishes producing sound; once the first
reply audio reaches the speaker, the device sends `replying` a second time with `"audio": true`, once
per reply. An add-on with `voice.events` alone is told a phase when it changes, plus that single
`replying` update with `"audio": true` when the reply is heard (an add-on that ignores unknown fields
sees only a repeated `replying`). One with transcripts is told the turn's words so far with each phase
and with `"audio": true`, and again when new words come within a phase (realtime voice can hear more
than once, and sends its answer's `reply` so far several times a second while it is said, each one
whole in place of the last); `idle` carries none, as the turn is over. The words are those the screen shows, at most
1000 characters each. While the device's **Send voice text** switch is off, Home Assistant gets no
words of a turn, and neither does any add-on: the phases (and `"audio": true`) still go.

While an add-on granted transcripts is connected, its card on the setup page says so in bold:
"Connected, and getting the words said to this device." (or, with Send voice text off, that it gets
none now).

The events go to every connection that has said hello, in order. The device's voice never waits for an
add-on: it hands each state over and goes on, and the add-on's events are sent from a queue of their
own; states that pile up there past 32 (only if the device is starved) let the oldest go, as each says
the turn so far, and two in a row of the same phase and `audio` state are one, the latest words.
Nothing of the voice is kept for an add-on, logged or written, so nothing is left behind when it goes.

## Answers (`answer1`)

With `answer.entities` an add-on is told which Home Assistant entities an answer is about, so it can show
them: the light just switched on, the temperature somebody asked for. Home Assistant says which, with the
device's [`show_entities`](actions.md#showing-the-entities-an-answer-is-about) action, or when the device
asks it what a sentence's words are about, whether or not a language model answers; the device reads their
states itself, over its own signed-in connection, and hands on values only. The entities are not listed in
`addon.json`, as `ha.read`'s are, because nobody knows beforehand what will be asked; that is why the line
on the consent screen is in bold. It is refused without `voice.events`, and a version that uses it requires
`answer1` beside `api1` and `voice1`.

### answer.entities

```json
{"ask": 7, "voice": true, "entities": ["light.example", "sensor.example_temperature"], "seconds": 20}
```

| Field | Means |
| --- | --- |
| `ask` | the answer's number, counted since the device's software started; a higher one replaces the one before it |
| `voice` | `true` when it belongs to the voice turn the device is in, or ended in the last 3 seconds; absent for an automation's |
| `entities` | 1 to 12 entity ids: as `show_entities` named them, or sorted by id where the device asked Home Assistant about the sentence itself |
| `seconds` | how long Home Assistant asks for them to be shown, 1 to 60 |

Called again in the same turn, the action adds to the answer: the next `answer.entities` has a higher
`ask` and names the entities of both calls.

It comes once the first states are known, so a moment after the action was called (2 seconds at most
once Home Assistant has taken the question). An entity Home Assistant does not have is left out.

### answer.state

```json
{"ask": 7, "entity": "light.example", "state": "on", "attrs": {"friendly_name": "Example", "brightness": 128}, "area": "Living room"}
```

One for each entity right after `answer.entities`, and again whenever it changes, at most 5 a second for
each, for 2 minutes or until the next answer; each `answer.call` starts the 2 minutes again. `attrs` is
whole each time. `area` is the name of the entity's room, or of its device's, and absent where it has none;
the first event may come without it and be followed by one with it. An entity that goes away is
`unavailable`.

A light switched on by voice can still be `off` in the first event and `on` in the next: the action may
come before the light has answered.

### Showing it

An answer counts as somebody asking: an add-on with `screen` may [bring its page
up](#screenopen-screenclose) once for 5 seconds after `answer.entities`, and where it came during a voice
turn, until the turn ends, at most 30 seconds, and for 5 seconds from then. So: set the page with what
`answer.state` said, call `screen.open`, and after `seconds` call `screen.close`. Call `screen.open` for
each answer, also with the page still up: that is what keeps it on the screen, with only the turn's light
over it (under a turn screen that takes the whole screen), when the answer came in a new turn. An answer
does not allow `screen.hold` or `panel.take`. At night its page lifts the red night clock, as [any page
somebody asked for](#screenopen-screenclose) does, and the night takes the screen back by its usual rules. A
touch before a new answer does not count for its `answer.call`.

A [command the voice assistant calls](#commands-for-the-voice-assistant) is no answer and no touch: the page
it opens is an ordinary one, also after an answer, and `answer.call` still waits for a touch.

### answer.call

```json
{"op": "answer.call", "args": {"ask": 7, "entity": "light.example", "action": "turn_on", "data": {"brightness_pct": 40}}}
```

With `answer.control` beside `answer.entities` and `screen`, the add-on's page can have switches that work.
It answers once Home Assistant has run the action; the new state comes as an `answer.state`. It is for 5
seconds after somebody touched one of the add-on's blocks on this device's screen (`touch`, `change`), and
`busy` at any other time: an add-on does nothing with an answer by itself. A touch counts for the
last answer, and only on a block that was set or patched after that answer came: one on what is still drawn
for the answer before counts for neither. `ask` is that answer's number (`busy` otherwise). So set the page
anew for each answer, also one about the same entities, and each needs a new touch. `entity` is one
`answer.entities` named (`denied` otherwise), while the answer is followed (`unavailable` otherwise), also
for an automation's answer.
`action` goes without the domain, which is the entity's:

| Entity | Actions, with their `data` |
| --- | --- |
| `light` | `turn_on` (`brightness_pct`, 1 to 100, if you like), `turn_off` |
| `switch`, `input_boolean` | `turn_on`, `turn_off` |
| `fan` | `turn_on`, `turn_off`, `set_percentage` (`percentage`) |
| `humidifier` | `turn_on`, `turn_off`, `set_humidity` (`humidity`) |
| `cover` | `open_cover`, `close_cover`, `stop_cover`, `set_cover_position` (`position`); `open_cover` and `set_cover_position` only for the classes `awning`, `blind`, `curtain`, `shade`, `shutter` and `damper`: one of another class or none, and a group of covers, takes only `close_cover` and `stop_cover` |
| `climate` | `set_temperature` (`temperature`, or `target_temp_low` and `target_temp_high`, from its `min_temp` to its `max_temp`), `set_hvac_mode` (`hvac_mode`, one of its `hvac_modes`) |
| `media_player` | `media_play`, `media_pause`, `volume_set` (`volume_level`, 0 to 1) |

A group is `denied` every action but a cover group's `close_cover` and `stop_cover`, since its members
were not in the answer. It is known by its members, which Home Assistant lists in `entity_id`, or in
`group_entities` for Zigbee2MQTT and ZHA groups (and for a light made of segments, which is refused too),
or by being marked as one, as deCONZ, Homematic IP and an older Hue bridge do (`is_deconz_group`,
`is_group`, `is_hue_group`). One that Home Assistant tells in no such way is taken for a single entity, as
Zigbee2MQTT and ZHA groups are before 2026.4. Speakers playing together are not a group here:
`media_play` and `media_pause` may reach all of them, as in Home Assistant.

Anything else is `denied`: locks, alarms, valves, scenes and scripts cannot be used this way. The calls count
with `ha.call`'s: 5 at once, then one a second (`rate_limited`), and 4 waiting (`busy`). A row of taps on a
stepper is best sent as one call, a moment after the last.

### What is told

Whatever Home Assistant asks to have shown, the device passes on only these:

| Entities | Attributes, beside `friendly_name`, `unit_of_measurement` and `device_class` |
| --- | --- |
| `light` | `brightness`, `supported_color_modes` |
| `switch`, `input_boolean`, `scene`, `script`, `lock`, `alarm_control_panel` | none |
| `fan` | `percentage`, `percentage_step` |
| `humidifier` | `humidity`, `current_humidity` |
| `cover`, `valve` | `current_position` |
| `climate` | `current_temperature`, `temperature`, `target_temp_low`, `target_temp_high`, `hvac_mode`, `hvac_action`, `hvac_modes`, `min_temp`, `max_temp`, `target_temp_step` |
| `water_heater` | `current_temperature`, `temperature`, `min_temp`, `max_temp` |
| `media_player` | `volume_level` (never what is playing) |
| `sensor` of the classes `temperature`, `humidity`, `pressure`, `atmospheric_pressure`, `power`, `energy`, `battery`, `voltage`, `current`, `illuminance`, `carbon_dioxide`, `carbon_monoxide`, `pm25`, `pm10`, `aqi`, `volatile_organic_compounds`, `volatile_organic_compounds_parts`, `gas`, `water`, `wind_speed`, `precipitation`, `precipitation_intensity`, `signal_strength` | `state_class` |
| `binary_sensor` of the classes `door`, `window`, `garage_door`, `opening`, `lock`, `smoke`, `gas`, `carbon_monoxide`, `moisture`, `plug`, `battery`, `cold`, `heat` | none |

Everything else is left out without a word: cameras, people, device trackers, zones, calendars, to-do
lists, texts, and every sensor of motion, occupancy, presence or connectivity, or without a device class. A text is at
most 200 characters and a list at most 16 values.

### Testing with the fake daemon

`answer light.example sensor.example_temperature` is an answer about two entities, and
`answer state sensor.example_temperature 21.5 {"device_class": "temperature", "unit_of_measurement": "°C"}`
what one of them says. An `"area"` among them is its room. An `answer.call` is checked for its touch,
answer, entity and action, then logged, and changes nothing: the next `answer state` is yours to type. An
answer never runs out there.

## Stage 3: Home Assistant

With `ha.read` an add-on reads the entities and attributes its `ha_read` lists. The device follows them
over its own ESPHome link, the way it follows the weather for the clock, and tells the add-on as each
one changes. With `ha.call` it asks Home Assistant to run one of the actions its `ha_call` lists, on
entities it reads. The call goes through the device's own action path, as a camera button's does. The
add-on never gets the device's Home Assistant token, its ESPHome key or the link itself: values come
in, and an answer goes out. A version that uses either requires `voice1` beside `api1` in the catalog.
The API level stays 1. It works on every device, the Dot too.

Home Assistant runs a device's actions only when **Allow the device to perform Home Assistant actions**
is on in the device's ESPHome options. Otherwise it puts a line in its own log and a repair, and tells
the device nothing. So each call asks Home Assistant to answer whether it ran, which Home Assistant
2025.10 and later do for a device they let perform actions. A call with no answer within 5 seconds, on a
connection where Home Assistant has never answered one, is taken as the option being off. That call is
answered `unavailable` with words that name the option. For the next minute the add-on's calls are
refused at once, without being sent. A new connection to Home Assistant tries again at once, and
turning the option on reloads the device's entry, which reconnects it. A Home Assistant older than
2025.10 never answers, so add-on calls are refused there.

### ha.get

`{"entity": "light.example"}`, or with `"attribute": "temperature"` for an attribute, answers the last
value Home Assistant sent:

```json
{"entity": "light.example", "state": "on", "known": true}
```

The entity, or the entity and the attribute, must be listed exactly as `ha_read` lists them
(`denied` otherwise). Reading a listed attribute does not make the entity's state readable. `known` is
false, and `state` empty, while nothing has arrived since the device connected to Home Assistant. That
includes the first minutes after an install, which follow only once Home Assistant reconnects. Values
are always text, as Home Assistant keeps them: `"on"`, `"21.5"`, `"unavailable"`, and an attribute's
list as Home Assistant writes it out (`['a', 'b']`). A value longer than 4 KB is cut on a character's
boundary and carries `"cut": true`.

### ha.call

```json
{"action": "light.turn_on", "entity_id": ["light.example"], "data": {"brightness_pct": 40, "transition": 2}}
```

`action` must be in `ha_call` (`denied` otherwise). Each `entity_id` must be an entity in `ha_read`,
read by its state or an attribute (`denied` otherwise). An action that takes no target, such as a script
or a notification, is called without `entity_id`. `data` holds at most 16 keys and 1 KB as JSON. Each
value is a string of at most 256 characters with no control characters, a number, or true or false, and
reaches Home Assistant as text, which its actions read as they read YAML. Data is never rendered as a
template. A key that names a target is refused (`bad_request`): `entity_id`, `device_id`, `area_id`,
`floor_id`, `label_id`, `target`, `entities`, `group_members`, `source_player`, `player`, `players`,
and any key ending in `_entity_id`, `_device_id`, `_area_id`, `_floor_id`, `_label_id`, `_player` or
`_players` (such as `tts.speak`'s `media_player_entity_id`). So is a value shaped as an entity id
(`media_player.kitchen`), under any key, unless the add-on reads that entity. Targets go in
`entity_id`, held to what the add-on reads.

It answers once Home Assistant says the action ran (`{}`), at most 5 seconds later. If Home Assistant
refused it (an unknown action, a value it does not take), the answer is `bad_request` with Home
Assistant's own words, at most 200 characters. The other answers are `unavailable` without Home
Assistant, `unavailable` when Home Assistant does not let the device perform actions (above), and
`unavailable` with "the action may still run" when Home Assistant, having answered before, takes longer
than 5 seconds. A long script is better started with `script.turn_on`, which answers at once, than
called by its own name, which answers when the script ends. An action's response data is never asked
for, so nothing of Home Assistant comes back but whether the action ran.

### ha.state

`{"entity": "light.example", "state": "off", "known": true}`, or with `attribute`: one of the add-on's
entities or attributes changed. It is sent to every connection that has said hello, and each value
once when it first arrives after Home Assistant connects. Each entity or attribute is sent at most 5
times a second. A faster one's changes are gathered, and the latest is sent within 200 ms. A connection made later asks `ha.get` for what it missed.

### Limits

| Limit | |
| --- | --- |
| `ha_read` | 32 entities and attributes; `ha_call` 16 actions |
| `ha.call` | 5 at once, then one a second (`rate_limited`); 4 of an add-on's waiting for Home Assistant at once (`busy`); each waits at most 5 seconds, and is let go when its connection closes |
| Data | 16 keys, 1 KB as JSON, 256 characters a value |
| `ha.state` | 5 a second for each entity or attribute, the latest kept |
| A value | 4 KB, cut on a character's boundary and marked `cut` |

## Stage 4: the device (`device1`)

Stage 4 tells an add-on more about the device it runs on and the turns it hears, for dashboards,
clocks, kiosks and add-ons that watch how well the voice works over time (#882). Every part is read
only: nothing here changes a setting of the device, turns its microphones on, or carries words or
audio. A version with `buttons`, `device.state` or `alarms.read` requires `device1` beside `api1`, so a
device before stage 4 skips it. The `turn` and `near_miss` events go only to a version with `voice.events`
that requires `device1` too: one listed before them (or without `device1`) is never sent them, since its
owner agreed to less. The events below that need no capability
(`locale`, `shutdown`) are simply not sent by a device before stage 4; an add-on that does without them
needs no `device1`. An add-on ignores an event, or a field of an answer, it does not know: a newer
device may send it.

### What a turn was (`voice.events`)

With `voice.events`, the add-on also gets a `turn` event as each turn is over, about when the `voice`
event says `idle` (the two may come in either order; `id` ties a turn event to nothing else an add-on
sees, only to Home Assistant's): what opened it, how it ended, and how long each phase took. It has the fields of the
`esphome.techo5_voice` event Home Assistant gets, without the words, even with `voice.transcripts`
(those stay in the `voice` event):

```json
{"id": "k3f9", "trigger": "wake_word", "wake_word": "Hey Jarvis", "wake_score": 0.99, "wake_clarity": 12.4,
 "ended": "answered", "listen_ms": 2580, "think_ms": 260, "reply_ms": 2310}
{"id": "k3fa", "trigger": "wake_word", "wake_word": "Hey Jarvis", "wake_score": 1, "ended": "no_speech", "listen_ms": 1460}
{"id": "k3fb", "trigger": "button", "wake_word": "Hey Jarvis", "ended": "error", "error": "timeout", "listen_ms": 3100, "think_ms": 15000}
```

| Field | Means |
| --- | --- |
| `id` | the turn's id, as in the `esphome.techo5_voice` event, so the two can be matched |
| `trigger` | `wake_word`, `button`, `follow_up` or `home_assistant` (a question Home Assistant asked) |
| `wake_word` | the wake word of the slot that took the turn, as its phrase (`Hey Jarvis`), which chose its assistant whatever opened it |
| `wake_score` | the wake word's peak, 0 to 1, for a turn the device's own wake word engine opened |
| `wake_clarity` | how far the wake word stood out from the room, in dB, where Nearest device measured it |
| `ended` | `answered`, `no_speech` (nothing said; a turn woken by mistake ends so), `canceled` or `error` |
| `reason` | for `canceled`: `stopped`, `interrupted`, `cut_off`, `answered_elsewhere` or `wake_rejected` |
| `error` | for `error`: `timeout`, `no_home`, `not_ready`, `no_assistant`, or Home Assistant's code |
| `listen_ms`, `think_ms`, `reply_ms` | how long each phase the turn reached took; a phase it never reached is left out |

Numbers are JSON numbers here, not strings as on Home Assistant's bus. A turn waits up to a second for
its wake word's score before its event goes, as Home Assistant's does.

### near_miss (`voice.events`)

```json
{"wake_word": "Hey Jarvis", "peak": 0.78, "cutoff": 0.85}
```

A wake word that came close to waking the device and fell short, named by its phrase as in `turn`: its peak, and the score it had to
reach. It is the device log's "wake near miss" line, numbers only; the stop word's and the command
words' are left out. At most
one a second goes to an add-on, the highest of that second kept.

### Buttons (`buttons`)

With `buttons`, the add-on is told when one of the device's buttons is pressed, as Home Assistant's
button events tell it: the device still does what it always does with the press. An add-on takes
nothing away from the device or from Home Assistant's automations by listening.

```json
{"button": "action", "press": "double_press"}
```

`button` is `action`, `mute`, `volume_down`, `volume_up` or `power`, whichever the board has (the Shows
and the Spot have no action button); `press` is `press`, `hold`, `long_hold`, or, for the action button,
`double_press` and `triple_press`. As in Home Assistant, a double press arrives as `press`, `press`,
`double_press`, and repeats while a volume button is held are not sent. A press the device left to an
add-on that claimed it ([Button claims](#button-claims-claim1)) reaches that add-on with `"claimed": true`,
even without `buttons`, and the others as an ordinary press.

### device.status and device.state (`device.state`)

`device.status` answers the device's state now; the `device.state` event sends it again each time a
field changes, all of it, so an add-on keeps only the latest:

```json
{"muted": false, "volume": 0.3, "speaker_muted": false, "screen": "on", "night": false, "do_not_disturb": false,
 "quiet_hours": false, "home": true, "wifi": {"connected": true, "signal_dbm": -58}}
```

| Field | Means |
| --- | --- |
| `muted` | the microphones are cut (the mute button, or Home Assistant's switch) |
| `volume` | the speaker's volume, 0 to 1, as Home Assistant's media player has it |
| `speaker_muted` | the speaker is muted: its volume is kept, nothing is heard |
| `screen` | `on`, `dim` or `off`; left out on a device without a screen |
| `night` | the night clock is up |
| `do_not_disturb` | Do not disturb is on: intercom calls are turned away |
| `quiet_hours` | the device is in its quiet hours now: timers ring silently, chimes are held |
| `home` | Home Assistant is connected to the device's API now |
| `wifi` | joined to a network, and the signal in dBm; `signal_dbm` is left out when it is not known |

The device looks at its state every 2 seconds, in memory, and a mute is told at once: a change reaches
the add-on within 2 seconds. Wi-Fi is looked at every 30 seconds. A change in Wi-Fi signal alone is sent
at most once a minute and only when it moved 5 dB or more, so a signal wavering by a dB does not wake
the add-on every second; every other field goes when it changes.

### alarms.list and alarms (`alarms.read`)

`alarms.list` answers the device's own alarms and timers, the ones set by voice, on its screen, from
Home Assistant or by any add-on; the `alarms` event sends the whole list again each time it changes:

```json
{"alarms": [{"id": "a1", "time": "06:30", "days": ["mon", "tue", "wed", "thu", "fri"], "on": true,
             "next": "2026-12-07T06:30:00-07:00", "label": "Work"}],
 "timers": [{"id": "t7", "ends": "2026-12-05T18:42:10-07:00", "seconds": 600, "label": "Pasta"}]}
```

`next` is when the alarm rings next, in the device's time zone; it is left out for an alarm that is
off. `days` is empty for an alarm that rings once. A timer's `ends` is when it rings, left out while it is paused, and its `seconds` is its whole length. The labels
are what somebody named them, at most 64 characters. Nothing here can set, change or cancel an alarm
or a timer: an add-on sets its own timers with `timers`.

### What `hello` says of the device

From stage 4, the `device` in `hello`'s result also has the settings an add-on needs to draw times,
temperatures and text as the device does:

```json
"device": {"family": "show", "board": "athena", "width": 1280, "height": 800, "language": "en",
           "version": "v1.6.66", "time_zone": "America/Denver", "clock_24": false, "units": "F",
           "text_size": 100}
```

`time_zone` is the zone the device keeps its clock in, as it was set: an IANA name (`America/Denver`)
when it was chosen on the device, or the POSIX rule Home Assistant gives its devices
(`MST7MDT,M3.2.0,M11.1.0`) when it follows Home Assistant; left out when none was set. An add-on's
own clock is UTC, so one that shows the time reads it in this zone: in Go, `Welcome().Device.Location()`
makes a `time.Location` of either form (a name needs a zone database: import `time/tzdata`). `clock_24`
the screen's 24-hour clock setting; `units` `F` or `C`, as the device shows temperatures; `text_size` the screen's text size in
percent (100 on a device without a screen). When one of them changes, every add-on gets a `locale`
event with the four, whatever its capabilities: they are not private, and an add-on drawing a clock
should not be left showing the wrong hours. A change of time zone restarts the daemon, so it reaches
an add-on as a `shutdown` and a new `hello` rather than as a `locale` event.

### shutdown

Every add-on gets a `shutdown` event before the daemon stops it, whatever its capabilities:

```json
{"why": "update", "in_ms": 5000}
```

`why` is `restart` (the daemon restarts: a change of time zone, or a restart asked for), `update` (an
update of this add-on is being put in), `stop` (the owner stopped it, or it was stopped for the storage it
uses), `remove` (the owner removes it) or `reboot` (the device reboots, which is also how an update of
TECHO5 is put in on the devices that run TECHO5's own Linux). An add-on gets one `shutdown` before a
reboot, not another as the daemon then goes down.
`in_ms` is how long it has: for every stop but a reboot the event comes just before the add-on's
SIGTERM, and it has 5 seconds from that before it is killed; before a reboot the daemon makes, the
device waits a second after the event, and then goes down. That is enough to save its state, not to
finish a download. A device that loses power, or reboots without the daemon (a crash), sends nothing,
so an add-on still saves what matters as it goes.

### Limits

| Limit | |
| --- | --- |
| `turn` | one per turn |
| `near_miss` | one a second, the highest of that second kept |
| `device.state` | on each change; Wi-Fi signal alone once a minute, only after a 5 dB move |
| `alarms` | on each change; at most 32 alarms and 32 timers listed, the soonest first |
| `button` | every press, as Home Assistant gets it |
| `shutdown` | 5 seconds from the SIGTERM after it; 1 second before a reboot |

## Sound tone (`sound1`)

With `sound.tone` an add-on can shape the tone of everything the device plays, using up to 5 peaking
EQ filters applied in the device's output path right after the listener's Bass and Treble shelves, on
every tuning. A version that uses `sound.tone` requires `sound1` beside `api1`, so a device built
before `sound1` skips the version rather than refusing the catalog. `sound.tone` works on every
device (Shows, Spot and Dots).

```json
{"id": "room-eq", "api": 1, "capabilities": ["sound.tone"], "...": "the rest as for any add-on"}
{"version": "0.1.0", "requires": ["api1", "sound1"], "api": 1, "capabilities": ["sound.tone"], "...": "..."}
```

Filters run in the tuning's tone stage right after Bass and Treble (or the vendor's UserEQ on tunings
that have one), before the speaker's FIR/IIR EQ and compressor/limiter. Where a tuning plays words
and alarms flat (`FlatAlerts`), the add-on's peaking filters play flat too, and return once words or
the ring ends. The Lenovo Smart Clock and Smart Display 7 have no tuning; there the filters run in a tone
stage of their own, with a limiter after it. On the other devices without a tuning (the ones that show no
Bass and Treble) the filters are taken and change nothing. With no filters set, or with every filter's
gain at `0`, the audio output is unchanged sample for sample.

Only one add-on may hold `sound.tone` on a device at a time. While one add-on holds it, a second
add-on's `tone.set` is refused with `busy` (and a second add-on's `tone.clear` leaves the holder's
filters alone). Filters are kept in RAM only and are never persisted by the daemon — no eMMC writes
occur, and the add-on sends its filters again after `hello`. Filters are cleared and `sound.tone` is
released when the add-on calls `tone.clear`, closes its last connection, stops, is removed, or is
updated to a version without `sound.tone`.

### tone.set

Sets up to 5 peaking filters, at most 4 times a second after a burst of 10 (`rate_limited` past that):

```json
{"filters": [
  {"freq_hz": 120, "gain_db": -3.5, "q": 1.2},
  {"freq_hz": 3200, "gain_db": 2.0, "q": 2.5}
]}
```

| Field | Range | Notes |
| --- | --- | --- |
| `filters` | 0 to 5 items | more than 5 is refused with `too_large`; an empty list sets flat filters while keeping the hold until `tone.clear` |
| `freq_hz` | `40` to `16000` | center frequency in Hz |
| `gain_db` | `-6` to `+6` | gain in dB, in `0.5` dB steps (`0` is flat) |
| `q` | `0.3` to `8` | peaking filter Q factor |

The filters together may boost no frequency by more than 6 dB: filters that overlap add up, so two
`+6` filters at one frequency, or wide ones an octave apart, are refused with `bad_request`, which
names the frequency and the boost. The device measures the filters' combined response over 20 Hz to
20 kHz. Cuts may add up, since they only make the sound quieter. This keeps an add-on from clipping the
output, or pushing a small speaker past what it takes, on top of the listener's own Bass and Treble.

Every filter is validated before anything changes: any out-of-range, non-finite, or off-step value,
or a combined boost over 6 dB, rejects the whole request (`bad_request`, or `too_large` past 5
filters) and leaves any previously active filters untouched.

### tone.clear

Clears the add-on's peaking filters and releases `sound.tone`. Takes `{}` (no arguments).

## Volume (`volume1`)

With `volume.set` an add-on can set the device's volume and mute its speaker: the device's own music
volume, the one Sendspin and Spotify Connect set, not a volume of the add-on's own. A version that uses
`volume.set` requires `volume1` beside `api1`, so a device built before `volume1` skips the version
rather than refusing the catalog.

```json
{"id": "player", "api": 1, "capabilities": ["volume.set", "device.state"], "...": "the rest as for any add-on"}
{"version": "0.1.0", "requires": ["api1", "device1", "volume1"], "api": 1, "capabilities": ["volume.set", "device.state"], "...": "..."}
```

### volume.set

```json
{"level": 40}
{"muted": true}
{"level": 40, "muted": false}
```

| Field | Means |
| --- | --- |
| `level` | the volume in percent, 0 to 100; the device takes it in its 30 steps, rounded down |
| `muted` | mute or unmute the speaker; the volume is kept |

A field left out stays as it is, and one of them is needed. A `level` out of range is refused with
`bad_request`. In quiet hours a raise stops at the night volume, as it does for Spotify Connect; the
`device.state` event says where the volume ended, with `volume` as step/30 (0 to 1). A level of `0` is
the volume at its lowest, not a mute. The volume and the mute stay as set when the add-on stops, and the
device remembers the volume as it does any other. A new level is heard at once and saved 2 seconds after
the last one, or when the add-on disconnects, so a fade costs the flash one write.

A request for the volume and mute the device already has changes nothing: nothing is saved and nothing is
shown. A request with both mutes before it sets the level, and sets the level before it unmutes. At most 4
times a second after a burst of 10 (`rate_limited` past that, counting as a strike toward the ban).

## Button claims (`claim1`)

With `buttons.claim` an add-on takes presses of the action button for itself: the device then leaves
those presses to it, with no turn, setup page, radio or Bluetooth pairing of its own, and tells the add-on
each one as a `button` event with `"claimed": true`. Home Assistant's button events still report every
press, so an automation there can give a claimed press a job of its own. A version that uses it requires
`claim1` beside `api1`, so a device built before `claim1` skips the version rather than refusing the
catalog. Only the action button can be claimed: the mute is a latch only the button itself releases, and
the volume keys ramp and make up combinations of their own. Devices without an action button (the Shows,
the Spot, the Echo Pop) refuse nothing but never have a press to leave.

```json
{"id": "keys", "api": 1, "capabilities": ["buttons.claim", "entities"], "...": "the rest as for any add-on"}
{"version": "0.1.0", "requires": ["api1", "claim1"], "api": 1, "capabilities": ["buttons.claim", "entities"], "...": "..."}
```

### buttons.claim

```json
{"claims": [{"button": "action", "press": "press"}, {"button": "action", "press": "double_press"}]}
```

The add-on's claims become exactly this list, and the answer is the list in force; `{"claims": []}` gives
every press back. `press` is `press`, `double_press`, `triple_press`, `hold` or `long_hold`, as the
`button` event names them. A long hold comes after the same press's hold and always goes where that hold
went: an add-on that has the hold has the long hold too, as `"claimed": true` and whether or not it lists
`long_hold`, also when its claim ends in between, so on a Dot holding on does not start Bluetooth pairing.
A hold the device kept stays the device's. `long_hold` is claimed only together with `hold`. The first press of a double or triple likewise acts on
its own, and would start a turn, so `double_press` and `triple_press` are claimed only together with
`press`. A list that names another button, an unknown press or one
press twice is refused with `bad_request`, and one that names a press another add-on holds with `busy`;
either way nothing changes. At most 2 times a second after a burst of 10.

Claims are kept in memory only. They go with the add-on's last connection, when it stops and when it is
removed, so an add-on that crashes gives the button back. An add-on keeps what it wants to claim in its
own state and claims again after `hello`.

The device keeps a press something on it is waiting for, and the add-on is not told it as claimed then: a
call ringing or up (the button answers and hangs up), a ringing alarm or timer, a turn running or an
announcement playing (a press ends them), talking through a camera or recording takes, a video, the
setup page, a house word or first run waiting for a press to let someone in, Wi-Fi setup over Bluetooth
waiting for one to let the phone in, and the sign-in a Dot on a hotel's network takes presses for. A
`press` is also the device's while the wake light an alarm left on is up and no music plays: it turns
the light off. A `hold` or `long_hold` is the add-on's only while Home Assistant is connected: without it,
the hold is the way to the setup page.

Each press of a double or triple is reported on its own first, so an add-on that claims `press` and not
`double_press` leaves a quick second press to the device: on a Dot, two taps start or stop the radio kept
on it, and stop music Music Assistant plays. Claim `double_press` beside `press` (and act on it or not)
to keep the button to yourself.

## Weather (`weather1`)

With `weather.read` an add-on reads the weather and forecast the device already has, so a home face or
any other add-on can show what the device's own clock shows, with or without Home Assistant. It is read
only: nothing is fetched for the add-on, and the device's location, the weather entity's name, the
provider's address and any key are never given. A version that uses `weather.read` requires `weather1`
beside `api1`, so a device built before `weather1` skips the version rather than refusing the catalog.
It works on every device family (Shows, Spot and Dots), screen or not. Its consent line is an ordinary
one: *Reads this device's weather and forecast: now, today's high and low, and the next few hours.*

```json
{"id": "daytimer", "api": 1, "capabilities": ["weather.read", "screen.face"], "...": "the rest as for any add-on"}
{"version": "0.1.0", "requires": ["api1", "screen1", "face1", "weather1"], "api": 1, "capabilities": ["weather.read", "screen.face"], "...": "..."}
```

### weather.get and the weather event

`weather.get` takes `{}` and answers the weather now. The `weather` event sends the same again, all of it,
when the device's forecast changes.

```json
{
  "available": true,
  "units": "F",
  "updated": "2026-12-20T14:05:12-06:00",
  "source": "device",
  "current": {"condition": "partlycloudy", "temperature": 41.2, "humidity": 63},
  "today": {"high": 46, "low": 33, "rain_chance": 20},
  "hours": [
    {"time": "2026-12-20T15:00:00-06:00", "temperature": 42, "condition": "partlycloudy", "rain_chance": 10},
    {"time": "2026-12-20T16:00:00-06:00", "temperature": 41, "condition": "rainy", "rain_chance": 60,
     "precipitation": {"amount": 0.02, "unit": "in"}},
    {"time": "2026-12-20T17:00:00-06:00", "temperature": 39, "condition": "rainy", "rain_chance": 70,
     "precipitation": {"amount": 0.04, "unit": "in"}}
  ]
}
```

| Field | Means |
| --- | --- |
| `available` | `false`, with nothing else in the answer, when the device has no forecast (weather is off, nothing fetched yet) or the one it has was fetched more than 3 hours ago |
| `units` | `"F"` or `"C"`: the unit of every temperature in the answer (the unit the forecast came in, which is the device's Units setting for the device's own forecast) |
| `updated` | when the forecast was fetched (RFC 3339, the device's time zone) |
| `source` | `"home_assistant"` or `"device"`: which provider it came from (Home Assistant's weather entity, or the device's own forecast for a device with no Home Assistant). Nothing more about it |
| `current.condition` | Home Assistant's condition names: `sunny`, `clear-night`, `partlycloudy`, `cloudy`, `rainy`, `pouring`, `snowy`, `snowy-rainy`, `fog`, `lightning-rainy`, `hail`, `exceptional`, ... (the night form is given at night, as the clock draws it) |
| `current.temperature` | the temperature now, a number |
| `current.humidity` | relative humidity in percent |
| `today.high`, `today.low` | today's high and low |
| `today.rain_chance` | today's chance of rain in percent |
| `hours` | the next 3 hourly entries after now (fewer when the source gives fewer, left out when it gives none) |
| `hours[].time` | the start of the hour (RFC 3339) |
| `hours[].temperature`, `condition`, `rain_chance` | as for now and today |
| `hours[].precipitation` | the liquid-equivalent amount expected in the hour, `{"amount": 0.04, "unit": "in"}`; the unit is `"mm"` or `"in"` as the source gives it |

A field that is not known is left out, never filled with a zero, so `0` always means zero. Which fields
are there depends on the source: the device's own forecast gives all of them; a Home Assistant weather
entity gives what its integration does (humidity, hourly rain chance and amounts vary, and an hourly
forecast is optional).

The `weather` event goes to every add-on granted `weather.read` when the device fetches a new forecast, at
most once a minute (a change inside that minute is held, and the latest one sent when it has passed), and
never the same weather twice in a row. The device fetches the forecast about as often as its own clock
does; an add-on does not make it fetch more. When the forecast goes stale the add-on is not told, so it
should treat a `weather.get` that says `available: false`, or an `updated` older than it likes, as no
weather. Add-ons also run on Dots, which have no screen: nothing here needs one.

## Calendar (`calendar1`)

With `calendar.read` an add-on reads upcoming events from the calendars this device already shows, with
or without Home Assistant. It is read only. Nothing is given about which calendar an event is on: never
a calendar's name, entity ID, feed address, description, location or color. Events from calendars hidden
on this screen are left out. A version that uses `calendar.read` requires `calendar1` beside `api1`, so
a device built before `calendar1` skips the version rather than refusing the catalog. It works on every
device family (Shows, Spot and Dots). Its consent line is an ordinary one: *Reads the calendars this
device shows: the titles and times of events now and in the next two weeks.*

```json
{"id": "daytimer", "api": 1, "capabilities": ["calendar.read", "screen.face"], "...": "the rest as for any add-on"}
{"version": "0.1.0", "requires": ["api1", "screen1", "face1", "calendar1"], "api": 1, "capabilities": ["calendar.read", "screen.face"], "...": "..."}
```

### calendar.get and the calendar event

`calendar.get` takes `{}` and answers the upcoming events now. The `calendar` event sends the same
again, all of it, when the device's calendar changes.

```json
{
  "available": true,
  "until": "2027-01-03T00:00:00-06:00",
  "events": [
    {"title": "Dentist", "start": "2026-12-20T15:00:00-06:00", "end": "2026-12-20T16:00:00-06:00"},
    {"title": "Holiday", "start": "2026-12-25", "end": "2026-12-26", "all_day": true}
  ]
}
```

| Field | Means |
| --- | --- |
| `available` | `false`, with nothing else in the answer, when the device shows no calendar or has not read it yet |
| `until` | the end of the 14 days covered, today being the first: a midnight (RFC 3339, the device's time zone) |
| `more` | `true` when more than 50 events matched and some were left out; left out otherwise |
| `events` | events not yet over now that begin before `until`, earliest first, at most 50. Left out when `available` is `true` and nothing is coming up |
| `events[].title` | the event's title; left out if empty |
| `events[].start`, `end` | for timed events, RFC 3339 in the device's time zone. For all-day events, dates (`"2006-01-02"`), with `end` the day after the last day (as in iCalendar and Home Assistant) |
| `events[].all_day` | `true` for an all-day event; left out otherwise |

The `calendar` event goes to every add-on granted `calendar.read` when the device's calendar changes, at
most once a minute (a change inside that minute is held, and the latest one sent when it has passed),
and never the same calendar twice in a row. The device reads its calendars again about every 15 minutes.
Don't count on an event being sent the moment something ends: drop it yourself once its `end` passes. In Go: `Client.CalendarGet`.

## Sounds you upload (`upload1`)

With `sound.upload` the owner can give an add-on sounds of their own: the add-on's card on the setup page
gets *Its sounds*, a list with a Delete for each and an Upload for a WAV file, behind the page's let-in
and its token like every form there. A thinking-sound or chime add-on can then play the owner's sounds
rather than only the ones its release pinned. A version that uses `sound.upload` requires `upload1`
beside `api1`, and lists `sound` too (playing them is `sound.play`), so a device built before `upload1`
skips the version rather than refusing the catalog. It works on every device family (Shows, Spot and
Dots). Its consent line is an ordinary one: *Plays sounds you upload for it on this page.*

```json
{"id": "thinking-sounds", "api": 1, "capabilities": ["sound", "sound.upload", "voice.events"], "...": "the rest as for any add-on"}
{"version": "0.1.0", "requires": ["api1", "voice1", "upload1"], "api": 1, "capabilities": ["sound", "sound.upload", "voice.events"], "...": "..."}
```

Each sound is checked when it is uploaded exactly as a pinned sound is before it plays: a WAVE file of
mono, 16-bit PCM, 8 to 48 kHz, at most 5 seconds and 512 KB (`addonapi.ParseWAV`). Nothing is converted;
the card says what it takes. Its name is the file's, made a sound's name: lowercase letters, digits,
`-` and `_`, ending in `.wav`, at most 48 characters (`Thinking Sound #2.WAV` is kept as
`thinking-sound--2.wav`); a file of the same name replaces it. An add-on may have at most 32 sounds,
4 MB in all (`addonapi.MaxUploads`, `addonapi.UploadQuota`); an upload past either is refused whole.

They are kept in the add-on's own folder, `/data/techo5-addons/<id>/uploads/`, beside its state folder
rather than in it: the folder and each sound are root's, mode `0700` and `0600`, written only by the
device, so the add-on can neither change them nor point one at another file, and the device reads each
one again, through no link, before it plays it. The add-on never reads them itself; it lists them and
plays them by name. They stay through the add-on's updates, are deleted by an update that no longer has
`sound.upload`, and go when the add-on is removed; removing it with *Also delete what it keeps* unticked
keeps them, with its settings, for installing it again.

Storage is written only when the owner uploads or deletes a sound (a temporary file synced and renamed
over the name, so a power cut leaves the old sound or the new): at most 4 MB for each add-on, once,
and nothing on a timer or from the add-on.

### uploads.list and the uploads event

`uploads.list` takes `{}` and answers every sound uploaded for the add-on, by name, with how much of its
quota they use. The `uploads` event sends the same again, all of it, each time the owner uploads or
deletes one.

```json
{"uploads": [{"name": "hmm.wav", "bytes": 96044}, {"name": "rain.wav", "bytes": 480044}],
 "used": 576088, "quota": 4194304, "max": 32}
```

`sound.play` `{"upload": "rain.wav"}` plays one; a name not uploaded is `not_found`, a name that is not a
sound's name is `bad_request`, and without `sound.upload` it is `denied`. An add-on served over a stream
with no folder for them answers `unavailable`. In Go: `Client.Uploads` and `Client.PlayUpload`;
`addonapi.ValidUploadName` and `addonapi.UploadName` check and make names as the device does.

### Testing uploads with the fake daemon

`techo5-addon-fake` stands in for the card from the keyboard: `upload FILE` keeps a WAV as the page would,
under the name the page would give it, checked the same way and held to the same quota, and sends the
`uploads` event; `unupload NAME` deletes one; `uploads` lists them. They are kept in `-uploads DIR`, or
in a temporary folder emptied when the fake ends.

## Room audio (`mic1`)

With `mic.listen` an add-on receives the same 16 kHz mono room audio stream TECHO5 sends to wake
word detection (after TECHO5's built-in echo cancellation and leveling, or the External ASP's output
when that is active), as signed 16-bit little-endian samples in 20 ms frames (320 samples, 640 bytes).
A version that uses `mic.listen` requires `mic1` beside `api1`, so a device built before `mic1` skips
the version rather than refusing the catalog. `mic.listen` works on every device family with
microphones (Shows, Spot and Dots); on a device without microphones (such as the Skylight Calendar),
`mic.start`, `mic.stop` and `mic.status` answer `unavailable`.

```json
{"id": "sound-ai", "api": 1, "capabilities": ["mic.listen", "entities"], "...": "the rest as for any add-on"}
{"version": "0.1.0", "requires": ["api1", "mic1"], "api": 1, "capabilities": ["mic.listen", "entities"], "...": "..."}
```

Its consent line is drawn in bold in every screen language:

> **Hears the room through this device's microphones, all the time, as audio: anything said or played near it reaches this add-on's code.**

### Socket and frame format (`mic.sock`)

While the add-on is granted `mic.listen`, the daemon creates a Unix stream socket `mic.sock` in the
add-on's runtime folder beside `api.sock` (`TECHO5_ADDON_API`), mode `0600`, owned by the add-on's
user alone, and verifies `SO_PEERCRED` on every connection (refusing root and any other user). Only
one `mic.sock` stream connection is active per add-on at a time; a newer connection replaces an older
one. Revoking the grant, removing the add-on, or stopping it closes and removes `mic.sock` at once.

Audio flows over `mic.sock` only between `mic.start` and `mic.stop` while the device is not muted.
Each 20 ms frame on `mic.sock` is a fixed 12-byte big-endian header followed by 640 bytes of signed
16-bit little-endian mono PCM (652 bytes total):

| Bytes | Type | Meaning |
| --- | --- | --- |
| `0..7` | `uint64` (big-endian) | Sequence number, starting at 1 and incrementing by 1 per 20 ms frame while flowing; gaps show dropped frames |
| `8..9` | `uint16` (big-endian) | Flags bitmask: `0x0001` (`MicFlagSpeakerPlaying`) set while this device's speaker is playing (media, speech, chimes, rings or calls); `0x0002` (`MicFlagVoiceTurn`) set while a voice turn is active |
| `10..11` | `uint16` (big-endian) | Number of 16-bit little-endian mono samples following (always `320` in `mic1`) |
| `12..651` | `320 × int16` (little-endian) | 20 ms of 16 kHz mono room audio |

In Go, `addonapi.DialMic(ctx, "")` connects to `mic.sock` beside `TECHO5_ADDON_API` and returns a
`*addonapi.MicReader` whose `ReadFrame` / `ReadFrameInto` methods decode headers and samples (and
`addonapi.ReadMicFrame` decodes one frame from any `io.Reader`).

### Ops and `mic.state`

- **`mic.start`** (`{}`): asks the daemon to begin sending 20 ms frames over `mic.sock` and answers
  `{"flowing": bool, "reason": "..."}`. If the device is currently muted, `flowing` is `false` and
  `reason` is `"muted"`; audio begins flowing automatically once unmuted, announced by a `mic.state`
  event.
- **`mic.stop`** (`{}`): stops room audio frames from flowing to this add-on (when no add-on listens,
  the daemon unsubscribes from the microphone pipeline completely) and answers
  `{"flowing": false, "reason": "stopped"}`.
- **`mic.status`** (`{}`): answers whether room audio is flowing now and why not (`MicState`).
- **`mic.state` event**: `{"flowing": bool, "reason": "..."}`, with `reason` one of `"started"`,
  `"stopped"` or `"muted"`.

### Privacy boundary

- **Muted means nothing.** While the microphones are muted (the mute button, Home Assistant's mute
  switch, or the hardware switch where the device has one) or cut by `SoftwareCut`, no frames are
  sent at all — not even zeroed frames — any queued frames in the add-on's ring are discarded
  immediately, and `mic.state` says `"muted"`. Frames already handed to the socket before a mute or
  `mic.stop` may still be read from `mic.sock`, but none captured after it are ever sent.
- **Never a conversation or take recording.** From the first ring of a phone call, Drop In or
  intercom, the start of a talk through a camera, or while recording wake word takes, until it ends,
  no frames are sent either: an add-on hears the room, not a call or private recording. `mic.state`
  does not change for it; the frames simply stop, and resume a second after it ends (so none from
  its last moments, still buffered, get through).
- **Visible to the owner.** While any add-on receives room audio, Shows and the Spot draw a small
  amber listening mark in the device's pill (a dim red one on the red night clock), and every device with
  microphones (Dots included) turns on its diagnostic Home Assistant binary sensor *Add-on listening*
  (`binary_sensor.<device>_add_on_listening`) and lists the listening add-ons' names in the companion
  diagnostic text sensor *Add-on listening names* (`sensor.<device>_add_on_listening_names`).
- **Never stored by TECHO5 and never blocking.** The daemon keeps nothing of the audio it sends.
  Each listening add-on gets a bounded in-memory ring of 16 frames (~10 KB); if the add-on falls
  behind, incoming frames are dropped (shown by a gap in `seq`) rather than backing up the audio
  pipeline or delaying wake word detection.
- **Immediate teardown.** Revoking the grant, removing the add-on, stopping it, or closing its last
  API connection stops audio immediately; revoke, remove and stop close and unlink `mic.sock` at once.

### Catalog review rule for `mic.listen`

A version with `mic.listen` is listed in the catalog only if it analyzes the audio on the device and
sends results, not audio. One exception: short clips of what set off an alert (a few seconds each,
kept in memory only) may be played back on the local network, never sent to the internet, and only
once the owner has turned that on in the add-on (off by default). An add-on that streams the room,
all the time or on request, is never listed. It keeps nothing on flash except what the owner
explicitly asks it to save, and its README must state what it detects, what it sends and whether it
keeps alert clips.

## Wake words (`wake1`)

With `wake.detect` (only beside `mic.listen`), an add-on can run its own wake word detector in its
own unprivileged process over `mic.sock`, register up to 8 wake words on the device, and report
detections that enter TECHO5's normal voice pipeline. A version that uses `wake.detect` requires
`wake1` beside `mic1` and `api1`, so a device built before `wake1` skips the version rather than
refusing the catalog. `wake.detect` works on every device family with microphones (Shows, Spot and
Dots); on a device without microphones, every wake op answers `unavailable`.

```json
{"id": "custom-wake", "api": 1, "capabilities": ["mic.listen", "wake.detect"], "...": "the rest as for any add-on"}
{"version": "0.1.0", "requires": ["api1", "mic1", "wake1"], "api": 1, "capabilities": ["mic.listen", "wake.detect"], "...": "..."}
```

Its consent line is drawn in bold in every screen language, separate from `mic.listen` so adding
`wake.detect` in an update asks the owner for consent again:

> **Adds wake words to this device and starts a voice turn whenever it reports hearing a wake word you chose from it.**

### Identity, display, and slots

- **Global ID**: TECHO5 namespaces every registered word as `addon_<addon-id>:<local-id>`. Because
  neither `<addon-id>` nor `<local-id>` can contain `:`, the mapping is injective across all
  `(addon-id, local-id)` pairs. The `addon_` prefix is reserved: uploaded wake words and Home
  Assistant `custom_wake_words` offers using it are refused or ignored so nothing can spoof or shadow
  an add-on word.
- **Display phrase**: Every registered word appears in Home Assistant's **Wake word 1** and
  **Wake word 2** selects, on the device settings sheet, and on the setup page as
  `<phrase> (<Add-on Name>)`. Case-folded duplicate phrases across built-in and add-on words are
  refused (`bad_request`).
- **Limits**: At most 8 registered words per add-on and 16 across all add-ons (`busy` past either
  limit). Local `id` matches `^[a-z][a-z0-9_]{0,31}$`; `phrase` is 1 to 40 UTF-8 characters with no
  control or invisible/bidi characters; `languages` lists up to 20 BCP-47 tags (defaulting to
  `["en"]`).
- **Stop word stays ours**: Add-on words appear only in Wake word 1 and 2, never on the stop word,
  hang-up word, or music command-word lists. An engine that hears "stop" as part of its own word
  ("Alexa, stop") can report it with `wake.report`'s `stop`, which TECHO5 takes as its own stop word
  right after that word only (below).
- **Threshold sliders**: When an add-on word is selected in a slot, TECHO5 clears its own local
  detector in that slot (zero local CPU/RAM) and ignores Home Assistant's threshold sliders for that
  slot; the add-on owns its sensitivity in its own settings, and the sliders apply again if the slot
  switches back to a built-in word.

### Ops and `wake.active`

- **`wake.register`** (`{"id": "alexa", "phrase": "Alexa", "languages": ["en"], "tail": false}`):
  registers or updates one wake word owned by this add-on and answers
  `{"id": "alexa", "wake_word_id": "addon_custom-wake:alexa", "phrase": "Alexa (Custom Wake)", "active": true, "slot": 1}`.
  Set `"tail": true` when the detector fires before the word ends so TECHO5 waits up to 300 ms past
  the reported end sample before cutting wake word audio for Home Assistant; the default `false`
  slices ending at the reported sample with no added wait.
- **`wake.unregister`** (`{"id": "alexa"}`): removes one registered word (`not_found` if unknown)
  and immediately falls back any slot using it.
- **`wake.status`** (`{}`): answers `{"words": [{"id": "...", "wake_word_id": "...", "phrase": "...", "active": bool, "slot": 1}]}`
  sorted by local `id`.
- **`wake.report`** (`{"id": "alexa", "seq": 14820, "offset": 192, "start_seq": 14785, "start_offset": 64, "score": 0.94, "cutoff": 0.85}`):
  reports a detection anchored to a `mic.sock` frame sequence number (`offset`, `start_seq`,
  `start_offset` and `cutoff` are optional; omitted `offset` defaults to `320`, the end of frame
  `seq`). Accepted reports answer `{"accepted": true, "slot": 1}` and enter TECHO5's normal wake
  path (chime, ducking, direction, `Last wake score`, command-word contest, nearest-device
  arbitration by exact `wake_word_id` using TECHO5's own microphone standout clarity, and Home
  Assistant voice pipeline slicing command audio cleanly from the reported end sample and wake audio
  from TECHO5's own microphone history).
- **`wake.report` with `stop`** (`{"id": "alexa", "seq": 14870, "offset": 96, "score": 1, "stop": true}`):
  reports that the add-on's engine heard "stop" right after a wake of this word ("Alexa, stop"),
  ending at `seq` and `offset`. TECHO5 handles it as its own stop word would (`voice.Interrupt`):
  it stops the ring, the reply, the announcement, the video or the music, canceling the turn the
  word opened. It is accepted (`{"accepted": true, "slot": 1}`) only for the word of this add-on's
  last wake that TECHO5 accepted on this device (took for its word, whether or not this device then
  won the turn among the devices that heard it, as TECHO5's own stop word is not arbitrated either),
  ending after that wake's end and at most 2 s after it, once per wake, and only while something
  sounds; with nothing sounding it is refused (`busy`), so "Alexa,
  stop the timer" stays a request. One "stop" heard by both TECHO5's own stop word and the add-on
  interrupts once: within 1 s of the stop word interrupting, the add-on's stop is refused (`busy`)
  and its wake used up, and within 1 s of an add-on's stop the stop word does not interrupt again.
  `start_seq` and `start_offset` are ignored. It takes the same
  validation as any `wake.report`, and its own rate allowance (below).
- **`wake.active` event**: `{"words": [{"id": "alexa", "slot": 1}]}` sent whenever the set of this
  add-on's own registered words selected in slots 1–2 changes (empty `[]` when none are selected, so
  the add-on can call `mic.stop` and pause its models). An add-on is never told what other words are
  selected.

### Validation, rate limits, and privacy gates

- **Sequence freshness**: `seq` must be a recent frame actually sent to this add-on over `mic.sock`
  within the last 4 s (200 frames). Mute, `SoftwareCut`, call/talk-back drain, `mic.stop`, and
  `mic.sock` reconnects invalidate prior sequence numbers (`bad_request`). `score` must be in
  `(0, 1]`, `cutoff` in `[0, 1]`, `offset` in `0..320`, and optional `start_seq` strictly before
  `seq` within 2 s.
- **Refusals of `stop` (`busy`)**: for a word that is not selected or is not the one this add-on's
  last accepted wake was, at or before that wake's end or more than 2 s after it, a second time for
  one wake, with nothing sounding, while microphones are muted or under `SoftwareCut`, and during a
  phone call (or one waiting to be dialed), camera talk-back, or wake-word take recording except to
  end a ring, as the stop word does.
- **Refusals (`busy`)**: An add-on can never open a turn for an unselected word, while microphones
  are muted or under `SoftwareCut` or post-unmute settle, during a phone call, Drop In, intercom,
  camera talk-back, or wake-word take recording (`mic1` holds frames back and drains its ring during
  calls and talk-back, so add-on wake words never wake during a call even when *Wake word during
  calls* is on), while a voice turn is already `listening` (interrupting `thinking` or `replying` is
  allowed), during a slot's 800 ms refractory window, or if a command word won the contest.
- **Rate limits**: `wake.register` and `wake.unregister` share a bucket of burst 8 then 1 per 5 s;
  `wake.report` allows burst 2 then 1 per 2 s (`rate_limited`, counting as a strike toward the
  1-minute disconnect/ban). A `wake.report` with `stop` has its own allowance of burst 2 then 1 per
  2 s, apart from the wakes': it never uses or is refused by theirs, and one refused for it is
  `rate_limited` without a strike.

### Lifecycle and fallback

Registrations live in RAM only. At boot, if `state.json` names an add-on wake word not yet
registered, slot 1 runs the default built-in word without overwriting `state.json` and switches to
the add-on word once the add-on registers it. If the add-on stops, crashes, closes its last API
connection, or is disabled, TECHO5 unregisters its words at once and falls back any active slot to
the built-in detector so the device is never left deaf, while keeping the saved choice in
`state.json`. Removing the add-on or updating it to a version without `wake.detect` clears any
saved wake word slots owned by that add-on from `state.json` and refreshes Home Assistant when idle.

### Catalog review rule for `wake.detect`

Mirrors `mic.listen`: a catalog-listed `wake.detect` add-on must perform wake detection on the
device, never stream room audio off-device, ship no proprietary vendor binaries, and document its
wake words and engine in its README. An add-on that relies on a helper outside TECHO5's add-on API
(such as an engine that needs root) names that helper and what it runs as in its README and listing;
the catalog lists only the unprivileged add-on.

## Live voice (`talk1`)

With `talk`, your add-on answers a wake word itself, in place of the owner's assistant. It hears the
room and speaks back at the same time, so people can talk over an answer. Which model you use, how
you sign in and what sound format it wants are up to you.

`addon.json` and the catalog entry both say where the sound goes:

```json
"capabilities": ["talk", "settings"],
"talk": {"sends": "To Example AI, with the key you enter. They bill you for it"}
```

`sends` is at most 160 characters. Name every service the sound can go to, or say that it goes to a server
the owner sets. It is on the consent screen in bold, and other words for it ask the owner again. The catalog
entry requires `api1` and `talk1`. You don't need `mic.listen` or `audio.play`.

The owner picks the wake word under **Wake words it answers** on your add-on's card. Until then you
hear nothing.

### A turn

1. Send `talk.ready` once you can take a turn: `{"ready": true}`. If you can't, say why in a few words:
   `{"ready": false, "reason": "Not signed in"}`. The card shows it. A new connection starts as not ready.
2. Somebody says the wake word or presses the device's button. You get `talk.start`:

   ```json
   {"turn": 3, "socket": "talk-3.sock", "language": "en-US", "seconds": 300, "near_speech": true}
   ```

3. Connect to that socket within 5 seconds. It is in the folder of `TECHO5_ADDON_API`. What was said since
   the wake word is waiting for you.
4. Read the room from it and write your answer to it, until the turn ends.
5. You get `talk.ended` with the reason.

Only somebody in the room can start a turn. An add-on can't, and neither can Home Assistant. A wake word that
an add-on listens for ([`wake.detect`](#wake-words-wake1)) can't be answered by any add-on. If you aren't
ready, the device plays its failure tone and no sound goes anywhere.

### The sound

The room comes as [`mic.sock` frames](#socket-and-frame-format-micsock) do: 16 kHz mono, 20 ms each, with the
device's own sound taken out where its echo cancellation is on. The flags are:

| Flag | Means |
| --- | --- |
| `0x0001` | The device's speaker is playing. |
| `0x0004` | The device can tell a person from its own speaker right now. |
| `0x0008` | A person is talking over the speaker. Only with `0x0004`. It is a hint: a loud answer can set it. |

`near_speech` in `talk.start` says whether this device can set the last two at all. How well a device hears
somebody over its own voice depends on the model and the volume, and isn't measured on all of them. The wake
word cuts in as well.

Your voice goes back in pieces, each with a 12-byte big-endian header:

| Bytes | Type | Meaning |
| --- | --- | --- |
| `0..3` | `uint32` | Epoch: 0 at first, then the one the last `talk.flush` answered |
| `4..7` | `uint32` | Sample rate: 16000, 24000 or 48000. Keep to one within an epoch. |
| `8..9` | `uint16` | `0x0001` on the last piece of an answer, which may be empty |
| `10..11` | `uint16` | How many samples follow, at most 4800 |
| `12..` | `int16` (little-endian) | 16-bit mono |

Send as fast as you like. The device keeps a few seconds and then makes you wait.

### Ops

| Op | What it does |
| --- | --- |
| `talk.state` `{"turn": 3, "state": "thinking"}` | Says what you are doing: `listening`, `thinking` or `speaking`. The ring and the screen follow it. While your voice is heard the device shows that by itself. Answers `played_ms` and `buffered_ms`. |
| `talk.flush` `{"turn": 3}` | Drops your voice that was not heard yet, for when somebody talks over it. Answers `played_ms`, where to tell your model it was cut off, `dropped_ms`, and the `epoch` to send from here on. |
| `talk.end` `{"turn": 3, "reason": "goodbye"}` | You are done. The room's sound stops at once, and what you already sent is still played. With `"failed": true` the rest is dropped and the device plays its failure tone. |

`talk.ended` gives one of these reasons:

| Reason | Means |
| --- | --- |
| `done` | Your own `talk.end`. |
| `stopped` | Somebody said the stop word or a wake word, or pressed the button. |
| `taken` | A call, an alarm, a timer or an announcement. |
| `muted` | The microphones were muted. |
| `time` | The `seconds` were used up. |
| `error` | You said `failed`, never connected, hung up or broke the format. |

In Go: `Client.TalkReady`, `TalkStartOf`, `Client.DialTalk`, then `Talk.Hear`, `Say`, `Flush`, `State`, `End`
and `Fail`. [`echod/cmd/techo5-addon-echo`](../echod/cmd/techo5-addon-echo) is a small add-on to start from:
it says back what it hears, stops when you talk over it, and uses no service.

### What the device sees to

- Muted means no sound at all. A call or a ring ends the turn.
- A turn lasts 5 minutes at most. Its time counts toward the minutes a day set under **Realtime voice**.
- During a turn your add-on is shown as listening, on the screen and in Home Assistant, as with
  [room audio](#privacy-boundary).
- TECHO5 records nothing of it. If you are too slow to read, frames are dropped and `seq` shows the gap.
- The owner's Home Assistant doesn't take part. Your add-on can't control the house through `talk`.

### Catalog review rule for `talk`

An add-on may send room audio off the device only during a conversation the user opened with its wake word
or a button on the device. Its consent line and README must name every service it can send to, or say that it
goes to a server the user sets. The README also says who pays for the service. The rule for `mic.listen`
stays as it is.

## Hardware video stream (`videostream1`)

Every device takes `videostream1` in the catalog, but only one with a hardware video decoder and a DRM
panel plays it: today the Echo Show 5 2nd gen on the 6.18 build. Elsewhere `video.stream.open` answers
`unavailable`, so an add-on keeps its own way of playing video for those.

With `video.stream` (requires `api1`, `screen1`, `panel1` and `videostream1`; only beside `panel`;
only where the device has a hardware video decoder and a DRM panel, today the Echo Show 5 2nd gen on
the 6.18 build), an add-on holding an active DRM panel lease whose compositor connected
to `seat_socket` can stream encoded video bytes to `echod`'s hardware pipeline (`techo5-ffmpeg64`
demux on `pipe:0` with `-protocol_whitelist pipe` -> `techo5-vdec` -> `techo5-gpu`) while keeping
its panel lease and `audio.sock` open:

- `video.stream.open` `{"codec": "h264", "container": "fmp4", "width": 854, "height": 480, "fps": 30, "title": "Clip", "controls": true}`
  validates the format (Stage 1: `h264` in `fmp4`, `64..1920` by `64..1088`, `fps` `0` or `1..60`),
  creates `/run/techo5-addons/<id>/video.sock` (`0600`, owned by the add-on's UID, `SO_PEERCRED`-checked,
  single connection), and answers `{"id": "vs-1", "socket": "/run/techo5-addons/<id>/video.sock"}`.
  The add-on writes raw fragmented MP4 bytes (`ftyp`+`moov` followed by `moof`+`mdat` fragments) to
  the socket. Audio stays on the panel lease's `audio.sock`; `echod` runs silent wall-clock pacing
  anchored at the first decoded frame until the add-on reports its player's clock (`"clock"` below).
  Optional `"controls": true` says the add-on carries out `video.stream.command` events (below): a
  tap on the hardware picture then brings up the device's own video controls over it instead of
  ending the stream.
- `video.stream.control` `{"id": "vs-1", "action": "show" | "hide" | "stop" | "clock"}`:
  - `"show"` sends `SERVER_DISABLE_SEAT` over `seat.sock`, waits up to 500 ms for the compositor's
    `CLIENT_DISABLE_SEAT` ack (failing with `unavailable` on timeout so the add-on can fall back to
    software decoding), drops DRM master on the compositor's card fd, brings `techo5-gpu` onto the
    screen without ending the panel lease, starts hardware decode, and emits
    `video.stream.state` `{"id": "vs-1", "state": "playing"}`. Hardware decode failures never fall
    back to CPU `ffmpeg` in `echod`. Calling `"show"` on a stream that has already stopped is
    refused with `bad_request`; open a new stream and send a fresh `ftyp`+`moov` to show video
    again.
  - `"hide"` and `"stop"` both end the stream: they stop playback, release `techo5-gpu`, restore
    DRM master and send `SERVER_ENABLE_SEAT` to the compositor if showing, close `video.sock`'s
    connection and remove the socket file, and emit `video.stream.state`
    `{"id": "vs-1", "state": "stopped", "reason": "addon"}`. Without `"controls"`, a tap anywhere on
    the playing video ends the stream the same way with `"reason": "tap"`.
  - `"clock"` `{"id": "vs-1", "action": "clock", "clock_ms": 12000, "paused": false, "rate": 1, "duration_ms": 600000}`
    reports the add-on's player: `clock_ms` (`0` to `1e10`, required) is the stream time, on the
    fMP4's own timeline in milliseconds, that the player presents now; `paused` whether it stands
    still; `rate` its speed (`0` meaning `1`, else `0.1` to `4`); `duration_ms` (optional, `0` to
    `1e10`) how long the video runs on the same timeline, absent or `0` for a live stream. The shown
    pictures follow the reported clock, so they keep time with the sound the add-on plays; with a
    duration the device's controls offer a bar to seek on. Accepted before `"show"` but not
    kept: report the clock once the stream plays.
- `video.stream.command` `{"id": "vs-1", "action": "play" | "pause" | "seek" | "browse" | "home", "position_ms": 90000}`
  (only for a stream opened with `"controls": true`) asks the add-on to do what the owner chose on
  the device's controls; `position_ms` goes with `"seek"`, on the same timeline as `clock_ms`.
  - `"play"` and `"pause"` play or pause the add-on's player.
  - `"seek"`: the add-on moves its player and is expected to stop the stream and open a new one from
    the new place. A stream the add-on stops within 3 seconds of the seek keeps the screen as it is
    (the last picture, then the controls with a loading indicator) for up to 30 seconds while the
    next stream comes; its controls meanwhile reach the add-on addressed to the stopped stream's
    `id`. With no new stream playing in that time, the add-on gets its screen back. A `"browse"` or
    `"home"` during that wait comes without a `"pause"` first, and the add-on gets its screen back 1
    second later.
  - `"browse"` (Stop on the controls) and `"home"` (Home on the controls) ask for the add-on's own
    screen back, plain or at its home screen. While a stream plays, each comes after a `"pause"`, once
    a clock report says the player stands still or 700 ms after the pause at most. The add-on gets its own picture ready while the hardware picture is still up, then stops
    the stream itself (`"stop"`), so nothing black shows between the two; a stream not stopped
    within 4 seconds is stopped with `"reason": "tap"`.
- `video.stream.close` `{"id": "vs-1"}` ends the stream if still active, restores the compositor
  if showing, closes `video.sock`, and removes the socket file (safe to call on an already-stopped
  stream).
- `video.stream.state` `{"id": "vs-1", "state": "playing" | "stopped", "reason": "addon" | "tap" | "ended" | "error" | "preempted"}`
  reports transitions initiated by control ops, taps (`"tap"`), end of stream (`"ended"`),
  hardware/demux errors (`"error"`), or panel preemption (`"preempted"`). End of stream and errors
  also restore the compositor, close `video.sock`, and remove the socket file. Preemption (voice
  turns, alarms, calls, doorbells, and top-edge swipe down to exit) continues to work exactly as
  for a normal panel lease.

## From Home Assistant

The `addon_command` action (`esphome.<device>_addon_command`) calls a command:

```yaml
action: esphome.kitchen_addon_command
data:
  addon: meals
  command: step
  args: '{"to": "3"}'
response_variable: answer
```

Home Assistant passes every argument on every call, so `args` is `""` for none. The answer is
`{"text": "…"}`, which a sentence trigger can have the device say. An add-on that is not running
fails the action with `unavailable`, so a voice command says so rather than nothing happening.

A command sent this way counts as somebody asking something of the add-on, whatever sent it, a
person, a voice command or an automation: for 5 seconds after it, an add-on with the screen may bring
its page up (`screen.open`), and at night that lights the screen. An automation that runs an add-on's
command at 3 a.m. can light the screen at 3 a.m.; that is the owner's choice, made in the automation.

Each command that needs no arguments has a button, `button.<device>_addon_<id>_<command>`. A
gesture on the device reaches an add-on through an automation: `esphome.techo5_gesture` triggers it,
and it calls `addon_command`.

## Storage

The daemon writes nothing per message, and logs nothing per message or connection. The socket is on
`/run`, in RAM. An add-on's settings are written to `/data/techo5-addons/<id>/settings.json` (root's,
`0600`) only when Save changes them. Its timers, queues, holds, entity states, scenes, what its
media is doing and the voice's events are in memory only; nothing about `media.state` is logged above
Debug, and nothing about the voice or a scene at all. What it reads from Home Assistant, and its calls,
are in memory only too, and logged at Debug at most. Its images, put or fetched, its skin pack
and files, its tone filters (`sound.tone`), its room audio ring (`mic.listen`, 16 frames / ~10 KB
per listening add-on), and its registered wake words and sequence ring (`wake.detect`) are in memory
only too, never written (`state.json` is written only when the owner selects a wake word, or when an
add-on is removed or drops `wake.detect` while selected); and `seat.sock`/`video.sock` live on `/run` in RAM only, and pipes are in memory only, so hardware
video streaming writes nothing to eMMC. A fetch that fails
is said in the log at most once a minute for each add-on.

## Trying your add-on on your own unit

The fake daemon (below) runs your add-on against the device's own server code on your computer. To run
it on a device of your own before it is in the catalog, write its entry as the catalog would list it
and install it from the setup page with **Install your own add-on**
([setup.md, Your own add-ons](setup.md#your-own-add-ons)). It gets the socket and the capabilities its
entry lists, as a catalog add-on would; it never runs as root, and is updated only from the setup page.

`mkcatalog -entry` checks the entry as a device reads one, and with `-manifest` your `addon.json` against
it:

```
cd echod
go run ./cmd/mkcatalog -entry ../path/to/entry.json -manifest ../path/to/addon.json
go run ./cmd/mkcatalog -pin https://example.com/my-addon-arm=../path/to/my-addon-arm
```

`-pin` prints the `url`, `sha256` and `size` for the entry. While you work on it you can serve the entry
and the files over plain http from your own network, from the folder they are in.

## The fake daemon

```
cd echod
go run ./cmd/techo5-addon-fake -manifest ../path/to/addon.json -- ../path/to/your-addon
```

It reads `addon.json` as a device would, serves the socket with the device's own server (as yourself,
not as root), grants every capability the manifest lists, logs every request and what it would have
done, and takes from the keyboard what a device would send: `command NAME [JSON]`, `press NAME`,
`entity ID JSON`, `push ID`, `settings JSON`, `test [JSON]`, `stop` and `quit`; for stage 4, `nearmiss WORD PEAK
[CUTOFF]`, `button NAME [PRESS]`, `state FIELD VALUE`, `alarm HH:MM [DAYS]`, `locale FIELD VALUE` and
`shutdown [WHY]` send `near_miss`, `button`, `device.state`, `alarms`, `locale` and `shutdown`; `weather [TEMP|off]`
changes the fake's forecast and sends `weather`; `assistant NAME [JSON]` calls a command as the voice
assistant does, and prints what the model would be told; `calendar [TITLE|off]` changes the fake's calendar and
sends `calendar`; `talk [SECONDS]` opens a live voice turn, in which the add-on hears `-mic`'s sound, and `talk stop`
ends it; `help` lists them all. `-settings values.json`
gives it settings to start with, and `-family spot` or `dot` changes the device hello describes (a dot
refuses the screen, as a Dot does).

Scenes are checked as a device checks them, and each change is said in the log with its size in blocks
and bytes; `scene page` or `scene card` prints one as it is now. The fake has nothing more pressing to
show, so `screen.open` brings the page up at once, when it may (within 5 seconds of a command or a
tap, as on a device), and every card shows as it is set. From the keyboard, `tile` (a tap on the
add-on's tile, which brings its page up), `touch ID [page|card]`, `swipe left|right`, `back`, `shown page|card on|off` (a ring covering the page,
say; the add-on is told of its page, and nothing of its card), `change ID VALUE [page|card]` (a tap on a stepper, VALUE the number it makes it, on a toggle, on or off, or on page dots, VALUE the dot's number from 0), `dismiss` (the card swiped away), `close` (the name bar's way out; refused while the add-on holds the
screen) and `unhold` (ending a `screen.hold`, as holding both volume buttons or pressing Release the
screen on the setup page does) do what the owner would. `tile` before the add-on has set its page
brings the waiting page up, and the page is in view as soon as it is set, as on a device.

A turn look (`turn.pack`) is checked as a device checks it: every frame is decoded, and the log says
its place, how many frames and bytes it takes, and which phases are its own and which borrowed, or which
frame a device would refuse. With `-png`, it also draws each phase as a Show draws it (`-size show5` or
`show8`), beside the page's PNG as `NAME-turn-PHASE.png`, with a turn's words under the pictures; a look
laid over the page (`over`) is drawn over a home page with the turn screen it names.

A skin pack (`skin.pack`) is checked as a device checks it: each file on `skin.file`, and the whole
pack on `skin.pack` (including readability and known fonts). The log says the skin's details, or
every reason a device would refuse it. With `-png`, it also draws four screens wearing the skin beside
the `-png` path: `NAME-skin-clock.png`, `NAME-skin-dashboard.png`, `NAME-skin-settings.png` and
`NAME-skin-drawer.png`.

Somebody talking to the device: `voice listening`, `thinking`, `replying` or `idle` moves the device's
voice to that phase, `voice audio` reports that the reply's audio has reached the speaker while in
`replying` (sending `replying` with `"audio": true`), `voice heard WORDS` and `voice reply WORDS` give
the open turn its words, and `voice turn WORDS` runs a whole turn (including `replying` with `"audio":
true`). Each is told to the add-on as a device tells it, the words only to one granted
`voice.transcripts`.

`-png page.png` draws the page to `page.png` and the card to `page-card.png` (a line card as a line,
along the foot of the card's place) each time they change,
with the device's own layout code, fonts and theme, at the size `-size` names: `show5` (960 by 480),
`show8` (1280 by 800, the default) or `spot` (480 by 480, the circle's outside black; the default with
`-family spot`). Images put are drawn as the device draws them, and one by address once the fake has
fetched it (by the device's rules, from the LAN), which draws the scene again. The name bar says the
add-on's id, where a device says the name its catalog entry gives it, and the colors are the Show's
theme; built with `-tags spot`, the fake draws in the Spot's.

Media the add-on plays buffers for a second and then plays, its position moving on as a device's
does, and `media.state` is sent with the device's own timing. From the keyboard, `media playing`,
`media paused` or `media buffering`, each with a position in seconds if wanted, `media duration
SECONDS`, and an end, `media ended`, `media device`, `media replaced` or `media error`, say what it
does next.

What an `audio.play` add-on says it plays (`nowplaying.set`) is written in the log, every set as it
comes: the fake has no speaker to tell whose audio is heard. From the keyboard, `transport COMMAND`
(`play`, `pause`, `stop`, `next` or `previous`) sends the `transport` event and writes the add-on's
answer. In Go, `Client.SetNowPlaying` and `Client.ReplyTransport` are the ops.

Home Assistant is faked too. `ha ENTITY[:ATTRIBUTE] VALUE` is Home Assistant sending a value the add-on
reads, which reaches it as `ha.state` and is what `ha.get` answers. Each call the add-on makes is written
in the log as Home Assistant would get it, and `calls` lists them all. `actions off` makes the fake act as
a device whose Home Assistant does not let it perform actions, and `actions on`, the default, lets it
again. In Go, `Client.HAGet` and `Client.HACall` are the ops, and `addonapi.HAStateOf` reads a `ha.state`
event from `Events`.

Libraries (`library1`) are served from local folders with `-library use=DIR` (repeatable), leaving any
use not given as `none`. In Go, `Client.LibraryStatus`, `LibraryList`, `LibraryStat`, `LibraryOpen` and
`LibraryClose` call the JSON ops, `addonapi.DialLibraryData` connects to `files.sock` for pipelined
`ReadAt` calls, and `addonapi.LibraryStateOf` reads `library.state` events.

Room audio (`mic1`) is served on every family (including `-family dot`) with `-mic file.wav`, which
loops a mono 16-bit PCM WAV file (resampled to 16 kHz if needed) into `mic.sock` in 20 ms frames
between `mic.start` and `mic.stop`, setting the speaker-playing and voice-turn header flags from the
fake's media and voice state. Typing `state muted on` and `state muted off` exercises the mute
boundary (`mic.state` `"muted"` / `"started"`, zero frames while muted). Without `-mic`, quiet frames
flow so the lifecycle can still be tested. In Go, `Client.MicStart`, `MicStop` and `MicStatus` call
the JSON ops, `addonapi.DialMic` / `MicReader` reads `mic.sock` frames, and `addonapi.MicStateOf`
reads `mic.state` events.

Wake words (`wake1`) are served on every family (including `-family dot`) beside `mic1`. After an
add-on registers words with `wake.register`, type `select ID [1|2]` to assign one to slot 1 or 2
and send `wake.active`, or `unselect [ID|1|2]` to clear a slot (or all slots). `wake.report` is
validated against the live `mic.sock` sequence ring, selection, mute, listening voice phase, and
800 ms refractory, and logged with the resolved sample offset; one with `stop` is taken within 2 s
after the last accepted wake of the same word, once, whatever is playing. In Go, `Client.WakeRegister`,
`WakeUnregister`, `WakeStatus` and `WakeReport` call the JSON ops, and `addonapi.WakeActiveOf` reads
`wake.active` events.

In Go, `Client.StartMedia` answers the media's id, `Client.MediaStatus` asks `media.status`, and
`Client.WatchMedia` has `media.state` events arrive decoded on a channel of their own instead of on
`Events`. `Client.SetScene`, `SetCardForm` (the card in a form: `addonapi.FormLine`), `PatchScene`, `OpenScreen`, `HoldScreen`, `ReleaseScreen`, `CloseScreen`, `ClearCard`, `PutImage` and `DropImage` are the screen's
ops, `Client.WatchScreen` has its events arrive decoded on a channel of their own, and `Column`, `Row`,
`Card`, `List`, `Text`, `Title`, `Button`, `Chip`, `Stepper`, `Toggle`, `Dots`, `Progress`, `Countdown`, `Image`, `ImageNamed`,
`ImageData`, `Divider` and `Spacer` build blocks; a `change` event's `Number` (a stepper's or page dots') and `Bool` read its value. `SetScene` and `SetCardForm` check a scene as the device does before sending it.
`Client.WatchVoice` has `voice` events arrive decoded on a channel of their own, and `Client.VoiceStatus`
asks `voice.status`. `Client.PutSkinFile`, `SetSkinPack` and `ClearSkin` send and clear an add-on's
skin pack (`skin1`). `Client.FaceStatus` asks `face.status` (`face1`), and `face shown|preempted|night|off|unchosen`
in `techo5-addon-fake` sends `face.state` and draws `NAME-face.png` with `-png`. `Client.RadioList`,
`RadioPlay`, `RadioStop` and `RadioStatus` drive the built-in radio (`radio1`), and `radio list|play NAME|stop|pause|resume|title TEXT|artist TEXT`
in `techo5-addon-fake` exercises `radio.state` against a small fake station list. `audio hold|release` in `techo5-addon-fake` sends `audio.state` for an `audio.play` stream the add-on has open, `audio delay MS` changes its `delay_ms`, and `-audio-delay MS` (default 100, 0 leaves it out) is its `delay_ms`. `Client.SetTone` and `ClearTone` set and clear peaking filters (`sound1`), which
`techo5-addon-fake` checks and logs on every family including `dot`. `Client.PutTurnFrame`,
`SetTurnPack` and `ClearTurnPack` send and clear a turn look (`turn1`); `Client.PanelTake` and
`PanelRelease` take and give back the panel, and `Client.WatchPanel` has its events arrive decoded on
a channel of their own (`panel1`); `Client.DeviceStatus` and `AlarmsList` ask `device.status` and
`alarms.list` (`device1`); `Client.LibraryForget` asks `library.forget`; and `Canvas` and
`CanvasSlot` build a `canvas` (`look1`); set a slot's `Press` for a picture that takes a tap (`look2`).
