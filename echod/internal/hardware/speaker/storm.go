package speaker

import (
	"errors"
	"time"
)

// errStorm is send giving up on a stream that only underruns: Run opens the stream again and sends the
// period once more.
var errStorm = errors.New("speaker: nothing but underruns")

// stormReset is whether a storm of underruns gets the stream closed and opened again, from what the player
// holds open beside it (DRAMHold). Only a Show on Amazon's 4.9 kernel holds that and has no AmpSwitch, and only
// there has a storm been seen (#142, #1240, #1283): not on 6.18, whose driver is another, nor on the boards of
// other makers, one of which must not have its stream stopped under a playing amplifier (ivy). The Spot has the
// same driver, but no report of a storm, and its amplifier would be on while the stream is closed.
//
// Preparing the stream again after an underrun, which is all Write does, leaves that driver as it is: prepare
// does nothing once it has run, and the hardware keeps its place in the ring. Its interrupt handler also takes
// "the hardware is where I left it" for a whole ring played, so an interrupt that comes before the hardware has
// moved turns a full ring into an empty one, and the next look at the position is an underrun again. Opening the
// stream again writes the ring's address to the hardware and starts the count from there.
func stormReset(held bool) bool { return held && AmpSwitch == "" }

const (
	// stormCount underruns within stormWithin are a storm. One runs at about 14 a second; the worst seen from
	// a busy processor is about one a second (priority.go).
	stormCount  = 40
	stormWithin = 5 * time.Second
	// stormWait is the least time between two resets, doubled each time up to stormWaitMost: a stream that
	// a reset does not help is not opened again and again. stormCalm without a storm starts it over.
	stormWait     = 5 * time.Second
	stormWaitMost = time.Minute
	stormCalm     = 10 * time.Minute
)

// storm tells a run of underruns that will not end by itself. Only the write loop uses it.
type storm struct {
	since time.Time // the first underrun being counted
	count int
	reset time.Time     // the last reset asked for
	wait  time.Duration // how long after it the next may come
}

// underrun counts one at now, and is whether the stream should be opened again for it.
func (s *storm) underrun(now time.Time) bool {
	if s.count == 0 || now.Sub(s.since) > stormWithin {
		s.since, s.count = now, 0
	}
	s.count++
	if s.count < stormCount {
		return false
	}
	switch {
	case s.reset.IsZero() || now.Sub(s.reset) > stormCalm:
		s.wait = stormWait
	case now.Sub(s.reset) < s.wait:
		return false
	default:
		s.wait = min(2*s.wait, stormWaitMost)
	}
	s.reset, s.count = now, 0
	return true
}
