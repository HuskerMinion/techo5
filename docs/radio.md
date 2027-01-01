# Radio

There are three ways to get stations onto a device. Use any of them, or all three.

| Where stations come from | What you need |
| --- | --- |
| [Radio Browser](#radio-browser), a free list of stations | Nothing. It plays more stations once the device can reach Home Assistant. |
| [Stations you type in](#stations-on-the-device) | The address of the stream. They work with Home Assistant off. |
| [Your favorites in Home Assistant](#your-favorites-in-home-assistant) | A list of stations and a script |

On a Show, swipe in from the right edge of the clock and choose Radio. On a Spot, turn the dial to Radio. A
Dot has no radio page, so ask it for music through Home Assistant.

## Radio Browser

The device lists popular stations and stations near home. How it plays them depends on whether you've
[connected it to Home Assistant](setup.md#1-give-the-device-access-to-home-assistant).

- **Connected:** Home Assistant plays the station, so nearly everything works. "Near home" comes from the
  location set in Home Assistant. If you see another country's stations, check that.
- **Not connected:** the device asks radio-browser.info itself and only lists MP3 stations. It can play others
  through Music Assistant, if you've set that up. "Near home" comes from the place set on its setup page.

The addresses the device contacts are in [network.md](network.md).

## Stations on the device

Open the setup page (Settings → Privacy → Setup page) and add a station: a name and the `http` or `https`
address of its stream. It shows up under Radio as "On this device".

You can type stations in on a Dot's setup page too, but there's no way to start them there yet.

## Your favorites in Home Assistant

This one takes a little setup. You need an `input_select` with your station names, and a script that plays one.

First, open the device's ESPHome entry, click Configure, and turn on **Allow the device to perform Home
Assistant actions**. Without it, picking a favorite does nothing.

### 1. Make the script

The device calls your script with the station's name and its own media player. This is enough:

```yaml
radio_play_on_speaker:
  fields:
    station: {}
    speaker: {}
  variables:
    urls:
      "KXYZ 101.1": "https://stream.example.org/kxyz"
      "The Mountain": "https://stream.example.org/mountain"
  sequence:
    - action: media_player.play_media
      target: { entity_id: "{{ speaker }}" }
      data:
        media_content_type: music
        media_content_id: "{{ urls[station] }}"
```

The names in `urls` have to match the names in your `input_select`. If a name ends in " on TuneIn" or
" on iHeartRadio", leave that part out in the script. The device drops it before it calls.

Pasting into Home Assistant's script editor (**Edit in YAML**)? Leave out the first line, and move the rest one
level to the left.

### 2. Tell the device about it

Run the `esphome.<device>_home_radio` action once, from Settings → Developer tools → Actions. The device
remembers it. Fill in every field, or Home Assistant refuses with `required key not provided`. Use `""` for the
ones you don't need.

| Field | What to put in it |
| --- | --- |
| `stations` | Your `input_select`. For more than one, separate them with commas. |
| `now` | An entity that holds the name of the station playing, or `""`. See [Show what's playing](#show-whats-playing). |
| `service` | Your script, such as `script.radio_play_on_speaker` |
| `field` | The script's field for the station. `""` means `station`. |
| `speaker_field` | The script's field for the speaker. `""` means `speaker`. |
| `speaker` | This device's media player, or `""` to let the device work it out |

There's more about this action in [Wire up the radio page](actions.md#wire-up-the-radio-page).

### Stations without a stream address

This version of the script plays a stream address if there is one, then a Radio Browser station by its id. It
asks Music Assistant for anything else by name. That's how TuneIn stations play, once you've added TuneIn in
Music Assistant. The id is the `stationuuid` on radio-browser.info.

```yaml
radio_play_on_speaker:
  fields:
    station: {}
    speaker: {}
  variables:
    urls:
      "KXYZ 101.1": "https://stream.example.org/kxyz.mp3"
    radio_browser:
      "The Mountain": "<stationuuid>"
    # This device's player from the Music Assistant integration, not its ESPHome one
    music_assistant_player: media_player.kitchen_2
  sequence:
    - choose:
        - conditions: "{{ station in urls }}"
          sequence:
            - action: media_player.play_media
              target: { entity_id: "{{ speaker }}" }
              data:
                media_content_type: music
                media_content_id: "{{ urls[station] }}"
        - conditions: "{{ station in radio_browser }}"
          sequence:
            - action: media_player.play_media
              target: { entity_id: "{{ speaker }}" }
              data:
                media_content_type: music
                media_content_id: "media-source://radio_browser/{{ radio_browser[station] }}"
      default:
        - action: music_assistant.play_media
          target: { entity_id: "{{ music_assistant_player }}" }
          data:
            media_id: "{{ station }}"
            media_type: radio
```

## Show what's playing

Often the device can't tell which station a stream is. Have your script write the name down when it starts one,
and use that entity as `now`:

```yaml
    - action: input_text.set_value
      target: { entity_id: input_text.radio_now }
      data: { value: "{{ station }}" }
```

The device looks up the song and cover by the station's name, on iHeartRadio or TuneIn. If yours isn't on
either, but it publishes what it plays, you can make `now` a template sensor with that information. Its state is
the station's name. The song goes in `media_title`, `media_artist`, `media_album_name` and `entity_picture`.

```yaml
rest:
  - resource: https://radio.example.org/api/nowplaying
    scan_interval: 20
    sensor:
      - name: My station song
        value_template: "{{ value_json.title }}"
        json_attributes: [title, artist, cover]

template:
  - sensor:
      - name: Radio now
        state: "{{ states('input_text.radio_now') }}"
        attributes:
          media_title: >-
            {{ state_attr('sensor.my_station_song', 'title') if states('input_text.radio_now') == 'My Station' else '' }}
          media_artist: >-
            {{ state_attr('sensor.my_station_song', 'artist') if states('input_text.radio_now') == 'My Station' else '' }}
          entity_picture: >-
            {{ state_attr('sensor.my_station_song', 'cover') if states('input_text.radio_now') == 'My Station' else '' }}
```

Then use `sensor.radio_now` as `now`. Leave the song empty for every other station, as this example does, or the
device shows it for those too.

## The star

Tap the star while a station plays to save it. The device calls a script named exactly
`script.radio_favorite_add_station`, and it needs to be
[connected to Home Assistant](setup.md#1-give-the-device-access-to-home-assistant). You have to make the script:

```yaml
radio_favorite_add_station:
  fields:
    station: {}
  sequence:
    - variables:
        options: "{{ state_attr('input_select.radio_stations', 'options') or [] }}"
    - condition: template
      value_template: "{{ station not in options }}"
    - action: input_select.set_options
      target: { entity_id: input_select.radio_stations }
      data:
        options: "{{ options + [station] }}"
```

Your play script has to know how to play the new station. The Music Assistant version above plays any station by
name.

Home Assistant forgets stations added this way when it restarts. To keep one, add it to the helper too:
Settings → Devices & services → Helpers.

With Music Assistant's own music, the star marks the song as a favorite there instead
([Music library](dashboards.md#music-library)).

Music that something else plays to the device (AirPlay, Spotify, DLNA, the line in, a phone over
Bluetooth or an add-on) has no star, since it is not a station. The exception is a track Music
Assistant says it is playing to the device itself.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| "Home Assistant didn't start the stream" | Turn on **Allow the device to perform Home Assistant actions** in the device's ESPHome entry, and pick the station again. |
| "Couldn't save the station" | Make the script in [The star](#the-star). |
| The music stops and comes back after a few seconds | That's normal. Home Assistant's streams end by themselves sometimes, and the device starts them again. It tries three times in ten minutes. |
| It says it's playing, but there's no sound | See below. |

**Playing, but no sound.** The stream never reached the device. Open the setup page, use **Status → Download
diagnostics**, and look for `playing media failed`, or `media: the live stream dropped; fetching it again` with
`ran=0s`.

If the address there has `/api/esphome/ffmpeg_proxy/` in it, it's Home Assistant's own address, and the device
can't reach it. In Home Assistant, go to Settings → System → Network and set **Local network** to an address the
device can reach. If Home Assistant serves HTTPS itself, it has to start with `https://`.
