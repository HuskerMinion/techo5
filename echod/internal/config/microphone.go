package config

import "time"

// Microphone is the array: whether it is cut, how it is combined, and how hard it is driven.
type Microphone struct {
	// ASP is the persisted user selection; fallback never overwrites it.
	ASP   ASPMode `json:"asp,omitempty"`
	Muted bool    `json:"muted"`
	// MutedByButton is whether the button's latch was on when the mute was last saved, so a power cut,
	// which takes the latch with it, does not bring a Dot muted with the button back live.
	MutedByButton bool `json:"muted_by_button,omitempty"`
	LEDBright     bool `json:"led_bright"`

	// Gain is the analog gain on the array's converters, in dB.
	Gain int `json:"gain"`

	// Leveling brings the mix up to the level recognition expects.
	Leveling bool `json:"leveling"`

	// Mixing is how the microphones are combined. Which one wins depends on the room.
	Mixing Mixing `json:"mixing"`

	// Cancel subtracts what the speaker is playing from what the microphones hear, so a wake word
	// during a reply competes with the room rather than with the reply.
	Cancel bool `json:"cancel"`

	// CancelEngine is which canceller does it: the built-in linear filter, or WebRTC's in a helper
	// process where the image has it.
	CancelEngine CancelEngine `json:"cancel_engine,omitempty"`

	// CallCancelEngine is which canceller runs while a call is up; empty is CancelEngine's, as at any
	// other time. WebRTC's takes out the echo the far end hears with the built-in filter, which is
	// kept outside calls for the wake word.
	CallCancelEngine CallCancelEngine `json:"call_cancel_engine,omitempty"`

	// Sensitivity is how far over the room's own floor, in dB, counts as something happening. Lower
	// notices a chair being moved; higher waits for someone to speak.
	Sensitivity int `json:"sensitivity"`

	// Denoise estimates the steady part of the room and takes it out of what the microphones heard.
	Denoise bool `json:"denoise"`

	// PipelineEnds leaves deciding when the speaker has finished to Home Assistant alone. Off, which
	// is the default, the device ends a turn itself when it hears the speaker stop.
	PipelineEnds bool `json:"pipeline_ends,omitempty"`

	// EndPause is how long the speaker has to stay quiet before the device ends a turn, in tenths of a
	// second; 0 is DefaultEndPause. Longer lets a pause to think go by, at the cost of a turn that a
	// television's words keep from ending.
	EndPause int `json:"end_pause,omitempty"`

	// PrerollWithSound sends a turn the 250 ms before the wake word was heard even when a wake sound
	// plays, as a turn with no sound gets them. Off, which is the default, a turn with a sound starts
	// where the word was heard, so the end of the wake word is not taken for the start of the request
	// (#445). On is for a request said in one breath with the wake word, which can start before the word
	// was heard: its first syllables are otherwise lost (a request to play an artist reached
	// speech-to-text as its last two syllables). It needs Cancel: without it the turn waits the sound out
	// and sends no history.
	PrerollWithSound bool `json:"preroll_with_sound,omitempty"`

	// PrerollLength is how much of what was said before a wake word was heard a turn sends, in
	// milliseconds. Zero, the default, leaves it to the device: 250 ms for a wake it heard itself, and
	// none for one Home Assistant's engine heard while streaming (Wake word on Home Assistant), whose
	// audio until then went to Home Assistant's wake word stage and not to speech-to-text.
	PrerollLength int `json:"preroll_length_ms,omitempty"`

	// Noise measures how loud the room is for the ambient noise sensor. Off unless somebody turns it on:
	// it is a new use of the microphones, even if only a number leaves them.
	Noise bool `json:"noise,omitempty"`
	// Claps listens for a double clap and tells Home Assistant (feature/clap). Off unless somebody turns
	// it on: it is a new use of the microphones, even if only an event leaves them.
	Claps bool `json:"claps,omitempty"`

	// ClapSense is how much it takes to be a double clap: Normal, or Strict for a room where a phone set
	// down or a knock on a hard desk passes for one (#373).
	ClapSense ClapSense `json:"clap_sense,omitempty"`
}

