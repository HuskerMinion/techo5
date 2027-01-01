package aec

// BandCheck tells broadband sound (speech, music, noise) from narrowband (a chime's tones) on a
// reference signal, with a long-lag predictor like the one the canceller's own convergence latch uses:
// a tone is predictable 4-32 samples ahead, speech and noise are not. A filter that cancels a chime
// well has learned the chime's few frequencies, not the room, so an echo-return figure measured on one
// says nothing about the next far-end voice.
//
// A frame counts as broadband only when all of these hold (see the constants for the figures):
//   - the predictor leaves at least bandRatio of the frame's power, which it does not for a chime;
//   - the frame is within bandGate of the loudest recent frame, so the hiss between a chime's notes,
//     which no predictor can predict, is not taken for a voice;
//   - the share the predictor leaves has moved by bandSpread or more in the last bandWindow frames, or
//     did within bandHold frames, or is over dtdBroadbandRatio, the filter's own bar: speech's moves
//     with every syllable, while a steady chord with some hiss under it leaves the same small share
//     frame after frame, and under that bar;
//   - and all of that for bandFrames frames in a row.
type BandCheck struct {
	hist   [4*bandTaps + 1]float64 // the last samples, newest at at-1
	at     int
	n      int
	w      [bandTaps]float64
	pPredE float64
	pX     float64
	peak   float64             // the loudest frame's power lately, falling bandDecay a frame
	shares [bandWindow]float64 // the predictor's share on the last frames of the run
	run    int                 // frames in a row that were broadband by their end
	moved  int                 // frames left that the share counts as having moved
}

const (
	// bandTaps is the predictor's length: taps at lags 4, 8 ... 32, enough to cancel four tones, so a
	// three-tone chord is predicted as well as a two-tone chime (with four taps, two tones).
	bandTaps = 8

	// bandFrames is how many frames in a row must be broadband before Frame says so: the predictor
	// needs a few milliseconds to lock onto a tone, and until then a chime's onset reads as broadband.
	bandFrames = 5

	// bandRatio is the least share of the reference's power the predictor may leave for a frame to
	// count as broadband: about -30 dB. The filter's own double-talk latch uses dtdBroadbandRatio (8%),
	// which a call's far end hardly ever reaches: what plays in a call is a voice picked up across a
	// room at the other end, its energy low and narrow, and on the reference of an Echo Dot 2 in a call
	// (#948) it left 0.2 to 0.4% at the median, so no frame of a call ever counted and the near-voice
	// check stayed on its unconverged bar for every call on every board. That bar alone lets a
	// three-tone chord (64% of its frames) and two tones with hiss at -35 dB (97%) through, so the
	// frame must also pass the gate and the movement test below.
	bandRatio = 0.001

	// bandGate is how far under the recent peak (as a share of power, 25 dB) a frame may be: under it
	// the frame is the quiet between sounds, where a chime's hiss alone is as unpredictable as a voice.
	// bandDecay is how much of the peak is kept from one frame to the next, so it falls 1 dB a frame
	// and 25 dB takes half a second: the pause between a chime's notes is shorter than that.
	bandGate  = 0.00316
	bandDecay = 0.8

	// bandWindow is the frames the share is compared over, bandSpread how far the largest must be over
	// the least (6 times, 8 dB) to count as moved, and bandHold how many frames a movement keeps
	// counting for, since a vowel holds the share still for a while between syllables. Recorded speech
	// and a call's far end move it by 10 times and more within a few frames; the ring tones and chords
	// a hissy loopback leaves it within 3 times.
	bandWindow = 10
	bandSpread = 6.0
	bandHold   = 15
)

// Frame takes the next block of the reference and says whether it has been broadband for the last
// bandFrames blocks (100 ms of 20 ms blocks). Silence is not broadband.
func (b *BandCheck) Frame(ref []int16) bool {
	var p [bandTaps]float64
	for _, v := range ref {
		x := float64(v) / 32768
		b.hist[b.at] = x
		b.at = (b.at + 1) % len(b.hist)
		if b.n < len(b.hist) {
			b.n++
		}
		b.pX += dtdAlpha * (x*x - b.pX)
		if b.pX < dtdFlush {
			b.pX = 0
		}
		if b.n < len(b.hist) {
			continue
		}
		var pred, pw float64
		for k := range p {
			p[k] = b.hist[(b.at-1-4*(k+1)+2*len(b.hist))%len(b.hist)]
			pred += b.w[k] * p[k]
			pw += p[k] * p[k]
		}
		pe := x - pred
		b.pPredE += dtdAlpha * (pe*pe - b.pPredE)
		if b.pPredE < dtdFlush {
			b.pPredE = 0
		}
		if pw > dtdEps {
			g := 0.25 * pe / (pw + 1e-6)
			for k := range b.w {
				b.w[k] += g * p[k]
			}
		}
	}
	b.peak = max(b.pX, b.peak*bandDecay)
	if b.moved > 0 {
		b.moved--
	}
	if b.pX == 0 || b.pPredE < bandRatio*b.pX || b.pX < bandGate*b.peak {
		b.run, b.moved = 0, 0
		return false
	}
	b.shares[b.run%bandWindow] = b.pPredE / b.pX
	if b.pPredE >= dtdBroadbandRatio*b.pX {
		b.moved = bandHold // as broadband as the filter's own latch asks: steady noise is
	}
	b.run++
	if b.run >= bandFrames {
		lo, hi := b.shares[0], b.shares[0]
		for _, s := range b.shares[:min(b.run, bandWindow)] {
			lo, hi = min(lo, s), max(hi, s)
		}
		if hi >= bandSpread*lo {
			b.moved = bandHold
		}
	}
	return b.run >= bandFrames && b.moved > 0
}
