//go:build !dot && !spot

package display

import (
	"image"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// stepClock stands in for the repeat's timer and clock: a test moves it on by hand, so nothing in it
// waits on the machine, and it records each wait asked for.
type stepClock struct {
	mu       sync.Mutex
	now      time.Time
	pending  func() // the repeat timed next, if any
	waits    []time.Duration
	wandered bool
	// limit is where the stepper stops going up (0 for nowhere), and lag that its steps are not drawn
	// until a test says so (drawn).
	limit int
	lag   bool
}

// fire runs the repeat timed next, moving the clock on by its wait; false when there is none.
func (c *stepClock) fire() bool {
	c.mu.Lock()
	f := c.pending
	c.pending = nil
	if f != nil {
		c.now = c.now.Add(c.waits[len(c.waits)-1])
	}
	c.mu.Unlock()
	if f == nil {
		return false
	}
	f()
	return true
}

func (c *stepClock) timed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pending != nil
}

// drawn is two settings screens drawn since the last step, the second of which shows it.
func drawn(d *Display) {
	d.r.zmu.Lock()
	d.r.sheetFrames += 2
	d.r.zmu.Unlock()
}

// stepperFakes puts the clock in, with a step that counts itself into steps, saves the count as the
// bass, for the file to show when it was written, and draws it on the stepper, up to c.limit.
func stepperFakes(t *testing.T) (*stepClock, *[]string) {
	t.Helper()
	c := &stepClock{now: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	var steps []string
	after, now, wandered, step := stepperAfter, stepperNow, stepperWandered, stepperStep
	stepperAfter = func(wait time.Duration, f func()) func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.pending = f
		c.waits = append(c.waits, wait)
		return func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.pending = nil
		}
	}
	stepperNow = func() time.Time {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.now
	}
	stepperWandered = func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.wandered
	}
	stepperStep = func(d *Display, id string, _ part) {
		steps = append(steps, id)
		_ = config.Set().Speaker().Bass(float64(len(steps)))
		c.mu.Lock()
		v, lag := len(steps), c.lag
		if c.limit > 0 {
			v = min(v, c.limit)
		}
		c.mu.Unlock()
		d.r.zmu.Lock()
		for i := range d.r.zones {
			if d.r.zones[i].id == id {
				d.r.zones[i].value = strconv.Itoa(v)
			}
		}
		d.r.zmu.Unlock()
		if !lag {
			drawn(d)
		}
	}
	t.Cleanup(func() { stepperAfter, stepperNow, stepperWandered, stepperStep = after, now, wandered, step })
	return c, &steps
}

// stepperDisplay is a Show with the settings screen up and on top, its last frame having drawn the
// bass's + at plus, the ring volume's + at ring, and a switch at other.
func stepperDisplay(t *testing.T) (d *Display, plus, ring, other image.Point) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	d = &Display{on: true, sheet: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
	d.pageShown = pageID{sheet: true}
	d.r.zones = []zone{
		{r: image.Rect(100, 100, 160, 160), kind: zoneRow, id: "bass", part: partPlus},
		{r: image.Rect(100, 300, 160, 360), kind: zoneRow, id: "ringvol", part: partPlus},
		{r: image.Rect(400, 100, 460, 160), kind: zoneRow, id: "bass", part: partMain},
	}
	t.Cleanup(d.stepperStop)
	return d, image.Pt(130, 130), image.Pt(130, 330), image.Pt(430, 130)
}

func bassOnDisk(t *testing.T, path string) float64 {
	t.Helper()
	st, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Get().Speaker.Bass
}

// A finger held on a stepper's + steps it again and again, each wait shorter down to stepHoldFast, and
// writes the settings once, when it lifts; the lift's tap is not one more step.
func TestAHeldStepperRepeatsAndWritesOnceOnTheLift(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	useConfig(t, path)
	c, steps := stepperFakes(t)
	d, plus, _, _ := stepperDisplay(t)

	d.stepperLanded(plus, d.pageShown, false)
	for range 20 {
		if !c.fire() {
			t.Fatal("a held stepper stopped repeating")
		}
	}
	if got := len(*steps); got != 20 {
		t.Fatalf("%d steps after 20 repeats", got)
	}
	want := []time.Duration{stepHoldFirst, stepHoldSlow}
	for w := stepHoldSlow; len(want) < 21; {
		w = stepHoldWait(w)
		want = append(want, w)
	}
	for i, w := range c.waits {
		if w != want[i] {
			t.Fatalf("wait %d is %v, want %v (all: %v)", i, w, want[i], c.waits)
		}
	}
	if last := c.waits[len(c.waits)-1]; last != stepHoldFast {
		t.Fatalf("the waits come down to %v, want %v", last, stepHoldFast)
	}
	if got := bassOnDisk(t, path); got != 0 {
		t.Fatalf("the file has bass %v while the finger is down, want nothing written yet", got)
	}

	if !d.stepperTapped() {
		t.Fatal("the lift's tap after repeats was let through as one more step")
	}
	d.stepperStop() // the lift itself, which the touchscreen reports after the tap
	if got := bassOnDisk(t, path); got != 20 {
		t.Fatalf("the file has bass %v after the lift, want 20", got)
	}
	if c.timed() {
		t.Fatal("a repeat is still timed after the lift")
	}
}

