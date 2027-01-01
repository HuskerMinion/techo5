package asp

import "math"

// The listener's own tone control, which the vendor's chain has as "UserEQ" and we did not.
//
// The tuning is Amazon's judgment about the driver, and it is a strong one: on the Show it puts the
// low end some sixteen decibels above the mids, because the speaker on its own is thin. That is the
// right starting point and the wrong finishing point for a room somebody actually sits in, and
// without a control the only choices are the vendor's tuning or none at all — which is a choice
// between too much bass and none.
//
// So: two shelves, off by default, in front of the tuning rather than after it. In front, because a
// listener who turns the bass down should be asking the compressor for less as well as hearing less;
// after it, the low band's protection would already have run at the level the shelf just took away,
// which is work done for nothing and, at the top of the dial, excursion asked of the driver for
// nothing.
const (
	// bassHinge and trebleHinge are where each shelf turns. The bass hinge sits above the tuning's
	// lift so the control moves what somebody means by "bass"; the treble hinge is in the air rather
	// than the presence region, so turning it down softens without dulling speech.
	bassHinge   = 250.0
	trebleHinge = 4000.0

	// ToneRange bounds either shelf in dB. Wide enough to be worth having, narrow enough that nobody
	// can put the driver somewhere the tuning was not designed for.
	ToneRange = 6.0

	// speechHinge is where Clearer speech's shelf turns: above the tuning's 125-400 Hz lift, so the
	// whole of it comes down and the voice above it does not.
	speechHinge = 400.0

	// SpeechCut is that shelf's gain in dB while words play with Clearer speech on. The Dot's tuning
	// lifts the low band so far that its compressor holds that band near its ceiling on speech
	// (techo5-dot#25): music wants the lift, a voice gets boom and buzz from it, and the band's
	// headroom goes to the boom rather than the words.
	SpeechCut = -9.0

	// MaxTonePeaks is the most peaking filters an add-on may add after the listener's Bass and
	// Treble (sound.tone, #927). Fixed-size so Tone stays comparable by value on the speaker's write
	// loop without allocations.
	MaxTonePeaks = 5

	// TonePeakMinFreq, TonePeakMaxFreq, TonePeakMinQ and TonePeakMaxQ bound each add-on peaking
	// filter's center frequency (Hz) and Q factor (sound.tone, #927). Its gain shares ToneRange (±6 dB).
	TonePeakMinFreq = 40.0
	TonePeakMaxFreq = 16000.0
	TonePeakMinQ    = 0.3
	TonePeakMaxQ    = 8.0
)

// Peak is one peaking filter in the listener's tone stage, applied after Bass and Treble
// (sound.tone, #927). A zero GainDB (or zero FreqHz/Q) is flat and skipped once settled.
type Peak struct {
	FreqHz float64
	GainDB float64
	Q      float64
}

func (p Peak) active() bool {
	return p.GainDB != 0 && p.FreqHz > 0 && p.Q > 0
}

func (p Peak) clamped() Peak {
	if math.IsNaN(p.FreqHz) || math.IsInf(p.FreqHz, 0) ||
		math.IsNaN(p.GainDB) || math.IsInf(p.GainDB, 0) ||
		math.IsNaN(p.Q) || math.IsInf(p.Q, 0) ||
		!p.active() {
		return Peak{}
	}
	return Peak{
		FreqHz: math.Max(TonePeakMinFreq, math.Min(TonePeakMaxFreq, p.FreqHz)),
		GainDB: math.Max(-ToneRange, math.Min(ToneRange, p.GainDB)),
		Q:      math.Max(TonePeakMinQ, math.Min(TonePeakMaxQ, p.Q)),
	}
}

// Tone is a pair of shelf gains in dB, zero for the tuning as the vendor left it, Speech, the
// Clearer speech shelf's gain (SpeechCut while words play, otherwise zero), and Peaks, up to
// MaxTonePeaks peaking filters applied right after Bass and Treble (sound.tone, #927).
type Tone struct {
	Bass, Treble, Speech float64
	Peaks                [MaxTonePeaks]Peak
}

// Flat is a tone control that does nothing, which is what a device nobody has touched has.
func (t Tone) Flat() bool {
	if t.Bass != 0 || t.Treble != 0 || t.Speech != 0 {
		return false
	}
	for _, p := range t.Peaks {
		if p.active() {
			return false
		}
	}
	return true
}

