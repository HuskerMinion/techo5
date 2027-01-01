//go:build !dot && !spot

package display

import (
	"image"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// A finger held on a stepper's − or + on the settings screen steps it again and again, slowly at first
// and faster the longer it stays, until it lifts. The touchscreen reports no hold on the Show (holds
// are for the dashboard and the night light, applyHolds), so the hold is timed here from where the
// finger landed, and the tap the lift then reports is not one more step. A row behind the settings lock
// does not repeat: its tap puts the PIN pad up on the lift, as ever. A stepper that a step left as it
// was (at its top or bottom) stops repeating, so a held volume does not chime on at 10. While a stepper
// repeats, the settings are changed in memory only and written to the flash once, when the finger lifts.

const (
	// stepHoldFirst is how long a finger stays on − or + before the stepper repeats: about as long
	// as a hold anywhere else on the device (the touchscreen's holdAfter).
	stepHoldFirst = 450 * time.Millisecond
	// stepHoldSlow is the wait between the first repeats, and stepHoldFast the shortest it comes
	// down to, each wait being stepHoldEase of the one before.
	stepHoldSlow = 250 * time.Millisecond
	stepHoldFast = 60 * time.Millisecond
	stepHoldEase = 0.85
	// stepHoldMax is the longest a stepper repeats under one finger: a lift the touchscreen never
	// reported must not leave it stepping, or the settings unwritten.
	stepHoldMax = 20 * time.Second
)

// stepperStep is one step of a stepper, as a tap on its − or + makes it; a test puts its own in.
var stepperStep = func(d *Display, id string, p part) { d.rowTap(id, p, 0) }

// stepperAfter times the next repeat, stepperNow is the clock stepHoldMax is counted on, and
// stepperWandered is whether the finger down has slid off where it landed. The tests put their own
// in, so nothing in them hangs on how fast the machine running them is.
var (
	stepperAfter = func(wait time.Duration, f func()) (stop func()) {
		t := time.AfterFunc(wait, f)
		return func() { t.Stop() }
	}
	stepperNow      = time.Now
	stepperWandered = func() bool { return touch.Get().Wandered() }
)

// stepperNoRepeat are the steppers a held finger does not repeat: the alarms' ring volume plays a round
// of the alarm sound at every step (alarm.SetRingVolume), which held would ring it over and over.
var stepperNoRepeat = map[string]bool{"ringvol": true}

// stepRepeat is the stepper under a finger that is down, while there is one to repeat.
type stepRepeat struct {
	mu       sync.Mutex
	seq      uint64 // which finger it is; 0 for none
	next     uint64 // the seq the next finger gets
	at       image.Point
	id       string
	part     part
	since    time.Time
	wait     time.Duration // before the next repeat
	repeated bool          // the finger down made a repeat, so its lift's tap is not another step
	stop     func()        // the next repeat's timer
	release  func()        // the config's held writes, from the first repeat until the finger lifts

	// before is the row's value as drawn when the last step was made, and shownAt how many settings
	// screens must have been drawn for one to show what that step made it: a frame under way as the
	// step was made may have been gathered before it.
	before  string
	shownAt uint64
}

// stepHoldWait is the wait after a repeat that waited wait.
func stepHoldWait(wait time.Duration) time.Duration {
	return max(stepHoldFast, time.Duration(float64(wait)*stepHoldEase))
}

// sheetOnTop is whether the page is the settings screen with nothing over it: no open list, PIN pad,
// call, ring, or anything else that takes the finger first.
func (p pageID) sheetOnTop() bool {
	return p.sheet && !p.picker && !p.pin && !p.call && !p.ring && !p.ask && !p.videoAsk && !p.video &&
		!p.pairing && !p.wifi && !p.qr && !p.camTest && !p.drawer
}

// stepperLanded is a finger coming down at at on the page shown: on a stepper's − or + of the
// settings screen, it is timed for a repeat. Any finger before it is let go first. refused is a card
// over the page under the finger (pressRefused).
func (d *Display) stepperLanded(at image.Point, shown pageID, refused bool) {
	d.stepperStop()
	h := &d.stepper
	h.mu.Lock()
	h.repeated = false
	h.mu.Unlock()
	if refused || d.r == nil || !shown.sheetOnTop() {
		return
	}
	z, ok := d.r.zoneAt(at.X, at.Y)
	stepper := ok && z.kind == zoneRow && (z.part == partMinus || z.part == partPlus)
	if !stepper || stepperNoRepeat[z.id] || rowLocked(z.id) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.next++
	seq := h.next
	h.seq, h.at, h.id, h.part, h.since, h.wait = seq, at, z.id, z.part, stepperNow(), stepHoldSlow
	h.stop = stepperAfter(stepHoldFirst, func() { d.stepperTick(seq) })
}

// stepperAt is the stepper the finger is on, as last drawn, and how many settings screens had been
// drawn then, while it is still there to step: the finger still where it landed, the settings screen
// up and on top, the panel lit, the row open, and the same − or + under the finger in the frame drawn.
// The touchscreen says nothing of a finger sliding sideways until it lifts, nor of a slow one up or
// down until its first notch, so it is asked (Wandered).
func (d *Display) stepperAt(at image.Point, id string, p part) (zone, uint64, bool) {
	if d.r == nil || d.panelActive() || stepperWandered() || pinIsOpen() || rowLocked(id) {
		return zone{}, 0, false
	}
	d.mu.Lock()
	ok := d.sheet && d.on && d.pageShown.sheetOnTop()
	d.mu.Unlock()
	if !ok {
		return zone{}, 0, false
	}
	z, frames, ok := d.r.zoneFrameAt(at.X, at.Y)
	if !ok || z.kind != zoneRow || z.id != id || z.part != p {
		return zone{}, 0, false
	}
	return z, frames, true
}

// stepperTick is one repeat of finger seq's stepper, and the next one timed. The step is made under
// h.mu, so a lift (stepperStop) waits for it rather than letting it land after the finger is up.
func (d *Display) stepperTick(seq uint64) {
	h := &d.stepper
	h.mu.Lock()
	if h.seq != seq {
		h.mu.Unlock()
		return
	}
	z, frames, ok := d.stepperAt(h.at, h.id, h.part)
	if !ok || stepperNow().Sub(h.since) > stepHoldMax {
		h.mu.Unlock()
		d.stepperStopSeq(seq)
		return
	}
	if h.repeated {
		if frames < h.shownAt {
			// Not drawn since the last step yet: asked for, and looked at again shortly.
			h.stop = stepperAfter(stepHoldFast, func() { d.stepperTick(seq) })
			h.mu.Unlock()
			d.wake()
			return
		}
		if z.value == h.before {
			// The last step changed nothing: the stepper is at its end.
			h.mu.Unlock()
			d.stepperStopSeq(seq)
			return
		}
	}
	// A step is a touch on the settings, as a tap is (nextTap): the lock stays open under a finger
	// that is holding, rather than closing on the row part way through.
	stillHere()
	// Marked before the step, so a lift's tap leaves it out.
	h.repeated = true
	if h.release == nil {
		h.release = config.HoldWrites()
	}
	// The second frame from now is the first sure to be gathered after the step.
	h.before, h.shownAt = z.value, frames+2
	stepperStep(d, h.id, h.part)
	wait := h.wait
	h.wait = stepHoldWait(wait)
	h.stop = stepperAfter(wait, func() { d.stepperTick(seq) })
	h.mu.Unlock()
	d.wake()
}

// stepperStop lets go of the finger's stepper, if any: no more repeats, and what they changed written.
func (d *Display) stepperStop() { d.stepperStopSeq(0) }

// stepperStopSeq is stepperStop for finger seq only, or for whichever finger it is with 0.
func (d *Display) stepperStopSeq(seq uint64) {
	h := &d.stepper
	h.mu.Lock()
	if h.seq == 0 || (seq != 0 && h.seq != seq) {
		h.mu.Unlock()
		return
	}
	if h.stop != nil {
		h.stop()
	}
	release := h.release
	h.seq, h.stop, h.release = 0, nil, nil
	h.mu.Unlock()
	if release != nil {
		release()
	}
}

// stepperTapped is the lift's tap on the settings screen: whether its finger made a stepper repeat, so
// the tap is not one more step. The finger's stepper is let go either way. The touchscreen reports the
// tap before the lift (Down), and a finger that stopped repeating before it lifted (stepHoldMax, the
// row locking) still made its steps, so this is kept until the next finger lands.
func (d *Display) stepperTapped() bool {
	h := &d.stepper
	h.mu.Lock()
	repeated := h.repeated
	h.repeated = false
	h.mu.Unlock()
	d.stepperStop()
	return repeated
}

// zoneFrameAt is zoneAt, and how many settings screens had been drawn when it was.
func (r *renderer) zoneFrameAt(x, y int) (zone, uint64, bool) {
	r.zmu.Lock()
	defer r.zmu.Unlock()
	z, ok := zoneIn(r.zones, image.Pt(x, y), r.s(zoneSlop))
	return z, r.sheetFrames, ok
}