// A quick tap on a stepper does not repeat, and its tap is the step.
func TestAQuickTapOnAStepperIsOneStep(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	c, steps := stepperFakes(t)
	d, plus, _, _ := stepperDisplay(t)

	d.stepperLanded(plus, d.pageShown, false)
	if d.stepperTapped() {
		t.Fatal("a quick tap on a stepper was taken for a repeat")
	}
	if c.timed() || len(*steps) != 0 {
		t.Fatalf("a quick tap left a repeat timed (%v) or stepped %d times", c.timed(), len(*steps))
	}
}

// A finger on anything that is not a stepper's − or +, on the ring volume, which plays the alarm at
// each step, or on a page over the settings is never timed.
func TestOnlyARepeatableStepperOnTheSettingsIsTimed(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	c, _ := stepperFakes(t)
	d, plus, ring, other := stepperDisplay(t)

	for _, f := range []struct {
		name    string
		at      image.Point
		shown   pageID
		refused bool
	}{
		{"a switch", other, d.pageShown, false},
		{"the ring volume", ring, d.pageShown, false},
		{"a PIN pad over the settings", plus, pageID{sheet: true, pin: true}, false},
		{"an open list", plus, pageID{sheet: true, picker: true}, false},
		{"a card over the page", plus, d.pageShown, true},
	} {
		d.stepperLanded(f.at, f.shown, f.refused)
		if c.timed() {
			t.Errorf("a finger on %s was timed for a repeat", f.name)
		}
		d.stepperStop()
	}
}

// The repeat stops, and the lift's tap is still not one more step for the repeats it made, when the
// finger slides off where it landed, when the settings close, and once stepHoldMax has gone by.
func TestAHeldStepperStops(t *testing.T) {
	for _, f := range []struct {
		name string
		then func(d *Display, c *stepClock)
	}{
		{"the finger slides", func(_ *Display, c *stepClock) {
			c.mu.Lock()
			c.wandered = true
			c.mu.Unlock()
		}},
		{"the settings close", func(d *Display, _ *stepClock) {
			d.mu.Lock()
			d.sheet = false
			d.mu.Unlock()
		}},
		{"the cap is reached", func(_ *Display, c *stepClock) {
			c.mu.Lock()
			c.now = c.now.Add(stepHoldMax)
			c.mu.Unlock()
		}},
	} {
		t.Run(f.name, func(t *testing.T) {
			useConfig(t, filepath.Join(t.TempDir(), "state.json"))
			c, steps := stepperFakes(t)
			d, plus, _, _ := stepperDisplay(t)

			d.stepperLanded(plus, d.pageShown, false)
			c.fire()
			f.then(d, c)
			c.fire()
			if got := len(*steps); got != 1 {
				t.Fatalf("%d steps, want the one before %s", got, f.name)
			}
			if c.timed() {
				t.Fatalf("a repeat is still timed after %s", f.name)
			}
			if !d.stepperTapped() {
				t.Fatal("the lift's tap after a repeat was let through as one more step")
			}
		})
	}
}

// A stepper whose step changed nothing is at its end and stops repeating there: the one step past it
// is all, as one tap past it would be, and a held volume does not chime on.
func TestAHeldStepperStopsAtItsEnd(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	c, steps := stepperFakes(t)
	c.limit = 3
	d, plus, _, _ := stepperDisplay(t)

	d.stepperLanded(plus, d.pageShown, false)
	for range 10 {
		if !c.fire() {
			break
		}
	}
	if got := len(*steps); got != 4 {
		t.Fatalf("%d steps up to an end three steps away, want the three and the one that changed nothing", got)
	}
	if c.timed() {
		t.Fatal("a repeat is still timed at the stepper's end")
	}
	if !d.stepperTapped() {
		t.Fatal("the lift's tap after repeats was let through as one more step")
	}
}

// A step not drawn yet is not taken for one that changed nothing: the repeat waits for the frame that
// shows it, asking for one, and goes on once it is drawn.
func TestAHeldStepperWaitsForItsStepToBeDrawn(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	c, steps := stepperFakes(t)
	c.lag = true
	d, plus, _, _ := stepperDisplay(t)

	d.stepperLanded(plus, d.pageShown, false)
	c.fire()
	select {
	case <-d.poke: // the step's own ask for a frame
	default:
	}
	c.fire()
	if got := len(*steps); got != 1 {
		t.Fatalf("%d steps before the first was drawn, want 1", got)
	}
	if !c.timed() || c.waits[len(c.waits)-1] != stepHoldFast {
		t.Fatalf("waiting for a frame, the repeat is timed %v (waits %v), want a look again after %v", c.timed(), c.waits, stepHoldFast)
	}
	select {
	case <-d.poke:
	default:
		t.Fatal("waiting for a frame, the repeat did not ask for one")
	}
	drawn(d)
	c.fire()
	if got := len(*steps); got != 2 {
		t.Fatalf("%d steps after the first was drawn, want 2", got)
	}
}

// The waits between repeats shrink to stepHoldFast and no further.
func TestStepperRepeatsSpeedUpToAFloor(t *testing.T) {
	w := stepHoldSlow
	for range 100 {
		next := stepHoldWait(w)
		if next > w || next < stepHoldFast {
			t.Fatalf("after %v the wait is %v", w, next)
		}
		w = next
	}
	if w != stepHoldFast {
		t.Fatalf("the wait settles at %v, want %v", w, stepHoldFast)
	}
}
