package addonapi

import "context"

// Stage 4 ("device1"): more about the device an add-on runs on and the turns it hears, read only
// (docs/addon-api.md, "Stage 4: the device"). Nothing here changes a setting of the device, turns its
// microphones on, or carries words or audio.

// LevelDevice1 is stage 4's: the turn and near_miss events (with voice.events), the buttons, the
// device's state, its alarms and timers, and the locale and shutdown events.
const LevelDevice1 = "device1"

// Stage 4's capabilities. Each is an ordinary line on the consent screen.
const (
	// CapButtons is told when the device's buttons are pressed, as Home Assistant's button events tell
	// it; the device still does what it always does with the press.
	CapButtons = "buttons"
	// CapDeviceState knows the microphones' mute, the volume and the speaker's mute, the screen, quiet hours, Do not disturb,
	// and whether Home Assistant and Wi-Fi are connected.
	CapDeviceState = "device.state"
	// CapAlarmsRead sees the alarms and timers set on the device, and changes none of them.
	CapAlarmsRead = "alarms.read"
)

// Stage 4's ops.
const (
	OpDeviceStatus = "device.status"
	OpAlarmsList   = "alarms.list"
)

// Stage 4's events.
const (
	// EventTurn (voice.events) is what a turn was, once it is over.
	EventTurn = "turn"
	// EventNearMiss (voice.events) is a wake word that came close and fell short.
	EventNearMiss = "near_miss"
	// EventButton (buttons) is a press of one of the device's buttons.
	EventButton = "button"
	// EventDeviceState (device.state) is the device's state again, all of it, after a field changed.
	EventDeviceState = "device.state"
	// EventAlarms (alarms.read) is the device's alarms and timers again, after any changed.
	EventAlarms = "alarms"
	// EventLocale goes to every add-on when the time zone, the 24-hour clock, the units or the text
	// size changes.
	EventLocale = "locale"
	// EventShutdown goes to every add-on before the daemon stops it.
	EventShutdown = "shutdown"
)

// A turn's trigger, ending and reason, as the esphome.techo5_voice event names them.
const (
	TriggerWakeWord      = "wake_word"
	TriggerButton        = "button"
	TriggerFollowUp      = "follow_up"
	TriggerHomeAssistant = "home_assistant"

	EndedAnswered = "answered"
	EndedNoSpeech = "no_speech"
	EndedCanceled = "canceled"
	EndedError    = "error"
)

// TurnReport is a turn event's data: the fields of the esphome.techo5_voice event Home Assistant gets,
// without the words, and with numbers as JSON numbers. A phase the turn never reached has no duration.
type TurnReport struct {
	ID          string   `json:"id"`
	Trigger     string   `json:"trigger"`
	WakeWord    string   `json:"wake_word,omitempty"`
	WakeScore   float64  `json:"wake_score,omitempty"`
	WakeClarity *float64 `json:"wake_clarity,omitempty"`
	Ended       string   `json:"ended"`
	Reason      string   `json:"reason,omitempty"`
	Error       string   `json:"error,omitempty"`
	ListenMs    int64    `json:"listen_ms,omitempty"`
	ThinkMs     int64    `json:"think_ms,omitempty"`
	ReplyMs     int64    `json:"reply_ms,omitempty"`
}

// NearMiss is a near_miss event's data: the wake word's id, the peak it reached, and the score it had
// to reach.
type NearMiss struct {
	WakeWord string  `json:"wake_word"`
	Peak     float64 `json:"peak"`
	Cutoff   float64 `json:"cutoff"`
}

// Buttons, and the presses a button event says, as Home Assistant's button events name them.
const (
	ButtonAction     = "action"
	ButtonMute       = "mute"
	ButtonVolumeDown = "volume_down"
	ButtonVolumeUp   = "volume_up"
	ButtonPower      = "power"

	PressPress  = "press"
	PressHold   = "hold"
	PressLong   = "long_hold"
	PressDouble = "double_press"
	PressTriple = "triple_press"
)

// ButtonEvent is a button event's data.
type ButtonEvent struct {
	Button string `json:"button"`
	Press  string `json:"press"`
	// Claimed is true for a press this add-on claimed (buttons.claim): the device left it to it.
	Claimed bool `json:"claimed,omitempty"`
}

