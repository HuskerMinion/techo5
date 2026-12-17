//go:build linux && dot

package btaudio

import (
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// pairingColor is the ring while pairing mode is on: Bluetooth's blue.
var pairingColor = led.Color{R: 0x00, G: 0x82, B: 0xFC}

// afterCancel lets the cancel tone of the turn the hold started on its way finish first, so the two
// are heard as two sounds rather than one.
const afterCancel = 250 * time.Millisecond

// pairedFlash is how long the ring stays solid blue once pairing has worked.
const pairedFlash = 1500 * time.Millisecond

// The Echo Pop's pairing hold is volume up held for 5 seconds, which ramps the volume the whole time. The
// level volume up went down at is kept (noteVolume, from the button's edge, which comes before the press
// acts) and put back when the hold is known to be pairing's, so that it does not leave the speaker at full.
var (
	stepAtPress atomic.Int32
	stepNow     = func() int { return media.Get().Volume() }
	setStep     = func(step int) { media.Get().SetQuietly(step) }
)

func init() { stepAtPress.Store(-1) }

// noteVolume keeps the level a press of volume up starts from, and lets it go when the key does.
func noteVolume(e buttons.Edge) {
	if e.Name != buttons.VolumeUp {
		return
	}
	if e.Down {
		stepAtPress.Store(int32(stepNow()))
		return
	}
	stepAtPress.Store(-1)
}

// restoreVolume undoes the climb of a press of volume up, once: to the level it found, never above the
// level there is now (something may have turned it down meanwhile). It is set quietly, so the ring's
// pairing pulse is not hidden by a volume arc, and off the buttons' goroutine, as the speaker and the
// settings file are slow. The buttons stop the key's ramp first (Controller.Spend).
func restoreVolume() {
	step := stepAtPress.Swap(-1)
	if step < 0 {
		return
	}
	now := stepNow()
	if to := min(int(step), now); to < now {
		go setStep(to)
	}
}

// On the Echo Dot, holding the action button (buttons.LongHold) turns pairing mode on, or off if it
// is on, and the ring pulses blue for as long as it or phone pairing is on, however it was turned
// on.
func init() {
	if layout.OnAndroid() {
		return
	}
	if !buttons.Has(buttons.Action) {
		buttons.Get().Edges.Listen(noteVolume) // the Echo Pop's pairing hold is volume up's
	}
	buttons.Get().Events.Listen(func(e buttons.Event) {
		// The action button's long hold, or on a board without one (the Echo Pop) volume up's.
		if (e.Name != buttons.Action && e.Name != buttons.PairHold) || e.Kind != buttons.LongHold {
			return
		}
		if e.Name == buttons.PairHold {
			restoreVolume()
		}
		safe.Go("bluetooth pairing button", func() {
			f := Get()
			// With either mode on, a long press ends it: someone canceling phone pairing must not get
			// pairing mode, with its scan and its pick.
			pairing, phone := f.Pairing(), f.PhonePairing()
			on := !pairing && !phone
			time.Sleep(afterCancel)
			if on || pairing {
				f.SetPairing(on)
			}
			if phone {
				f.SetPhonePairing(false)
			}
			switch {
			case on && !f.Pairing():
				// Bluetooth is not up (yet): it comes up a minute or more after the rest.
				speaker.Sound().Chime(speaker.ToneTrouble)
			case on:
				speaker.Sound().Chime(speaker.TonePairing)
			default:
				speaker.Sound().Chime(speaker.TonePairingOff)
			}
		})
	})

	// Pairing done: a chime and the ring solid blue a moment, so it is known without looking at the
	// phone. Above the pairing pulse, which ends at the same moment.
	flash := led.Get().Claim(led.PriorityNotice)
	onPaired = func() {
		flash.PaintFor(led.Solid(pairingColor), pairedFlash)
		speaker.Sound().Chime(speaker.TonePaired)
	}

	ring := led.Get().Claim(led.PriorityBusy)
	showing := false
	Get().Changed.Listen(func(s State) {
		on := s.Pairing || s.Phone
		if on == showing {
			return
		}
		showing = on
		if showing {
			ring.Play(led.EffectPulse, pairingColor)
		} else {
			ring.Clear()
		}
	})
}
