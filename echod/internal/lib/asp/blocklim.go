package asp

import (
	"math"
)

// The Echo Dot 5th gen's limiters as the stock image runs them (Set.VendorDynamics on the cannoli set):
// limited (iir.go) is a design of ours around the same AFE.cfg sections; this is the vendor's
// behavior, read out of its library. Both limiters there work on whole frames of 384 samples, keep
// one gain for every channel they are given, and see the whole frame before they let any of it out:
//
//   - A frame's gain is fixed by its peak, so the frame and the look-ahead before it are turned down
//     together. The look-ahead's samples ramp from the old gain to the new one, linearly; nothing
//     after that needs clipping.
//   - After a peak the gain holds for whole frames (the hold time rounded to frames), then releases
//     as a one-pole towards the lowest gain any held frame asked for.
//   - With the excursion limiter on (the Echo Dot 4th gen's full-band one) each channel's frame also
//     goes through the driver's model, two biquads from what is played to where the cone is, and the
//     frame's gain is the lower of the peak's and the one that brings the model's largest sample to
//     the travel allowed. That gain comes of the frame alone, so travel the end of one frame causes in
//     the next is not seen coming: on bass that starts or changes quickly the cone ends a few percent
//     past the threshold, which the file's threshold keeps a margin for.
//
// The multiband limiter puts the crossover's four bands (the radar's tree, crossover.go) through one
// such limiter each and sums them; the full-band limiter follows. The volume and the temperature
// lower the ceilings as limited does (ceilingsFor).

// vendorFrame is the vendor's processing frame: 8 ms at 48 kHz.
const vendorFrame = 384

// blockMargin keeps a limited frame a hair under its ceiling: float32 0x3f7ffffe.
const blockMargin = float32(0.99999988)

// blockRelease is how far a release has come in its release time: 63 %, a one-pole's time constant.
const blockRelease = 0.37

// blockLimiter is one of the vendor's frame limiters over a fixed number of channels.
type blockLimiter struct {
	n, ahead, hold int
	in, ceiling    float32
	alpha, invL    float32

	// delay holds each channel's look-ahead: the end of the last frame, which leaves at the start of
	// the next one.
	delay [][]float32
	gain  float32
	// floor is the gain a release is heading for; held counts the frames held since the last peak.
	floor float32
	held  int
	// ring holds the gain each of the last hold+1 frames asked for, at the next one to write.
	ring []float32
	at   int

	tail, gains []float32

	// model is the driver's, one per channel, where the excursion limiter is on (drive), and reach its
	// output at the travel allowed.
	model [][2]df2
	reach float32
}

// df2 is one of the driver model's biquads as the vendor's library runs it: direct form II in single
// precision.
type df2 struct {
	a1, a2, b0, b1, b2 float32
	w1, w2             float32
}

func (f *df2) step(x float32) float32 {
	w := x - float32(f.a1*f.w1) - float32(f.a2*f.w2)
	y := float32(f.b0*w) + float32(f.b1*f.w1) + float32(f.b2*f.w2)
	f.w2, f.w1 = f.w1, w
	return y
}

// drive turns the excursion limiter on: m1 and m2 are the driver's model (a1, a2, b0, b1, b2 at
// 48 kHz), and the model's output at the travel allowed is the threshold over the full scale, both
// in millimeters, divided in single precision as the vendor's library does.
func (l *blockLimiter) drive(m1, m2 []float64, thresholdMM, fullScaleMM float64) {
	bq := func(m []float64) df2 {
		return df2{a1: float32(m[0]), a2: float32(m[1]), b0: float32(m[2]), b1: float32(m[3]), b2: float32(m[4])}
	}
	l.model = make([][2]df2, len(l.delay))
	for c := range l.model {
		l.model[c] = [2]df2{bq(m1), bq(m2)}
	}
	l.reach = float32(thresholdMM) / float32(fullScaleMM)
}

