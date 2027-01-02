//go:build dot

package all

import (
	"fmt"
	"runtime"
	"slices"

	"github.com/HuskerMinion/techo5/echod/internal/feature/clockdisplay"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// The clock display's entities are put up where the Echo Dot 4th gen with clock's readout is found at run
// time (feature/clockdisplay), on any Dot build. A test machine has none: the inventory is taken as on a
// unit that has one, so a clock display that stopped registering is caught.
func init() {
	clockdisplay.Here = func() bool { return true }
	clockdisplay.MatrixHere = func() bool { return dot5 }
}

// notOnThisDevice is what the Echo Dot does not put up: it has no screen and no camera.
var notOnThisDevice = append([]string{
	// Cast is the Show's receiver (feature/cast).
	"cast", "cast_state",
	"calendar_popup_all_day", "calendar_popup_before", "calendar_popup_chime", "calendar_popup_sources_chosen", "calendar_popups", "calendar_sources_chosen",
	"camera_live", "camera_sound", "camera_web_access", "lyrics", "now_playing_follows", "radar_source", "screen", "screen_answer_time", "screen_auto_brightness", "screen_call_button", "screen_call_screen", "screen_camera_time", "screen_clock_format", "screen_clock_position", "screen_clock_style", "screen_date_color", "screen_glance_chip_size", "screen_glance_with_music", "screen_weather_position", "screen_language", "screen_skin", "screen_timer_style", "screen_turn_style", "screen_night_warmth",
	"screen_now_playing", "screen_theme", "screen_theme_mode", "screen_light_theme", "screen_weather_animation", "screen_at_night", "screen_night_clock_digits", "screen_night_clock_style", "screen_night_end", "screen_weekend_night_start", "screen_weekend_night_end", "screen_night_hours", "screen_night_light_level", "screen_auto_brightness_dimmest", "screen_video_brightness", "screen_dim_after_idle", "screen_dim", "screen_dimmed", "screen_night_mode", "screen_night_start", "screen_dashboard", "screen_dashboard_idle", "screen_dashboard_kiosk", "screen_dashboard_view",
	"screen_web_access", "settings_lock",
	// Its Wi-Fi comes up without the boot scripts' network keeper (feature/wifiband).
	"wifi_prefer_5ghz",
	"slideshow_folder", "slideshow_interval", "slideshow_exclude", "slideshow_memories", "slideshow_scan", "slideshow_source", "slideshow_sources",
	"slideshow_mode", "slideshow_screensaver_idle", "slideshow_screensaver_overlay", "slideshow_screensaver_position", "slideshow_screensaver_hide", "slideshow_screensaver_show", "slideshow_screensaver_weather",
	"slideshow_shuffle", "slideshow_subfolders", "slideshow_weather_art_mode", "slideshow_whole_photo", "slideshow_pairs", "slideshow_caption", "slideshow_countdown", "immich_favorites", "immich_from", "immich_person", "immich_to", "talk_back", "weather_alerts",
	"screen_clock_tap", "screen_dashboard_return", "screen_dashboard_tiles", "screen_dashboard_layout", "screen_dashboard_handle", "screen_dashboard_drawn_layout", "screen_dashboard_rooms_menu", "screen_clock_style_swipe", "screen_volume_swipe", "screen_night_tap_lifts", "screen_night_info", "screen_night_alarm",
	"screen_font", "screen_text_size", "screen_power", "screen_touched", "screen_ignores_room_lights", "tessera_screen",
	"screen_camera_picture", "screen_camera_strips", "screen_camera_strips_shade",
	"calendar_opens_on", "calendar_day_timeline", "calendar_coming_up_refined", "calendar_month_details", "calendar_event_icons", "calendar_countdowns", "calendar_week_view", "calendar_chip_size", "calendar_next_up", "calendar_dashboard_events", "calendar_next_up_within", "calendar_weather", "calendar_week_starts_monday",
}, slices.Concat(noProxyConnections(), noLux(), noRadioTemperature(), noHeadphones(), noEQ(), noSecureConnections(), noSegments(), noLightLevels())...)

// speaker_gain is the codec's driver gain on the Dot (hardware/speaker/paths_dot.go), always there:
// all_test.go's stand-in for a missing TAS5805M comes too late for the media player, built before it.
// louder_top_volume is put up where a tuning set has a lift for it (hardware/speaker/louder_top.go):
// the Dot 2nd gen's, not the Dot 3rd gen's (donut), which plays untuned.
var deviceSpecific = slices.Concat(actionButton(), []string{"airplay", "airplay_sets_volume", "spotify_connect"},
	matrixDisplay(), speakerGain(), louderTop(), jackSleep(), audioOutput(), presence(), timerStyle(), boardTemp(), clockDisplay, zigbeeRadio())

// clockDisplay is the Echo Dot 4th gen with clock's readout (feature/clockdisplay): on, brightness,
// adaptive brightness, and its 12 or 24 hours, the screen's setting, which the Dot has no
// screen_clock_format for. The Lenovo Smart Clock Essential's shows the weather too, in a unit of its own.
var clockDisplay = func() []string {
	ids := []string{"clock_display", "clock_display_brightness", "clock_display_adaptive_brightness", "clock_display_format"}
	if layout.Iris() {
		ids = append(ids, "temperature_unit")
	}
	return ids
}()

// dot5 is whether this is the Echo Dot 5th gen's build, the only one with a dot matrix to find.
var dot5 = layout.Board == "cannoli"

// matrixDisplay is the alarm dot's switch and the digit style of the Echo Dot 5th gen with clock's dot matrix.
func matrixDisplay() []string {
	if dot5 {
		return []string{"clock_display_alarm_dot", "clock_display_style"}
	}
	return nil
}

// speakerGain is speaker_gain where the build's path carries it. On the Echo Dot 4th gen it is the
// TAS5805M's own control (hardware/speaker/gain.go), put up only where the amplifier is listed on i2c,
// which a test machine's is not.
//
// On the Echo Pop it is off: the amplifier's volume above 0 dB is gain the kernel refuses
// (hardware/speaker/paths_churro.go). On the Echo Plus 2nd gen it is off too: no headroom above 0 dB has
// been measured (hardware/speaker/paths_lidar.go). The Lenovo Smart Clock Essential has no control for it.
// On the Echo Studio it is off as well: its amplifier is not the TAS5805M this control drives
// (mayHaveTAS5805M is false in hardware/speaker/paths_octave.go), so GainPossible is never true.
func speakerGain() []string {
	if layout.Brownie() || layout.Churro() || layout.Lidar() || layout.Iris() || layout.Octave() {
		return nil
	}
	return []string{"speaker_gain"}
}

// button_action is put up where the board has an action button: not on the Echo Pop (hardware/buttons).
func actionButton() []string {
	if buttons.Has(buttons.Action) && !buttons.Missing(buttons.Action) {
		return []string{"button_action"}
	}
	return nil
}

// bluetooth_secure_connections is not put up on the Echo Pop, the Echo Plus 2nd gen, nor on the Echo Dot
// 4th gen on mainline 6.18 (arm64), which have them off for good (feature/btaudio/secureconn.go).
func noSecureConnections() []string {
	if layout.Churro() || layout.Lidar() || layout.Brownie() && runtime.GOARCH == "arm64" {
		return []string{"bluetooth_secure_connections"}
	}
	return nil
}

// The Echo Pop's bar has five lights, not a ring's twelve (led.Lights).
func noSegments() []string {
	var out []string
	for i := led.Lights; i < led.Segments; i++ {
		out = append(out, fmt.Sprintf("segment_%d", i+1))
	}
	return out
}

// lux is not put up on the Echo Pop, which has no light sensor, nor on the Echo Plus 2nd gen, whose counts
// are not made into lux (feature/diag/board_dot.go).
func noLux() []string {
	if layout.Churro() || layout.Lidar() {
		return []string{"lux"}
	}
	return nil
}

// radio_temperature is not put up on the Echo Plus 2nd gen, whose Wi-Fi driver gives none
// (feature/diag/board_dot.go).
func noRadioTemperature() []string {
	if layout.Lidar() {
		return []string{"radio_temperature"}
	}
	return nil
}

// headphones, whether something is in the jack, is not put up on the Echo Plus 2nd gen, whose jack has no
// switch to tell (speaker.HasJackDetect).
func noHeadphones() []string {
	if !speaker.HasJackDetect() {
		return []string{"headphones"}
	}
	return nil
}

// speaker_eq and clearer_speech are not put up on the Echo Plus 2nd gen, which has no driver tuning yet, nor on
// the Smart Clock Essential (media.Player.EQAvailable).
func noEQ() []string {
	if (layout.Lidar() || layout.Iris()) && !speaker.DriverTuning {
		return []string{"speaker_eq", "clearer_speech"}
	}
	return nil
}

// audio_output is put up where there is a jack to choose (feature/media): not on the Echo Dot 5th gen.
func audioOutput() []string {
	if speaker.HasJack {
		return []string{"audio_output"}
	}
	return nil
}

// presence, presence_detection and presence_sensitivity are put up where the speaker and the microphones
// can see motion by ultrasound (feature/ultrasound): the Echo Dot 5th gen's family. wake_direction and its
// switch, send_wake_direction, are put up where the array's geometry was measured (mic.HasDirection,
// feature/detect/direction.go): not on the Echo 4th gen yet.
//
// The Echo Pop has neither: its speaker and microphones run at 48 kHz, too low for the tone
// (feature/ultrasound), and its microphones' positions have not been measured.
func presence() []string {
	var ids []string
	if layout.Cannoli() && !layout.Churro() {
		ids = append(ids, "presence", "presence_detection", "presence_sensitivity")
	}
	if mic.HasDirection() {
		ids = append(ids, "wake_direction", "send_wake_direction")
	}
	return ids
}

// timer_countdown_style is put up where the ring has a front (led.HasFront).
func timerStyle() []string {
	if led.HasFront() {
		return []string{"timer_countdown_style"}
	}
	return nil
}

// headphone_jack_sleep is put up where there is a jack (hardware/speaker/jack.go): not on the Echo Input.
func jackSleep() []string {
	if speaker.JackSleepPossible() {
		return []string{"headphone_jack_sleep"}
	}
	return nil
}

func louderTop() []string {
	if speaker.LouderTopPossible() {
		return []string{"louder_top_volume"}
	}
	return nil
}

// actionsNotOnThisDevice is what the Echo Dot must never offer, and which component would: the fixed
// network address, since the Dot's image has a techo5-net of its own that joins Wi-Fi when run and
// knows nothing of one (lib/wifi/address_dot.go).
var actionsNotOnThisDevice = map[string]string{"network_address": "wifiwatch"}
