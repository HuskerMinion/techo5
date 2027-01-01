// Freq follows SpeexDSP's MDF echo canceller (libspeexdsp/mdf.c) closely, with its thresholds and
// constants: Copyright (C) 2003-2008 Jean-Marc Valin, BSD 3-Clause License (see NOTICE).

package aec

import (
	"fmt"
	"math"
	"math/cmplx"
	"sync/atomic"
)

// Freq is a frequency-domain echo canceller: a partitioned-block adaptive filter (overlap-save, each
// bin normalized by its own reference power) whose step size follows how much echo is left, after
// Valin's "On adjusting the learning rate in frequency domain echo cancellation with double-talk"
// (IEEE TASLP 2007), the scheme of SpeexDSP's MDF canceller. Two copies of the filter run: the
// background one learns and the foreground one cancels, and the foreground takes the background's
// coefficients only once they do better, so a voice the filter mistakes for echo, or a passage it
// briefly fits wrong, never reaches the output.
//
// Why: the time-domain filter (Canceller) normalizes by the power of the whole reference, so on music,
// whose power sits in the bass, its high bands learn hundreds of times slower than its low ones. On an
// Echo Dot 5th gen playing music (2026-11-23) it took 4 to 8 dB off 2 to 4 kHz in 30 seconds, where
// the same filter reaches 14 to 20 dB after three passes over the take: the band a wake word's
// consonants are in is the one left with the echo. Normalizing per bin takes that away.
//
// Frames go through in blocks of freqBlock samples, so a frame has to be a whole number of blocks; it
// adds no delay.
type Freq struct {
	b, n, parts int
	rate        int

	// Spectra are of real signals, so only bins 0 to n/2 are kept.
	bg, fg [][]complex128 // per partition
	x      [][]complex128 // of the reference, x[(head+p)%parts] is p blocks old
	head   int
	xtime  []float64 // the last n reference samples, pre-emphasized
	powSum []float64 // Σ over partitions of |X|², per bin

	memX, memD, memE float64

	// leak estimation (Valin), per-bin smoothed power spectra of the error and the echo estimate
	eh, yh   []float64
	pey, pyy float64
	leak     float64

	sumAdapt float64
	adapted  bool

	// screwedUp counts blocks in which the filter added echo rather than removing it (fifty at once
	// for a non-finite or absurd one); at freqScrewedUp it starts over, as SpeexDSP's does.
	screwedUp int
	// saturated holds adaptation off for that many more blocks after a clipped microphone sample, so
	// the clipping's distortion is not learned as the room.
	saturated int

	davg1, davg2, dvar1, dvar2 float64

	block        int
	sinceRefresh int // blocks since powSum was last summed afresh
	adapting     atomic.Bool

	sumD, sumE float64
	out        []int16

	// scratch
	tw                     []complex128 // the stages' twiddles one after the other, from the third stage on
	swaps                  [][2]int     // bit reversal
	yf, yb, ef, eb, xin, d []float64
	Y, E, G                []complex128 // bins 0 to n/2
	T                      []complex128 // n long, what is transformed
	p1                     []float64
}

const (
	freqBlock  = 64
	freqPreemp = 0.9
	// freqReg is what the reference power per bin is never taken below: about -90 dBFS of white noise
	// in a bin, so a bin the music leaves empty learns nothing rather than everything.
	freqReg = 1e-9

	// freqClip is SpeexDSP's "arbitrary test for saturation in the microphone signal".
	freqClip = 32000
	// freqScrewedUp is how many blocks of added echo it takes for a reset.
	freqScrewedUp = 50
	// freqPowRefresh: every that many blocks powSum is summed again from the spectra, so the
	// rounding a running sum gathers does not stay.
	freqPowRefresh = 1024
)

// NewFreq builds a frequency-domain canceller reaching taps samples (rounded up to whole blocks) at
// rate samples a second.
func NewFreq(taps, rate int) (*Freq, error) {
	if taps <= 0 {
		return nil, fmt.Errorf("aec: taps must be positive, got %d", taps)
	}
	if rate <= 0 {
		return nil, fmt.Errorf("aec: rate must be positive, got %d", rate)
	}
	f := &Freq{rate: rate}
	f.init(taps)
	f.adapting.Store(true)
	return f, nil
}