// Screen states, DeviceState's Screen.
const (
	ScreenOn  = "on"
	ScreenDim = "dim"
	ScreenOff = "off"
)

// WiFi is the device's Wi-Fi in DeviceState: joined to a network or not, and the signal in dBm when it
// is known.
type WiFi struct {
	Connected bool `json:"connected"`
	SignalDBm *int `json:"signal_dbm,omitempty"`
}

// DeviceState is device.status's answer and a device.state event's data: the device's state now, all of
// it. Muted is the microphones' mute, SpeakerMuted the speaker's. Screen is empty (left out) on a device
// without a screen.
type DeviceState struct {
	Muted        bool    `json:"muted"`
	Volume       float64 `json:"volume"`
	SpeakerMuted bool    `json:"speaker_muted"`
	Screen       string  `json:"screen,omitempty"`
	Night        bool    `json:"night"`
	DoNotDisturb bool    `json:"do_not_disturb"`
	QuietHours   bool    `json:"quiet_hours"`
	Home         bool    `json:"home"`
	WiFi         WiFi    `json:"wifi"`
}

// Limits of the alarms an add-on is told.
const (
	// MaxListedAlarms and MaxListedTimers are the most of each an alarms list holds, the soonest first.
	MaxListedAlarms = 32
	MaxListedTimers = 32
	// MaxAlarmLabel is the most characters of an alarm's or a timer's label.
	MaxAlarmLabel = 64
)

// DeviceAlarm is one of the device's alarms. Time is 24-hour "06:30"; Days the days it rings
// ("sun".."sat"), empty for one that rings once; Next when it rings next (RFC 3339, the device's time
// zone), left out for one that is off or will not ring again.
type DeviceAlarm struct {
	ID    string   `json:"id"`
	Time  string   `json:"time"`
	Days  []string `json:"days"`
	On    bool     `json:"on"`
	Next  string   `json:"next,omitempty"`
	Label string   `json:"label,omitempty"`
}

// DeviceTimer is one of the device's timers. Ends is when it rings (RFC 3339), left out for one that is
// paused; Seconds its whole length.
type DeviceTimer struct {
	ID      string `json:"id"`
	Ends    string `json:"ends,omitempty"`
	Seconds int    `json:"seconds"`
	Label   string `json:"label,omitempty"`
}

// Alarms is alarms.list's answer and an alarms event's data.
type Alarms struct {
	Alarms []DeviceAlarm `json:"alarms"`
	Timers []DeviceTimer `json:"timers"`
}

// Units, Locale's Units.
const (
	UnitsF = "F"
	UnitsC = "C"
)

// Locale is a locale event's data: the device's settings an add-on draws times, temperatures and text
// by, as hello's device has them.
type Locale struct {
	TimeZone string `json:"time_zone"`
	Clock24  bool   `json:"clock_24"`
	Units    string `json:"units"`
	TextSize int    `json:"text_size"`
}

// Why an add-on is being stopped, a shutdown event's Why.
const (
	ShutdownRestart = "restart" // the daemon restarts
	ShutdownUpdate  = "update"  // an update of TECHO5 or of this add-on is being put in
	ShutdownReboot  = "reboot"  // the device reboots
	ShutdownStop    = "stop"    // the owner stopped this add-on, or it was stopped for its storage
	ShutdownRemove  = "remove"  // the owner removes this add-on
)

// Shutdown is a shutdown event's data: why the add-on is being stopped, and how many milliseconds it has
// before it is.
type Shutdown struct {
	Why  string `json:"why"`
	InMs int64  `json:"in_ms"`
}

// DeviceStatus is the device's state now, with the device.state capability (device1). The device.state
// event says it again, all of it, each time a field changes; it arrives on Events (Event.Decode).
func (c *Client) DeviceStatus(ctx context.Context) (DeviceState, error) {
	var st DeviceState
	err := c.Call(ctx, OpDeviceStatus, None{}, &st)
	return st, err
}

// AlarmsList is the device's alarms and timers now, with the alarms.read capability (device1). The
// alarms event says them again each time any changes; it arrives on Events (Event.Decode).
func (c *Client) AlarmsList(ctx context.Context) (Alarms, error) {
	var a Alarms
	err := c.Call(ctx, OpAlarmsList, None{}, &a)
	return a, err
}
