package asp

import "math"

// PlainTone is the listener's Bass and Treble, and an add-on's peaking filters, on a board that plays
// without a vendor tuning (#1339). There they have no chain to be a stage of, so this is the whole of
// it: the same shelves, over the one signal the speaker gets, and a limiter after them, since nothing
// downstream holds a boost.
//
// It adds no delay: the limiter sees peaks coming within the block it is given, rather than by holding
// samples back. Flat, it does nothing at all and the block goes out as it came. A change of tone fades
// across one block, from what the old tone made of it to what the new one does.
type PlainTone struct {
	// cur plays now and next is the spare a change is built in; the two swap. on is the tone playing, flat
	// when cur stands aside, and was a change's old side.
	cur, next *plainStage
	on        Tone
	was       []float32
}

// plainStage is one tone with its own filter history and limiter.
type plainStage struct {
	tone *tone
	lim  inPlaceLimiter
}

const (
	// plainAttack is how long the limiter's gain takes to come all the way down, and plainRelease how
	// slowly it goes back up: slow against a bass note, so the gain does not follow its waveform.
	plainAttack  = 0.005
	plainRelease = 0.200
)

// NewPlainTone is a flat tone stage for blocks of up to block samples at rate, whose output never
// passes ceiling, a share of full scale.
func NewPlainTone(block, rate int, ceiling float64) *PlainTone {
	stage := func() *plainStage {
		return &plainStage{
			tone: newTone(Tone{}, rate),
			lim: inPlaceLimiter{
				ceiling: ceiling,
				gain:    1,
				attack:  1 / (plainAttack * float64(rate)),
				release: 1 - math.Exp(-1/(plainRelease*float64(rate))),
				need:    make([]float64, block),
			},
		}
	}
	return &PlainTone{cur: stage(), next: stage(), was: make([]float32, block)}
}

// Active is whether a block has to go through Process for want: false is a flat tone with nothing left
// to fade from, whose block goes out untouched.
func (p *PlainTone) Active(want Tone) bool { return !p.on.Flat() || !want.Flat() }

// Settle takes want at once and forgets what was playing, for when nothing is.
func (p *PlainTone) Settle(want Tone) {
	if want != p.on {
		p.cur.tone.set(want)
		p.on = want
	}
	p.cur.reset()
}

// Process plays x in the tone want. dry is the same block as it goes out with no tone at all, which is
// what a fade to or from flat fades to or from.
func (p *PlainTone) Process(x, dry []float32, want Tone) {
	if want == p.on {
		if want.Flat() {
			copy(x, dry)
			return
		}
		p.cur.process(x)
		return
	}
	was := p.was[:len(x)]
	if p.on.Flat() {
		copy(was, dry)
	} else {
		copy(was, x)
		p.cur.process(was)
	}
	if want.Flat() {
		copy(x, dry)
	} else {
		p.next.reset()
		p.next.tone.set(want)
		p.next.process(x)
	}
	p.cur, p.next, p.on = p.next, p.cur, want
	for i, to := range x {
		k := float32(i+1) / float32(len(x))
		x[i] = was[i]*(1-k) + to*k
	}
}

func (s *plainStage) reset() {
	s.tone.reset()
	s.lim.gain = 1
}

func (s *plainStage) process(x []float32) {
	s.tone.process(x)
	s.lim.process(x)
}

// inPlaceLimiter holds a block under ceiling by turning it down rather than by bending the waveform, and
// lets it out undelayed (the vendor's blockLimiter holds a look-ahead back). The gain is on its way down
// before a peak arrives, as far as the block shows it coming; a peak at the very start of one is met at
// once.
type inPlaceLimiter struct {
	ceiling         float64
	gain            float64
	attack, release float64 // per sample
	need            []float64
}

func (l *inPlaceLimiter) process(x []float32) {
	var peak float32
	for _, v := range x {
		peak = max(peak, v, -v)
	}
	if float64(peak) <= l.ceiling && l.gain == 1 {
		return
	}
	need := l.need[:len(x)]
	g := 1.0
	for i := len(x) - 1; i >= 0; i-- {
		g = min(1, g+l.attack)
		if a := math.Abs(float64(x[i])); a > l.ceiling {
			g = min(g, l.ceiling/a)
		}
		need[i] = g
	}
	g = l.gain
	for i, v := range x {
		g = min(g+(1-g)*l.release, need[i])
		// The gain is already enough; this only catches what rounding leaves.
		x[i] = float32(max(-l.ceiling, min(l.ceiling, float64(v)*g)))
	}
	if g > 1-1e-4 {
		g = 1
	}
	l.gain = g
}