// init sets every field but adapting to a filter that knows nothing.
func (f *Freq) init(taps int) {
	b := freqBlock
	n := 2 * b
	parts := (taps + b - 1) / b
	adapting, rate, out := f.adapting.Load(), f.rate, f.out
	*f = Freq{b: b, n: n, parts: parts, rate: rate, out: out} //nolint:govet // adapting is stored again below
	f.adapting.Store(adapting)
	mk := func() [][]complex128 {
		m := make([][]complex128, parts)
		for i := range m {
			m[i] = make([]complex128, n/2+1)
		}
		return m
	}
	f.bg, f.fg, f.x = mk(), mk(), mk()
	f.xtime = make([]float64, n)
	f.powSum = make([]float64, n/2+1)
	f.eh, f.yh = make([]float64, n/2+1), make([]float64, n/2+1)
	f.yf, f.yb, f.ef, f.eb = make([]float64, b), make([]float64, b), make([]float64, b), make([]float64, b)
	f.xin, f.d = make([]float64, b), make([]float64, b)
	f.Y, f.E, f.G = make([]complex128, n/2+1), make([]complex128, n/2+1), make([]complex128, n/2+1)
	f.T = make([]complex128, n)
	f.p1 = make([]float64, n/2+1)
	for l := 8; l <= n; l <<= 1 {
		for k := 0; k < l/2; k++ {
			f.tw = append(f.tw, cmplx.Exp(complex(0, -2*math.Pi*float64(k)/float64(l))))
		}
	}
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			f.swaps = append(f.swaps, [2]int{i, j})
		}
	}
}

// Taps is how far the filter reaches, in samples.
func (f *Freq) Taps() int { return f.parts * f.b }

// SetAdapting stops or resumes learning while it goes on canceling with what it has.
func (f *Freq) SetAdapting(on bool) { f.adapting.Store(on) }

// Adapting reports whether it is learning.
func (f *Freq) Adapting() bool { return f.adapting.Load() }

// ERLE is how much quieter the output is than the microphone was, over the last second or so.
func (f *Freq) ERLE() float64 {
	if f.sumE <= 0 || f.sumD <= 0 {
		return 0
	}
	return 10 * math.Log10(f.sumD/f.sumE)
}

// Reset forgets the room.
func (f *Freq) Reset() { f.init(f.Taps()) }

// Process cancels one frame, a whole number of blocks long. The returned slice is reused.
func (f *Freq) Process(mic, ref []int16) ([]int16, error) {
	if len(mic) != len(ref) || len(mic)%f.b != 0 {
		return nil, ErrLength
	}
	if cap(f.out) < len(mic) {
		f.out = make([]int16, len(mic))
	}
	f.out = f.out[:len(mic)]
	for at := 0; at < len(mic); at += f.b {
		for i := 0; i < f.b; i++ {
			if m := mic[at+i]; m <= -freqClip || m >= freqClip {
				f.saturated = f.parts + 1
			}
			x := float64(ref[at+i]) / full
			d := float64(mic[at+i]) / full
			f.xin[i] = x - freqPreemp*f.memX
			f.memX = x
			f.d[i] = d - freqPreemp*f.memD
			f.memD = d
			f.sumD = f.sumD*(1-1.0/erleTau) + d*d
		}
		f.step()
		for i := 0; i < f.b; i++ {
			v := f.ef[i] + freqPreemp*f.memE
			f.memE = v
			f.sumE = f.sumE*(1-1.0/erleTau) + v*v
			s := math.Round(v * full)
			f.out[at+i] = int16(max(min(s, math.MaxInt16), math.MinInt16))
		}
		if f.screwedUp >= freqScrewedUp {
			f.Reset()
		}
	}
	return f.out, nil
}

// fft transforms T in place, forward. The inverse is the same transform read backwards: sample i of it is
// T[(n-i)%n] / n.
func (f *Freq) fft() {
	a := f.T
	for _, s := range f.swaps {
		a[s[0]], a[s[1]] = a[s[1]], a[s[0]]
	}
	// The first two stages have only 1 and -i for twiddles.
	for i := 0; i+4 <= len(a); i += 4 {
		q := a[i : i+4 : i+4]
		s, d := q[0]+q[1], q[0]-q[1]
		t, u := q[2]+q[3], q[2]-q[3]
		u = complex(imag(u), -real(u))
		q[0], q[1], q[2], q[3] = s+t, d+u, s-t, d-u
	}
	tw := f.tw
	for h := 4; h < len(a); h <<= 1 {
		w := tw[:h]
		tw = tw[h:]
		for i := 0; i < len(a); i += 2 * h {
			lo, hi := a[i:i+h], a[i+h:i+2*h]
			lo, hi = lo[:len(w)], hi[:len(w)]
			for k, c := range w {
				u, v := lo[k], hi[k]
				v = complex(real(v)*real(c)-imag(v)*imag(c), real(v)*imag(c)+imag(v)*real(c))
				lo[k], hi[k] = u+v, u-v
			}
		}
	}
}

