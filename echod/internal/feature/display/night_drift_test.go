//go:build !dot && !spot

package display

import (
	"image"
	"testing"
	"time"
)

// The night clock wanders with the day clocks' drift in each of its styles, so its digits do not stand
// on the same pixels all night (#1065). Each style centers what it draws on the screen, so the middle
// of what it lights moves by clockDrift: from 00:00, where the drift is nil, to 00:08, where it is
// well off center (the digits differ only in a 0 against an 8, the same outline in every style).
func TestNightClockDrifts(t *testing.T) {
	isolateDriftTest(t)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	still := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	if d := r.clockDrift(still); d != (image.Point{}) {
		t.Fatalf("test setup: drift at 00:00 is %v", d)
	}
	moved := time.Date(2026, 12, 17, 0, 8, 0, 0, time.UTC)
	want := r.clockDrift(moved)
	if want.X < r.s(5) && want.X > -r.s(5) {
		t.Fatalf("test setup: drift at 00:08 is only %v", want)
	}
	for _, style := range []string{nightStylePlain, nightStyleLED, nightStyleFlip} {
		middle := func(now time.Time) image.Point {
			r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
			r.draw(scene{now: now, phase: "idle", redClock: true, redStyle: style, redBrightness: 100})
			b := litBounds(r.dst)
			if b.Empty() {
				t.Fatalf("style %q at %v: nothing lit", style, now)
			}
			return image.Pt((b.Min.X+b.Max.X)/2, (b.Min.Y+b.Max.Y)/2)
		}
		got := middle(moved).Sub(middle(still))
		if abs(got.X-want.X) > 2 || abs(got.Y-want.Y) > 2 {
			t.Errorf("style %q: the clock moved %v from 00:00 to 00:08, want the drift %v", style, got, want)
		}
	}
}

// litBounds is the smallest rectangle holding every pixel of img that is not black.
func litBounds(img *image.RGBA) image.Rectangle {
	var b image.Rectangle
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
			i := img.PixOffset(x, y)
			if img.Pix[i]|img.Pix[i+1]|img.Pix[i+2] != 0 {
				b = b.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return b
}
