# Setup page parity

The setup page (`echod/internal/feature/setup/`) should be the one place where every everyday device setting can be changed, backed by the same config writers the touchscreen settings sheets (`echod/internal/feature/display/sheet*.go`) and Home Assistant entities already use. No new settings are invented here; every entry below is an existing setting offered on the device screen, in Home Assistant, or both, that was missing from the setup page.

- **Done** means the control is now on the setup page and uses the same writer as the screen and Home Assistant.
- **To do** means the setting still lives only on the screen, in Home Assistant, or in the first-run wizard.

## Screen tab

| Setting | Where it lives today | Setup page tab | Status |
| --- | --- | --- | --- |
| Screen skin | Screen (Display -> Skin); Home Assistant (`Screen skin`, `screen_skin`) | Screen | Done |
| Screen brightness and power | Screen (Display -> Brightness); Home Assistant (`Screen` light, `Screen power` switch) | Screen | To do |
| Auto-brightness | Screen (Display -> Auto-brightness); Home Assistant (`screen_auto_brightness`) | Screen | To do |
| Auto-brightness dimmest floor | Screen (Show Display -> Dimmest); Home Assistant (`screen_auto_brightness_dimmest`) | Screen | To do |
| Dim after idle | Screen (Show Display -> Dim after idle); Home Assistant (`screen_dim_after_idle`) | Screen | To do |
| Night mode, night hours, and weekend night hours | Screen (Display -> Night hours); Home Assistant (`night_mode`, `screen_night_hours`, `screen_night_start`, `screen_night_end`, `screen_weekend_night_start`, `screen_weekend_night_end`) | Screen | To do |
| At night behavior | Screen (Display -> At night); Home Assistant (`screen_at_night`) | Screen | To do |
| Night clock style | Screen (Display -> Night clock); Home Assistant (`screen_night_clock_style`) | Screen | To do |
| Tap lifts the night light | Screen (Show Display -> Tap lifts the night light); Home Assistant (`screen_night_tap_lifts`) | Screen | To do |
| Sky screen | Home Assistant (`screen_sky`) | Screen | To do |
| Night clock next up and alerts | Screen (Display); Home Assistant (`screen_night_info`) | Screen | To do |
| Night clock next alarm | Screen (Display); Home Assistant (`screen_night_alarm`) | Screen | To do |
| Night warmth and adaptive backlight | Home Assistant (`Night warmth` and adaptive backlight switches where hardware supports them) | Screen | To do |
| Text size | Screen (Display -> Text size); Home Assistant (`screen_text_size`) | Screen | To do |
| Clock format (12/24-hour) | Screen (Display -> Clock format); Home Assistant (`screen_clock_format`); first-run wizard only on setup page | Screen | To do |
| Clock position | Screen (Display -> Clock position); Home Assistant (`screen_clock_position`) | Screen | To do |
| Date color | Screen (Show Display -> Date color); Home Assistant (`screen_date_color`) | Screen | To do |
| Weather position | Screen (Show Display -> Weather position); Home Assistant (`screen_weather_position`) | Screen | To do |
| Glance chip size | Screen (Show Display -> Glance chip size); Home Assistant (`screen_glance_chip_size`) | Screen | To do |
| Chips while music plays | Screen (Show Display -> Chips while music plays); Home Assistant (`screen_glance_with_music`) | Screen | To do |
| Idle screen | Home Assistant (`Idle screen` select where offered) | Screen | To do |
| Slideshow photo folder and subfolders | Screen (Display -> Photos); Home Assistant (`slideshow_source` action, `slideshow_subfolders`) | Screen | Done |
| Slideshow interval, shuffle, whole photo, and screensaver idle timeout | Screen (Display -> Photos); Home Assistant (`slideshow_interval`, `slideshow_shuffle`, `slideshow_whole_photo`, `slideshow_screensaver_idle`) | Screen | To do |
| Slideshow photo pairs and caption outside Immich | Screen (Display -> Photos); Home Assistant (`slideshow_pairs`, `slideshow_caption`); setup page currently shows these only inside the Immich card | Screen | To do |
| Now playing mode, layout, follows, and lyrics | Screen (Display -> Now playing, Now playing layout, Now playing follows, Lyrics); Home Assistant (`screen_now_playing`, `lyrics`) | Screen | To do |
| Call button and call screen | Screen (Display -> Call button, Call screen); Home Assistant (`screen_call_button`, `screen_call_screen`) | Screen | To do |
| Weather animation, weather alerts, weather source, and radar source | Screen (Display -> Weather animation, Weather alerts, Radar source); Home Assistant (`screen_weather_animation`, `weather_alerts`, `weather_source`, `radar_source`) | Screen | To do |
| Calendar event pop-ups (enabled, lead time, chime, all-day events, pop-up calendars) | Screen (Show General -> Event pop-ups, Pop-up, Pop-up chime, All-day events, Pop-up calendars); Home Assistant (`calendar_popups`, `calendar_popup_before`, `calendar_popup_chime`, `calendar_popup_all_day`) | Screen | To do |
| Answer time | Screen (Display -> Answer time); Home Assistant (`screen_answer_time`) | Screen | To do |
| Timers display style | Screen (Show Display -> Timers); Home Assistant (`screen_timer_style`) | Screen | To do |
| Turn screen style | Screen (Display -> Turn screen); Home Assistant (`screen_turn_style`) | Screen | To do |
| Spot camera dot and idle ring | Home Assistant (Echo Spot `Camera dot` select and `Idle ring` switch) | Screen | To do |
| Dashboard kiosk mode and active dashboard | Home Assistant (`screen_dashboard_kiosk` switch and active dashboard select) | Screen | To do |
| Presence detection and screen off when nobody is near | Screen (Show Display -> Presence); Home Assistant (presence switches) | Screen | To do |

