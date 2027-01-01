package houseword

import (
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
)

// What the ring says about an offer of the house word.
//
// On a device without a screen the ring is the only thing that can say an offer is waiting, and that a
// press of the action button now allows it: it pulses green for as long as one waits, a color nothing
// else here uses, from pressSettle after it came (Pressable) to when it ends, which is armed for, so
// the ring stops then with nothing else looking. Only then does a press mean Allow. A Show and a Spot
// ask on the screen instead.

// waitingColor is an offer of the house word waiting for the press.
var waitingColor = led.Color{R: 0x20, G: 0xC0, B: 0x60}

func init() {
	n := Get()
	ring := led.Get().Claim(led.PriorityBusy)
	var mu sync.Mutex
	shown := false
	n.Changed.Listen(func(struct{}) {
		mu.Lock()
		defer mu.Unlock()
		now := n.Pressable()
		if now == shown {
			return
		}
		shown = now
		if now {
			ring.Play(led.EffectPulse, waitingColor)
		} else {
			ring.Clear()
		}
	})
}
