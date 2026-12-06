//go:build panel

package screen

import (
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen"
)

// With no app connected, Wants asks for a frame to dial with, but not again for wantRedial after a
// Present found no app: each dial holds panelscreen's lock for up to DialWait.
func TestWantsDialsNoMoreThanEveryFewSeconds(t *testing.T) {
	defer func(w time.Duration) { panelscreen.DialWait = w }(panelscreen.DialWait)
	panelscreen.DialWait = 0
	if panelscreen.Current() != nil {
		t.Skip("an app is connected")
	}
	d := &Device{canvas: image.NewRGBA(image.Rect(0, 0, 4, 4))}
	if !d.Wants() {
		t.Fatal("no app and never dialed: Wants is false")
	}
	if err := d.Present(); err == nil {
		t.Fatal("Present with no app did not fail")
	}
	if d.Wants() {
		t.Fatal("Wants asks for a frame again straight after a dial that found no app")
	}
	d.dialFailed.Store(time.Now().Add(-wantRedial).UnixNano())
	if !d.Wants() {
		t.Fatalf("Wants does not ask again %v after the failed dial", wantRedial)
	}
}
