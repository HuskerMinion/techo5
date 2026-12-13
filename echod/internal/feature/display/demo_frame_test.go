//go:build !dot

package display

import (
	"testing"
	"time"
)

// Demo answers only once a frame begun after the placeholders went in has been drawn: not with a frame
// already under way, and not at all (false) when none is drawn in time.
func TestDemoWaitsForAFreshFrame(t *testing.T) {
	d := &Display{poke: make(chan struct{}, 1)}
	d.frameStarts.Store(5) // frame 5 under way when Demo starts
	d.frameDone.Store(4)
	go func() {
		time.Sleep(50 * time.Millisecond)
		d.frameDone.Store(5) // the frame under way finishes: it read the details before Demo
	}()
	if d.Demo(time.Minute, 200*time.Millisecond) {
		t.Fatal("Demo took the frame already under way as drawn with the placeholders")
	}

	d.frameStarts.Store(6)
	go func() {
		time.Sleep(50 * time.Millisecond)
		d.frameStarts.Store(7)
		d.frameDone.Store(7) // a frame begun after Demo, drawn
	}()
	if !d.Demo(time.Minute, 2*time.Second) {
		t.Fatal("Demo did not see a frame begun after it")
	}
}
