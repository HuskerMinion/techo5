package array

import (
	"math"
	"math/cmplx"

	"github.com/HuskerMinion/techo5/echod/internal/lib/fft"
)

// Beamformer steers an array at one of a ring of fixed directions in the short-time frequency domain,
// with superdirective weights: for each bin, the combination that passes a far source at the steered
// bearing unchanged and lets through as little as it can of a diffuse room, the sound that comes from
// everywhere at once.
//
// An array of 22 mm is far smaller than a speech wavelength, so adding its microphones up (delay and
// sum) leaves everything below a few kHz the same from every direction. Superdirective weights subtract
// as well as add and get directivity out of it anyway, at the price of amplifying what the microphones
// do not share — their own hiss. Diagonal loading trades the one against the other; the loading is
// raised, bin by bin, until the white noise gain is at least minWNG, so no bin pays more in hiss than it
// buys in room.
//
// It works in blocks of Size with a hop of half that, a square-root Hann window on the way in and on the
// way out, which overlap-add back to the input exactly where every bin's weight is the same. Its delay
// is one block. It is not safe for concurrent use.
type Beamformer struct {
	g     Geometry
	n     int
	rate  float64
	beams int
	// fft is the real transform (lib/fft Real): half the work of a complex one over the same block, in
	// float32 throughout, which is what a 32-bit ARM runs fast. On an Echo Dot 4th gen the complex
	// transform was 39% of the idle daemon's time (2026-12-05).
	fft *fft.Real
	win []float32

	// w[b][k][m] is microphone m's weight in bin k for beam b, conjugated, so a bin of the output is
	// Σ w·X.
	w [][][]complex64

	in    [][]float32 // the last n samples per microphone
	fill  int         // new samples in since the last block
	out   []float32   // overlap-add accumulator, n long
	ready []float32   // finished output waiting to be read
	buf   []complex64 // the beam's bins, n/2+1
	re    []float32   // a block of samples, windowed on the way in and bare on the way out
	x     [][]complex64

	// Beam is the direction being listened to; it may be changed between calls.
	Beam int

	// Spectrum, when set, is handed every block's spectra (all bins, every microphone) before the
	// beam is applied, for a locator to share the transform.
	Spectrum func(x [][]complex64)
}

// NewBeamformer builds the weights for beams evenly spaced round the circle, beam 0 at bearing 0.
func NewBeamformer(g Geometry, n int, rate float64, beams int, minWNGdB float64) *Beamformer {
	b := &Beamformer{g: g, n: n, rate: rate, beams: beams, fft: fft.NewReal(n), win: make([]float32, n),
		out: make([]float32, n), buf: make([]complex64, n/2+1), re: make([]float32, n)}
	for i := range b.win {
		b.win[i] = float32(math.Sqrt(0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n))))
	}
	b.in = make([][]float32, len(g))
	b.x = make([][]complex64, len(g))
	for m := range g {
		b.in[m] = make([]float32, n)
		b.x[m] = make([]complex64, n/2+1)
	}

	b.w = make([][][]complex64, beams)
	for beam := range beams {
		bearing := 2 * math.Pi * float64(beam) / float64(beams)
		b.w[beam] = make([][]complex64, n/2+1)
		for k := range n/2 + 1 {
			omega := 2 * math.Pi * float64(k) * rate / float64(n)
			w := Superdirective(g, omega, bearing, math.Pow(10, minWNGdB/10))
			row := make([]complex64, len(g))
			for m := range row {
				row[m] = complex64(cmplx.Conj(w[m]))
			}
			b.w[beam][k] = row
		}
	}
	return b
}

// Beams is how many directions it can listen in.
func (b *Beamformer) Beams() int { return b.beams }

// Steering is the far-field response of g to a source at bearing, at angular frequency omega: each
// microphone's phase relative to the origin.
func Steering(g Geometry, omega, bearing float64) []complex128 {
	d := make([]complex128, len(g))
	for m := range g {
		d[m] = cmplx.Exp(complex(0, -omega*g.Delay(m, bearing)))
	}
	return d
}

