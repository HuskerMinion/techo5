//go:build !dot && !spot

package display

import (
	"image"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// stepperDisplay is a Show with the settings screen up and on top, its last frame having drawn one
// stepper's + at plus and a switch at other.
func stepperDisplay(t *testing.T) (d *Display, plus, other image.Point) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	d = &Display{on: true, sheet: true, poke: make(chan struct{}, 1), r: newRenderer(img)}
	d.pageShown = pageID{sheet: true}
	d.r.zones = []zone{
		{r: image.Rect(100, 100, 160, 160), kind: zoneRow, id: "bass", part: partPlus},
		{r: image.Rect(400, 100, 460, 160), kind: zoneRow, id: "bass", part: partMain},
	}
	t.Cleanup(d.stepperStop)
	return d, image.Pt(130, 130), image.Pt(430, 130)
}

// countSteps puts a step in that counts itself and saves the count as the bass, for the file to show
// when it was written.
func countSteps(t *testing.T) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	was := stepperStep
	stepperStep = func(_ *Display, id string, p part) {
		if id != "bass" || p != partPlus {
			t.Errorf("stepped %s %v, want bass's +", id, p)
		}
		_ = config.Set().Speaker().Bass(float64(n.Add(1)))
	}
	t.Cleanup(func() { stepperStep = was })
	return &n
}

func bassOnDisk(t *testing.T, path string) float64 {
	t.Helper()
	st, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Get().Speaker.Bass
}

// A finger held on a stepper's + steps it again and again, faster as it stays, and writes the settings
// once, when it lifts; the lift's tap is not one more step.
func TestAHeldStepperRepeatsAndWritesOnceOnTheLift(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	config.Use(path)
	d, plus, _ := stepperDisplay(t)
	n := countSteps(t)

	d.stepperLanded(plus, d.pageShown, false)
	time.Sleep(stepHoldFirst + stepHoldSlow + stepHoldWait(stepHoldSlow) + 100*time.Millisecond)
	if got := n.Load(); got < 3 {
		t.Fatalf("%d steps after holding past three repeats, want at least 3", got)
	}
	if got := bassOnDisk(t, path); got != 0 {
		t.Fatalf("the file has bass %v while the finger is down, want nothing written yet", got)
	}
	if !d.stepperTapped() {
		t.Fatal("the lift's tap after repeats was let through as one more step")
	}
	d.stepperStop() // the lift itself, which the touchscreen reports after the tap
	steps := n.Load()
	if got := bassOnDisk(t, path); got != float64(steps) {
		t.Fatalf("the file has bass %v after the lift, want %d", got, steps)
	}
	time.Sleep(stepHoldSlow + 50*time.Millisecond)
	if got := n.Load(); got != steps {
		t.Fatalf("%d steps after the lift, want it to stay at %d", got, steps)
	}
}

// A quick tap on a stepper does not repeat, and its tap is the step; a finger on anything that is not
// a stepper's − or +, or on a page over the settings, is never timed.
func TestOnlyAStepperHeldOnTheSettingsRepeats(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	d, plus, other := stepperDisplay(t)
	n := countSteps(t)

	d.stepperLanded(plus, d.pageShown, false)
	time.Sleep(stepHoldFirst / 3)
	if d.stepperTapped() {
		t.Fatal("a quick tap on a stepper was taken for a repeat")
	}

	d.stepperLanded(other, d.pageShown, false)
	d.stepperLanded(plus, pageID{sheet: true, pin: true}, false)
	d.mu.Lock()
	shown := d.pageShown
	d.mu.Unlock()
	d.stepperLanded(plus, shown, true) // a card over the page
	time.Sleep(stepHoldFirst + stepHoldSlow)
	if got := n.Load(); got != 0 {
		t.Fatalf("%d steps from fingers that were not on a stepper of the settings, want none", got)
	}
}

// The stepper stops when the settings go away under the finger, and the lift's tap is still not one more
// step for the repeats it made.
func TestAHeldStepperStopsWhenTheSettingsClose(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	d, plus, _ := stepperDisplay(t)
	n := countSteps(t)

	d.stepperLanded(plus, d.pageShown, false)
	time.Sleep(stepHoldFirst + 50*time.Millisecond)
	d.mu.Lock()
	d.sheet = false
	d.mu.Unlock()
	time.Sleep(2 * stepHoldSlow)
	steps := n.Load()
	if steps != 1 {
		t.Fatalf("%d steps, want the one before the settings closed", steps)
	}
	if !d.stepperTapped() {
		t.Fatal("the lift's tap after a repeat was let through as one more step")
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
