package config

// Speaker is how loud the device is, how voice is stretched to the playback rate, and whether the
// driver's tuning is applied.
type Speaker struct {
	Volume int `json:"volume"`
	// GainDB is an optional boost in dB over the vendor's gain, zero being the vendor's: the TAS5805M
	// amplifier's on a Show 5 that has one, the codec's speaker driver on the Echo Dot and Echo 2nd gen.
	// The same 1 dB a step on each, and this device's own (KeepOwn, not shared).
	GainDB     int        `json:"gain_db,omitempty"`
	Resampling Resampling `json:"resampling"`
	ASP        bool       `json:"asp"`
	// Stereo preserves separate L/R on athena when explicitly chosen.
	// False/missing means the original mono behavior and survives upgrades.
	Stereo     bool       `json:"stereo,omitempty"`
	OutputMode OutputMode `json:"output_mode,omitempty"`

	// QuietHours is when the device makes no sound of its own, as "22-7", empty for never. See
	// quiet.go for what that does and does not cover.
	QuietHours string `json:"quiet_hours,omitempty"`

	// NightVolume is the most the device plays at through quiet hours, in volume steps, 0 for no limit.
	// DayVolume is the level it was turned down from, kept so it goes back there when the hours end,
	// 0 when it was not turned down; NightSet is the level it was turned down to, which is how a level
	// somebody chose overnight is told from the one night volume set. See media/night.go.
	NightVolume int `json:"night_volume,omitempty"`
	DayVolume   int `json:"day_volume,omitempty"`
	NightSet    int `json:"night_set,omitempty"`
	// NightOf is the night night volume last looked at as quiet hours started, the date they began
	// on, so a restart inside the same hours does not turn down a device somebody turned up since.
	NightOf string `json:"night_of,omitempty"`

	// VoiceOffset and CallOffset are how far the assistant's voice (replies, announcements and the
	// device's spoken words, never music) and a call's audio (the intercom and the phone) sit from the
	// volume, in volume steps: negative is quieter, positive louder, zero the volume itself, which is
	// what a device that never set them plays at. A raise stops at the night volume through quiet hours,
	// and a muted or zero volume keeps both silent (speaker.LaneStep).
	VoiceOffset int `json:"voice_offset,omitempty"`
	CallOffset  int `json:"call_offset,omitempty"`

	// Bass and Treble are the listener's own shelves in dB, zero for the tuning as the vendor left
	// it. They apply only while the tuning is on, since they are a stage of it (lib/asp/tone.go).
	Bass   float64 `json:"bass,omitempty"`
	Treble float64 `json:"treble,omitempty"`

	// ASPChosen is whether anybody ever set ASP themselves. Without it a saved false cannot be told
	// from a device that was never able to tune: every unit that ran a build whose tuning would not
	// load had false written back to it by the settling below, and would stay untuned forever after
	// the tuning started working. Unset means the default applies.
	ASPChosen bool `json:"asp_chosen,omitempty"`

	// ClassicSounds is TECHO5's own notes for muting and a finished timer, where the default is the
	// Home Assistant satellites' recorded ones.
	ClassicSounds bool `json:"classic_sounds,omitempty"`

	// NoBluetoothVolume keeps the device's volume its own while a phone or a computer plays to it over
	// Bluetooth: the source's volume level scales only its own audio, and neither side moves the other's
	// (btaudio's Bluetooth sets the volume, on unless this is set, #245).
	NoBluetoothVolume bool `json:"no_bluetooth_volume,omitempty"`

	// LouderSpeech compresses replies and announcements on their way to the speaker, so the quiet
	// parts of words are heard (media.Louder, #304). Off by default.
	LouderSpeech bool `json:"louder_speech,omitempty"`

	// ClearerSpeech takes the tuning's low-band lift down while replies and announcements play
	// (speaker.Player.SetClearerSpeech, techo5-dot#25). Off by default.
	ClearerSpeech bool `json:"clearer_speech,omitempty"`

	// LouderTop takes the top volume steps into the tuning hotter, where the tuning has a lift for
	// them (speaker.Player.SetLouderTop, #304). Off by default.
	LouderTop bool `json:"louder_top,omitempty"`

	// JackSleep takes the headphone path down while nothing plays, with the jack the output, so powered
	// speakers on it do not hiss between sounds (speaker.Player.SetJackSleep, #537). Off by default:
	// it pops going down and coming back.
	JackSleep bool `json:"jack_sleep,omitempty"`

	// SoundsMoved is whether the wake sounds have been moved to Home Assistant's: once, for a device
	// saved when Chirp was the default, and only for a word still on it (config.Load).
	SoundsMoved bool `json:"sounds_moved,omitempty"`
}