// filterOut is the last block of the time-domain output of both filters over the reference history: the
// foreground's in yf and the background's in yb. Both are real, so one transform does the two, one as its
// real part and the other as its imaginary part.
func (f *Freq) filterOut() {
	n, h := f.n, f.n/2
	F, B := f.E[:h+1], f.Y[:h+1] // free until the error's spectra are taken
	clear(F)
	clear(B)
	for p := 0; p < f.parts; p++ {
		X, Wf, Wb := f.x[(f.head+p)%f.parts][:h+1], f.fg[p][:h+1], f.bg[p][:h+1]
		for k, x := range X {
			xr, xi := real(x), imag(x)
			v, w := Wf[k], Wb[k]
			F[k] += complex(real(v)*xr-imag(v)*xi, real(v)*xi+imag(v)*xr)
			B[k] += complex(real(w)*xr-imag(w)*xi, real(w)*xi+imag(w)*xr)
		}
	}
	T := f.T
	T[0], T[h] = complex(real(F[0]), real(B[0])), complex(real(F[h]), real(B[h]))
	for k := 1; k < h; k++ {
		u, v := F[k], B[k]
		T[k] = complex(real(u)-imag(v), imag(u)+real(v))
		T[n-k] = complex(real(u)+imag(v), real(v)-imag(u))
	}
	f.fft()
	s := 1 / float64(n)
	for i := range f.yf {
		v := T[n-f.b-i]
		f.yf[i], f.yb[i] = real(v)*s, imag(v)*s
	}
}