// newBlockLimiter takes the file's settings as the vendor's library does: the input gain and the
// ceiling within their ranges, the look-ahead from 0.5 to 2 ms, the hold up to 200 ms in whole frames,
// and the release as given.
func newBlockLimiter(channels, frame, rate int, inDB, threshDB, aheadMS, holdMS, releaseMS float64) *blockLimiter {
	fs := float32(rate)
	la := 0.002
	if aheadMS <= 2 {
		la = math.Max(aheadMS, 0.5) * 0.001
	}
	ahead := max(1, min(int(float32(la)*fs), frame))
	hold := math.Min(math.Max(holdMS, 0), 200)
	frames := int(float32(float32(hold)*fs*float32(0.001))/float32(frame) + 0.5)
	d := float32(releaseMS) * float32(0.001) * fs
	alpha := float32(0)
	if d > 0 {
		alpha = float32(math.Pow(blockRelease, float64(1/d)))
	}
	l := &blockLimiter{
		n:     frame,
		ahead: ahead,
		hold:  frames,
		in:    min(max(float32(dbToLinear(inDB)), 0.000630957366), 3.1622777),
		alpha: alpha,
		invL:  1 / float32(ahead),
		ring:  make([]float32, frames+1),
		tail:  make([]float32, ahead),
		gains: make([]float32, frame),
	}
	for range channels {
		l.delay = append(l.delay, make([]float32, ahead))
	}
	l.setCeiling(threshDB)
	l.reset()
	return l
}

// setCeiling moves the ceiling, within the vendor's -30 to 0 dB; the gain follows from the next frame.
func (l *blockLimiter) setCeiling(db float64) {
	l.ceiling = min(max(float32(dbToLinear(db)), 0.031622775), 1)
}

func (l *blockLimiter) reset() {
	for _, d := range l.delay {
		clear(d)
	}
	l.gain, l.floor, l.held, l.at = 1, 1, l.hold, 0
	for i := range l.ring {
		l.ring[i] = 1
	}
	for c := range l.model {
		for i := range l.model[c] {
			l.model[c][i].w1, l.model[c][i].w2 = 0, 0
		}
	}
}

// frame limits one frame of every channel in place; each is the frame long. What comes out is what
// went in a look-ahead earlier.
func (l *blockLimiter) frame(xs [][]float32) {
	n, la := l.n, l.ahead
	var peak float32
	for _, x := range xs {
		for _, v := range x[:n] {
			if v < 0 {
				v = -v
			}
			if v > peak {
				peak = v
			}
		}
	}
	p := float32(peak * l.in)
	want := float32(1)
	if p > l.ceiling {
		want = float32(l.ceiling*blockMargin) / p
	}
	if l.model != nil {
		var far float32
		for c, x := range xs {
			m := &l.model[c]
			for _, v := range x[:n] {
				d := m[1].step(m[0].step(v))
				far = max(far, d, -d)
			}
		}
		if f := float32(far * l.in); f > l.reach {
			want = min(want, float32(l.reach*blockMargin)/f)
		}
	}
	l.ring[l.at] = want
	l.at = (l.at + 1) % len(l.ring)

	g := l.gain
	gains := l.gains[:n]
	unity := false
	switch {
	case want == 1 && g == 1:
		if l.in == 1 {
			unity = true
		} else {
			for i := range gains {
				gains[i] = l.in
			}
		}
	case want <= g:
		// Attack: down to what this frame wants across the look-ahead, and there for the frame.
		step := float32((g - want) * l.invL)
		for i := range la {
			g = float32(g - step)
			gains[i] = float32(g * l.in)
		}
		k := float32(want * l.in)
		for i := la; i < n; i++ {
			gains[i] = k
		}
		l.gain, l.floor, l.held = want, want, 0
	case l.held < l.hold:
		k := float32(g * l.in)
		for i := range gains {
			gains[i] = k
		}
		l.held++
	default:
		// Release: the look-ahead heads for the lower of the last floor and this frame, the rest for
		// the lowest gain still held.
		a, b := l.alpha, 1-l.alpha
		m := l.floor
		if want < m {
			m = want
		}
		for i := range la {
			g = float32(a*g) + float32(b*m)
			gains[i] = float32(g * l.in)
		}
		m = 1
		for _, r := range l.ring {
			if r < m {
				m = r
			}
		}
		l.floor = m
		for i := la; i < n; i++ {
			g = float32(a*g) + float32(b*m)
			gains[i] = float32(g * l.in)
		}
		l.gain = g
	}

	for c, x := range xs {
		x = x[:n]
		d := l.delay[c]
		copy(l.tail, x[n-la:n])
		copy(x[la:n], x[:n-la])
		copy(x[:la], d)
		copy(d, l.tail)
		if !unity {
			for i, gv := range gains {
				x[i] *= gv
			}
		}
	}
}

