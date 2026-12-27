//go:build spot

package display

import (
	"bytes"
	"context"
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

func TestPlayStartGivesWayToARing(t *testing.T) {
	n := 0
	playStart(context.Background(), image.NewRGBA(image.Rect(0, 0, 480, 480)), func() error { n++; return nil }, func() bool { return n == 3 })
	if n != 3 {
		t.Errorf("%d frames before the ring took the screen, want 3", n)
	}
}
