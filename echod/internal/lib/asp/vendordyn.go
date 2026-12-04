package asp

import (
	"errors"
	"fmt"
	"math"
)

// The compressor and limiters as the vendor's library runs them, for the sets that say so
// (Set.VendorDynamics: the Echo 2nd gen). mbcl.go is a design of our own around the same file; this is
// the vendor's, read out of its library: the file's numbers mean something a little different here,
// and several of them are bounded in ways the file does not say.
//
//   - The band compressor is a slow leveler, not a peak catcher. It measures power over 1 ms blocks,
//     follows it with a fixed attack and release, holds still in pauses (a gate on a slow background
//     level), and moves its gain over most of a second. Its own look-ahead delays the band 16 ms.
//   - Peaks are the limiters' to catch: 2 ms of look-ahead, the gain brought down at once and faded into
//     the samples already waiting, a short hold, then a straight-line release. The file's lim_release
//     is clamped to 180-400 ms, so a band asking for 20 ms releases in 180.
//   - Every gain and threshold is clamped to the range the vendor's loader allows.
//
// None of the time constants below are in any file; they are the library's own.
const (
	// The compressor's level detector, per 1 ms block: a fast follower of the block's power, a
	// background that rises and falls slowly behind it, and the gate that lets the main detector move
	// only while the fast level stands above the background by more than this ratio (-38.4 dB).
	compFast      = 0.0104167
	compBgRise    = 4.16667e-5
	compBgFall    = 4.16667e-4
	compGate      = 0.000144
	compAttack    = 0.0229167
	compRelease   = 0.00229167
	compGainCo    = 0.00152778
	compInitLevel = 0.01

	// compAhead is the compressor's look-ahead at 48 kHz, which it has at no other rate.
	compAhead = 768

	// The limiter's look-ahead and hold, as a share of a second; its default ceiling and release.
	limAheadS      = 0.002
	limHoldS       = 0.000416667
	limCeiling     = 0.999
	limReleaseMinS = 0.180
	limReleaseMaxS = 0.400
)

// errPrefilter is a tuning that wants the MBCL's pre-filter, which is not read out of the library yet.
var errPrefilter = errors.New("asp: this tuning wants a prefilter we do not have")

// clampDB bounds a gain or threshold in dB the way the vendor's loader does.
func clampDB(db, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, db)) }

// vendorMBCL is the vendor's multiband compressor and limiter: the system gain, the four-band split
// (the vendor's Linkwitz-Riley tree, as crossover.go builds it), a compressor and a limiter on each
// band, the sum, and the full-band limiter.
//
// It runs all of a stream's channels at once, as the vendor's does: each compressor and limiter keeps
// one gain for every channel (the compressor from the mean of the channels' detected powers, the
// limiter from the largest peak across them), so a bass note on one side brings the other side's
// bass down with it rather than pulling the stereo picture apart.
//
// Inside, everything is float64 from the system gain to the full-band limiter's output: a block is
// converted once on the way in and once on the way out, rather than at every one of the crossover's
// fifteen sections per sample.
type vendorMBCL struct {
	channels int
	inGain   float64
	split    []*vendorSplit // one per channel: the filters' history is the channel's own
	comps    []*vendorComp
	lims     []*vendorLimiter
	full     *vendorLimiter

	// bands holds each band's samples, then each channel's: bands[b][c]. sum is the output per channel.
	bands [][][]float64
	sum   [][]float64

	// The compressor works in whole 1 ms blocks. A stream whose blocks are not a multiple of that
	// (the Dot's 1024) goes through a short queue: in holds what has not made a whole block yet, out
	// what has been processed and not yet handed back, per channel. Whether a stream needs it is
	// decided once, from its block size, and out then starts with one block less a sample of silence,
	// so every call can hand back as much as it took. That delays the stream by under 1 ms more; a
	// stream of whole blocks is not delayed at all.
	unit    int
	in, out [][]float32
	queued  bool

	// one and ready are the slices processN is handed and hands on, kept so a block allocates nothing.
	one, ready [][]float32
}

