package babymon

import (
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	ringlight "github.com/HuskerMinion/techo5/echod/internal/feature/light"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
)

// What the ring says while somebody listens.
//
// On a Dot the ring is the only thing that can say the microphones are open to someone, so it pulses
// amber for as long as anybody listens, as it does for an announcement being recorded and for takes of a
// word (feature/takes). A Show and a Spot have no ring and say it on the screen instead (feature/display).
//
// Baby monitor light changes that: Dimmest keeps one segment at the least amber the ring can show,
// steady, and Off leaves the ring to whatever else it shows. With adaptive brightness on, the segment at
// Dimmest has the usual amber, at the level of the room.
var (
	listeningColor = led.Color{R: 0xE0, G: 0x8A, B: 0x10}
	dimmestColor   = led.Color{R: 10, G: 5, B: 0}
)

// dimmestFrame is the ring at Dimmest: one segment lit.
func dimmestFrame(adaptive bool) []led.Color {
	frame := make([]led.Color, led.Segments)
	frame[0] = dimmestColor
	if adaptive {
		frame[0] = listeningColor
	}
	return frame
}

// ringFor is what the ring shows: nothing ("") while nobody listens or the light is Off, else the
// light choice ("normal" for Normal).
func ringFor(listening bool, light string) string {
	switch {
	case !listening || light == config.BabyLightOff:
		return ""
	case light == config.BabyLightDim:
		return config.BabyLightDim
	}
	return "normal"
}

func init() {
	f := Get()
	ring := led.Get().Claim(led.PriorityBusy)
	var mu sync.Mutex // Changed is emitted from every listener's own goroutine
	shown, shownAdaptive := "", false
	show := func() {
		mu.Lock()
		defer mu.Unlock()
		now := ""
		if f.Count() > 0 {
			now = ringFor(true, light())
		}
		adaptive := led.Get().Adaptive()
		if now == shown && adaptive == shownAdaptive {
			return
		}
		shown, shownAdaptive = now, adaptive
		switch now {
		case "":
			ring.Clear()
		case config.BabyLightDim:
			ring.Paint(dimmestFrame(adaptive))
		default:
			ring.Play(led.EffectPulse, listeningColor)
		}
	}
	f.Changed.Listen(func(struct{}) { show() })
	ringlight.OnRoomLevel(func(ringlight.RoomLevel) { show() })
}
