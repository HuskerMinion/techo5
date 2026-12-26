package config

// Ring is the light, apart from what Home Assistant holds for the light entity itself. Reaction,
// Trouble and Muted are animations by name, or empty for none, and none of them are appearances the
// light was set to: they outlive it being switched off and come back with it.
type Ring struct {
	Reaction string `json:"reaction"`
	Trouble  string `json:"trouble"`
	Muted    string `json:"muted"`

	// NoWaitWalk leaves out the walk around the ring after a start while Home Assistant has not
	// connected yet (led.Splash): for a device used without Home Assistant, such as an AirPlay
	// speaker, where it would only ever say "not connected" (techo5-dot#39).
	NoWaitWalk bool `json:"no_wait_walk,omitempty"`

	// Adaptive sets the brightness of the ring from the light in the room, in place of every other
	// brightness setting of the ring.
	Adaptive bool `json:"adaptive,omitempty"`

	// Light is the appearance Home Assistant last set, so a restart comes back the way it was left.
	Light Light `json:"light"`

	// TimerCountdown is the light of a running timer, and Ringing that of anything that rings. TimerMirrored
	// shrinks the countdown on both sides to the front, and not around the ring to segment 0.
	TimerCountdown Shade `json:"timer_countdown"`
	Ringing        Shade `json:"ringing"`
	TimerMirrored  bool  `json:"timer_mirrored,omitempty"`
}

// Shade is a color and its brightness, each 0 to 1 as Home Assistant sends them, and the effect that runs in
// it, where one can be chosen.
type Shade struct {
	Brightness float32 `json:"brightness"`
	Red        float32 `json:"red"`
	Green      float32 `json:"green"`
	Blue       float32 `json:"blue"`
	Effect     string  `json:"effect,omitempty"`
}

var (
	DefaultTimerCountdown = Shade{Brightness: 1, Red: 1, Green: 140.0 / 255}
	DefaultRinging        = Shade{Brightness: 1, Red: 1, Green: 64.0 / 255, Effect: "Pulse"}
)

// Light is the ring light's own state. It is one thing rather than six settings: an appearance is
// chosen all at once, so it is saved and restored all at once. Brightness and the channels are 0 to
// 1, as Home Assistant sends them.
//
// Off by default, so a device nobody has asked for anything comes up dark rather than lighting the
// room by itself after a power cut — which is what ESPHome makes opt-in for the same reason.
type Light struct {
	On         bool    `json:"on"`
	Brightness float32 `json:"brightness"`
	Red        float32 `json:"red"`
	Green      float32 `json:"green"`
	Blue       float32 `json:"blue"`

	// Effect is the animation by name, empty for a plain color.
	Effect string `json:"effect"`
}

const (
	// The ring does not follow the room until asked. A device that lights up whenever anyone speaks is
	// a choice, not a default: in a bedroom it is the opposite of what you want.
	DefaultReaction = ""

	// A failure says so, because a request that silently did nothing is the worst of the options.
	DefaultTrouble = "Alert"

	// A cut microphone does not, because the button has its own LED for exactly this and a ring held
	// lit for as long as someone leaves the device muted is both a light nobody asked for and, on this
	// hardware, an audible one.
	DefaultRingMuted = ""

	// Full, for whatever turns the ring on without saying how bright.
	DefaultBrightness = 1.0
)

func defaultRing() Ring {
	return Ring{
		Reaction: DefaultReaction,
		Trouble:  DefaultTrouble,
		Muted:    DefaultRingMuted,
		Light:    Light{Brightness: DefaultBrightness, Red: 1, Green: 1, Blue: 1},

		TimerCountdown: DefaultTimerCountdown,
		Ringing:        DefaultRinging,
	}
}

type RingWriter struct{ st *Store }

func (w RingWriter) Reaction(v string) error {
	return w.st.Update(func(c *Config) { c.Ring.Reaction = v })
}

func (w RingWriter) Trouble(v string) error {
	return w.st.Update(func(c *Config) { c.Ring.Trouble = v })
}

func (w RingWriter) Muted(v string) error {
	return w.st.Update(func(c *Config) { c.Ring.Muted = v })
}

func (w RingWriter) NoWaitWalk(v bool) error {
	return w.st.Update(func(c *Config) { c.Ring.NoWaitWalk = v })
}

func (w RingWriter) Adaptive(v bool) error {
	return w.st.Update(func(c *Config) { c.Ring.Adaptive = v })
}

// Light saves the whole appearance at once, since that is how it is set.
func (w RingWriter) Light(v Light) error {
	return w.st.Update(func(c *Config) { c.Ring.Light = v })
}

func (w RingWriter) TimerCountdown(v Shade) error {
	return w.st.Update(func(c *Config) { c.Ring.TimerCountdown = v })
}

func (w RingWriter) Ringing(v Shade) error {
	return w.st.Update(func(c *Config) { c.Ring.Ringing = v })
}

func (w RingWriter) TimerMirrored(v bool) error {
	return w.st.Update(func(c *Config) { c.Ring.TimerMirrored = v })
}

// RingEffectsNone reports whether every ring effect the device offers is None, which is how somebody
// says they want the ring to show nothing on its own: then a firmware update, the restart after it and
// the boot splash after any start or restart (the walk and the comet) leave the ring dark too, rather
// than being the one light left on; first run's orange still shows on a device that needs setting up
// (techo5-dot#134).
//
// "Every ring effect" is every effect select, and nothing else:
//   - for each of the first slots wake word slots (feature/wakeword offers them all, each with a Wake
//     button that opens a turn on it whether or not it has a word): the wake word effect, and the
//     thinking and replying effects. An override left at Default ("") shows the wake word effect, so
//     it is None when that is. A slot never saved is at its defaults, whose wake word effect is not
//     None.
//   - Ring on failure (Trouble), Ring follows the room (Reaction) and Ring while muted (Muted).
//
// Not the light entity (Light), which is a light somebody turns on rather than an indication, and not
// the switch that leaves out the boot walk alone (NoWaitWalk), which is a choice of its own and keeps
// working either way. None is stored as "" on the plain effect lists and as "None" on the overrides,
// where "" is Default; either spelling counts on both.
func (c Config) RingEffectsNone(slots int) bool {
	none := func(effect string) bool { return effect == "" || effect == "None" }

	for _, w := range c.Wake.Slots(slots) {
		if !none(w.Effect) {
			return false
		}
		for _, phase := range []string{w.ThinkingEffect, w.ReplyingEffect} {
			if phase != "" && phase != "None" {
				return false
			}
		}
	}
	return none(c.Ring.Trouble) && none(c.Ring.Reaction) && none(c.Ring.Muted)
}
