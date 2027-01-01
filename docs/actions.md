# Home Assistant actions

TECHO5 exposes a handful of [ESPHome actions](https://esphome.io/components/api.html#actions) once
a device connects. In Home Assistant they show up under the `esphome` domain, named
`esphome.<node>_<action>` — a device named `office` exposes `esphome.office_alarm_set`, and so on.
The `<node>` prefix throughout this page is whatever name you gave the device when it was added;
substitute your own. Call any of them from **Developer Tools → Actions**, a script, or an
automation.

> **Good to know**
>
> Home Assistant registers every argument of an action as required, and refuses a call that leaves
> one out — or that sends one the action doesn't have. Where you have no opinion on an argument,
> send the value that means "no opinion" (`0` for a number, an empty string for text) rather than
> omitting it. Adding an argument to an existing action therefore breaks every automation already
> calling it, which is why a new one arrives as a new action instead.
>
> That goes for the arguments marked *Can be empty* below as well: the action does without a value
> for them, but they still have to be in the call, as `""` (or `0` for a number). Home Assistant
> answers a call without one with `required key not provided`.

## Connect the device to Home Assistant

In YAML, refer to this action as `esphome.<node>_home_assistant`.

Stores the URL and a long-lived access token the device uses to call Home Assistant's REST API
directly, separately from the ESPHome connection Home Assistant uses to talk to it. This is what
lets the device fetch things on its own — a weather forecast, a camera snapshot, a media library
listing — rather than only reporting sensors and taking commands. It's normally set once, by
whatever paired the device, and isn't something you call from an automation afterwards.

The easier way to give the device this access is **Connect to Home Assistant** on its setup page
(**Network** tab, **Home Assistant access**). It opens Home Assistant's own sign-in page, the same one
the mobile apps use; once you sign in and approve, the device gets its own token. That token is
listed in the profile of the user who signed in, under **Security, Refresh tokens**, by the device's
address, and removing it there disconnects the device. Sign in as a user made for the devices,
without administrator rights, rather than your own. The device renews that access by itself, and
**Disconnect** on the same page takes it back. Calling this action instead replaces a sign-in.

> **Good to know**
>
> Several other actions depend on this being set first: `home_show_camera` and
> `home_show_camera_sound`, `home_weather`, `home_cameras`' automatic camera list (All, when called
> with `cameras` empty), `home_slideshow`, Home Assistant's Radio Browser lists on the Radio page, and the
> player's star. They all fetch in the background, so the action itself succeeds either way. Without
> the token they show or offer nothing, and the camera actions open the view with
> `hass: no access configured` on it in place of the picture. The radio lists are the exception: the
> device then asks radio-browser.info itself, when its place is set on the setup page.
>
> The URL must be an address the device can reach on your network. The device calls it directly
> rather than through Home Assistant's own connection to the device, so an address that only works
> from outside your home, such as a Nabu Casa URL, does not work. An `https://` name that your local
> DNS points at Home Assistant or a reverse proxy on the LAN works, as long as its certificate is
> valid for that name. Its IP address works everywhere. A `.local` name like `homeassistant.local` works on a Show, a
> Spot and the Skylight Calendar, which look it up themselves, but not on the Dot or the Echo 2nd gen,
> and on a panel only where Android looks `.local` names up.

### url (Required)

*string*

Home Assistant's base URL, reachable from the device.

### token (Required)

*string*

A long-lived access token, created from your Home Assistant user profile (open your profile, bottom
left, then **Security**, and create one under **Long-lived access tokens**).

```yaml
action: esphome.office_home_assistant
data:
  url: "http://192.168.1.10:8123"
  token: !secret techo5_office_token
```

## Disconnect the device from Home Assistant for good

In YAML, refer to this action as `esphome.<node>_leave_home_assistant`.

