//go:build !dot && !panel

package camera

import (
	"errors"
	"testing"
	"time"
)

// closes is a sensor that takes a moment to put away, and says when it has.
func closes(t *testing.T, takes time.Duration) (*Camera, chan struct{}) {
	t.Helper()
	away := make(chan struct{})
	return offDevice(t, func(stop, stopped chan struct{}) {
		defer close(stopped)
		<-stop
		time.Sleep(takes)
		close(away)
	}), away
}

func isAway(away chan struct{}) bool {
	select {
	case <-away:
		return true
	default:
		return false
	}
}

// The daemon stops with the sensor lingering, still held, or already on its way out: Close comes back with
// the hardware put away, and nothing starts it again.
func TestCloseWaitsForTheSensor(t *testing.T) {
	for name, before := range map[string]func(c *Camera, release func()){
		"lingering": func(_ *Camera, release func()) { release() },
		"held":      func(*Camera, func()) {},
		"stopping": func(c *Camera, release func()) {
			release()
			go c.idleStop()
			for { // until idleStop has asked the sensor to stop
				c.mu.Lock()
				asked := c.stopping != nil
				c.mu.Unlock()
				if asked {
					return
				}
				time.Sleep(time.Millisecond)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, away := closes(t, 50*time.Millisecond)
			release, err := c.Acquire()
			if err != nil {
				t.Fatal(err)
			}
			before(c, release)
			c.Close(10 * time.Second)
			if !isAway(away) {
				t.Error("Close came back with the sensor still open")
			}
			release() // a user that lets go late
			if _, err := c.Acquire(); !errors.Is(err, errClosed) {
				t.Errorf("starting it again gave %v, want errClosed", err)
			}
			c.Close(10 * time.Second) // a second one has nothing to do
		})
	}
}

// A sensor stuck in its driver does not keep the daemon from exiting.
func TestCloseGivesUpOnAStuckSensor(t *testing.T) {
	let := make(chan struct{})
	c := offDevice(t, func(_, stopped chan struct{}) {
		<-let
		close(stopped)
	})
	defer close(let)
	release, err := c.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer release() // the count of live users outlives the test
	began := time.Now()
	c.Close(50 * time.Millisecond)
	if took := time.Since(began); took < 50*time.Millisecond || took > 5*time.Second {
		t.Errorf("came back after %v, want about 50ms", took)
	}
}

// A camera nobody used is not waited for.
func TestCloseWithNothingRunning(t *testing.T) {
	c, _ := closes(t, 0)
	began := time.Now()
	c.Close(10 * time.Second)
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("waited %v for a sensor that never ran", took)
	}
}
