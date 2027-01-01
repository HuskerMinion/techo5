package asp

import "math"

// crossover splits a signal into bands that sum back to what went in.
//
// Each split is Linkwitz-Riley: two identical Butterworth sections, so the low and high halves sum to
// an allpass rather than to unity. A tree of them would leave each band having passed through a
// different set of those allpasses and no longer summing flat, so every band is also run through the
// allpass of the splits it missed. Magnitudes are untouched by that and the sum comes back flat.
type crossover struct {
	splits []*split
}

// split is one crossover frequency: the low and high halves, and the allpass that the bands on the
// other side of the tree need to be put through to stay in step with it.
type split struct {
	low, high   *lr4
	compensated []int
	allpass     []*biquad
}

// newCrossover builds a split at each frequency, ascending. The bands it produces are in the same
// order: below the first frequency, between each pair, and above the last.
func newCrossover(fc []float64, rate int) *crossover {
	c := &crossover{}
	for i, f := range fc {
		s := &split{low: newLR4(f, rate, false), high: newLR4(f, rate, true)}

		// A band is finished by the split that peels it off and never sees the splits after it, so it
		// has to be put through their allpasses to come back in step. This split's allpass therefore
		// belongs to every band peeled off before it.
		for b := 0; b < i; b++ {
			s.compensated = append(s.compensated, b)
			s.allpass = append(s.allpass, newAllpass(f, rate))
		}
		c.splits = append(c.splits, s)
	}
	return c
}

func (c *crossover) reset() {
	for _, s := range c.splits {
		for _, f := range []*biquad{s.low.a, s.low.b, s.high.a, s.high.b} {
			f.z1, f.z2 = 0, 0
		}
		for _, f := range s.allpass {
			f.z1, f.z2 = 0, 0
		}
	}
}

// process fills out with one band each. The input is left alone.
func (c *crossover) process(x []float32, out [][]float32) {
	rest := out[len(out)-1]
	copy(rest, x)

	// Peel the lowest band off what is left, repeatedly, so each split only ever sees the part of the
	// spectrum above the ones before it.
	for i, s := range c.splits {
		band := out[i]
		s.low.runTo(band, rest)
		s.high.run(rest)
	}

	// Put the bands already peeled off through the allpass of each later split, so that what comes
	// back is the same signal delayed the same way rather than a comb.
	for _, s := range c.splits {
		for k, b := range s.compensated {
			s.allpass[k].run(out[b])
		}
	}
}

// lr4 is a fourth-order Linkwitz-Riley section: one Butterworth pair run twice.
type lr4 struct{ a, b *biquad }

func newLR4(fc float64, rate int, high bool) *lr4 {
	return &lr4{a: newButterworth(fc, rate, high), b: newButterworth(fc, rate, high)}
}

func (l *lr4) step(x float32) float32 { return l.b.step(l.a.step(x)) }

// runTo runs both identical Butterworth sections of l over src into dst with coefficients and state
// held in locals, keeping the float32 rounding between sections bit-exact to step.
func (l *lr4) runTo(dst, src []float32) {
	n := len(src)
	if n == 0 {
		return
	}
	a, b := l.a, l.b
	b0, b1, b2, a1, a2 := a.b0, a.b1, a.b2, a.a1, a.a2
	za1, za2 := a.z1, a.z2
	zb1, zb2 := b.z1, b.z2
	dst = dst[:n]
	src = src[:n]
	for i, v := range src {
		in := float64(v)
		o1 := b0*in + za1
		za1 = b1*in - a1*o1 + za2
		za2 = b2*in - a2*o1
		in2 := float64(float32(o1))
		o2 := b0*in2 + zb1
		zb1 = b1*in2 - a1*o2 + zb2
		zb2 = b2*in2 - a2*o2
		dst[i] = float32(o2)
	}
	a.z1, a.z2 = za1, za2
	b.z1, b.z2 = zb1, zb2
}

func (l *lr4) run(x []float32) { l.runTo(x, x) }

// biquad is a direct form II transposed section.
type biquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             float64
}

// run filters x in place with coefficients and state held in locals, bit-exact to calling step on
// each sample. An exact identity section with zero state is skipped.
func (f *biquad) run(x []float32) {
	if len(x) == 0 {
		return
	}
	b0, b1, b2, a1, a2 := f.b0, f.b1, f.b2, f.a1, f.a2
	z1, z2 := f.z1, f.z2
	if b0 == 1 && b1 == 0 && b2 == 0 && a1 == 0 && a2 == 0 && z1 == 0 && z2 == 0 {
		return
	}
	for i, v := range x {
		in := float64(v)
		out := b0*in + z1
		z1 = b1*in - a1*out + z2
		z2 = b2*in - a2*out
		x[i] = float32(out)
	}
	f.z1, f.z2 = z1, z2
}

// step64 is step without the trip through float32, for a cascade run in double from end to end.
func (f *biquad) step64(in float64) float64 {
	out := f.b0*in + f.z1
	f.z1 = f.b1*in - f.a1*out + f.z2
	f.z2 = f.b2*in - f.a2*out
	return out
}

func (f *biquad) step(x float32) float32 {
	in := float64(x)
	out := f.b0*in + f.z1
	f.z1 = f.b1*in - f.a1*out + f.z2
	f.z2 = f.b2*in - f.a2*out
	return float32(out)
}

// newButterworth is a second-order section at Q of a half root two, low or high pass.
func newButterworth(fc float64, rate int, high bool) *biquad {
	w := 2 * math.Pi * fc / float64(rate)
	cos, sin := math.Cos(w), math.Sin(w)
	alpha := sin / (2 * math.Sqrt2 / 2)
	a0 := 1 + alpha

	f := &biquad{a1: -2 * cos / a0, a2: (1 - alpha) / a0}
	if high {
		f.b0 = (1 + cos) / 2 / a0
		f.b1 = -(1 + cos) / a0
		f.b2 = f.b0
		return f
	}
	f.b0 = (1 - cos) / 2 / a0
	f.b1 = (1 - cos) / a0
	f.b2 = f.b0
	return f
}

// newAllpass is the second-order allpass a Linkwitz-Riley pair sums to.
func newAllpass(fc float64, rate int) *biquad {
	w := 2 * math.Pi * fc / float64(rate)
	cos, sin := math.Cos(w), math.Sin(w)
	alpha := sin / (2 * math.Sqrt2 / 2)
	a0 := 1 + alpha

	return &biquad{
		b0: (1 - alpha) / a0,
		b1: -2 * cos / a0,
		b2: 1,
		a1: -2 * cos / a0,
		a2: (1 - alpha) / a0,
	}
}
