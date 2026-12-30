//go:build (!dot && !spot && !panel) || (dot && !donut && !cannoli && !lidar)

package mic

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
	"github.com/HuskerMinion/techo5/echod/internal/lib/echoref"
)

// The software reference in place of a capture's loopback channels, for the boards whose own loopback
// cannot be canceled against: why, for each, is with its withSoftRef (softref_cronos.go, softref_radar.go).

// delayedCapture is a capture that can say how long ago its newest frame was recorded, and how it is
// open: the External ASP's native path (native.go) reads the device's format from Config, and gets
// the software reference in channels 2 and 3, where it expects the card's loopback, as everything else
// does.
type delayedCapture interface {
	capture
	Delay() (int, error)
	Config() alsa.Config
}

// softRefCapture is a capture with the loopback channels replaced by the software reference.
type softRefCapture struct {
	delayedCapture
	clock echoref.Clock
	got   uint64 // frames read since the capture opened
	l, r  []float32
}

// Read reads the capture and writes the reference over its loopback channels: what the speaker was
// heard playing over the stretch the read covers. A read the capture's delay cannot be had for carries
// silence there, as nothing playing does.
func (c *softRefCapture) Read(buf []byte) (int, error) {
	n, err := c.delayedCapture.Read(buf)
	if err != nil {
		// An overrun starts the capture over; the next reading places it again, and the reference
		// with it, not carrying on from before the frames that were lost.
		c.clock.Reset()
		echoref.Rejoin()
	}
	frameBytes := Channels * Bits / 8
	frames := n / frameBytes
	if frames <= 0 {
		return n, err
	}
	if len(c.l) < frames {
		c.l, c.r = make([]float32, frames), make([]float32, frames)
	}
	l, r := c.l[:frames], c.r[:frames]
	ok := false
	if d, derr := c.Delay(); derr == nil && d >= 0 {
		// The last frame read was recorded d frames ago.
		last := time.Now().Add(-time.Duration(d) * time.Second / Rate)
		c.clock.Mark(c.got+uint64(frames)-1, last)
		ok = echoref.Fill(l, r, c.clock.At(c.got))
	} else {
		// No delay to place this read by (the device is in a state that has none, as after an xrun
		// before the restart is noticed): the next read that has one is placed afresh, as after an
		// overrun, rather than followed on from a placing this gap has made stale.
		echoref.Rejoin()
	}
	if !ok {
		clear(l)
		clear(r)
	}
	for f := range frames {
		o := f*frameBytes + 3*RefFirst
		putS24(buf[o:], l[f])
		putS24(buf[o+3:], r[f])
	}
	c.got += uint64(frames)
	return n, err
}
