//go:build spot

package display

import (
	"bytes"
	"image"
	"image/draw"
	"image/png"
	"testing"
	"time"
)

// The still mark is the bootloader's picture, and the moving one has it in the same place under arcs that
// stay clear of it.
func TestSpotMarkStaysPut(t *testing.T) {
	src, err := png.Decode(bytes.NewReader(bootStillPNG))
	if err != nil {
		t.Fatal(err)
	}
	want, still, moving := image.NewRGBA(image.Rect(0, 0, 480, 480)), image.NewRGBA(image.Rect(0, 0, 480, 480)), image.NewRGBA(image.Rect(0, 0, 480, 480))
	draw.Draw(want, want.Rect, src, image.Point{}, draw.Src)
	BootStill(still)
	loadingFrame(moving)(1300 * time.Millisecond)
	arcs := 0
	for y := range 480 {
		for x := range 480 {
			w, s, m := want.RGBAAt(x, y), still.RGBAAt(x, y), moving.RGBAAt(x, y)
			if d := max(int(w.R)-int(s.R), int(w.G)-int(s.G), int(w.B)-int(s.B)); d > 12 {
				t.Fatalf("the still mark lost %v at %d,%d", w, x, y)
			}
			if image.Pt(x, y).In(spotMark) {
				if m != s {
					t.Fatalf("the moving mark is %v at %d,%d, want %v", m, x, y, s)
				}
			} else if m != s {
				arcs++
			}
		}
	}
	if arcs == 0 {
		t.Error("no arcs beside the mark")
	}
}

// The mark moves once, from the daemon's first frame, and gives way for good to anything else.
func TestStartSplash(t *testing.T) {
	t0 := time.Now()
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	var s startSplash
	s.begin(t0)
	if !s.up(t0, true) || !s.up(at(2900), true) {
		t.Error("not up in the first three seconds")
	}
	if s.up(at(3000), true) {
		t.Error("still up after three seconds")
	}
	s.begin(at(3100)) // the loop run anew after a restart of the service
	if s.up(at(3100), true) {
		t.Error("up a second time")
	}

	s = startSplash{}
	s.begin(t0)
	if s.up(t0, false) || s.up(at(100), true) {
		t.Error("up over, or again after, something else on the screen, or at night")
	}

	// Frames that never came to it (a dark screen, an add-on's panel): not when the clock is back later.
	s = startSplash{}
	s.begin(t0)
	s.begin(at(60000))
	if s.up(at(60000), true) {
		t.Error("up a minute after the start")
	}
}

func TestSpotArcsFollowTheMark(t *testing.T) {
	small, wide := image.NewRGBA(image.Rect(0, 0, 480, 480)), image.NewRGBA(image.Rect(0, 0, 960, 480))
	loadingFrame(small)(time.Second)
	loadingFrame(wide)(time.Second)
	for y := range 480 {
		for x := range 480 {
			if a, b := small.RGBAAt(x, y), wide.RGBAAt(x+240, y); a != b {
				t.Fatalf("%v at %d,%d, %v on the wider canvas", a, x, y, b)
			}
		}
	}
}
