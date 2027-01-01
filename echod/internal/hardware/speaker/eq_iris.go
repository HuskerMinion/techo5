//go:build dot && iris

package speaker

import (
	"encoding/binary"
	"math"
)

// irisBiquadCoeffs holds one second-order section in direct-form-II-transposed.
// Stored as standard Audio EQ Cookbook {b0, b1, b2, a1, a2}, normalized so a0=1.
type irisBiquadCoeffs struct {
	b0, b1, b2, a1, a2 float32
}

type irisBiquadState struct {
	z1, z2 float32
}

type irisEQ struct {
	sections []irisBiquadCoeffs
	stateL   []irisBiquadState
	stateR   []irisBiquadState
}

var irisEQFilter *irisEQ

func init() {
	irisEQFilter = newIrisEQ()
	softEQ = irisEQFilter.processS16
}

func newIrisEQ() *irisEQ {
	eq := &irisEQ{}
	for _, bq := range irisSWBiquads {
		eq.sections = append(eq.sections, bq)
	}
	eq.stateL = make([]irisBiquadState, len(eq.sections))
	eq.stateR = make([]irisBiquadState, len(eq.sections))
	return eq
}

// processS16 processes interleaved stereo S16_LE samples in-place.
func (eq *irisEQ) processS16(buf []byte) {
	n := len(buf) / 4 // 2 bytes per channel, 2 channels
	for i := 0; i < n; i++ {
		off := i * 4
		l := float32(int16(binary.LittleEndian.Uint16(buf[off:])))
		r := float32(int16(binary.LittleEndian.Uint16(buf[off+2:])))
		for s := range eq.sections {
			l = eq.biquad(&eq.stateL[s], &eq.sections[s], l)
			r = eq.biquad(&eq.stateR[s], &eq.sections[s], r)
		}
		binary.LittleEndian.PutUint16(buf[off:], uint16(clampS16(l)))
		binary.LittleEndian.PutUint16(buf[off+2:], uint16(clampS16(r)))
	}
}

func (eq *irisEQ) biquad(st *irisBiquadState, c *irisBiquadCoeffs, x float32) float32 {
	y := c.b0*x + st.z1
	st.z1 = c.b1*x - c.a1*y + st.z2
	st.z2 = c.b2*x - c.a2*y
	return y
}

func clampS16(v float32) int16 {
	if v > 32767 {
		return 32767
	}
	if v < -32768 {
		return -32768
	}
	return int16(v)
}

// peakingEQ returns biquad coefficients from the Audio EQ Cookbook.
func peakingEQ(fs, f0, dbGain, Q float64) irisBiquadCoeffs {
	A := math.Pow(10, dbGain/40)
	w0 := 2 * math.Pi * f0 / fs
	alpha := math.Sin(w0) / (2 * Q)
	b0 := 1 + alpha*A
	b1 := -2 * math.Cos(w0)
	b2 := 1 - alpha*A
	a0 := 1 + alpha/A
	a1 := -2 * math.Cos(w0)
	a2 := 1 - alpha/A
	return irisBiquadCoeffs{
		b0: float32(b0 / a0), b1: float32(b1 / a0), b2: float32(b2 / a0),
		a1: float32(a1 / a0), a2: float32(a2 / a0),
	}
}

func lowShelfEQ(fs, f0, dbGain, Q float64) irisBiquadCoeffs {
	A := math.Pow(10, dbGain/40)
	w0 := 2 * math.Pi * f0 / fs
	alpha := math.Sin(w0) / (2 * Q)
	b0 := A * ((A + 1) - (A-1)*math.Cos(w0) + 2*math.Sqrt(A)*alpha)
	b1 := 2 * A * ((A - 1) - (A+1)*math.Cos(w0))
	b2 := A * ((A + 1) - (A-1)*math.Cos(w0) - 2*math.Sqrt(A)*alpha)
	a0 := (A + 1) + (A-1)*math.Cos(w0) + 2*math.Sqrt(A)*alpha
	a1 := -2 * ((A - 1) + (A+1)*math.Cos(w0))
	a2 := (A + 1) + (A-1)*math.Cos(w0) - 2*math.Sqrt(A)*alpha
	return irisBiquadCoeffs{
		b0: float32(b0 / a0), b1: float32(b1 / a0), b2: float32(b2 / a0),
		a1: float32(a1 / a0), a2: float32(a2 / a0),
	}
}

func highShelfEQ(fs, f0, dbGain, Q float64) irisBiquadCoeffs {
	A := math.Pow(10, dbGain/40)
	w0 := 2 * math.Pi * f0 / fs
	alpha := math.Sin(w0) / (2 * Q)
	b0 := A * ((A + 1) + (A-1)*math.Cos(w0) + 2*math.Sqrt(A)*alpha)
	b1 := -2 * A * ((A - 1) + (A+1)*math.Cos(w0))
	b2 := A * ((A + 1) + (A-1)*math.Cos(w0) - 2*math.Sqrt(A)*alpha)
	a0 := (A + 1) - (A-1)*math.Cos(w0) + 2*math.Sqrt(A)*alpha
	a1 := 2 * ((A - 1) - (A+1)*math.Cos(w0))
	a2 := (A + 1) - (A-1)*math.Cos(w0) - 2*math.Sqrt(A)*alpha
	return irisBiquadCoeffs{
		b0: float32(b0 / a0), b1: float32(b1 / a0), b2: float32(b2 / a0),
		a1: float32(a1 / a0), a2: float32(a2 / a0),
	}
}

// gainBiquad returns a passthrough biquad that applies a linear gain.
func gainBiquad(dbGain float64) irisBiquadCoeffs {
	g := float32(math.Pow(10, dbGain/20))
	return irisBiquadCoeffs{b0: g, b1: 0, b2: 0, a1: 0, a2: 0}
}

// irisSWBiquads is the speaker's EQ: a response like the stock firmware's, within about 1.5 dB, made of
// these filters. None of Lenovo's own coefficients are here.
var irisSWBiquads = []irisBiquadCoeffs{
	gainBiquad(-10),                      // pre-scale
	lowShelfEQ(48000, 200, -2.0, 0.7),    // bass rolloff
	peakingEQ(48000, 300, -2.5, 2.0),     // low-mid cut
	peakingEQ(48000, 450, 2.5, 1.5),      // warmth
	peakingEQ(48000, 1800, -2.0, 2.5),    // upper-mid dip
	peakingEQ(48000, 2000, -15.5, 8.0),   // speaker resonance notch
	peakingEQ(48000, 2800, 4.0, 1.2),     // presence
	peakingEQ(48000, 4200, -2.0, 1.2),    // upper presence dip
	peakingEQ(48000, 5800, -5.5, 1.5),    // treble cut
	peakingEQ(48000, 6200, -3.5, 3.0),    // treble notch
	highShelfEQ(48000, 10000, -2.0, 0.7), // HF rolloff
}