func newVendorMBCL(m mbcl, rate, block int) (*vendorMBCL, error) {
	return newVendorMBCLN(m, rate, block, 1)
}

// newVendorMBCLN is the compressor for a stream of the given block size and number of channels. Every
// block must then be that long.
func newVendorMBCLN(m mbcl, rate, block, channels int) (*vendorMBCL, error) {
	if channels < 1 {
		return nil, errors.New("asp: a stream has at least one channel")
	}
	if block < 1 {
		return nil, fmt.Errorf("asp: a block is %d samples", block)
	}
	if !m.PreFilterBypass {
		// Not read out yet; the Echo 2nd gen's file bypasses it.
		return nil, errPrefilter
	}
	s := &vendorMBCL{
		channels: channels,
		inGain:   dbToLinear(clampDB(m.InVol, -15, 20)),
		full:     newVendorLimiterN(m.Full.LimInVol, m.Full.LimThresh, m.Full.LimRelease, rate, channels),
		unit:     rate / 1000,
		in:       make([][]float32, channels),
		out:      make([][]float32, channels),
		sum:      make([][]float64, channels),
		one:      make([][]float32, 1),
		ready:    make([][]float32, channels),
	}
	s.queued = block%s.unit != 0
	for range channels {
		s.split = append(s.split, newVendorSplit(m.Crossovers, rate))
	}
	for _, b := range m.Bands {
		s.comps = append(s.comps, newVendorCompN(b.CompInVol, b.CompThresh, b.CompRatio, b.CompGainMin, rate, channels))
		s.lims = append(s.lims, newVendorLimiterN(b.LimInVol, b.LimThresh, b.LimRelease, rate, channels))
	}
	s.bands = make([][][]float64, len(m.Bands))
	for b := range s.bands {
		s.bands[b] = make([][]float64, channels)
	}
	s.reset()
	return s, nil
}

func (s *vendorMBCL) reset() {
	for _, sp := range s.split {
		sp.reset()
	}
	for i := range s.comps {
		s.comps[i].reset()
		s.lims[i].reset()
	}
	s.full.reset()
	for c := range s.in {
		s.in[c], s.out[c] = s.in[c][:0], s.out[c][:0]
		if s.queued {
			s.out[c] = append(s.out[c], make([]float32, s.unit-1)...)
		}
	}
}

// delay is how many samples the dynamics hold the signal back: the compressor's look-ahead, then a
// band limiter's and the full-band limiter's, which run in series, and the queue where there is one.
func (s *vendorMBCL) delay() int {
	n := s.full.ahead
	if len(s.comps) > 0 {
		if len(s.comps[0].delay) > 0 {
			n += len(s.comps[0].delay[0])
		}
		n += s.lims[0].ahead
	}
	if s.queued {
		n += s.unit - 1
	}
	return n
}

// process runs one block of a single-channel stream in place.
func (s *vendorMBCL) process(x []float32) {
	s.one[0] = x
	s.processN(s.one)
	s.one[0] = nil
}

// processN runs one block of every channel in place, through the queue where the block is not whole
// milliseconds. Every channel's block is the size the dynamics were built for.
func (s *vendorMBCL) processN(xs [][]float32) {
	if !s.queued {
		s.run(xs)
		return
	}
	for c, x := range xs {
		s.in[c] = append(s.in[c], x...)
	}
	if whole := len(s.in[0]) / s.unit * s.unit; whole > 0 {
		done := len(s.out[0])
		ready := s.ready[:len(xs)]
		for c := range xs {
			s.out[c] = append(s.out[c], s.in[c][:whole]...)
			ready[c] = s.out[c][done:]
		}
		s.run(ready)
		for c := range xs {
			s.in[c] = append(s.in[c][:0], s.in[c][whole:]...)
		}
	}
	for c, x := range xs {
		copy(x, s.out[c])
		s.out[c] = append(s.out[c][:0], s.out[c][len(x):]...)
	}
}

// grow returns b with room for n samples.
func grow(b []float64, n int) []float64 {
	if cap(b) < n {
		return make([]float64, n)
	}
	return b[:n]
}

