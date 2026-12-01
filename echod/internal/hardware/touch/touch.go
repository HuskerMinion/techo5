//go:build !dot

// Package touch owns the touchscreen and says what a finger did: a tap, or a swipe as it travels,
// and on a device that wants them (the Echo Spot's ring menu) a hold, the drag that follows it and
// the release. It does not know what any of it means; the display decides.
//
// The Goodix controllers speak multitouch protocol B (slots and tracking ids). Coordinates are
// reported in the frame the screen draws in: on the Show the panel's portrait frame turned a quarter
// turn into landscape, as hardware/screen does; on the Spot the panel's own 480x480 (device_*.go).
package touch

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
	"github.com/HuskerMinion/techo5/echod/internal/service"
)

func init() {
	component.Register(component.Hardware, Get(), component.Order(20),
		component.Supervise(service.Restart(time.Second, 30*time.Second)))
}

const (
	btnTouch        = 0x14a
	absMTSlot       = 0x2f
	absMTPositionX  = 0x35
	absMTPositionY  = 0x36
	absMTTrackingID = 0x39
	synReport       = 0
	synDropped      = 3 // the kernel's event buffer overflowed and events were lost

	// tapHold is how long a tap may stay down; how far it may wander is the device's tapMove.
	tapHold = 500 * time.Millisecond

	// notch (the device's) is how far a vertical swipe travels per step it reports, so a slow drag turns the volume
	// a step at a time and a flick several.

	// swipeMin is how far a horizontal movement has to go to be a swipe at release.
	swipeMin = 120

	// A finger's direction is settled once, when it has traveled a notch along one axis at least
	// lockNum/lockDen times as far as along the other: up or down, and only that finger's vertical
	// travel turns the volume, or sideways, and none of it does. A drift of a few pixels off a
	// sideways swipe used to turn the volume, because every move was read on its own. A finger that
	// has gone lockGiveUp notches without either is a slant: never the volume, and a sideways swipe
	// only if it ends clearly sideways, as any swipe must.
	lockNum, lockDen = 3, 2
	lockGiveUp       = 2

	// holdAfter is how long a finger stays put before it is a hold, where holds are reported.
	holdAfter = 450 * time.Millisecond

	// followMove is how far a finger moves before it is followed, in follow mode (SetFollow).
	followMove = 12
)

// Kind is what the finger did.
type Kind string

const (
	Tap        Kind = "tap"
	SwipeUp    Kind = "swipe_up"   // reported per notch while the finger moves
	SwipeDown  Kind = "swipe_down" // likewise
	SwipeLeft  Kind = "swipe_left" // reported once, at release
	SwipeRight Kind = "swipe_right"

	// Hold, Drag and Release follow one finger that stayed put for holdAfter, on a device with
	// holdGestures: Hold once, Drag as it moves, Release where it lifts. No tap or swipe comes from
	// that finger.
	Hold    Kind = "hold"
	Drag    Kind = "drag"
	Release Kind = "release"
)

// Gesture is one thing the finger did, with where it started in the screen's frame (for Drag and
// Release: where the finger is).
type Gesture struct {
	Kind Kind
	X, Y int
	// Moved is a Hold that follow mode reported because the finger moved (SetFollow), not one that
	// stayed put for holdAfter: a page that opens something on a long press tells the two apart by it.
	Moved bool
}

// Point is a place in the screen's frame.
type Point struct{ X, Y int }

// ContactPhase is one stage of a raw single-finger contact in the screen's upright frame.
type ContactPhase string

const (
	ContactDown   ContactPhase = "down"
	ContactMove   ContactPhase = "move"
	ContactUp     ContactPhase = "up"
	ContactCancel ContactPhase = "cancel"
)

// Contact is a calibrated finger event in the screen's upright frame (0..Width-1 by 0..Height-1),
// for forwarding to an add-on while it owns the panel.
type Contact struct {
	Phase ContactPhase
	X, Y  int
}

func (g Gesture) String() string { return fmt.Sprintf("%s at %d,%d", g.Kind, g.X, g.Y) }