For a device you're giving to someone else. The device forgets the URL and token set with
`home_assistant`, and realtime voice's key and Home Assistant token, replaces the encryption key Home
Assistant connects with by a new random one, and restarts. Your Home Assistant can't connect to it again, and the device no longer calls your Home
Assistant. It also makes a new Sendspin identity and pairing token, so your Music Assistant can't pair
with it again and the next Music Assistant it meets sees a new player; delete the old one from yours.
(Updating to v1.6.49, dot-v1.0.76 or spot-v1.4.49 or later makes a new player too, once: see
[Music](setup.md#5-music).)
Alarms, radio stations, Wi-Fi and its other settings stay.

On an Echo 4th gen, it also turns off the Zigbee and Thread radio, and forgets the extra address you allowed
to use it.

A device that was given access to your Home Assistant with an administrator's token deletes its own
ESPHome entry there first. Otherwise, delete the device from **Settings → Devices & services → ESPHome**
in your Home Assistant afterward.
The new key isn't shown anywhere. To add the device to another Home Assistant later, open its setup
page, go to **Network**, and choose **Let a Home Assistant add this device**: for 15 minutes the
device has no key, and the Home Assistant that adds it sets one. Home Assistant sends that key over
your network unencrypted, as it does for ESPHome devices, so open the window only on a network you
trust. Adding a device with nothing typed needs a recent Home Assistant (tested with 2026.9).

### confirm (Required)

*string*

Must be `leave`. Anything else changes nothing, so a stray tap in the action list is harmless.

```yaml
action: esphome.office_leave_home_assistant
data:
  confirm: leave
```

## Reset the device for someone else

In YAML, refer to this action as `esphome.<node>_reset_for_someone_else`.

For a device you're giving to someone else, who will set it up from the start. The device forgets its
Wi-Fi networks, name, room, Home Assistant's encryption key and its access to Home Assistant, puts
every setting back to how a new install has it (alarms, timers and the phone book go too), deletes the
old home's files, and restarts into first run. [setup.md](setup.md#giving-a-device-to-someone-else)
lists everything it clears. It leaves your network at once, and it cannot be undone. A Dot or an
Echo 2nd gen is given its new network over Bluetooth with Improv afterward.

A device that was given access to your Home Assistant with an administrator's token deletes its own
ESPHome entry there first. Otherwise, delete the device from **Settings → Devices & services → ESPHome**
in your Home Assistant afterward.
With no key, the next Home Assistant can add it with nothing typed.

### confirm (Required)

*string*

Must be `reset`. Anything else changes nothing.

```yaml
action: esphome.office_reset_for_someone_else
data:
  confirm: reset
```

## Set the network address

In YAML, refer to this action as `esphome.<node>_network_address`.

Sets how the device gets its address on Wi-Fi: from the router (DHCP), or fixed. It is the
**Network → Network address** setting of the setup page, explained in
[Setting it up](setup.md#9-a-fixed-address). The device answers first and changes its address two
seconds later.

A new fixed address is tried before it is kept: if another device answers for it, or the gateway does
not answer from it, the device keeps the setting it had, and the setup page (and the device's log) says
why. Calling it with the setting already in use, and in place, changes nothing; called while the device
uses DHCP in its place, it tries the address again. Home Assistant follows the device to its new
address by itself, about two minutes after the change. The device's IP address sensor shows the address
in use. The action is on the Echo Show and the Echo Spot, not on the Echo Dot.

Whoever can use the device's ESPHome API can call it, and so can set the gateway and the DNS servers the
device uses, and with them where its traffic and its name lookups go: keep the API key to the Home
Assistant you trust.

### address (Required)

*string*

The address, like `192.168.1.50`, or with its prefix, like `192.168.1.50/24` (`/24` when left out).
Empty switches back to DHCP, and the other two are then ignored.

### gateway (Required)

*string*

The router, like `192.168.1.1`. It must be in the address's network. Empty when `address` is empty.

### dns (Required)

*string*

Up to three DNS servers, separated by commas. Empty uses the gateway, and is ignored when `address`
is empty. All three empty switches the device to DHCP.

```yaml
action: esphome.office_network_address
data:
  address: 192.168.1.50/24
  gateway: 192.168.1.1
  dns: ""
```

Back to DHCP:

```yaml
action: esphome.office_network_address
data:
  address: ""
  gateway: ""
  dns: ""
```

## Set an alarm

In YAML, refer to this action as `esphome.<node>_alarm_set`.

Sets an alarm on the device, or turns back on the one that already rings at that time, on those
days, with that label. Alarms set this way ring from the device's own clock, even while Home
Assistant is down.

### time (Required)

*string*

A time of day: `7:30`, `07:30`, `19:30:00`, `7:30 pm`, `7:30pm`, `3 pm`, or `3pm`.

### days (Can be empty)

*string*

Which days it repeats on. One of `once` (the default — rings once and turns itself off), `daily`
(or `every day`, `everyday`), `weekdays`, `weekends`, or a comma- or space-separated list of days,
matched by prefix: `mon,wed,fri`, `tue thu`. The English two-letter names work too: `Mo,We,Fr`.
Numbers and ranges (`mon-fri`) are not days. For a one-off on a particular day, give the day instead:
`today`, `tomorrow`, or a date written `2026-09-29`. A day whose time has already gone by is refused.

### label (Can be empty)

*string*

Free text shown on the device's screen and in Home Assistant's next-alarm sensor. When the alarm
rings, the device also has Home Assistant say it out loud once (this needs **Allow the device to
perform Home Assistant actions**; without it the alarm just rings).

```yaml
action: esphome.office_alarm_set
data:
  time: "7:30 am"
  days: weekdays
  label: Wake up
```

## Set a silent alarm

In YAML, refer to this action as `esphome.<node>_alarm_set_silent`.

The same as `alarm_set`, with the same `time`, `days` and `label`, for an alarm that makes no sound
and shows no ring: it only fires the `silent` [alarm event](#alarm-events), for an automation to wake
the house its own way (the radio, the blinds, a light). Setting the same alarm again with
`alarm_set` makes it ring again.

```yaml
action: esphome.office_alarm_set_silent
data:
  time: "6:45 am"
  days: weekdays
  label: Bedroom
```

## Set a light-only alarm

In YAML, refer to this action as `esphome.<node>_alarm_set_light_only`.

The same as `alarm_set`, with the same `time`, `days` and `label`, for a wake light and nothing
else: the light comes up before it as for any alarm with **Wake with light** (the device's default,
or 30 minutes where that is off), and at its time there is no sound and nothing to dismiss. The night
ends instead, as the **Night mode** switch turned off does, so the screen is back as by day until the
night hours next start. The light, and **Wake light brightness** with it, stays at full for 30
minutes after the alarm's time, then goes off; **Stop alarm or timer**, the stop word, the action
button or a tap on the light's page turns it off sooner. On a Dot there is no screen: the light ring
comes up, holds for 30 minutes, and that is all. It fires the `light_only`
[alarm event](#alarm-events). Setting the same alarm again with `alarm_set` makes it ring again.
**Light only** in an alarm's editor on the device, and on the setup page, does the same.

```yaml
action: esphome.office_alarm_set_light_only
data:
  time: "6:30 am"
  days: weekdays
```

## Wake with music

In YAML, refer to this action as `esphome.<node>_alarm_wake_with`.

Sets what an alarm wakes with: its alarm sound, a radio station, or a Music Assistant favorite. The
music plays on the device's own speaker in place of the alarm sound, and the alarm otherwise rings as
any other; if the music isn't heard within 8 seconds, the alarm sound rings instead. See **Wake with**
in [docs/setup.md](setup.md). The same choice is **Wake with** in an alarm's editor on the device and
on the setup page. Fails if no alarm has that id, if the station or favorite isn't found, or if the
alarm is light only or silent.

### id (Required)

*string*

An alarm's `id` from `alarms_list`.

### wake_with (Required)

*string*

`alarm_sound`, `radio: <station>` with a station as the radio page lists it, or
`music_assistant: <favorite>` with one of Music Assistant's favorite playlists, albums or radio
stations (a Music Assistant URI like `library://playlist/12` works too). `alarms_list` says what each
alarm wakes with in the same words.

```yaml
action: esphome.office_alarm_wake_with
data:
  id: "{{ listing.alarms[0].id }}"
  wake_with: "music_assistant: Morning Mix"
```

## Alarm events

Each step of an alarm fires `esphome.techo5_alarm` on Home Assistant's bus, with:

| Field | |
|---|---|
| `event` | `ringing`, `silent` (a silent alarm went off), `light_only` (a light-only alarm's time came and the night ended), `snoozed`, or `stopped` (by a press, by voice, from Home Assistant, or after ringing its course) |
| `id` | The alarm's id, the same for an alarm and its snoozes |
| `label` | The alarm's label |
| `due` | When it was due, like `2026-10-01T06:45:00-06:00` |
| `device` | The device's name |
| `wake_with` | What it wakes with, on `ringing`, `snoozed` and `stopped`: `alarm_sound`, `radio: <station>` or `music_assistant: <favorite>`, as chosen (also when the music didn't start and the alarm sound rang) |

A snoozed alarm fires `ringing` again when it comes back. Reminders fire nothing here. The device
needs **Allow the device to perform Home Assistant actions** turned on in its ESPHome integration
options for events to arrive.

```yaml
triggers:
  - trigger: event
    event_type: esphome.techo5_alarm
    event_data:
      event: silent
      label: Bedroom
actions:
  - action: script.good_morning
```

## Follow the wake light

Two sensors show the wake light (Wake with light) as it is now, on every device:
`sensor.kitchen_echo_wake_light_brightness`, from 0 to 100 percent, and
`sensor.kitchen_echo_wake_light_color`, the light's color at full strength like `#ff9b1a`, empty while
it is off. They change at most every 5 seconds while the light comes up, and at once when it comes on
or goes off. To bring a room light up with it:

```yaml
triggers:
  - trigger: state
    entity_id: sensor.kitchen_echo_wake_light_brightness
conditions:
  - condition: numeric_state
    entity_id: sensor.kitchen_echo_wake_light_brightness
    above: 0
actions:
  - action: light.turn_on
    target:
      entity_id: light.bedroom
    data: >-
      {% set c = states('sensor.kitchen_echo_wake_light_color') | trim %}
      {% set data = dict(brightness_pct=states('sensor.kitchen_echo_wake_light_brightness') | int) %}
      {% if c | regex_match('^#[0-9a-fA-F]{6}$') %}
        {% set data = dict(data, rgb_color=[c[1:3] | int(base=16), c[3:5] | int(base=16), c[5:7] | int(base=16)]) %}
      {% endif %}
      {{ data }}
```

**Replace `kitchen_echo` with your device's own prefix, and `light.bedroom` with your light.**

## Voice request events

Each finished voice request (a turn: wake, listen, answer) fires `esphome.techo5_voice` on Home
Assistant's bus, with:

| Field | |
|---|---|
| `ended` | `answered`, `no_speech` (nothing said, or only what speech-to-text writes for noise), `canceled` (stopped, interrupted, cut off by another sound, or answered by another device), or `error` |
| `reason` | Only when `ended` is `canceled`: `stopped` (the button, the stop word or Home Assistant ended it), `interrupted` (the wake word again, once it was thinking or answering), `cut_off` (another sound took the speaker from the reply), `answered_elsewhere` (another device heard the wake word first, which is the nearest device feature working), or `wake_rejected` (Home Assistant's check of the wake word, with Next-generation voice and a verifier, said it wasn't the word, and the device ended the turn quietly) |
| `error` | Only when `ended` is `error`: Home Assistant's error code, like `stt-stream-failed`, or `timeout` when the pipeline took longer than the slot allows |
| `trigger` | What opened it: `wake_word`, `button`, `follow_up` (listening again after a reply), or `home_assistant` (an announcement that asked for an answer) |
| `wake_word` | The slot's wake word. It picked the pipeline, so it is there for a button or follow-up too |
| `wake_score` | Only on a turn a wake word opened: the highest score the word reached on the device, as `Last wake score` shows it (for a wake Home Assistant confirmed, the device's score under the threshold). Logged beside `heard`, it shows how close mistaken wakes come to the threshold |
| `wake_clarity` | Only when **Nearest device answers** is on and measured it: how far the wake word stood out from the room on this device, in dB with one decimal, before **Nearest device offset** is added. It is the reading the devices compare to pick who answers, so set beside the other devices' events it shows how far apart they hear the same word, for tuning the offset or **Confirm below nearest-device score**. Left out with Nearest device off (nothing is measured then), for a wake answered at once with no other device to ask, and for a button, a follow-up or Home Assistant opening the turn |
| `slot` | The wake word slot, `1` or `2` |
| `heard` | What speech-to-text heard, up to 1000 characters. Left out while the device's **Send voice text** is off |
| `reply` | The reply's text, up to 1000 characters. Left out while **Send voice text** is off |
| `listen_ms`, `think_ms`, `reply_ms` | How long each phase took, in milliseconds. A phase the turn never reached is left out |
| `audio_seconds` | Seconds of recording kept for this turn, when one was |
| `id` | The turn's id |
| `version` | `1`; bumped if a field changes meaning |
| `device` | The device's name |

All values are text, as with every ESPHome event. No audio is sent. The device needs **Allow the
device to perform Home Assistant actions** turned on, as for alarm events.

```yaml
triggers:
  - trigger: event
    event_type: esphome.techo5_voice
    event_data:
      ended: error
actions:
  - action: persistent_notification.create
    data:
      title: "Voice request failed on {{ trigger.event.data.device }}"
      message: >-
        Heard "{{ trigger.event.data.heard | default('') }}",
        error {{ trigger.event.data.error }}.
```

Events do not show in the logbook by themselves. To keep a line there for each request, add an
automation that triggers on `esphome.techo5_voice` with no `event_data` and runs `logbook.log` with
`name: "{{ trigger.event.data.device }}"` and `message: "heard {{ trigger.event.data.heard | default('nothing') }}, {{ trigger.event.data.ended }}"`.

Beside it, each request also fires `esphome.echolocal_turn`, the same request as EchoLocal reported
it, for EchoLocal's Home Assistant integration. Home Assistant's recorder keeps both events in its
database. If you don't use EchoLocal's integration, leave that one out in `configuration.yaml`:

```yaml
recorder:
  exclude:
    event_types:
      - esphome.echolocal_turn
```

## Command word events

Each time a command word acts (the [volume down word](setup.md#the-volume-down-word), or the [volume
up or next song word](setup.md#the-volume-up-and-next-song-words)), it fires `esphome.techo5_command`
on Home Assistant's bus, with:

| Field | |
|---|---|
| `command` | What the word did: `volume_down`, `volume_up` or `next` |
| `word` | The id of the model that heard it, as on the setup page |
| `score` | How sure the model was when it acted, `0.50` to `1.00` |
| `volume` | The volume step it went to, `0` to `30` (`volume_down` and `volume_up` only) |
| `asked` | `next` only: `true` when the device passed the skip to the sender's controls (Music Assistant, or a phone over AirPlay or Bluetooth), `false` when there was nobody to ask. `true` doesn't promise a skip: a radio stream Music Assistant can't skip, or an AirPlay sender that gave the device no remote control, won't take it |
| `device` | The device's name |

The volume words have acted already: the event says so, for an automation or a dashboard to follow.
All values are text, and the device needs **Allow the device to perform Home Assistant actions** turned
on, as for alarm events.

A `next` with `asked: false` is the one to act on: nobody was asked, so for music Home Assistant plays
on the device a track at a time, skip on it. `asked: false` also comes for the device's own radio
stations and for senders it can't ask, such as Spotify Connect, so the automation checks that its queue
is what's playing first:

```yaml
triggers:
  - trigger: event
    event_type: esphome.techo5_command
    event_data:
      command: next
      asked: "false"
      device: Kitchen
conditions:
  - condition: state
    entity_id: media_player.kitchen_queue
    state: playing
actions:
  - action: media_player.media_next_track
    target:
      entity_id: media_player.kitchen_queue
```

**Replace `Kitchen` with your device's name, and `media_player.kitchen_queue` with the media player
that plays the queue.**

## Show words on the clock display

In YAML, refer to this action as `esphome.<node>_display_text`. It's on the Echo Dot 5th gen with clock only.

Puts your text on the display in place of the time. Short text stays still, and longer text scrolls. A ringing timer
or alarm brings the time back until it stops.

### text (Required)

*string*

What to show, up to 120 characters. Empty text brings the time back.

### seconds (Required)

*int*

How long to show it. `0` keeps it there until you clear it.

```yaml
action: esphome.kitchen_echo_display_text
data:
  text: Dinner is ready
  seconds: 30
```

To bring the time back early:

```yaml
action: esphome.kitchen_echo_display_clear
```

## Show an effect on the ring during a request

In YAML, refer to this action as `esphome.<node>_voice_effect`.

Puts an effect on the ring for the step the running voice request is in, for an automation to show
what the request is waiting on: a slower speech-to-text taking over, a long answer. Nothing is saved:
the next step, and the next request, show their own effects as ever. With no request running it does
nothing.

### effect (Required)

*string*

An effect the ring has, as the effect lists in Home Assistant name them, or `None` to turn the ring
off for the step, or `Default` to put back the step's own effect. Any other name is refused.

```yaml
action: esphome.kitchen_echo_voice_effect
data:
  effect: Ice Comet
```

## Set a reminder

In YAML, refer to this action as `esphome.<node>_reminder_set`.

Sets a reminder: at its time the device chimes, says the label out loud once, and leaves it on the
screen until somebody taps it or presses **Stop alarm or timer**. It can go off on other devices in the
house as well, and stopping it on any one of them stops it on all of them. Reminders sound during
quiet hours, like alarms. A Dot has no screen, so there it is the chime and the words, and nothing is
left to dismiss afterwards. Answers with the new reminder's `id` if called with a `response_variable`.

> **Good to know**
>
> The device can't turn words into speech itself, so it asks Home Assistant to say the label, in the
> voice your assistant already uses. That needs **Allow the device to perform Home Assistant
> actions** turned on for each device (see [getting started](getting-started.md)). Without it, or
> with Home Assistant down, a reminder still chimes and shows its label; it just isn't spoken.
>
> Going off on other devices uses the same device-to-device link as announcements, so every device
> needs the same **house word** set on its setup page. A device that hasn't been updated yet shows
> the reminder as an announcement instead.

### time (Required)

*string*

A time of day, in the same formats as `alarm_set`'s `time`, or a time from now: `in 20 minutes`,
`1 hour and 30 minutes`, `1h30m`. A time from now is rounded up to the next whole minute and
happens once. It must be less than a day away: for tomorrow at the same time or later, give a time
of day instead.

### days (Can be empty)

*string*

Same as `alarm_set`'s `days`. Leave it empty, or use `once`, for a time from now. For a one-off on a particular day, give the day instead: `today`, `tomorrow`, or a date written
`2026-09-29`. A day whose time has already gone by is refused.

### label (Required)

*string*

What to say, such as `Take the medication`. A reminder with nothing to say is refused.

### ring_on (Can be empty)

*string*

Other devices it goes off on too, by the names they have in TECHO5, comma-separated
(`Kitchen, Office`), or `everywhere` for every device in the house. Left blank, it goes off only on
this device. It always goes off on this device as well.

```yaml
action: esphome.office_reminder_set
data:
  time: "in 20 minutes"
  label: Take the pasta off
  ring_on: Kitchen
response_variable: set
```

## Stop a ring and set reminders by voice

Home Assistant keeps no alarms or reminders of its own, so "stop the alarm" or "remind me to..." said
to a TECHO5 device reaches Home Assistant with nothing there to act on, and it answers "OK" having
done nothing. Three automations hand those sentences back to the device that heard them. Each is also an importable
blueprint: [Stop alarm or timer](../blueprints/automation/techo5/stop_alarm_by_voice.yaml),
[Snooze an alarm](../blueprints/automation/techo5/snooze_alarm_by_voice.yaml) and
[Set a reminder](../blueprints/automation/techo5/set_reminder_by_voice.yaml) (all of them are in
[blueprints](../blueprints/README.md)). [Timers by voice](../blueprints/automation/techo5/timers_by_voice.yaml)
answers everything the first one does and replaces it. Use a blueprint or a copy from here, not both, or
both will answer. To paste one, add it in Settings > Automations & scenes > Create automation > Edit in YAML.

The device stops a ring by itself as well, without these: while an alarm or timer rings, the wake
word silences it, and a sentence that only asks to stop ("stop", "stop the alarm", "turn it off")
ends it. A sentence that asks to snooze ("snooze", "snooze for ten minutes", "snooze the alarm
another 5 minutes") snoozes it, for that long or for the device's snooze length, from 1 to 30
minutes; a ringing timer cannot be put off, so it stops. A stop said after a wake word that was said
at the ring is answered by the ring ending, with nothing spoken, even when the stop word ended it
first: Home Assistant's answer to that request isn't played. The automations are what make Home
Assistant answer "Stopped." or "Snoozed until 7:42 AM." rather than not understanding, for a ring that
starts while a request is open and for a snooze.

"Stop the timer" is also Home Assistant's own sentence for canceling a timer, and an automation that
catches a sentence takes it from Home Assistant. So with nothing ringing, the first automation cancels
the soonest timer itself: one of the device's own with `timer_cancel`, leaving out silent ones, or one
of Home Assistant's by handing "cancel the timer" to Home Assistant. A ring that ended in the last 15
seconds, to the wake word or to the device hearing "stop", still answers "Stopped." An automation made
from an earlier copy of this one, or of the [Stop alarm or timer](../blueprints/automation/techo5/stop_alarm_by_voice.yaml)
blueprint, answered "Stopped." with nothing ringing and left the timer running: replace it with this,
or re-import the blueprint.

```yaml
alias: TECHO5 - stop alarm or timer by voice
triggers:
  - trigger: conversation
    command:
      - "stop [the] (alarm|timer)"
      - "turn off [the] (alarm|timer)"
      - "stop [the] ringing"
conditions:
  - "{{ device_entities(trigger.device_id) | select('search', 'stop_alarm') | list | count > 0 }}"
actions:
  - variables:
      node: "{{ device_attr(trigger.device_id, 'name') | slugify }}"
      stop: "{{ device_entities(trigger.device_id) | select('search', 'stop_alarm') | first }}"
      # The device's Sounding sensor, on for any ring, rather than its Alarm sounding or Timer sounding.
      # Home Assistant adds _2 to an entity id already taken, so a suffix is allowed (#735).
      sounding: >-
        {{ device_entities(trigger.device_id) | select('match', 'binary_sensor\.')
           | select('search', '_sounding(_\d+)?$') | reject('search', '_(alarm|timer)_sounding(_\d+)?$')
           | first | default('') }}
      # A Sounding sensor renamed past finding leaves the ring unknown: it is pressed and answered as
      # every ring was before #735, rather than taken for nothing ringing and a running timer canceled.
      unknown: "{{ sounding == '' }}"
      ringing: "{{ sounding != '' and is_state(sounding, 'on') }}"
      # The wake word, or the device itself on hearing "stop the timer", often ends the ring before this
      # runs (#735): a ring that ended in the last 15 seconds is the one being stopped.
      just_rang: >-
        {{ sounding != '' and is_state(sounding, 'off')
           and states[sounding].last_changed > now() - timedelta(seconds=15) }}
      timer: "{{ 'timer' in trigger.sentence | lower }}"
  - choose:
      - conditions: "{{ ringing or just_rang or unknown }}"
        sequence:
          - if: "{{ ringing or unknown }}"
            then:
              - action: button.press
                target:
                  entity_id: "{{ stop }}"
          - set_conversation_response: "Stopped."
      # Nothing ringing: "stop the timer" is also Home Assistant's own sentence for canceling one, which
      # this automation's trigger takes from it, so the cancel is done here rather than lost (#735).
      - conditions: "{{ timer }}"
        sequence:
          - action: "esphome.{{ node }}_alarms_list"
            response_variable: listed
          - variables:
              # A silent timer is an automation's countdown, which that automation cancels itself (#723).
              soonest: >-
                {{ listed.timers | default([]) | rejectattr('silent') | sort(attribute='left_seconds')
                   | first | default(none) }}
          - choose:
              # A timer ringing that the Sounding sensor had not shown yet is stopped, not one still to ring
              # canceled in its place (#736).
              - conditions: "{{ listed.ringing | default(none) is not none }}"
                sequence:
                  - action: button.press
                    target:
                      entity_id: "{{ stop }}"
                  - set_conversation_response: "Stopped."
              - conditions: "{{ soonest is none }}"
                sequence:
                  - set_conversation_response: "There's no timer to stop."
              - conditions: "{{ soonest.local }}"
                sequence:
                  - action: "esphome.{{ node }}_timer_cancel"
                    data:
                      id: "{{ soonest.id }}"
                  - set_conversation_response: "Timer canceled."
            # One of Home Assistant's, set through Assist: its own intent cancels it, reached with a
            # sentence this automation doesn't catch. It isn't told which device asked, so with several
            # running it may ask which one: its answer is passed on rather than "Stopped."
            default:
              - action: conversation.process
                data:
                  text: "cancel the timer"
                  agent_id: conversation.home_assistant
                  language: en
                response_variable: canceled
              - set_conversation_response: >-
                  {{ canceled.response.speech.plain.speech | default('Timer canceled.') }}
    # "Stop the alarm" with nothing ringing has nothing to stop: saying "Stopped." would claim otherwise.
    default:
      - set_conversation_response: "Nothing is ringing."
mode: queued
```

```yaml
alias: TECHO5 - snooze an alarm by voice
triggers:
  - trigger: conversation
    command:
      - "snooze [the] [alarm|it]"
      - "snooze {rest}"
conditions:
  - "{{ device_entities(trigger.device_id) | select('search', 'stop_alarm') | list | count > 0 }}"
actions:
  - action: esphome.{{ device_attr(trigger.device_id, 'name') | slugify }}_alarm_snooze_for
    data:
      sentence: "{{ trigger.sentence }}"
    response_variable: snooze
    continue_on_error: true
  - if:
      - condition: template
        value_template: "{{ snooze is defined and snooze.snoozed | default(false) }}"
    then:
      - set_conversation_response: "Snoozed until {{ snooze.until }}."
    else:
      - set_conversation_response: "{{ 'Stopped.' if snooze is defined and snooze.stopped | default(false) else 'Nothing is ringing.' }}"
mode: queued
```

```yaml
alias: TECHO5 - set a reminder by voice
description: 'Home Assistant has no reminders of its own, so it hands "remind me..." to the TECHO5 device that heard it. The sentence is taken apart here: a time however it is written, or a length of time, days and weekly/daily, and the words.'
triggers:
- trigger: conversation
  command:
  - remind me {rest}
  - set [a|an] [new] [weekly|daily|recurring] reminder {rest}
  - (create|add|make) [a|an] [new] [weekly|daily|recurring] reminder {rest}
conditions:
- condition: template
  value_template: '{{ device_entities(trigger.device_id) | select(''search'', ''stop_alarm'') | list | count > 0 }}'
actions:
- variables:
    p: |2-

      {%- set raw = (trigger.slots.rest | default('')) | replace('A.M.','am') | replace('a.m.','am') | replace('P.M.','pm') | replace('p.m.','pm') | replace('A.M','am') | replace('a.m','am') | replace('P.M','pm') | replace('p.m','pm') | replace('AM','am') | replace('PM','pm') -%}
      {%- set raw = raw | regex_replace('(?i)([0-9]) ?([ap]) m(?=[^a-z]|$)', '\\1 \\2m') | regex_replace('(?i)(^|[^0-9:.])([0-9]{1,2})([0-9]{2}) ?(am|pm)(?=[^a-z]|$)', '\\1\\2:\\3 \\4') | regex_replace('(?i)(^|[ ])(at|for|by) ([0-9]{1,2})([0-9]{2})(?=[^0-9a-z:]|$)', '\\1\\2 \\3:\\4') -%}
      {%- set whole = (trigger.sentence ~ ' ' ~ raw) | lower -%}
      {%- set clock = (raw | regex_findall('(?i)(?:^|[^0-9])([0-9]{1,2}(?:[.:-][0-9]{2})? ?(?:am|pm)|[0-9]{1,2}[.:-][0-9]{2}|noon|midnight)(?=[^0-9a-z]|$)') | first) if raw | regex_search('(?i)(?:^|[^0-9])([0-9]{1,2}(?:[.:-][0-9]{2})? ?(?:am|pm)|[0-9]{1,2}[.:-][0-9]{2}|noon|midnight)(?=[^0-9a-z]|$)') else '' -%}
      {%- set span = (raw | regex_findall('(?i)(?:^|[^a-z0-9])((?:[0-9]+|an?|one|two|three|four|five|ten|fifteen|twenty|thirty|half an?) ?(?:seconds?|secs?|minutes?|mins?|hours?|hrs?))(?=[^a-z]|$)') | first) if raw | regex_search('(?i)(?:^|[^a-z0-9])((?:[0-9]+|an?|one|two|three|four|five|ten|fifteen|twenty|thirty|half an?) ?(?:seconds?|secs?|minutes?|mins?|hours?|hrs?))(?=[^a-z]|$)') else '' -%}
      {%- set ns = namespace(days=[]) -%}
      {%- for d in ['monday','tuesday','wednesday','thursday','friday','saturday','sunday'] if d in whole -%}{%- set ns.days = ns.days + [d] -%}{%- endfor -%}
      {%- set repeat = 'weekly' in whole or 'every ' in whole or 'each ' in whole -%}
      {%- set days = 'daily' if ('daily' in whole or 'every day' in whole or 'each day' in whole) else ('weekdays' if 'weekday' in whole else ('weekends' if 'weekend' in whole else (ns.days | join(',') if ns.days and repeat else ''))) -%}
      {%- set when = (clock | replace('.', ':') | replace('-', ':')) if clock else ('in ' ~ span if span else '') -%}
      {%- set cut = raw -%}
      {%- if clock -%}{%- set cut = cut | replace(clock, ' ') -%}{%- endif -%}
      {%- if span -%}{%- set cut = cut | replace(span, ' ') -%}{%- endif -%}
      {%- set label = cut
        | regex_replace('(?i)(^|[ ,])(?:on |every |each )?(?:mondays?|tuesdays?|wednesdays?|thursdays?|fridays?|saturdays?|sundays?|weekdays?|weekends?|day)(?=[ ,.!?]|$)', ' ')
        | regex_replace('(?i)(^|[ ,])(?:weekly|daily|every week|each week)(?=[ ,.!?]|$)', ' ')
        | regex_replace('(?i)(^|[ ])(?:at|for|in|after|by|on)(?=[ ]*([.,!?]|$))', ' ')
        | regex_replace('(?i)(^|[ ])(?:at|for|in|after|by|on) (?=(at|for|in|after|by|on|to) )', ' ')
        | regex_replace('[ ]+', ' ') | trim
        | regex_replace('^[.,!?;: ]+', '') | regex_replace('[.,!?;: ]+$', '')
        | regex_replace('(?i)^(?:(?:at|for|in|by|on) )+', '')
        | regex_replace('(?i)^(?:to|that|for|about|of) ', '') | trim -%}
      {%- set label = label | regex_replace('(?i) (?:at|for|in|by|on)$', '') | trim -%}
      {{ {'when': when, 'days': days, 'label': label, 'oneoff': (ns.days | count > 0 and not repeat)} }}
- choose:
  - conditions:
    - condition: template
      value_template: '{{ p.oneoff }}'
    sequence:
    - set_conversation_response: I can't set a one-time reminder for a particular day yet. Say weekly, or every Tuesday, to repeat it, or give just a time for the next time it comes round.
  - conditions:
    - condition: template
      value_template: '{{ p.when == '''' }}'
    sequence:
    - set_conversation_response: What time should I remind you? Try at 7:30 PM, or in 20 minutes.
  - conditions:
    - condition: template
      value_template: '{{ p.label == '''' }}'
    sequence:
    - set_conversation_response: What should I remind you about?
  default:
  - action: esphome.{{ device_attr(trigger.device_id, 'name') | slugify }}_reminder_set
    data:
      time: '{{ p.when }}'
      days: '{{ p.days }}'
      label: '{{ p.label }}'
      ring_on: ''
    response_variable: set
    continue_on_error: true
  - if:
    - condition: template
      value_template: '{{ set is defined and set.id is defined }}'
    then:
    - set_conversation_response: 'OK, I''ll remind you to {{ p.label }} {{ p.when if p.when.startswith(''in '') else ''at '' ~ p.when }}{{ {''daily'': '' every day'', ''weekdays'': '' on weekdays'', ''weekends'': '' on weekends'', '''': ''''}.get(p.days, '' every '' ~ (p.days | replace('','', '', '') | title)) }}.'
    else:
    - set_conversation_response: Sorry, I couldn't set that reminder. Try a time like 7:30 PM, or in 20 minutes.
mode: queued
```

All three find the device that heard the sentence, so one of each covers every TECHO5 device in the
house, and a speaker that is not a TECHO5 device is left alone. The snooze automation passes the whole
sentence to `esphome.<name>_alarm_snooze_for`, which reads the length from it the same way the device
does and answers with `snoozed`, `minutes` and `until` (or `snoozed: false`, with `stopped` if a timer
was stopped instead). Like the reminder's, its action name comes from the device's name in Home
Assistant.

The reminder automation takes the whole sentence apart itself, because speech to text is not
consistent about how it writes a time: "8.14am", "8.14 a.m." and "8-18 AM" all turn up. It takes a
time of day or a length of time ("for 3 minutes", "in 20 minutes"), days with "weekly", "every" or
"daily" ("every weekday", "weekly ... on Wednesday"), and the words to say, and it answers with what
it set. It also catches "set a reminder...", which Home Assistant would otherwise take as a timer. A
one-time reminder on a particular day ("for Tuesday at 6 PM") is one the device can hold, with `reminder_set`'s
`days` as a date, but this automation doesn't set one yet, and it says so. The reminder's action name comes from the
device's own name (`esphome.<name>_reminder_set`), so renaming the device in Home Assistant is fine,
but a device whose name has letters outside a to z (Café) needs its action name put in by hand.

## Set, cancel and list alarms, and change the volume, by voice

Home Assistant's own voice commands know timers but not clock alarms, so "set an alarm for 6:30",
"cancel the alarm" and "what alarms do I have" get "Sorry, I don't know" or fall through to an AI
agent if you have one. Its volume command works, but it changes every speaker in the room's area,
so in a room with a TV or another speaker, "volume down" can turn down the wrong one. These three
automations answer those sentences on the TECHO5 device that heard them. Add each one in Settings >
Automations & scenes > Create automation > Edit in YAML. The time can come from speech-to-text as
digits or as words ("6:30" or "six thirty"); both work.

To make the alarm repeat, say the days too: "set an alarm for 7:30 am on weekdays", "Monday to Friday",
"on weekends", "every day", "Mondays and Thursdays". Days can also be left out ("every day except
Sunday"). A named day repeats every week: these don't set a one-off on a particular day yet, though
`alarm_set` takes one, with `days` as a date.
The importable [set an alarm by voice](../blueprints/automation/techo5/set_alarm_by_voice.yaml)
blueprint is the maintained version of the first automation and reads all of these, and a time said
as "half past six" or "quarter to seven"; the shorter copy below sets a one-time alarm and reads a
time said as digits or as plain numbers ("six thirty"). The second automation is the same as the
[cancel or list alarms by voice](../blueprints/automation/techo5/cancel_or_list_alarms_by_voice.yaml)
blueprint.

```yaml
alias: TECHO5 - set an alarm by voice
triggers:
  - trigger: conversation
    command:
      - "set [a|an|my] alarm (for|at) {when}"
      - "wake me [up] at {when}"
      - "alarm for {when}"
actions:
  - variables:
      techo5: >-
        {{ trigger.device_id is not none and
           device_entities(trigger.device_id) | select('search', 'stop_alarm') | list | count > 0 }}
      node: "{{ device_attr(trigger.device_id, 'name') | slugify if techo5 else '' }}"
      spoken: "{{ (trigger.slots.when | default('')) | lower | replace('.', '') | trim }}"
      pm: "{{ 'pm' in spoken or 'p m' in spoken }}"
      am: "{{ 'am' in spoken or 'a m' in spoken }}"
      nums: >-
        {%- set w = {'one':1,'two':2,'three':3,'four':4,'five':5,'six':6,'seven':7,'eight':8,'nine':9,'ten':10,'eleven':11,'twelve':12,'thirteen':13,'fourteen':14,'fifteen':15,'sixteen':16,'seventeen':17,'eighteen':18,'nineteen':19,'twenty':20,'thirty':30,'forty':40,'fifty':50,'oh':0,'o':0} -%}
        {%- set ns = namespace(n=[], tens=false) -%}
        {%- for t in spoken | regex_findall('[a-z]+|[0-9]+') -%}
          {%- if t.isdigit() -%}{%- set ns.n = ns.n + [t | int] -%}{%- set ns.tens = false -%}
          {%- elif t in w -%}
            {%- set v = w[t] -%}
            {%- if ns.tens and v > 0 and v < 10 -%}{%- set ns.n = ns.n[:-1] + [ns.n[-1] + v] -%}{%- set ns.tens = false -%}
            {%- else -%}{%- set ns.n = ns.n + [v] -%}{%- set ns.tens = v in [0, 20, 30, 40, 50] -%}{%- endif -%}
          {%- endif -%}
        {%- endfor -%}
        {{- ns.n -}}
      # Speech-to-text can write 6:45 as "645": one number past 99 is the hour and the minutes.
      n: "{{ [nums[0] // 100, nums[0] % 100] + nums[1:] if nums and nums[0] >= 100 else nums }}"
      h: "{{ n[0] | int(-1) if n else -1 }}"
      m: "{{ n[1] | int(0) if n | count > 1 else 0 }}"
      hh: "{{ h + 12 if pm and h < 12 else (0 if am and h == 12 else h) }}"
  - choose:
      - conditions: "{{ not techo5 }}"
        sequence:
          - set_conversation_response: "Say that to the TECHO5 device you want the alarm on."
      - conditions: "{{ h < 0 or hh > 23 or m > 59 }}"
        sequence:
          - set_conversation_response: "Sorry, I didn't catch what time you wanted."
    default:
      - action: "esphome.{{ node }}_alarm_set"
        data:
          time: "{{ '%02d:%02d' | format(hh, m) }}"
          days: once
          label: Alarm
      - set_conversation_response: >-
          Alarm set for {{ '%d:%02d %s' | format(hh % 12 or 12, m, 'AM' if hh < 12 else 'PM') }}.
mode: queued
```

```yaml
alias: TECHO5 - cancel or list alarms by voice
triggers:
  - trigger: conversation
    id: cancel
    command:
      - "(cancel|delete|remove|clear) [the|my] alarm"
      - "(cancel|delete|remove|clear) [all] [of] [the|my] alarms"
      - "(cancel|delete|remove|clear) [the|my] {when} alarm"
      - "(cancel|delete|remove|clear) [the|my] alarm (for|at) {when}"
  - trigger: conversation
    id: list
    command:
      - "what alarms [do I have|are set|have I set]"
      - "what are my alarms"
      - "(list|tell me) [all] [of] my alarms"
      - "do I have any alarms [set]"
      - "(when|what time) is my [next] alarm [set for]"
actions:
  - variables:
      techo5: >-
        {{ trigger.device_id is not none and
           device_entities(trigger.device_id) | select('search', 'stop_alarm') | list | count > 0 }}
      node: "{{ device_attr(trigger.device_id, 'name') | slugify if techo5 else '' }}"
      spoken: "{{ (trigger.slots.when | default('')) | lower | trim }}"
      everything: "{{ 'all' in trigger.sentence | lower or 'alarms' in trigger.sentence | lower }}"
      c: |-
        {%- set s = ' ' ~ spoken ~ ' ' -%}
        {%- set s = s | replace('.', '') | replace(',', ' ') | replace(':', ' ') | replace('-', ' ') | replace("o'clock", ' ') | replace('oclock', ' ') | replace(' a m ', ' am ') | replace(' p m ', ' pm ') -%}
        {%- set W = {'zero':0,'one':1,'two':2,'three':3,'four':4,'five':5,'six':6,'seven':7,'eight':8,'nine':9,'ten':10,'eleven':11,'twelve':12,'thirteen':13,'fourteen':14,'fifteen':15,'sixteen':16,'seventeen':17,'eighteen':18,'nineteen':19,'twenty':20,'thirty':30,'forty':40,'fifty':50} -%}
        {%- set ns = namespace(n=[], tens=false, ap='', rel=0, to=false, toat=-1) -%}
        {%- for t0 in s.split() -%}
          {%- set t = t0 -%}
          {%- if t | length > 2 and t[-2:] in ['am','pm'] and t[:-2] | regex_match('^[0-9]+$') -%}{%- set ns.ap = t[-2:] -%}{%- set t = t[:-2] -%}{%- endif -%}
          {%- if t | regex_match('^[0-9]+$') -%}{%- set ns.n = ns.n + [t | int] -%}{%- set ns.tens = false -%}
          {%- elif t in W -%}{%- set v = W[t] -%}
            {%- if ns.tens and 1 <= v <= 9 and ns.n -%}{%- set ns.n = ns.n[:-1] + [ns.n[-1] + v] -%}{%- set ns.tens = false -%}
            {%- else -%}{%- set ns.n = ns.n + [v] -%}{%- set ns.tens = v in [20,30,40,50] -%}{%- endif -%}
          {%- elif t in ['am','pm'] -%}{%- set ns.ap = t -%}
          {%- elif t == 'noon' -%}{%- if ns.to -%}{%- set ns.n = ns.n + [12] -%}{%- set ns.ap = 'am' -%}{%- else -%}{%- set ns.n = ns.n if ns.n else [12] -%}{%- set ns.ap = 'pm' -%}{%- endif -%}
          {%- elif t == 'midnight' -%}{%- if ns.to -%}{%- set ns.n = ns.n + [12] -%}{%- set ns.ap = 'pm' -%}{%- else -%}{%- set ns.n = ns.n if ns.n else [12] -%}{%- set ns.ap = 'am' -%}{%- endif -%}
          {%- elif t == 'half' -%}{%- set ns.rel = 30 -%}
          {%- elif t == 'quarter' -%}{%- set ns.rel = 15 -%}
          {%- elif t in ['to','till','til','before'] -%}{%- set ns.tens = false -%}{%- if ns.n or ns.rel -%}{%- set ns.to = true -%}{%- if ns.toat < 0 -%}{%- set ns.toat = ns.n | count -%}{%- endif -%}{%- endif -%}
          {%- elif t == 'morning' and not ns.ap -%}{%- set ns.ap = 'am' -%}
          {%- elif t in ['afternoon','evening','tonight','night'] and not ns.ap -%}{%- set ns.ap = 'pm' -%}
          {%- endif -%}
        {%- endfor -%}
        {%- set n = ns.n -%}
        {%- if n and n[0] >= 100 -%}{%- set n = [n[0] // 100, n[0] % 100] + n[1:] -%}{%- endif -%}
        {%- set h = n[0] if n else -1 -%}
        {%- set mm = n[1] if n | count > 1 else 0 -%}
        {%- if ns.rel and n -%}{%- if ns.to -%}{%- set mm = 60 - ns.rel -%}{%- set h = h - 1 if h > 1 else 12 -%}{%- else -%}{%- set mm = ns.rel -%}{%- endif -%}
        {%- elif ns.to and ns.toat == 1 and n | count == 2 and 1 <= n[0] <= 59 and 1 <= n[1] <= 23 -%}{%- set mm = 60 - n[0] -%}{%- set h = n[1] - 1 if n[1] > 1 else 12 -%}{%- endif -%}
        {{ {'h': h if 0 <= h <= 23 and 0 <= mm <= 59 else -1, 'm': mm, 'ap': ns.ap} }}
      pm: "{{ c.ap == 'pm' }}"
      am: "{{ c.ap == 'am' }}"
      h: "{{ c.h }}"
      m: "{{ c.m }}"
      hh: "{{ h + 12 if pm and h < 12 else (0 if am and h == 12 else h) }}"
      # With no AM or PM, "the 6 alarm" matches 6:00 AM and 6:00 PM.
      times: >-
        {{ [] if h < 0 else (['%02d:%02d' | format(hh, m)] if am or pm
           else ['%02d:%02d' | format(h % 12, m), '%02d:%02d' | format(h % 12 + 12, m)]) }}
  - if: "{{ not techo5 }}"
    then:
      - set_conversation_response: "Ask the TECHO5 device that holds the alarms."
      - stop: Not said to a TECHO5 device
  - action: "esphome.{{ node }}_alarms_list"
    response_variable: listed
  - variables:
      # Reminders are in the same list; these sentences leave them alone.
      alarms: "{{ listed.alarms | default([]) | rejectattr('reminder') | list }}"
      picked: "{{ (alarms | selectattr('time', 'in', times) | list) if times else alarms }}"
      said: >-
        {% set ns = namespace(out=[]) %}
        {% for a in (picked if trigger.id == 'cancel' and times else alarms) %}
          {% set t = a.time.split(':') | map('int') | list %}
          {% set ns.out = ns.out + ['%d:%02d %s' | format(t[0] % 12 or 12, t[1], 'AM' if t[0] < 12 else 'PM')] %}
        {% endfor %}
        {{ ns.out[:-1] | join(', ') ~ ' and ' ~ ns.out[-1] if ns.out | count > 1 else ns.out | join }}
  - choose:
      - conditions: "{{ alarms | count == 0 }}"
        sequence:
          - set_conversation_response: "You don't have any alarms set."
      - conditions: "{{ trigger.id == 'list' }}"
        sequence:
          - set_conversation_response: >-
              You have {{ 'one alarm' if alarms | count == 1 else (alarms | count) ~ ' alarms' }}: {{ said }}.
      - conditions: "{{ times | count > 0 and picked | count == 0 }}"
        sequence:
          - set_conversation_response: "You don't have an alarm at that time."
      - conditions: "{{ times | count > 0 or everything or alarms | count == 1 }}"
        sequence:
          - repeat:
              for_each: "{{ picked | map(attribute='id') | list }}"
              sequence:
                - action: "esphome.{{ node }}_alarm_delete_id"
                  data:
                    id: "{{ repeat.item }}"
          - set_conversation_response: >-
              {{ 'Canceled your ' ~ (picked | count) ~ ' alarms.' if picked | count > 1
                 else 'Canceled the ' ~ said ~ ' alarm.' }}
    default:
      - set_conversation_response: >-
          You have {{ said }}. Which one? For example, say cancel the
          {{ said.split(' and ')[0].split(',')[0] }} alarm.
mode: queued
```

```yaml
alias: TECHO5 - volume on the speaker that heard it
triggers:
  - trigger: conversation
    command:
      - "[turn [the]] volume {rest}"
      - "set [the] volume {rest}"
      - "[turn|set] [the] volume (up|down)"
actions:
  - variables:
      speaker: >-
        {{ (device_entities(trigger.device_id) | select('match', 'media_player[.]') | list + [''])
           | first if trigger.device_id is not none else '' }}
      words: "{{ (trigger.sentence | lower | regex_replace('[^a-z0-9 ]', ' ')).split() }}"
      direction: "{{ 'up' if 'up' in words else ('down' if 'down' in words else '') }}"
      named: >-
        {% set map = {'one': 1, 'two': 2, 'three': 3, 'four': 4, 'five': 5,
                      'six': 6, 'seven': 7, 'eight': 8, 'nine': 9, 'ten': 10} %}
        {% set ns = namespace(n='') %}
        {% for w in words if ns.n == '' %}
          {% if w is match('^[0-9]+$') %}{% set ns.n = w | int %}
          {% elif w in map %}{% set ns.n = map[w] %}{% endif %}
        {% endfor %}
        {{ ns.n }}
      now: "{{ state_attr(speaker, 'volume_level') | float(0) if speaker else 0 }}"
  - choose:
      - conditions: "{{ speaker == '' }}"
        sequence:
          - set_conversation_response: "Say that to the speaker you want changed."
      - conditions: "{{ direction == '' and named == '' }}"
        sequence:
          - set_conversation_response: "How loud? Say volume and a number from 1 to 10."
    default:
      - variables:
          # "volume 4" is level 4 of 10, and 11 to 100 is a percent. "Up" or "down" moves one
          # level, or as many as you say ("volume down 3"); "down to 2" sets level 2.
          target: >-
            {% if named != '' and (direction == '' or 'to' in words) %}
              {{ named / 10 if named <= 10 else named / 100 }}
            {% else %}
              {{ now + (0.1 if direction == 'up' else -0.1) * (named if named != '' else 1) }}
            {% endif %}
          level: "{{ [[target | float, 0] | max, 1] | min | round(2) }}"
      - action: media_player.volume_set
        target:
          entity_id: "{{ speaker }}"
        data:
          volume_level: "{{ level }}"
      - set_conversation_response: "Volume {{ (level * 10) | round | int }}."
mode: queued
```

Like the stop, snooze and reminder automations above, each of these three finds the device that heard
the sentence, so one of each covers every TECHO5 device in the house. The volume one works for any voice satellite that has its own media
player. "Cancel the alarm" cancels
the only alarm there is, or lists them and asks which when there are several; "cancel all alarms"
cancels every one; "cancel the 6 AM alarm" cancels the ones at that time. Reminders are never
canceled by these. These sentences now belong to the automations wherever they are said, so from the
Home Assistant app, which has no alarms or speaker of its own, they answer by saying which device
to ask. The alarm actions' names come from the device's own
name (`esphome.<name>_alarm_set`), so renaming the device in Home Assistant is fine, but a device whose
name has letters outside a to z (Café) needs its action names put in by hand.

## Delete an alarm

In YAML, refer to this action as `esphome.<node>_alarm_delete`.

Deletes every device alarm at the given time. Reminders at that time are left alone, as
`alarm_turn_off` leaves them; [`alarm_delete_id`](#delete-one-alarm-by-its-id) deletes a reminder.
Fails if no alarm is found.

### time (Required)

*string*

Same formats as `alarm_set`'s `time`.

### label (Can be empty)

*string*

Only delete alarms at that time whose label matches (case-insensitive). Left blank, every alarm at
that time is deleted regardless of label.

```yaml
action: esphome.office_alarm_delete
data:
  time: "7:30 am"
  label: Wake up
```

## Delete one alarm by its ID

In YAML, refer to this action as `esphome.<node>_alarm_delete_id`.

Deletes exactly one device alarm or reminder, picked by the ID `alarms_list` gives it. Use this when two alarms
share a time and you want only one of them gone. Fails if there is no alarm with that ID.
It does not cancel timers: a timer's `id` from `alarms_list` goes to `timer_cancel` instead.

### id (Required)

*string*

An alarm's `id` from `alarms_list`.

```yaml
action: esphome.office_alarm_delete_id
data:
  id: "{{ listing.alarms[0].id }}"
```

## Turn an alarm off or on

In YAML, refer to these actions as `esphome.<node>_alarm_turn_off` and `esphome.<node>_alarm_turn_on`.

Switches device alarms off or back on without deleting them, the same as the switch next to an
alarm on the screen. An alarm that is off keeps its time, days and label and doesn't ring, and
turning it off drops its snooze. Fails if no alarm matches. To switch one alarm by its `id`, use
[`alarm_turn_off_id` and `alarm_turn_on_id`](#turn-an-alarm-off-or-on-by-its-id).

### time (Required)

*string*

Same formats as `alarm_set`'s `time`. Every alarm at that time is switched (reminders are left alone).

### label (Can be empty)

*string*

Only switch alarms at that time whose label matches (case-insensitive). Leave it blank for every
alarm at that time.

```yaml
action: esphome.office_alarm_turn_off
data:
  time: "6:45 am"
  label: Wake up
```

```yaml
action: esphome.office_alarm_turn_on
data:
  time: "6:45 am"
  label: ""
```

## Turn an alarm off or on by its id

In YAML, refer to these actions as `esphome.<node>_alarm_turn_off_id` and
`esphome.<node>_alarm_turn_on_id`.

The same as [`alarm_turn_off` and `alarm_turn_on`](#turn-an-alarm-off-or-on), for the one alarm an
`id` names. Fails if no alarm has that id.

### id (Required)

*string*

An alarm's `id` from `alarms_list`.

```yaml
action: esphome.office_alarm_turn_on_id
data:
  id: "{{ listing.alarms[0].id }}"
```

## Update an alarm by its id

In YAML, refer to this action as `esphome.<node>_alarm_update_id`.

Changes the time, the on/off state, or both of an existing device alarm picked by its `id` from
`alarms_list`, leaving everything else (its days, label, wake light, wake-with music, and whether it
is a reminder, silent or light-only) as it is. It never creates an alarm, and fails if no alarm has
that id, if `time` is not a valid time, or if `on` is not `true` or `false`.

Changing an alarm's time drops any skipped occurrence stored for that alarm, since skips are matched
by exact time. Moving a dated one-off to a time already past today clears its date so it rings at
the next occurrence. A pending snooze is kept unless `on` is set to `false` (turning the alarm off
drops its snooze, as `alarm_turn_off_id` does). Setting `on` to `true` while every alarm is off
(`Alarms on` off) turns all alarms back on, as `alarm_turn_on_id` does.

If you just want a device to ring from a Home Assistant `input_datetime` helper, the device can
follow helpers as alarms directly with [`alarms_follow`](#follow-home-assistant-helpers-as-alarms),
without needing an automation to copy changes over.

### id (Required)

*string*

An alarm's `id` from `alarms_list`.

### time (Can be empty)

*string*

New time of day, such as `07:30` or `07:30:00` (same formats as `alarm_set`'s `time`). Leave empty
(`""`) to keep the alarm's current time.

### on (Can be empty)

*string*

`"true"` or `"false"` (`"on"` and `"off"` work too). Leave empty (`""`) to keep the alarm's current
on/off state.

```yaml
action: esphome.bedroom_alarm_update_id
data:
  id: "{{ listing.alarms[0].id }}"
  time: "07:15"
  on: ""
```

To drive one device alarm from a time picker (`input_datetime` with time only) and a toggle helper
(`input_boolean`) in Home Assistant, copy the alarm's `id` from `esphome.<node>_alarms_list` once
and sync both helpers to it:

```yaml
alias: Bedroom alarm follows Home Assistant helpers
triggers:
  - trigger: state
    entity_id:
      - input_datetime.bedroom_alarm_time
      - input_boolean.bedroom_alarm_on
    not_to:
      - unknown
      - unavailable
actions:
  - action: esphome.bedroom_alarm_update_id
    data:
      id: "m1x2y3" # the alarm's id from esphome.bedroom_alarms_list
      time: "{{ states('input_datetime.bedroom_alarm_time')[:5] }}"
      on: "{{ 'true' if is_state('input_boolean.bedroom_alarm_on', 'on') else 'false' }}"
mode: restart
```

## Turn every alarm off for a while

The **Alarms on** switch (`switch.<node>_alarms_on`) turns all of a device's alarms off at once, for
a trip, and back on when you're home. Each alarm keeps its own switch, so turning it back on brings
back the ones that were on. While it's off, no alarm rings, including Home Assistant helpers the
device follows, and snoozes are dropped. Reminders still go off. The same switch is at the top of
Alarms & Timers on the screen when there's more than one alarm. Setting a new alarm, or switching one
on, while it's off turns it back on, so the alarm you just asked for rings.

```yaml
# Leaving for a few days: no alarms on the bedroom device.
- action: switch.turn_off
  target:
    entity_id: switch.bedroom_echo_alarms_on
```

## Do something before the next alarm

The **Next scheduled alarm** sensor (`sensor.<node>_next_scheduled_alarm`) is when the next alarm is
set for, as a timestamp. Unlike **Next alarm**, it doesn't follow a snooze, and it leaves out
reminders. It's empty when no alarm is coming, or when **Alarms on** is off. A time trigger with an
offset runs an automation before it:

```yaml
alias: Bedroom lights up before the alarm
triggers:
  - trigger: time
    at:
      entity_id: sensor.bedroom_echo_next_scheduled_alarm
      offset: "-00:30:00"
actions:
  - action: light.turn_on
    target:
      entity_id: light.bedroom
    data:
      brightness_pct: 30
      transition: 1800
```

## List alarms and timers

In YAML, refer to this action as `esphome.<node>_alarms_list`.

Answers with everything on the device that will or might ring: its own alarms, snoozed alarms,
the Home Assistant helpers it follows, the timers counting down, and whatever is ringing right now.
This action answers with data; call it with a `response_variable`.

Takes no parameters.

```yaml
action: esphome.office_alarms_list
response_variable: listing
```

The answer looks like this. Times are in the device's time zone; `next` is empty for an alarm that
is off or will not ring again. An alarm or reminder for a particular day also has `date` (`2026-09-29`),
and its `days` reads that day (`Mon, Sep 29`). A timer an add-on set also has `owner`.

```yaml
ringing: null            # or {label: "Wake up", since: "2026-09-24T06:45:00-05:00", kind: alarm}
alarms:
  - id: "m1x2y3"
    time: "06:45"
    days: weekdays
    label: Wake up
    "on": true
    next: "2026-09-24T06:45:00-05:00"
    reminder: false      # true for one set with reminder_set
    ring_on: []          # the other devices a reminder goes off on
    silent: false        # true for one set with alarm_set_silent
    light_only: false    # true for a wake light alone (alarm_set_light_only)
    wake_with: alarm_sound   # or "radio: <station>", "music_assistant: <favorite>" (alarm_wake_with)
snoozed: []              # each {label, at}
followed: []             # each {entity, label, armed, next}
timers:
  - id: "local:n4k2"
    label: Pasta
    left_seconds: 272
    total_seconds: 600
    running: true
    local: true          # false for a timer set by voice through Home Assistant
    silent: false        # true for one started with timer_start_silent
```

`ringing` is the alarm or timer ringing now, and `kind` says which: `alarm` or `timer`. A timer that
rings has left `timers`, so `ringing` is where to find it, by its label (`Timer` for one with no
label). Timers that run out into the same ring are one ring, named for the first. When an alarm
and a timer ring at once, `ringing` is the alarm.

## Start a timer

In YAML, refer to this action as `esphome.<node>_timer_start`.

Starts a timer that belongs to the device: it counts down, shows and rings here, and keeps going
with Home Assistant down. Answers with the new timer's `id`, for `timer_cancel`, if called with a
`response_variable`; it works without one too.

### duration (Required)

*string*

How long: `10 minutes`, `1 hour and 30 minutes`, `90 seconds`, `in 20 minutes`, `1h30m`,
`00:10:00` (what Home Assistant's duration selector gives), `1:30` (hours and minutes), or a bare
number, which is minutes. A length in words is read too, as speech to text often writes what was
said: `five minutes`, `seventy five minutes`, `a hundred seconds`, `half an hour`, `half hour`, `an
hour and a half`, `two and a half minutes`, so an automation can pass on the length it heard. Words are read in English. At most 24
hours.

### label (Can be empty)

*string*

A name shown on the screen while it counts down and when it rings, such as `Pasta`.

```yaml
action: esphome.office_timer_start
data:
  duration: "10 minutes"
  label: Pasta
response_variable: started
```

## Start a silent timer

In YAML, refer to this action as `esphome.<node>_timer_start_silent`.

A timer that only shows: it counts down on the ring and the screen like `timer_start`'s, in a color
of its own, and at zero it is gone without ringing. It is for showing a wait that Home Assistant
keeps, such as a device joining the home: the automation waits for the device itself, cancels the
timer with `timer_cancel` when it arrives, and says what went wrong when it does not. Since the
automation ends it, the device's screen, its setup page and its built-in assistant show a silent timer
without offering to stop it, and "cancel all the timers" leaves it running; `timer_cancel` with its
`id` (or `all`) still cancels it. A silent timer is not kept over a restart. Answers with the new
timer's `id`, as `timer_start` does.

### duration (Required)

*string*

How long, written the way `timer_start` takes it, in digits or in words (`five minutes`).

### label (Can be empty)

*string*

A name shown on the screen while it counts down.

### color (Can be empty)

*string*

The ring's color while it counts down: `#00a0ff`, `#0af`, or `0, 160, 255`. Empty is the usual
orange.

```yaml
- action: esphome.office_timer_start_silent
  data:
    duration: "2 minutes"
    label: Pairing
    color: "#00a0ff"
  response_variable: countdown
- wait_for_trigger:
    - trigger: event
      event_type: device_registry_updated
      event_data:
        action: create
  timeout: "00:02:00"
- if: "{{ wait.trigger is none }}"
  then:
    - action: assist_satellite.start_conversation
      target:
        entity_id: assist_satellite.office_assistant_1
      data:
        start_message: "That didn't work. Shall I try again?"
  else:
    - action: esphome.office_timer_cancel
      data:
        id: "{{ countdown.id }}"
```

## Cancel a timer

In YAML, refer to this action as `esphome.<node>_timer_cancel`.

Cancels one of the device's own timers, the ones started with `timer_start`, `timer_start_silent`
or on its screen. Timers set by voice through Home Assistant's Assist are canceled by voice, the same
way they were set, and this action refuses them with a message saying so.

To silence a timer that is already ringing, press the device's **Stop alarm or timer** button entity
instead; it stops alarms and timers alike.

### id (Required)

*string*

A timer's `id`, from `timer_start`'s answer or `alarms_list`'s `timers`, or `all` to cancel every
timer of the device's own. Its `label` works too, for a caller that kept the label and not the id,
as long as only one of the device's own timers has it; two with the same label are refused with
their ids.

```yaml
action: esphome.office_timer_cancel
data:
  id: "{{ started.id }}"
```

## Pause or resume a timer

In YAML, refer to these actions as `esphome.<node>_timer_pause` and `esphome.<node>_timer_resume`.

Pause stops one of the device's own timers where it is; resume sets it counting again from there. A
paused timer is listed as `running: false` in `alarms_list`, shows in the device's **Timers** sensor
as `Bread paused (4:05 left)` after the running ones (as do Assist's timers paused by voice), and
stays paused across a restart. A timer that has just run out is left to ring rather than paused.
Pausing a paused timer, or resuming a running one, changes nothing. Timers set by voice through Home
Assistant's Assist are paused and resumed by voice, and these actions refuse them.

### id (Required)

*string*

A timer's `id`, from `timer_start`'s answer or `alarms_list`'s `timers`, or `all` for every timer of
the device's own.

```yaml
# Pause the kitchen's timers while the doorbell camera is up.
action: esphome.kitchen_timer_pause
data:
  id: all
```

## Add or take time off a timer

In YAML, refer to these actions as `esphome.<node>_timer_add` and `esphome.<node>_timer_remove`.

Gives one of the device's own timers more time, or less, whether it is running or paused. Taking off
more than the timer has left is refused (cancel it instead), as is going past 24 hours or changing a
timer that has just run out, which is left to ring. Assist's timers are changed by voice, as above.

### id (Required)

*string*

A timer's `id`, from `timer_start`'s answer or `alarms_list`'s `timers`. These take one timer, not
`all`.

### duration (Required)

*string*

How much, written the way `timer_start` takes it: `5 minutes`, `five minutes`, `1h30m`, `00:05:00`
or a bare number of minutes.

```yaml
action: esphome.office_timer_add
data:
  id: "{{ started.id }}"
  duration: 5 minutes
```

## Next timer

The timer that ends soonest, whether it was set by voice through Assist or with `timer_start`, shows
as a countdown in two sensors:

- **Next timer ends** (`sensor.<node>_next_timer_ends`) is when it ends, as a timestamp. It's empty
  (`unknown` in Home Assistant) when no timer is running.
- **Next timer** (`sensor.<node>_next_timer`) is its label, `Pasta`. With no timer running but one
  paused, it's the paused one with what it has left, `Pasta (paused, 4:05 left)`, and **Next timer
  ends** stays empty. It's empty when there's no timer at all.

A running timer always comes before a paused one. Silent timers (`timer_start_silent`) are left out.
Several timers at once are in the **Timers** sensor and `alarms_list`.

A tile card shows the end as a countdown, and so does a row in an entities card with
`format: relative`. A time trigger with an offset runs an automation before the timer ends; it does not
run for a timer shorter than the offset, whose moment has already passed:

```yaml
alias: Kitchen light on before the timer ends
triggers:
  - trigger: time
    at:
      entity_id: sensor.kitchen_echo_next_timer_ends
      offset: "-00:01:00"
actions:
  - action: light.turn_on
    target:
      entity_id: light.kitchen
```

## Timers set here in Home Assistant's timer list

Home Assistant 2026.12 gives the device a timer list, `timer_list.<node>_timers`. Timers set by voice,
on a dashboard or by an automation with `timer_list.create_timer` are in it, and are counted down and
rung here. The device's own timers, set on the screen, on the setup page, by the assistant or with
`timer_start`, are not: they run from the device's clock so they ring with Home Assistant away.

When the device may perform Home Assistant actions, they are in the list too: each one gets a
stand-in there, and dashboards, automations and voice see it beside Home Assistant's own:

- Pausing, resuming, adding or removing time and canceling it in Home Assistant does the same to the
  timer here, and doing it here does it there.
- The timer here still counts down and rings, once, also when the stand-in finishes first.
- A timer set while Home Assistant is away is added once it is back, one changed or canceled
  meanwhile is changed or canceled there, and one whose stand-in is gone gets a new one. Right after
  Home Assistant is back, the device's timer wins over what Home Assistant had before it went.
- Silent timers (`timer_start_silent`) stay out: they show a wait that an automation keeps. So do an
  add-on's timers: they belong to the add-on and are not kept over a restart.

The device adds the stand-ins through actions, which needs **Allow the device to perform Home Assistant
actions** on in the device's ESPHome options (**Settings → Devices & services → ESPHome → the device →
Configure**). There is no setting on the device for it: the device cannot tell whether that is on, so it
asks once per connection, when it first has a timer of its own. With actions off, Home Assistant does
not answer and raises one repair saying how to turn them on; the device then leaves its timers out of
the list until Home Assistant connects again. Nothing is asked while the device has no timers of its
own, and Home Assistant versions before 2026.12 are never asked.


## Follow Home Assistant helpers as alarms

In YAML, refer to this action as `esphome.<node>_alarms_follow`.

Wires `input_datetime` helpers to ring as alarms on the device, alongside any set with `alarm_set`.
Each call replaces the whole followed list — to follow several helpers, list them all in one call
rather than calling this action once per helper.

### entities (Required)

*string*

A comma-separated list. Each entry is either a bare entity —

```text
input_datetime.wake
```

— which is always armed whenever the helper has a time set, or an entity paired with a second one
that arms it, written `entity=arm_entity`:

```text
input_datetime.wake=input_boolean.wake_armed
```

Here the alarm only rings while `input_boolean.wake_armed` is anything other than `off`.

```yaml
action: esphome.office_alarms_follow
data:
  entities: input_datetime.wake=input_boolean.wake_armed,input_datetime.weekend_wake
```

## Cameras from go2rtc

In YAML, refer to this action as `esphome.<node>_home_go2rtc`.

Reads the streams of a go2rtc server into the device's camera list, as cameras of their own named as
go2rtc names them (`go2rtc:porch`), and answers how many there are. Called again, it reads the list
again; with an empty address, it takes them away. See [Setting it up](setup.md#cameras-from-go2rtc).

### address (Required)

*string*

The go2rtc server, as a host, host:port (go2rtc's own port, 1984, when none is given) or URL, with a
user and password in it if go2rtc has them; empty to take the cameras away. Home Assistant's logbook
and traces can keep an action's arguments, so give go2rtc a user of its own that can only view, or
pass the address from a secret.

```yaml
action: esphome.kitchen_home_go2rtc
data:
  address: 192.168.x.y:1984
response_variable: go2rtc
```

## Choose which cameras the device shows

In YAML, refer to this action as `esphome.<node>_home_cameras`.

Sets which of Home Assistant's cameras the device offers on its Cameras page, in the camera grid,
on the setup page's Talk through cameras list and by voice ("show the front door"). There are three
choices, also on the setup page under Cameras → Home Assistant cameras:

- **None**: no Home Assistant camera at all.
- **All**: every camera entity Home Assistant has, refreshed every 10 minutes. This is the default for
  a device that was never set, and needs `home_assistant` to be set up first.
- **These**: only the cameras listed, with the names given.

A device that shares a Home Assistant with other homes should be set to None or a list: with All it
offers every camera in that Home Assistant, the other homes' too. Cameras set up on the device itself
(a Reolink recorder, go2rtc) and the device's own camera are offered whichever is chosen.

### cameras (Can be empty)

*string*

`none` (any case) for None, empty (`""`) for All, or a comma-separated list of
`entity=Display Name` pairs for These:

```text
camera.front_door=Front door,camera.deck=Deck
```

The `=Display Name` half can be left off, in which case the entity ID is used with its `camera.`
prefix stripped.

```yaml
action: esphome.office_home_cameras
data:
  cameras: camera.front_door=Front door,camera.deck=Deck
```

```yaml
# No Home Assistant cameras on this device.
action: esphome.office_home_cameras
data:
  cameras: none
```

## Show a camera on screen

In YAML, refer to this action as `esphome.<node>_home_show_camera`.

Puts one camera's live view up on the device's screen for a while — for an automation that shows
the front door when the doorbell rings. The camera's audio follows the device's own **Camera
sound** setting; `home_show_camera_sound` is the same view with the sound decided by the caller.

A camera's sound plays over whatever the device is playing rather than instead of it: the music
carries on underneath, quieter, and comes back up when the view ends. Nothing is taken from the
room's music, so a Music Assistant group is not left.

> **Good to know**
>
> Needs `home_assistant` set up first. This action fetches the camera's snapshot from Home
> Assistant directly. Without it the action still succeeds, but the view shows
> `hass: no access configured` in place of the picture.
>
> With the device's **Live camera video** switch on (off on a new device), a camera Home Assistant can
> stream is shown as live video decoded on the device, from Home Assistant's stream or the camera's own
> RTSP address; other cameras, and any whose stream fails, are shown from snapshots, a few a second. See
> [Cameras](setup.md#4-cameras) for the details.

### entity (Required)

*string*

The camera entity to show. Does not need to be one of the cameras set with `home_cameras`: an
automation can show any camera Home Assistant has, even on a device set to None.

### seconds (Required)

*integer*

How long to show it for. `0` means the default, 30 seconds.

```yaml
action: esphome.office_home_show_camera
data:
  entity: camera.front_door
  seconds: 60
```

## Show several cameras at once

In YAML, refer to this action as `esphome.<node>_home_show_cameras`. On the Echo Show only.

Puts up to six cameras on the screen at once, two or three across, each refreshed from its snapshot
about once a second, or as often as fetching the others allows. A tap on one puts that camera up on
its own, live where Live camera video is on; a tap on the strip at the top or the foot closes the
grid. The cameras' own sound is not played in the grid. The same grid is the **All cameras** row at
the top of the Cameras drawer, when there are two cameras or more.

### cameras (Required)

*string*

The cameras' entity ids, comma separated, in the order they go in: left to right, then down. Empty for
the first six of the device's list (`home_cameras`: None, All or These). Cameras named here are
shown even when they are not on the device's list. The device's
own camera is not shown in the grid, and only cameras are: Home Assistant's (`camera.`), a Reolink
recorder's, and go2rtc's streams (`go2rtc:name`).

### seconds (Required)

*integer*

How long the grid stays up, an hour at most from this action; 0 for 30 seconds. A grid opened on the device stays for its Camera time on screen, "Until tapped" too.

```yaml
# Somebody at the door after dark: the door, the drive and the yard together.
action: esphome.kitchen_home_show_cameras
data:
  cameras: camera.front_door, camera.driveway, camera.yard
  seconds: 60
```

## Show a camera with its sound decided here

In YAML, refer to this action as `esphome.<node>_home_show_camera_sound`.

Shows a camera exactly as `home_show_camera` does, and decides whether its audio plays while the
view is up: a doorbell automation can ask for the front door to be heard whatever the device's own
setting says, or refuse a camera in a room somebody is sleeping in, for that one view. An
automation with no opinion about sound should keep calling `home_show_camera`.

> **Good to know**
>
> Everything `home_show_camera` says applies, `home_assistant` included. The sound additionally
> needs a camera Home Assistant can stream. With **Live camera video** on it is decoded on the device,
> from the camera's own RTSP address where one is set for talking through it, else from Home
> Assistant's stream, about as far behind the camera as the picture; with it off, or when neither
> brings sound, Home Assistant plays the camera's stream to this device and converts it on the way,
> the same way it plays a radio station, some twenty seconds behind. A camera that cannot be streamed
> simply stays silent, and the picture is unaffected.

### entity (Required)

*string*

The camera entity to show. Does not need to be one of the cameras set with `home_cameras`.

### seconds (Required)

*integer*

How long to show it for. `0` means the default, 30 seconds.

### sound (Required)

*string*

Whether to play the camera's audio with the view: `on` (or `true`, `yes`, `1`) or `off` (or `false`,
`no`, `0`), or `muted` to have it come up silent with **Unmute** on the view. Anything else — an empty
string included — leaves it to the device's own **Camera sound** setting, off on a new device.

`muted` is for a doorbell put up on every screen: no room hears the street unasked, and whoever walks
up to one device can listen in on that one alone. The stream is asked for and kept coming, silenced,
exactly as a tap on **Mute** leaves it, so one tap on **Unmute** brings the sound in at once from the
same stream, without a second request to Home Assistant, and on that device only. With `off` there
is no control at all.

The sound is heard over whatever the device is playing, which carries on underneath and comes back
up when the view ends — further down than it goes for an answer, since a camera's own audio is what
its microphone hears and is lost under a room's music otherwise. A **Mute** control on the view silences it without closing it: the stream
keeps arriving and what arrives is thrown away rather than played, so the music comes back up to its
own level and **Unmute** brings the sound back at once. The control reads Unmute whenever there is
nothing to silence — silenced from the screen, taken by an answer or an announcement, or never
arrived. A reply or an announcement takes the speaker from the camera for as long as it lasts, and
the view's sound comes back after it. The sound stops when the view does.

```yaml
action: esphome.office_home_show_camera_sound
data:
  entity: camera.front_door
  seconds: 60
  sound: "on"
```

```yaml
# The doorbell on every screen, silent until somebody taps Unmute on one of them.
action: esphome.office_home_show_camera_sound
data:
  entity: camera.front_door
  seconds: 60
  sound: "muted"
```

## Buttons on a camera's view

In YAML, refer to this action as `esphome.<node>_home_camera_buttons`. On devices with a screen,
not the Dot.

Puts up to four buttons on one camera's view that each run a Home Assistant action, such as
**Open gate** or **Unlock**. Each call sets that camera's whole set, in the order given, and replaces
what it had. The same buttons are on the setup page under Cameras → Camera buttons. See
[Camera buttons](setup.md#camera-buttons).

> **Good to know**
>
> Home Assistant runs the buttons' actions as the device's own, so they need **Allow the device to
> perform Home Assistant actions** turned on for the device in its ESPHome integration's options.
> Without it Home Assistant refuses them and says so only in its own log; a button whose device has
> no Home Assistant connected says so on the button for a few seconds.
>
> Every button asks for a second tap: the first lights it up with "Tap again: …", and a second tap
> within 4 seconds runs it. A tap on a button never closes the view or starts Talk.

### camera (Required)

*string*

The camera's entity as the device's camera list has it: `camera.front_door` for one of Home
Assistant's, `go2rtc:name` for a go2rtc stream, `reolink:0` for a camera on a Reolink recorder, or
`local` for the device's own.

### buttons (Can be empty)

*string*

The buttons, split by commas or new lines, each `Label=domain.service`, or
`Label=domain.service:domain.object` to run the action on an entity. A label is one line of 24
characters at most; the action and the entity are Home Assistant ids (lowercase letters, digits and
underscores). A list with any bad button is refused whole, with the reason. Empty (`""`) takes the
camera's buttons off.

```yaml
action: esphome.office_home_camera_buttons
data:
  camera: camera.front_door
  buttons: Unlock=lock.unlock:lock.front_door, Open gate=script.open_gate
```

```yaml
# No buttons on the front door's view.
action: esphome.office_home_camera_buttons
data:
  camera: camera.front_door
  buttons: ""
```

## Scan a QR code

In YAML, refer to this action as `esphome.<node>_qr_scan`. On the Show and the Panel app, which
have a screen and a camera; not on the Dot or the Spot.

Opens a page with the camera's picture on it, reads the first QR code held up to the camera, and
answers with its text as `code`. It is meant for codes printed on things, such as the setup code on
a Matter device. The page says what it read for a moment and closes. It also closes when the time
runs out or **Cancel** is tapped; then the action fails with `no code was read`.

> **Good to know**
>
> The camera is on only while the page is up, and it shows on the screen. Only the code's text
> leaves the device, not the picture. While the privacy mute is on, the action fails at once.
>
> Call it with a `response_variable`: the answer is the point of it, and a call without one fails
> after 30 seconds.
>
> While the page is up, the device answers nothing else Home Assistant sends it: an announcement,
> a switch or a voice request waits until the scan ends, at most 25 seconds. Keep `seconds` short.

### seconds (Required)

*integer*

How long the page waits for a code, at most 25 seconds (Home Assistant gives up on an answer after
30). `0` is 20 seconds.

```yaml
# Add a Matter device by the code on its label.
sequence:
  - action: esphome.office_qr_scan
    data:
      seconds: 25
    response_variable: scan
  - action: matter.commission
    data:
      code: "{{ scan.code }}"
```

## Show a notification

In YAML, refer to this action as `esphome.<node>_notify`.

Puts a notification up on this device's screen: a card in the middle of the screen with a heading (an
icon and a title, either optional) and a message of up to three lines. It can chime as it comes up and
can be said aloud. It stays until somebody taps it, its time runs out (12 hours at most when no time
is given) or an automation takes it down ([Take a notification down](#take-a-notification-down)).

Every TECHO5 has its own `notify`, and a call shows on that device alone. To reach several devices,
call each one's action; see [Notifying every device](#notifying-every-device).

> **Good to know**
>
> Home Assistant requires every argument on every call. To leave one out, pass `""` (or `0` for
> `seconds`). An automation that omits an argument fails before it reaches the device.
>
> `speak: "on"` needs **Allow the device to perform Home Assistant actions** turned on for the device
> in Home Assistant's ESPHome integration (**Settings → Devices & services → ESPHome → the device →
> Configure**), as reminders do. Without it the notification still shows and chimes; it just isn't said.
>
> `chime`, `speak` and `sound` take on and off the way Home Assistant sends them. An unquoted `off` in
> YAML is a boolean and arrives as `False`; that works, and so does an unquoted `on` (`True`).
>
> A Dot has no screen: it chimes, says the words if asked to, fires the events, and shows nothing. With
> no `seconds`, its notification ends (`expired`) once the chime and the words are done. Quiet hours
> keep it quiet (a Dot has no night hours of its own).

### Arguments

| Argument | Type | Accepted values | Empty / `0` means |
|---|---|---|---|
| `message` | string | Any text. Up to 240 bytes; longer is cut short. New lines and tabs become spaces, other control characters are dropped. Three lines fit on a Show; more ends in "…". | Not allowed: the call fails with *the message is empty*. |
| `title` | string | Any text. Up to 40 bytes; longer is cut short. Shown in capitals above the message. | No heading text. |
| `icon` | string | A [Material Design Icons](https://pictogrammers.com/library/mdi/) name with its prefix, such as `mdi:washing-machine` or `mdi:bell-ring`. Shown left of the title. An unknown name shows no icon. | No icon. |
| `chime` | string | `"on"`, `true`, `yes` or `1` to chime; `"off"`, `false`, `no` or `0` to come up without one. Any letter case; any other text chimes. | The usual chime. |
| `speak` | string | `"on"`, `true`, `yes` or `1` to have the title and message said aloud after the chime; `"off"`, `false`, `no` or `0` to keep them to the screen. Any letter case; any other text leaves them unsaid. | Not said. |
| `tag` | string | Any text you choose, carried back as `tag` on this notification's events so an automation can tell its notification from others. | No tag (`""` in the events). |
| `seconds` | integer | How long it stays up, in seconds. At most a day (86400); anything longer is held to a day. | Until somebody taps it, but no longer than 12 hours, then it ends as `expired`. A negative number means the same. On a Dot, until its chime and words are done. |

Emoji aren't drawn: none of the screen's fonts have them, so one shows as an empty box. Use `icon` instead.

### What happens

- **One at a time.** A new notification, of either kind, takes the place of the one up. The one it
  replaced reports `replaced`.
- **Sound.** The chime plays as it comes up, then the words if `speak` is `"on"`, joined as one
  sentence: title `Doorbell` and message `Someone is here` are said as "Doorbell. Someone is here".
  A chime that comes while the device is answering or announcing waits for it to finish (up to ten
  seconds, then it is left out) rather than cutting it off. A camera's sound does not hold it back:
  the chime plays over it at once.
- **Night and quiet hours.** No chime, no words and no camera sound, whatever `chime`, `speak` and
  `sound` say. At night a notification does not replace the night screen (on a Show, dark or the red clock; on a
  Spot, dark or dimmed to its night level): it
  waits, and shows after the first touch on the screen. That touch does nothing else. By day it lights
  a dark screen, once per notification; the screen can still be turned off again by an empty room or
  from Home Assistant while the notification is up.
- **What it sits under and over.** A ringing alarm or timer, a call, a reminder, the setup page's
  question and the PIN pad are shown over it. It is shown over the dashboard and the deck, and puts
  the Spot's menu away.
- **On a Spot** it takes the whole face: icon, title, message, and "tap to dismiss". A camera view
  (`home_show_camera`) is shown over a text card nobody has read; the card shows when the view ends. A
  picture notification replaces the card instead.

### Reading it from across the room

`esphome.<node>_notify_sized` is `notify` with one more argument, `size`. It does everything `notify`
does; only the card changes.

| `size` | What you get |
|---|---|
| `normal` (or `""`, or anything else) | The usual card: three lines of the message. |
| `large` | A card over most of the screen, with the title and the message in much larger letters. The message wraps over as many lines as fit. |
| `huge` | A card over nearly all of the screen. The message is set as large as it can be and still fit, in the middle of the card, so a short message such as "Server down" spans most of the screen's width. A longer one gets smaller letters, down to a limit, and ends in "…" past that. |

`size` is a separate action, not a new argument on `notify`, because Home Assistant requires every
argument on every call: a new argument on `notify` would stop every automation and blueprint that
doesn't pass it. `notify` and `notify_picture` are unchanged.

The usual card follows **Text size** (Settings, Look; also **Screen text size** in Home Assistant), as
every word on the screen does. `large` and `huge` always take the largest letters that fit, so Text size
makes no difference to them.

```yaml
action: esphome.bedroom_notify_sized
data:
  message: "Home server down"
  title: "Warning"
  icon: "mdi:server-off"
  chime: ""
  speak: ""
  tag: ""
  seconds: 0
  size: huge
```

As in `notify`, an empty `chime` means the usual chime plays, an empty `speak` means nothing is said,
and `seconds: 0` keeps it up until somebody taps it.

On a Spot, `large` and `huge` give the message more of the round face and larger letters, and `huge`
drops the icon. A Dot has no screen and ignores `size`.

### The event

Each notification fires an `esphome.techo5_notification` event on Home Assistant's bus: once as it
comes up, and once more as it goes.

| Field | |
|---|---|
| `event` | `shown` as it comes up; then `dismissed` (somebody tapped it, or its picture's camera page was closed), `expired` (its time ran out), `replaced` (a newer notification, or a camera put up over its picture, took its place), `cleared` (an automation took it down with `notify_clear`) or `action` (somebody tapped one of its [buttons](#show-a-notification-with-buttons)) |
| `action` | The `id` of the button that was tapped, with `event: action`; `""` on every other event |
| `id` | The notification's own, unique on its device: the numbers count up from a random start each time the device starts, so one from before a restart is very unlikely to come again. Pair it with `device` |
| `tag` | The `tag` the call passed, `""` for none |
| `kind` | `text` for `notify`, `notify_sized`, `notify_buttons` and `notify_critical`, `picture` for `notify_picture` and `notify_picture_sized` |
| `title` | The title as shown (clipped), `""` for none |
| `message` | The message as shown (clipped), `""` for none |
| `device` | The device's own name, as set on the device (`Kitchen`), not the node in the action's name (`kitchen`). A name given to the device in Home Assistant's own settings is not seen by the device, so the event still carries the device's own |

### Examples

```yaml
# The washer is done: a card with an icon, the usual chime, for 10 minutes.
action: esphome.kitchen_notify
data:
  message: "The washing machine is done"
  title: "Washer"
  icon: "mdi:washing-machine"
  chime: ""
  speak: ""
  tag: "washer"
  seconds: 600
```

```yaml
# Said aloud as well as shown: "Garage. The garage door has been open for 10 minutes".
action: esphome.kitchen_notify
data:
  message: "The garage door has been open for 10 minutes"
  title: "Garage"
  icon: "mdi:garage-open"
  chime: ""
  speak: "on"
  tag: "garage"
  seconds: 300
```

```yaml
# A quiet note: no chime, no words, no title, up for an hour.
action: esphome.office_notify
data:
  message: "Trash goes out tonight"
  title: ""
  icon: "mdi:trash-can"
  chime: "off"
  speak: ""
  tag: "trash"
  seconds: 3600
```

### Notifying every device

There is no "all devices" action. Each device shows what it is sent, so a script that calls every
device's action does it, and an automation calls the script once. (To say words on every other
device at once, see [Announce to the house](#announce-to-the-house); every device, a Dot included,
chimes and has Home Assistant say the text.)

```yaml
script:
  notify_techo5s:
    fields:
      message: {}
      title: {}
      icon: {}
    sequence:
      - parallel:
          - action: esphome.kitchen_notify
            data: {message: "{{ message }}", title: "{{ title | default('') }}", icon: "{{ icon | default('') }}", chime: "", speak: "", tag: "", seconds: 0}
          - action: esphome.office_notify
            data: {message: "{{ message }}", title: "{{ title | default('') }}", icon: "{{ icon | default('') }}", chime: "", speak: "", tag: "", seconds: 0}
```

### Following up

```yaml
# Somebody saw the washer card and tapped it away: nothing more to do. Nobody did in its 10 minutes:
# tell a phone. (A card with no seconds ends as expired after 12 hours at most.) The tag and the
# device pick out this card, so a notification on another device does not match.
alias: Washer card missed
triggers:
  - trigger: event
    event_type: esphome.techo5_notification
    event_data:
      event: expired
      tag: washer
      device: Kitchen
actions:
  - action: notify.mobile_app_phone
    data:
      message: "The washer finished and nobody saw it ({{ trigger.event.data.device }})"
```

## Show a picture notification

In YAML, refer to this action as `esphome.<node>_notify_picture`. For larger words over the picture, use
`esphome.<node>_notify_picture_sized`, which takes the same arguments and then `size`
(`normal`, `large` or `huge`), set out under [Reading it from across the room](#reading-it-from-across-the-room).
On a Show the caption bar grows to hold the larger message, up to a third of the screen for `large` and
more than half for `huge`; the picture shows above it. On a Spot, `size` has no effect on a picture
notification.

Puts a picture up full screen on this device, with a notification's words over it: a camera's live
view for a doorbell, a snapshot an automation saved, or any picture Home Assistant or another web
server serves. It uses the camera page, so a tap anywhere closes it, and it stays until then or until
its time runs out. It chimes, speaks, replaces and reports exactly as `notify` does (see
[Show a notification](#show-a-notification)), with `kind: picture` in its event. It takes `chime`, `speak`, `sound`, `tag` and `seconds` as set out below.

> **Good to know**
>
> **Set up `home_assistant` first.** A camera, an image entity and a Home Assistant path are fetched
> by the device itself, from Home Assistant's REST API, with the URL and long-lived access token that
> [Connect the device to Home Assistant](#connect-the-device-to-home-assistant)
> (`esphome.<node>_home_assistant`) stores. The ESPHome connection Home Assistant uses to reach the
> device carries no token the other way. Until the device has that access, from **Connect to Home Assistant** on its setup page or from
> that action, the notification still comes up, with its words, but with `hass: no access configured`
> in place of the picture. Only an `http(s)://` address on another server works without it.
>
> Home Assistant requires every argument on every call. To leave one out, pass `""` (or `0` for
> `seconds`).
>
> A camera's own sound is decided by `sound`, as on `home_show_camera_sound`: it plays over whatever
> the device is playing, the Mute/Unmute control on the page silences it, and words said with
> `speak: "on"` take the speaker for as long as they last and hand it back. A camera already up with
> its sound keeps it.
>
> A still picture does not take the page from a camera somebody is watching (one put up with
> `home_show_camera`, or from the screen): it waits for that view to end and comes up then, if its
> time has not run out meanwhile. A camera picture of the camera already up puts its words over that
> view without cutting its time short, and is not held back at night, since the camera was up anyway.
>
> `speak: "on"` needs **Allow the device to perform Home Assistant actions**, as for `notify`.
>
> A Dot has no screen. It checks the picture the same way, chimes, speaks if asked, fires the events,
> and shows nothing.

### Arguments

| Argument | Type | Accepted values | Empty / `0` means |
|---|---|---|---|
| `message` | string | Any text, up to 240 bytes; one line under the title on a Show, clipped to the screen's width, and up to two lines on a Spot. New lines and tabs become spaces. | No message line. |
| `title` | string | Any text, up to 40 bytes. Shown small, in capitals, above the message. On a Spot it replaces the camera's name at the top. | No title. A camera or image entity is then named on the page as Home Assistant names it (its friendly name). |
| `picture` | string | One of the four kinds below. Anything else fails the call with *not a camera, an image entity, a path on Home Assistant or an http(s) address*, and nothing is shown. | Not allowed. |
| `chime` | string | `"on"`, `true`, `yes` or `1` to chime; `"off"`, `false`, `no` or `0` to come up without one. Any letter case; any other text chimes. | The usual chime. |
| `speak` | string | `"on"`, `true`, `yes` or `1` to have the title and message said aloud after the chime; `"off"`, `false`, `no` or `0` to keep them to the screen. Any letter case; any other text leaves them unsaid. | Not said. A picture with no words never says anything. |
| `sound` | string | A camera's own audio, as `home_show_camera_sound` takes it: `"on"` (or `true`, `yes`, `1`) to play it, `"off"` (or `false`, `no`, `0`) to keep it silent, `"muted"` to bring it up silent with **Unmute** on the page. Any other text uses the device's setting. Only a camera Home Assistant can stream has any; a still and a Reolink camera ignore it. Never at night or in quiet hours, `"muted"` included, so the page then has no sound control. | The device's own **Camera sound** setting, off on a new device. |
| `tag` | string | Any text you choose, carried back as `tag` on this notification's events. | No tag (`""` in the events). |
| `seconds` | integer | How long it stays up, in seconds, counted from when the picture arrives (a camera that is slow to start loses none of it). At most a day. | With `0` or a negative number: a live camera stays 30 seconds, as `home_show_camera` treats `0`; a still stays until somebody taps it, with "tap to close" and no countdown, but no longer than 12 hours, then `expired`; on a Dot, until its chime and words are done. |

With neither a `title` nor a `message`, it is **the picture alone**: no name, clock or caption over it,
only "tap to close" at its foot.

The kinds of `picture`:

| `picture` | Example | Shown as | Fetched from | Needs `home_assistant` |
|---|---|---|---|---|
| A camera entity | `camera.front_door` | Live: frames one after another while it is up | `/api/camera_proxy/<entity>` on Home Assistant | Yes |
| An image entity | `image.doorbell_snapshot` | A still, fetched once | `/api/image_proxy/<entity>` on Home Assistant | Yes |
| A path on Home Assistant | `/local/snapshots/door.jpg` | A still, fetched once | Home Assistant, with the token. `/local/` is Home Assistant's `config/www` folder | Yes |
| An `http://` or `https://` address | `http://192.168.1.10:8123/local/door.jpg`, `https://example.com/porch.jpg` | A still, fetched once | Home Assistant's own address (the one `home_assistant` stores) is fetched with the token, as a path. Any other host is fetched without it, under the video player's rule (the same one, in `lib/netguard`): anything that is not `http` or `https` is refused, and so are loopback, link-local, multicast and this device's own addresses, judged on the address actually connected to, after DNS and after every redirect. A camera or NAS that needs a login must carry it in the address | Only for Home Assistant's own address |

A still that is up already, by the same `picture`, stays on the screen when the next notification
comes over it while the picture is fetched again, so a run of notifications over one picture doesn't
flicker, and a picture that changes behind one address (an image entity's newest snapshot, or a file
saved over the last) still shows its newest version.

A still is JPEG or PNG, at most 8 MB and about 12 megapixels, and is scaled to fit the screen. A picture
that cannot be fetched (not found, not a picture, too big, no `home_assistant`) still comes up with its
words, and the reason where the picture would be. A login in an address
(`user:pass@`), its query and its fragment are never shown on the screen or written to a log: they are
taken off first, even in an error.

### Examples

```yaml
# A camera: the doorbell, live, with words and said aloud, for a minute.
action: esphome.kitchen_notify_picture
data:
  message: "Someone is at the front door"
  title: "Doorbell"
  picture: camera.front_door
  chime: ""
  speak: "on"
  sound: ""
  tag: "doorbell"
  seconds: 60
```

```yaml
# The doorbell with its own sound: whoever is at the door is heard in the room, whatever the device's
# Camera sound setting says.
action: esphome.kitchen_notify_picture
data:
  message: "Someone is at the front door"
  title: "Doorbell"
  picture: camera.front_door
  chime: ""
  speak: ""
  sound: "on"
  tag: "doorbell"
  seconds: 60
```

```yaml
# The camera alone: no words, no chime, for the default 30 seconds (a live camera given 0).
action: esphome.kitchen_notify_picture
data:
  message: ""
  title: ""
  picture: camera.driveway
  chime: "off"
  speak: ""
  sound: ""
  tag: "driveway"
  seconds: 0
```

```yaml
# An image entity: a doorbell's last snapshot (many doorbell integrations provide one).
action: esphome.office_notify_picture
data:
  message: "A package was left at the door"
  title: "Delivery"
  picture: image.front_door_doorbell_snapshot
  chime: ""
  speak: ""
  sound: ""
  tag: "delivery"
  seconds: 120
```

```yaml
# A snapshot saved to Home Assistant's www folder, shown by its path. The automation saves it first
# (camera.snapshot writes config/www/snapshots/porch.jpg, which Home Assistant serves as
# /local/snapshots/porch.jpg).
- action: camera.snapshot
  target:
    entity_id: camera.porch
  data:
    filename: /config/www/snapshots/porch.jpg
- action: esphome.kitchen_notify_picture
  data:
    message: "Motion on the porch"
    title: "Porch"
    picture: /local/snapshots/porch.jpg
    chime: ""
    speak: ""
    sound: ""
    tag: "porch"
    seconds: 45
```

```yaml
# A picture on another server, fetched without Home Assistant's token. Anything the server needs to
# let the device in has to be in the address.
action: esphome.kitchen_notify_picture
data:
  message: "Tonight's radar"
  title: "Weather"
  picture: "https://example.com/radar/latest.png"
  chime: "off"
  speak: ""
  sound: ""
  tag: "radar"
  seconds: 300
```

A whole doorbell automation, which tells a phone when nobody answered:

```yaml
alias: Doorbell on the kitchen Show
triggers:
  - trigger: state
    entity_id: binary_sensor.front_door_doorbell
    to: "on"
actions:
  - action: esphome.kitchen_notify_picture
    data:
      message: "Someone is at the front door"
      title: "Doorbell"
      picture: camera.front_door
      chime: ""
      speak: "on"
      sound: ""
      tag: "doorbell"
      seconds: 60
  # Wait for it to go: tapped away (dismissed), not (expired), or taken over by a newer notification
  # (replaced), which is somebody else's doing and not an unanswered door. Waiting for any event would
  # catch its "shown" first. The tag and the device pick out this notification, not another one's.
  - wait_for_trigger:
      - trigger: event
        event_type: esphome.techo5_notification
        event_data: {tag: doorbell, device: Kitchen, event: dismissed}
      - trigger: event
        event_type: esphome.techo5_notification
        event_data: {tag: doorbell, device: Kitchen, event: expired}
      - trigger: event
        event_type: esphome.techo5_notification
        event_data: {tag: doorbell, device: Kitchen, event: replaced}
    timeout: "00:02:00"
  - if:
      - condition: template
        # Only a door nobody answered: tapped away or replaced is not.
        value_template: "{{ wait.trigger is none or wait.trigger.event.data.event == 'expired' }}"
    then:
      - action: notify.mobile_app_phone
        data:
          message: "Nobody answered the door"
```

## Show a notification with buttons

In YAML, refer to this action as `esphome.<node>_notify_buttons`.

`notify_sized` with up to three buttons along the foot of the card, like an actionable notification
on a phone. A tap on a button tells Home Assistant which one, and that ends the notification. A tap
anywhere else on the card puts it away, as on any card.

It takes every argument `notify_sized` takes, in the same order, and then `buttons` and `volume`:

| Argument | Type | Accepted values | Empty means |
|---|---|---|---|
| `buttons` | string | Up to three, split by commas or new lines. Each is `Label=id`, or `Label` alone for a button whose id is its label. A label is one line of up to 24 bytes; an id is up to 64 bytes of any text. A list with any bad button is refused whole, with the reason. | No buttons: the same as `notify_sized`. |
| `volume` | integer | How loud the chime is, in percent of the speaker's range, 1 to 100, whatever the device's volume is set to. Night, quiet hours and `chime: "off"` still keep it quiet; only [`notify_critical`](#show-a-critical-notification) sounds through those. | The usual chime: the device's volume, and never quieter than a low floor. Not silent. |

- **The tap.** It fires the [notification event](#the-event) with `event: action` and `action` set to
  the button's id. That is the notification's last event: no `dismissed` follows.
- **Night.** As any notification: no chime and no words, and it waits for a touch before it is shown.
  With **Night clock shows Next up and notifications** on, a card with buttons is not drawn on the
  night clock, which has no room for them: it waits for a touch, then shows as by day.
- **On a Spot** the face shows two lines of the message and the first two buttons.
- **A Dot** has nothing to tap. It shows the notification as `notify` does: the chime, the words if
  asked, the events.

```yaml
# The washer is done: put it on the list, or leave it.
action: esphome.kitchen_notify_buttons
data:
  message: "The washing machine is done"
  title: "Washer"
  icon: "mdi:washing-machine"
  chime: ""
  speak: ""
  tag: "washer"
  seconds: 0
  size: ""
  buttons: "Hang up later=later, Done=done"
  volume: 0
```

`notify` and `notify_sized` keep their arguments, so a card with a chime volume of its own and no buttons
is `notify_buttons` with `buttons: ""`.

```yaml
# What the tap does: wait for one of the two buttons on that card.
triggers:
  - trigger: event
    event_type: esphome.techo5_notification
    event_data:
      event: action
      tag: washer
      action: later
actions:
  - action: todo.add_item
    target:
      entity_id: todo.chores
    data:
      item: "Hang up the washing"
```

## Show a critical notification

In YAML, refer to this action as `esphome.<node>_notify_critical`.

For news somebody must not miss: water under the sink, smoke, a freezer left open. The card comes up
with buttons, as [`notify_buttons`](#show-a-notification-with-buttons), and the device rings, as an
alarm does: a repeating three-note tone, the light ring pulsing and music ducked under it.

- **It rings through the night and quiet hours**, at its own `volume`, whatever the device's volume
  is set to. It is not held for a touch.
- **The screen pulses red while it rings.** On a Show the whole screen around the card pulses and the
  card has a red edge; on a Spot a wide band along the rim pulses.
- **The screen takes its own brightness while it rings.** A screen that was off turns on, at night
  too. It goes to `brightness`, whatever auto-brightness, Dim after idle or the night light would
  give, climbing from where it was over `brightness_rise` seconds. Nothing is saved: the Brightness
  setting and the screen's light in Home Assistant stay as they were.
- **Afterwards.** Once it is quieted, the pulse stops and the screen fades back to the brightness it
  would otherwise have, over `brightness_rise` again (2 seconds at least). The card stays up, so it
  can still be read. A screen that was off when it came turns off again once the notification is
  gone: answered with a button, cleared, or run out.
- **It rings until it is quieted**, for 15 minutes at most, as an alarm does. A tap on the card off the
  buttons, the stop word, and Stop in Home Assistant quiet it.
- **Quieting leaves the card up.** Only a button answers it: the tap fires the event with
  `event: action`, and the notification ends. An automation can also take it down with
  [`notify_clear`](#take-a-notification-down), or let `seconds` run out.
- **While it rings, nothing takes its place but another critical one.** A notification that comes
  while it rings waits, the latest one only, and shows without its chime as soon as the ring stops
  (quieted, rung out or answered); one sent after that replaces the card as any notification does.
  One that is replaced while waiting reports `replaced`. A picture notification is refused while it
  rings: it is not shown, and the device's log says *a critical notification is ringing; the picture
  is not shown over it*. (Home Assistant reports the
  call as done either way, since an ESPHome action does not carry an error back.)
- **Sound.** There is no `chime` and no `speak`: the ring is the sound.
- **A Dot** has no screen and no buttons. It rings. The stop word or the action button ends the
  notification as `dismissed`, and ringing out ends it as `expired`.

| Argument | Type | Accepted values | Empty / `0` means |
|---|---|---|---|
| `message` | string | As for [`notify`](#show-a-notification). | Not allowed. |
| `title` | string | As for `notify`. Also the ring's name in the **Sounding what** sensor. | No heading text. |
| `icon` | string | As for `notify`. | No icon. |
| `tag` | string | As for `notify`. | No tag. |
| `seconds` | integer | How long the card stays, in seconds, a day at most. The ring stops after 15 minutes either way. | Until a button answers it, 12 hours at most. |
| `size` | string | `normal`, `large` or `huge`, as [`notify_sized`](#reading-it-from-across-the-room). | `normal`. |
| `buttons` | string | As for [`notify_buttons`](#show-a-notification-with-buttons). | One button, **OK** in the screen's language, with the id `ok`. |
| `volume` | integer | How loud it rings, in percent of the speaker's range, 1 to 100. | The ring volume set on the device for alarms, not silent: a critical notification always rings. |
| `volume_rise` | integer | Seconds over which the ring fades in: it starts at the device's volume at that moment (one step at least, so a device turned down to 0 is still heard) and climbs evenly to `volume`. A device already as loud as `volume` or louder rings at `volume` from the start. At most 15 minutes, the length of the whole ring. | No fade: `volume` from the first tone. |
| `brightness` | integer | How bright the screen is while it rings, in percent, 1 to 100. A Dot has no screen and ignores it. | Full brightness, not dark. |
| `brightness_rise` | integer | Seconds over which the screen climbs from its brightness at that moment to `brightness`, and over which it fades back afterwards. At most 15 minutes. | At once; the way back takes 2 seconds. |

```yaml
# A leak: ring loud, at any hour, until somebody answers.
action: esphome.kitchen_notify_critical
data:
  message: "Water under the kitchen sink"
  title: "Leak"
  icon: "mdi:water-alert"
  tag: "leak"
  seconds: 0
  size: large
  buttons: "Water off=valve_off, Seen=ok"
  volume: 80
  volume_rise: 20
  brightness: 0
  brightness_rise: 5
```

```yaml
# Somebody pressed Water off: close the valve.
triggers:
  - trigger: event
    event_type: esphome.techo5_notification
    event_data:
      event: action
      tag: leak
      action: valve_off
actions:
  - action: valve.close_valve
    target:
      entity_id: valve.main_water
```

### Like a phone's notifications

Home Assistant's phone app takes one `notify.mobile_app_*` call with `message`, `title` and `data`.
The ESPHome connection TECHO5 uses has no notify entities, so the device can't be a `notify.*`
target itself. The [Notify devices](../blueprints/script/techo5/notify_devices.yaml) script blueprint
fills that role: it takes `message`, `title`, `buttons`, `critical`, `volume`, `volume_rise`, `brightness` and `brightness_rise`, and calls the right
action on each device. What a phone notification does maps onto it like this:

| Phone app | TECHO5 |
|---|---|
| `data.actions` (`action`, `title`) | `buttons: "Title=action, ..."` |
| `mobile_app_notification_action` event | `esphome.techo5_notification` with `event: action` and `action` |
| `data.push.sound.critical: 1`, `volume` | `notify_critical`, `volume` in percent (`volume_rise` to fade it in); `brightness` for the screen |
| `data.tag` and `message: clear_notification` | `tag`, then `notify_clear` with that tag |
| `data.ttl` / timeout | `seconds` |

## Showing the entities an answer is about

An add-on with the [`answer.entities`](addon-api.md#answers-answer1) capability shows what you spoke about,
and may have switches for it: the light a voice command switched on, or the temperature you asked for.
There is nothing to set up. It takes:

- the add-on on the device, and the device signed in to Home Assistant ([setup](setup.md));
- the entity exposed to Assist;
- a sentence Home Assistant knows, in its language or the one set on the device, such as "turn on the
  kitchen light" or "which lights are on".

That holds whether Home Assistant or a language model answers: the device asks Home Assistant what its
own sentences make of the words, which carries nothing out, and shows those entities as the reply begins.
With **Send voice text** off, it does not ask.

### Optional: a script for free phrasings

With a language model, a script covers what those sentences miss ("it's too dark in here") and follow-up
questions that name nothing. The
[Show what an answer is about](../blueprints/script/techo5/show_answer.yaml) blueprint is one:

1. Import the blueprint.

   [![Import](https://my.home-assistant.io/badges/blueprint_import.svg)](https://my.home-assistant.io/redirect/blueprint_import/?blueprint_url=https%3A%2F%2Fgithub.com%2FHuskerMinion%2Ftecho5%2Fblob%2Fmain%2Fblueprints%2Fscript%2Ftecho5%2Fshow_answer.yaml)

2. Create a script from it and leave every input empty: empty **Devices** means every TECHO5 device.
3. Save it under the name `show_on_screen`, with this description in the save dialog (the dialog leaves it
   empty, and the assistant decides by it):

   ```text
   Shows devices and readings on the screen of the device spoken to. Call it after switching something and whenever asked for a state or a reading, then answer.
   ```

4. Expose it to Assist: in the script's **Settings**, **Voice assistants**.
5. Add this to the assistant's instructions:

   ```text
   When you switch something or are asked for a state or a reading, also call the tool script__show_on_screen with the names involved (or area and kind for a reading), then answer. Do not mention the tool.
   ```

A call to a device without the action stops the script, and the devices after it are not called. If one of
yours runs an older release without it, choose the others under **Devices**.

The script also finds entities that are not exposed to Assist; add any you do not want on the screen under
**Never show**. A sentence Home Assistant knows can still show them.

### The action

`esphome.<node>_show_entities` is what the script calls; automations can too. Where it comes in a voice
turn, its entities are shown instead of the ones from the sentence. Every device has it (one on an older
release may not).

| Argument | Type | What it is |
| --- | --- | --- |
| `entity_ids` | string | Up to 12 entity ids, separated by commas. Only [certain kinds](addon-api.md#what-is-told) are passed on; cameras, people, calendars and motion sensors never are. |
| `turn` | string | Empty: show them now, on this device. Anything else, such as `{{ context.id }}`: show them only if this device is in a voice turn, or ended one in the last 3 seconds. |
| `seconds` | integer | How long to show them, up to 60. 0 is 20 seconds. |

## Take a notification down

In YAML, refer to this action as `esphome.<node>_notify_clear`.

Takes a notification down before its time, when the news is over: the messages have been heard, the
washer has been emptied, somebody opened the door on another device. It works for both kinds, a card
and a picture, and takes a picture's camera view down with it. It stops a critical notification's
ring, and takes down a notification waiting behind a critical one too. The notification reports
`cleared`.

| Argument | Type | Accepted values | Empty means |
|---|---|---|---|
| `tag` | string | The `tag` the notification was sent with. Only a notification with this tag is taken down, so clearing the messages never takes down the doorbell. | Whichever notification is up. |

Nothing up, or one with another tag, is not an error: the call does nothing, since the notification
may have been tapped away or run out already. A note or an alert of the device's own (a calendar's
meeting, for one) is not taken down; a tap or its time ends it. A Dot takes the call too, so a script
that clears every device does not fail on one.

```yaml
# The new messages have been heard: take their card down on the kitchen Show.
action: esphome.kitchen_notify_clear
data:
  tag: "messages"
```

## Choose the calendars shown

In YAML, refer to this action as `esphome.<node>_calendar_sources`.

Chooses which of Home Assistant's calendars this device shows, for its calendar page and event
pop-ups. Each device keeps its own: one on a desk can show its owner's calendar, one in a kitchen the
family's. Screen devices only. The calendars come from whatever Home Assistant connects to - Google
Calendar, iCloud through CalDAV, an Outlook calendar through Microsoft 365 or a published link, its
own Local Calendar - so no calendar password is ever on a device. Needs `home_assistant` set up first.

### calendars (Required)

*string*

Calendar entities, separated by commas, in the order to show them. Empty shows no calendar.

```yaml
action: esphome.office_calendar_sources
data:
  calendars: calendar.family, calendar.work
```

**Reading them back.** Two text sensors in the device's diagnostic entities, **Calendars shown** and
**Calendars that pop up**, list the calendar entities now chosen, separated by commas, whichever way
they were set (the screen, the setup page or these actions). They read `none` for an empty list, and a
list too long for a state (255 characters) is cut at a whole entity and ends with `+N more`. The pop-up
sensor lists every shown calendar while none is picked. They are read-only.

## Show the calendar

In YAML, refer to this action as `esphome.<node>_calendar_show`.

Opens the calendar page on a Show, as a tap on the date under the clock does: on this month, or on
the view its **Opens on** setting names. The page
shows the month with each day's events on it; a tap on a day lists its events, and a tap on an event
opens its details. It closes after two minutes untouched, or with Done. At night it lights a screen
the night has put out, at the night light's level (or at half brightness with no night light), and
shows over the red night clock; the night comes back once the page closes. A screen somebody turned
off stays off: the action still works, and the page is there if the screen is turned on before it
closes. Fails on a device that shows no calendar (choose one with `calendar_sources`, or Settings,
General, Calendars). No arguments.

```yaml
action: esphome.office_calendar_show
```

## Choose the to-do lists shown

In YAML, refer to this action as `esphome.<node>_todo_lists`.

Chooses which of Home Assistant's to-do and shopping lists this device shows, on the To-do tab of its
drawer. Each device keeps its own: the kitchen can show the shopping list and a desk the chores.
Screen devices only (the Show, the Skylight and the Panel app show the tab). Any `todo.` entity works:
the Shopping List integration, Local To-do, Google Tasks, Todoist. Off until a list is chosen. Needs
`home_assistant` set up first. A tap on an item on the tab marks it done in Home Assistant.

With the voice assistant that answers without Home Assistant, the lists chosen here are also the ones
it adds to and reads out ("add milk to the shopping list"). With Home Assistant's Assist as the voice
assistant you don't need this for that: Assist handles its lists itself.

### lists (Required)

*string*

To-do list entities, separated by commas, in the order to show them. Empty shows none, and takes the
To-do tab away.

```yaml
action: esphome.kitchen_todo_lists
data:
  lists: todo.shopping_list, todo.chores
```

## Show the to-do lists

In YAML, refer to this action as `esphome.<node>_todo_show`.

Opens the drawer on its To-do tab on a Show, Skylight or Panel app, as a swipe in from the right
edge and a tap on the tab do. A tap on the screen outside the drawer, or its close button, puts it
away. At night it lights a screen the night has put out, at the night light's level (or at half
brightness with no night light), and the drawer shows over the red night clock until it is closed. A
screen somebody turned off stays off. Fails on a device that has no list chosen (choose them with
`todo_lists`, or on the setup page's Screen tab). No arguments.

```yaml
action: esphome.kitchen_todo_show
```

## Show the forecast or the rain map

In YAML, refer to these actions as `esphome.<node>_weather_show` and `esphome.<node>_radar_show`.

`weather_show` opens the forecast page on a Show, as a tap on the weather on the home screen does;
`radar_show` opens the rain map, as the page's Radar button does. The button turns between the two,
a tap anywhere else puts the page away, and it closes on its own after 30 seconds. Either one takes
the place of an open weather alert page, and of the calendar. At night it lights a screen the night
has put out, at the night light's level (or at half brightness with no night light), and shows over
the red night clock; the night comes back once the page closes. A screen somebody turned off stays
off: the action still works, and the page is there if the screen is turned on before it closes. Fails
on a device set to no weather (choose a source with `home_weather`, the "Weather source" select, or
Settings, General, Weather). No arguments. For a dashboard card that opens the page on whichever
device it is tapped on, see [Weather](dashboards.md#weather) in the dashboards guide.

```yaml
action: esphome.office_weather_show
```

```yaml
# A storm warning: the rain map up on the kitchen Show.
action: esphome.kitchen_radar_show
```

## Show the music library

In YAML, refer to this action as `esphome.<node>_library_show`.

Opens Music Assistant's library on a Show, Skylight or Panel app, over the dashboard, as a card that
navigates to `#techo5-library` does (see [Music library](dashboards.md#music-library)). It plays on
this device, as a card that names no media player does. It takes the place of the forecast, the rain
map and the calendar, and closes them. The dashboard behind it goes back to the clock after
**Dashboard returns to the clock after**, as one opened by hand does; **Done** closes the library and
leaves the dashboard.
Playing something from it closes the library for Now Playing, as it does when a card opened it. At night it lights a screen
the night has put out, at the night light's level (or at half brightness with no night light), and
shows over the red night clock, its buttons working as by day; the night comes back once the library
closes. A screen somebody turned off stays off.

Fails, and leaves the screen as it was, when Music Assistant isn't set up on the device (the setup
page, **Sound**, **Music Assistant**), when the **Dashboard** setting is not **Drawn** or **Tessera**
(the library is drawn over the dashboard, so it isn't there with **Streamed** or **Off**), or for a
tab it doesn't know. The Echo Spot and the Echo Dot have no music library, so they don't offer this
action.

### tab (Can be empty)

*string*

The tab the library opens on: `artists`, `albums`, `playlists`, `tracks`, `radio`, `podcasts`,
`audiobooks`, `favorites`, `recent`, `queue` or `browse`. Singular works too (`playlist`), in any
case. Empty is the first tab, **Artists**. The search isn't one: it opens the on-screen keyboard.
Home Assistant requires the argument, so pass `""` for the first tab.

```yaml
action: esphome.kitchen_library_show
data:
  tab: playlists
```

For a spoken request, use a sentence trigger. This automation opens the kitchen Show's library on its
first tab for "show my music library", and on the tab asked for with "show my playlists" or "show my
albums". Each trigger's `id` is the tab it opens:

```yaml
triggers:
  - trigger: conversation
    command:
      - "show [my] [music] library"
    id: library
  - trigger: conversation
    command:
      - "show [my] playlists"
    id: playlists
  - trigger: conversation
    command:
      - "show [my] albums"
    id: albums
actions:
  - action: esphome.kitchen_library_show
    data:
      tab: "{{ '' if trigger.id == 'library' else trigger.id }}"
  - set_conversation_response: "Here's your music."
```

With several screens, give each its own automation with its own action, so the library opens on the
screen you are talking to.

## Choose the calendars that pop up

In YAML, refer to this action as `esphome.<node>_calendar_popup_sources`.

With **Event pop-ups** on, an event coming up shows over the screen: a timed event a while before it
starts (the **Pop up** select, a quarter hour by default), an all-day event once in the morning, as
the night hours end. At night and in quiet hours it makes no sound and does not light a dark screen.
A tap takes it down here and on every other Show in the house with the same event up or still to
come, matched by its start and its title; that needs the same **house word** on each, as reminders
do. Each pop-up fires an `esphome.techo5_calendar` event with `event: popup`, `summary`, `calendar`,
`start` and `device`. This action chooses which of the device's calendars pop up. A Show only.

### calendars (Required)

*string*

Calendar entities, separated by commas. Empty is every calendar the device shows.

```yaml
action: esphome.office_calendar_popup_sources
data:
  calendars: calendar.family
```

## Set the night hours

In YAML, refer to this action as `esphome.<node>_screen_night_hours`.

Sets when the night starts and ends on a Show or a Spot: the hours the screen goes dark, or down to
its night light or night clock, by itself. Any times, to the minute, and the night may cross midnight. The same can be set on
the screen (Settings, Display, Night hours, Custom) and with the **Night hours**, **Night starts**
and **Night ends** selects, which offer quarter hours.

### start (Required)

*string*

When the night starts, in 24-hour time: `19:00`.

### end (Required)

*string*

When it ends: `09:30`. Both empty turns the night off (on a Spot too: it does not go back to 10 PM to
7 AM).

```yaml
action: esphome.office_screen_night_hours
data:
  start: "19:00"
  end: "09:30"
```

## Set the weekend's night hours

In YAML, refer to this action as `esphome.<node>_screen_weekend_night_hours`.

Gives the weekend its own night hours on a Show or a Spot: the nights that end on a Saturday or a
Sunday morning, so Friday's and Saturday's nights. A night that crosses midnight starts the evening
before, so `23:30` to `09:30` starts Friday at 11:30 PM and ends Saturday at 9:30 AM; Sunday evening
is a weeknight's again. The same can be set with the **Weekend night starts** and **Weekend night
ends** selects.

### start (Required)

*string*

When the weekend's night starts, in 24-hour time: `23:30`.

### end (Required)

*string*

When it ends: `09:30`. Both empty makes the weekend's nights the same as every other night.

```yaml
action: esphome.office_screen_weekend_night_hours
data:
  start: "23:30"
  end: "09:30"
```

### Turning the night on from an automation

A Show or a Spot also has a **Night mode** switch, on while it is night. Turn it on or off from an automation,
a "house to sleep" scene for example, to start or end the night now. With night hours set, the switch
holds until the hours next start or end the night, then the hours take over again. To leave the night
to Home Assistant entirely, set **Night hours** to **Controlled by Home Assistant**: the hours are then
ignored and it is night only while the switch is on. If the device has been without Home Assistant for five
minutes, it goes by the hours you set before, if there are any, until Home Assistant is back.

```yaml
action: switch.turn_on
target:
  entity_id: switch.office_night_mode
```

## Point the device at a dashboard server

In YAML, refer to this action as `esphome.<node>_dashboard_server`.

Where the dashcast server is, for a streamed dashboard, and the key it asks for. The same can be set
on the device's setup page, which is easier for a long key. See [Dashboards](dashboards.md).

### address (Required)

*string*

The server's address and port, like `192.168.1.20:9555`.

### key (Required)

*string*

The key the server was started with (`DASHCAST_KEY`).

## Choose the dashboard shown

In YAML, refer to this action as `esphome.<node>_dashboard_path`.

Which dashboard the screen shows, as its path in Home Assistant's address bar. The device's
**Dashboard to show** list sets the same thing, and is usually easier. See [Dashboards](dashboards.md).

### path (Can be empty)

*string*

`lovelace/0`, `dashboard-kitchen/lights`, `energy`, … Empty is the Rooms dashboard when drawn, and
the default dashboard when streamed.

## Show or hide the dashboard

In YAML, refer to these actions as `esphome.<node>_dashboard_show`, `esphome.<node>_dashboard_show_view`
and `esphome.<node>_dashboard_hide`.

`dashboard_show` takes no arguments and puts the device's saved dashboard up in its saved **Dashboard**
mode (which must not be **Off**), the same as swiping it in (on a Spot, the Dashboard item in the ring
menu). It stays up until `dashboard_hide`, a swipe or "go home" takes it down — it doesn't time out
after **Dashboard returns to the clock after** (10 minutes unless changed). If the settings, a camera
or a call has the screen, the dashboard comes up once they're done.

`dashboard_show_view` opens a specific `path` and/or `mode` (`drawn`, `streamed` or `tessera`)
**without changing the saved Dashboard setting or path** (and without writing to the device's
storage). Only one dashboard renderer runs at a time: opening the view closes whichever renderer was
up, and leaving it closes it again and restores the saved mode. A mode the device does not offer
(such as `tessera` on a Spot), `streamed` with no dashcast server set, or a mode that isn't one of
the three is refused and leaves whatever is on the screen untouched. The reason is in the device's
log; Home Assistant shows the action as run, as it does for every ESPHome action.

When `mode` differs from the saved **Dashboard** setting (and the saved setting is not **Off**),
the view opens as a **secondary view**:

- **Two-level swipe:** swiping in from the left edge (or tapping the dashboard handle; on a Spot,
  picking **Clock** in the ring menu) closes the secondary view and returns to the saved mode's
  dashboard first (on the path it was on before the secondary view opened). A second swipe then goes
  back to the clock as usual.
- **`dashboard_hide`, "go home" and the timeout:** `dashboard_hide`, saying "go home", and leaving
  the view untouched for **Dashboard returns to the clock after** all end the secondary view too and
  go straight back to the clock.
- **One level only:** calling `dashboard_show_view` with `mode` again while a secondary view is open
  replaces that secondary view rather than stacking another level on top.
- **When saved mode is Off:** `dashboard_show_view` with `mode` still opens that view, and a single
  swipe goes straight back to the clock.

### path (`dashboard_show_view`, can be empty)

*string*

The dashboard view to open, as in Home Assistant's address bar (`dashboard-example/second-view`,
`lovelace/0`, `energy`, or `web:Status` for a dashcast web page). Pass `""` to use the device's
saved **Dashboard to show** path.

### mode (`dashboard_show_view`, can be empty)

*string*

`drawn`, `streamed` or `tessera` to open the view in that mode without changing the saved setting.
Pass `""` for the device's saved **Dashboard** mode. Home Assistant requires both arguments on every
`dashboard_show_view` call, so pass `""` for whichever one you leave out.

`dashboard_hide` goes back to the clock (ending any secondary view too). With **Dashboard when
idle** on, the clock stays for 2 minutes, then the dashboard comes back, the same as swiping it
away.

For example, show a Now Playing dashboard while a speaker plays:

```yaml
triggers:
  - trigger: state
    entity_id: media_player.living_room_sonos
    to: playing
    id: playing
  - trigger: state
    entity_id: media_player.living_room_sonos
    from: playing
    for: "00:05:00"
    id: stopped
actions:
  - if:
      - condition: trigger
        id: playing
    then:
      - action: esphome.office_dashboard_show
    else:
      - action: esphome.office_dashboard_hide
```

A button on a Drawn dashboard can open a single Streamed (or Tessera) view directly with no Home
Assistant script in between — for example, a Mushroom button calling `dashboard_show_view` with
`path` and `mode`:

```yaml
type: custom:mushroom-template-card
primary: Energy
icon: mdi:solar-power
tap_action:
  action: perform-action
  perform_action: esphome.office_dashboard_show_view
  data:
    path: dashboard-example/second-view
    mode: streamed
```

## Press a deck button

In YAML, refer to this action as `esphome.<node>_deck_press`.

Does what a TECHO5 Deck button does, as if it were pressed on the screen: an automation can switch
an OBS scene or start the stream with it. Show only. See [TECHO5 Deck](deck.md).

### page (Required)

*integer*

The page, counting from 1.

### button (Required)

*integer*

The button on that page, counting from 1, row by row: on a 4-across deck the second row starts at 5.

## Play a video

In YAML, refer to this action as `esphome.<node>_play_video`.

Plays a video full screen, with its sound, in place of any video already playing. On the Show, Spot, Skylight Calendar and Panel app,
and only while the **Video** switch is on. See [Video](video.md).

### url (Required)

*string*

An `http://` or `https://` address: MP4, MKV, MPEG-TS or HLS, best as H.264 at 720p or less. Other
kinds of address (files, `rtsp://`) are refused.

### title (Required)

*string*

What the screen and the **Video title** sensor call it. `""` for none: they show the address's host
instead.

```yaml
action: esphome.office_play_video
data:
  url: "http://192.168.1.20:8096/Videos/clip.mp4"
  title: "Front door"
```

## Stop, pause or carry on a video

In YAML, refer to these actions as `esphome.<node>_stop_video`, `esphome.<node>_pause_video` and
`esphome.<node>_resume_video`. They take nothing, and do nothing when no video is playing. Stop also
takes down a DLNA video's question on the screen.

```yaml
action: esphome.office_stop_video
data: {}
```

## Name what plays next

In YAML, refer to this action as `esphome.<node>_media_title`.

Names the next `media_player.play_media` on the device's media player, for the player screen and the
**Now playing** sensors. Home Assistant's `play_media` sends only the address, so without it the screen
names the device's own playback as the radio, with the last station's song, or not at all. A recording
off an answering machine, say, then shows as "Message from Alex", "today 14:12", "Answering machine".

- It names only the next `play_media` that is not an announcement, once: the one after it has no name
  again. A station, a phone over Bluetooth or Music Assistant starting first drops the name unused.
- The name waits 60 seconds for its `play_media`, so call this right before it. One that comes later
  is not named, nor is anything after it.
- The name stays for as long as that track is on the player, paused too (`media_player.media_stop`
  pauses), and goes when it ends, is stopped for good or something else plays.
- Without it, `play_media` is named as before.

### title (Required)

*string*

The name, shown large. `""` names nothing and drops a name given before.

### subtitle (Can be empty)

*string*

A second line under it, such as when it was recorded.

### source (Can be empty)

*string*

Where it comes from, shown where "Radio" or "Bluetooth" would be. `""` shows the screen's own word for
it ("Playback"); the **Now playing source** sensor reads `Playback`.

```yaml
- action: esphome.office_media_title
  data:
    title: "Message from Alex"
    subtitle: "today 14:12"
    source: "Answering machine"
- action: media_player.play_media
  target:
    entity_id: media_player.office
  data:
    media_content_id: "media-source://media_source/local/message.wav"
    media_content_type: music
```

## Choose the weather shown on the idle screen

In YAML, refer to this action as `esphome.<node>_home_weather`.

Sets which weather forecast the device's clock/idle screen shows. Screen devices only. Needs
`home_assistant` set up first, or no forecast will show.

### entity (Can be empty)

*string*

A `weather.*` entity to show, `default` (or left blank) for Home Assistant's own forecast
(`weather.forecast_home`, the one set up automatically for the home's location), or `none` to show
no weather at all. Matching is case-insensitive.

```yaml
action: esphome.office_home_weather
data:
  entity: weather.forecast_home
```

## Show chips along the foot of the clock

In YAML, refer to this action as `esphome.<node>_home_glance`.

Sets the glance strip: Home Assistant entities shown as chips (a pill with the entity's icon and a
short line) along the foot of the clock page, each only while it has something to say. The Echo Show
only; the Spot and the Dot don't have it. The list persists and the device follows the entities itself, so a chip comes and goes with its
entity's state and nothing has to be sent again. A value that leaves the chips as they were
does not redraw the screen. The text size of the chips is the Glance chip size setting, on the screen
and in Home Assistant: Automatic, Small or Tiny. While the music strip is up the chips are hidden,
unless Chips while music plays is set to Above the strip.

What each entity shows:

- **Off, idle, closed, locked, empty, zero (`0`, `0.0`), `unknown` or `unavailable`**: nothing.
- **A switch-like entity** (`binary_sensor`, `input_boolean`, `switch`, `light`, `lock`, `cover`, …)
  that is on or open: its name.
- **A number**: its name, the value and the unit ("Kitchen 21.5°C").
- **Anything else**: the state itself, which is how a template sensor made for the strip reads
  ("Washer done", "6:00 PM: water the plants"). A state name reads as words: `not_home` shows as
  "Not home".

The icon is the entity's own, or one for its domain. Chips that don't fit are left for when there is
room, in the order given. A running timer or the music strip takes the foot of the page instead.

> **Good to know**
>
> A number's chip shows its value, so the screen redraws every time the value changes. A power or
> energy sensor that reports every few seconds redraws the clock page every few seconds. For those,
> make a template sensor that says only what matters ("Washer running", or nothing) and put that in
> the list instead.

### entities (Required)

*string*

The entities, comma separated, in the order to show them: up to 8, and each once (a repeat and any
past the eighth are left out). Empty takes the strip away.

```yaml
action: esphome.office_home_glance
data:
  entities: input_boolean.guest_mode, sensor.washer_status, binary_sensor.front_door
```

## Wire up the radio page

In YAML, refer to this action as `esphome.<node>_home_radio`.

Configures the device's Radio page: which stations it lists, what plays them, and what shows as
"now playing". Screen devices only; the change takes effect the next time the device reconnects.

Sample scripts, for stream addresses, Radio Browser and TuneIn stations, are under
[Radio](radio.md).

> **Good to know**
>
> - Favorites (`stations`) play through the script in `service`, which the device calls over its
>   ESPHome connection, not through `home_assistant`. That needs **Allow the device to perform Home
>   Assistant actions** turned on in the device's ESPHome entry (Configure). Without it, picking a
>   favorite starts nothing, and after a few seconds the screen says Home Assistant didn't start the
>   stream (see [Radio](radio.md)).
> - The Radio Browser stations near your home, shown alongside your favorites, come through
>   `home_assistant` and its Radio Browser integration. Without either, the device asks
>   radio-browser.info itself, for stations near the place set on its setup page (or Home
>   Assistant's location), and plays them itself.
> - Call this once. The device keeps the wiring, and follows the entities from then on; call it again
>   only to change something. Every argument goes in the call, as `""` for the ones you leave out.
> - The device only reads `now`. Your play script, or an automation, has to set it to the station's
>   name each time one starts. When the device cannot name a stream itself, which is most of the
>   time, it is the name shown while a station plays and the name the player's star saves.
> - The star on the player calls a script named `script.radio_favorite_add_station`, with one field,
>   `station`, through `home_assistant`. There is an example under
>   [The star](radio.md#the-star).

### stations (Can be empty)

*string*

A comma-separated list of `input_select` entities, each one a station or preset to offer on the
Radio page. Up to 20.

### now (Can be empty)

*string*

An entity whose state names whatever is currently playing, shown on the Radio page and the idle
screen while it's live. For a station no service knows, its `media_title`, `media_artist`,
`media_album_name` and `entity_picture` attributes can carry the song and cover: see
[Show what's playing](radio.md#show-whats-playing).

### service (Can be empty)

*string*

The script or action that actually plays a station when one is picked on the device.

### field (Can be empty)

*string*

The name of the argument `service` expects the chosen station in. Defaults to `station` if left
blank.

### speaker_field (Can be empty)

*string*

The name of the argument `service` expects this device's media player in. Defaults to `speaker` if
left blank.

### speaker (Can be empty)

*string*

This device's own `media_player.*` entity, passed to `service` in `speaker_field` so the script
knows which speaker to target.

```yaml
action: esphome.office_home_radio
data:
  stations: input_select.office_radio_stations
  now: sensor.office_radio_now_playing
  service: script.play_radio_station
  field: station
  speaker_field: speaker
  speaker: media_player.office
```

## Name the station that plays next

In YAML, refer to this action as `esphome.<node>_media_station`.

Tells the device that the next `media_player.play_media`, within a minute, is a radio station, by
its name. Home Assistant sends every stream through its own converter, which keeps neither the
station's address nor its name, so a station started by a voice command or an automation shows as
"Radio" with no logo. Named this way, it shows as one tapped on the Radio page does: the station's
name and logo, and the song where the station tells it.

- The name is looked up on Radio Browser, as for a tapped station, so give the name the station goes
  by there.
- It names only the next `play_media`; one that comes more than a minute later is not named.
- `""` drops a name not yet used.

### name (Required)

*string*

The station's name.

```yaml
- action: esphome.office_media_station
  data:
    name: "SWR3"
- action: media_player.play_media
  target: { entity_id: media_player.office }
  data:
    media_content_id: "media-source://radio_browser/<stationuuid>"
    media_content_type: music
```

## Play rain sounds by voice

The device makes sounds of its own to fall asleep to, rain among them: the **White noise layer 1**
and **White noise layer 2** selects ([Sleep sounds](setup.md#5-music)), with nothing to stream or host.
It also leaves "play the sounds of rain" alone, so the sentence isn't taken as a weather question,
and names a sound file on the now-playing page. For a recording or a stream instead, the sound comes
from Home Assistant: this automation plays a free online rain stream on the TECHO5 device that heard
the sentence, so there is no file to host. Add it in
Settings > Automations & scenes > Create automation > Edit in YAML.

```yaml
alias: TECHO5 - rain sounds by voice
triggers:
  - trigger: conversation
    command:
      - "play [the] sound[s] of rain"
      - "play rain [sounds]"
actions:
  - variables:
      speaker: >-
        {{ device_entities(trigger.device_id) | select('match', 'media_player\.') | first
           if trigger.device_id is not none else '' }}
  - if: "{{ not speaker }}"
    then:
      - set_conversation_response: "Say that to the speaker you want the rain on."
      - stop: No speaker heard it
  - action: media_player.play_media
    target:
      entity_id: "{{ speaker }}"
    data:
      media_content_type: music
      media_content_id: https://maggie.torontocast.com:2020/stream/natureradiorain
  - set_conversation_response: "Playing rain."
mode: single
```

"Stop" ends it like any other music. To play a recording of your own instead, put the file in
Home Assistant's `www` folder (inside its config folder) and use
`http://<home-assistant-address>:8123/local/<file>.mp3` as `media_content_id`; the now-playing
page shows the file's name. A long recording works best, since a file stops when it ends.

## Center the rain map and weather alerts somewhere else

In YAML, refer to this action as `esphome.<node>_home_location`.

The rain map and the weather alerts are centered on Home Assistant's home. A device that lives
somewhere else, with family in another town, can be given a zone of its own instead: create the zone in
Home Assistant (**Settings → Areas, labels & zones → Zones**), then give its entity here. Screen devices
only. Set its weather with [`home_weather`](#choose-the-weather-shown-on-the-idle-screen) as well, for
a forecast for the same place.

### zone (Required)

*string*

A `zone.*` entity, or empty (or `home`) for Home Assistant's home again. A zone Home Assistant doesn't
know leaves the rain map and alerts saying the location isn't known, rather than showing home's.

```yaml
action: esphome.office_home_location
data:
  zone: zone.cabin
```

## Set the slideshow's photo source

In YAML, refer to this action as `esphome.<node>_home_slideshow`.

Sets the Home Assistant media source the idle-screen slideshow shows photos from — the same setting
as the screen's own folder picker. Screen devices only. Whether the photos show behind the ordinary
clock (Background mode) or take over the whole screen after a wait (Screensaver mode), and options
like shuffle, subfolders and time per photo, are set separately as entities
(`select.<node>_slideshow`, `switch.<node>_slideshow_shuffle`, `number.<node>_slideshow_time_per_photo`,
and so on), not by this action. Needs `home_assistant` set up first, or no photos will show. The
screensaver is put up and taken down by two buttons, `button.<node>_show_screensaver` and
`button.<node>_hide_screensaver`; [the slideshow setup](setup.md#2-photos) has an automation
that runs it only when asked.

### source (Required)

*string*

A Home Assistant media source ID — the same ID browsing a media source in Home Assistant returns
for a folder (an Immich album, a network share, or anything else `media_source` can browse), e.g.
`media-source://media_source/local/Photos`. An empty value clears the source, so nothing is shown
whatever mode is selected.

```yaml
action: esphome.office_home_slideshow
data:
  source: "media-source://media_source/local/Photos"
```

The source that is already showing, given again, reads it again: the device gathers its photos afresh
(subfolders too, unless **Include subfolders** is off) and shows the next photo from the new list
within half a minute, without clearing the source first. The photo up stays on the screen until the
next one is ready, so the screen does not go dark in between. This works the same for a Home
Assistant folder, an Immich album or library, and the device's own photos. Use it after something
outside fills or changes the folder; on its own the device reads the list again every hour.
A slideshow in order carries on from the photo up when it is still in the folder. Given again while
the photo the last re-read brought up is still showing, the folder is read again but that photo
keeps its time, so a script that asks after each photo it copies in changes the photo once, not each
time.

An automation that reads the folder again once a script has put new photos in it and said so over
MQTT:

```yaml
triggers:
  - trigger: mqtt
    topic: photos/ready
actions:
  - action: esphome.office_home_slideshow
    data:
      source: "media-source://media_source/local/Photos"
```

### Entities, multiple sources, memories, and updating several Shows at once

Screen devices also expose these entities alongside `sensor.<node>_slideshow_folder`:

- `text.<node>_slideshow_source` (**Slideshow source**, configuration): the primary source ID directly. Setting it has the same effect as calling `home_slideshow` (and sending the current source again rescans it).
- `text.<node>_slideshow_extra_sources` (**Slideshow extra sources**, configuration): comma-separated additional source IDs gathered alongside the primary source into one shared slideshow. Longer lists are kept from the setup page under **Screen → Photo source** (**Add this folder too**): when the stored list exceeds Home Assistant's 255-character text limit, the entity shows as much as fits ending with `…` and ignores Home Assistant echoing that shortened value back.
- `text.<node>_slideshow_exclude` (**Slideshow exclude**, configuration): comma-separated folder paths to leave out of each source's walk. Changing it saves and rescans right away. Home Assistant limits `text` entities to 255 characters; longer lists are kept from the setup page under **Screen → Photo source** — when truncated with `…`, an echoed shortened value from Home Assistant is ignored so the full list is never cut down.
- `switch.<node>_slideshow_on_this_day` (**Slideshow on this day**, configuration): enables "On this day" memories with collages (first run after 05:00 local time and about once an hour, using dates from filenames, folder paths, or Immich listings without opening image files).
- `sensor.<node>_slideshow_scan` (**Slideshow scan**, diagnostic): what the last completed scan found across all configured sources — total photos seen, folders walked, folders left out (excluded, hidden, and NAS system folders), and when it finished (for example, `8,412 photos in 212 folders, 3 folders left out, scanned 14:05`).

Long-pressing a slideshow photo on the screen opens a sheet to **Hide this photo** or **Hide this folder** (moving on at once and skipping it in future scans); hidden items are listed and can be unhidden on the setup page under **Screen → Photo source**.

**Exclude rules:**

- Paths are relative to each configured source, separated by `/` (leading and trailing slashes are ignored).
- Matching is case-insensitive.
- `*` acts as a wildcard within a single path segment (for example `*/Raw`, `2020/*_tmp`, or `Private*`).
- Excluding a folder excludes everything under it; the scan does not descend into excluded or hidden folders.

**NAS system folders skipped automatically:** Synology, QNAP, and OS bookkeeping folders are always skipped during the walk without needing an exclude rule: `@eaDir`, `#recycle`, `#snapshot`, `.@__thumb`, `@Recycle`, `@Recently-Snapshot`, `$RECYCLE.BIN`, `.Trash`, `.Trashes`, `.Trash-*`, `lost+found`, `.snapshot`, `.snapshots`, and `@ShareBin`.

Each Show keeps its own `slideshow_source` and `slideshow_exclude` values. To apply the same source and exclude list to several Shows at once, call `text.set_value` on all of them in a script:

```yaml
script:
  set_house_slideshow:
    alias: Set slideshow on all Shows
    sequence:
      - action: text.set_value
        target:
          entity_id:
            - text.office_slideshow_source
            - text.kitchen_slideshow_source
            - text.living_room_slideshow_source
        data:
          value: "media-source://media_source/photos/."
      - action: text.set_value
        target:
          entity_id:
            - text.office_slideshow_exclude
            - text.kitchen_slideshow_exclude
            - text.living_room_slideshow_exclude
        data:
          value: "Private, Receipts, */Raw"
```

## List saved voice recordings

In YAML, refer to this action as `esphome.<node>_recordings`.

Returns the IDs of the voice-turn recordings currently kept on the device, most recent first, so
Home Assistant can offer them for playback. The device keeps 0–10 of them per assistant (set with
the **Recordings kept** number of each assistant; off by default). This action answers with data — call it with
a `response_variable` rather than as a plain fire-and-forget action.

Takes no parameters.

```yaml
action: esphome.office_recordings
response_variable: recent
```

## Fetch a saved voice recording

In YAML, refer to this action as `esphome.<node>_turn_audio`.

Fetches one saved recording's audio as base64-encoded WAV, by an ID from `recordings`. A clip larger
than about 32 KiB of base64 comes back split into pages — check the response for how many pages
there are and call again for each one. This action answers with data; call it with a
`response_variable`.

### id (Required)

*string*

One of the recording IDs `recordings` returned.

### page (Can be 0)

*integer*

Which page of the audio to fetch, starting at 0. Defaults to 0.

```yaml
action: esphome.office_turn_audio
data:
  id: "{{ recent.ids[0] }}"
  page: 0
response_variable: clip
```

## List saved wake word clips

In YAML, refer to this action as `esphome.<node>_wake_clips`.

Returns the wake word clips kept on the device, newest first, with what the detector made of each.
Clips are only kept while the device's **Keep wake clips** switch is on (off by default; see
[Wake word clips](setup.md#wake-word-clips)); while it is off, this action and `wake_clip_audio`
answer with an error. Each entry has:

- `id`: what to pass to `wake_clip_audio`.
- `kind`: `wake` (a wake not taken as a mistake within 30 seconds), `mistake`, `noise` or `nearmiss`.
- `at`: when, in UTC.
- `slot`: which assistant's wake word, 1 or 2.
- `model`: the wake word model's ID.
- `score`: the highest score the word reached.
- `cutoff`: the threshold it was judged against.
- `sent_at`: when it was uploaded to a trainer, in UTC, once it has been (see
  [Sending clips to a trainer](setup.md#sending-clips-to-a-trainer)).
- `send_failed`: the status a trainer refused it with for good.

The answer lists 50 clips at a time; `pages` says how many pages there are and `total` how many clips.
This action answers with data; call it with a `response_variable`.

### kind (Required)

*string*

Only this kind of clip: `wake`, `mistake`, `noise` or `nearmiss` (`near miss`, as **Wake clips by
kind** writes it, works too). An empty string lists every kind.

### page (Required)

*integer*

Which page of the list, starting at 0.

```yaml
action: esphome.office_wake_clips
data:
  kind: "mistake"
  page: 0
response_variable: clips
```

## Fetch a saved wake word clip

In YAML, refer to this action as `esphome.<node>_wake_clip_audio`.

Fetches one wake word clip as base64-encoded WAV (16 kHz mono 16-bit), by an ID from `wake_clips`.
The answer has the same shape as `turn_audio`'s: a clip is about 128 KB, so it comes back in pages,
and the response says how many there are. This action answers with data; call it with a
`response_variable`.

### id (Required)

*string*

One of the clip IDs `wake_clips` returned.

### page (Required)

*integer*

Which page of the audio to fetch, starting at 0.

```yaml
action: esphome.office_wake_clip_audio
data:
  id: "{{ clips.clips[0].id }}"
  page: 0
response_variable: audio
```

## Set the camera stream's login

In YAML, refer to this action as `esphome.<node>_camera_credentials`.

Sets the user name and password a recorder uses for [this device's camera
stream](setup.md#recording-this-devices-camera) (RTSP and ONVIF), by the same rules as the setup page.
A new login lets go of whoever is watching with the old one.

> **Good to know**
>
> It works only once **Camera login from Home Assistant** (a switch of the device's, under its
> configuration) is on; it is off by default. Like `ssh_keys`, it is also refused unless Home
> Assistant's *ESPHome* link to the device has a real encryption key set, so the password never
> crosses the network in the clear.

### username (Can be empty)

*string*

One line, with no quotes and no colon. Empty is `camera`.

### password (Can be empty)

*string*

12 characters or more, one line, with no quotes. Empty keeps the password set now.

```yaml
action: esphome.office_camera_credentials
data:
  username: frigate
  password: a-long-password-here
```

## Set the SSH authorized keys

In YAML, refer to this action as `esphome.<node>_ssh_keys`.

Replaces the device's SSH `authorized_keys`, one public key per line. This is the only way keys get
onto the device — nothing is baked into the image, and the on-screen SSH switch can only turn the
server on or off, not add anyone.

> **Good to know**
>
> This needs an API encryption key, not `home_assistant`: it's refused unless Home Assistant's
> *ESPHome* link to the device already has a real encryption key set, since otherwise the keys would
> cross the network in the clear.

### keys (Required)

*string*

Newline-separated public keys, each a full `authorized_keys` line (type, key, optional comment) —
`ssh-ed25519`, `ssh-rsa`, `ecdsa-sha2-nistp256`, `ecdsa-sha2-nistp384`, `ecdsa-sha2-nistp521`,
`sk-ssh-ed25519@openssh.com`, or `sk-ecdsa-sha2-nistp256@openssh.com`. A private key, or any line
that isn't recognized as one of these types, is rejected and none of the keys are changed. An empty
value removes every key and turns SSH off if it's running.

```yaml
action: esphome.office_ssh_keys
data:
  keys: |
    ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample you@your-pc
```

## Set the cast key

In YAML, refer to this action as `esphome.<node>_cast_key`.

Sets the key a phone has to know to cast to the device ([cast.md](cast.md)). **You don't need this:** the
device makes its own random key the first time Cast is turned on, and the pairing code on its screen
(Settings → Connections → Pairing code) carries it to the phone. Use it to choose a key yourself, or to
throw the old one away. Either way every paired phone has to scan the pairing code again.

> **Good to know**
>
> Unlike `ssh_keys`, this is not refused without an ESPHome encryption key, so on a link that is not
> encrypted the key crosses the network in the clear. Give the device's ESPHome link an encryption key
> first. The key is an action argument, not an entity state, so Home Assistant does not keep it.

### key (Can be empty)

*string*

The key: at least 16 characters, and it should be long and random, like the one the device makes (anyone on
the network who guesses it can ask to cast). Left empty, the device makes a new random one instead, which is
also what you want to rotate it. A shorter key set before this was required keeps working.

```yaml
action: esphome.office_cast_key
data:
  key: !secret techo5_office_cast_key
```

## Join a tailnet

In YAML, refer to this action as `esphome.<node>_tailscale_login`.

Joins the device to your Tailscale network with an auth key, and turns its **Tailscale** switch on.
The key is handed to Tailscale once and not kept: after that the device rejoins by itself. It waits
up to 30 seconds to see the device connect, so a key that's used up or expired is an error here
rather than a device that quietly never joins. Echo Shows, the Echo Spot and the Skylight only. See
[Tailscale: reaching a device from away](tailscale.md).

> **Good to know**
>
> This needs an API encryption key: it's refused unless Home Assistant's *ESPHome* link to the device
> already has a real encryption key set, since otherwise the key would cross the network in the clear.

### auth_key (Required)

*string*

An auth key from the Tailscale admin console (`tskey-auth-…`), pre-approved and tagged `tag:techo5`.

```yaml
action: esphome.office_tailscale_login
data:
  auth_key: tskey-auth-example
```

## Join a Headscale tailnet

In YAML, refer to this action as `esphome.<node>_headscale_login`.

Joins the device to the tailnet of your own Headscale server with a pre-auth key, and turns its
**Tailscale** switch on. A device that was on Tailscale's tailnet leaves it first. Otherwise it works
as [`tailscale_login`](#join-a-tailnet) does: the key isn't kept, and it waits up to 30 seconds to see
the device connect. Echo Shows, the Echo Spot and the Skylight only. See
[Your own Headscale](tailscale.md#your-own-headscale).

> **Good to know**
>
> This needs an API encryption key: it's refused unless Home Assistant's *ESPHome* link to the device
> already has a real encryption key set, since otherwise the key would cross the network in the clear.

### auth_key (Required)

*string*

A pre-auth key from your Headscale server (`headscale preauthkeys create`).

### server_url (Required)

*string*

Your Headscale server's address, as its `server_url` says, such as `https://headscale.example.com`.

```yaml
action: esphome.office_headscale_login
data:
  auth_key: hskey-auth-example
  server_url: https://headscale.example.com
```

## Set the settings lock's PIN

In YAML, refer to this action as `esphome.<node>_settings_lock_pin`.

Sets the PIN the device asks for before its settings change (Show and Spot). Everything else on the
device works without it: the clock, music, the voice assistant, calls, and the settings for how it
looks, sounds and is used (alarms and timers, the volume, the brightness, the theme and the clock;
see [the settings lock](setup.md#8-settings-lock) for the full line).
The **Settings lock** switch shows whether a PIN is set; turning it off removes the PIN, which is
the way back in if it is forgotten. The PIN can also be set on the device (Settings → Privacy &
Security → Settings lock) and on the setup page.

> **Good to know**
>
> Like `ssh_keys`, this is refused unless Home Assistant's *ESPHome* link to the device already has a
> real encryption key set, so the PIN never crosses the network in the clear.

### pin (Required)

*string*

4 to 8 digits. Empty removes the PIN and the lock.

```yaml
action: esphome.office_settings_lock_pin
data:
  pin: "2468"
```

## Sign a device in to a SIP account

In YAML, refer to this action as `esphome.<node>_phone_account`.

Signs the device in to a SIP provider so it can place and receive calls. The login is kept on the
device in its own owner-only file — never in the settings Home Assistant or diagnostics can read.

> **Good to know**
>
> This needs an API encryption key, not `home_assistant`: it's refused unless Home Assistant's
> *ESPHome* link to the device already has a real encryption key set, since otherwise the password
> would cross the network in the clear.

### server (Required)

*string*

The provider's or PBX's SIP registrar domain or host, optionally with `:port` (e.g. a VoIP.ms POP such
as `chicago1.voip.ms`, or `pbx.local:5060`). When no port is given, defaults to `5061` for `tls` and
`5060` for `udp` and `tcp`.

### username (Required)

*string*

The SIP account's username (used in the SIP `To` and `From` addresses). An empty value signs the
device out and removes the stored login instead of signing in.

### password (Required)

*string*

The SIP account's password.

### auth_id (Can be empty)

*string*

Digest authentication username when it differs from `username` (for example a 3CX extension's
authentication ID). When empty, `username` is used. The SIP `To` and `From` addresses always keep
`username`.

### outbound_proxy (Can be empty)

*string*

Optional `host` or `host:port` that `REGISTER` and `INVITE` requests are sent to (for example a local
SBC), while `server` stays the registrar domain in the request URI, `To` and `From`. Defaults to port
`5061` for `tls` and `5060` for `udp` and `tcp` when no port is given.

### transport (Can be empty)

*string*

SIP transport: `udp`, `tcp` or `tls`. When empty, defaults to `tls` (or `udp` when **Phone without
encryption** is on; an explicit `transport` takes precedence over that switch). Both `udp` and `tcp`
send SIP signaling unencrypted on the network, and without TLS call audio goes without SRTP as well —
keep them to a trusted local network or SBC.

```yaml
action: esphome.office_phone_account
data:
  server: chicago1.voip.ms
  username: "100000_office"
  password: !secret techo5_office_sip_password
  auth_id: ""
  outbound_proxy: ""
  transport: ""
```

With a hosted PBX behind a local SBC (such as 3CX):

```yaml
action: esphome.office_phone_account
data:
  server: example.3cx.cloud
  username: "100"
  password: !secret techo5_office_sip_password
  auth_id: !secret techo5_office_sip_auth_id
  outbound_proxy: "192.168.x.y:5060"
  transport: udp
```

## Place a call

In YAML, refer to this action as `esphome.<node>_phone_call`.

Places a call from the device. Does nothing on its own — this is how an automation or voice command
dials out; the device never calls anyone by itself.

### number (Required)

*string*

A phone number or another SIP account's extension. Spaces, dashes and a leading `+` are dropped
before dialing.

```yaml
action: esphome.office_phone_call
data:
  number: "15551234567"
```

## Place a call to someone by name

In YAML, refer to this action as `esphome.<node>_phone_call_named`.

The same as [Place a call](#place-a-call), with the name of whom it calls: the screen and the **Phone
call** sensor show the name with the number ("Alex (15551234567)"), as they show a caller whose name the
network passes on. Without a name, a call shows only the number it dials. The `esphome.techo5_phone`
events carry the name the same way. For an automation or an assistant that knows whom it is calling
from somewhere else (a contact list of its own, a FRITZ!Box's phone book), so the device's own phone
book isn't needed.

It is an action of its own rather than a second argument to `phone_call`, because Home Assistant
requires every argument of a device's action: a new one would have broken every automation that calls
`phone_call` with a number alone.

### number (Required)

*string*

As for `phone_call`.

### name (Required)

*string*

Whom the call is to, up to 40 characters. `""` shows the number alone, as `phone_call` does.

```yaml
action: esphome.office_phone_call_named
data:
  number: "15551234567"
  name: "Alex"
```

## Call another device in the house

In YAML, refer to this action as `esphome.<node>_intercom_call`.

Calls another TECHO5 device in the house over the intercom: it rings there with this device's name,
and once someone answers, the two talk. No phone account, Home Assistant or internet is involved in
the call itself. Answering and hanging up are the same as for a phone call (below), and the call
fires the same `esphome.techo5_phone` events, with `kind: intercom`.

> **Good to know**
>
> Both devices need the same house word, set on each device's setup page (the one announcing uses).
> A device with no house word takes no calls, and one with a different word refuses them.
>
> The device called decides how it takes the call. With **Intercom do not disturb** on, it turns the
> call away (`reason: do not disturb`). With **Allow Drop In** on, it chimes and connects by itself,
> with no one answering, and its screen says **Drop In**. Both are off by default, and are switches
> in Home Assistant and settings on a screen (Sound & Voice, and Privacy & Security). After a call is
> declined, the same device cannot ring it again for 30 seconds.

### device (Required)

*string*

The name of the device to call, as it has in TECHO5 ("Kitchen"), not a name given to it in Home Assistant.
Capitals do not matter.
The device has to be on and on the same network; the call fails at once if it is not found.

```yaml
action: esphome.office_intercom_call
data:
  device: Kitchen
```

## Set the phone book

In YAML, refer to this action as `esphome.<node>_phone_contacts`.

Replaces the device's phone book, up to 12 contacts: the screen's Call list, and the names "call Mom"
said to the device calls ([phone.md](phone.md#calling-a-contact-by-voice)). The setup page sets the same
list. The numbers are kept on the device in their own owner-only file, not in Home Assistant.

### contacts (Required)

*string*

A comma-, newline-, or semicolon-separated list of `Name=number` pairs. Other names for a contact,
which voice can use and the screen does not show, go after the first, each after a `|`:

```text
Mom|Mother=15551234567, Sam=15557654321, Kitchen=106
```

A name can be used only once in the whole list, whatever its capitals; a list with one used twice is
refused. An empty value clears the list.

```yaml
action: esphome.office_phone_contacts
data:
  contacts: "Mom|Mother=15551234567, Kitchen=106"
```

## Answer a call

In YAML, refer to this action as `esphome.<node>_phone_answer`.

Answers the device's currently ringing call, phone or intercom, the same as pressing its action button, tapping its
screen, or using the **Answer call** button Home Assistant shows while it rings.

Takes no parameters.

```yaml
action: esphome.office_phone_answer
```

## Hang up

In YAML, refer to this action as `esphome.<node>_phone_hangup`.

Ends the device's call, whether it's ringing (incoming or outgoing) or already up — the same as
pressing its action button again, the **Hang up** / **Decline** button, or a swipe or tap on its
screen.

Takes no parameters.

```yaml
action: esphome.office_phone_hangup
```

## Announce to the house

In YAML, refer to this action as `esphome.<node>_announce_house`.

Says something on every other TECHO5 device in the house. What it does depends on whether you
give it words:

- **With `text`**, it speaks those words. Devices with a screen show them, and every device, a Dot
  included, chimes and then has Home Assistant say them on its speaker (this needs **Allow the device
  to perform Home Assistant actions** on each device; without it there is only the chime and the screen).
- **With no `text`**, it opens the device's microphone, plays a tone, and sends what is said as
  audio. That is the announcement people mean: your own voice in every room, recorded on one
  device and played on the others.

When the device has just asked for the announcement in words (a script that has it say "What would
you like to announce?" and then calls this action), there is no tone: the recording starts where
the question ended, so you can answer as soon as it has finished. This applies when the action is
called while the device is speaking a reply or an announcement from Home Assistant, or within three
seconds after. Other sounds (a call ringing, a timer or alarm, a chime) are not a question, and the
tone plays after them as usual.

The recording ends when you stop talking, or at fifteen seconds, or when somebody taps the screen
of the device that is listening. One that nobody spoke into is dropped rather than sent as a chime
and silence.

> **Good to know**
>
> Announcements go device to device over the local network, not through Home Assistant, so this
> action is a way to start one rather than a route the audio takes. They keep working with Home
> Assistant switched off; this action is simply not available then.
>
> Every device needs the same **house word** set on its setup page, capitals included: the word is
> case-sensitive. A device with no word set neither sends announcements nor takes them, and this
> action will say so in the log rather than failing. A device that refuses announcements for having
> a different word is named on the sender's setup page, next to the house word.
>
> Quiet hours are respected: inside them an announcement is shown and not sounded. Alarms, timers
> and calls are not announcements and are not affected.

### text (Can be empty)

*string*

What to say. Pass an empty string to record instead.

```yaml
action: esphome.office_announce_house
data:
  text: "dinner is ready"
```

```yaml
# No text: opens the microphone and sends what is said.
action: esphome.office_announce_house
data:
  text: ""
```

## Copy settings to other devices

In YAML, refer to this action as `esphome.<node>_copy_settings`.

Copies this device's settings to other devices, once, with no link: the way to make a change on one
device and send it to the others. Settings sharing has to be on, on this device and on each device
that is to take them ([Sharing settings](setup.md#sharing-settings-with-the-other-devices)). A device
that keeps a setting its own, has sharing off or has no such setting is left alone, and the log says
which. A copy counts as the latest change where it lands, and is passed on to the setting's links
there.

### settings (Required)

*string*

The settings, by their entities' object IDs (`screen_theme` for `select.office_screen_theme`),
separated by commas, or `all` for every setting that can be shared. `all` leaves out **Anything the
assistant should know**: name it, `assistant_knows`, to send it.

### devices (Required)

*string*

The devices, by name, separated by commas, or `all` for every other device on the network now.

```yaml
action: esphome.office_copy_settings
data:
  settings: screen_theme, screen_clock_style, night_volume
  devices: Kitchen, Bedroom
```

## Call an add-on's command

In YAML, refer to this action as `esphome.<node>_addon_command`.

Calls a command of an add-on installed on the device that speaks the add-on API
([addon-api.md](addon-api.md)), and answers with what the add-on says back, `{"text": "…"}`, if called
with a `response_variable`: a sentence trigger can have the device read it out. The add-on has 4
seconds to answer. One that is not installed, not running or not connected fails the call, so a voice
command says so rather than nothing happening. Only commands the add-on's catalog entry lists, which
its consent screen named, can be called.

Each command that needs no arguments also has a button, `button.<node>_addon_<id>_<command>`, and an
add-on's own entities are `<domain>.<node>_addon_<id>_<entity>`. Its `event.fire` arrives as an
`esphome.techo5_addon` event with `addon`, `name` and its data.

### addon (Required)

*string*

The add-on's id, as the catalog lists it: `meals`.

### command (Required)

*string*

The command's name: `next`.

### args (Can be empty)

*string*

The command's arguments as a JSON object, `{"to": "3"}`, checked against what the add-on declares; `""`
for none.

```yaml
action: esphome.kitchen_addon_command
data:
  addon: meals
  command: step
  args: '{"to": "3"}'
response_variable: answer
```
