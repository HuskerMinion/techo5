//go:build !dot && !spot

package display

import (
	"testing"
	"time"
)

// fakeWanter is a screen that wants a frame of its own (a Panel's app connected again, the GPU helper
// gone), or not.
type fakeWanter struct {
	wants bool
	asked int
}

func (f *fakeWanter) Wants() bool { f.asked++; return f.wants }

// The plain clock as last drawn whole is skipped only while the screen wants nothing of its own: a
// screen that wants a frame gets the clock drawn and presented again, though nothing on it changed.
func TestTheClockIsDrawnForAScreenThatWantsAFrame(t *testing.T) {
	now := time.Now()
	d := &Display{clockDrawn: "clock", clockDrawnAt: now.Add(-time.Second), clockCalm: true}
	if dev := (&fakeWanter{}); !d.clockKept("clock", now, dev) || dev.asked != 1 {
		t.Fatalf("a calm clock as last drawn, on a screen that wants nothing: kept %v, Wants asked %d times; want kept, asked once",
			d.clockKept("clock", now, dev), dev.asked)
	}
	if dev := (&fakeWanter{wants: true}); d.clockKept("clock", now, dev) {
		t.Fatal("a screen that wants a frame had the clock skipped")
	}
	// The other reasons to draw stand without asking the screen.
	for name, d := range map[string]*Display{
		"another clock": {clockDrawn: "other", clockDrawnAt: now, clockCalm: true},
		"not calm":      {clockDrawn: "clock", clockDrawnAt: now},
		"artStep on":    {clockDrawn: "clock", clockDrawnAt: now.Add(-artStep), clockCalm: true},
	} {
		if d.clockKept("clock", now, &fakeWanter{}) {
			t.Errorf("%s: kept", name)
		}
	}
	if (&Display{clockCalm: true, clockDrawnAt: now}).clockKept("", now, &fakeWanter{}) {
		t.Error("a frame with no clock key kept")
	}
}
