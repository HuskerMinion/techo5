//go:build laser

package speaker

import (
	"encoding/binary"
	"math"
)

// The Echo 4th gen (laser) carries three drivers on two TAS5805M amplifiers across a four-channel
// eTDM2 frame (the device tree forces etdm2-out to 4 ch / 96 kHz / 32-bit, two codecs
// tas5805m_1/tas5805m_2): amplifier A (interconnect O04/O05) drives the two tweeters, amplifier B
// (O06/O07) the woofer. Measured by the microphone array (2026-12-20): amp B is +13 dB at 40-150 Hz
// and rolls off above ~500 Hz; the drivers cross near 350 Hz.
//
// The speaker engine mixes in stereo (Channels). Rather than thread a channel count through the whole
// pipeline, laser opens the DLM multichannel front end at hwOutChannels and expandOutput turns each
// stereo period into the four-channel frame the hardware wants, right before it is written: a
// Linkwitz-Riley crossover sends the high-passed left and right to the tweeters (ch0/ch1 -> O04/O05)
// and the low-passed mono sum to the woofer (ch2/ch3 -> O06/O07). The brownie-derived path drove only
// amp A on DL2, so the woofer was never fed; this is what makes the sub play.
const hwOutChannels = 4

// crossoverHz is where the woofer hands over to the tweeters, near where the two drivers' measured
// responses cross.
const crossoverHz = 350.0

// biquad is one second-order section, transposed direct form II.
type biquad struct{ b0, b1, b2, a1, a2, z1, z2 float64 }

func (q *biquad) reset() { q.z1, q.z2 = 0, 0 }

func (q *biquad) step(x float64) float64 {
	y := q.b0*x + q.z1
	q.z1 = q.b1*x - q.a1*y + q.z2
	q.z2 = q.b2*x - q.a2*y
	return y
}

// butterLow/butterHigh are a 2nd-order Butterworth (Q = 1/sqrt2) via the bilinear transform; two of
// them cascaded make the 4th-order Linkwitz-Riley the crossover uses (their sum is flat at crossoverHz).
func butterLow(fc, fs float64) biquad {
	k := math.Tan(math.Pi * fc / fs)
	n := 1 / (1 + math.Sqrt2*k + k*k)
	return biquad{b0: k * k * n, b1: 2 * k * k * n, b2: k * k * n, a1: 2 * (k*k - 1) * n, a2: (1 - math.Sqrt2*k + k*k) * n}
}

func butterHigh(fc, fs float64) biquad {
	k := math.Tan(math.Pi * fc / fs)
	n := 1 / (1 + math.Sqrt2*k + k*k)
	return biquad{b0: n, b1: -2 * n, b2: n, a1: 2 * (k*k - 1) * n, a2: (1 - math.Sqrt2*k + k*k) * n}
}

// xover holds the crossover's per-channel filter state and the reusable output buffer. The Player runs
// one playback goroutine, so a single package-level instance is enough; resetOutput clears it on every
// (re)open so a new stream does not start with the last one's filter history.
var xover struct {
	fs       float64
	woof     [2]biquad // LPF cascade -> woofer (mono)
	hpL, hpR [2]biquad // HPF cascades -> tweeters
	out      []byte
}

// resetOutput clears the crossover's filter state; called when the playback stream (re)opens.
func resetOutput() {
	for i := range xover.woof {
		xover.woof[i].reset()
		xover.hpL[i].reset()
		xover.hpR[i].reset()
	}
}

func putS16(b []byte, v float64) {
	if v > 32767 {
		v = 32767
	} else if v < -32768 {
		v = -32768
	}
	binary.LittleEndian.PutUint16(b, uint16(int16(math.Round(v))))
}

// expandOutput turns an interleaved S16 stereo period into the four-channel S16 frame the laser card
// wants, applying the crossover. rate is the card's own rate; the coefficients are recomputed if it
// changes (it does not, in practice).
func expandOutput(in []byte, rate int) []byte {
	fs := float64(rate)
	if xover.fs != fs {
		lp, hp := butterLow(crossoverHz, fs), butterHigh(crossoverHz, fs)
		xover.woof = [2]biquad{lp, lp}
		xover.hpL = [2]biquad{hp, hp}
		xover.hpR = [2]biquad{hp, hp}
		xover.fs = fs
	}
	const inFrame = 2 * Channels // S16 stereo: 4 bytes a frame
	frames := len(in) / inFrame
	need := frames * 2 * hwOutChannels
	if cap(xover.out) < need {
		xover.out = make([]byte, need)
	}
	xover.out = xover.out[:need]
	for f := 0; f < frames; f++ {
		l := float64(int16(binary.LittleEndian.Uint16(in[f*inFrame:])))
		r := float64(int16(binary.LittleEndian.Uint16(in[f*inFrame+2:])))
		tl := xover.hpL[1].step(xover.hpL[0].step(l))
		tr := xover.hpR[1].step(xover.hpR[0].step(r))
		w := xover.woof[1].step(xover.woof[0].step((l + r) * 0.5))
		o := f * 2 * hwOutChannels
		putS16(xover.out[o:], tl)   // ch0 -> O04 tweeter L
		putS16(xover.out[o+2:], tr) // ch1 -> O05 tweeter R
		putS16(xover.out[o+4:], w)  // ch2 -> O06 woofer
		putS16(xover.out[o+6:], w)  // ch3 -> O07 woofer
	}
	return xover.out
}
