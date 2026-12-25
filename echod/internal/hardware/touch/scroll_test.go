//go:build !dot && !panel

package touch

import (
	"image"
	"testing"
	"time"
)

// A finger going up or down reports its exact travel on every move, before the notches, and once more
// as it lifts; one going sideways reports none.
func TestScrollTravel(t *testing.T) {
	n := notch
	start := image.Pt(Width/2, Height/2+2*n)
	var got []Scroll
	kinds := drawnWith(path(start, image.Pt(0, -3*n)), func(s *Screen) {
		s.Scrolls.Listen(func(sc Scroll) { got = append(got, sc) })
	})
	if count(kinds, SwipeUp) != 3 {
		t.Fatalf("notches = %v, want 3 up", kinds)
	}
	if len(got) < 2 || !got[len(got)-1].Done {
		t.Fatalf("scrolls = %+v, want moves and a lift", got)
	}
	if last := got[len(got)-1]; last.Travel != 3*n {
		t.Errorf("travel at lift = %d, want %d", last.Travel, 3*n)
	}
	for i := 1; i < len(got); i++ {
		if got[i].Travel < got[i-1].Travel || got[i].Finger != got[0].Finger {
			t.Fatalf("scrolls = %+v, want one finger's travel growing", got)
		}
	}

	got = nil
	drawnWith(path(image.Pt(Width/4, Height/2), image.Pt(4*n, 0)), func(s *Screen) {
		s.Scrolls.Listen(func(sc Scroll) { got = append(got, sc) })
	})
	if len(got) != 0 {
		t.Errorf("a sideways swipe reported scrolls %+v", got)
	}
}

// The speed a finger lifts at is its last travel's, and none once it sat still before lifting.
func TestLiftSpeed(t *testing.T) {
	t0 := time.Unix(100, 0)
	var f finger
	for i := range 20 {
		f.sample(t0.Add(time.Duration(i)*10*time.Millisecond), i*20) // 2000 px a second
	}
	end := t0.Add(190 * time.Millisecond)
	if v := liftSpeed(f.samples, end); v < 1900 || v > 2100 {
		t.Errorf("flick: speed %v, want about 2000", v)
	}
	if v := liftSpeed(f.samples, end.Add(200*time.Millisecond)); v != 0 {
		t.Errorf("stopped then lifted: speed %v, want 0", v)
	}
	if len(f.samples) > 12 {
		t.Errorf("kept %d samples, want only the last %v", len(f.samples), flingWindow)
	}
	if v := liftSpeed(nil, end); v != 0 {
		t.Errorf("no samples: speed %v", v)
	}
}