// blockDyn is the vendor's multiband limiter and the full-band one after it, over a fixed number of
// channels that share every gain, with the volume and thermal ceilings of limited.
type blockDyn struct {
	split []*crossover // one per channel: the filters are per channel, only the gains are shared
	bands []*blockLimiter
	full  *blockLimiter
	work  [][][]float32 // band, channel, frame
	view  [][]float32   // one channel's bands, for the crossover
	ch    int

	ceil ceilings

	// frames is the re-framing around the vendor's 384-sample frames, for a stream whose block is
	// not a multiple of them; a pass-through where it is.
	frames *reframer
}

func newBlockDyn(l limits, rate, channels, block int) *blockDyn {
	m, f := l.Multiband, l.Fullband
	d := &blockDyn{
		full: newBlockLimiter(channels, vendorFrame, rate, f.InputDB, f.ThresholdDB, f.LookAheadMs, f.HoldMs,
			f.ReleaseMs),
		ch:   channels,
		ceil: newCeilings(l),
	}
	if f.Excursion {
		d.full.drive(f.Model1, f.Model2, f.ThresholdMM, f.FullScaleMM)
	}
	for range channels {
		d.split = append(d.split, newCrossover32(vendorCrossovers(m.Crossovers), rate))
	}
	for i := range m.NumBands {
		in, hold := 0.0, 0.0
		if len(m.InputDB) > 0 {
			in = m.InputDB[i]
		}
		if len(m.HoldMs) > 0 {
			hold = m.HoldMs[i]
		}
		d.bands = append(d.bands, newBlockLimiter(channels, vendorFrame, rate, in, m.ThresholdDB[i],
			m.LookAheadMs, hold, m.ReleaseMs[i]))
		work := make([][]float32, channels)
		for c := range work {
			work[c] = make([]float32, vendorFrame)
		}
		d.work = append(d.work, work)
	}
	d.view = make([][]float32, len(d.bands))
	d.frames = newReframer(channels, vendorFrame, block)
	d.apply()
	return d
}

// vendorCrossovers are the crossover frequencies as the vendor's filter bank takes them: whole hertz,
// the first within 70 to 350, the second and third replaced by 165 and 2250 when out of 150 to 1750
// and 750 to 7500.
func vendorCrossovers(fc []float64) []float64 {
	out := make([]float64, len(fc))
	for i, f := range fc {
		v := float64(int(f))
		switch i {
		case 0:
			v = math.Min(math.Max(v, 70), 350)
		case 1:
			if v < 150 || v > 1750 {
				v = 165
			}
		case 2:
			if v < 750 || v > 7500 {
				v = 2250
			}
		}
		out[i] = v
	}
	return out
}

func (d *blockDyn) volume(level int) {
	if d.ceil.volume(level) {
		d.apply()
	}
}

func (d *blockDyn) throttle(state int) {
	if d.ceil.throttle(state) {
		d.apply()
	}
}

func (d *blockDyn) apply() {
	full, bands := d.ceil.dB()
	d.full.setCeiling(full)
	for i, b := range d.bands {
		b.setCeiling(bands[i])
	}
}

func (d *blockDyn) reset() {
	for _, s := range d.split {
		s.reset()
	}
	for _, b := range d.bands {
		b.reset()
	}
	d.full.reset()
	d.frames.reset()
}

func (d *blockDyn) process(x []float32) { d.processN([][]float32{x}) }

func (d *blockDyn) delay(int) int {
	n := d.frames.delay + d.full.ahead
	if len(d.bands) > 0 {
		n += d.bands[0].ahead
	}
	return n
}