const (
	// VolumeSteps runs 0..30, the range Android gives STREAM_MUSIC and the one the vendor's volume
	// curves are indexed by, so a step here is a step there. Home Assistant works in 0..1.
	VolumeSteps = 30

	// Half way up, so a device nobody has turned up is audible without being startling.
	DefaultVolume = VolumeSteps / 2

	DefaultResampling = ResampleSinc

	// DefaultASP applies the driver's tuning, which is what the vendor's firmware does.
	DefaultASP = true

	// SpeakerGainMax is an optional amplifier boost, not another volume scale. Zero keeps
	// the vendor's unity gain. Boosts can distort, especially with raised bass or treble.
	SpeakerGainMax = 6
)

func defaultSpeaker() Speaker {
	return Speaker{Volume: DefaultVolume, Resampling: DefaultResampling, ASP: DefaultASP}
}

// moveSounds gives a device saved when Chirp was the default wake sound Home Assistant's instead,
// which is the default now: once, and only for a word (or its follow-up) still on Chirp, which is
// what nearly everyone had without choosing it. Anyone can choose Chirp again, and it then stays.
// SoundsMoved defaults to false so that a file saved before it existed, which does not mention it,
// reads as not moved; a new device, which has no file, starts moved (Load).
func (c *Config) moveSounds() {
	if c.Speaker.SoundsMoved {
		return
	}
	for i := range c.Wake.Words {
		if c.Wake.Words[i].Tone == ToneChirp {
			c.Wake.Words[i].Tone = ToneHA
		}
		if c.Wake.Words[i].FollowUpTone == ToneChirp {
			c.Wake.Words[i].FollowUpTone = ToneHA
		}
	}
	c.Speaker.SoundsMoved = true
}

type SpeakerWriter struct{ st *Store }

func (w SpeakerWriter) Volume(v int) error {
	return w.st.Update(func(c *Config) { c.Speaker.Volume = v })
}

func (w SpeakerWriter) GainDB(v int) error {
	return w.st.Update(func(c *Config) { c.Speaker.GainDB = max(0, min(v, SpeakerGainMax)) })
}

func (w SpeakerWriter) NightVolume(v int) error {
	return w.st.Update(func(c *Config) { c.Speaker.NightVolume = v })
}

func (w SpeakerWriter) NightOf(v string) error {
	return w.st.Update(func(c *Config) { c.Speaker.NightOf = v })
}

// Night saves where night volume turned the device down from and to, together; 0, 0 when it is not
// turned down.
func (w SpeakerWriter) Night(day, set int) error {
	return w.st.Update(func(c *Config) { c.Speaker.DayVolume, c.Speaker.NightSet = day, set })
}

// Daytime is the volume the device is at outside quiet hours: the level night volume turned it down
// from while it is turned down, else the volume itself. Anything that starts from the media volume
// and is not music, like an alarm's first ring volume, starts from this, so a night limit does not
// carry into it.
func (s Speaker) Daytime() int {
	if s.DayVolume > 0 {
		return s.DayVolume
	}
	return s.Volume
}

func (w SpeakerWriter) Resampling(v Resampling) error {
	return w.st.Update(func(c *Config) { c.Speaker.Resampling = v })
}

// Stereo saves whether athena's internal speakers play in stereo.
func (w SpeakerWriter) Stereo(on bool) error {
	return w.st.Update(func(c *Config) { c.Speaker.Stereo = on })
}

// OutputMode saves the selected audio output mode.
func (w SpeakerWriter) OutputMode(v OutputMode) error {
	return w.st.Update(func(c *Config) { c.Speaker.OutputMode = v })
}

