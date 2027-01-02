package sendspin

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// jumps is the largest jump between frames of what the speaker is given, period after period, from frame
// from on.
func jumps(o *out, from uint64, periods int, each func(i int)) (most int) {
	last := 0
	for i := range periods {
		if each != nil {
			each(i)
		}
		b := rendered(o, from+uint64(i*256), 256)
		for f := 0; f < len(b); f += speaker.Channels {
			most = max(most, int(b[f])-last, last-int(b[f]))
			last = int(b[f])
		}
	}
	return most
}

// Every way a room's music is cut comes without a click: joined in the middle of a song, stood down and
// back, run dry, flushed, and moved against the house's clock.
func TestNoCutIsAClick(t *testing.T) {
	const loud, gentle = 20000, 20000 * 4 / (speaker.Rate / 100)
	for name, c := range map[string]struct {
		frames int
		each   func(o *out, i int)
	}{
		"joins mid-song": {256 * 30, nil},
		"runs dry":       {256*5 + 100, nil},
		"stood down and back": {256 * 30, func(o *out, i int) {
			switch i {
			case 5:
				o.Suspend()
			case 10:
				o.mu.Lock() // Resume, with no speaker to go back to
				o.held = false
				o.mu.Unlock()
			}
		}},
		"flushed": {256 * 30, func(o *out, i int) {
			if i == 5 {
				o.flush()
			}
		}},
		"put later": {256 * 30, func(o *out, i int) {
			if i == 5 {
				o.setDelay(50)
			}
		}},
		"put later by whole periods": {256 * 30, func(o *out, i int) {
			if i == 5 {
				o.setDelay(16) // 768 frames
			}
		}},
		"put later twice": {256 * 30, func(o *out, i int) {
			if i == 5 || i == 7 {
				o.setDelay(i * 10)
			}
		}},
		"put later, then half back": {256 * 30, func(o *out, i int) {
			if i == 5 {
				o.setDelay(50)
			}
			if i == 7 {
				o.setDelay(25)
			}
		}},
		"put later, then back past the silence": {256 * 30, func(o *out, i int) {
			if i == 5 {
				o.setDelay(50)
			}
			if i == 7 {
				o.setDelay(0)
			}
		}},
		"corrected while it is silent": {256 * 30, func(o *out, i int) {
			switch i {
			case 5:
				o.setDelay(50)
			case 6, 7:
				o.now = func() int64 { return microsFor(int64(i*256) - tailFrames) } // in step: only drift acts
				o.drift = 2 * driftBand
			case 8, 9, 10:
				o.now = func() int64 { return microsFor(int64(i*256) - tailFrames) }
				o.drift = -2 * driftBand
			default:
				o.now = nil
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			o := anchored(t)
			o.joint = new(speaker.Joint)
			o.write(microsFor(0), tone(c.frames, loud))
			got := jumps(o, 1000, 20, func(i int) {
				if c.each != nil {
					c.each(o, i)
				}
			})
			if got > gentle {
				t.Errorf("a jump of %d, want %d at most", got, gentle)
			}
			if got == 0 {
				t.Error("nothing played")
			}
		})
	}
}

// The same where the room is moved by the drift correction, both ways.
func TestASnapIsNoClick(t *testing.T) {
	const loud, gentle = 20000, 20000 * 4 / (speaker.Rate / 100)
	for name, off := range map[string]int64{"later": -2400, "earlier": 2400} {
		o := listening(t)
		o.joint = new(speaker.Joint)
		o.write(microsFor(0), tone(int(tailFrames)+4*speaker.Rate, loud))
		now := int64(0) // frames since the anchor was heard
		o.now = func() int64 { return microsFor(now + off) }
		last, most, left := 0, 0, false
		for i := range 200 {
			now = int64(i * 256)
			b := rendered(o, heard+uint64(now), 256)
			for f := 0; f < len(b); f += speaker.Channels {
				v := int(b[f])
				most, last = max(most, v-last, last-v), v
			}
			left = left || (o.corrected < -snapBand || o.corrected > snapBand)
		}
		if !left {
			t.Errorf("%s: not snapped, corrected %d", name, o.corrected)
		}
		if most > gentle || most == 0 {
			t.Errorf("%s: the largest jump is %d, want %d at most", name, most, gentle)
		}
	}
}

// Silence put in front that ends on, just before or just after the edge of a period, or before the next one
// is asked for, with each correction made in the period after: none of them is a click.
func TestNoCutAtAPeriodsEdgeIsAClick(t *testing.T) {
	const loud, gentle = 20000, 20000 * 4 / (speaker.Rate / 100)
	for _, silence := range []uint64{1, 96, 255, 256, 257, 511, 512, 513, 768, 769} {
		for name, drift := range map[string]float64{
			"none": 0, "repeat": 2 * driftBand, "skip": -2 * driftBand,
			"snap later": 2 * snapBand, "snap earlier": -2 * snapBand,
		} {
			for at := 5; at < 10; at++ { // the period the correction is made in
				o := anchored(t)
				o.joint = new(speaker.Joint)
				o.write(microsFor(0), tone(256*40, loud))
				got := jumps(o, 1000, 20, func(i int) {
					o.now = nil
					if i == 5 {
						// As setDelay does it, for lengths that are not whole milliseconds.
						o.mu.Lock()
						o.cut()
						o.again = o.base + silence
						o.pcm.silence(int(silence) * speaker.Channels)
						o.mu.Unlock()
					}
					if i == at && drift != 0 {
						o.now = func() int64 { return microsFor(int64(i*256) - tailFrames) }
						o.drift = drift
					}
				})
				if got > gentle {
					t.Errorf("%d frames of silence, %s in period %d: a jump of %d", silence, name, at, got)
				}
			}
		}
	}
}
