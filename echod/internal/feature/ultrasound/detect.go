package ultrasound

import "time"

// hold is how long after the last movement Motion stays on: people stop moving now and then, and a
// sensor that flickers off between steps is no use to an automation.
const hold = 30 * time.Second

// minCarrier is how far over the noise the tone has to be heard, in dB per bin, for the room to be
// measured at all: under it the speaker is not playing it (stopped, the output elsewhere) or the
// microphones do not hear it, and the motion band says nothing either way.
const minCarrier = 25.0

// onBlocks of the last ofBlocks have to see movement for it to count: Fire OS's "Major Movement State
// Ctr 0 to 1", a count of frames. A hop is 64 ms, so that is about 200 ms of movement in 256.
const (
	onBlocks = 3
	ofBlocks = 4
)

// thresholdFor is the motion band's excess over the noise that counts as movement, in dB, for a
// sensitivity of 1 to 100: 10 dB at 1, 6 at 50, 3 at 100, on at least two microphones (agree). A still
// room reads 0 to 2 (each microphone's a ratio of two averages of a hundred bins; dsp_test.go), and
// somebody walking a couple of meters off tens of dB.
func thresholdFor(sensitivity int) float64 {
	s := float64(min(max(sensitivity, 1), 100))
	if s <= 50 {
		return 10 - 4*(s-1)/49
	}
	return 6 - 3*(s-50)/50
}

// agree is how many microphones have to see movement in the same block for the block to count, of n
// that were read: two wherever there are two. Somebody moving changes the path to every microphone at
// once, and a still person moving their hands reads 4 to 6 dB on all three of an Echo Dot 5th gen's;
// what one microphone sees alone is that microphone. Raw captures from an Echo Dot 5th gen in an empty
// kitchen had clicks of 64 to 256 ms at 6 to 10 dB on one microphone with the other two at 0, in
// almost every 30 s, the same either side of the tone (no Doppler), and with the most of the three
// taken they were what kept Motion on all night at sensitivity 50 and set it about every three
// minutes even at 1 (#1077). In the reporter's replay of those captures, asking for two dropped every
// one of them and still caught a person walking in as fast as before.
func agree(n int) int {
	return min(n, 2)
}

// moved is whether a reading heard movement over threshold: on agree of its microphones where it has
// each one's (the listener's), on its own motion where it has not.
func moved(r reading, threshold float64) bool {
	if len(r.mics) == 0 {
		return r.motion > threshold
	}
	n := 0
	for _, m := range r.mics {
		if m > threshold {
			n++
		}
	}
	return n >= agree(len(r.mics))
}

// afterPlayback is how long readings are let go once the speaker has stopped playing anything but the
// tone: the card's buffer and the room's echo of the last of it, and the analyzer's still part (dcCo)
// following the tone back to its level alone.
const afterPlayback = 2500 * time.Millisecond

// playback is whether the room can be measured, against what the speaker plays. It cannot while the
// speaker plays anything but the tone: the speaker's own sound modulates the tone as it plays it (the
// amplifier and the cone carrying the music's bass, most likely), which puts sidebands either side of
// the tone at the music's low frequencies, in the motion band and not the noise band. Raw captures
// from an Echo Dot 5th gen with music playing in an empty room read a median of 26 dB on all three
// microphones, symmetric about the tone and peaking near 150 Hz, over every threshold and through the
// vote; an Echo Dot 4th gen and that Dot 5th gen alike held Motion on for as long as music played
// (techo5-dot#129, #1077). So readings taken then are let go, and Motion lets go of what it last saw
// after the hold, as with no readings at all.
type playback struct {
	until time.Time // readings count again from here
	on    bool      // the speaker was playing at the last reading
}

// measurable takes whether the speaker plays anything but the tone at now, and says whether a reading
// taken now says anything about the room.
func (g *playback) measurable(now time.Time, playing bool) bool {
	g.on = playing
	if playing {
		g.until = now.Add(afterPlayback)
		return false
	}
	return !now.Before(g.until)
}

// detector turns readings into Motion.
type detector struct {
	threshold float64
	recent    [ofBlocks]bool
	n         int
	last      time.Time // the last movement
	deaf      bool      // the last reading did not hear the tone
}

// take one reading at now, and say whether there is motion.
func (d *detector) take(r reading, now time.Time) bool {
	d.deaf = r.carrier < minCarrier
	d.recent[d.n%ofBlocks] = !d.deaf && moved(r, d.threshold)
	d.n++
	count := 0
	for _, m := range d.recent {
		if m {
			count++
		}
	}
	if count >= onBlocks {
		d.last = now
	}
	return d.motion(now)
}

// motion is whether movement was seen within hold of now.
func (d *detector) motion(now time.Time) bool {
	return !d.last.IsZero() && now.Sub(d.last) < hold
}

// forget lets go of the blocks in the window, keeping the last movement and its hold: for readings
// that are not taken (playback), so blocks either side of them are not counted together.
//
//lint:ignore U1000 used by the Dot 5th gen's listener (ultrasound_cannoli.go), not on other builds
func (d *detector) forget() {
	d.recent, d.n = [ofBlocks]bool{}, 0
}

// reset forgets what was seen, for a new tone or after the microphones were cut.
//
//lint:ignore U1000 used by the Dot 5th gen's listener (ultrasound_cannoli.go), not on other builds
func (d *detector) reset() {
	d.recent, d.n, d.last = [ofBlocks]bool{}, 0, time.Time{}
}