type Screen struct {
	// Gestures fires as they happen, on the reader's goroutine: listeners must not block.
	Gestures hook.Hook[Gesture]

	// Contacts fires every calibrated down, move, up and cancel of the followed finger, on the
	// reader's goroutine: listeners must not block.
	Contacts hook.Hook[Contact]

	// Down fires as the finger the screen follows lands (true) and lifts (false), on the reader's
	// goroutine: listeners must not block. That is the first finger down, and a second one that lands
	// while it is followed does not fire it. A listener that wants the current state reads Touched.
	Down hook.Hook[bool]

	// Landed fires once the finger the screen follows has a place, with where it came down, on the
	// reader's goroutine: listeners must not block. Down(true) comes before it, when the controller
	// has said only that there is a finger, and Down(false) ends it. It is for showing a press under
	// the finger; what the finger did still comes as a gesture.
	Landed hook.Hook[Point]

	dev  *input.Device
	rawW int // panel x range, exclusive
	rawH int // panel y range, exclusive

	mu     sync.Mutex
	down   bool    // a finger is on the panel
	follow bool    // every moving finger is followed (Hold, Drag, Release) rather than swiped
	holds  bool    // holds are reported on a device without holdGestures (SetHolds)
	cur    *finger // the finger down now, for Unfollow
}

// SetHolds reports holds on a device that otherwise does not (holdGestures): a finger that stays put
// for holdAfter is a Hold, and Release where it lifts, rather than a tap. The Show's night light wants
// that, a long press being the one thing that brings the screen up at night.
func (s *Screen) SetHolds(on bool) {
	s.mu.Lock()
	s.holds = on
	s.mu.Unlock()
}

// holding is whether a finger put down now is timed for a hold.
func (s *Screen) holding() bool {
	if holdGestures {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.holds
}

// Unfollow hands the finger down now back to swipes, when follow mode made it a Hold and a Drag: a
// page that took it for its own as it moved (a bar to seek on) and finds it is a swipe after all (the
// volume, a swipe down to stop a video) lets it go. From its next move on it is reported as if follow
// mode had been off all along, its travel since it landed included, so the swipe it is goes out; as
// it lifts it is a tap or a sideways swipe, never a Release. Follow mode itself is left as it is: the
// page that turned it on turns it off.
func (s *Screen) Unfollow() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f := s.cur; f != nil && f.held {
		f.held, f.unfollowed = false, true
	}
}

// SetFollow turns follow mode on or off: while on, a finger that moves is reported as Hold where it
// started, Drag as it goes and Release where it lifts, at once and without waiting to be held. A dial
// on the screen wants that; a finger that does not move is still a tap.
func (s *Screen) SetFollow(on bool) {
	s.mu.Lock()
	s.follow = on
	s.mu.Unlock()
}

var (
	once   sync.Once
	shared *Screen
)

func Get() *Screen {
	once.Do(func() { shared = &Screen{} })
	return shared
}

func (s *Screen) Name() string { return "touchscreen" }

// Wandered is whether the finger down now has gone further from where it landed than a tap moves: a
// slide sideways says nothing until it lifts, and a slow one up or down nothing until its first notch,
// so a page that acts while a finger stays put (a stepper held on the Show's settings) asks this.
// False with no finger down.
func (s *Screen) Wandered() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur != nil && s.cur.wandered
}

// Touched reports whether a finger is on the panel now.
func (s *Screen) Touched() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.down
}

// finger is the one contact being followed: the first slot that went down, until it lifts.
type finger struct {
	slot         int
	id           int32
	x, y         int // raw, current
	sx, sy       int // raw, where it started
	at           time.Time
	notched      int  // steps already reported along the vertical travel
	axis         axis // the direction it settled on (settle)
	swiped       bool // a notch went out, so this is not a tap
	seenX, seenY bool
	held         bool        // it became a hold: Drag and Release follow
	unfollowed   bool        // handed back to swipes (Unfollow): follow mode does not take it again
	holdTimer    *time.Timer // pending hold, stopped by movement or a lift
	wandered     bool        // it went further than a tap moves (tapMove), so its lift is no tap
	lastX, lastY int         // last landscape position emitted on Contacts
}