// run processes whole milliseconds of every channel in place.
func (s *vendorMBCL) run(xs [][]float32) {
	n := len(xs[0])
	for b := range s.bands {
		for c := range xs {
			s.bands[b][c] = grow(s.bands[b][c], n)
		}
	}
	for c, x := range xs {
		s.split[c].process(x, s.inGain, s.bands, c)
	}
	for b := range s.bands {
		s.comps[b].processN(s.bands[b], s.unit)
		s.lims[b].processN(s.bands[b])
	}
	for c := range xs {
		y := grow(s.sum[c], n)
		s.sum[c] = y
		if len(s.bands) == 4 {
			b0 := s.bands[0][c][:n]
			b1 := s.bands[1][c][:n]
			b2 := s.bands[2][c][:n]
			b3 := s.bands[3][c][:n]
			for i := range y {
				y[i] = b0[i] + b1[i] + b2[i] + b3[i]
			}
		} else {
			copy(y, s.bands[0][c])
			for _, band := range s.bands[1:] {
				for i, v := range band[c][:n] {
					y[i] += v
				}
			}
		}
	}
	s.full.processN(s.sum)
	for c, x := range xs {
		y := s.sum[c][:len(x)]
		for i := range x {
			x[i] = float32(y[i])
		}
	}
}

// sos is one second-order section in transposed direct form II, its state with it, in float64: the
// vendor's tree runs these in single precision, but the reference this is checked against is double,
// and at 70 Hz a 48 kHz section's poles sit close enough to the unit circle that single precision is
// audible in the state.
type sos struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             float64
}

func (f *sos) step(x float64) float64 {
	y := f.b0*x + f.z1
	f.z1 = f.b1*x - f.a1*y + f.z2
	f.z2 = f.b2*x - f.a2*y
	return y
}

func sosOf(q *biquad) sos { return sos{b0: q.b0, b1: q.b1, b2: q.b2, a1: q.a1, a2: q.a2} }

// vendorSplit is crossover.go's tree for one channel, run sample by sample through every section in
// one pass: each band's Linkwitz-Riley halves, then the allpasses that keep the lower bands in step
// with the splits they did not go through. Each section sees the same samples in the same order as
// crossover.go's band-by-band passes, so the result is the same; only the passes over memory are fewer.
type vendorSplit struct {
	lo, hi [][2]sos
	// ap[i] holds the allpass of split i for each band below it, band order.
	ap [][]sos
	// dst is this channel's slice of each band, for the block in hand.
	dst [][]float64
}

func newVendorSplit(fc []float64, rate int) *vendorSplit {
	s := &vendorSplit{}
	for i, f := range fc {
		lo, hi := newButterworth(f, rate, false), newButterworth(f, rate, true)
		s.lo = append(s.lo, [2]sos{sosOf(lo), sosOf(lo)})
		s.hi = append(s.hi, [2]sos{sosOf(hi), sosOf(hi)})
		var aps []sos
		for range i {
			aps = append(aps, sosOf(newAllpass(f, rate)))
		}
		s.ap = append(s.ap, aps)
	}
	return s
}

func (s *vendorSplit) reset() {
	for i := range s.lo {
		for k := range 2 {
			s.lo[i][k].z1, s.lo[i][k].z2 = 0, 0
			s.hi[i][k].z1, s.hi[i][k].z2 = 0, 0
		}
		for k := range s.ap[i] {
			s.ap[i][k].z1, s.ap[i][k].z2 = 0, 0
		}
	}
}

// process splits x, gained by g, into bands[b][c].
func (s *vendorSplit) process(x []float32, g float64, bands [][][]float64, c int) {
	n := len(x)
	if len(s.dst) != len(bands) {
		s.dst = make([][]float64, len(bands))
	}
	dst := s.dst
	for b := range dst {
		dst[b] = bands[b][c][:n]
	}
	if len(s.lo) == 3 {
		s.process3(x, g, dst[0], dst[1], dst[2], dst[3])
		return
	}
	s.processAny(x, g, dst)
}