// Superdirective is the minimum variance distortionless weight vector against a diffuse field, loaded
// until its white noise gain reaches minWNG (a power ratio; the number of microphones is delay and
// sum's, the most any weights can have).
func Superdirective(g Geometry, omega, bearing, minWNG float64) []complex128 {
	n := len(g)
	d := Steering(g, omega, bearing)

	// Γ: how alike two microphones hear a diffuse field in the plane's 3-D surroundings, sinc of their
	// spacing in wavelengths.
	gamma := make([][]complex128, n)
	for i := range gamma {
		gamma[i] = make([]complex128, n)
		for j := range gamma[i] {
			x := omega * g[i].Sub(g[j]).Len() / SpeedOfSound
			v := 1.0
			if x > 1e-9 {
				v = math.Sin(x) / x
			}
			gamma[i][j] = complex(v, 0)
		}
	}

	var w []complex128
	for mu := 1e-4; ; mu *= 2 {
		a := make([][]complex128, n)
		for i := range a {
			a[i] = append([]complex128(nil), gamma[i]...)
			a[i][i] += complex(mu, 0)
		}
		w = solve(a, d)
		var den complex128
		for m := range w {
			den += cmplx.Conj(d[m]) * w[m]
		}
		for m := range w {
			w[m] /= den
		}
		var norm float64
		for _, v := range w {
			norm += real(v)*real(v) + imag(v)*imag(v)
		}
		// WNG = |wᴴd|² / wᴴw, and wᴴd is 1.
		if 1/norm >= minWNG || mu > 1e3 {
			return w
		}
	}
}

// solve is Gaussian elimination with partial pivoting, for the few-by-few systems here.
func solve(a [][]complex128, b []complex128) []complex128 {
	n := len(b)
	x := append([]complex128(nil), b...)
	for c := range n {
		p := c
		for r := c + 1; r < n; r++ {
			if cmplx.Abs(a[r][c]) > cmplx.Abs(a[p][c]) {
				p = r
			}
		}
		a[c], a[p] = a[p], a[c]
		x[c], x[p] = x[p], x[c]
		for r := c + 1; r < n; r++ {
			f := a[r][c] / a[c][c]
			for k := c; k < n; k++ {
				a[r][k] -= f * a[c][k]
			}
			x[r] -= f * x[c]
		}
	}
	for c := n - 1; c >= 0; c-- {
		for k := c + 1; k < n; k++ {
			x[c] -= a[c][k] * x[k]
		}
		x[c] /= a[c][c]
	}
	return x
}

// Process takes the next samples of every microphone, all the same length, and returns as many
// samples of the beam, one block late.
func (b *Beamformer) Process(mics [][]float32) []float32 {
	hop := b.n / 2
	for i := range mics[0] {
		for m := range b.in {
			b.in[m][b.n-hop+b.fill] = mics[m][i]
		}
		b.fill++
		if b.fill == hop {
			b.block()
			b.fill = 0
		}
	}
	// What came in is what goes out, so the caller's frames keep their length; the first block's
	// worth is the silence before the first block was done.
	want := len(mics[0])
	for len(b.ready) < want {
		b.ready = append(make([]float32, want-len(b.ready)), b.ready...)
	}
	out := append([]float32(nil), b.ready[:want]...)
	b.ready = b.ready[want:]
	return out
}

// block transforms the last n samples, applies the beam, and adds the result into the output.
func (b *Beamformer) block() {
	half := b.n / 2
	for m := range b.in {
		for i := range b.re {
			b.re[i] = b.in[m][i] * b.win[i]
		}
		b.fft.Forward(b.re, b.x[m])
		// Slide the history along for the next block.
		copy(b.in[m], b.in[m][half:])
	}
	if b.Spectrum != nil {
		b.Spectrum(b.x)
	}

	w := b.w[b.Beam]
	for k := range half + 1 {
		// Spelled out in float32: Go multiplies complex64 values in float64 (lib/fft Real).
		var yr, yi float32
		for m := range b.x {
			wr, wi := real(w[k][m]), imag(w[k][m])
			xr, xi := real(b.x[m][k]), imag(b.x[m][k])
			yr += wr*xr - wi*xi
			yi += wr*xi + wi*xr
		}
		b.buf[k] = complex(yr, yi)
	}
	// A real signal's bins at 0 Hz and at the top are real: what the weights left of an imaginary part
	// there is dropped.
	b.buf[0] = complex(real(b.buf[0]), 0)
	b.buf[half] = complex(real(b.buf[half]), 0)
	b.fft.Inverse(b.buf, b.re)

	for i := range b.out {
		b.out[i] += b.re[i] * b.win[i]
	}
	b.ready = append(b.ready, b.out[:half]...)
	copy(b.out, b.out[half:])
	clear(b.out[half:])
}

// DirectivityDB is how much more a beam passes from its own bearing than from a diffuse room, at
// angular frequency omega, in dB: what steering buys against everything else in the room.
func (b *Beamformer) DirectivityDB(beam int, omega float64) float64 {
	k := int(math.Round(omega * float64(b.n) / (2 * math.Pi * b.rate)))
	w := make([]complex128, len(b.g))
	for m := range w {
		w[m] = cmplx.Conj(complex128(b.w[beam][k][m]))
	}
	var diffuse float64
	for i := range w {
		for j := range w {
			x := omega * b.g[i].Sub(b.g[j]).Len() / SpeedOfSound
			v := 1.0
			if x > 1e-9 {
				v = math.Sin(x) / x
			}
			diffuse += real(cmplx.Conj(w[i]) * w[j] * complex(v, 0))
		}
	}
	return -10 * math.Log10(diffuse)
}

