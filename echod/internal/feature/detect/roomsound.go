package detect

import (
	"log/slog"
	"sync"
	"sync/atomic"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// Room sound is Home Assistant saying that something else in the room is playing: a television, a
// soundbar, another speaker. The device cannot tell by itself. Its own music is the reference the echo
// canceller has, and the playing threshold is the allowance for what the canceller leaves; sound from
// another speaker has no reference, reaches the detector whole, and is judged at the quiet room's
// threshold just when a voice in a film or a song is likeliest to score as the word.
//
// While the switch is on and echo cancellation is not active (the device's own speaker is silent, or
// its sound is not being canceled), each wake word is judged against its threshold for room sound
// (wakeword.RoomThreshold), which is the normal threshold until somebody sets it. With the canceller
// running the playing threshold stays, whatever the switch says: that one is tuned for the canceller's
// residual.
//
// Only the two wake words. The stop word interrupts the device's own sound, the hang-up word a call,
// and the command words are loaded only while the device's own music plays; none of them is about a
// silent device in a loud room. Nothing else that follows the device's own playback (the canceller,
// the ducking) looks here either.
//
// It is not a setting and is never saved: it is what Home Assistant knows about the room right now,
// and a saved "on" would outlast the automation that set it. So it is off at every start, Restore
// has nothing to put back, and it holds only for as long as a connection to the API is open (inForce).
type roomSound struct {
	sw *esphome.Switch

	// on is the switch as the engine reads it, on every score. mu keeps the entity in step with it: a
	// command and the turning off by itself come from different goroutines and can cross.
	mu sync.Mutex
	on atomic.Bool

	// connected is HomeConnected, and later is safe.Go; both here for the tests.
	connected func() bool
	later     func(func())
}

// HomeConnected is whether anything is connected to the API now: Home Assistant, almost always. The
// server sets it as the package starts (feature/api's init), before anything asks; its tests import
// this package, so this package cannot import it.
var HomeConnected = func() bool { return true }

func newRoomSound() *roomSound {
	r := &roomSound{
		connected: func() bool { return HomeConnected() },
		later:     func(f func()) { safe.Go("room sound off", f) },
	}
	r.sw = &esphome.Switch{
		Base: esphome.Base{
			ObjectID: "room_sound",
			DeviceID: component.DeviceMicrophone,
			Name:     "Room sound",
			Icon:     "mdi:speaker-wireless",
		},
		OnCommand: r.set,
	}
	return r
}

// entities is the switch, or nothing for a Detect put together without one.
func (r *roomSound) entities() []esphome.Entity {
	if r == nil {
		return nil
	}
	return []esphome.Entity{r.sw}
}

// set is Room sound turned on or off, from Home Assistant. An automation says it again whenever the
// media player it follows changes, so only a change is logged.
func (r *roomSound) set(on bool) {
	r.mu.Lock()
	was := r.on.Swap(on)
	r.sw.Set(on)
	r.mu.Unlock()
	if was != on {
		slog.Info("room sound", "on", on)
	}
}

// inForce is whether the wake words are judged against their thresholds for room sound now: the
// switch is on and something is still connected that can turn it off again. Found on with no
// connection left, it turns itself off, so a Home Assistant that went away in the middle of a film
// does not leave the device hard to wake; the one that comes back reads off and says again what is
// playing.
//
// That is as good as the count of connections (feature/api, clients.go). A Home Assistant that
// restarts or shuts down closes its connection, and the engine asks on every score, so the cutoff is
// back within a frame. One that loses power or the network is counted until a read or a write fails,
// which can take minutes, and one that is connected but stuck is not noticed at all.
//
// The engine asks with its lock held, on the audio path, so only the flag changes here. The entity is
// published and the line logged from a goroutine of their own (lapsed).
func (r *roomSound) inForce() bool {
	if !r.on.Load() {
		return false
	}
	if r.connected() {
		return true
	}
	if r.on.CompareAndSwap(true, false) {
		r.later(r.lapsed)
	}
	return false
}

// lapsed publishes the switch as off after inForce turned it off. A command that came in between has
// set both already, and is left alone.
func (r *roomSound) lapsed() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.on.Load() {
		return
	}
	r.sw.Set(false)
	slog.Info("room sound off, nothing is connected")
}

// cutoffWith is the engine's Threshold: what a slot's score is judged against now, with the speaker's
// allowance (slack) and Room sound.
func cutoffWith(base func(int) float64, slack func(int) bool, room *roomSound) func(int) float64 {
	return func(slot int) float64 {
		return thresholdWithRoom(slot, base, config.Get().Wake.Stop.Threshold, slack(slot), room.inForce(),
			wakeword.PlayingThreshold, wakeword.RoomThreshold)
	}
}

// thresholdWithRoom is thresholdWithPlayback with Room sound: a wake word is judged against roomAt
// while room is set and the canceller is not running. With the canceller running, and for every other
// word, nothing changes.
func thresholdWithRoom(slot int, base func(int) float64, stop float64, canceling, room bool, playing, roomAt func(int) float64) float64 {
	if room && !canceling && slot >= 0 && slot < wakeword.Slots {
		return roomAt(slot)
	}
	return thresholdWithPlayback(slot, base, stop, canceling, playing)
}