// processAny is process for any number of splits.
func (s *vendorSplit) processAny(x []float32, g float64, dst [][]float64) {
	last := dst[len(s.lo)]
	for j, in := range x {
		v := float64(in) * g
		for i := range s.lo {
			lo, hi := &s.lo[i], &s.hi[i]
			dst[i][j] = lo[1].step(lo[0].step(v))
			v = hi[1].step(hi[0].step(v))
		}
		last[j] = v
		for i := 1; i < len(s.ap); i++ {
			ap := s.ap[i]
			for b := range ap {
				d := dst[b]
				d[j] = ap[b].step(d[j])
			}
		}
	}
}

// vendorComp is one band's compressor (a gated block-power detector per channel, a hard knee on
// power in dB, and one slowly smoothed gain for all channels).
type vendorComp struct {
	gIn          float64
	threshDB     float64
	threshPow    float64
	slope        float64
	gMinDB, gMin float64

	// fast, bg and lvl are each channel's detectors; gain is the one gain they share.
	fast, bg, lvl []float64
	gain          float64
	delay         [][]float64
	front         int
}

func newVendorComp(inDB, threshDB, ratio, gainMinDB float64, rate int) *vendorComp {
	return newVendorCompN(inDB, threshDB, ratio, gainMinDB, rate, 1)
}

func newVendorCompN(inDB, threshDB, ratio, gainMinDB float64, rate, channels int) *vendorComp {
	t := clampDB(threshDB, -90, 0)
	c := &vendorComp{
		gIn:       dbToLinear(clampDB(inDB, -20, 15)),
		threshDB:  t,
		threshPow: math.Pow(10, t/10),
		slope:     1 - 1/math.Max(1, math.Min(20, ratio)),
		gMinDB:    gainMinDB,
		gMin:      dbToLinear(gainMinDB),
		fast:      make([]float64, channels),
		bg:        make([]float64, channels),
		lvl:       make([]float64, channels),
	}
	if rate == 48000 {
		for range channels {
			c.delay = append(c.delay, make([]float64, compAhead))
		}
	}
	c.reset()
	return c
}

func (c *vendorComp) reset() {
	for i := range c.lvl {
		c.fast[i], c.bg[i], c.lvl[i] = compInitLevel, compInitLevel, compInitLevel
	}
	c.gain, c.front = 1, 0
	for _, d := range c.delay {
		clear(d)
	}
}

// target is the gain the detectors' mean level asks for: none below the threshold, then the hard knee,
// no lower than gainMin.
func (c *vendorComp) target() float64 {
	var p float64
	for _, l := range c.lvl {
		p += l
	}
	p /= float64(len(c.lvl))
	if p <= c.threshPow {
		return 1
	}
	db := c.slope * (c.threshDB - 10*math.Log10(p))
	if db <= c.gMinDB {
		return c.gMin
	}
	return math.Pow(10, db/20)
}

// process compresses whole blocks of unit samples of a single channel in place.
func (c *vendorComp) process(x []float32, unit int) {
	y := make([]float64, len(x))
	for i, v := range x {
		y[i] = float64(v)
	}
	c.processN([][]float64{y}, unit)
	for i, v := range y {
		x[i] = float32(v)
	}
}

// processN compresses whole blocks of unit samples of every channel in place. The output carries the
// input gain: it is the gain times the gained input, delayed by the look-ahead.
func (c *vendorComp) processN(xs [][]float64, unit int) {
	n := len(xs[0])
	for b := 0; b+unit <= n; b += unit {
		for ch, x := range xs {
			blk := x[b : b+unit]
			var pow float64
			for i, v := range blk {
				u := v * c.gIn
				blk[i] = u
				pow += u * u
			}
			pow /= float64(unit)

			c.fast[ch] += compFast * (pow - c.fast[ch])
			if c.fast[ch] >= c.bg[ch] {
				c.bg[ch] += compBgRise * (c.fast[ch] - c.bg[ch])
			} else {
				c.bg[ch] += compBgFall * (c.fast[ch] - c.bg[ch])
			}
			if c.fast[ch] > compGate*c.bg[ch] {
				if pow > c.lvl[ch] {
					c.lvl[ch] += compAttack * (pow - c.lvl[ch])
				} else {
					c.lvl[ch] += compRelease * (pow - c.lvl[ch])
				}
			}
		}
		c.gain += compGainCo * (c.target() - c.gain)

		g := c.gain
		front := c.front
		for ch, x := range xs {
			blk := x[b : b+unit]
			if c.delay == nil {
				for i, u := range blk {
					blk[i] = g * u
				}
				continue
			}
			d, f := c.delay[ch], front
			for i, u := range blk {
				blk[i] = g * d[f]
				d[f] = u
				if f++; f == len(d) {
					f = 0
				}
			}
			c.front = f
		}
	}
}