const (
	// The microphones come up live, with their LED lit. A device that came up cut, or came up cut with
	// nothing saying so, is worse than either.
	DefaultMuted     = false
	DefaultLEDBright = true

	// Analog gain on the array in dB, where the vendor ran it.
	DefaultMicGain = 20

	// Home Assistant no longer levels what a satellite sends, so the device does.
	DefaultLeveling = true

	DefaultCancel = true

	// The built-in filter. WebRTC's removes more of the music (31 dB against 27, measured on
	// cronos 2026-09-15) but its suppressor also clamps a voice talking over the music, and the
	// wake word was markedly harder to catch with it; the linear filter leaves the voice alone.
	// WebRTC stays a choice for when a clean recording matters more than the wake word.
	DefaultCancelEngine = CancelBuiltin

	// Measured on a quiet room: 0.8 dB at the 99th percentile of frames, so this is well clear of the
	// room itself and is really about brief small sounds — a chair, a keyboard.
	DefaultSensitivity = 8

	DefaultDenoise = false

	// What the recordings of real turns were measured at (lib/endpoint), and how far it can be set.
	DefaultEndPause = 6
	MinEndPause     = 6
	MaxEndPause     = 20
)

func defaultMicrophone() Microphone {
	return Microphone{
		ASP:          ASPBuiltin,
		Muted:        DefaultMuted,
		LEDBright:    DefaultLEDBright,
		Gain:         DefaultMicGain,
		Leveling:     DefaultLeveling,
		Mixing:       DefaultMixing,
		Cancel:       DefaultCancel,
		CancelEngine: DefaultCancelEngine,
		Sensitivity:  DefaultSensitivity,
		Denoise:      DefaultDenoise,
	}
}

type MicrophoneWriter struct{ st *Store }

// ASPMode is exactly the selected/active source, not a status framework.
type ASPMode string

const (
	ASPBuiltin  ASPMode = "builtin"
	ASPExternal ASPMode = "external"
)

func (v ASPMode) Label() string {
	if v == ASPExternal {
		return "External"
	}
	return "Built-in"
}
func ASPModes() []ASPMode { return []ASPMode{ASPBuiltin, ASPExternal} }
func (w MicrophoneWriter) ASP(v ASPMode) error {
	return w.st.Update(func(c *Config) { c.Microphone.ASP = v })
}

// Muted saves the mute where nothing tells who made it. Unmuting also forgets a mute by the button: one
// saved on another kernel (the Echo Dot 4th gen's 6.18) would come back when that kernel does.
func (w MicrophoneWriter) Muted(v bool) error {
	return w.st.Update(func(c *Config) {
		c.Microphone.Muted = v
		if !v {
			c.Microphone.MutedByButton = false
		}
	})
}

// MuteState saves the mute and who made it in one write.
func (w MicrophoneWriter) MuteState(muted, byButton bool) error {
	return w.st.Update(func(c *Config) { c.Microphone.Muted, c.Microphone.MutedByButton = muted, byButton })
}

func (w MicrophoneWriter) LEDBright(v bool) error {
	return w.st.Update(func(c *Config) { c.Microphone.LEDBright = v })
}

func (w MicrophoneWriter) Gain(db int) error {
	return w.st.Update(func(c *Config) { c.Microphone.Gain = db })
}

func (w MicrophoneWriter) Leveling(v bool) error {
	return w.st.Update(func(c *Config) { c.Microphone.Leveling = v })
}

func (w MicrophoneWriter) Mixing(v Mixing) error {
	return w.st.Update(func(c *Config) { c.Microphone.Mixing = v })
}

func (w MicrophoneWriter) Cancel(v bool) error {
	return w.st.Update(func(c *Config) { c.Microphone.Cancel = v })
}

func (w MicrophoneWriter) CancelEngine(v CancelEngine) error {
	return w.st.Update(func(c *Config) { c.Microphone.CancelEngine = v })
}

func (w MicrophoneWriter) CallCancelEngine(v CallCancelEngine) error {
	return w.st.Update(func(c *Config) { c.Microphone.CallCancelEngine = v })
}

// CancelEngine is which echo canceller runs.
type CancelEngine string

const (
	// CancelBuiltin is the daemon's own linear filter: always there, 6% of a core while playing.
	CancelBuiltin CancelEngine = "builtin"

	// CancelWebRTC is WebRTC's canceller in the techo5-aec helper: linear filter plus a suppressor
	// and noise suppression. Not offered on an image without the helper, and a saved choice falls back
	// to the built-in one there.
	CancelWebRTC CancelEngine = "webrtc"
)

// CancelEngines is the choice, for a select.
func CancelEngines() []CancelEngine { return []CancelEngine{CancelBuiltin, CancelWebRTC} }

func (e CancelEngine) Label() string {
	switch e {
	case CancelWebRTC:
		return "WebRTC"
	case CancelBuiltin, "":
		return "Built-in"
	}
	return string(e)
}

// CallCancelEngine is which echo canceller runs during a call: the one chosen for the rest of the
// time (CallCancelSame), or one of CancelEngine's.
type CallCancelEngine string

const CallCancelSame CallCancelEngine = ""

// CallCancelEngines is the choice, for a select.
func CallCancelEngines() []CallCancelEngine {
	return []CallCancelEngine{CallCancelSame, CallCancelEngine(CancelBuiltin), CallCancelEngine(CancelWebRTC)}
}

