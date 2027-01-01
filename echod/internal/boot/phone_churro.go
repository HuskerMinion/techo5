//go:build linux && dot && cannoli && churro && !panel

package boot

import (
	"context"

	"github.com/HuskerMinion/techo5/echod/internal/feature/btaudio"
)

// End only the splash. The Pop can be used as a Bluetooth speaker without
// Home Assistant, and the startup walk would hide the entire pairing pulse.
func init() {
	watchPhonePairing = func(stop context.CancelFunc) func() {
		return stopOnPhonePairing(btaudio.Get(), stop)
	}
}

func stopOnPhonePairing(bt *btaudio.Feature, stop context.CancelFunc) func() {
	unsubscribe := bt.Changed.Listen(func(s btaudio.State) {
		if s.Phone {
			stop()
		}
	})
	if bt.PhonePairing() {
		stop()
	}
	return unsubscribe
}
