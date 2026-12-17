//go:build dot && cannoli && churro

package buttons

import (
	"context"
	"sync"
	"time"
)

// The Echo Pop has no action button, so what the action button does on the other Dots is made of the
// three it has (owner's decision, 2026-12-17):
//
//   - the setup page: volume up and volume down held together for 3 seconds (SetupHold), which feature/setup
//     takes as the action button's hold while the page is closed and its tap once it is open;
//   - Bluetooth pairing: volume up held on its own for 5 seconds (PairHold);
//   - the reset for someone else: mute and volume down held together for 10 seconds (ResetKey, which
//     feature/firstrun times itself);
//   - Wi-Fi setup over BLE: the mute button's long hold, as everywhere (feature/improv).
//
// There is no push-to-talk. The volume keys repeat, so the controller reports no long hold for them;
// the two gestures are made here from the keys' edges (Controller.Edges), so a key pressed and let go
// between two looks is still seen, and from a look every gestureLook at how long they have been held.
const (
	setupHoldFor = 3 * time.Second
	pairHoldFor  = 5 * time.Second
	gestureLook  = 100 * time.Millisecond
)

func init() {
	resetKey = Mute
	boardGestures = runGestures
}

// runGestures reports what the volume keys are held to say, until ctx ends.
func runGestures(ctx context.Context, c *Controller) error {
	g := &gestures{}
	// The keys' present state first, for a key already down when this started (a restart under a hold).
	for _, n := range []Name{VolumeUp, VolumeDown} {
		if down, at := c.Pressed(n); down {
			g.edge(Edge{Name: n, Down: true, At: at})
		}
	}
	cancel := c.Edges.Listen(g.edge)
	defer cancel()
	t := time.NewTicker(gestureLook)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-t.C:
			for _, e := range g.step(now) {
				c.Events.Emit(e)
			}
		}
	}
}

// gestures follows the two volume keys through one press of volume up, which is all a gesture is made
// of: a hold that started with volume up. Each is reported once per press of volume up, and one report
// rules the other out.
type gestures struct {
	mu sync.Mutex

	up, down     bool
	upAt, downAt time.Time

	// together is whether volume down was down at any moment of this press of volume up, however short
	// a moment and whether or not a look fell in it: such a press is the setup page's and never
	// Bluetooth's.
	together bool
	// reported is whether this press of volume up has been reported as either gesture.
	reported bool
}

// edge takes a key going down or coming up.
func (g *gestures) edge(e Edge) {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch e.Name {
	case VolumeUp:
		g.up = e.Down
		if e.Down {
			g.upAt, g.together, g.reported = e.At, g.down, false
		}
	case VolumeDown:
		g.down = e.Down
		if e.Down {
			g.downAt = e.At
			if g.up {
				g.together = true
			}
		}
	}
}

// step is the events for the keys as they are at now.
func (g *gestures) step(now time.Time) []Event {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.up || g.reported {
		return nil
	}
	if g.up && g.down {
		since := g.upAt
		if g.downAt.After(since) {
			since = g.downAt
		}
		if now.Sub(since) >= setupHoldFor {
			g.reported = true
			return []Event{{Name: SetupHold, Kind: Hold}}
		}
		return nil
	}
	if !g.together && now.Sub(g.upAt) >= pairHoldFor {
		g.reported = true
		return []Event{{Name: PairHold, Kind: LongHold}}
	}
	return nil
}
