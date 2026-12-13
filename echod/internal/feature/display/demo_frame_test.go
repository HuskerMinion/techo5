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
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(50 * time.Millisecond)
		d.frameDone.Store(5) // the frame under way finishes: it read the details before Demo
	}()
	if d.Demo(time.Minute, 200*time.Millisecond) {
		t.Fatal("Demo took the frame already under way as drawn with the placeholders")
	}
	<-done

	// A frame begun after Demo, drawn: the loop's own counting, started once Demo has read the count.
	d.frameStarts.Store(6)
	d.frameDone.Store(6)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-d.poke: // Demo wakes the loop
				n := d.frameStarts.Add(1)
				d.frameDone.Store(n)
			}
		}
	}()
	if !d.Demo(time.Minute, 2*time.Second) {
		t.Fatal("Demo did not see a frame begun after it")
	}
}
