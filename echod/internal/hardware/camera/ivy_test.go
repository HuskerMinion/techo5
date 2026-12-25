//go:build !dot && !spot && !panel

package camera

import (
	"errors"
	"testing"
)

// A camera nothing is set up for is not started, even with its nodes there and the microphones live.
func TestACameraNotSetUpIsNeverStarted(t *testing.T) {
	started := make(chan struct{}, 2)
	c := offDevice(t, func(stop, stopped chan struct{}) {
		started <- struct{}{}
		<-stop
		close(stopped)
	})
	notSetUp = true
	t.Cleanup(func() { notSetUp = false })
	for _, acquire := range []func() (func(), error){c.Acquire, c.AcquireSlow} {
		if _, err := acquire(); !errors.Is(err, errNotSetUp) {
			t.Errorf("got %v, want errNotSetUp", err)
		}
	}
	if c.running || len(started) != 0 {
		t.Error("the sensor was started")
	}
}