## Cameras tab

| Setting | Where it lives today | Setup page tab | Status |
| --- | --- | --- | --- |
| Camera time (auto-close timeout) | Screen (Display -> Camera time); Home Assistant (`screen_camera_time`) | Cameras | To do |
| Camera picture fit | Screen (Show Display -> Camera picture); Home Assistant (`screen_camera_picture`) | Cameras | To do |
| Camera strips and strips shade | Screen (Show Display -> Camera strips, Camera strips shade); Home Assistant (`screen_camera_strips`, `screen_camera_strips_shade`) | Cameras | To do |
| Camera sound | Screen (Sound & Voice -> Camera sound); Home Assistant (`camera_sound`) | Cameras | To do |
| Live camera video | Home Assistant (`Live camera video` switch) | Cameras | To do |

## Alarms & Timers tab

| Setting | Where it lives today | Setup page tab | Status |
| --- | --- | --- | --- |
| All alarms on/off | Screen (Alarms -> Alarms on); Home Assistant (`all_alarms`) | Alarms & Timers | To do |
| Sun with a face (wake light) | Screen (Alarms -> Sun with a face) | Alarms & Timers | To do |

## Sound tab

| Setting | Where it lives today | Setup page tab | Status |
| --- | --- | --- | --- |
| Bass and treble | Screen (Sound & Voice -> Bass, Treble); Home Assistant (`bass`, `treble`) | Sound | Done |
| Speaker EQ | Home Assistant (`speaker_eq`) | Sound | Done |
| Home Assistant sounds | Screen (Sound & Voice -> Home Assistant sounds); Home Assistant (`home_assistant_sounds`) | Sound | To do |
| Clearer speech | Home Assistant (`clearer_speech`) | Sound | To do |
| Media duck level and duck on near miss | Home Assistant (`media_duck_level`, `duck_on_near_miss`) | Sound | To do |
| Sleep timer | Screen (Sound & Voice -> Sleep timer); Home Assistant (sleep timer entity) | Sound | To do |
| Music Assistant player (Sendspin) on/off | Screen (Sound & Voice -> Music Assistant player); Home Assistant (Sendspin switch); setup page only configures server and delay | Sound | To do |
| Bluetooth audio pair, connect, disconnect, and forget | Screen (Connections -> Bluetooth); setup page only exposes Bluetooth volume and Secure Connections | Sound | To do |

## Voice tab

