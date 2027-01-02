//go:build !dot && !spot

package display

import (
	"image"
	"math"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// A list that scrolls by notches (the drawer, the settings card and its lists, a panel's apps) follows
// the finger exactly once its first notch is in, and carries on after the finger lifts at the speed it
// was going, slowing to a stop as a phone's list does. The notches still say which list a finger is
// on; touch.Scroll says by how much, pixel by pixel.

const (
	// flingTau is how quickly a thrown list slows: its speed falls to a third in about this long, so
	// it travels its speed times flingTau in all.
	flingTau = 0.33
	// flingFrom is the slowest lift, in frame pixels a second, that throws a list rather than leaving
	// it where the finger let go.
	flingFrom = 250.0
	// flingTop is the fastest a list is thrown, in frame pixels a second.
	flingTop = 6000.0
	// flingStop is the speed, in frame pixels a second, under which a thrown list has stopped.
	flingStop = 30.0
	// flingTick is how often a thrown list moves: about the panel's refresh.
	flingTick = 16 * time.Millisecond
)

// kinetic is the list a finger is scrolling, and the one it threw.
type kinetic struct {
	mu sync.Mutex
	// The finger reported last, and whether it is still down.
	finger int
	down   bool
	travel int
	// The list that finger has: field (under Display.mu), its limit, where it was and where the
	// finger was when it took the list, and screen pixels per frame pixel.
	took  int
	field *int
	most  func() int
	base  int
	from  int
	scale float64
	// stop ends the list thrown last, while it is still moving.
	stop chan struct{}
	// caught is the finger down now having landed on a list still moving: its tap only stops it.
	caught bool
}

// startKinetic follows fingers' exact travel and stops a thrown list when a finger lands on it.
func (d *Display) startKinetic() {
	touch.Get().Scrolls.Listen(touchHeld(d.kinScroll))
	// A tap goes out as its finger lifts, before Down(false), so caught still holds for it.
	touch.Get().Down.Listen(func(down bool) {
		k := &d.kin
		k.mu.Lock()
		k.caught = down && k.haltLocked()
		k.mu.Unlock()
	})
}

// kinFollow is a notch of by screen pixels on the list at field, whose limit is most: the first one of
// a finger gives the list to it, after which it follows the finger exactly and the notches move
// nothing. It reports whether it took the notch; false leaves the list to step by notches, as it did
// before (a finger whose travel is not reported, a notch from anything but a finger).
func (d *Display) kinFollow(field *int, most func() int, by int) bool {
	k := &d.kin
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.down {
		return false
	}
	if k.field == field && k.took == k.finger {
		return true
	}
	k.haltLocked()
	m := most()
	d.mu.Lock()
	*field = min(max(*field+by, 0), m)
	k.base = *field
	d.mu.Unlock()
	k.took, k.field, k.most, k.from = k.finger, field, most, k.travel
	k.scale = math.Abs(float64(by)) / float64(touch.Notch())
	return true
}

// kinScroll is a finger's travel: the list it has follows it, and as it lifts, carries on.
func (d *Display) kinScroll(s touch.Scroll) {
	k := &d.kin
	k.mu.Lock()
	k.finger, k.travel, k.down = s.Finger, s.Travel, !s.Done
	if k.field == nil || k.took != s.Finger {
		k.mu.Unlock()
		return
	}
	field, most, scale := k.field, k.most, k.scale
	at := k.base + int(math.Round(float64(s.Travel-k.from)*scale))
	if s.Done {
		k.field, k.most, k.took = nil, nil, 0
	}
	k.mu.Unlock()
	m := most()
	at = min(max(at, 0), m)
	d.mu.Lock()
	*field = at
	d.mu.Unlock()
	d.wake()
	if s.Done {
		v := min(max(s.Velocity*scale, -flingTop*scale), flingTop*scale)
		if math.Abs(v) >= flingFrom*scale {
			d.fling(field, most, at, v)
		}
	}
}

// fling carries the list at field on from at at speed v (screen pixels a second, up positive),
// slowing it until it stops, reaches an end, something else moves it, or the renderer it was thrown on
// is no longer the one in use (a Panel turned, setRenderer). Called with the renderer held, as the
// touchscreen's listeners are (touchHeld); its own goroutine holds it while it asks most, which reads it.
func (d *Display) fling(field *int, most func() int, at int, v float64) {
	r := d.r
	stop := make(chan struct{})
	k := &d.kin
	k.mu.Lock()
	k.haltLocked()
	k.stop = stop
	k.mu.Unlock()
	go func() {
		defer func() {
			k.mu.Lock()
			if k.stop == stop {
				k.stop = nil
			}
			k.mu.Unlock()
		}()
		t := time.NewTicker(flingTick)
		defer t.Stop()
		pos, put, last := float64(at), at, time.Now()
		for {
			var now time.Time
			select {
			case <-stop:
				return
			case now = <-t.C:
			}
			rendererHold()
			same := d.r == r
			m := 0
			if same {
				m = most()
			}
			rendererLet()
			if !same {
				return
			}
			next, nv, done := flingStep(pos, v, now.Sub(last).Seconds(), float64(m))
			pos, v, last = next, nv, now
			d.mu.Lock()
			if *field != put {
				d.mu.Unlock()
				return // the list was moved, or opened again: it is no longer this throw's
			}
			put = int(math.Round(pos))
			*field = put
			d.mu.Unlock()
			d.wake()
			if done {
				return
			}
		}
	}()
}

// flingStep moves a thrown list at pos and speed v on by dt seconds, within 0 and most: where it is
// then, its speed, and whether it has stopped (slowed down or at an end).
func flingStep(pos, v, dt, most float64) (float64, float64, bool) {
	nv := v * math.Exp(-dt/flingTau)
	// The distance covered while slowing from v to nv.
	pos += (v - nv) * flingTau
	switch {
	case pos <= 0:
		return 0, 0, true
	case pos >= most:
		return most, 0, true
	}
	return pos, nv, math.Abs(nv) < flingStop
}

// kinHalt stops a thrown list where it is, reporting whether one was moving.
func (d *Display) kinHalt() bool {
	d.kin.mu.Lock()
	defer d.kin.mu.Unlock()
	return d.kin.haltLocked()
}

func (k *kinetic) haltLocked() bool {
	if k.stop == nil {
		return false
	}
	close(k.stop)
	k.stop = nil
	return true
}

// kinCaughtTap is whether a tap is from the finger that stopped a thrown list: it does nothing else,
// so the row under the moving list is not opened by the finger that caught it.
func (d *Display) kinCaughtTap() bool {
	d.kin.mu.Lock()
	defer d.kin.mu.Unlock()
	caught := d.kin.caught
	d.kin.caught = false
	return caught
}

// cardLimit and pickLimit are how far the card and an open list can scroll, as last drawn.
func (d *Display) cardLimit() int { c, _ := d.r.scrollLimits(); return c }

func (d *Display) pickLimit() int { _, p := d.r.scrollLimits(); return p }

// drawnThrow carries the drawn dashboard on at speed (frame pixels a second, up positive) after a
// finger that scrolled it (dr, as it was before the lift) lifts, slowing to a stop. A slide, a drag on
// a sheet, or a tap that wandered (drawnRelease put the page back where it was) is not thrown.
func (d *Display) drawnThrow(dr drawnDrag, speed float64) {
	if d.r == nil || !dr.scrolling || dr.sliding || dr.onSheet || math.Abs(speed) < flingFrom {
		return
	}
	d.mu.Lock()
	at := d.dashScroll
	d.mu.Unlock()
	if at == dr.startScroll {
		return
	}
	most := func() int {
		_, content := d.r.dash()
		return max(content-d.r.h, 0)
	}
	d.fling(&d.dashScroll, most, at, min(max(speed, -flingTop), flingTop))
}

// sheetSwipe is a vertical swipe on the settings screen, a notch at a time: it scrolls an open list,
// or else the card, following the finger. The swipe that opened the screen is still reporting
// notches until its finger lifts; those are known by where they started and do nothing.
func (d *Display) sheetSwipe(g touch.Gesture) {
	if d.r == nil {
		return
	}
	stillHere()
	by := d.r.s(notchPx)
	if g.Kind == touch.SwipeDown {
		by = -by
	}
	d.mu.Lock()
	opener, picking := image.Pt(g.X, g.Y) == d.openedBy, d.picker != ""
	d.mu.Unlock()
	if opener {
		return
	}
	if picking && d.kinFollow(&d.pickScroll, d.pickLimit, by) || !picking && d.kinFollow(&d.cardScroll, d.cardLimit, by) {
		return
	}
	cardMax, pickMax := d.r.scrollLimits()
	d.mu.Lock()
	defer d.mu.Unlock()
	if image.Pt(g.X, g.Y) == d.openedBy {
		return
	}
	if d.picker != "" {
		d.pickScroll = min(max(d.pickScroll+by, 0), pickMax)
		return
	}
	d.cardScroll = min(max(d.cardScroll+by, 0), cardMax)
}
