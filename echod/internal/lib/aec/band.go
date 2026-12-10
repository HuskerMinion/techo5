package aec

// BandCheck tells broadband sound (speech, music, noise) from narrowband (a chime's tones) on a
// reference signal, with the same long-lag predictor the canceller's own convergence latch uses: a
// tone is predictable 4-16 samples ahead, speech and noise are not. A filter that cancels a chime well
// has learned the chime's few frequencies, not the room, so an echo-return figure measured on one says
// nothing about the next far-end voice.
type BandCheck struct {
	hist   [17]float64 // the last 17 samples, newest at at-1
	at     int
	n      int
	w      [4]float64
	pPredE float64
	pX     float64
	run    int // frames in a row that were broadband by their end
}

// bandFrames is how many frames in a row must be broadband before Frame says so: the predictor needs
// a few milliseconds to lock onto a tone, and until then a chime's onset reads as broadband.
const bandFrames = 5

// Frame takes the next block of the reference and says whether it has been broadband for the last
// bandFrames blocks (100 ms of 20 ms blocks). Silence is not broadband.
func (b *BandCheck) Frame(ref []int16) bool {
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
		lag := func(k int) float64 { return b.hist[(b.at-1-k+2*len(b.hist))%len(b.hist)] }
		p0, p1, p2, p3 := lag(4), lag(8), lag(12), lag(16)
		pe := x - (b.w[0]*p0 + b.w[1]*p1 + b.w[2]*p2 + b.w[3]*p3)
		b.pPredE += dtdAlpha * (pe*pe - b.pPredE)
		if b.pPredE < dtdFlush {
			b.pPredE = 0
		}
		if p4 := p0*p0 + p1*p1 + p2*p2 + p3*p3; p4 > dtdEps {
			g := 0.25 * pe / (p4 + 1e-6)
			b.w[0] += g * p0
			b.w[1] += g * p1
			b.w[2] += g * p2
			b.w[3] += g * p3
		}
	}
	if b.pX > 0 && b.pPredE >= dtdBroadbandRatio*b.pX {
		b.run++
	} else {
		b.run = 0
	}
	return b.run >= bandFrames
}