// vendorLimiter is the vendor's look-ahead peak limiter: one gain for every channel, from the largest
// peak across them.
type vendorLimiter struct {
	gIn     float64
	ceiling float64
	ahead   int
	hold    int
	release int

	delay      [][]float64
	front      int
	gain, step float64
	held, rel  int
}

func newVendorLimiter(inDB, threshDB, releaseMS float64, rate int) *vendorLimiter {
	return newVendorLimiterN(inDB, threshDB, releaseMS, rate, 1)
}

func newVendorLimiterN(inDB, threshDB, releaseMS float64, rate, channels int) *vendorLimiter {
	rel := math.Max(limReleaseMinS, math.Min(limReleaseMaxS, releaseMS/1000))
	l := &vendorLimiter{
		gIn:     dbToLinear(clampDB(inDB, -10, 10)),
		ceiling: dbToLinear(clampDB(threshDB, -15, 0)),
		ahead:   max(int(float64(rate)*limAheadS), 1),
		hold:    int(float64(rate) * limHoldS),
		release: max(int(rel*float64(rate)), 1),
	}
	for range channels {
		l.delay = append(l.delay, make([]float64, l.ahead))
	}
	l.reset()
	return l
}

func (l *vendorLimiter) reset() {
	for _, d := range l.delay {
		clear(d)
	}
	l.front, l.gain, l.step, l.held, l.rel = 0, 1, 0, 0, 0
}

// process limits a single channel in place.
func (l *vendorLimiter) process(x []float32) {
	y := make([]float64, len(x))
	for i, v := range x {
		y[i] = float64(v)
	}
	l.processN([][]float64{y})
	for i, v := range y {
		x[i] = float32(v)
	}
}

// processN limits every channel in place. Each sample enters its channel's delay line at the gain then
// in force; a peak over the ceiling on any channel brings the shared gain down by exactly what it asks,
// and the samples already waiting on every channel are scaled by a straight line from that same factor
// at the newest to nearly nothing at the oldest, so the peak leaves at the ceiling and the reduction
// fades in over the look-ahead. Then the gain holds, and comes back to unity in a straight line over the
// release.
func (l *vendorLimiter) processN(xs [][]float64) {
	if len(xs) == 1 {
		l.process1(xs[0])
		return
	}
	n := l.ahead
	k := l.gIn
	for i := range xs[0] {
		var peak float64
		g := l.gain * k
		for c, x := range xs {
			d := l.delay[c]
			v := x[i] * g
			x[i] = d[l.front]
			d[l.front] = v
			if a := math.Abs(v); a > peak {
				peak = a
			}
		}

		if peak > l.ceiling {
			r := l.ceiling / peak
			l.gain *= r
			step := (1 - r) / float64(n)
			for _, d := range l.delay {
				// From the newest sample back to the oldest: down from front to the start of the
				// ring, then down from its end to just past front. Two plain runs, no wrap to test.
				f := r
				for j := l.front; j >= 0; j-- {
					d[j] *= f
					f += step
				}
				for j := n - 1; j > l.front; j-- {
					d[j] *= f
					f += step
				}
			}
			l.held, l.rel = 1, 0
			l.step = (1 - l.gain) / float64(l.release)
		} else if l.held >= 1 {
			if l.held >= l.hold {
				l.held, l.rel = 0, 1
				l.gain += l.step
			} else {
				l.held++
			}
		} else if l.rel > 0 {
			l.gain += l.step
			if l.rel >= l.release {
				l.rel, l.gain, l.step = 0, 1, 0
			} else {
				l.rel++
			}
		}
		if l.front++; l.front == n {
			l.front = 0
		}
	}
}