| Setting | Where it lives today | Setup page tab | Status |
| --- | --- | --- | --- |
| Microphone mute and mute LED brightness | Screen (Sound & Voice -> Microphone); Home Assistant (microphone mute switch, `mute_led_brightness`) | Voice | To do |
| Second wake word slot and its follow-up/reply settings | Home Assistant (`wake_word_2`, `wake_threshold_2`, `follow_up_2`, `follow_ups_2`, `follow_up_tone_2`, `wake_tone_2`, `wake_effect_2`, `thinking_effect_2`, `replying_effect_2`, `reply_delivery_2`, `reply_buffer_2`, `max_think_2`, `max_listen_2`) | Voice | To do |
| First wake word thresholds, tones, effects, and reply delivery tuning | Screen (Sound & Voice -> Wake word threshold, Wake word threshold while playing, Wake sound); Home Assistant (`wake_threshold_1`, `confirm_threshold`, `wake_tone_1`, `follow_up_tone_1`, `wake_effect_1`, `thinking_effect_1`, `replying_effect_1`, `reply_delivery_1`, `reply_buffer_1`, `max_think_1`, `max_listen_1`) | Voice | To do |
| Speaking voice (Assist pipeline voice) | Screen (Sound & Voice -> Speaking voice); Home Assistant (Assist pipeline) | Voice | To do |
| Microphone audio processing and stop word sensitivity | Home Assistant (`microphone_gain`, `microphone_noise_reduction`, `microphone_cancel_echo`, `microphone_leveling`, `microphone_sensitivity`, `microphone_end_of_speech`, `microphone_end_of_speech_pause`, `microphone_preroll_with_sound`, `stop_word_sensitivity`) | Voice | To do |
| Call ring sound | Screen (Privacy & Security -> Call ring); Home Assistant (`phone_ring_sound`) | Voice | To do |
| Send voice text (transcripts to add-ons) | Home Assistant (`Send voice text` switch) | Voice | To do |
| Nearest device answers | Home Assistant (`Nearest device answers` switch) | Voice | To do |

## Network tab

| Setting | Where it lives today | Setup page tab | Status |
| --- | --- | --- | --- |
| Bluetooth proxy | Screen (Connections -> Bluetooth proxy); Home Assistant (Bluetooth proxy switch) | Network | To do |
| Tailscale on/off switch | Screen (Connections -> Tailscale); Home Assistant (Tailscale switch) | Network | To do |
| Cast from a phone (pair and manage phones) | Screen (Show Connections -> Cast from a phone) | Network | To do |

## System tab

| Setting | Where it lives today | Setup page tab | Status |
| --- | --- | --- | --- |
| Home Assistant calendars | Screen (General -> Calendars); Home Assistant (`calendar_sources` action) | System | Done |
| Screen language | Screen (General -> Screen language); Home Assistant (`screen_language`); first-run wizard only on setup page | System | To do |
| Update channel (Stable / Dev) | Screen (General -> Updates); Home Assistant (`update_channel`) | System | To do |
| Update from (a folder on the owner's network) | Setup page only | System | Done |
| Restart device | Screen (General -> Restart); Home Assistant (`Restart` button) | System | To do |

## Security and privacy switches kept off the setup page by design

The setup page deliberately shows these as read-only status (on Status or Privacy) rather than editable controls, because turning them on opens remote access, captures audio or video, or weakens verification. They stay on the device screen or in Home Assistant:

- **SSH** (Screen -> Privacy & Security; Home Assistant)
- **Camera on the network** (Screen -> Privacy & Security; Home Assistant)
- **Screen on the network** (Screen -> Privacy & Security; Home Assistant)
- **Talk through cameras** (Screen -> Privacy & Security; Home Assistant)
- **Record takes of a word** (Screen -> Privacy & Security; Home Assistant)
- **Baby monitor** on/off (Screen -> Privacy & Security; Home Assistant; the setup page sets its warning light only)
- **Remote API** on/off (Screen -> Privacy & Security; Home Assistant; the setup page manages keys only)
- **Camera streaming (RTSP)** on/off (Home Assistant; the setup page sets its username and password only)
- **Allow Drop In** (Screen -> Privacy & Security; Home Assistant)
- **Certificate checks** (Screen -> Privacy & Security)
