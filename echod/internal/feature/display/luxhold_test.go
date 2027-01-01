//go:build !dot

package display

import (
	"testing"
	"time"
)

func TestADarkerRoomIsFollowedOnlyOnceItLasts(t *testing.T) {
	t0 := time.Unix(1000, 0)
	var h luxHold
	if got := h.lux(200, t0); got != 200 {
		t.Fatalf("first reading: got %v, want 200", got)
	}
	// A hand over the sensor, then gone again: the light never drops.
	if got := h.lux(5, t0.Add(time.Second)); got != 200 {
		t.Fatalf("a hand's shadow: got %v, want 200 held", got)
	}
	if !h.waiting() {
		t.Fatal("a darker reading held: want waiting")
	}
	if got := h.lux(200, t0.Add(2*time.Second)); got != 200 || h.waiting() {
		t.Fatalf("hand gone: got %v waiting=%v, want 200 and not waiting", got, h.waiting())
	}
	// The light going out for good: held, then followed once it has lasted dimHold.
	if got := h.lux(5, t0.Add(3*time.Second)); got != 200 {
		t.Fatalf("lights out at once: got %v, want 200 held", got)
	}
	if got := h.lux(5, t0.Add(3*time.Second+dimHold-time.Millisecond)); got != 200 {
		t.Fatalf("just under dimHold: got %v, want 200 held", got)
	}
	if got := h.lux(5, t0.Add(3*time.Second+dimHold)); got != 5 || h.waiting() {
		t.Fatalf("after dimHold: got %v waiting=%v, want 5 and not waiting", got, h.waiting())
	}
	// A brighter room is followed at once.
	if got := h.lux(300, t0.Add(10*time.Second)); got != 300 {
		t.Fatalf("lights on: got %v, want 300 at once", got)
	}
}