// process1 is processN for a single channel, which is how the Echo 2nd gen plays its one driver: the
// same steps, with the state held in locals for the length of the block rather than read and written
// back through the limiter on every sample.
func (l *vendorLimiter) process1(x []float64) {
	d := l.delay[0]
	n := len(d)
	front, gain, step, held, rel := l.front, l.gain, l.step, l.held, l.rel
	k, ceiling, hold, release := l.gIn, l.ceiling, l.hold, l.release
	i := 0
	for i < len(x) {
		end := i + (n - front)
		if end > len(x) {
			end = len(x)
		}
		if held == 0 && rel == 0 {
			// When idle, gain is exact 1.0, so in*1.0*k == in*k bit-for-bit.
			for i < end {
				v := x[i] * k
				x[i] = d[front]
				d[front] = v
				if v > ceiling || v < -ceiling {
					peak := v
					if peak < 0 {
						peak = -peak
					}
					r := ceiling / peak
					gain *= r
					ramp := (1 - r) / float64(n)
					f := r
					for j := front; j >= 0; j-- {
						d[j] *= f
						f += ramp
					}
					for j := n - 1; j > front; j-- {
						d[j] *= f
						f += ramp
					}
					held, rel = 1, 0
					step = (1 - gain) / float64(release)
					front++
					i++
					break
				}
				front++
				i++
			}
			if front == n {
				front = 0
			}
			continue
		}
		for i < end {
			v := x[i] * gain * k
			x[i] = d[front]
			d[front] = v

			if v > ceiling || v < -ceiling {
				peak := v
				if peak < 0 {
					peak = -peak
				}
				r := ceiling / peak
				gain *= r
				ramp := (1 - r) / float64(n)
				f := r
				for j := front; j >= 0; j-- {
					d[j] *= f
					f += ramp
				}
				for j := n - 1; j > front; j-- {
					d[j] *= f
					f += ramp
				}
				held, rel = 1, 0
				step = (1 - gain) / float64(release)
			} else if held >= 1 {
				if held >= hold {
					held, rel = 0, 1
					gain += step
				} else {
					held++
				}
			} else if rel > 0 {
				gain += step
				if rel >= release {
					rel, gain, step = 0, 1, 0
				} else {
					rel++
				}
				if rel == 0 {
					front++
					i++
					break
				}
			}
			front++
			i++
		}
		if front == n {
			front = 0
		}
	}
	l.front, l.gain, l.step, l.held, l.rel = front, gain, step, held, rel
}

// sosLR4GainTo runs an identical Butterworth pair (s[0], s[1]) over x*g into dst, holding
// coefficients and state in locals so every variable stays in VFP registers on 32-bit ARM.
func sosLR4GainTo(s *[2]sos, dst []float64, x []float32, g float64) {
	n := len(x)
	if n == 0 {
		return
	}
	b0, b1, b2, a1, a2 := s[0].b0, s[0].b1, s[0].b2, s[0].a1, s[0].a2
	z1a, z2a := s[0].z1, s[0].z2
	z1b, z2b := s[1].z1, s[1].z2
	dst = dst[:n]
	for j, in := range x {
		v := float64(in) * g
		y1 := b0*v + z1a
		z1a = b1*v - a1*y1 + z2a
		z2a = b2*v - a2*y1
		y2 := b0*y1 + z1b
		z1b = b1*y1 - a1*y2 + z2b
		z2b = b2*y1 - a2*y2
		dst[j] = y2
	}
	s[0].z1, s[0].z2 = z1a, z2a
	s[1].z1, s[1].z2 = z1b, z2b
}