func (f *Freq) step() {
	n, b, h := f.n, f.b, f.n/2

	// The newest reference spectrum, over the last two blocks.
	copy(f.xtime, f.xtime[b:])
	copy(f.xtime[b:], f.xin)
	f.head = (f.head + f.parts - 1) % f.parts
	X0 := f.x[f.head]
	for k := 0; k <= h; k++ {
		f.powSum[k] -= real(X0[k] * cmplx.Conj(X0[k]))
	}
	for i, v := range f.xtime {
		f.T[i] = complex(v, 0)
	}
	f.fft()
	copy(X0, f.T)
	f.sinceRefresh++
	if f.sinceRefresh >= freqPowRefresh {
		f.sinceRefresh = 0
		for k := 0; k <= h; k++ {
			var s float64
			for _, X := range f.x {
				s += real(X[k] * cmplx.Conj(X[k]))
			}
			f.powSum[k] = s
		}
	} else {
		for k := 0; k <= h; k++ {
			f.powSum[k] = max(f.powSum[k]+real(X0[k]*cmplx.Conj(X0[k])), 0)
		}
	}

	f.filterOut()
	var sff, see, sxx, syy, sey, dbf, sdd float64
	for i := 0; i < b; i++ {
		sdd += f.d[i] * f.d[i]
		f.ef[i] = f.d[i] - f.yf[i]
		f.eb[i] = f.d[i] - f.yb[i]
		sff += f.ef[i] * f.ef[i]
		see += f.eb[i] * f.eb[i]
		sxx += f.xin[i] * f.xin[i]
		syy += f.yb[i] * f.yb[i]
		sey += f.eb[i] * f.yb[i]
		dy := f.yf[i] - f.yb[i]
		dbf += dy * dy
	}
	const tiny = 1e-12
	see += tiny
	sff += tiny
	dbf += tiny

	if !f.adapting.Load() {
		return
	}

	// Foreground or background: whichever has been doing better keeps the output (Valin's two-path
	// scheme, with SpeexDSP's thresholds).
	diff := sff - see
	f.davg1 = .6*f.davg1 + .4*diff
	f.davg2 = .85*f.davg2 + .15*diff
	f.dvar1 = .36*f.dvar1 + .16*sff*dbf
	f.dvar2 = .7225*f.dvar2 + .0225*sff*dbf
	switch {
	case diff*math.Abs(diff) > sff*dbf, f.davg1*math.Abs(f.davg1) > .5*f.dvar1, f.davg2*math.Abs(f.davg2) > .25*f.dvar2:
		f.davg1, f.davg2, f.dvar1, f.dvar2 = 0, 0, 0, 0
		for p := range f.fg {
			copy(f.fg[p], f.bg[p])
		}
		copy(f.ef, f.eb)
	case -diff*math.Abs(diff) > 4*sff*dbf, -f.davg1*math.Abs(f.davg1) > 4*f.dvar1, -f.davg2*math.Abs(f.davg2) > 4*f.dvar2:
		// The background went wrong: start it again from the foreground.
		for p := range f.bg {
			copy(f.bg[p], f.fg[p])
		}
		copy(f.eb, f.ef)
		copy(f.yb, f.yf)
		see, syy, sey = sff, 0, 0
		for i := 0; i < b; i++ {
			syy += f.yb[i] * f.yb[i]
			sey += f.eb[i] * f.yb[i]
		}
		f.davg1, f.davg2, f.dvar1, f.dvar2 = 0, 0, 0, 0
	}

	// SpeexDSP's check that the filter is not making things worse, its limits taken from int16 units
	// to these (1/32768²): a non-finite or absurd block silences the output and counts fifty, one
	// whose error has four times the microphone's power counts one, and any other clears the count.
	const absurd, floor = 1e9 / (full * full), 10000.0 / 64 / (full * full)
	nf := float64(n)
	switch {
	case !(syy >= 0 && sxx >= 0 && see >= 0) || !(sff < nf*absurd && syy < nf*absurd && sxx < nf*absurd):
		f.screwedUp += freqScrewedUp
		for i := range f.ef {
			f.ef[i] = 0
		}
	case sff/4 > sdd+nf*floor:
		f.screwedUp++
	default:
		f.screwedUp = 0
	}
	if f.screwedUp >= freqScrewedUp {
		return // Process starts it over after this block
	}

	// Spectra of the background's error and echo estimate, both real, from one transform.
	clear(f.T[:b])
	for i := 0; i < b; i++ {
		f.T[b+i] = complex(f.eb[i], f.yb[i])
	}
	f.fft()
	for k := 0; k <= h; k++ {
		u, v := f.T[k], f.T[(n-k)%n]
		f.E[k] = complex((real(u)+real(v))/2, (imag(u)-imag(v))/2)
		f.Y[k] = complex((imag(u)+imag(v))/2, (real(v)-real(u))/2)
	}

	// How much of the echo is left in the error: the leak, from how the error's spectrum moves with
	// the echo estimate's.
	beta0, betaMax := 2*float64(b)/float64(f.rate), .5*float64(b)/float64(f.rate)
	beta := min(beta0*syy/see, betaMax)
	const specAvg = 0.05
	var pey, pyy float64
	for k := 0; k <= h; k++ {
		e := real(f.E[k] * cmplx.Conj(f.E[k]))
		y := real(f.Y[k] * cmplx.Conj(f.Y[k]))
		f.eh[k] = (1-specAvg)*f.eh[k] + specAvg*e
		f.yh[k] = (1-specAvg)*f.yh[k] + specAvg*y
		de, dy := e-f.eh[k], y-f.yh[k]
		pey += de * dy
		pyy += dy * dy
	}
	f.pey = (1-beta)*f.pey + beta*pey
	f.pyy = (1-beta)*f.pyy + beta*pyy
	if f.pyy < tiny {
		f.pyy = tiny
	}
	f.pey = max(f.pey, .005*f.pyy)
	f.leak = min(f.pey/f.pyy, 1)

	rer := (.0001*sxx + 3*f.leak*syy) / see
	if lo := sey * sey / (1 + see*syy); rer < lo {
		rer = lo
	}
	rer = min(rer, .5)

	if !f.adapted && f.sumAdapt > float64(f.parts) && f.leak > .03 {
		f.adapted = true
	}
	if f.adapted {
		for k := 0; k <= h; k++ {
			e := real(f.E[k]*cmplx.Conj(f.E[k])) + tiny
			r := f.leak * real(f.Y[k]*cmplx.Conj(f.Y[k]))
			r = min(r, .5*e)
			r = .7*r + .3*rer*e
			f.p1[k] = r / (e * (f.powSum[k] + freqReg*float64(n)))
		}
	} else {
		rate := 0.0
		if sxx > float64(b)*1e-6 { // the reference above about -60 dBFS
			rate = min(.25*sxx, .25*see) / see
		}
		for k := 0; k <= h; k++ {
			f.p1[k] = rate / (f.powSum[k] + freqReg*float64(n))
		}
		f.sumAdapt += rate
	}

	// While the microphone has lately clipped, nothing is learned.
	if f.saturated > 0 {
		f.saturated--
		return
	}

	// The update, every partition; one of them a block has its gradient constrained to the filter's
	// length (SpeexDSP's alternating constraint), the rest unconstrained.
	constrain := f.block % f.parts
	f.block++
	G := f.G[:h+1]
	for k := range G {
		g := f.p1[k]
		G[k] = complex(g*real(f.E[k]), g*imag(f.E[k]))
	}
	for p := 0; p < f.parts; p++ {
		X, W := f.x[(f.head+p)%f.parts][:h+1], f.bg[p][:h+1]
		for k, g := range G {
			x := X[k]
			W[k] += complex(real(x)*real(g)+imag(x)*imag(g), real(x)*imag(g)-imag(x)*real(g))
		}
	}
	W := f.bg[constrain]
	copy(f.T, W)
	for k := 1; k < h; k++ {
		f.T[n-k] = cmplx.Conj(W[k])
	}
	f.fft() // its inverse, read backwards below
	s := 1 / float64(n)
	f.T[0] = complex(real(f.T[0])*s, 0)
	for i := 1; i < h; i++ {
		f.T[i] = complex(real(f.T[n-i])*s, 0)
	}
	clear(f.T[b:]) // b is h: the second half is past the filter's length
	f.fft()
	copy(W, f.T)
}