// axis is the direction a finger settled on.
type axis int8

const (
	unsettled axis = iota
	vertical
	horizontal
	slanted // neither, clearly: never the volume, and a swipe only if it ends sideways
)

// settle decides a finger's direction from its travel so far in frame pixels, once: after that it
// does not change, whatever the finger does. Called with s.mu held.
func settle(f *finger, dx, dy int) {
	if f.axis != unsettled {
		return
	}
	dx, dy = abs(dx), abs(dy)
	switch {
	case dy >= notch && dy*lockDen >= dx*lockNum:
		f.axis = vertical
	case dx >= notch && dx*lockDen >= dy*lockNum:
		f.axis = horizontal
	case max(dx, dy) >= lockGiveUp*notch:
		f.axis = slanted
	}
}

// track turns the controller's events into gestures until read fails.
func (s *Screen) track(ctx context.Context, path string, read func() (input.Event, error)) error {
	slot := 0
	var f *finger
	// Per-slot positions arrive before the slot's tracking id is known to be ours, so keep them all.
	// They are also where a new finger starts: the kernel leaves out a slot's X or Y when it has not
	// changed since the last contact there, so a finger put down exactly where the last one lifted
	// sends no position at all until it moves.
	type pos struct {
		x, y         int32
		seenX, seenY bool
	}
	slots := map[int]*pos{}

	// dropping is the time after the kernel said it lost events, until the report that ends the
	// damaged frame: what arrives in between is part of a frame that is not whole, and is skipped,
	// as the evdev documentation says to.
	dropping := false

	for {
		e, err := read()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("touch: reading %s: %w", path, err)
		}
		if e.Type == input.EvSyn && e.Code == synDropped {
			// Lost events leave the remembered positions out of step with the kernel's, and a finger
			// seeded from them could land somewhere it never was, or swipe where it never moved. So
			// they are forgotten, and a finger that is down is let go without acting on it: better a
			// touch missed than one in the wrong place.
			slots = map[int]*pos{}
			if f != nil {
				hadContact := f.sx >= 0
				cx, cy := f.lastX, f.lastY
				s.mu.Lock()
				if f.holdTimer != nil {
					f.holdTimer.Stop()
				}
				s.mu.Unlock()
				f = nil
				s.following(nil)
				s.setDown(false)
				if hadContact {
					s.Contacts.Emit(Contact{Phase: ContactCancel, X: cx, Y: cy})
				}
			}
			dropping = true
			continue
		}
		if dropping {
			if e.Type == input.EvSyn && e.Code == synReport {
				dropping = false
			}
			continue
		}
		switch e.Type {
		case input.EvAbs:
			p := slots[slot]
			if p == nil {
				p = &pos{}
				slots[slot] = p
			}
			switch e.Code {
			case absMTSlot:
				slot = int(e.Value)
			case absMTPositionX:
				p.x, p.seenX = e.Value, true
				if f != nil && f.slot == slot {
					s.mu.Lock()
					f.x, f.seenX = int(e.Value), true
					s.mu.Unlock()
				}
			case absMTPositionY:
				p.y, p.seenY = e.Value, true
				if f != nil && f.slot == slot {
					s.mu.Lock()
					f.y, f.seenY = int(e.Value), true
					s.mu.Unlock()
				}
			case absMTTrackingID:
				switch {
				case e.Value >= 0 && f == nil:
					f = &finger{slot: slot, id: e.Value, at: time.Now(), sx: -1}
					s.following(f)
					if q := slots[slot]; q != nil {
						f.x, f.seenX = int(q.x), q.seenX
						f.y, f.seenY = int(q.y), q.seenY
					}
					s.setDown(true)
					if s.holding() {
						nf := f
						s.mu.Lock()
						nf.holdTimer = time.AfterFunc(holdAfter, func() { s.holdFired(nf) })
						s.mu.Unlock()
					}
				case e.Value < 0 && f != nil && f.slot == slot:
					s.mu.Lock()
					if f.holdTimer != nil {
						f.holdTimer.Stop()
					}
					s.mu.Unlock()
					s.lift(f)
					f = nil
					s.following(nil)
					s.setDown(false)
				}
			}
		case input.EvKey:
			// BTN_TOUCH is the only lift some controllers send: the Spot's mtk-tpd reports multitouch
			// protocol A, with no slots and no tracking id of -1. On the Show it arrives beside the
			// tracking id and whichever comes second finds nothing to do.
			if e.Code != btnTouch {
				continue
			}
			switch {
			case e.Value == 1 && f == nil:
				f = &finger{slot: slot, at: time.Now(), sx: -1}
				s.following(f)
				// Seeded as the tracking id's finger is, for a controller that says BTN_TOUCH first.
				if q := slots[slot]; q != nil {
					f.x, f.seenX = int(q.x), q.seenX
					f.y, f.seenY = int(q.y), q.seenY
				}
				s.setDown(true)
				if s.holding() {
					nf := f
					s.mu.Lock()
					nf.holdTimer = time.AfterFunc(holdAfter, func() { s.holdFired(nf) })
					s.mu.Unlock()
				}
			case e.Value == 0 && f != nil:
				s.mu.Lock()
				if f.holdTimer != nil {
					f.holdTimer.Stop()
				}
				s.mu.Unlock()
				s.lift(f)
				f = nil
				s.following(nil)
				s.setDown(false)
			}
		case input.EvSyn:
			if e.Code != synReport || f == nil {
				continue
			}
			s.mu.Lock()
			// Evdev only sends coordinates that changed. A new contact may reuse
			// either axis from the slot's previous contact.
			if p := slots[f.slot]; p != nil {
				if !f.seenX && p.seenX {
					f.x, f.seenX = int(p.x), true
				}
				if !f.seenY && p.seenY {
					f.y, f.seenY = int(p.y), true
				}
			}
			landed := f.sx < 0 && f.seenX && f.seenY
			if landed {
				f.sx, f.sy = f.x, f.y
			}
			s.mu.Unlock()
			if landed {
				x, y := s.landscape(f.sx, f.sy)
				f.lastX, f.lastY = x, y
				s.Landed.Emit(Point{X: x, Y: y})
				s.Contacts.Emit(Contact{Phase: ContactDown, X: x, Y: y})
			} else if f.sx >= 0 {
				x, y := s.landscape(f.x, f.y)
				if x != f.lastX || y != f.lastY {
					f.lastX, f.lastY = x, y
					s.Contacts.Emit(Contact{Phase: ContactMove, X: x, Y: y})
				}
			}
			if f.sx >= 0 {
				s.moved(f)
			}
		}
	}
}