// sosLR4To runs an identical Butterworth pair (s[0], s[1]) over src into dst (may alias src).
func sosLR4To(s *[2]sos, dst, src []float64) {
	n := len(src)
	if n == 0 {
		return
	}
	b0, b1, b2, a1, a2 := s[0].b0, s[0].b1, s[0].b2, s[0].a1, s[0].a2
	z1a, z2a := s[0].z1, s[0].z2
	z1b, z2b := s[1].z1, s[1].z2
	dst = dst[:n]
	src = src[:n]
	for j, v := range src {
		y1 := b0*v + z1a
		z1a = b1*v - a1*y1 + z2a
		z2a = b2*v - a2*y1
		y2 := b0*y1 + z1b
		z1b = b1*y1 - a1*y2 + z2b
		z2b = b2*y1 - a2*y2
		dst[j] = y2
	}
	s[0].z1, s[0].z2 = z1a, z2a
	s[1].z1, s[1].z2 = z1b, z2b
}

// sosRun runs one second-order section in place with coefficients and state held in locals.
func sosRun(f *sos, x []float64) {
	b0, b1, b2, a1, a2 := f.b0, f.b1, f.b2, f.a1, f.a2
	z1, z2 := f.z1, f.z2
	for j, v := range x {
		y := b0*v + z1
		z1 = b1*v - a1*y + z2
		z2 = b2*v - a2*y
		x[j] = y
	}
	f.z1, f.z2 = z1, z2
}

// sosPairRun runs two second-order sections in series over x in one pass with locals in registers.
func sosPairRun(a, b *sos, x []float64) {
	ab0, ab1, ab2, aa1, aa2 := a.b0, a.b1, a.b2, a.a1, a.a2
	az1, az2 := a.z1, a.z2
	bb0, bb1, bb2, ba1, ba2 := b.b0, b.b1, b.b2, b.a1, b.a2
	bz1, bz2 := b.z1, b.z2
	for j, v := range x {
		y1 := ab0*v + az1
		az1 = ab1*v - aa1*y1 + az2
		az2 = ab2*v - aa2*y1
		y2 := bb0*y1 + bz1
		bz1 = bb1*y1 - ba1*y2 + bz2
		bz2 = bb2*y1 - ba2*y2
		x[j] = y2
	}
	a.z1, a.z2 = az1, az2
	b.z1, b.z2 = bz1, bz2
}

// process3Band runs the four-band split band-by-band so each identical Butterworth pair keeps its
// coefficients and delay state in FP registers without spilling on in-order ARM cores (both 32-bit
// ARMv7 and 64-bit Cortex-A55).
func (s *vendorSplit) process3Band(x []float32, g float64, b0, b1, b2, b3 []float64) {
	n := len(x)
	b0, b1, b2, b3 = b0[:n], b1[:n], b2[:n], b3[:n]
	sosLR4GainTo(&s.lo[0], b0, x, g)
	sosLR4GainTo(&s.hi[0], b3, x, g)
	sosLR4To(&s.lo[1], b1, b3)
	sosLR4To(&s.hi[1], b3, b3)
	sosLR4To(&s.lo[2], b2, b3)
	sosLR4To(&s.hi[2], b3, b3)
	sosPairRun(&s.ap[1][0], &s.ap[2][0], b0)
	sosRun(&s.ap[2][1], b1)
}

// process3Interleaved runs the four-band split per sample so wide out-of-order cores (amd64) can
// overlap independent band chains in parallel.
func (s *vendorSplit) process3Interleaved(x []float32, g float64, b0, b1, b2, b3 []float64) {
	l0, h0 := &s.lo[0], &s.hi[0]
	l1, h1 := &s.lo[1], &s.hi[1]
	l2, h2 := &s.lo[2], &s.hi[2]
	a10 := &s.ap[1][0]
	a20, a21 := &s.ap[2][0], &s.ap[2][1]
	b0, b1, b2, b3 = b0[:len(x)], b1[:len(x)], b2[:len(x)], b3[:len(x)]
	for j, in := range x {
		v := float64(in) * g
		w0 := l0[1].step(l0[0].step(v))
		v = h0[1].step(h0[0].step(v))
		w1 := l1[1].step(l1[0].step(v))
		v = h1[1].step(h1[0].step(v))
		b2[j] = l2[1].step(l2[0].step(v))
		b3[j] = h2[1].step(h2[0].step(v))
		b0[j] = a20.step(a10.step(w0))
		b1[j] = a21.step(w1)
	}
}
