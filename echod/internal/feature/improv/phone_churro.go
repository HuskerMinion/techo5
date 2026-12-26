//go:build linux && dot && cannoli && churro && !panel

package improv

import (
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/btaudio"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/setup"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

func init() {
	bt := btaudio.Get()
	var switching atomic.Bool
	blockOffer = func() bool { return switching.Load() || bt.PhonePairing() }
	request := func(on bool) bool {
		if !switching.CompareAndSwap(false, true) {
			return false
		}
		defer switching.Store(false)
		if on && !Get().yieldRadio(3*time.Second) {
			return false
		}
		bt.SetPhonePairing(on)
		return bt.PhonePairing() == on
	}
	setup.RegisterPhonePairing(bt.PhonePairing, request)
	buttons.Get().Events.Listen(func(e buttons.Event) {
		if e.Name != buttons.PhoneHold || e.Kind != buttons.Hold || buttons.Claimed(e) {
			return
		}
		mute.Get().KeepThroughHold("phone pairing")
		safe.Go("phone pairing chord", func() {
			on := !bt.PhonePairing()
			if !request(on) {
				speaker.Sound().Chime(speaker.ToneTrouble)
				return
			}
			if on {
				speaker.Sound().Chime(speaker.TonePairing)
			} else {
				speaker.Sound().Chime(speaker.TonePairingOff)
			}
		})
	})
}

// Wait for Improv to release its pairing agent. Never interrupt a network write.
func (m *Improv) yieldRadio(limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for m.isOpen() {
		if time.Now().After(deadline) {
			return false
		}
		select {
		case m.stop <- struct{}{}:
		default:
		}
		time.Sleep(50 * time.Millisecond)
	}
	return true
}