// following makes f the finger down now (nil when none), for Unfollow.
func (s *Screen) following(f *finger) {
	s.mu.Lock()
	s.cur = f
	s.mu.Unlock()
}

func (s *Screen) setDown(v bool) {
	s.mu.Lock()
	changed := s.down != v
	s.down = v
	s.mu.Unlock()
	if changed {
		s.Down.Emit(v)
	}
}

// landscape turns a raw panel point into the frame the screen draws in (device_*.go).
func (s *Screen) landscape(rx, ry int) (x, y int) {
	x, y = toFrame(s.rawW, s.rawH, rx, ry)
	return min(max(x, 0), Width-1), min(max(y, 0), Height-1)
}

// holdFired is the hold timer: the finger is a hold if it is still down, has a position and has not
// moved or swiped.
func (s *Screen) holdFired(f *finger) {
	s.mu.Lock()
	if !s.down || f.sx < 0 || f.swiped || f.held || f.unfollowed {
		s.mu.Unlock()
		return
	}
	x0, y0 := s.landscape(f.sx, f.sy)
	x1, y1 := s.landscape(f.x, f.y)
	if abs(x1-x0) > tapMove || abs(y1-y0) > tapMove {
		s.mu.Unlock()
		return
	}
	f.held = true
	s.mu.Unlock()
	s.Gestures.Emit(Gesture{Kind: Hold, X: x0, Y: y0})
}

