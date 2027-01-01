//go:build !dot && !spot

package display

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// On the Now Playing page, a swipe up or down is the followed player's volume when the page shows one
// that takes a volume, and the bar shows its level as a percentage; this device's speaker is left
// alone (#825).
func TestASwipeOnAFollowedPageIsThatPlayersVolume(t *testing.T) {
	d, steps := volumeSwipeDisplay(t)
	asked := followSteps(t, 0.43, true)
	d.showingPlaying = true
	d.gesture(touch.Gesture{Kind: touch.SwipeUp, X: 480, Y: 240})
	d.gesture(touch.Gesture{Kind: touch.SwipeDown, X: 480, Y: 240})
	if len(*asked) != 2 || (*asked)[0] != +1 || (*asked)[1] != -1 {
		t.Errorf("followed steps %v, want [1 -1]", *asked)
	}
	if len(*steps) != 0 {
		t.Errorf("this device's volume moved by %v", *steps)
	}
	if !d.volFollowed || d.volume != 43 || d.volAt.IsZero() {
		t.Errorf("shown %d (followed %v), want the followed 43", d.volume, d.volFollowed)
	}

	// This device's own level moving (its buttons, Home Assistant) is shown as its own again.
	d.volumeMoved(12)
	if d.volFollowed || d.volume != 12 {
		t.Errorf("shown %d (followed %v), want this device's 12", d.volume, d.volFollowed)
	}

	// With Swipe for volume off, the followed player's volume is left alone too.
	d.volumeSwipeSw.OnCommand(false)
	d.gesture(touch.Gesture{Kind: touch.SwipeUp, X: 480, Y: 240})
	if len(*asked) != 2 || len(*steps) != 0 {
		t.Errorf("a swipe with the setting off moved %v and %v", *asked, *steps)
	}
}

// A followed player that takes no volume leaves the swipe this device's, as before; and off the page
// (the clock, or the page under the settings) the followed player is never asked (#825).
func TestASwipeWithoutAFollowedVolumeIsThisDevices(t *testing.T) {
	d, steps := volumeSwipeDisplay(t)
	asked := followSteps(t, 0, false)
	d.showingPlaying = true
	d.gesture(touch.Gesture{Kind: touch.SwipeUp, X: 480, Y: 240})
	if len(*asked) != 1 || len(*steps) != 1 || (*steps)[0] != +1 || d.volFollowed {
		t.Errorf("followed asked %v, this device stepped %v, want one each", *asked, *steps)
	}

	d2, steps2 := volumeSwipeDisplay(t)
	asked2 := followSteps(t, 0.5, true)
	d2.gesture(touch.Gesture{Kind: touch.SwipeUp, X: 480, Y: 240})
	if len(*asked2) != 0 || len(*steps2) != 1 {
		t.Errorf("on the clock: followed asked %v, this device stepped %v", *asked2, *steps2)
	}
	d2.followedVolumeHeard(0.5)
	if d2.volFollowed || !d2.volAt.IsZero() {
		t.Error("a followed level was shown over the clock")
	}
}

// The followed player's level moving in Home Assistant, or in its own app, is shown on the page as it
// moves, and the bar is drawn from the percentage (#825).
func TestTheFollowedLevelIsShownAsItMoves(t *testing.T) {
	d, _ := volumeSwipeDisplay(t)
	d.showingPlaying = true
	d.followedVolumeHeard(0.25)
	if !d.volFollowed || d.volume != 25 {
		t.Fatalf("shown %d (followed %v), want the followed 25", d.volume, d.volFollowed)
	}
	d.followedVolumeHeard(0.8)
	if d.volume != 80 {
		t.Errorf("shown %d, want 80", d.volume)
	}

	r := testRenderer()
	r.volumeBar(scene{volume: 50, showVolume: true, volumeOf: followedVolumeOf(true)})
	full := r.w - 2*r.margin
	y := r.h - r.s(volumeBarH) + r.s(56) + 1
	half := r.margin + full/2
	if got := r.dst.At(half-3, y); got != r.dst.At(r.margin+1, y) {
		t.Errorf("the bar is not filled to half for 50 of 100: %v", got)
	}
	if r.dst.At(half+3, y) == r.dst.At(r.margin+1, y) {
		t.Error("the bar is filled past half for 50 of 100")
	}
}
