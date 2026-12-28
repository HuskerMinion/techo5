package voice

import (
	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// backend is what a turn runs against: Home Assistant's Assist pipeline over the ESPHome connection,
// or the device's own direct pipeline (direct.go). Either reports back through the conversation's
// events - heard, reply text, reply audio, run end, error - so everything else about a turn, the
// listening, the ducking, the ring and the screen, is the same whichever answers it.
//
// Its methods are called in order from the conversation's send queue, one at a time.
type backend interface {
	// Ready is whether a turn can start now.
	Ready() bool
	// Start opens a turn; phrase is the wake word that opened it.
	Start(phrase string) error
	// Audio is one frame of the microphone: 16 kHz, 16-bit little-endian, mono.
	Audio(frame []byte) error
	// End says the speaker has finished.
	End() error
	// Stop closes the turn, whatever it was doing.
	Stop() error
	// Name is for the log.
	Name() string
}

// ha is Home Assistant's pipeline. watch opens a run at the wake word stage instead (hawake.go), and
// ready stands in for the satellite's subscription where a test has none, as start does for the
// request that opens a turn. send carries a frame on two channels (Audio2); nil, as in a test's bare
// one, sends the one channel through the satellite.
type ha struct {
	vs        *esphome.VoiceSatellite
	watch     func(phrase string) error
	ready     func() bool
	start     func(phrase string) error
	startWake func(wakeStart) error
	send      func(data, data2 []byte) error
	stop      func() error
	finished  func(ok bool) error
}

func (h ha) Ready() bool {
	if h.ready != nil {
		return h.ready()
	}
	return h.vs.Subscribed()
}

func (h ha) Start(phrase string) error {
	if h.start != nil {
		return h.start(phrase)
	}
	return h.vs.StartTurn(phrase, audioSettings())
}

// StartWake opens a turn on Home Assistant with wake word audio metadata (wakeaudio.go).
func (h ha) StartWake(w wakeStart) error {
	if h.startWake != nil {
		return h.startWake(w)
	}
	return h.Start(w.phrase)
}

func (h ha) Audio(frame []byte) error {
	if h.send != nil {
		return h.send(frame, nil)
	}
	return h.vs.SendAudio(frame)
}

// Audio2 is one frame on both of the satellite's channels (assist.go): data is what speech-to-text gets
// by default, data2 what it gets when it asks for audio nobody has processed.
func (h ha) Audio2(data, data2 []byte) error {
	if h.send == nil {
		return h.vs.SendAudio(data)
	}
	return h.send(data, data2)
}

func (h ha) End() error { return h.vs.EndAudio() }
func (h ha) Stop() error {
	if h.stop != nil {
		return h.stop()
	}
	return h.vs.StopTurn()
}
func (h ha) Name() string { return "home assistant" }

func (h ha) ReplyFinished(ok bool) error {
	if h.finished != nil {
		return h.finished(ok)
	}
	return h.vs.AnnounceFinished(ok)
}

// backendFor is which one a new turn runs against: the direct pipeline when it is chosen and set up,
// Home Assistant otherwise.
func (c *conversation) backendFor(slot int) backend {
	// A slot chosen for realtime voice is answered by it, whatever the brain: not ready (not set up, or
	// the day's minutes used), the turn says so rather than going to another assistant unasked.
	if w := config.Get().Wake.Words; slot >= 0 && slot < len(w) && w[slot].Realtime {
		return c.realtime
	}
	// One an add-on answers alike (live.go).
	if addon := talkAddon(slot); addon != "" {
		return &liveBackend{c: c, addon: addon}
	}
	return c.usualBackend()
}

// usualBackend is the device's assistant, whatever a slot is chosen for.
func (c *conversation) usualBackend() backend {
	if config.Get().Brain.Direct() {
		return c.direct
	}
	return c.ha
}

// onHA is whether the turn is Home Assistant's pipeline's.
func (c *conversation) onHA() bool {
	_, on := c.be.(ha)
	return on
}

// stopsAtOnce is whether the turn's backend stops the moment it is told, with nothing more to come from
// it: the device's own, not Home Assistant's run.
func (c *conversation) stopsAtOnce() bool {
	switch c.be.(type) {
	case *direct, *rtBackend, *liveBackend:
		return true
	}
	return false
}