// moved reports vertical travel a notch at a time while the finger is down, once it has settled up
// or down (settle). "Up" on the landscape screen is toward smaller landscape y.
func (s *Screen) moved(f *finger) {
	s.mu.Lock()
	if f.held {
		x, y := s.landscape(f.x, f.y)
		s.mu.Unlock()
		s.Gestures.Emit(Gesture{Kind: Drag, X: x, Y: y})
		return
	}
	x0, y0 := s.landscape(f.sx, f.sy)
	x1, y1 := s.landscape(f.x, f.y)
	if s.follow && !f.swiped && !f.unfollowed && (abs(x1-x0) > followMove || abs(y1-y0) > followMove) {
		f.held = true
		if f.holdTimer != nil {
			f.holdTimer.Stop()
		}
		s.mu.Unlock()
		s.Gestures.Emit(Gesture{Kind: Hold, X: x0, Y: y0, Moved: true})
		s.Gestures.Emit(Gesture{Kind: Drag, X: x1, Y: y1})
		return
	}
	if abs(x1-x0) > tapMove || abs(y1-y0) > tapMove {
		f.wandered = true
		if f.holdTimer != nil {
			f.holdTimer.Stop()
		}
	}
	settle(f, x1-x0, y1-y0)
	if f.axis != vertical {
		// Not settled yet, or settled on sideways or a slant: not a volume swipe.
		s.mu.Unlock()
		return
	}
	steps := (y0 - y1) / notch // positive: finger moved up
	// Counted under the lock and sent after it: holdFired reads swiped on the hold timer's goroutine.
	var ups, downs int
	for f.notched < steps {
		f.notched++
		ups++
	}
	for f.notched > steps {
		f.notched--
		downs++
	}
	if ups+downs > 0 {
		f.swiped = true
	}
	x, y := s.landscape(f.sx, f.sy)
	s.mu.Unlock()
	for range ups {
		s.Gestures.Emit(Gesture{Kind: SwipeUp, X: x, Y: y})
	}
	for range downs {
		s.Gestures.Emit(Gesture{Kind: SwipeDown, X: x, Y: y})
	}
}

// lift is the finger leaving: a tap if it barely moved and did not stay, a horizontal swipe if it
// settled sideways or on a slant and is clearly sideways where it lifts, nothing otherwise (its
// vertical notches already went out). A slant is let through so that a swipe which starts at an
// angle and then goes sideways is not lost; one settled up or down never is a sideways swipe.
func (s *Screen) lift(f *finger) {
	if f.sx < 0 {
		return
	}
	ux, uy := s.landscape(f.x, f.y)
	s.Contacts.Emit(Contact{Phase: ContactUp, X: ux, Y: uy})
	s.mu.Lock()
	isHold := f.held
	s.mu.Unlock()
	if isHold {
		x, y := s.landscape(f.x, f.y)
		s.Gestures.Emit(Gesture{Kind: Release, X: x, Y: y})
		return
	}
	x0, y0 := s.landscape(f.sx, f.sy)
	x1, y1 := s.landscape(f.x, f.y)
	dx, dy := x1-x0, y1-y0
	// The last position can arrive in the frame that lifts the finger, with no report of its own.
	s.mu.Lock()
	settle(f, dx, dy)
	sideways := f.axis == horizontal || f.axis == slanted
	s.mu.Unlock()
	held := time.Since(f.at)
	switch {
	// A finger that stayed put is a tap. tapHold only disqualifies one where a hold means something
	// else: on the Show nothing is reported for a hold, so a press held past half a second used to
	// emit nothing at all, and a deliberate slow press — the kind somebody makes half asleep at a
	// ringing alarm — did nothing anywhere on the device.
	case !f.swiped && abs(dx) <= tapMove && abs(dy) <= tapMove && (held <= tapHold || !holdGestures):
		s.Gestures.Emit(Gesture{Kind: Tap, X: x0, Y: y0})
	case !f.swiped && sideways && abs(dx) >= swipeMin && abs(dx) > 2*abs(dy):
		k := SwipeRight
		if dx < 0 {
			k = SwipeLeft
		}
		s.Gestures.Emit(Gesture{Kind: k, X: x0, Y: y0})
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