func (d *blockDyn) processN(xs [][]float32) { d.frames.run(xs, d.frame) }

// frame runs one vendor frame of every channel in place.
func (d *blockDyn) frame(xs [][]float32) {
	for c, x := range xs {
		for b := range d.bands {
			d.view[b] = d.work[b][c]
		}
		d.split[c].process(x, d.view)
	}
	for b, l := range d.bands {
		l.frame(d.work[b])
	}
	if len(d.bands) == 4 {
		for c, x := range xs {
			n := len(x)
			b0 := d.work[0][c][:n]
			b1 := d.work[1][c][:n]
			b2 := d.work[2][c][:n]
			b3 := d.work[3][c][:n]
			for i := range x {
				x[i] = b0[i] + b1[i] + b2[i] + b3[i]
			}
		}
	} else {
		for c, x := range xs {
			for i := range x {
				var sum float32
				for b := range d.bands {
					sum += d.work[b][c][i]
				}
				x[i] = sum
			}
		}
	}
	d.full.frame(xs)
}

// reframer runs a stream in frames of its own, whatever block the stream comes in: a block that is a
// multiple of the frame goes straight through, anything else comes out a fixed delay later, the frame
// less the largest step both share (256 samples for 1024 against 384).
type reframer struct {
	frame, delay int
	in, out      [][]float32 // per channel, queued samples
	view         [][]float32
}

func newReframer(channels, frame, block int) *reframer {
	r := &reframer{frame: frame}
	if block%frame != 0 {
		r.delay = frame - gcd(block, frame)
	}
	for range channels {
		r.in = append(r.in, make([]float32, 0, block+frame))
		r.out = append(r.out, make([]float32, 0, block+2*frame))
	}
	r.view = make([][]float32, channels)
	r.reset()
	return r
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func (r *reframer) reset() {
	for c := range r.in {
		r.in[c] = r.in[c][:0]
		r.out[c] = append(r.out[c][:0], make([]float32, r.delay)...)
	}
}

// run passes xs through f in frames, in place.
func (r *reframer) run(xs [][]float32, f func([][]float32)) {
	n := len(xs[0])
	if r.delay == 0 && n%r.frame == 0 && len(r.in[0]) == 0 {
		for k := 0; k < n; k += r.frame {
			for c, x := range xs {
				r.view[c] = x[k : k+r.frame]
			}
			f(r.view)
		}
		return
	}
	for c, x := range xs {
		r.in[c] = append(r.in[c], x...)
	}
	for len(r.in[0]) >= r.frame {
		for c := range xs {
			r.view[c] = r.in[c][:r.frame]
		}
		f(r.view)
		for c := range xs {
			r.out[c] = append(r.out[c], r.in[c][:r.frame]...)
			r.in[c] = append(r.in[c][:0], r.in[c][r.frame:]...)
		}
	}
	for c, x := range xs {
		copy(x, r.out[c][:n])
		r.out[c] = append(r.out[c][:0], r.out[c][n:]...)
	}
}

// newCrossover32 is newCrossover with every section's coefficients rounded to float32, as the vendor's
// filter bank stores them: at a 200 Hz split that alone moves the bands by -80 dB.
func newCrossover32(fc []float64, rate int) *crossover {
	c := newCrossover(fc, rate)
	r := func(f *biquad) {
		f.b0, f.b1, f.b2 = float64(float32(f.b0)), float64(float32(f.b1)), float64(float32(f.b2))
		f.a1, f.a2 = float64(float32(f.a1)), float64(float32(f.a2))
	}
	for _, s := range c.splits {
		for _, f := range []*biquad{s.low.a, s.low.b, s.high.a, s.high.b} {
			r(f)
		}
		for _, f := range s.allpass {
			r(f)
		}
	}
	return c
}

// ceilingsDB are the limiters' ceilings in dB, full band first, for the tests.
func (d *blockDyn) ceilingsDB() []float64 {
	db := func(l *blockLimiter) float64 { return 20 * math.Log10(float64(l.ceiling)) }
	out := []float64{db(d.full)}
	for _, l := range d.bands {
		out = append(out, db(l))
	}
	return out
}
