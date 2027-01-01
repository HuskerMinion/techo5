//go:build !spot && !panel && (!dot || donut || cannoli || lidar || octave)

package privacy

import (
	"errors"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/input"
)

// latchPoll is how often a latch without its switch is read.
const latchPoll = 200 * time.Millisecond

// errStopped ends a poll of the latch.
var errStopped = errors.New("privacy: the mute latch watch was stopped")

// pollLatch reads the latch every so often and hands on each move as the switch's event would come,
// so what follows the switch takes it the same way. A read that fails is tried again at the next look.
func pollLatch(read func() (bool, error), stopped func() bool, every time.Duration) func() (input.Event, error) {
	last, err := read()
	known := err == nil
	return func() (input.Event, error) {
		for !stopped() {
			time.Sleep(every)
			now, err := read()
			if err != nil {
				continue
			}
			if known && now == last {
				continue
			}
			was := known
			last, known = now, true
			if !was {
				continue // the first reading after failures is a position, not a move
			}
			var v int32
			if now {
				v = 1
			}
			return input.Event{Type: input.EvSw, Code: swMuteDevice, Value: v}, nil
		}
		return input.Event{}, errStopped
	}
}