// clamped keeps a stored value inside what the control offers, so a configuration written by hand
// cannot ask for something the driver was never meant to do.
func (t Tone) clamped() Tone {
	out := Tone{
		Bass:   math.Max(-ToneRange, math.Min(ToneRange, t.Bass)),
		Treble: math.Max(-ToneRange, math.Min(ToneRange, t.Treble)),
		Speech: math.Max(SpeechCut, math.Min(0, t.Speech)),
	}
	for i, p := range t.Peaks {
		out.Peaks[i] = p.clamped()
	}
	return out
}

// tone is the running state: always the same sections in the same order, so a change of tone
// redesigns them in place and keeps their history, as the vendor's user EQ does. A section at 0 dB is
// the identity; once its history has died away it is skipped.
//
// peaks holds the add-on's peaking filters (sound.tone, #927) apart from filters so the vendor user
// EQ's section count stays exact and peaks always run right after Bass and Treble (or the vendor's
// user EQ) on every tuning.
type tone struct {
	filters  []*biquad
	flat     []bool
	peaks    [MaxTonePeaks]*biquad
	peakFlat [MaxTonePeaks]bool
	user     *userEQ // nil for TECHO5's own shelves
	rate     int
	run      []*biquad
}

// toneSettled is how small a flat section's history has to be to count as gone: far under what a
// float32 sample resolves.
const toneSettled = 1e-15

// newTone is TECHO5's own control: a bass shelf, a treble shelf and Clearer speech's shelf.
func newTone(t Tone, rate int) *tone { return newToneOf(nil, 3, t, rate) }

// newUserTone is the vendor's user EQ instead (usereq.go), for a tuning that has one: Bass and Treble
// as levels of its first and last band, any band between them flat. Clearer speech is TECHO5's, not
// the vendor's, and stays a shelf of its own after the user EQ, where newTone puts it too.
func newUserTone(t Tone, u *userEQ, rate int) *tone { return newToneOf(u, u.sections()+1, t, rate) }

// newUserLevels is the user EQ at one level per band, then Clearer speech, used by tests.
func newUserLevels(levels []int, speech float64, u *userEQ, rate int) *tone {
	n := u.sections() + 1
	s := &tone{user: u, rate: rate, flat: make([]bool, n)}
	for range n {
		s.filters = append(s.filters, &biquad{})
	}
	for i := range MaxTonePeaks {
		s.peaks[i] = &biquad{b0: 1}
		s.peakFlat[i] = true
	}
	k := 0
	u.design(levels, rate, func(d *biquad, flat bool) {
		s.design(k, d, flat)
		k++
	})
	s.design(k, newShelf(speechHinge, speech, rate, false), speech == 0)
	return s
}

func newToneOf(u *userEQ, n int, t Tone, rate int) *tone {
	s := &tone{user: u, rate: rate, flat: make([]bool, n)}
	for range n {
		s.filters = append(s.filters, &biquad{})
	}
	for i := range MaxTonePeaks {
		s.peaks[i] = &biquad{b0: 1}
		s.peakFlat[i] = true
	}
	s.set(t)
	return s
}

// set designs every section for t and keeps their history.
func (s *tone) set(t Tone) {
	t = t.clamped()
	k := 0
	if u := s.user; u == nil {
		s.design(0, newShelf(bassHinge, t.Bass, s.rate, false), t.Bass == 0)
		s.design(1, newShelf(trebleHinge, t.Treble, s.rate, true), t.Treble == 0)
		k = 2
	} else {
		levels := make([]int, len(u.perBand))
		levels[0] = u.level(t.Bass)
		if n := len(levels); n > 1 {
			levels[n-1] = u.level(t.Treble)
		}
		u.design(levels, s.rate, func(d *biquad, flat bool) {
			s.design(k, d, flat)
			k++
		})
	}
	s.design(k, newShelf(speechHinge, t.Speech, s.rate, false), t.Speech == 0)
	for i, p := range t.Peaks {
		s.designPeak(i, p)
	}
}

// design takes d's coefficients into section i. Flat, the section is made exactly the identity on
// d's own poles, so what it still holds dies away as it would in d.
func (s *tone) design(i int, d *biquad, flat bool) {
	f := s.filters[i]
	f.b0, f.b1, f.b2, f.a1, f.a2 = d.b0, d.b1, d.b2, d.a1, d.a2
	if flat {
		f.b0, f.b1, f.b2 = 1, d.a1, d.a2
	}
	s.flat[i] = flat
}