func (w SpeakerWriter) QuietHours(v string) error {
	return w.st.Update(func(c *Config) { c.Speaker.QuietHours = v })
}

func (w SpeakerWriter) Bass(v float64) error {
	return w.st.Update(func(c *Config) { c.Speaker.Bass = v })
}

func (w SpeakerWriter) Treble(v float64) error {
	return w.st.Update(func(c *Config) { c.Speaker.Treble = v })
}

func (w SpeakerWriter) NoBluetoothVolume(v bool) error {
	return w.st.Update(func(c *Config) { c.Speaker.NoBluetoothVolume = v })
}

func (w SpeakerWriter) LouderSpeech(v bool) error {
	return w.st.Update(func(c *Config) { c.Speaker.LouderSpeech = v })
}

func (w SpeakerWriter) ClearerSpeech(v bool) error {
	return w.st.Update(func(c *Config) { c.Speaker.ClearerSpeech = v })
}

func (w SpeakerWriter) LouderTop(v bool) error {
	return w.st.Update(func(c *Config) { c.Speaker.LouderTop = v })
}

// JackSleep saves whether the headphone jack's path comes down while nothing plays.
func (w SpeakerWriter) JackSleep(v bool) error {
	return w.st.Update(func(c *Config) { c.Speaker.JackSleep = v })
}

func (w SpeakerWriter) ClassicSounds(v bool) error {
	return w.st.Update(func(c *Config) { c.Speaker.ClassicSounds = v })
}

// ASPWanted is what the tuning should be set to: what somebody chose, or the default until somebody
// does. It is what they asked for, never what the device managed, so a device that could not tune
// yesterday tunes today without anybody touching it.
func (s Speaker) ASPWanted() bool {
	if !s.ASPChosen {
		return DefaultASP
	}
	return s.ASP
}

// ASP records what somebody asked for, and that they asked. What the device managed is not saved:
// see ASPWanted.
func (w SpeakerWriter) ASP(v bool) error {
	return w.st.Update(func(c *Config) { c.Speaker.ASP, c.Speaker.ASPChosen = v, true })
}

// OutputMode selects automatic routing, the speaker, headphones when plugged in, both at once, or the
// speaker with the jack an input.
type OutputMode string

const (
	OutputModeAuto      OutputMode = ""
	OutputModeSpeaker   OutputMode = "speaker"
	OutputModeHeadphone OutputMode = "headphone"
	OutputModeBoth      OutputMode = "both"
	OutputModeLineIn    OutputMode = "line_in"
)

// Resampling is how the 16 kHz voice a pipeline sends is stretched to the 48 kHz the codec takes.
type Resampling string

const (
	// ResampleSinc interpolates through a low pass at the input's Nyquist, which is the correct
	// answer and what the device uses unless told otherwise.
	ResampleSinc Resampling = "sinc"

	// ResampleLinear draws a straight line between input samples. It attenuates the images rather
	// than removing them, for a fraction of the work.
	ResampleLinear Resampling = "linear"

	// ResampleHold repeats each input sample, which is what the device did before any of this and
	// leaves the images in full.
	ResampleHold Resampling = "hold"
)

// Label is how the setting is shown.
func (r Resampling) Label() string {
	switch r {
	case ResampleSinc:
		return "Band limited"
	case ResampleLinear:
		return "Linear"
	case ResampleHold:
		return "Repeat samples"
	}
	return string(r)
}

// VoiceOffset saves how far the assistant's voice sits from the volume, clamped to the range of steps.
func (w SpeakerWriter) VoiceOffset(v int) error {
	return w.st.Update(func(c *Config) { c.Speaker.VoiceOffset = ClampOffset(v) })
}

// CallOffset saves how far a call's audio sits from the volume, clamped to the range of steps.
func (w SpeakerWriter) CallOffset(v int) error {
	return w.st.Update(func(c *Config) { c.Speaker.CallOffset = ClampOffset(v) })
}

// ClampOffset keeps an offset from the volume within one volume range either way.
func ClampOffset(v int) int { return max(-VolumeSteps, min(v, VolumeSteps)) }
