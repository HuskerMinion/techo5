//go:build panel

package all

import "github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen"

// No app answers in a test: the screen gives up on it at once rather than waiting for it at every
// restore of every setting (panelscreen.DialWait), which took this package past its ten minutes.
func init() { panelscreen.DialWait = 0 }

// notOnPanel is what a TECHO5 Panel leaves out of the Show's list, as a tablet has it (layout.OnAndroid
// is true in a panel build, tests too): the app updates itself, so there is no channel to follow; an
// app has no AirPlay or Spotify Connect programs to run (streaming.Here) and no techo5-ffmpeg, so no
// camera stream (home's cameraStreamHere) — the video player is there, but the app plays it
// (video.Here, panel.go); Android has the Bluetooth
// radio and lends BLE reports/one GATT slot; Bluetooth audio stays in Android (btaudio stands down on
// Android); Android's radio is not BlueZ, so the wall clock's RFCOMM bridge is not there either
// (wallclock.Here); and the tablet's camera is Android's, so there is no camera page (security's cameraPage).
// Add-ons run here as wasm modules (feature/addons, wasmHost), so the add-on listening sensor is
// there as it is on an Echo: no wasm add-on can hold the microphone until the host offers the mic
// paths (serve.ErrStreamCaps), but the sensor honestly says so, as it does on an Echo with none.
// ifTabletReads is what a TECHO5 Panel offers only where the tablet lets an app read it (diag.Entities,
// techo5-panel#16), so it depends on the machine the test runs on and is left out of both lists.
var ifTabletReads = []string{"cpu_temperature", "radio_temperature", "load_average", "wifi_signal", "wifi_received", "wifi_sent", "lux"}

var notOnPanel = []string{
	"update_channel", "airplay", "airplay_sets_volume", "spotify_connect",
	"camera_live", "camera_sound",
	"bluetooth_audio", "bluetooth_disconnect", "bluetooth_forget", "bluetooth_forget_phones", "bluetooth_pairing",
	"bluetooth_phone_pairing", "bluetooth_reconnect", "bluetooth_reconnect_phone", "bluetooth_secure_connections",
	"bluetooth_sets_volume", "camera_web_access", "screen_night_warmth",
	// The wall clock bridge needs BlueZ over BR/EDR (wallclock.Here is false on Android).
	"wall_clock", "wall_clock_last_sync", "wall_clock_pair", "wall_clock_status", "wall_clock_sync",
	// A tablet's keys are Android's: the app hands the daemon no buttons (hardware/buttons.Here).
	"button_action", "button_mute", "button_volume_down", "button_volume_up",
	// The hotplug governor is the kernel's, which an app may not write (diag's coresHere).
	"min_cores",
	// Kernel and eMMC self-checks inspect a Linux image's root, mounts and procfs, not an Android app sandbox.
	"security_check",
	// A tablet's Wi-Fi is Android's (wifiquiet).
	"wifi_prefer_5ghz", "wifi_quiet_hours", "wifi_quiet_hours_end", "wifi_quiet_hours_start",
	// The next alarm on the night clock is the Echo Show 5's and Show 8's (feature/display night_alarm.go).
	"screen_night_alarm",
	// A tablet has no mute light, so its header always says the microphone is off (feature/display
	// mic_off_pill.go).
	"screen_microphone_off",
}

// onlyOnPanel is what a panel adds: Android can silence a tablet's microphone under the app.
var onlyOnPanel = []string{"microphone_silent"}
