//go:build dot && cannoli && churro

package buttons

import (
	"context"
	"time"
)

// The Echo Pop has no action button, so what the action button does on the other Dots is made of the
// three it has (owner's decision, 2026-12-17):
//
//   - the setup page: volume up and volume down held together for 3 seconds (SetupHold);
//   - Bluetooth pairing: volume up held on its own for 5 seconds (PairHold);
//   - the reset for someone else: mute and volume down held together for 10 seconds (ResetKey, which
//     feature/firstrun times itself);
//   - Wi-Fi setup over BLE: the mute button's long hold, as everywhere (feature/improv).
//
// There is no push-to-talk. The volume keys repeat, so the controller reports no long hold for them;
// the two gestures are found here by looking at which are down (Pressed), as the reset combination is.
const (
	setupHoldFor = 3 * time.Second
	pairHoldFor  = 5 * time.Second
	gestureLook  = 100 * time.Millisecond
)

func init() {
	resetKey = Mute
	boardPoll = pollGestures
}

// pollGestures looks at the volume keys until ctx ends and reports what they are held to say.
func pollGestures(ctx context.Context, c *Controller) error {
	var g gestures
	t := time.NewTicker(gestureLook)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-t.C:
			up, upAt := c.Pressed(VolumeUp)
			down, downAt := c.Pressed(VolumeDown)
			for _, e := range g.step(now, up, upAt, down, downAt) {
				c.Events.Emit(e)
			}
		}
	}
}

// gestures is what has been reported of the keys' current holds, so each is reported once.
type gestures struct {
	setup, pair bool
	// together is whether volume down was down with this press of volume up, which makes it the setup
	// page's and not Bluetooth's, however it ends.
	together bool
}

// step is the events for the volume keys' state now: whether each is down, and since when.
func (g *gestures) step(now time.Time, up bool, upAt time.Time, down bool, downAt time.Time) []Event {
	var out []Event
	if !up {
		g.setup, g.pair, g.together = false, false, false
		return nil
	}
	if down {
		g.together = true
	}
	if down {
		since := upAt
		if downAt.After(since) {
			since = downAt
		}
		if !g.setup && now.Sub(since) >= setupHoldFor {
			g.setup = true
			out = append(out, Event{Name: SetupHold, Kind: Hold})
		}
		return out
	}
	g.setup = false
	if !g.together && !g.pair && downAt.Before(upAt) && now.Sub(upAt) >= pairHoldFor {
		g.pair = true
		out = append(out, Event{Name: PairHold, Kind: LongHold})
	}
	return out
}