func (e CallCancelEngine) Label() string {
	if e == CallCancelSame {
		return "Same as outside calls"
	}
	return CancelEngine(e).Label()
}

func (w MicrophoneWriter) Sensitivity(db int) error {
	return w.st.Update(func(c *Config) { c.Microphone.Sensitivity = db })
}

func (w MicrophoneWriter) Denoise(v bool) error {
	return w.st.Update(func(c *Config) { c.Microphone.Denoise = v })
}

// DeviceEnds is whether the device ends a turn when it hears the speaker stop.
func (w MicrophoneWriter) DeviceEnds(v bool) error {
	return w.st.Update(func(c *Config) { c.Microphone.PipelineEnds = !v })
}

// MaxPrerollLength is the most PrerollLength can be, in milliseconds: the word and the start of the request.
const MaxPrerollLength = 1000

// Preroll is PrerollLength as a duration, within its range; zero leaves it to the device.
func (m Microphone) Preroll() time.Duration {
	return time.Duration(min(max(m.PrerollLength, 0), MaxPrerollLength)) * time.Millisecond
}

// PrerollLength is how much of what was said before the wake word a turn sends, in milliseconds.
func (w MicrophoneWriter) PrerollLength(ms int) error {
	ms = min(max(ms, 0), MaxPrerollLength)
	return w.st.Update(func(c *Config) { c.Microphone.PrerollLength = ms })
}

// PrerollWithSound is whether a turn with a wake sound keeps the 250 ms before the wake word.
func (w MicrophoneWriter) PrerollWithSound(v bool) error {
	return w.st.Update(func(c *Config) { c.Microphone.PrerollWithSound = v })
}

// EndPause is how long the speaker has to stay quiet before the device ends a turn, in tenths of a
// second.
func (w MicrophoneWriter) EndPause(tenths int) error {
	return w.st.Update(func(c *Config) { c.Microphone.EndPause = tenths })
}

// EndPauseTenths is EndPause with the default for none and within the range a number can be set to.
func (m Microphone) EndPauseTenths() int {
	switch {
	case m.EndPause == 0:
		return DefaultEndPause
	case m.EndPause < MinEndPause:
		return MinEndPause
	case m.EndPause > MaxEndPause:
		return MaxEndPause
	}
	return m.EndPause
}

// Noise is whether the room is measured for the ambient noise sensor.
func (w MicrophoneWriter) Noise(v bool) error {
	return w.st.Update(func(c *Config) { c.Microphone.Noise = v })
}

// Claps is whether a double clap is listened for.
func (w MicrophoneWriter) Claps(v bool) error {
	return w.st.Update(func(c *Config) { c.Microphone.Claps = v })
}

// ClapSense is how much it takes to be a double clap.
func (w MicrophoneWriter) ClapSense(v ClapSense) error {
	return w.st.Update(func(c *Config) { c.Microphone.ClapSense = v })
}

// ClapSense is how much it takes to be a double clap.
type ClapSense string

const (
	ClapNormal ClapSense = ""
	ClapStrict ClapSense = "strict"
)

// ClapSenses is the choice, for a select.
func ClapSenses() []ClapSense { return []ClapSense{ClapNormal, ClapStrict} }

func (v ClapSense) Label() string {
	if v == ClapStrict {
		return "Strict"
	}
	return "Normal"
}

// Mixing is how a microphone array is reduced to the single channel recognition reads.
type Mixing string

const (
	// MixCenter is the middle microphone alone: no arrival delay, nothing computed, and the baseline
	// anything else has to beat.
	MixCenter Mixing = "center"

	// MixAll is the plain average of every microphone: no steering, a little less of what only one
	// of them hears. On a two-microphone device it is what the vendor's driver did in the kernel.
	MixAll Mixing = "all"

	// MixDelaySum aligns all seven microphones to a steered direction and averages them.
	MixDelaySum Mixing = "delay-sum"

	// MixBeamformer is the fixed beamformer the device shipped with, whose per-band coefficients are
	// on the device and were tuned on this enclosure.
	MixBeamformer Mixing = "beamformer"

	// MixSuperdirective steers superdirective weights, computed from the array's measured geometry,
	// at whichever direction speech comes from.
	MixSuperdirective Mixing = "superdirective"
)

// Label is how the setting is shown.
func (m Mixing) Label() string {
	switch m {
	case MixCenter:
		return "Center mic"
	case MixAll:
		return "All microphones"
	case MixDelaySum:
		return "Delay and sum"
	case MixBeamformer:
		return "Beamformer"
	case MixSuperdirective:
		return "Superdirective beam"
	}
	return string(m)
}
