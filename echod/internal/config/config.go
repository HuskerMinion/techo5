// Package config is everything the device is set to, and the one place that decides it.
//
// Reading takes no lock and carries no default:
//
//	c := config.Get()
//	c.Speaker.Volume
//
// Writing names the thing being changed, and persists it:
//
//	config.Set().Speaker().Volume(8)
//
// Each part of the device gets a file here holding its own struct, its defaults and its writer, so
// a setting and everything about it is in one place. Nothing distinguishes "never set" from "set to
// the default": loading starts from the defaults and lets the file write over what it mentions.
//
// The values the user can choose between are named here too, as closed sets of identifiers with a
// label — the identifier is written to the file and branched on, the label is what Home Assistant
// shows. Keeping both here means persistence does not import the subsystem a setting belongs to,
// and the subsystem does not import persistence.
package config

import "fmt"

// Config is what the device is set to.
type Config struct {
	Device         Device         `json:"-"`
	Speaker        Speaker        `json:"speaker"`
	Microphone     Microphone     `json:"microphone"`
	Wake           Wake           `json:"wake"`
	Ring           Ring           `json:"ring"`
	Update         Update         `json:"update"`
	Bluetooth      Bluetooth      `json:"bluetooth"`
	Diag           Diag           `json:"diag"`
	Media          Media          `json:"media"`
	Sendspin       Sendspin       `json:"sendspin"`
	Snapcast       Snapcast       `json:"snapcast,omitempty"`
	MusicAssistant MusicAssistant `json:"music_assistant,omitempty"`
	BookPlaces     BookPlaces     `json:"book_places,omitempty"` // unused since #524; kept so an old state.json loads
	TalkBack       TalkBack       `json:"talk_back,omitempty"`
	Doorbell       Doorbell       `json:"doorbell,omitempty"`
	Streaming      Streaming      `json:"streaming,omitempty"`
	Presence       Presence       `json:"presence,omitempty"`
	Screen         Screen         `json:"screen"`
	Home           Home           `json:"home"`
	Security       Security       `json:"security"`
	Alarms         Alarms         `json:"alarms"`
	Timers         Timers         `json:"timers"`
	Dashboard      Dashboard      `json:"dashboard"`
	Calendar       Calendar       `json:"calendar"`
	Cast           Cast           `json:"cast"`
	Todo           Todo           `json:"todo,omitempty"`
	Brain          Brain          `json:"brain"`
	Deck           Deck           `json:"deck,omitempty"`
	Video          Video          `json:"video,omitempty"`
	Tailscale      Tailscale      `json:"tailscale"`
	Netbird        Netbird        `json:"netbird"` // the built-in NetBird's, gone since #580 (netbird.go)
	Nearest        Nearest        `json:"nearest,omitempty"`
	Remote         Remote         `json:"remote,omitempty"`
	CamStream      CamStream      `json:"cam_stream,omitempty"`
	Share          Share          `json:"share,omitempty"`
	Realtime       Realtime       `json:"realtime,omitempty"`
	Tessera        Tessera        `json:"tessera,omitempty"`
	WifiQuiet      WifiQuiet      `json:"wifi_quiet,omitempty"`
	WifiBand       WifiBand       `json:"wifi_band,omitempty"`
	WallClock      WallClock      `json:"wall_clock,omitempty"`
	ClockDisplay   ClockDisplay   `json:"clock_display,omitzero"`
	FirstRun       FirstRun       `json:"first_run,omitempty"`
	Maintenance    Maintenance    `json:"maintenance,omitzero"`
	SetupPage      SetupPage      `json:"setup_page,omitzero"`
	Zigbee         Zigbee         `json:"zigbee,omitzero"`
}

// Defaults is a device nobody has set anything on.
func Defaults() Config {
	return Config{
		Speaker:    defaultSpeaker(),
		Microphone: defaultMicrophone(),
		Ring:       defaultRing(),
		Update:     defaultUpdate(),
		Bluetooth:  defaultBluetooth(),
		Diag:       defaultDiag(),
		Media:      defaultMedia(),
		Sendspin:   defaultSendspin(),
		Screen:     defaultScreen(),
		Home:       defaultHome(),
		Security:   defaultSecurity(),

		// Only the stop word. The slots are absent until something chooses one, and Slot fills in the
		// defaults for whichever have not been.
		Wake: Wake{Words: defaultWords(), Stop: defaultStop()},
	}
}

// Device is what echod was told at start-up rather than what anyone chose. It is read like
// everything else, and not written to the file: the next process is told again.
//
// Nothing here is readable until boot has called Started, so a component built during init must not
// reach for it.
type Device struct {
	Name string
	Addr string
}

// Writer is what Set hands back: one method per part of the device, each with its own settings.
//
// Nothing here holds a lock. The leaf call does the whole thing — take the lock, change the value,
// write the file — and returns whether the file was written.
type Writer struct{ st *Store }

