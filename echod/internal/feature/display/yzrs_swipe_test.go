//go:build !dot && !spot

package display

import (
	"testing"

	feature "github.com/HuskerMinion/techo5/echod/internal/feature/yzrs"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
	core "github.com/HuskerMinion/techo5/echod/internal/yzrs"
)

// Phase 3A: only a vertical swipe that starts on the timeline below the top band
// is YZRS's; the sheet, the deck and the volume stay upstream's.
func TestYZRSSwipeTakesOnlyTheTimeline(t *testing.T) {
	d := &Display{poke: make(chan struct{}, 1)}
	feature.Get().Select(core.ModeClock)
	for _, tc := range []struct {
		g    touch.Gesture
		want bool
	}{
		{touch.Gesture{Kind: touch.SwipeDown, X: 700, Y: 100}, false}, // top band: the sheet
		{touch.Gesture{Kind: touch.SwipeUp, X: 300, Y: 300}, false},   // the clock: the volume
		{touch.Gesture{Kind: touch.SwipeUp, X: 700, Y: 460}, false},   // the buttons and the bottom edge
		{touch.Gesture{Kind: touch.SwipeUp, X: 700, Y: 300}, true},    // the rail
		{touch.Gesture{Kind: touch.SwipeDown, X: 700, Y: 300}, true},
	} {
		if got := d.yzrsSwipe(tc.g); got != tc.want {
			t.Fatalf("%v: %v, want %v", tc.g, got, tc.want)
		}
	}
}
