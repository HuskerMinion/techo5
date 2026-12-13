//go:build !dot

package display

import "time"

// demoDrawn waits up to wait for a frame begun after the placeholders went in to have been drawn, and
// reports whether one was: a frame already under way when they did read the owner's details first.
func (d *Display) demoDrawn(wait time.Duration) bool {
	after := d.frameStarts.Load()
	until := time.Now().Add(wait)
	for d.frameDone.Load() <= after {
		if time.Now().After(until) {
			return false
		}
		d.wake()
		time.Sleep(20 * time.Millisecond)
	}
	return true
}
