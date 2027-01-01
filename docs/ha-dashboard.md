# A Home Assistant dashboard for your TECHO5 devices

A ready-made dashboard for Home Assistant that shows each device with its main controls and its
health sensors, and a script that stops every device at once. Both use only standard cards and
actions; nothing to install.

This is a dashboard *about* the devices, for a phone or a browser. For a dashboard shown *on* a
device's screen, see [Dashboards](dashboards.md).

## Entity ids

The examples use a device named **Kitchen Echo**, so its entities start with `kitchen_echo_`, like
`media_player.kitchen_echo_speaker`. **Replace `kitchen_echo` with your device's own prefix.** To
check an id, open **Settings → Devices & services → Devices →** your device, click the entity, then
the gear: the id is under **Entity ID**. If you renamed an entity, its id may differ.

The microphone mute switch is on its own sub-device, **Kitchen Echo microphone**, so Home Assistant
names it from that: `switch.kitchen_echo_microphone_microphone_mute`. Ids can differ between Home
Assistant versions; find yours on that sub-device's page, linked from your device's page.

Leave out the `light.kitchen_echo_screen` row on an Echo Dot, which has no screen.

## The dashboard

**Settings → Dashboards → Add dashboard → New dashboard from scratch**, open it, then **⋮ → Edit
dashboard → ⋮ → Raw configuration editor**, and paste:

```yaml
title: TECHO5
views:
  - title: Devices
    cards:
      # One vertical stack per device. Copy it for each device and change the prefix.
      - type: vertical-stack
        cards:
          - type: media-control
            entity: media_player.kitchen_echo_speaker  # replace kitchen_echo
          - type: entities
            title: Kitchen Echo
            entities:
              - switch.kitchen_echo_microphone_microphone_mute
              - button.kitchen_echo_cancel_request
              - button.kitchen_echo_stop_alarm_or_timer
              - light.kitchen_echo_screen  # not on an Echo Dot
              - sensor.kitchen_echo_next_alarm
              - sensor.kitchen_echo_last_heard
              - sensor.kitchen_echo_last_reply
              - update.kitchen_echo_firmware
          - type: glance
            title: Health
            columns: 4
            entities:
              - entity: sensor.kitchen_echo_wifi_signal
                name: Wi-Fi
              - entity: sensor.kitchen_echo_cpu_temperature
                name: CPU
              - entity: sensor.kitchen_echo_cpu_usage
                name: CPU usage
              - entity: sensor.kitchen_echo_microphone_wake_word_load
                name: Wake word
              - entity: sensor.kitchen_echo_memory_available
                name: Memory
              - entity: sensor.kitchen_echo_free_space
                name: Disk free
              - entity: sensor.kitchen_echo_last_boot
                name: Booted
                format: relative
```

The health sensors are diagnostic entities, updated every **Metrics interval** (five minutes unless you
change it). **CPU temperature** shows *Unknown* on a device whose kernel reports no CPU temperature.
**CPU usage** is how busy the processor was since the last reading. **Load average** is there too, but
reads high on these devices, 3 to 8 on an idle speaker: it counts threads asleep in the vendor's
drivers, which use almost no processor time, so don't go chasing it. **Wake word load** is the share of
a core the wake word takes, updated every 30 seconds: about 10 percent for Okay Nabu, Hey Jarvis, Hey
Mycroft and Alexa, and around 75 percent for the other built-in words on a Dot or Spot. **Wake frames**
should read 50 a second, and **Worst wake frame** shows stalls, the slowest frame in milliseconds.
**Last boot** is the time the device started, which the card shows as "3 hours ago".
**Last boot reason** says why: `update`, `restart` (asked for, from the device's settings or a reboot over
SSH), `recovery` (the device restarted itself to get out of a fault, such as no network for
15 minutes), `watchdog` (it stopped responding and was reset), `panic` (the kernel crashed), `power`
(it was plugged in or the power came back), or `unknown` where the board can't tell. An alert on
`watchdog` and `panic` catches the restarts nobody asked for.