// designPeak takes one add-on peaking filter's coefficients into peak slot i, keeping its history.
// Flat, the section becomes the exact identity on whatever poles it already held so any lingering
// state decays away without a click.
func (s *tone) designPeak(i int, p Peak) {
	f := s.peaks[i]
	if !p.active() {
		f.b0, f.b1, f.b2 = 1, f.a1, f.a2
		s.peakFlat[i] = true
		return
	}
	d := newCookbook("PEAK_CB", p.FreqHz, p.Q, p.GainDB, s.rate)
	f.b0, f.b1, f.b2, f.a1, f.a2 = d.b0, d.b1, d.b2, d.a1, d.a2
	s.peakFlat[i] = false
}

func (s *tone) process(x []float32) {
	s.run = s.run[:0]
	// Bass and Treble (or the vendor's user EQ), then the add-on's peaking filters, then Clearer
	// speech's shelf. When every section is flat and settled, run stays empty and x is untouched.
	speech := len(s.filters) - 1
	for i := range speech {
		if f := s.filters[i]; !s.flat[i] || f.z1 != 0 || f.z2 != 0 {
			s.run = append(s.run, f)
		}
	}
	for i, f := range s.peaks {
		if !s.peakFlat[i] || f.z1 != 0 || f.z2 != 0 {
			s.run = append(s.run, f)
		}
	}
	if f := s.filters[speech]; !s.flat[speech] || f.z1 != 0 || f.z2 != 0 {
		s.run = append(s.run, f)
	}
	cascade64(s.run, x)
	for i, f := range s.filters {
		if s.flat[i] && math.Abs(f.z1) < toneSettled && math.Abs(f.z2) < toneSettled {
			f.z1, f.z2 = 0, 0
		}
	}
	for i, f := range s.peaks {
		if s.peakFlat[i] && math.Abs(f.z1) < toneSettled && math.Abs(f.z2) < toneSettled {
			f.z1, f.z2 = 0, 0
		}
	}
}

func (s *tone) reset() {
	for _, f := range s.filters {
		f.z1, f.z2 = 0, 0
	}
	for _, f := range s.peaks {
		f.z1, f.z2 = 0, 0
	}
}

// newShelf is the usual second-order shelving section: flat on one side of the hinge, gainDB on the
// other, at the gentle slope a tone control wants rather than the steep one a crossover does.
func newShelf(fc, gainDB float64, rate int, high bool) *biquad {
	a := math.Pow(10, gainDB/40)
	w := 2 * math.Pi * fc / float64(rate)
	cos, sin := math.Cos(w), math.Sin(w)
	// The shelf's slope at S of 1: as steep as it goes without lifting a corner past the gain it was
	// asked for, which is what makes a tone control sound like one rather than like a filter.
	alpha := sin / 2 * math.Sqrt2
	twoSqrtAAlpha := 2 * math.Sqrt(a) * alpha

	var b0, b1, b2, a0, a1, a2 float64
	if high {
		b0 = a * ((a + 1) + (a-1)*cos + twoSqrtAAlpha)
		b1 = -2 * a * ((a - 1) + (a+1)*cos)
		b2 = a * ((a + 1) + (a-1)*cos - twoSqrtAAlpha)
		a0 = (a + 1) - (a-1)*cos + twoSqrtAAlpha
		a1 = 2 * ((a - 1) - (a+1)*cos)
		a2 = (a + 1) - (a-1)*cos - twoSqrtAAlpha
	} else {
		b0 = a * ((a + 1) - (a-1)*cos + twoSqrtAAlpha)
		b1 = 2 * a * ((a - 1) - (a+1)*cos)
		b2 = a * ((a + 1) - (a-1)*cos - twoSqrtAAlpha)
		a0 = (a + 1) + (a-1)*cos + twoSqrtAAlpha
		a1 = -2 * ((a - 1) + (a+1)*cos)
		a2 = (a + 1) + (a-1)*cos - twoSqrtAAlpha
	}
	return &biquad{b0: b0 / a0, b1: b1 / a0, b2: b2 / a0, a1: a1 / a0, a2: a2 / a0}
}
