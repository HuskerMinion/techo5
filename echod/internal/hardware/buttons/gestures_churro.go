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
//   - Bluetooth pairing: no button (owner, 2026-12-18), as on the stock Pop, which pairs from the app and by
//     voice: a volume key held only changes the volume, as everyone expects of it. Pairing is in Home
//     Assistant and by voice;
//   - the reset for someone else: mute and volume down held together for 10 seconds (ResetKey, which
//     feature/firstrun times itself);
//   - Wi-Fi setup over BLE: the mute button's long hold, as everywhere (feature/improv).
//
// There is no push-to-talk. The volume keys repeat, so the controller reports no long hold for them;
// the setup hold is made here from the keys' edges (Controller.Edges), so a key pressed and let go
// between two looks is still seen, and from a look every gestureLook at how long they have been held.
const (
	setupHoldFor = 3 * time.Second
	gestureLook  = 100 * time.Millisecond
)

func init() {
	resetKey = Mute
	boardGestures = runGestures
}

// runGestures reports what the volume keys are held to say, until ctx ends.
func runGestures(ctx context.Context, c *Controller) error {
	g := &gestures{}
	// Listening first, then the keys already down (a restart under a hold): a key an edge has told of
	// is not seeded over it, and a press that was under way before this began is never reported.
	cancel := c.Edges.Listen(g.edge)
	defer cancel()
	for _, n := range []Name{VolumeUp, VolumeDown, Mute} {
		if down, at := c.Pressed(n); down {
			g.seed(Edge{Name: n, Down: true, At: at})
		}
	}
	t := time.NewTicker(gestureLook)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-t.C:
			for _, e := range g.step(now) {
				if e.Name == SetupHold {
					// The rest of this chord is the gesture's: no trailing ramp as the two keys are let go.
					c.Spend(VolumeUp)
					c.Spend(VolumeDown)
				}
				c.Events.Emit(e)
			}
		}
	}
}

// gestures follows the volume keys and mute through one press of volume up, for the setup chord (both
// volume keys held together). It is reported at most once per press of volume up, and mute being down at
// any moment of the press rules it out.
type gestures struct {
	mu sync.Mutex

	up, down, mute bool
	upAt, downAt   time.Time
	seen           map[Name]bool

	// muted is whether mute was down at any moment of this press of volume up.
	muted bool
	// reported is whether this press of volume up has already been reported.
	reported bool
}

// edge takes a key going down or coming up.
func (g *gestures) edge(e Edge) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen == nil {
		g.seen = map[Name]bool{}
	}
	g.seen[e.Name] = true
	g.apply(e)
}

// seed takes a key found down when the gestures began, unless an edge has already told of it. A press
// begun before then is not seen whole, so it is never reported.
func (g *gestures) seed(e Edge) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen[e.Name] {
		return
	}
	g.apply(e)
	if e.Name == VolumeUp && g.up {
		g.reported = true
	}
}

func (g *gestures) apply(e Edge) {
	switch e.Name {
	case VolumeUp:
		g.up = e.Down
		if e.Down {
			g.upAt, g.muted, g.reported = e.At, g.mute, false
		}
	case VolumeDown:
		g.down = e.Down
		if e.Down {
			g.downAt = e.At
		}
	case Mute:
		g.mute = e.Down
		if e.Down && g.up {
			g.muted = true
		}
	}
}

// step is the events for the keys as they are at now.
func (g *gestures) step(now time.Time) []Event {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.up || g.reported || g.muted {
		return nil
	}
	if g.down {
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
	return nil
}