On an Echo Dot 2nd or 3rd gen, an Echo 2nd gen and an Echo Input, **Boot image update** turns on when the
boot image in the recovery partition is out of date. Home Assistant's updates don't replace that image.
An old one leaves a window early in each boot where a power cut or a crash can leave the next power-on in
Fire OS's setup; a current one uses the bootloader message the unlock's bootloader keeps, so there is no
such window. Run
`python3 tools/update-boot.py --serial <serial> --address <address>` from the techo5-dot repo, with SSH
switched on, to bring it up to date. It keeps the slots, the settings and the Home Assistant key.

The Echo Dot 5th gen has **Board temperature (near room)**, and the Echo 4th gen has **Board temperature**.
Both are off until you turn them on, and update about once a minute. They read warmer than the room, so see
[Estimate the room's temperature](#estimate-the-rooms-temperature). An Echo 4th gen without the sensor doesn't
show the entity.

Three more come from the eMMC, the soldered flash that is the first part of an old Echo to wear out.
**Flash life used** is the chip's own estimate of how much of its rated life is gone, in steps of ten
percent: 30 means 20 to 30 percent used, and anything over 100 means past its rated life.
**Flash spare blocks** is `Normal`, `Warning` (80 percent of the spare blocks used) or `Urgent`
(90 percent). Both are read once at start, since the chip only reports them when the kernel finds it.
**Flash data written** is what has been written to the flash since the device started, in MiB,
updated every ten minutes. It starts again from zero at every boot, and Home Assistant's statistics
count that as a new cycle, so a statistics graph or card set to a day shows the writes per day. An
eMMC older than version 5.0 keeps no estimate, so on one of those only Flash data written is offered.

**House word** is `Set` or `Not set`. Without one, Nearest device answers, announcements, the intercom
and shared settings do nothing on that device, so a new device that was never given one stands out
here, and an automation on `Not set` can raise a notification for it.
It changes as soon as the word is saved on the setup page. It never shows the word itself, or
anything about it.

## Estimate the room's temperature

The Echo Dot 5th gen and the Echo 4th gen can give you a rough room temperature. Their sensor sits on the
board, which is warmer than the room. You measure the difference once, and Home Assistant subtracts it.

1. In Home Assistant, open the Echo's device page. Turn on **Board temperature (near room)** on a Dot 5th gen, or
   **Board temperature** on an Echo 4th gen. It's listed with the disabled entities.
2. Put a thermometer next to the Echo, but not on it. Keep both out of the sun.
3. Leave the Echo quiet for two hours. Music warms the board, and on a Dot 5th gen that takes about an hour and a
   half to pass.
4. Write down both numbers, and subtract the thermometer's from the Echo's. That's your offset. If the Echo says
   29.5 and the thermometer says 21.5, the offset is 8.
5. Do it again at another time of day. If the two offsets differ, use the middle.
6. Go to **Settings → Devices & services → Helpers → Create helper → Template → Sensor**. Paste this in, with your
   own entity and your own offset in place of `8`:

   ```
   {% set t = states('sensor.kitchen_echo_board_temperature') | float(none) %}{{ (t - 8) | round(1) if t is not none else none }}
   ```

7. Set the device class to **Temperature**, and the unit to the one Home Assistant shows for the Echo's sensor.

Measure the offset in that same unit, °C or °F. Every Echo has its own offset, so measure each one. While the
Echo restarts, the new sensor says *Unknown*.

| Echo | What to expect |
| --- | --- |
| Echo Dot 5th gen | It follows the room closely while it's quiet. It reads a bit high for about an hour and a half after music. |
| Echo 4th gen | A rough guide only. The one I measured read 7 to 9 °C (13 to 16 °F) above the room. It followed the furnace, but missed a slow rise overnight. I haven't measured it after long playback. |

Don't run your heating or cooling from the Echo 4th gen's number.

## Stop every device at once

This script stops whatever every TECHO5 device is doing: a voice request and anything playing. It
finds the devices by their manufacturer, so it needs no editing and picks up a new device by itself.

**Settings → Automations & scenes → Scripts → Add script → ⋮ → Edit in YAML**, and paste:

```yaml
alias: Stop every TECHO5 device
mode: single
sequence:
  - variables:
      techo5: >-
        {{ integration_entities('esphome')
           | select('is_device_attr', 'manufacturer', 'TECHO5') | list }}
  - action: button.press
    target:
      entity_id: >-
        {{ techo5 | select('search', '_cancel_request$') | list }}
    continue_on_error: true
  - action: media_player.media_stop
    target:
      entity_id: "{{ techo5 | select('match', 'media_player[.]') | list }}"
    continue_on_error: true
```

It leaves alarms alone because **Stop alarm or timer** pressed on a device with nothing ringing
cancels its snoozed alarms and turns off a wake light held for the next alarm. To stop ringing
alarms and timers as well, make the button step's `entity_id`:

```yaml
        {{ techo5 | select('search', '_(cancel_request|stop_alarm_or_timer)$') | list }}
```

To mute instead of stopping, replace the last step with:

```yaml
  - action: media_player.volume_mute
    target:
      entity_id: "{{ techo5 | select('match', 'media_player[.]') | list }}"
    data:
      is_volume_muted: true
```

Run it from the script's page, put it on the dashboard as a button card, or call it from a voice
command or an automation.

## A settings dashboard for all your devices

The dashboard above shows each device's main controls. If you have several devices and want to change
their settings in one place, a script makes a bigger dashboard for you: pick a device from a list, see
its settings grouped by section, and change them. It also has:

- **All devices.** Turn it on and each change you make to the selected device is copied to every other
  device that has that setting. Settings that belong to one device are never copied: microphone mute,
  screen power, the LED ring, Bluetooth, SSH, web access and the settings lock, Drop In and talking
  through cameras, AirPlay, Spotify Connect, DLNA and Sendspin, which dashboard to show, what Now
  Playing follows, the media sleep timer, the update channel and automatic updates, and Minimum CPU
  cores.
- **Copy all to others.** Copies every copyable setting from the selected device to the rest.
- **Update all** and **Check all for updates.**
- A **Compare** page with one table per section that marks the settings that differ between devices.

Devices come from Home Assistant, so nothing needs editing. A row a device doesn't have, such as the
screen settings on an Echo Dot, is hidden for it. TECHO5 Panel devices are shown, but left out of
copy-to-all; add `--include-panels` to include them.

### Run it

You need Python 3 (nothing else to install) and a long-lived access token: in Home Assistant, open your
profile page, **Security**, and at the bottom **Create token**. The token is used only to read the
device list and is never saved.

Get `tools/ha/echo_settings.py` from this repository, then, in PowerShell:

```powershell
$env:HA_TOKEN = "paste the token here"
python tools\ha\echo_settings.py --url http://homeassistant.local:8123
```

Or on Linux and macOS:

```sh
HA_TOKEN="paste the token here" python3 tools/ha/echo_settings.py --url http://homeassistant.local:8123
```

Leave out `HA_TOKEN` and it asks for the token instead. It reads Home Assistant's registry and changes
nothing there. It writes two files in the current folder (`--out` picks another):

1. `echo_settings_package.yaml` holds the helpers and scripts. Copy it to `/config/packages/` (add
   `homeassistant: packages: !include_dir_named packages` to `configuration.yaml` if you don't use
   packages yet), then restart Home Assistant. It needs Home Assistant 2024.10 or newer.
2. `echo_settings_dashboard.yaml` is the dashboard. Create a dashboard (**Settings → Dashboards → Add
   dashboard**), open it, then **⋮ → Edit dashboard → ⋮ → Raw configuration editor**, and paste the file.

Add `--push` to save the dashboard for you, at `/echo-settings`, instead of pasting it. It asks before
replacing a dashboard that is already there, and touches nothing else. The package is always yours to
copy.

It uses only standard cards. For frosted-glass cards, install **card_mod** from HACS and add `--card-mod`.

Add `--language es` for the dashboard's titles, rows and notes in Spanish, or `--language ca-valencia`
for Valencian ([#673](https://github.com/HuskerMinion/techo5/issues/673)). Only the dashboard's own words
change: the entities keep their names and the select options their values, since Home Assistant and your
automations match them, so the package is the same in every language. The words are in one table,
`LABELS` in the script, with a column for each language; a new language is a new column.

### After you add a device

Run the script again, replace the package file, restart Home Assistant (or reload scripts, automations
and helpers), and paste the dashboard again. The device list and the copy rules are made from what Home
Assistant has at that moment, so a device you add, rename or remove is picked up only when you re-run it.
If you renamed a device in Home Assistant, the old name stays in the list until you re-run it.
