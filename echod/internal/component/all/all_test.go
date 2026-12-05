package all

import (
	"slices"
	"strings"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// The machine the tests run on has no amplifier, but may have an I2C bus that cannot say so: the
// speaker gain is left out, as on a unit whose mixer has said it has none.
func init() { speaker.GainPossible = func() bool { return false } }

// registered is the base inventory of entities, by object id.
//
// This is an inventory, not a contract: renaming one is fine, and the list is meant to be edited
// deliberately when that happens. What it catches is a component that stopped registering — which
// costs nothing at build time and shows up as an entity quietly missing from Home Assistant.
var registered = []string{
	"alarm_snooze",
	"alarm_snooze_length",
	"alarm_sound",
	"alarm_sounding",
	"alarm_stop",
	"assistant_replies_into_calls",
	"alarm_words",
	"alarm_gets_louder",
	"ambient_noise",
	"ambient_noise_sensor",
	"baby_monitor",
	"baby_monitor_listening",
	"baby_monitor_light",
	"bass",
	"ble_advertisements",
	"bluetooth_audio",
	"bluetooth_disconnect",
	"bluetooth_forget",
	"bluetooth_forget_phones",
	"bluetooth_pairing",
	"bluetooth_phone_pairing",
	"bluetooth_proxy",
	"bluetooth_proxy_connections",
	"bluetooth_reconnect",
	"bluetooth_reconnect_phone",
	"bluetooth_secure_connections",
	"bluetooth_sets_volume",
	"button_mute",
	"button_volume_down",
	"button_volume_up",
	"cached_data",
	
	
	
	
	
	
	"camera_live",
	"camera_sound",
	"camera_web_access",
	"cancel_request",
	"check_for_updates",
	"clap_gesture",
	"clap_sensitivity",
	"confirm_below_nearest_score",
	"confirm_threshold",
	"confirm_wake_with_home_assistant",
	"cpu_cores",
	"cpu_cores_online",
	"cpu_temperature",
	"dlna",
	"duck_on_near_miss",
	"failure_effect",
	"firmware",
	"follow_up_1",
	"follow_up_2",
	"follow_up_tone_1",
	"follow_up_tone_2",
	"follow_ups_1",
	"follow_ups_2",
	"free_space",
	"hardware_color",
	"hangup_word",
	"hangup_word_threshold",
	"headphones",
	"next_track",
	"previous_track",
	"hear_call_under_assistant",
	"phone_plain_sip",
	"call_contacts_by_voice",
	"call_volume",
	"home_assistant_sounds",
	"house_word",
	"insecure_tls",
	"intercom_auto_answer_delay",
	"intercom_do_not_disturb",
	"intercom_drop_in",
	"ip_address",
	"keep_recordings_1",
	"keep_recordings_2",
	"keep_wake_clips",
	"send_wake_clips_to",
	"last_boot",
	"last_heard",
	"last_reply",
	"last_wake_score",
	"wake_word_problem",
	"last_wake_word",
	"send_voice_text",
	"load_average",
	"cpu_usage",
	"wake_word_load",
	"wake_frames",
	"worst_wake_frame",
	"louder_speech",
	"clearer_speech",
	"lux",
	"lyrics",
	"max_listen_1",
	"max_listen_2",
	"max_think_1",
	"max_think_2",
	"media_duck_level",
	"media_on_turn",
	"memory_available",
	"metrics_interval",
	"mic_mute",
	"microphone_asp_active",
	"microphone_asp_selected",
	"microphone_cancel_echo",
	"microphone_echo_canceller",
	"microphone_end_of_speech",
	"microphone_end_of_speech_pause",
	"microphone_gain",
	"microphone_leveling",
	"microphone_mixing",
	"microphone_noise_reduction",
	"microphone_preroll_with_sound",
	"microphone_sensitivity",
	"min_cores",
	"missed_ring",
	"mute_led_brightness",
	"nearest_device_answers",
	"nearest_device_offset",
	"nearest_device_window",
	"next_alarm",
	"next_scheduled_alarm",
	"next_timer",
	"next_timer_ends",
	"alarms_on",
	"next_song_word",
	"next_song_word_threshold",
	"night_volume",
	"noise_layer_1",
	"noise_layer_2",
	"now_playing_album",
	"now_playing_artist",
	"now_playing_follows",
	"now_playing_source",
	"now_playing_state",
	"now_playing_title",
	"phone",
	"phone_answer",
	"phone_hangup",
	"phone_peer",
	"phone_ring_sound",
	"purge_cache",
	"quiet_hours",
	"radar_source",
	"radio_artist",
	"radio_station",
	"radio_temperature",
	"radio_title",
	"record_takes",
	"remote_api",
	"reply_buffer_1",
	"reply_buffer_2",
	"reply_delivery_1",
	"reply_delivery_2",
	"replying_effect_1",
	"replying_effect_2",
	"restart",
	"ring",
	"ring_muted",
	"ring_volume",
	"room_floor",
	"room_level",
	"room_reaction",
	"screen",
	
	
	"screen_auto_brightness",
	
	
	
	
	
	
	
	"screen_dashboard",
	"screen_dashboard_idle",
	"screen_dashboard_kiosk",
	"screen_dashboard_view",
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	"screen_touched",
	
	
	"screen_web_access",
	"segment_1",
	"segment_10",
	"segment_11",
	"segment_12",
	"segment_2",
	"segment_3",
	"segment_4",
	"segment_5",
	"segment_6",
	"segment_7",
	"segment_8",
	"segment_9",
	"sendspin",
	"sendspin_delay",
	"sendspin_state",
	"settings_lock",
	"settings_sharing",
	"setup_asking",
	"setup_let_in",
	"setup_page",
	"sleep_timer",
	"slideshow_folder",
	"slideshow_interval",
	"slideshow_mode",
	"slideshow_screensaver_idle",
	"slideshow_screensaver_overlay",
	"slideshow_screensaver_position",
	
	
	"slideshow_screensaver_weather",
	"slideshow_shuffle",
	"slideshow_subfolders",
	"slideshow_weather_art",
	"slideshow_whole_photo",
	"slideshow_caption",
	"cast",
	"cast_state",
	"slideshow_countdown",
	"slideshow_pairs",
	"immich_favorites",
	"immich_from",
	"immich_person",
	"immich_to",
	"snapcast",
	"snapcast_server",
	"snapcast_state",
	"sounding",
	"sounding_what",
	"speaker",
	"speaker_eq",
	"stop_word",
	"stop_word_sensitivity",
	"talk_back",
	"tessera_screen",
	"test_playback",
	"thinking_effect_1",
	"thinking_effect_2",
	"timer_sounding",
	"timers",
	"treble",
	"update_automatically",
	"update_channel",
	"update_outcome",
	"update_status",
	"voice_resampling",
	"voice_volume",
	"volume",
	"volume_down_word",
	"volume_down_word_threshold",
	"volume_up_word",
	"volume_up_word_threshold",
	"wake_assistant_1",
	"wake_assistant_2",
	"wake_call_1",
	"wake_call_2",
	"wake_clips",
	"wake_clips_by_kind",
	"wake_clips_send_status",
	"wake_clips_unsent",
	"wake_effect_1",
	"wake_effect_2",
	"wake_light_brightness",
	"wake_light_minutes",
	"wake_light_color",
	"wake_playing_threshold_1",
	"wake_playing_threshold_2",
	"wake_threshold_1",
	"wake_word_during_calls",
	"wake_threshold_2",
	"wake_tone_1",
	"wake_tone_2",
	"wake_word_on_home_assistant",
	"wall_clock",
	"wall_clock_pair",
	"wall_clock_status",
	"weather_alerts",
	"weather_source",
	"wifi_prefer_5ghz",
	"wifi_quiet_hours",
	"wifi_quiet_hours_end",
	"wifi_quiet_hours_start",
	"wifi_received",
	"wifi_sent",
	"wifi_signal",
	
	
	
	"screen_dashboard_return",
	"screen_dashboard_tiles",
	"screen_dashboard_layout",
	"screen_dashboard_handle",
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
	
}

func TestEveryComponentStillRegisters(t *testing.T) {
	var got []string
	for _, e := range component.Default().Entities() {
		got = append(got, objectID(e))
	}
	slices.Sort(got)

	want := slices.DeleteFunc(slices.Clone(registered), func(id string) bool { return slices.Contains(notOnThisDevice, id) })
	want = append(want, deviceSpecific...)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("registered entities changed\n got: %s\nwant: %s",
			strings.Join(got, " "), strings.Join(want, " "))
	}
}

// Two components claiming one object id is a collision Home Assistant resolves by keeping one of
// them, silently.
func TestNoDuplicateObjectIDs(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range component.Default().Entities() {
		id := objectID(e)
		if seen[id] {
			t.Errorf("two components registered %q", id)
		}
		seen[id] = true
	}
}

// Every component has a name, which is what its log lines and its status are keyed on.
func TestEveryComponentIsNamed(t *testing.T) {
	for _, c := range component.Default().All() {
		if c.Name() == "" {
			t.Errorf("%T has no name", c)
		}
	}
}

// objectID reads the id off whatever kind of entity it is, through the Base every one embeds.
func objectID(e esphome.Entity) string {
	type based interface{ Object() string }
	if b, ok := e.(based); ok {
		return b.Object()
	}
	return ""
}