// SetWeights replaces one bin of one beam with w, the weight vector as Superdirective or Constrained
// gives it (not conjugated).
func (b *Beamformer) SetWeights(beam, k int, w []complex128) {
	for m := range w {
		b.w[beam][k][m] = complex64(cmplx.Conj(w[m]))
	}
}

// Bins is how many bins a block has, half the block and one.
func (b *Beamformer) Bins() int { return b.n/2 + 1 }

// Omega is bin k's angular frequency.
func (b *Beamformer) Omega(k int) float64 { return 2 * math.Pi * float64(k) * b.rate / float64(b.n) }

// Constrained is the superdirective weight vector that also nulls a second source: it passes a far
// source at bearing unchanged and nothing of a source whose response across the microphones is null
// (relative to any one of them), and of what is left lets through as little of a diffuse room as it can.
// It is the linearly constrained minimum variance solution against the diffuse field, loaded until its
// white noise gain reaches minWNG. Where the two constraints alone forbid that, which on the Dot 5's
// 22 mm is below about 1 kHz (-15 to -18 dB at 300 Hz against a -10 dB floor), the loading's ceiling
// leaves it next to the least-norm weights that meet them, the most white noise gain there is to have.
//
// The null is for the device's own speaker. It sits a few centimetres under the microphones, far
// nearer than any talker, so its response is nothing like a far source's and has to be measured; and a
// null on it takes out what the echo canceller cannot, the speaker's own distortion, which the
// reference does not hold.
func Constrained(g Geometry, omega, bearing float64, null []complex128, minWNG float64) []complex128 {
	n := len(g)
	d := Steering(g, omega, bearing)
	gamma := diffuse(g, omega)
	var w []complex128
	for mu := 1e-4; ; mu *= 2 {
		// Γ⁻¹d and Γ⁻¹h, then the 2×2 system that meets both constraints.
		load := func() [][]complex128 {
			a := make([][]complex128, n)
			for i := range a {
				a[i] = append([]complex128(nil), gamma[i]...)
				a[i][i] += complex(mu, 0)
			}
			return a
		}
		gd := solve(load(), d)
		gh := solve(load(), null)
		dot := func(a, b []complex128) complex128 {
			var s complex128
			for i := range a {
				s += cmplx.Conj(a[i]) * b[i]
			}
			return s
		}
		// [dᴴΓ⁻¹d dᴴΓ⁻¹h; hᴴΓ⁻¹d hᴴΓ⁻¹h] [a; b] = [1; 0]
		m11, m12, m21, m22 := dot(d, gd), dot(d, gh), dot(null, gd), dot(null, gh)
		det := m11*m22 - m12*m21
		if cmplx.Abs(det) < 1e-12 {
			// The null is where the talker is: nothing can tell them apart, so keep the talker.
			return Superdirective(g, omega, bearing, minWNG)
		}
		a, b := m22/det, -m21/det
		w = make([]complex128, n)
		for i := range w {
			w[i] = gd[i]*a + gh[i]*b
		}
		var norm float64
		for _, v := range w {
			norm += real(v)*real(v) + imag(v)*imag(v)
		}
		if 1/norm >= minWNG || mu > 1e3 {
			return w
		}
	}
}

// Extra adds a beam slot holding a copy of beam's weights, for a caller that reshapes one beam (with
// SetWeights) while keeping the original, and returns its index. It is not one of Beams' directions.
func (b *Beamformer) Extra(beam int) int {
	cp := make([][]complex64, len(b.w[beam]))
	for k, row := range b.w[beam] {
		cp[k] = append([]complex64(nil), row...)
	}
	b.w = append(b.w, cp)
	return len(b.w) - 1
}

// diffuse is Γ, how alike two microphones hear a diffuse field.
func diffuse(g Geometry, omega float64) [][]complex128 {
	n := len(g)
	gamma := make([][]complex128, n)
	for i := range gamma {
		gamma[i] = make([]complex128, n)
		for j := range gamma[i] {
			x := omega * g[i].Sub(g[j]).Len() / SpeedOfSound
			v := 1.0
			if x > 1e-9 {
				v = math.Sin(x) / x
			}
			gamma[i][j] = complex(v, 0)
		}
	}
	return gamma
}