func (w Writer) Speaker() SpeakerWriter               { return SpeakerWriter(w) }
func (w Writer) Microphone() MicrophoneWriter         { return MicrophoneWriter(w) }
func (w Writer) Ring() RingWriter                     { return RingWriter(w) }
func (w Writer) Update() UpdateWriter                 { return UpdateWriter(w) }
func (w Writer) Bluetooth() BluetoothWriter           { return BluetoothWriter(w) }
func (w Writer) Screen() ScreenWriter                 { return ScreenWriter(w) }
func (w Writer) Diag() DiagWriter                     { return DiagWriter(w) }
func (w Writer) Media() MediaWriter                   { return MediaWriter(w) }
func (w Writer) Security() SecurityWriter             { return SecurityWriter(w) }
func (w Writer) Alarms() AlarmsWriter                 { return AlarmsWriter(w) }
func (w Writer) Timers() TimersWriter                 { return TimersWriter(w) }
func (w Writer) Sendspin() SendspinWriter             { return SendspinWriter(w) }
func (w Writer) Snapcast() SnapcastWriter             { return SnapcastWriter(w) }
func (w Writer) MusicAssistant() MusicAssistantWriter { return MusicAssistantWriter(w) }
func (w Writer) Home() HomeWriter                     { return HomeWriter(w) }
func (w Writer) Dashboard() DashboardWriter           { return DashboardWriter(w) }
func (w Writer) Calendar() CalendarWriter             { return CalendarWriter(w) }
func (w Writer) Cast() CastWriter                     { return CastWriter(w) }
func (w Writer) Todo() TodoWriter                     { return TodoWriter(w) }
func (w Writer) Brain() BrainWriter                   { return BrainWriter(w) }
func (w Writer) TalkBack() TalkBackWriter             { return TalkBackWriter(w) }
func (w Writer) Doorbell() DoorbellWriter             { return DoorbellWriter(w) }
func (w Writer) Streaming() StreamingWriter           { return StreamingWriter(w) }
func (w Writer) Presence() PresenceWriter             { return PresenceWriter(w) }
func (w Writer) Deck() DeckWriter                     { return DeckWriter(w) }
func (w Writer) Video() VideoWriter                   { return VideoWriter(w) }
func (w Writer) Tailscale() TailscaleWriter           { return TailscaleWriter(w) }
func (w Writer) Netbird() NetbirdWriter               { return NetbirdWriter(w) }
func (w Writer) Nearest() NearestWriter               { return NearestWriter(w) }
func (w Writer) SetupPage() SetupPageWriter           { return SetupPageWriter(w) }
func (w Writer) Remote() RemoteWriter                 { return RemoteWriter(w) }
func (w Writer) CamStream() CamStreamWriter           { return CamStreamWriter(w) }
func (w Writer) Share() ShareWriter                   { return ShareWriter(w) }
func (w Writer) Realtime() RealtimeWriter             { return RealtimeWriter(w) }
func (w Writer) Tessera() TesseraWriter               { return TesseraWriter(w) }
func (w Writer) WifiQuiet() WifiQuietWriter           { return WifiQuietWriter(w) }
func (w Writer) WifiBand() WifiBandWriter             { return WifiBandWriter(w) }
func (w Writer) WallClock() WallClockWriter           { return WallClockWriter(w) }
func (w Writer) ClockDisplay() ClockDisplayWriter     { return ClockDisplayWriter(w) }
func (w Writer) Maintenance() MaintenanceWriter       { return MaintenanceWriter(w) }
func (w Writer) Zigbee() ZigbeeWriter                 { return ZigbeeWriter(w) }

// Wake names one slot, since every wake word setting belongs to one.
func (w Writer) Wake(slot int) WakeWriter { return WakeWriter{st: w.st, slot: slot} }

// Stop is the stop word, which is not a slot.
func (w Writer) Stop() StopWriter { return StopWriter(w) }

// Hangup is the hang-up word, which is not a slot either.
func (w Writer) Hangup() HangupWriter { return HangupWriter(w) }

// VolumeDown is the volume down word, which is not a slot either.
func (w Writer) VolumeDown() VolumeDownWriter { return VolumeDownWriter(w) }

// VolumeUp is the volume up word, which is not a slot either.
func (w Writer) VolumeUp() VolumeUpWriter { return VolumeUpWriter(w) }

// NextSong is the next song word, which is not a slot either.
func (w Writer) NextSong() NextSongWriter { return NextSongWriter(w) }

// OnHA is Home Assistant's wake word engine.
func (w Writer) OnHA() OnHAWriter { return OnHAWriter(w) }

// NoneChosen records whether "No wake word" was chosen on purpose.
func (w Writer) NoneChosen(v bool) error {
	return w.st.Update(func(c *Config) { c.Wake.NoneChosen = v })
}

// KeepClips records whether the device keeps clips of the wake word. An on that could not be saved is
// taken back, as the recorder stays off for it; an off holds either way, as the recorder stops anyway,
// and goes to disk with the next change saved if not with this one.
func (w Writer) KeepClips(v bool) error {
	if v {
		return w.st.UpdateOrUndo(func(c *Config) { c.Wake.KeepClips = true })
	}
	return w.st.Update(func(c *Config) { c.Wake.KeepClips = false })
}

// SendDirection records whether Wake word direction is sent to Home Assistant.
func (w Writer) SendDirection(v bool) error {
	return w.st.Update(func(c *Config) { c.Wake.SendDirection = v })
}

func errSlot(n int) error { return fmt.Errorf("config: wake slot %d", n) }

// Labeled is a setting whose values name themselves. The entity layer binds any of these to a
// select without knowing which setting it is.
type Labeled interface{ Label() string }

// Labels is the list Home Assistant shows for a set of values, in the order given.
func Labels[T Labeled](values []T) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, v.Label())
	}
	return out
}

// ByLabel resolves what Home Assistant sent back to the value it names. A select speaks labels,
// everything else speaks values, and this is the one place the two meet.
func ByLabel[T Labeled](values []T, label string) (T, bool) {
	for _, v := range values {
		if v.Label() == label {
			return v, true
		}
	}
	var zero T
	return zero, false
}
