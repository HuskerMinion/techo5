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
//   - phone audio pairing: mute and volume up held together for three seconds;
//   - the reset for someone else: mute and volume down held together for 10 seconds (ResetKey, which
//     feature/firstrun times itself);
//   - Wi-Fi setup over BLE: the mute button's long hold, as everywhere (feature/improv).
//
// There is no push-to-talk. The volume keys repeat, so the controller reports no long hold for them;
// the setup hold is made here from the keys' edges (Controller.Edges), so a key pressed and let go
// between two looks is still seen, and from a look every gestureLook at how long they have been held.
const (
	PhoneHold    Name = "phone_hold"
	setupHoldFor      = 3 * time.Second
	gestureLook       = 100 * time.Millisecond
)

func init() {
	resetKey = Mute
	boardGestures = runGestures
	suppressVolumeStep = func(c *Controller) bool {
		down, _ := c.Pressed(Mute)
		return down
	}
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
				if e.Name == PhoneHold {
					c.Spend(Mute)
					c.Spend(VolumeUp)
				}
				if e.Name == SetupHold {
					// The rest of this chord is the gesture's: no trailing ramp as the two keys are let go.
					c.Spend(VolumeUp)
					c.Spend(VolumeDown)
				}
				c.send(e)
			}
		}
	}
}

// Each press of volume up may report one chord. Pressing all three keys rules out both.
type gestures struct {
	mu sync.Mutex

	up, down, mute       bool
	upAt, downAt, muteAt time.Time
	phoneBlocked         bool
	seen                 map[Name]bool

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
	if (e.Name == VolumeUp && g.up) || (e.Name == Mute && g.mute) {
		g.reported = true
		if e.Name == Mute {
			g.muteAt = time.Time{}
		}
	}
}

func (g *gestures) apply(e Edge) {
	switch e.Name {
	case VolumeUp:
		g.up = e.Down
		if e.Down {
			g.phoneBlocked = g.down
			g.upAt, g.muted, g.reported = e.At, g.mute, false
		}
	case VolumeDown:
		g.down = e.Down
		if e.Down {
			g.phoneBlocked = true
			g.downAt = e.At
		}
	case Mute:
		g.mute = e.Down
		if e.Down {
			g.muteAt = e.At
		}
		if e.Down && g.up {
			g.muted = true
		}
	}
}

// step is the events for the keys as they are at now.
func (g *gestures) step(now time.Time) []Event {
	g.mu.Lock()
	defer g.mu.Unlock()
	// Require a deliberate chord. A mute press already approaching Improv cannot start pairing.
	if g.up && g.mute && !g.reported && !g.phoneBlocked && g.upAt.Sub(g.muteAt).Abs() <= time.Second &&
		now.Sub(g.upAt) >= setupHoldFor && now.Sub(g.muteAt) >= setupHoldFor {
		g.reported = true
		return []Event{{Name: PhoneHold, Kind: Hold}}
	}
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
